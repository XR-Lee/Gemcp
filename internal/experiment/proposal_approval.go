package experiment

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/ent"
	"github.com/XR-Lee/Gemcp/ent/auditevent"
	"github.com/XR-Lee/Gemcp/ent/experimentproposal"
	"github.com/XR-Lee/Gemcp/ent/project"
	"github.com/XR-Lee/Gemcp/ent/resourceprofile"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
)

// ownerApproval is an Owner's approval of the digest named in the current call.
// Only the Owner methods of this package create one. Agent calls pass nil, so an
// Agent can use an approval an Owner stored but can never supply its own.
type ownerApproval struct {
	by      string
	channel experimentproposal.ApprovalChannel
}

// ProposalApproval is the stored Owner approval of one proposal digest.
type ProposalApproval struct {
	ProposalID         string    `json:"proposal_id"`
	ConfirmationDigest string    `json:"confirmation_digest"`
	ApprovedBy         string    `json:"approved_by"`
	ApprovedAt         time.Time `json:"approved_at"`
	ApprovalChannel    string    `json:"approval_channel"`
	ExpiresAt          time.Time `json:"expires_at"`
}

func consoleApproval(actorID string) (*ownerApproval, error) {
	by := strings.TrimSpace(actorID)
	if by == "" {
		return nil, errors.New("an approval must name the Owner who gave it")
	}
	return &ownerApproval{by: by, channel: experimentproposal.ApprovalChannelConsole}, nil
}

// ownerApprovalRequired reports whether work on this backend needs a stored
// Owner approval. Metered backends always do. The Project approval_mode can only
// extend that to unmetered backends, and an unknown backend or mode needs one.
func ownerApprovalRequired(projectRecord *ent.Project, backend resourceprofile.Backend) bool {
	return !unmeteredBackend(backend) || projectRecord.ApprovalMode != project.ApprovalModeAgentRelay
}

// proposalApproved reports whether an Owner approved the digest this proposal
// has now.
func proposalApproved(record *ent.ExperimentProposal) bool {
	return record.ApprovedAt != nil && record.ApprovedBy != "" && record.ApprovedDigest == record.ConfirmationDigest
}

// checkOwnerApproval refuses a submission that needs an Owner approval and has
// neither a stored one nor an Owner confirming it in this call.
func checkOwnerApproval(projectRecord *ent.Project, profileRecord *ent.ResourceProfile, proposalRecord *ent.ExperimentProposal, approval *ownerApproval) error {
	if approval != nil || proposalApproved(proposalRecord) || !ownerApprovalRequired(projectRecord, profileRecord.Backend) {
		return nil
	}
	return ErrApprovalRequired
}

// recordOwnerApproval stores the approval on a prepared proposal and audits it,
// both in the caller's transaction, and returns the proposal as stored.
func recordOwnerApproval(ctx context.Context, tx *ent.Tx, projectRecord *ent.Project, record *ent.ExperimentProposal, approval *ownerApproval, now time.Time) (*ent.ExperimentProposal, error) {
	updated, err := tx.ExperimentProposal.Update().Where(
		experimentproposal.IDEQ(record.ID), experimentproposal.StatusEQ(experimentproposal.StatusPrepared), experimentproposal.ApprovedAtIsNil(),
	).SetApprovedBy(approval.by).SetApprovedAt(now).SetApprovedDigest(record.ConfirmationDigest).SetApprovalChannel(approval.channel).Save(ctx)
	if err != nil {
		return nil, err
	}
	if updated != 1 {
		return nil, errProposalRaced
	}
	if _, err := tx.AuditEvent.Create().
		SetTenantID(record.TenantID).SetActorType(auditevent.ActorTypeUser).SetActorID(approval.by).
		SetAction("experiment.proposal_approved").SetTargetType("experiment_proposal").SetTargetID(record.PublicID.String()).
		SetMetadata(map[string]any{
			"project_id": projectRecord.PublicID.String(), "confirmation_digest": record.ConfirmationDigest,
			"backend": snapshotString(record.ResourceSnapshot, "backend"), "reserved_cost_milli": record.ReservedCostMilli,
			"approval_channel": approval.channel,
		}).Save(ctx); err != nil {
		return nil, err
	}
	return tx.ExperimentProposal.Get(ctx, record.ID)
}

// OwnerApproveProposal stores the Owner's approval of an exact digest and starts
// nothing. The Agent that prepared the proposal can then submit it.
func (s *Service) OwnerApproveProposal(ctx context.Context, tenantID int, actorID, projectPublicID, proposalPublicID string, input OwnerSubmitPreparedInput) (ProposalApproval, error) {
	if !input.Confirmed {
		return ProposalApproval{}, ErrConfirmationRequired
	}
	approval, err := consoleApproval(actorID)
	if err != nil {
		return ProposalApproval{}, err
	}
	digest, err := normalizeConfirmationDigest(input.ConfirmationDigest)
	if err != nil {
		return ProposalApproval{}, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		var record *ent.ExperimentProposal
		record, err = s.approveProposalOnce(ctx, tenantID, projectPublicID, proposalPublicID, digest, approval)
		if err == nil {
			return ProposalApproval{
				ProposalID: record.PublicID.String(), ConfirmationDigest: record.ConfirmationDigest,
				ApprovedBy: record.ApprovedBy, ApprovedAt: *record.ApprovedAt, ApprovalChannel: approvalChannel(record),
				ExpiresAt: record.ExpiresAt,
			}, nil
		}
		if !isRetryableTransaction(err) && !errors.Is(err, errProposalRaced) {
			break
		}
	}
	return ProposalApproval{}, err
}

func (s *Service) approveProposalOnce(ctx context.Context, tenantID int, projectPublicID, proposalPublicID, digest string, approval *ownerApproval) (*ent.ExperimentProposal, error) {
	projectRecord, record, err := s.ownerProposal(ctx, tenantID, projectPublicID, proposalPublicID)
	if err != nil {
		return nil, err
	}
	if !hmac.Equal([]byte(digest), []byte(record.ConfirmationDigest)) {
		return nil, &DigestMismatchError{ProposalID: record.PublicID.String()}
	}
	if proposalApproved(record) {
		return record, nil
	}
	if record.Status != experimentproposal.StatusPrepared {
		return nil, ErrProposalSubmitted
	}
	// Approving a proposal that can no longer be submitted would only mislead
	// the Owner. Submission repeats these checks and the live preflight.
	owner := agentauth.Principal{TenantID: tenantID, ProjectID: projectRecord.ID, ProjectPublicID: projectRecord.PublicID.String()}
	if _, err := s.unchangedProposal(ctx, owner, record); err != nil {
		return nil, err
	}
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	approved, err := recordOwnerApproval(ctx, tx, projectRecord, record, approval, s.now().UTC())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return approved, nil
}

func approvalChannel(record *ent.ExperimentProposal) string {
	if record.ApprovalChannel == nil {
		return ""
	}
	return record.ApprovalChannel.String()
}
