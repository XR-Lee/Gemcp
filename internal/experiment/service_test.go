package experiment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/XR-Lee/Gemcp/ent"
	"github.com/XR-Lee/Gemcp/ent/enttest"
	"github.com/XR-Lee/Gemcp/ent/experimentproposal"
	"github.com/XR-Lee/Gemcp/ent/providerresource"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/secrets"
	"github.com/XR-Lee/Gemcp/internal/sshcloud"
	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3"
)

type fakeCommitVerifier struct {
	calls int
	err   error
	sha   string
}

func (f *fakeCommitVerifier) VerifyCommit(_ context.Context, _ int, sha string) error {
	f.calls++
	f.sha = sha
	return f.err
}

type fixture struct {
	client      *ent.Client
	box         *secrets.Box
	service     *Service
	principal   agentauth.Principal
	project     *ent.Project
	repository  *ent.Repository
	environment *ent.Environment
	profile     *ent.ResourceProfile
	verifier    *fakeCommitVerifier
}

func newFixture(t *testing.T, monthlyBudget, experimentCap int64) fixture {
	t.Helper()
	client := enttest.Open(t, dialect.SQLite, "file:"+t.Name()+"?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { client.Close() })
	ctx := context.Background()
	tenant, err := client.Tenant.Create().SetName("Test").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	project, err := client.Project.Create().
		SetTenantID(tenant.ID).SetName("Project").SetSlug("project").
		SetMonthlyBudgetMilli(monthlyBudget).SetMaxExperimentMilli(experimentCap).
		SetMaxRuntimeSeconds(3600).SetTimeoutExtensionSeconds(3600).SetTerminationGraceSeconds(60).
		Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := client.Repository.Create().
		SetProjectID(project.ID).SetName("main").SetSSHURL("git@github.com:XR-Lee/Gemcp.git").
		SetSSHHost("github.com").SetDefaultBranch("main").SetHostKeyFingerprint("SHA256:test").SetStatus("active").
		Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := client.Environment.Create().
		SetProjectID(project.ID).SetName("default").SetImageUUID("image-uuid").SetIsDefault(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := client.ResourceProfile.Create().
		SetProjectID(project.ID).SetName("default").SetRegion("private").SetGpuNames([]string{"RTX 4090"}).SetGpuNum(1).
		SetCudaFrom(118).SetCudaTo(118).SetCPUFrom(1).SetCPUTo(128).SetMemoryFromGB(1).SetMemoryToGB(512).
		SetPriceFromMilli(10).SetPriceToMilli(3000).SetIsDefault(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	token, raw, err := createAgentToken(ctx, client, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw
	key, _ := secrets.GenerateMasterKey()
	box, _ := secrets.New(key)
	verifier := &fakeCommitVerifier{}
	return fixture{
		client: client, box: box, service: NewService(client, box, verifier), project: project, repository: repository,
		environment: environment, profile: profile, verifier: verifier,
		principal: agentauth.Principal{
			TenantID: tenant.ID, TenantPublicID: tenant.PublicID.String(), ProjectID: project.ID,
			ProjectPublicID: project.PublicID.String(), TokenID: token.ID, TokenPublicID: token.PublicID.String(),
			TokenLabel: token.Label, Scopes: []string{"submit", "read", "cancel"},
		},
	}
}

func createAgentToken(ctx context.Context, client *ent.Client, projectID int) (*ent.AgentToken, string, error) {
	raw, prefix, err := secrets.RandomToken("gmc", 32)
	if err != nil {
		return nil, "", err
	}
	record, err := client.AgentToken.Create().
		SetProjectID(projectID).SetLabel("test").SetPrefix(prefix).SetTokenHash([]byte(raw)).Save(ctx)
	return record, raw, err
}

func validSubmit(f fixture, key string) SubmitInput {
	return SubmitInput{
		RepositoryID: f.repository.PublicID.String(), CommitSHA: "0123456789012345678901234567890123456789",
		Command: "python train.py", MaxRuntimeSeconds: 3600, IdempotencyKey: key,
	}
}

// addSelfHostedRuntime gives the Project an unmetered runtime, the only kind
// submit_experiment can use without an Owner approval.
func addSelfHostedRuntime(t *testing.T, f fixture) (environmentID, resourceProfileID string) {
	t.Helper()
	ctx := context.Background()
	environment, err := f.client.Environment.Create().SetProjectID(f.project.ID).SetBackend("self_hosted").
		SetName("self-hosted").SetImageUUID("registry.example/train@sha256:" + strings.Repeat("a", 64)).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := f.client.ResourceProfile.Create().SetProjectID(f.project.ID).SetBackend("self_hosted").
		SetName("self-hosted").SetRegion("self_hosted").SetGpuNames([]string{"RTX 3090"}).SetGpuNum(1).
		SetCudaFrom(118).SetCudaTo(128).SetCPUFrom(1).SetCPUTo(16).SetMemoryFromGB(1).SetMemoryToGB(64).
		SetPriceFromMilli(0).SetPriceToMilli(0).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return environment.PublicID.String(), profile.PublicID.String()
}

func TestSubmitRejectedWhenActiveStudyExists(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	if _, err := f.client.Study.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).
		SetName("block-advanced").SetQuestion("Should Advanced submit skip the Graph?").Save(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := f.service.Submit(ctx, f.principal, validSubmit(f, "graph-block-0001"))
	var validation *ValidationError
	if !errors.As(err, &validation) || !strings.Contains(validation.Message, "prepare_experiment") {
		t.Fatalf("Submit() with Study = %v", err)
	}
}

func TestSubmitSchedulesImmediatelyInUTC(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	submissionTime := time.Date(2026, time.August, 30, 1, 30, 0, 0, time.FixedZone("BST", 60*60))
	f.service.now = func() time.Time { return submissionTime }
	input := validSubmit(f, "utc-queue-0001")
	input.EnvironmentID, input.ResourceProfileID = addSelfHostedRuntime(t, f)
	result, err := f.service.Submit(context.Background(), f.principal, input)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	record, err := f.service.getRecord(context.Background(), f.project.ID, result.Experiment.ID)
	if err != nil || !record.NextAttemptAt.Equal(submissionTime.UTC()) || record.NextAttemptAt.Location() != time.UTC {
		t.Fatalf("next_attempt_at = %v, want UTC %v (error=%v)", record.NextAttemptAt, submissionTime.UTC(), err)
	}
}

func TestSubmitIsAtomicAndIdempotent(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	input := validSubmit(f, "request-0001")
	input.EnvironmentID, input.ResourceProfileID = addSelfHostedRuntime(t, f)
	first, err := f.service.Submit(ctx, f.principal, input)
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if first.Idempotent || first.Experiment.State != "queued" || first.Experiment.ExecutionMode != "shell" || len(first.Experiment.Argv) != 0 || first.Experiment.ReservedCostMilli != 0 {
		t.Fatalf("unexpected first result: %+v", first)
	}
	if first.Experiment.ProjectID != f.project.PublicID.String() || first.Experiment.EnvironmentID != input.EnvironmentID {
		t.Fatalf("missing snapshot IDs: %+v", first.Experiment)
	}
	second, err := f.service.Submit(ctx, f.principal, input)
	if err != nil {
		t.Fatalf("idempotent Submit() error = %v", err)
	}
	if !second.Idempotent || second.Experiment.ID != first.Experiment.ID || f.verifier.calls != 1 {
		t.Fatalf("unexpected idempotent result: %+v, verifier calls=%d", second, f.verifier.calls)
	}
	if count, _ := f.client.Experiment.Query().Count(ctx); count != 1 {
		t.Fatalf("experiment count = %d", count)
	}
	if count, _ := f.client.BudgetEntry.Query().Count(ctx); count != 1 {
		t.Fatalf("budget entry count = %d", count)
	}

	conflict := input
	conflict.Command = "python other.py"
	if _, err := f.service.Submit(ctx, f.principal, conflict); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflicting Submit() error = %v", err)
	}
}

func TestGetIncludesCurrentRunnerBootstrapStatus(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	submitted := submitPaid(t, f)
	experimentRecord, err := f.service.getRecord(ctx, f.project.ID, submitted.Experiment.ID)
	if err != nil {
		t.Fatal(err)
	}
	firstAttempt, err := f.client.Attempt.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).
		SetExperimentID(experimentRecord.ID).SetNumber(1).SetSourceDownloads(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	currentAttempt, err := f.client.Attempt.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).
		SetExperimentID(experimentRecord.ID).SetNumber(2).SetSourceDownloads(2).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.AuditEvent.Create().SetTenantID(f.principal.TenantID).SetActorType("system").SetActorID("runner").
		SetAction("runner.bootstrap_stage").SetTargetType("experiment").SetTargetID(experimentRecord.PublicID.String()).
		SetMetadata(map[string]any{"attempt_id": currentAttempt.PublicID.String(), "stage": "bootstrap_failed_during_source_extract", "error_type": "ReadError"}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.AuditEvent.Create().SetTenantID(f.principal.TenantID).SetActorType("system").SetActorID("runner").
		SetAction("runner.bootstrap_stage").SetTargetType("experiment").SetTargetID(experimentRecord.PublicID.String()).
		SetMetadata(map[string]any{"attempt_id": firstAttempt.PublicID.String(), "stage": "started"}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := experimentRecord.Update().SetState("provisioning").Save(ctx); err != nil {
		t.Fatal(err)
	}
	view, err := f.service.Get(ctx, f.principal, submitted.Experiment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.RunnerAttemptID == nil || *view.RunnerAttemptID != currentAttempt.PublicID.String() ||
		view.RunnerSourceDownloads == nil || *view.RunnerSourceDownloads != 2 ||
		view.RunnerStage == nil || *view.RunnerStage != "bootstrap_failed_during_source_extract" ||
		view.RunnerErrorType == nil || *view.RunnerErrorType != "ReadError" || view.RunnerStageUpdatedAt == nil {
		t.Fatalf("Runner status view = %+v", view)
	}
	if len(view.Attempts) != 2 || view.Attempts[0].Number != 1 || view.Attempts[1].SourceDownloads != 2 {
		t.Fatalf("Get() attempts = %+v", view.Attempts)
	}
	if view.Assessment == nil || view.Assessment.Status != "running" || view.Assessment.Classification != "runner_bootstrap" {
		t.Fatalf("Get() assessment = %+v", view.Assessment)
	}
	if len(view.RunnerStages) != 1 || view.RunnerStages[0].Stage != "bootstrap_failed_during_source_extract" || view.RunnerStages[0].ErrorType != "ReadError" {
		t.Fatalf("Get() runner stages = %+v", view.RunnerStages)
	}
	listed, err := f.service.List(ctx, f.principal, ListInput{})
	if err != nil || listed.Experiments[0].RunnerStage != nil || listed.Experiments[0].Assessment != nil ||
		len(listed.Experiments[0].Attempts) != 0 || len(listed.Experiments[0].RunnerStages) != 0 || len(listed.Experiments[0].Timeline) != 0 {
		t.Fatalf("List() unexpectedly expanded Runner diagnostics: %+v, %v", listed, err)
	}
}

func TestArtifactsRegistersAutoDLLaunchDiagnosticsAfterDispatch(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	submitted := submitPaid(t, f)
	before, err := f.service.Artifacts(ctx, f.principal, submitted.Experiment.ID)
	if err != nil || len(before.Artifacts) != 0 {
		t.Fatalf("queued artifacts=%+v err=%v", before, err)
	}
	record, err := f.client.Experiment.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := record.Update().SetState("provisioning").SetProviderResourceID("deployment-1").Save(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := f.service.Artifacts(ctx, f.principal, submitted.Experiment.ID)
	if err != nil || len(after.Artifacts) != 1 || after.Artifacts[0] != "gemcp-launch.log" {
		t.Fatalf("dispatched artifacts=%+v err=%v", after, err)
	}
}

func TestGetIncludesRegisteredArtifactsAndSettlement(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	submitted := submitPaid(t, f)
	listed, err := f.service.List(ctx, f.principal, ListInput{})
	if err != nil || len(listed.Experiments) != 1 || len(listed.Experiments[0].Artifacts) != 0 || listed.Experiments[0].BudgetFinalizedAt != nil {
		t.Fatalf("List() expanded detail settlement: %+v, %v", listed, err)
	}
	record, err := f.client.Experiment.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := record.Update().
		SetState("succeeded").
		SetProviderResourceID("deployment-1").
		SetLogTail("done\n").
		SetMetrics(map[string]any{"accuracy": 0.9}).
		SetExitCode(0).
		SetEstimatedCostMilli(80).
		SetBudgetFinalizedAt(now).
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	view, err := f.service.Get(ctx, f.principal, submitted.Experiment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.BudgetFinalizedAt == nil || view.EstimatedCostMilli != 80 {
		t.Fatalf("settlement view = finalized=%v estimated=%d", view.BudgetFinalizedAt, view.EstimatedCostMilli)
	}
	if view.Assessment == nil || view.Assessment.Status != "passed" || view.Assessment.Classification != "succeeded" || !view.Assessment.CleanupComplete {
		t.Fatalf("Get() assessment = %+v", view.Assessment)
	}
	want := []string{"gemcp-launch.log", "run.log", "gemcp-result.json", "metrics.json"}
	if len(view.Artifacts) != len(want) {
		t.Fatalf("Get() artifacts=%v want %v", view.Artifacts, want)
	}
	for i, name := range want {
		if view.Artifacts[i] != name {
			t.Fatalf("Get() artifacts=%v want %v", view.Artifacts, want)
		}
	}
}

func TestApprovedProposalStillObeysHardBudget(t *testing.T) {
	// One smoke proposal reserves 3825, so the budget holds one but not two.
	f := newFixture(t, 7000, 7000)
	ctx := context.Background()
	service := preparedService(t, f, 2)
	proposals := make([]*PreparedProposal, 0, 2)
	for range 2 {
		prepared, err := service.Prepare(ctx, f.principal, validPrepare())
		if err != nil || !prepared.Proposal.Eligible {
			t.Fatalf("Prepare() = %+v, %v", prepared, err)
		}
		approveProposal(t, service, f.principal, prepared.Proposal)
		proposals = append(proposals, prepared.Proposal)
	}
	if _, err := service.SubmitPrepared(ctx, f.principal, SubmitPreparedInput{ProposalID: proposals[0].ID, ConfirmationDigest: proposals[0].ConfirmationDigest}); err != nil {
		t.Fatalf("first SubmitPrepared() error = %v", err)
	}
	if _, err := service.SubmitPrepared(ctx, f.principal, SubmitPreparedInput{ProposalID: proposals[1].ID, ConfirmationDigest: proposals[1].ConfirmationDigest}); !errors.Is(err, ErrProposalBlocked) {
		t.Fatalf("second SubmitPrepared() error = %v", err)
	}
	// The submitting transaction checks the ledger itself, for submissions that
	// pass the preflight at the same time.
	record, err := f.client.ExperimentProposal.Query().Where(experimentproposal.PublicIDEQ(uuid.MustParse(proposals[1].ID))).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.createPreparedExperiment(ctx, f.principal, record.ID, record.ConfirmationDigest, nil); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("second transaction error = %v", err)
	}
	if count, _ := f.client.Experiment.Query().Count(ctx); count != 1 {
		t.Fatalf("experiment count = %d", count)
	}
}

func TestSubmitSelfHostedIsUnmeteredAndUsesManagedOutput(t *testing.T) {
	f := newFixture(t, 1, 1)
	ctx := context.Background()
	input := validSubmit(f, "request-self-hosted")
	input.EnvironmentID, input.ResourceProfileID = addSelfHostedRuntime(t, f)
	result, err := f.service.Submit(ctx, f.principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Experiment.ReservedCostMilli != 0 || !strings.HasPrefix(result.Experiment.OutputPath, "managed://experiments/") {
		t.Fatalf("Self-hosted experiment = %+v", result.Experiment)
	}
	record, _ := f.client.Experiment.Query().Only(ctx)
	if record.EnvironmentSnapshot["backend"] != "self_hosted" || record.ResourceSnapshot["backend"] != "self_hosted" {
		t.Fatalf("snapshots environment=%v resource=%v", record.EnvironmentSnapshot, record.ResourceSnapshot)
	}
	entry, _ := f.client.BudgetEntry.Query().Only(ctx)
	if entry.AmountMilli != 0 {
		t.Fatalf("Self-hosted reservation = %d", entry.AmountMilli)
	}
}

func TestSubmitRejectsUnimplementedSecretInjection(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	input := validSubmit(f, "request-secret")
	input.SecretNames = []string{"GITHUB_TOKEN"}
	if _, err := f.service.Submit(context.Background(), f.principal, input); err == nil {
		t.Fatal("Submit() accepted secret_names without an injection implementation")
	}
	if f.verifier.calls != 0 {
		t.Fatalf("commit verifier called %d times", f.verifier.calls)
	}
}

func TestOwnerAttemptsExposeResultsWithoutRunnerCredentials(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	submitted := submitPaid(t, f)
	experimentRecord, err := f.client.Experiment.Query().Only(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	exitCode := 0
	_, err = f.client.Attempt.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.principal.ProjectID).
		SetExperimentID(experimentRecord.ID).SetNumber(1).SetState("succeeded").SetProviderResourceID("deployment-1").
		SetRunnerTokenHash([]byte("must-not-leak")).SetRunnerTokenCiphertext("must-not-leak").SetExitCode(exitCode).
		SetLogTail("done\n").SetMetrics(map[string]any{"accuracy": 0.9}).Save(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	attempts, err := f.service.OwnerAttempts(context.Background(), f.principal.TenantID, f.project.PublicID.String(), submitted.Experiment.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts=%+v err=%v", attempts, err)
	}
	encoded := fmt.Sprintf("%+v", attempts[0])
	if attempts[0].ProviderResourceID == nil || *attempts[0].ProviderResourceID != "deployment-1" || attempts[0].LogTail == nil || strings.Contains(encoded, "must-not-leak") {
		t.Fatalf("attempt view = %+v", attempts[0])
	}
}

func TestQueuedCancellationReleasesBudgetOnce(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	submitted := submitPaid(t, f)
	cancelled, err := f.service.Cancel(ctx, f.principal, submitted.Experiment.ID)
	if err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	if cancelled.State != "cancelled" || cancelled.FinishedAt == nil {
		t.Fatalf("unexpected cancelled experiment: %+v", cancelled)
	}
	if _, err := f.service.Cancel(ctx, f.principal, submitted.Experiment.ID); err != nil {
		t.Fatalf("second Cancel() error = %v", err)
	}
	if count, _ := f.client.BudgetEntry.Query().Count(ctx); count != 2 {
		t.Fatalf("budget entry count = %d, want 2", count)
	}
	cost, err := f.service.Cost(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	if cost.ReservedMilli != 0 || cost.AvailableMilli != f.project.MonthlyBudgetMilli {
		t.Fatalf("unexpected cost: %+v", cost)
	}
}

func TestProjectCreditIncreasesAvailableSchedulingCapacity(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	before, err := f.service.Cost(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.BudgetEntry.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).
		SetPeriod(before.Period).SetKind("adjustment").SetAmountMilli(-25_000).
		SetDescription("approved test credit").SetIdempotencyKey("test-credit-001").Save(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := f.service.Cost(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	if after.AdjustmentsMilli != -25_000 || after.CommittedMilli != -25_000 || after.AvailableMilli != 125_000 {
		t.Fatalf("cost after Project credit=%+v", after)
	}
}

func TestRunningCancellationDurablyRequestsOwnedResourceStop(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	submitted := submitPaid(t, f)
	experimentRecord, _ := f.client.Experiment.Query().Only(ctx)
	_, _ = experimentRecord.Update().SetState("running").Save(ctx)
	providerAccount, err := f.client.ProviderAccount.Create().SetTenantID(f.principal.TenantID).SetName("provider").
		SetBaseURL("https://private.autodl.com").SetBackend("private").SetStatus("active").SetCredentialCiphertext("cipher").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attemptRecord, err := f.client.Attempt.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).
		SetExperimentID(experimentRecord.ID).SetNumber(1).SetState("running").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	resourceRecord, err := f.client.ProviderResource.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).
		SetExperimentID(experimentRecord.ID).SetAttemptID(attemptRecord.ID).SetProviderAccountID(providerAccount.ID).
		SetName("gemcp-attempt").SetProviderID("deployment-1").SetState(providerresource.StateActive).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := f.service.Cancel(ctx, f.principal, submitted.Experiment.ID)
	if err != nil {
		t.Fatal(err)
	}
	resourceRecord, _ = f.client.ProviderResource.Get(ctx, resourceRecord.ID)
	if cancelled.State != "cancelling" || resourceRecord.StopRequestedAt == nil || resourceRecord.StopReason == nil || *resourceRecord.StopReason != "cancelled" {
		t.Fatalf("cancelled=%+v resource=%+v", cancelled, resourceRecord)
	}
	resourceRecord, _ = resourceRecord.Update().SetStopReason("emergency").Save(ctx)
	if _, err := f.service.Cancel(ctx, f.principal, submitted.Experiment.ID); err != nil {
		t.Fatalf("idempotent cancel: %v", err)
	}
	resourceRecord, _ = f.client.ProviderResource.Get(ctx, resourceRecord.ID)
	if resourceRecord.StopReason == nil || *resourceRecord.StopReason != "emergency" {
		t.Fatalf("repeated cancel downgraded stop reason: %+v", resourceRecord)
	}
}

func TestProjectBoundaryAndCommitFailure(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	other := newFixture(t, 100000, 20000)
	input := validSubmit(f, "request-0001")
	input.RepositoryID = other.repository.PublicID.String()
	if _, err := f.service.Submit(context.Background(), f.principal, input); !errors.Is(err, ErrOptionNotFound) {
		t.Fatalf("cross-project Submit() error = %v", err)
	}
	f.verifier.err = errors.New("not reachable")
	unreachable := validSubmit(f, "request-0002")
	unreachable.EnvironmentID, unreachable.ResourceProfileID = addSelfHostedRuntime(t, f)
	if _, err := f.service.Submit(context.Background(), f.principal, unreachable); !errors.Is(err, ErrCommitVerification) {
		t.Fatalf("commit failure error = %v", err)
	}
}

func TestReserveCostRoundsWithoutOverflow(t *testing.T) {
	cost, err := reserveCost(1, 1, 1)
	if err != nil || cost != 1 {
		t.Fatalf("reserveCost(1,1,1) = %d, %v", cost, err)
	}
	if _, err := reserveCost(int64(^uint64(0)>>1), 1, int64(^uint64(0)>>1)); err == nil {
		t.Fatal("reserveCost() accepted overflowing values")
	}
}

func TestOwnerQueriesEnforceTenantBoundary(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	submitted := submitPaid(t, f)
	listed, err := f.service.OwnerList(ctx, f.principal.TenantID, f.project.PublicID.String(), ListInput{})
	if err != nil || len(listed.Experiments) != 1 {
		t.Fatalf("OwnerList() = %+v, %v", listed, err)
	}
	view, err := f.service.OwnerGet(ctx, f.principal.TenantID, f.project.PublicID.String(), submitted.Experiment.ID)
	if err != nil || view.ID != submitted.Experiment.ID {
		t.Fatalf("OwnerGet() = %+v, %v", view, err)
	}
	otherTenant, _ := f.client.Tenant.Create().SetName("Other").Save(ctx)
	otherProject, _ := f.client.Project.Create().
		SetTenantID(otherTenant.ID).SetName("Other").SetSlug("other").
		SetMonthlyBudgetMilli(1000).SetMaxExperimentMilli(1000).Save(ctx)
	if _, err := f.service.OwnerList(ctx, f.principal.TenantID, otherProject.PublicID.String(), ListInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant OwnerList() error = %v", err)
	}
}

func TestOptionsAndList(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	options, err := f.service.Options(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	if len(options.Repositories) != 1 || len(options.Environments) != 1 || len(options.ResourceProfiles) != 1 || options.SSHCloudNodes == nil {
		t.Fatalf("unexpected options: %+v", options)
	}
	if options.Readiness == nil || options.Readiness.Heartbeat.InspectTool != "get_project_options" || options.Readiness.Heartbeat.MonitorTool != "get_experiment" {
		t.Fatalf("readiness = %+v", options.Readiness)
	}
	if len(options.DatasetSources) == 0 || options.Onboarding == nil || options.Onboarding.PublicCloud.DatasetBindings != 0 ||
		len(options.Onboarding.PublicCloud.NextSteps) == 0 || options.Onboarding.PublicCloud.NextSteps[0].Tool != "register_dataset_binding" {
		t.Fatalf("public-cloud onboarding = %+v sources=%+v", options.Onboarding, options.DatasetSources)
	}
	submitPaid(t, f)
	listed, err := f.service.List(ctx, f.principal, ListInput{States: []string{"queued"}})
	if err != nil || len(listed.Experiments) != 1 {
		t.Fatalf("List() = %+v, %v", listed, err)
	}
}

func TestOptionsDiscoversAuthorizedSelfHostedNodeBeforeRuntimeConfiguration(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	now := time.Date(2026, 7, 29, 18, 0, 0, 0, time.UTC)
	f.service.now = func() time.Time { return now }
	node, err := f.client.SelfHostedNode.Create().
		SetTenantID(f.principal.TenantID).SetLabel("usb-pc").SetTokenPrefix("gmn_test").SetTokenHash([]byte("node-token-hash")).
		SetStatus("active").SetObservedState("online").SetInstallationID("installation-id").SetMachineFingerprint(strings.Repeat("a", 64)).
		SetHostname("sage-303203").SetOperatingSystem("linux").SetArchitecture("amd64").SetAgentVersion("0.14.1").SetProtocolVersion("1").
		SetCapabilities(map[string]any{
			"gpus":            []any{map[string]any{"name": "NVIDIA RTX A4000", "uuid": "GPU-test", "memory_bytes": float64(16 << 30)}},
			"execution_modes": []any{"shell", "argv"},
		}).SetStorage(map[string]any{"root": "/var/lib/gemcp-node/storage", "available_bytes": float64(400 << 30)}).
		SetLastSeenAt(now).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	access, err := f.client.NodeProjectAccess.Create().SetTenantID(f.principal.TenantID).SetNodeID(node.ID).SetProjectID(f.project.ID).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}

	options, err := f.service.Options(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	if len(options.SelfHostedNodes) != 1 {
		t.Fatalf("SelfHostedNodes = %+v", options.SelfHostedNodes)
	}
	discovered := options.SelfHostedNodes[0]
	if discovered.Label != "usb-pc" || len(discovered.GPUs) != 1 || discovered.GPUs[0].Name != "NVIDIA RTX A4000" ||
		discovered.RuntimeConfigured || discovered.Ready || discovered.Readiness != "runtime_configuration_required" ||
		len(discovered.Blockers) != 1 || discovered.Blockers[0] != "runtime_configuration_required" {
		t.Fatalf("discovered Node = %+v", discovered)
	}

	if _, err := f.client.Environment.Create().SetProjectID(f.project.ID).SetBackend("self_hosted").SetName("local-a4000").
		SetImageUUID("registry.example/train@sha256:" + strings.Repeat("b", 64)).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.ResourceProfile.Create().SetProjectID(f.project.ID).SetBackend("self_hosted").SetName("local-a4000").
		SetRegion("self_hosted").SetGpuNames([]string{"NVIDIA RTX A4000"}).SetGpuNum(1).
		SetCudaFrom(1).SetCudaTo(1).SetCPUFrom(1).SetCPUTo(16).SetMemoryFromGB(1).SetMemoryToGB(24).
		SetPriceFromMilli(0).SetPriceToMilli(0).Save(ctx); err != nil {
		t.Fatal(err)
	}
	workspacePath := "/home/campus.ncl.ac.uk/nxl51/gemcp_tmp"
	resolvedImage := "pytorch/pytorch@sha256:" + strings.Repeat("c", 64)
	if _, err := access.Update().SetExecutionPolicy("trusted_workspace").SetWorkspacePath(workspacePath).SetSuccessfulImages([]string{resolvedImage}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := node.Update().SetCapabilities(map[string]any{
		"gpus":            []any{map[string]any{"name": "NVIDIA RTX A4000", "uuid": "GPU-test", "memory_bytes": float64(16 << 30)}},
		"execution_modes": []any{"shell", "argv"}, "workspace_modes": []any{"trusted_rw"},
	}).Save(ctx); err != nil {
		t.Fatal(err)
	}

	options, err = f.service.Options(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	discovered = options.SelfHostedNodes[0]
	if !discovered.RuntimeConfigured || !discovered.Ready || discovered.Readiness != "ready" || len(discovered.Blockers) != 0 ||
		discovered.ExecutionPolicy != "trusted_workspace" || discovered.WorkspacePath != workspacePath || !discovered.WorkspaceCapable || len(discovered.SuccessfulImages) != 1 || discovered.SuccessfulImages[0] != resolvedImage {
		t.Fatalf("configured Node = %+v", discovered)
	}
	if _, err := f.client.WorkspaceDataset.Create().SetTenantID(f.principal.TenantID).SetProjectID(f.project.ID).SetNodeID(node.ID).
		SetAgentTokenID(f.principal.TokenID).SetName("scanobjectnn-objbg").SetRelativePath("data/ScanObjectNN/main_split").
		SetEnvironmentVariable("GEMCP_DATASET_SCANOBJECTNN_OBJBG").Save(ctx); err != nil {
		t.Fatal(err)
	}
	options, err = f.service.Options(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	discovered = options.SelfHostedNodes[0]
	if discovered.Ready || discovered.Readiness != "dataset_upgrade_required" || len(options.WorkspaceDatasets) != 1 ||
		options.WorkspaceDatasets[0].ContainerPath != "/gemcp/workspace/data/ScanObjectNN/main_split" {
		t.Fatalf("dataset-blocked options = %+v", options)
	}
	if _, err := node.Update().SetCapabilities(map[string]any{
		"gpus":            []any{map[string]any{"name": "NVIDIA RTX A4000", "uuid": "GPU-test", "memory_bytes": float64(16 << 30)}},
		"execution_modes": []any{"shell", "argv"}, "workspace_modes": []any{"trusted_rw"}, "dataset_modes": []any{"workspace_env_v1"},
	}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	options, err = f.service.Options(ctx, f.principal)
	if err != nil || !options.SelfHostedNodes[0].Ready || !options.SelfHostedNodes[0].DatasetCapable {
		t.Fatalf("dataset-ready options = %+v, %v", options, err)
	}
}

func TestOptionsDiscoversAuthorizedSSHCloudNode(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	f.service = NewService(f.client, f.box, f.verifier, WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	node, err := f.client.CloudSSHNode.Create().SetTenantID(f.principal.TenantID).SetLabel("gpu-cloud-1").
		SetSSHHost("203.0.113.10").SetSSHUser("ubuntu").SetAuthMethod("password").SetCredentialCiphertext("v1.not-used").
		SetStatus("active").SetInventory(map[string]any{
		"docker_version": "27.0.3", "nvidia_ready": true,
		"gpus": []any{map[string]any{"name": "NVIDIA GeForce RTX 4090", "memory_bytes": int64(24 << 30)}},
	}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.CloudSSHProjectAccess.Create().SetTenantID(f.principal.TenantID).SetNodeID(node.ID).SetProjectID(f.project.ID).Save(ctx); err != nil {
		t.Fatal(err)
	}
	options, err := f.service.Options(ctx, f.principal)
	if err != nil || len(options.SSHCloudNodes) != 1 {
		t.Fatalf("options=%+v err=%v", options, err)
	}
	discovered := options.SSHCloudNodes[0]
	if !discovered.Experimental || discovered.Warning == "" || discovered.Host != "203.0.113.10" || discovered.Ready ||
		discovered.Readiness != "runtime_configuration_required" || !discovered.BoundToProject {
		t.Fatalf("discovered=%+v", discovered)
	}
	if _, err := f.client.Environment.Create().SetProjectID(f.project.ID).SetBackend("ssh_cloud").SetName("ssh-cloud-node").
		SetImageUUID(sshcloud.HostImage).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.ResourceProfile.Create().SetProjectID(f.project.ID).SetBackend("ssh_cloud").SetName("ssh-cloud-node").
		SetRegion("ssh_cloud").SetGpuNames([]string{"NVIDIA GeForce RTX 4090"}).SetGpuNum(1).SetCudaFrom(1).SetCudaTo(1).
		SetCPUFrom(1).SetCPUTo(8).SetMemoryFromGB(1).SetMemoryToGB(32).SetPriceFromMilli(0).SetPriceToMilli(0).Save(ctx); err != nil {
		t.Fatal(err)
	}
	options, err = f.service.Options(ctx, f.principal)
	if err != nil || len(options.SSHCloudNodes) != 1 || !options.SSHCloudNodes[0].Ready || options.SSHCloudNodes[0].Readiness != "ready" {
		t.Fatalf("ready options=%+v err=%v", options, err)
	}
}

func TestOptionsReportsHostKeyChanged(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	f.service = NewService(f.client, f.box, f.verifier, WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	if _, err := f.client.CloudSSHNode.Create().SetTenantID(f.principal.TenantID).SetLabel("gpu-cloud-1").
		SetSSHHost("203.0.113.10").SetSSHUser("ubuntu").SetAuthMethod("password").SetCredentialCiphertext("v1.not-used").
		SetStatus("host_key_changed").SetInventory(map[string]any{"os": "Linux"}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	options, err := f.service.Options(ctx, f.principal)
	if err != nil || len(options.SSHCloudNodes) != 1 {
		t.Fatalf("options=%+v err=%v", options, err)
	}
	discovered := options.SSHCloudNodes[0]
	if discovered.Ready || discovered.Readiness != "host_key_changed" || discovered.Blockers[0] != "host_key_changed" {
		t.Fatalf("discovered=%+v", discovered)
	}
}

func TestOptionsDiscoversSSHCloudNodeWithoutProjectAccess(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	controller := &fakeSSHCloudController{err: errors.New("ssh timeout")}
	f.service = NewService(f.client, f.box, f.verifier, WithSSHCloud(controller), WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	if _, err := f.client.CloudSSHNode.Create().SetTenantID(f.principal.TenantID).SetLabel("gpu-cloud-1").
		SetSSHHost("203.0.113.10").SetSSHUser("ubuntu").SetAuthMethod("password").SetCredentialCiphertext("v1.not-used").
		SetStatus("pending_probe").Save(ctx); err != nil {
		t.Fatal(err)
	}
	options, err := f.service.Options(ctx, f.principal)
	if err != nil || controller.calls != 1 || len(options.SSHCloudNodes) != 1 {
		t.Fatalf("options=%+v calls=%d err=%v", options, controller.calls, err)
	}
	discovered := options.SSHCloudNodes[0]
	if discovered.Ready || discovered.Readiness != "node_not_active" || discovered.Host != "203.0.113.10" || discovered.BoundToProject {
		t.Fatalf("discovered=%+v", discovered)
	}
}

func TestOwnerReadinessProjectsAgentComputeBinding(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	now := time.Date(2026, 8, 24, 18, 0, 0, 0, time.UTC)
	f.service = NewService(f.client, f.box, f.verifier, WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	f.service.now = func() time.Time { return now }
	if _, err := f.client.AgentToken.UpdateOneID(f.principal.TokenID).SetLastUsedAt(now.Add(-2 * time.Minute)).
		SetScopes([]string{"read", "submit", "cancel", "operate_nodes"}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	node, err := f.client.CloudSSHNode.Create().SetTenantID(f.principal.TenantID).SetLabel("cloud-4090").
		SetSSHHost("203.0.113.10").SetSSHUser("ubuntu").SetAuthMethod("password").SetCredentialCiphertext("v1.not-used").
		SetStatus("active").SetCreatedActorType("agent").SetCreatedActorID(f.principal.TokenPublicID).
		SetLastProbedAt(now.Add(-time.Minute)).SetInventory(map[string]any{
		"gpus": []any{map[string]any{"name": "NVIDIA GeForce RTX 4090", "memory_bytes": int64(24 << 30)}},
	}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.CloudSSHProjectAccess.Create().SetTenantID(f.principal.TenantID).SetNodeID(node.ID).SetProjectID(f.project.ID).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.Environment.Create().SetProjectID(f.project.ID).SetBackend("ssh_cloud").SetName("ssh-cloud-node").
		SetImageUUID(sshcloud.HostImage).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.ResourceProfile.Create().SetProjectID(f.project.ID).SetBackend("ssh_cloud").SetName("ssh-cloud-node").
		SetRegion("ssh_cloud").SetGpuNames([]string{"NVIDIA GeForce RTX 4090"}).SetGpuNum(1).SetCudaFrom(1).SetCudaTo(1).
		SetCPUFrom(1).SetCPUTo(8).SetMemoryFromGB(1).SetMemoryToGB(32).SetPriceFromMilli(0).SetPriceToMilli(0).Save(ctx); err != nil {
		t.Fatal(err)
	}
	controller := &fakeSSHCloudController{}
	f.service.sshCloud = controller
	readiness, err := f.service.OwnerReadiness(ctx, f.principal.TenantID, f.project.PublicID.String())
	if err != nil {
		t.Fatal(err)
	}
	if controller.calls != 0 {
		t.Fatalf("OwnerReadiness probed Cloud SSH: calls=%d", controller.calls)
	}
	if readiness.Status != ReadinessReady || len(readiness.Agents) != 1 || !readiness.Agents[0].CanOperateNodes ||
		len(readiness.Agents[0].BoundNodeIDs) != 1 || readiness.Agents[0].BoundNodeIDs[0] != node.PublicID.String() {
		t.Fatalf("agents = %+v status=%s", readiness.Agents, readiness.Status)
	}
	if len(readiness.Compute.SSHCloud) != 1 || !readiness.Compute.SSHCloud[0].Ready || !readiness.Compute.SSHCloud[0].BoundToProject ||
		readiness.Compute.SSHCloud[0].RegisteredByKind != "agent" || readiness.Compute.SSHCloud[0].RegisteredByLabel != "test" {
		t.Fatalf("ssh cloud = %+v", readiness.Compute.SSHCloud)
	}
	if readiness.Instructions.InspectTool != "get_project_options" || readiness.Instructions.MonitorTool != "get_experiment" ||
		!strings.Contains(readiness.Heartbeats.Note, "last_used_at") {
		t.Fatalf("instructions = %+v heartbeats = %+v", readiness.Instructions, readiness.Heartbeats)
	}
	kinds := map[string]bool{}
	for _, action := range readiness.NextActions {
		kinds[action.Kind] = true
	}
	if !kinds["copy_readiness"] {
		t.Fatalf("next actions = %+v", readiness.NextActions)
	}
}

func TestOwnerReadinessWaitingAgentDoesNotProbe(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	f.service = NewService(f.client, f.box, f.verifier, WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	if _, err := f.client.AgentToken.UpdateOneID(f.principal.TokenID).SetStatus("revoked").Save(ctx); err != nil {
		t.Fatal(err)
	}
	controller := &fakeSSHCloudController{err: errors.New("should not probe")}
	f.service.sshCloud = controller
	readiness, err := f.service.OwnerReadiness(ctx, f.principal.TenantID, f.project.PublicID.String())
	if err != nil || controller.calls != 0 || readiness.Status != ReadinessWaitingAgent {
		t.Fatalf("readiness=%+v calls=%d err=%v", readiness, controller.calls, err)
	}
	kinds := map[string]bool{}
	for _, action := range readiness.NextActions {
		kinds[action.Kind] = true
	}
	if !kinds["handshake"] || !kinds["register_node"] {
		t.Fatalf("next actions = %+v", readiness.NextActions)
	}
}

type fakeSSHCloudController struct {
	result       sshcloud.EnsureResult
	err          error
	calls        int
	lastImage    string
	localProcess bool
}

func (f *fakeSSHCloudController) EnsureForProject(_ context.Context, _ int, _, _, image string) (sshcloud.EnsureResult, error) {
	f.calls++
	f.lastImage = image
	return f.result, f.err
}

func (f *fakeSSHCloudController) LocalProcessEnabled() bool { return f.localProcess }

func TestEnsureSSHCloudForPrepareUsesLocalCPUWithoutNodes(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	fake := &fakeSSHCloudController{
		localProcess: true,
		result:       sshcloud.EnsureResult{NodeID: "n1", EnvironmentName: "local-cpu", Message: "ready"},
	}
	f.service = NewService(f.client, f.box, f.verifier, WithSSHCloud(fake), WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	got, err := f.service.ensureSSHCloudForPrepare(ctx, f.principal, &PrepareInput{Argv: []string{"python3", "train.py"}})
	if err != nil || fake.calls != 1 || got.EnvironmentName != "local-cpu" {
		t.Fatalf("ensure=%+v calls=%d err=%v", got, fake.calls, err)
	}
}

func TestEnsureSSHCloudForPrepareSkipsWhenNoLocalCPUAndNoNodes(t *testing.T) {
	f := newFixture(t, 100000, 20000)
	ctx := context.Background()
	fake := &fakeSSHCloudController{}
	f.service = NewService(f.client, f.box, f.verifier, WithSSHCloud(fake), WithPreparedExperiments(
		nil, nil, nil, nil, ProposalConfig{SSHCloudEnabled: true},
	))
	got, err := f.service.ensureSSHCloudForPrepare(ctx, f.principal, &PrepareInput{Argv: []string{"python3", "train.py"}})
	if err != nil || fake.calls != 0 || got.EnvironmentName != "" {
		t.Fatalf("ensure=%+v calls=%d err=%v", got, fake.calls, err)
	}
}
