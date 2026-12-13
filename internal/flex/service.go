package flex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/ent"
	"github.com/XR-Lee/Gemcp/ent/budgetentry"
	entexperiment "github.com/XR-Lee/Gemcp/ent/experiment"
	"github.com/XR-Lee/Gemcp/ent/idempotencyrecord"
	"github.com/XR-Lee/Gemcp/ent/resourceprofile"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/datasetcatalog"
	"github.com/XR-Lee/Gemcp/internal/environmentcatalog"
	"github.com/XR-Lee/Gemcp/internal/experiment"
	gitrepository "github.com/XR-Lee/Gemcp/internal/repository"
	"github.com/XR-Lee/Gemcp/internal/secrets"
	"github.com/google/uuid"
)

var (
	ErrDisabled = errors.New("autodl flex mode is disabled")
	idempotency = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)
	nameClean   = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// RunInput is one training submission. Gemcp records the repository, image,
// GPU profile, and optional dataset; the caller does not register them first.
type RunInput struct {
	RepositoryURL     string   `json:"repository_url" jsonschema:"GitHub HTTPS or SSH URL"`
	Ref               string   `json:"ref,omitempty" jsonschema:"branch, tag, or full commit; defaults to the repository default branch"`
	Argv              []string `json:"argv" jsonschema:"program arguments; a shell command is rejected"`
	ImageUUID         string   `json:"image_uuid" jsonschema:"AutoDL image UUID"`
	Backend           string   `json:"backend,omitempty" jsonschema:"autodl_elastic or autodl_private; default autodl_elastic"`
	Region            string   `json:"region,omitempty" jsonschema:"Public Elastic region code; Private Cloud uses private"`
	GPUName           string   `json:"gpu_name" jsonschema:"GPU model name, for example RTX 4090"`
	GPUNum            int      `json:"gpu_num,omitempty" jsonschema:"GPUs on one container; default 1"`
	DatasetRoot       string   `json:"dataset_root,omitempty" jsonschema:"optional absolute dataset path under /root/autodl-fs/"`
	RuntimePreset     string   `json:"runtime_preset,omitempty" jsonschema:"smoke, probe, or train; default smoke"`
	MaxRuntimeSeconds int      `json:"max_runtime_seconds,omitempty" jsonschema:"optional runtime inside the preset and the Project cap"`
	PriceToMilli      int64    `json:"price_to_milli,omitempty" jsonschema:"worst-case milli-CNY per GPU-hour when no standing lease sets the price"`
	IdempotencyKey    string   `json:"idempotency_key" jsonschema:"retry key; a submitted run with the same key returns the same Experiment"`
}

// RunResult is either a submitted Experiment or a proposal still waiting for
// the exact digest. A private repository also returns its deploy public key.
type RunResult struct {
	Submitted           bool                         `json:"submitted"`
	Idempotent          bool                         `json:"idempotent,omitempty"`
	Reason              string                       `json:"reason,omitempty"`
	Proposal            *experiment.PreparedProposal `json:"proposal,omitempty"`
	Experiment          *experiment.View             `json:"experiment,omitempty"`
	RepositoryStatus    string                       `json:"repository_status,omitempty"`
	DeployPublicKey     string                       `json:"deploy_public_key,omitempty"`
	RequestedRegion     string                       `json:"requested_region,omitempty"`
	Region              string                       `json:"region,omitempty"`
	RegionSwapped       bool                         `json:"region_swapped,omitempty"`
	ConfirmationSummary string                       `json:"confirmation_summary,omitempty"`
	Stock               *StockSnapshot               `json:"stock,omitempty"`
	ReplacesExperiment  string                       `json:"replaces_experiment,omitempty"`
}

// Service records a flex training run through the existing prepare and submit path.
type Service struct {
	enabled      bool
	client       *ent.Client
	box          *secrets.Box
	repositories *gitrepository.Service
	environments *environmentcatalog.Service
	datasets     *datasetcatalog.Service
	experiments  *experiment.Service
	stock        StockReader
	now          func() time.Time
}

