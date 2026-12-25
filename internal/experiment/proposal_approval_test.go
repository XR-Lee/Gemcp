package experiment

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/XR-Lee/Gemcp/ent"
	"github.com/XR-Lee/Gemcp/ent/auditevent"
	"github.com/XR-Lee/Gemcp/ent/experimentproposal"
	"github.com/XR-Lee/Gemcp/ent/project"
	"github.com/XR-Lee/Gemcp/ent/resourceprofile"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/execution"
	"github.com/XR-Lee/Gemcp/internal/sshcloud"
	"github.com/google/uuid"
)

// approveProposal stores the Owner approval an Agent needs before it can submit
// a paid proposal.
func approveProposal(t *testing.T, service *Service, principal agentauth.Principal, proposal *PreparedProposal) ProposalApproval {
	t.Helper()
	approval, err := service.OwnerApproveProposal(context.Background(), principal.TenantID, "owner-1", principal.ProjectPublicID, proposal.ID, confirmed(proposal))
	if err != nil {
		t.Fatalf("OwnerApproveProposal() error = %v", err)
	}
	return approval
}

// submitPaid creates an Experiment on the metered default profile: an Agent
// prepares it, an Owner approves the digest, and the same Agent submits it.
func submitPaid(t *testing.T, f fixture) SubmitPreparedResult {
	t.Helper()
	service := preparedService(t, f, 2)
	proposal := mustPrepare(t, service, f, validPrepare())
	approveProposal(t, service, f.principal, proposal)
	submitted, err := service.SubmitPrepared(context.Background(), f.principal, submission(proposal))
	if err != nil {
		t.Fatalf("SubmitPrepared() error = %v", err)
	}
	return submitted
}

func mustPrepare(t *testing.T, service *Service, f fixture, input PrepareInput) *PreparedProposal {
	t.Helper()
	prepared, err := service.Prepare(context.Background(), f.principal, input)
	if err != nil || prepared.Proposal == nil || !prepared.Proposal.Eligible {
		t.Fatalf("Prepare() = %+v, %v", prepared, err)
	}
	return prepared.Proposal
}

func submission(proposal *PreparedProposal) SubmitPreparedInput {
	return SubmitPreparedInput{ProposalID: proposal.ID, ConfirmationDigest: proposal.ConfirmationDigest}
}

func confirmed(proposal *PreparedProposal) OwnerSubmitPreparedInput {
	return OwnerSubmitPreparedInput{ConfirmationDigest: proposal.ConfirmationDigest, Confirmed: true}
}

