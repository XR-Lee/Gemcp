package flex

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/XR-Lee/Gemcp/ent/enttest"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/datasetcatalog"
	"github.com/XR-Lee/Gemcp/internal/environmentcatalog"
	"github.com/XR-Lee/Gemcp/internal/execution"
	"github.com/XR-Lee/Gemcp/internal/experiment"
	"github.com/XR-Lee/Gemcp/internal/provider"
	gitrepository "github.com/XR-Lee/Gemcp/internal/repository"
	"github.com/XR-Lee/Gemcp/internal/secrets"
	_ "github.com/mattn/go-sqlite3"
)

const flexCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestFlexDisabledRejectsBeforeAnyRecord(t *testing.T) {
	service := New(false, nil, nil, nil, nil, nil, nil)
	_, err := service.Run(context.Background(), agentauth.Principal{Scopes: []string{"submit"}}, RunInput{})
	if !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled Run() = %v", err)
	}
}

func TestFlexRunRegistersImplicitlyAndRejectsOverCap(t *testing.T) {
	ctx := context.Background()
	client := enttest.Open(t, dialect.SQLite, "file:flex-run?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { client.Close() })
	tenant, err := client.Tenant.Create().SetName("Test").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	projectRecord, err := client.Project.Create().
		SetTenantID(tenant.ID).SetName("Train").SetSlug("train").
		SetMonthlyBudgetMilli(100000).SetMaxExperimentMilli(20000).SetMaxRuntimeSeconds(3600).
		SetTimeoutExtensionSeconds(0).SetTerminationGraceSeconds(0).
		Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key, err := secrets.GenerateMasterKey()
	if err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(key)
	if err != nil {
		t.Fatal(err)
	}
	raw, prefix, err := secrets.RandomToken("gmc", 32)
	if err != nil {
		t.Fatal(err)
	}
	token, err := client.AgentToken.Create().
		SetProjectID(projectRecord.ID).SetLabel("flex").SetPrefix(prefix).
		SetTokenHash(box.Digest("agent-token", raw)).SetScopes([]string{"submit"}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	principal := agentauth.Principal{
		TenantID: tenant.ID, ProjectID: projectRecord.ID, ProjectPublicID: projectRecord.PublicID.String(),
		TokenID: token.ID, TokenPublicID: token.PublicID.String(), Scopes: []string{"submit"},
	}
	git := &flexGit{resolved: flexCommit, archive: flexArchive(t)}
	experiments := experiment.NewService(client, box, git, experiment.WithPreparedExperiments(
		git, git, flexProvider{}, flexRuntime{}, experiment.ProposalConfig{
			SourceMaxBytes: 1 << 20, AutoDLOnly: true, ResearchShelved: true, FlexDatasetOptional: true,
		},
	))
	repositories := gitrepository.NewService(client, box, publicProber{})
	service := New(true, client, box, repositories, environmentcatalog.NewService(client, nil), datasetcatalog.NewService(client), experiments)
	input := RunInput{
		RepositoryURL: "https://github.com/octocat/Hello-World", Ref: "main",
		Argv: []string{"python", "train.py"}, ImageUUID: "image-0123abcd", Region: "westDC2",
		GPUName: "RTX 4090", PriceToMilli: 3600, IdempotencyKey: "flex-run-no-lease",
	}
	withoutLease, err := service.Run(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if withoutLease.Submitted || withoutLease.Reason != "no_lease" || withoutLease.Proposal == nil || !withoutLease.Proposal.Eligible {
		t.Fatalf("no lease = %+v", withoutLease)
	}
	if count, err := client.Repository.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("repositories = %d %v", count, err)
	}
	if count, err := client.Experiment.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("experiments before lease = %d %v", count, err)
	}

	lease := Lease{
		PerRunMilli: 2000, PeriodMilli: 100000, PriceToMilli: 3600, MaxGPUNum: 1,
		GPUNames: []string{"RTX 4090"}, ImageUUIDs: []string{"image-0123abcd"},
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	encoded, err := lease.Map()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := token.Update().SetFlexLease(encoded).Save(ctx); err != nil {
		t.Fatal(err)
	}
	input.IdempotencyKey = "flex-run-inside"
	submitted, err := service.Run(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if !submitted.Submitted || submitted.Experiment == nil || submitted.Experiment.ReservedCostMilli <= 0 || submitted.Experiment.ReservedCostMilli > lease.PerRunMilli {
		t.Fatalf("inside lease = %+v", submitted)
	}
	audits, err := client.AuditEvent.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, audit := range audits {
		if audit.Action == "flex.auto_confirmed" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatal("auto-confirm was not audited")
	}

	lease.PerRunMilli = 1
	encoded, err = lease.Map()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := token.Update().SetFlexLease(encoded).Save(ctx); err != nil {
		t.Fatal(err)
	}
	input.IdempotencyKey = "flex-run-over-cap"
	rejected, err := service.Run(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Submitted || rejected.Reason != "per_run_cap" || rejected.Proposal == nil {
		t.Fatalf("over cap = %+v", rejected)
	}
	if count, err := client.Experiment.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("experiments after over-cap = %d %v", count, err)
	}
}

type publicProber struct{}

func (publicProber) ProbePublicHTTPS(context.Context, string) error              { return nil }
func (publicProber) VerifyAccess(context.Context, gitrepository.FetchAuth) error { return nil }
func (publicProber) VerifyCommit(context.Context, gitrepository.FetchAuth, string) error {
	return nil
}

type flexGit struct {
	resolved string
	archive  []byte
}

func (g *flexGit) VerifyCommit(context.Context, int, string) error { return nil }
func (g *flexGit) ResolveRef(context.Context, int, string) (string, error) {
	return g.resolved, nil
}
func (g *flexGit) ArchiveCommit(context.Context, int, string, int64) (gitrepository.Archive, error) {
	return &flexArchiveReader{data: append([]byte(nil), g.archive...)}, nil
}

type flexArchiveReader struct{ data []byte }

func (a *flexArchiveReader) Open() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(a.data)), nil
}
func (a *flexArchiveReader) Close() error     { return nil }
func (a *flexArchiveReader) SizeBytes() int64 { return int64(len(a.data)) }

type flexProvider struct{}

func (flexProvider) QueryResources(context.Context, int, string) (provider.ResourceSnapshot, error) {
	return provider.ResourceSnapshot{
		Provider: provider.Summary{Name: "elastic", Backend: "elastic", Status: "active"},
		GPUStock: []provider.GPUStock{{Name: "RTX 4090", Region: "westDC2", Idle: 2, Total: 2}},
	}, nil
}

type flexRuntime struct{}

func (flexRuntime) Status(context.Context) (execution.RuntimeStatus, error) {
	return execution.RuntimeStatus{
		SchedulerEnabled: true, SchedulerHealthy: true, WatchdogHealthy: true,
		PublicURLConfigured: true, PublicURLHTTPS: true, GlobalConcurrency: 1,
	}, nil
}

func flexArchive(t *testing.T) []byte {
	t.Helper()
	var result bytes.Buffer
	gzipWriter := gzip.NewWriter(&result)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{"comment": flexCommit},
	}); err != nil {
		t.Fatal(err)
	}
	content := []byte("print('ok')\n")
	if err := tarWriter.WriteHeader(&tar.Header{Name: "train.py", Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarWriter.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil || gzipWriter.Close() != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}