func New(enabled bool, client *ent.Client, box *secrets.Box, repositories *gitrepository.Service, environments *environmentcatalog.Service, datasets *datasetcatalog.Service, experiments *experiment.Service) *Service {
	return &Service{
		enabled: enabled, client: client, box: box, repositories: repositories,
		environments: environments, datasets: datasets, experiments: experiments, now: time.Now,
	}
}

func (s *Service) Enabled() bool { return s != nil && s.enabled }

// SetStockReader installs a read-only Public Elastic inventory. A nil reader
// keeps the previous prepare-time capacity check and does not invent stock.
func (s *Service) SetStockReader(reader StockReader) {
	if s != nil {
		s.stock = reader
	}
}

func (s *Service) Run(ctx context.Context, principal agentauth.Principal, input RunInput) (RunResult, error) {
	if !s.Enabled() {
		return RunResult{}, ErrDisabled
	}
	if !principal.HasScope("submit") {
		return RunResult{}, experiment.ErrForbidden
	}
	normalized, err := normalizeRun(input)
	if err != nil {
		return RunResult{}, err
	}
	if existing, ok, err := s.existingRun(ctx, principal, normalized); err != nil || ok {
		return existing, err
	}
	repo, err := s.repositories.CreateForAgent(ctx, principal.TenantID, principal.TokenPublicID, principal.ProjectPublicID, gitrepository.AgentInput{
		URL: normalized.RepositoryURL, DefaultBranch: "main",
	})
	if err != nil {
		return RunResult{}, err
	}
	if repo.Status != "active" {
		return RunResult{
			Reason: "repository_pending_key", RepositoryStatus: repo.Status, DeployPublicKey: repo.DeployPublicKey,
		}, nil
	}
	envName := flexName("env", normalized.ImageUUID)
	if _, err := s.environments.OwnerRegister(ctx, principal.TenantID, "flex:"+principal.TokenPublicID, principal.ProjectPublicID, environmentcatalog.RegisterInput{
		Name: envName, Backend: normalized.Backend, ImageUUID: normalized.ImageUUID,
	}); err != nil && !errors.Is(err, environmentcatalog.ErrConflict) {
		return RunResult{}, err
	}
	price := normalized.PriceToMilli
	token, err := s.client.AgentToken.Get(ctx, principal.TokenID)
	if err != nil {
		return RunResult{}, err
	}
	lease, hasLease, err := ParseLease(token.FlexLease)
	if err != nil {
		return RunResult{}, err
	}
	if hasLease {
		// The Agent cannot lower the Owner ceiling to shrink the reservation.
		price = lease.PriceToMilli
	}
	if price <= 0 {
		return RunResult{}, runInvalid("price_to_milli is required when the Agent Token has no standing lease")
	}
	requestedRegion := normalized.Region
	placed := normalized
	var stockSnapshot *StockSnapshot
	swapped := false
	if hasLease && normalized.Backend == "autodl_elastic" {
		var placeErr error
		placed, stockSnapshot, swapped, placeErr = s.placeElastic(ctx, principal, lease, normalized, price)
		if placeErr != nil {
			return RunResult{Reason: "stock_unavailable", RequestedRegion: requestedRegion, Stock: stockSnapshot}, nil
		}
		if placed.Region == "" {
			return RunResult{
				Reason: "no_stock", RequestedRegion: requestedRegion, Stock: stockSnapshot,
				ConfirmationSummary: "No lease-allowed Public Elastic region has idle cards for this GPU. Nothing was submitted.",
			}, nil
		}
	}
	profileName, err := s.ensureProfile(ctx, principal, placed, price)
	if err != nil {
		return RunResult{}, err
	}
	datasetName := ""
	if normalized.DatasetRoot != "" {
		datasetName, err = s.ensureDataset(ctx, principal, normalized)
		if err != nil {
			return RunResult{}, err
		}
	}
	prepared, err := s.experiments.Prepare(ctx, principal, experiment.PrepareInput{
		RepositoryRemote: placed.RepositoryURL, Ref: placed.Ref, Argv: placed.Argv,
		Environment: envName, ResourceProfile: profileName,
		Dataset: datasetName, RuntimePreset: placed.RuntimePreset, MaxRuntimeSeconds: placed.MaxRuntimeSeconds,
	})
	if err != nil {
		return RunResult{}, err
	}
	if prepared.Proposal == nil || !prepared.Proposal.Eligible {
		return RunResult{
			Proposal: prepared.Proposal, Reason: "proposal_blocked", RepositoryStatus: repo.Status,
			RequestedRegion: requestedRegion, Region: placed.Region, RegionSwapped: swapped, Stock: stockSnapshot,
			ConfirmationSummary: confirmationSummary(requestedRegion, placed.Region, placed.GPUName, placed.GPUNum, "", swapped),
		}, nil
	}
	projectRecord, err := s.client.Project.Get(ctx, principal.ProjectID)
	if err != nil {
		return RunResult{}, err
	}
	committed, err := s.periodCommitted(ctx, projectRecord)
	if err != nil {
		return RunResult{Proposal: prepared.Proposal, Reason: "budget_period"}, nil
	}
	var leasePtr *Lease
	if hasLease {
		leasePtr = &lease
	}
	ok, reason := Decide(leasePtr, s.now().UTC(), prepared.Proposal.ReservedCostMilli, committed, placed.ImageUUID, placed.GPUName, placed.Region, placed.GPUNum)
	summary := confirmationSummary(requestedRegion, placed.Region, placed.GPUName, placed.GPUNum, prepared.Proposal.ConfirmationDigest, swapped)
	if !ok {
		return RunResult{
			Proposal: prepared.Proposal, Reason: reason, RepositoryStatus: repo.Status,
			RequestedRegion: requestedRegion, Region: placed.Region, RegionSwapped: swapped, Stock: stockSnapshot,
			ConfirmationSummary: summary,
		}, nil
	}
	submitted, err := s.experiments.SubmitPrepared(ctx, principal, experiment.SubmitPreparedInput{
		ProposalID: prepared.Proposal.ID, ConfirmationDigest: prepared.Proposal.ConfirmationDigest,
	})
	if err != nil {
		return RunResult{}, err
	}
	if err := s.remember(ctx, principal, normalized, submitted.Experiment.ID); err != nil {
		return RunResult{}, err
	}
	if _, err := s.client.AuditEvent.Create().
		SetTenantID(principal.TenantID).SetActorType("agent_token").SetActorID(principal.TokenPublicID).
		SetAction("flex.auto_confirmed").SetTargetType("experiment").SetTargetID(submitted.Experiment.ID).
		SetMetadata(map[string]any{
			"confirmation_digest":  prepared.Proposal.ConfirmationDigest,
			"confirmation_summary": summary,
			"reserved_cost_milli":  prepared.Proposal.ReservedCostMilli,
			"per_run_milli":        lease.PerRunMilli, "period_milli": lease.PeriodMilli,
			"region":              placed.Region,
			"requested_region":    requestedRegion,
			"region_swapped":      swapped,
			"gpu_name":            placed.GPUName,
			"gpu_num":             placed.GPUNum,
			"replica_num":         1,
			"replaces_experiment": replacesExperiment(ctx),
		}).Save(ctx); err != nil {
		return RunResult{}, err
	}
	view := submitted.Experiment
	return RunResult{
		Submitted: true, Experiment: &view, RepositoryStatus: repo.Status,
		RequestedRegion: requestedRegion, Region: placed.Region, RegionSwapped: swapped, Stock: stockSnapshot,
		ConfirmationSummary: summary, ReplacesExperiment: replacesExperiment(ctx),
	}, nil
}