func storedProposal(t *testing.T, f fixture, proposal *PreparedProposal) *ent.ExperimentProposal {
	t.Helper()
	record, err := f.client.ExperimentProposal.Query().Where(experimentproposal.PublicIDEQ(uuid.MustParse(proposal.ID))).Only(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func auditEvents(t *testing.T, f fixture, action string) []*ent.AuditEvent {
	t.Helper()
	events, err := f.client.AuditEvent.Query().Where(auditevent.ActionEQ(action)).All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func assertNothingSubmitted(t *testing.T, f fixture) {
	t.Helper()
	ctx := context.Background()
	if count, err := f.client.Experiment.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("refused submission left %d Experiments, %v", count, err)
	}
	if count, err := f.client.BudgetEntry.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("refused submission left %d budget entries, %v", count, err)
	}
	if events := auditEvents(t, f, "experiment.submitted"); len(events) != 0 {
		t.Fatalf("refused submission audited %d submissions", len(events))
	}
}

// cloudSSHService returns a service whose Project has an unmetered Cloud SSH
// runtime, plus a prepare input that selects it.
func cloudSSHService(t *testing.T, f fixture) (*Service, PrepareInput) {
	t.Helper()
	environmentName, profileName := createSSHCloudRuntime(t, f, createSSHCloudHost(t, f, nil))
	git := &proposalGit{resolved: proposalCommit, archive: proposalArchive(t)}
	service := NewService(f.client, f.box, git, WithSSHCloud(&fakeSSHCloudController{result: sshcloud.EnsureResult{
		EnvironmentName: environmentName, ProfileName: profileName, ResolvedImage: sshcloud.HostImage,
	}}), WithPreparedExperiments(git, git, nil, proposalStatusRuntime{status: execution.RuntimeStatus{
		SchedulerEnabled: true, SchedulerHealthy: true, PublicURLConfigured: true, SSHCloudEnabled: true, GlobalConcurrency: 2,
	}}, ProposalConfig{SourceMaxBytes: 1 << 20, SSHCloudEnabled: true}))
	input := validPrepare()
	input.Environment, input.ResourceProfile = environmentName, profileName
	return service, input
}

func setApprovalMode(t *testing.T, f fixture, mode project.ApprovalMode) {
	t.Helper()
	if _, err := f.project.Update().SetApprovalMode(mode).Save(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAgentCannotSubmitPaidProposalWithoutOwnerApproval(t *testing.T) {
	for _, backend := range []string{"autodl_private", "autodl_elastic"} {
		t.Run(backend, func(t *testing.T) {
			f := newFixture(t, 100000, 20000)
			ctx := context.Background()
			service := preparedService(t, f, 2)
			input := validPrepare()
			if backend == "autodl_elastic" {
				if _, err := f.client.Environment.Create().SetProjectID(f.project.ID).SetName("elastic").SetBackend("autodl_elastic").
					SetImageUUID("image-uuid").Save(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := f.client.ResourceProfile.Create().SetProjectID(f.project.ID).SetName("elastic").SetBackend("autodl_elastic").
					SetRegion("westDC2").SetGpuNames([]string{"RTX 4090"}).SetGpuNum(1).SetCudaFrom(118).SetCudaTo(128).SetCPUFrom(1).SetCPUTo(128).
					SetMemoryFromGB(1).SetMemoryToGB(512).SetPriceFromMilli(10).SetPriceToMilli(3000).Save(ctx); err != nil {
					t.Fatal(err)
				}
				git := &proposalGit{resolved: proposalCommit, archive: proposalArchive(t)}
				service = NewService(f.client, f.box, git, WithPreparedExperiments(
					git, git, proposalProvider{idle: 2, backend: "elastic", region: "westDC2"}, proposalRuntime{healthy: true}, ProposalConfig{SourceMaxBytes: 1 << 20},
				))
				input.Environment, input.ResourceProfile = "elastic", "elastic"
			}
			proposal := mustPrepare(t, service, f, input)
			if proposal.Resource.Backend != backend || !proposal.RequiresOwnerApproval {
				t.Fatalf("prepared proposal = %+v", proposal)
			}

			// The Agent holds the exact digest and the submit scope. Neither that,
			// nor a retry, nor a principal that claims to be a user gets it past
			// the server.
			impostor := f.principal
			impostor.UserPublicID = "owner-1"
			impostor.Scopes = []string{"read", "submit", "cancel", "configure", "operate_nodes"}
			for _, principal := range []agentauth.Principal{f.principal, f.principal, impostor} {
				_, err := service.SubmitPrepared(ctx, principal, submission(proposal))
				if !errors.Is(err, ErrApprovalRequired) || !strings.HasPrefix(err.Error(), "approval_required:") {
					t.Fatalf("unapproved SubmitPrepared() error = %v", err)
				}
			}
			record := storedProposal(t, f, proposal)
			if _, err := service.createPreparedExperiment(ctx, f.principal, record.ID, proposal.ConfirmationDigest, nil); !errors.Is(err, ErrApprovalRequired) {
				t.Fatalf("unapproved submission transaction error = %v", err)
			}
			assertNothingSubmitted(t, f)
			if record = storedProposal(t, f, proposal); record.Status != experimentproposal.StatusPrepared || record.ApprovedAt != nil || record.ApprovedBy != "" {
				t.Fatalf("refused proposal = %+v", record)
			}

			// Once an Owner approves, the identical call goes through.
			approval := approveProposal(t, service, f.principal, proposal)
			if approval.ApprovedBy != "owner-1" || approval.ApprovalChannel != "console" || approval.ConfirmationDigest != proposal.ConfirmationDigest || approval.ApprovedAt.IsZero() {
				t.Fatalf("approval = %+v", approval)
			}
			assertNothingSubmitted(t, f)
			first, err := service.SubmitPrepared(ctx, f.principal, submission(proposal))
			if err != nil || first.Idempotent {
				t.Fatalf("approved SubmitPrepared() = %+v, %v", first, err)
			}
			second, err := service.SubmitPrepared(ctx, f.principal, submission(proposal))
			if err != nil || !second.Idempotent || second.Experiment.ID != first.Experiment.ID {
				t.Fatalf("approved retry = %+v, %v", second, err)
			}
			if count, _ := f.client.BudgetEntry.Query().Count(ctx); count != 1 {
				t.Fatalf("one approval reserved budget %d times", count)
			}

			// The audit trail names both the Agent that submitted and the Owner
			// that approved.
			approved := auditEvents(t, f, "experiment.proposal_approved")
			if len(approved) != 1 || approved[0].ActorType != auditevent.ActorTypeUser || approved[0].ActorID != "owner-1" ||
				approved[0].TargetID != proposal.ID || approved[0].Metadata["confirmation_digest"] != proposal.ConfirmationDigest {
				t.Fatalf("approval audit = %+v", approved)
			}
			submitted := auditEvents(t, f, "experiment.submitted")
			if len(submitted) != 1 || submitted[0].ActorType != auditevent.ActorTypeAgentToken ||
				submitted[0].Metadata["approved_by"] != "owner-1" || submitted[0].Metadata["approval_channel"] != "console" {
				t.Fatalf("submission audit = %+v", submitted)
			}
		})
	}
}

func TestOwnerApprovalIsBoundToOneProposalAndDigest(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	approvedProposal := mustPrepare(t, service, f, validPrepare())
	otherProposal := mustPrepare(t, service, f, validPrepare())
	approveProposal(t, service, f.principal, approvedProposal)

	// Another proposal for the same command does not inherit the approval, with
	// either digest.
	if _, err := service.SubmitPrepared(ctx, f.principal, submission(otherProposal)); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("sibling proposal submit error = %v", err)
	}
	var mismatch *DigestMismatchError
	if _, err := service.SubmitPrepared(ctx, f.principal, SubmitPreparedInput{
		ProposalID: otherProposal.ID, ConfirmationDigest: approvedProposal.ConfirmationDigest,
	}); !errors.As(err, &mismatch) {
		t.Fatalf("borrowed digest submit error = %v", err)
	}

	// An approval of any digest but the current one counts for nothing.
	record := storedProposal(t, f, approvedProposal)
	if _, err := record.Update().SetApprovedDigest(otherProposal.ConfirmationDigest).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitPrepared(ctx, f.principal, submission(approvedProposal)); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("submit with a foreign approved digest error = %v", err)
	}
	if _, err := record.Update().SetApprovedDigest(approvedProposal.ConfirmationDigest).Save(ctx); err != nil {
		t.Fatal(err)
	}

	// If what the Owner approved changes, the approval dies with the digest, and
	// the replacement proposal needs its own.
	if _, err := f.profile.Update().SetPriceToMilli(4000).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitPrepared(ctx, f.principal, submission(approvedProposal)); !errors.Is(err, ErrProposalChanged) {
		t.Fatalf("drifted approved submit error = %v", err)
	}
	replacement := mustPrepare(t, service, f, validPrepare())
	if _, err := service.SubmitPrepared(ctx, f.principal, submission(replacement)); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("replacement proposal submit error = %v", err)
	}
	assertNothingSubmitted(t, f)
}

func TestApprovedProposalStaysWithThePreparingAgent(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	proposal := mustPrepare(t, service, f, validPrepare())
	approveProposal(t, service, f.principal, proposal)
	token, _, err := createAgentToken(ctx, f.client, f.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	other := f.principal
	other.TokenID, other.TokenPublicID = token.ID, token.PublicID.String()
	if _, err := service.SubmitPrepared(ctx, other, submission(proposal)); !errors.Is(err, ErrProposalNotFound) {
		t.Fatalf("cross-Token submit of an approved proposal error = %v", err)
	}
	assertNothingSubmitted(t, f)
}

func TestOwnerApproveProposalRefusals(t *testing.T) {
	base := time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name string
		idle int
		// change runs after prepare and may edit the call.
		change func(t *testing.T, f fixture, service *Service, call *approveCall)
		want   func(error) bool
	}{
		{name: "not confirmed", idle: 2, change: func(_ *testing.T, _ fixture, _ *Service, call *approveCall) {
			call.input.Confirmed = false
		}, want: isError(ErrConfirmationRequired)},
		{name: "malformed digest", idle: 2, change: func(_ *testing.T, _ fixture, _ *Service, call *approveCall) {
			call.input.ConfirmationDigest = "sha256:short"
		}, want: func(err error) bool {
			var validation *ValidationError
			return errors.As(err, &validation)
		}},
		{name: "another digest", idle: 2, change: func(_ *testing.T, _ fixture, _ *Service, call *approveCall) {
			call.input.ConfirmationDigest = "sha256:" + strings.Repeat("0", 64)
		}, want: func(err error) bool {
			var mismatch *DigestMismatchError
			return errors.As(err, &mismatch)
		}},
		{name: "no approver", idle: 2, change: func(_ *testing.T, _ fixture, _ *Service, call *approveCall) {
			call.actorID = "  "
		}, want: func(err error) bool { return err != nil }},
		{name: "expired", idle: 2, change: func(_ *testing.T, _ fixture, service *Service, _ *approveCall) {
			service.now = func() time.Time { return base.Add(2 * time.Hour) }
		}, want: isError(ErrProposalExpired)},
		{name: "preflight blocked", idle: 0, want: isError(ErrProposalBlocked)},
		{name: "drifted", idle: 2, change: func(t *testing.T, f fixture, _ *Service, _ *approveCall) {
			if _, err := f.profile.Update().SetPriceToMilli(4000).Save(context.Background()); err != nil {
				t.Fatal(err)
			}
		}, want: isError(ErrProposalChanged)},
		{name: "another Project", idle: 2, change: func(t *testing.T, f fixture, _ *Service, call *approveCall) {
			call.projectID = createProject(t, f, f.principal.TenantID).PublicID.String()
		}, want: isError(ErrProposalNotFound)},
		{name: "another tenant", idle: 2, change: func(t *testing.T, f fixture, _ *Service, call *approveCall) {
			tenant, err := f.client.Tenant.Create().SetName("Other").Save(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			call.tenantID = tenant.ID
		}, want: isError(ErrNotFound)},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, 100000, 20000)
			service := preparedService(t, f, test.idle)
			service.now = func() time.Time { return base }
			prepared, err := service.Prepare(context.Background(), f.principal, validPrepare())
			if err != nil || prepared.Proposal == nil {
				t.Fatalf("Prepare() = %+v, %v", prepared, err)
			}
			call := approveCall{tenantID: f.principal.TenantID, actorID: "owner-1", projectID: f.project.PublicID.String(), input: confirmed(prepared.Proposal)}
			if test.change != nil {
				test.change(t, f, service, &call)
			}
			if _, err := service.OwnerApproveProposal(context.Background(), call.tenantID, call.actorID, call.projectID, prepared.Proposal.ID, call.input); !test.want(err) {
				t.Fatalf("OwnerApproveProposal() error = %v", err)
			}
			if record := storedProposal(t, f, prepared.Proposal); record.ApprovedAt != nil || record.ApprovedBy != "" || record.ApprovedDigest != "" {
				t.Fatalf("refused approval was stored: %+v", record)
			}
			if events := auditEvents(t, f, "experiment.proposal_approved"); len(events) != 0 {
				t.Fatalf("refused approval was audited: %+v", events)
			}
		})
	}
}

