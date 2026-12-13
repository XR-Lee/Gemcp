package flex

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/XR-Lee/Gemcp/ent"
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

type flexProvider struct {
	stock []provider.GPUStock
}

func (p flexProvider) QueryResources(context.Context, int, string) (provider.ResourceSnapshot, error) {
	stock := p.stock
	if len(stock) == 0 {
		stock = []provider.GPUStock{{Name: "RTX 4090", Region: "westDC2", Idle: 2, Total: 2}}
	}
	return provider.ResourceSnapshot{
		Provider: provider.Summary{Name: "elastic", Backend: "elastic", Status: "active"},
		GPUStock: stock,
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

type fixtureStock struct {
	snapshot StockSnapshot
	err      error
}

func (f fixtureStock) PublicElasticStock(context.Context, int, []string, int64) (StockSnapshot, error) {
	if f.snapshot.Offers == nil {
		f.snapshot.Offers = []StockOffer{}
	}
	return f.snapshot, f.err
}

func TestFlexNoStockDoesNotSpendAndSwapIsAudited(t *testing.T) {
	ctx := context.Background()
	service, principal, token := newFlexHarness(t, flexProvider{stock: []provider.GPUStock{
		{Name: "RTX 4090", Region: "westDC2", Idle: 0, Total: 2},
		{Name: "RTX 4090", Region: "westDC3", Idle: 2, Total: 2},
	}})
	lease := Lease{
		PerRunMilli: 20000, PeriodMilli: 100000, PriceToMilli: 3600, MaxGPUNum: 1,
		GPUNames: []string{"RTX 4090"}, ImageUUIDs: []string{"image-0123abcd"},
		Regions: []string{"westDC2", "westDC3"}, ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	encoded, err := lease.Map()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := token.Update().SetFlexLease(encoded).Save(ctx); err != nil {
		t.Fatal(err)
	}
	service.SetStockReader(fixtureStock{snapshot: StockSnapshot{
		Source: "fixture",
		Offers: []StockOffer{{Region: "westDC2", GPUName: "RTX 4090", Idle: 0, Total: 2, PriceMilli: 3600, PriceQuoted: true}},
	}})
	input := RunInput{
		RepositoryURL: "https://github.com/octocat/Hello-World", Ref: "main",
		Argv: []string{"python", "train.py"}, ImageUUID: "image-0123abcd", Region: "westDC2",
		GPUName: "RTX 4090", PriceToMilli: 1, IdempotencyKey: "flex-no-stock",
	}
	empty, err := service.Run(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Submitted || empty.Reason != "no_stock" || empty.Stock == nil || empty.Experiment != nil {
		t.Fatalf("no stock = %+v", empty)
	}
	if count, err := service.client.Experiment.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("experiments after no_stock = %d %v", count, err)
	}

	service.SetStockReader(fixtureStock{snapshot: StockSnapshot{
		Source: "fixture",
		Offers: []StockOffer{
			{Region: "westDC2", GPUName: "RTX 4090", Idle: 0, Total: 2, PriceMilli: 3600, PriceQuoted: true},
			{Region: "westDC3", GPUName: "RTX 4090", Idle: 2, Total: 4, PriceMilli: 3000, PriceQuoted: true},
			{Region: "beijingDC1", GPUName: "RTX 4090", Idle: 9, Total: 9, PriceMilli: 1000, PriceQuoted: true},
		},
	}})
	input.IdempotencyKey = "flex-swap"
	swapped, err := service.Run(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if !swapped.Submitted || !swapped.RegionSwapped || swapped.Region != "westDC3" || swapped.RequestedRegion != "westDC2" {
		t.Fatalf("swap = %+v", swapped)
	}
	if swapped.ConfirmationSummary == "" || !strings.Contains(swapped.ConfirmationSummary, "westDC3") {
		t.Fatalf("summary = %q", swapped.ConfirmationSummary)
	}
	audits, err := service.client.AuditEvent.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, audit := range audits {
		if audit.Action != "flex.auto_confirmed" {
			continue
		}
		if audit.Metadata["region"] == "westDC3" && audit.Metadata["requested_region"] == "westDC2" && audit.Metadata["region_swapped"] == true {
			if _, ok := audit.Metadata["confirmation_summary"].(string); ok {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("swap audit missing: %+v", audits)
	}
	profiles, err := service.client.ResourceProfile.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range profiles {
		if profile.PriceToMilli != 3600 {
			t.Fatalf("agent lowered price ceiling to %d", profile.PriceToMilli)
		}
	}

	lease.ImageUUIDs = []string{"image-other"}
	encoded, err = lease.Map()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := token.Update().SetFlexLease(encoded).Save(ctx); err != nil {
		t.Fatal(err)
	}
	input.IdempotencyKey = "flex-outside-image"
	input.ImageUUID = "image-0123abcd"
	outside, err := service.Run(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if outside.Submitted || outside.Reason != "image_not_allowed" || outside.Proposal == nil || outside.Proposal.ConfirmationDigest == "" {
		t.Fatalf("outside lease = %+v", outside)
	}
}

func TestFlexReplaceKeepsCommitAndRejectsExpansion(t *testing.T) {
	ctx := context.Background()
	service, principal, token := newFlexHarness(t, flexProvider{})
	lease := Lease{
		PerRunMilli: 20000, PeriodMilli: 100000, PriceToMilli: 3600, MaxGPUNum: 1,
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
	submitted, err := service.Run(ctx, principal, RunInput{
		RepositoryURL: "https://github.com/octocat/Hello-World", Ref: "main",
		Argv: []string{"python", "train.py"}, ImageUUID: "image-0123abcd", Region: "westDC2",
		GPUName: "RTX 4090", IdempotencyKey: "flex-original",
	})
	if err != nil || !submitted.Submitted || submitted.Experiment == nil {
		t.Fatalf("original = %+v %v", submitted, err)
	}
	record, err := service.client.Experiment.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := record.Update().SetState("failed").SetFailureCode("preempted").SetFailureReason("machine was preempted").Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Replace(ctx, principal, ReplaceInput{ExperimentID: submitted.Experiment.ID, ReplicaNum: 2, IdempotencyKey: "flex-replace-replica"}); err == nil {
		t.Fatal("replica expansion was accepted")
	}
	if _, err := service.Replace(ctx, principal, ReplaceInput{ExperimentID: submitted.Experiment.ID, GPUNum: 2, IdempotencyKey: "flex-replace-gpu"}); err == nil {
		t.Fatal("gpu expansion was accepted")
	}
	replaced, err := service.Replace(ctx, principal, ReplaceInput{ExperimentID: submitted.Experiment.ID, IdempotencyKey: "flex-replace"})
	if err != nil {
		t.Fatal(err)
	}
	if !replaced.Submitted || replaced.Experiment == nil || replaced.Experiment.CommitSHA != flexCommit {
		t.Fatalf("replacement = %+v", replaced)
	}
	if replaced.Experiment.ID == submitted.Experiment.ID {
		t.Fatal("replacement reused the original experiment id")
	}
	second, err := service.client.Experiment.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 2 {
		t.Fatalf("experiments = %d", len(second))
	}
}

func newFlexHarness(t *testing.T, reader flexProvider) (*Service, agentauth.Principal, *ent.AgentToken) {
	t.Helper()
	ctx := context.Background()
	client := enttest.Open(t, dialect.SQLite, "file:"+t.Name()+"?mode=memory&cache=shared&_fk=1")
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
		git, git, reader, flexRuntime{}, experiment.ProposalConfig{
			SourceMaxBytes: 1 << 20, AutoDLOnly: true, ResearchShelved: true, FlexDatasetOptional: true,
		},
	))
	repositories := gitrepository.NewService(client, box, publicProber{})
	service := New(true, client, box, repositories, environmentcatalog.NewService(client, nil), datasetcatalog.NewService(client), experiments)
	return service, principal, token
}