func normalizeRun(input RunInput) (RunInput, error) {
	input.RepositoryURL = strings.TrimSpace(input.RepositoryURL)
	input.Ref = strings.TrimSpace(input.Ref)
	input.ImageUUID = strings.TrimSpace(input.ImageUUID)
	input.GPUName = strings.TrimSpace(input.GPUName)
	input.Region = strings.TrimSpace(input.Region)
	input.DatasetRoot = strings.TrimSpace(input.DatasetRoot)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	input.Backend = strings.ToLower(strings.TrimSpace(input.Backend))
	if input.Backend == "" || input.Backend == "elastic" || input.Backend == "public-elastic" {
		input.Backend = "autodl_elastic"
	}
	if input.Backend == "private" {
		input.Backend = "autodl_private"
	}
	if input.Backend != "autodl_elastic" && input.Backend != "autodl_private" {
		return input, runInvalid("backend must be autodl_elastic or autodl_private")
	}
	if input.Backend == "autodl_private" {
		input.Region = "private"
	} else if input.Region == "" || input.Region == "private" {
		return input, runInvalid("region is required for Public Elastic")
	}
	if input.RepositoryURL == "" || input.ImageUUID == "" || input.GPUName == "" || len(input.Argv) == 0 {
		return input, runInvalid("repository_url, argv, image_uuid, and gpu_name are required")
	}
	if input.GPUNum == 0 {
		input.GPUNum = 1
	}
	if input.GPUNum < 1 || input.GPUNum > 8 {
		return input, runInvalid("gpu_num must be from 1 to 8")
	}
	if input.RuntimePreset == "" {
		input.RuntimePreset = "smoke"
	}
	switch input.RuntimePreset {
	case "smoke", "probe", "train":
	default:
		return input, runInvalid("runtime_preset must be smoke, probe, or train")
	}
	if input.DatasetRoot != "" && !strings.HasPrefix(input.DatasetRoot, "/root/autodl-fs/") {
		return input, runInvalid("dataset_root must be an absolute path under /root/autodl-fs/")
	}
	if strings.Contains(input.DatasetRoot, "..") {
		return input, runInvalid("dataset_root must not contain ..")
	}
	if !idempotency.MatchString(input.IdempotencyKey) {
		return input, runInvalid("idempotency_key must contain 8 to 128 safe characters")
	}
	return input, nil
}