type approveCall struct {
	tenantID  int
	actorID   string
	projectID string
	input     OwnerSubmitPreparedInput
}

func isError(want error) func(error) bool {
	return func(err error) bool { return errors.Is(err, want) }
}

func createProject(t *testing.T, f fixture, tenantID int) *ent.Project {
	t.Helper()
	record, err := f.client.Project.Create().SetTenantID(tenantID).SetName("Other").SetSlug("other").
		SetMonthlyBudgetMilli(1000).SetMaxExperimentMilli(1000).Save(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestOwnerApprovalKeepsTheFirstApprover(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	proposal := mustPrepare(t, service, f, validPrepare())
	first := approveProposal(t, service, f.principal, proposal)
	again, err := service.OwnerApproveProposal(ctx, f.principal.TenantID, "owner-2", f.project.PublicID.String(), proposal.ID, confirmed(proposal))
	if err != nil || again.ApprovedBy != "owner-1" || !again.ApprovedAt.Equal(first.ApprovedAt) {
		t.Fatalf("second approval = %+v, %v", again, err)
	}
	if events := auditEvents(t, f, "experiment.proposal_approved"); len(events) != 1 {
		t.Fatalf("approval audits = %d", len(events))
	}
}

func TestOwnerConfirmAndStartRecordsTheApproval(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	proposal := mustPrepare(t, service, f, validPrepare())
	started, err := service.OwnerSubmitPrepared(ctx, f.principal.TenantID, "owner-1", f.project.PublicID.String(), proposal.ID, confirmed(proposal))
	if err != nil || started.Idempotent {
		t.Fatalf("OwnerSubmitPrepared() = %+v, %v", started, err)
	}
	record := storedProposal(t, f, proposal)
	if record.Status != experimentproposal.StatusSubmitted || !proposalApproved(record) || record.ApprovedBy != "owner-1" || approvalChannel(record) != "console" {
		t.Fatalf("confirmed proposal = %+v", record)
	}
	for action, count := range map[string]int{
		"experiment.proposal_approved": 1, "experiment.submitted": 1, "experiment.proposal_owner_confirmed": 1,
	} {
		if events := auditEvents(t, f, action); len(events) != count {
			t.Fatalf("%s audits = %d, want %d", action, len(events), count)
		}
	}
	// The Agent finds its own proposal already started, not a second run.
	replayed, err := service.SubmitPrepared(ctx, f.principal, submission(proposal))
	if err != nil || !replayed.Idempotent || replayed.Experiment.ID != started.Experiment.ID {
		t.Fatalf("Agent replay = %+v, %v", replayed, err)
	}
	feed, err := service.OwnerOperations(ctx, f.principal.TenantID, f.project.PublicID.String(), 25)
	if err != nil || len(feed.Proposals) != 1 {
		t.Fatalf("OwnerOperations() = %+v, %v", feed, err)
	}
	if view := feed.Proposals[0]; !view.RequiresOwnerApproval || view.ApprovedBy != "owner-1" || view.ApprovedAt == nil || view.ApprovalChannel != "console" {
		t.Fatalf("proposal feed = %+v", view)
	}
}

func TestFailedConfirmAndStartLeavesNoApproval(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	proposal := mustPrepare(t, service, f, validPrepare())
	ledgerFailure := errors.New("ledger write failed")
	f.client.BudgetEntry.Use(func(ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(context.Context, ent.Mutation) (ent.Value, error) { return nil, ledgerFailure })
	})
	if _, err := service.OwnerSubmitPrepared(ctx, f.principal.TenantID, "owner-1", f.project.PublicID.String(), proposal.ID, confirmed(proposal)); !errors.Is(err, ledgerFailure) {
		t.Fatalf("OwnerSubmitPrepared() error = %v", err)
	}
	if record := storedProposal(t, f, proposal); record.ApprovedAt != nil || record.Status != experimentproposal.StatusPrepared {
		t.Fatalf("failed confirmation left %+v", record)
	}
	if events := auditEvents(t, f, "experiment.proposal_approved"); len(events) != 0 {
		t.Fatalf("failed confirmation audited an approval: %+v", events)
	}
	if _, err := service.SubmitPrepared(ctx, f.principal, submission(proposal)); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("Agent submit after a failed confirmation error = %v", err)
	}
	assertNothingSubmitted(t, f)
}

func TestUnmeteredBackendNeedsApprovalOnlyWhenTheProjectRequiresIt(t *testing.T) {
	f := newFixture(t, 1, 1)
	ctx := context.Background()
	service, input := cloudSSHService(t, f)
	autonomous := mustPrepare(t, service, f, input)
	if autonomous.RequiresOwnerApproval || autonomous.Resource.Billable {
		t.Fatalf("unmetered proposal = %+v", autonomous)
	}
	pending := mustPrepare(t, service, f, input)
	submitted, err := service.SubmitPrepared(ctx, f.principal, submission(autonomous))
	if err != nil || submitted.Experiment.ID == "" {
		t.Fatalf("autonomous SubmitPrepared() = %+v, %v", submitted, err)
	}
	if events := auditEvents(t, f, "experiment.submitted"); len(events) != 1 || events[0].Metadata["approved_by"] != nil {
		t.Fatalf("unapproved submission audit = %+v", events)
	}

	// owner_required applies at once, including to a proposal that is already
	// prepared, and does not change its digest.
	setApprovalMode(t, f, project.ApprovalModeOwnerRequired)
	if _, err := service.SubmitPrepared(ctx, f.principal, submission(pending)); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("owner_required submit error = %v", err)
	}
	if gated := mustPrepare(t, service, f, input); !gated.RequiresOwnerApproval {
		t.Fatalf("owner_required proposal = %+v", gated)
	}
	approveProposal(t, service, f.principal, pending)
	if approved, err := service.SubmitPrepared(ctx, f.principal, submission(pending)); err != nil || approved.Idempotent {
		t.Fatalf("approved owner_required submit = %+v, %v", approved, err)
	}
	// Work the Agent started before the switch still replays.
	if replayed, err := service.SubmitPrepared(ctx, f.principal, submission(autonomous)); err != nil || !replayed.Idempotent {
		t.Fatalf("replay under owner_required = %+v, %v", replayed, err)
	}
}