func (s *Service) existingRun(ctx context.Context, principal agentauth.Principal, input RunInput) (RunResult, bool, error) {
	encoded, _ := json.Marshal(input)
	sum := sha256.Sum256(encoded)
	keyHash := s.box.Digest("flex-idempotency", input.IdempotencyKey)
	record, err := s.client.IdempotencyRecord.Query().Where(
		idempotencyrecord.AgentTokenIDEQ(principal.TokenID), idempotencyrecord.KeyHashEQ(keyHash),
	).Only(ctx)
	if ent.IsNotFound(err) {
		return RunResult{}, false, nil
	}
	if err != nil {
		return RunResult{}, false, err
	}
	if !bytes.Equal(record.RequestFingerprint, sum[:]) {
		return RunResult{}, false, runInvalid("idempotency_key was already used for a different flex request")
	}
	experimentRecord, err := s.client.Experiment.Query().Where(entexperiment.IDEQ(record.ExperimentID)).Only(ctx)
	if err != nil {
		return RunResult{}, false, err
	}
	view := experiment.View{
		ID: experimentRecord.PublicID.String(), State: string(experimentRecord.State),
		ReservedCostMilli: experimentRecord.ReservedCostMilli, CommitSHA: experimentRecord.CommitSha,
		Command: experimentRecord.Command,
	}
	return RunResult{Submitted: true, Idempotent: true, Experiment: &view}, true, nil
}

func (s *Service) remember(ctx context.Context, principal agentauth.Principal, input RunInput, experimentPublicID string) error {
	publicID, err := uuid.Parse(experimentPublicID)
	if err != nil {
		return err
	}
	experimentRecord, err := s.client.Experiment.Query().Where(entexperiment.PublicIDEQ(publicID)).Only(ctx)
	if err != nil {
		return err
	}
	encoded, _ := json.Marshal(input)
	sum := sha256.Sum256(encoded)
	_, err = s.client.IdempotencyRecord.Create().
		SetTenantID(principal.TenantID).SetAgentTokenID(principal.TokenID).SetExperimentID(experimentRecord.ID).
		SetKeyHash(s.box.Digest("flex-idempotency", input.IdempotencyKey)).
		SetRequestFingerprint(sum[:]).SetExpiresAt(s.now().UTC().Add(30 * 24 * time.Hour)).Save(ctx)
	if ent.IsConstraintError(err) {
		return nil
	}
	return err
}

func (s *Service) ensureProfile(ctx context.Context, principal agentauth.Principal, input RunInput, priceTo int64) (string, error) {
	name := flexName("gpu", input.Backend, input.Region, input.GPUName, fmt.Sprint(input.GPUNum))
	cudaFrom, cudaTo := 118, 128
	if input.Backend == "autodl_private" {
		cudaFrom, cudaTo = 121, 121
	}
	existing, err := s.client.ResourceProfile.Query().Where(
		resourceprofile.ProjectIDEQ(principal.ProjectID), resourceprofile.NameEQ(name),
	).Only(ctx)
	if err == nil {
		if existing.PriceToMilli < priceTo {
			if _, err := existing.Update().SetPriceToMilli(priceTo).Save(ctx); err != nil {
				return "", err
			}
		}
		return name, nil
	}
	if !ent.IsNotFound(err) {
		return "", err
	}
	_, err = s.client.ResourceProfile.Create().
		SetProjectID(principal.ProjectID).SetName(name).SetBackend(resourceprofile.Backend(input.Backend)).
		SetRegion(input.Region).SetGpuNames([]string{input.GPUName}).SetGpuNum(input.GPUNum).
		SetCudaFrom(cudaFrom).SetCudaTo(cudaTo).SetCPUFrom(1).SetCPUTo(16).
		SetMemoryFromGB(1).SetMemoryToGB(64).SetPriceFromMilli(0).SetPriceToMilli(priceTo).
		SetStatus(resourceprofile.StatusActive).Save(ctx)
	if err != nil && !ent.IsConstraintError(err) {
		return "", err
	}
	return name, nil
}

func (s *Service) ensureDataset(ctx context.Context, principal agentauth.Principal, input RunInput) (string, error) {
	parts := strings.Split(strings.Trim(input.DatasetRoot, "/"), "/")
	name := flexName("data", parts[len(parts)-1])
	_, err := s.datasets.OwnerRegister(ctx, principal.TenantID, "flex:"+principal.TokenPublicID, principal.ProjectPublicID, datasetcatalog.RegisterInput{
		Name: name, Backend: input.Backend, CanonicalRoot: input.DatasetRoot,
	})
	if err != nil && !errors.Is(err, datasetcatalog.ErrConflict) {
		return "", err
	}
	return name, nil
}

func (s *Service) periodCommitted(ctx context.Context, projectRecord *ent.Project) (int64, error) {
	location, err := time.LoadLocation(projectRecord.Timezone)
	if err != nil {
		return 0, err
	}
	period := s.now().In(location).Format("2006-01")
	entries, err := s.client.BudgetEntry.Query().Where(
		budgetentry.ProjectIDEQ(projectRecord.ID), budgetentry.PeriodEQ(period),
	).All(ctx)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		total += entry.AmountMilli
	}
	return total, nil
}

func runInvalid(message string) error {
	return &experiment.ValidationError{Message: message}
}

func flexName(parts ...string) string {
	name := "flex"
	for _, part := range parts {
		clean := strings.Trim(nameClean.ReplaceAllString(strings.ToLower(part), "-"), "-")
		if clean == "" {
			continue
		}
		name += "-" + clean
	}
	if len(name) > 100 {
		name = name[:100]
	}
	return name
}