func TestNoApprovalModeOpensAMeteredBackend(t *testing.T) {
	modes := []project.ApprovalMode{project.ApprovalModeAgentRelay, project.ApprovalModeOwnerRequired, "", "lease"}
	for _, mode := range modes {
		record := &ent.Project{ApprovalMode: mode}
		for _, backend := range []resourceprofile.Backend{resourceprofile.BackendAutodlPrivate, resourceprofile.BackendAutodlElastic, "", "future_cloud"} {
			if !ownerApprovalRequired(record, backend) {
				t.Errorf("mode %q lets an Agent submit to %q without approval", mode, backend)
			}
		}
		for _, backend := range []resourceprofile.Backend{resourceprofile.BackendSelfHosted, resourceprofile.BackendSSHCloud} {
			if got, want := ownerApprovalRequired(record, backend), mode != project.ApprovalModeAgentRelay; got != want {
				t.Errorf("mode %q backend %q requires approval = %t, want %t", mode, backend, got, want)
			}
		}
	}
}

func TestSubmitExperimentCannotBypassOwnerApproval(t *testing.T) {
	refused := func(err error) bool {
		var validation *ValidationError
		return errors.As(err, &validation) && strings.HasPrefix(validation.Message, "approval_required:") && strings.Contains(validation.Message, "prepare_experiment")
	}
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	input := validSubmit(f, "bypass-0001")
	if _, err := f.service.Submit(ctx, f.principal, input); !refused(err) {
		t.Fatalf("paid Submit() error = %v", err)
	}
	if f.verifier.calls != 0 {
		t.Fatalf("refused submission verified the commit %d times", f.verifier.calls)
	}
	// The transaction refuses on its own, in case the early check is skipped.
	normalized, err := normalizeSubmit(input)
	if err != nil {
		t.Fatal(err)
	}
	options, err := f.service.resolveOptions(ctx, f.project.ID, normalized)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.createSubmission(ctx, f.principal, normalized, []byte("key"), []byte("fingerprint"), options); !refused(err) {
		t.Fatalf("paid submission transaction error = %v", err)
	}
	assertNothingSubmitted(t, f)

	// Unmetered work keeps the Advanced path until the Project closes it, and an
	// earlier submission still replays afterwards.
	free := validSubmit(f, "unmetered-0001")
	free.EnvironmentID, free.ResourceProfileID = addSelfHostedRuntime(t, f)
	first, err := f.service.Submit(ctx, f.principal, free)
	if err != nil {
		t.Fatalf("unmetered Submit() error = %v", err)
	}
	setApprovalMode(t, f, project.ApprovalModeOwnerRequired)
	replayed, err := f.service.Submit(ctx, f.principal, free)
	if err != nil || !replayed.Idempotent || replayed.Experiment.ID != first.Experiment.ID {
		t.Fatalf("unmetered replay = %+v, %v", replayed, err)
	}
	free.IdempotencyKey = "unmetered-0002"
	if _, err := f.service.Submit(ctx, f.principal, free); !refused(err) {
		t.Fatalf("owner_required Submit() error = %v", err)
	}
}

func TestProposalsFromBeforeApprovalsStayReadable(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	submitted := submitPaid(t, f)
	// Rows written before the upgrade have no approval columns set.
	if _, err := f.client.ExperimentProposal.Update().ClearApprovedBy().ClearApprovedAt().ClearApprovedDigest().ClearApprovalChannel().Save(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := service.OwnerOperations(ctx, f.principal.TenantID, f.project.PublicID.String(), 25)
	if err != nil || len(feed.Proposals) != 1 || feed.Proposals[0].Status != "submitted" || feed.Proposals[0].ApprovedAt != nil || feed.Proposals[0].ApprovedBy != "" {
		t.Fatalf("OwnerOperations() = %+v, %v", feed, err)
	}
	legacy := &PreparedProposal{ID: feed.Proposals[0].ID, ConfirmationDigest: feed.Proposals[0].ConfirmationDigest}
	replayed, err := service.SubmitPrepared(ctx, f.principal, submission(legacy))
	if err != nil || !replayed.Idempotent || replayed.Experiment.ID != submitted.Experiment.ID {
		t.Fatalf("legacy replay = %+v, %v", replayed, err)
	}
	// Nobody can write an approval onto work that already started without one.
	if _, err := service.OwnerApproveProposal(ctx, f.principal.TenantID, "owner-1", f.project.PublicID.String(), legacy.ID, confirmed(legacy)); !errors.Is(err, ErrProposalSubmitted) {
		t.Fatalf("retroactive approval error = %v", err)
	}
	if record := storedProposal(t, f, legacy); record.ApprovedAt != nil {
		t.Fatalf("retroactive approval was stored: %+v", record)
	}
}
