package mcpserver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/XR-Lee/Gemcp/ent/enttest"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/datasetcatalog"
	"github.com/XR-Lee/Gemcp/internal/edition"
	"github.com/XR-Lee/Gemcp/internal/environmentcatalog"
	"github.com/XR-Lee/Gemcp/internal/execution"
	"github.com/XR-Lee/Gemcp/internal/experiment"
	"github.com/XR-Lee/Gemcp/internal/flex"
	"github.com/XR-Lee/Gemcp/internal/provider"
	repositoryservice "github.com/XR-Lee/Gemcp/internal/repository"
	"github.com/XR-Lee/Gemcp/internal/secrets"
	_ "github.com/mattn/go-sqlite3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFlexManageMCPKeepsTheSpendGates(t *testing.T) {
	ctx := context.Background()
	client := enttest.Open(t, dialect.SQLite, "file:mcp-flex-manage?mode=memory&cache=shared&_fk=1")
	defer client.Close()
	tenant, err := client.Tenant.Create().SetName("Test").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	project, err := client.Project.Create().
		SetTenantID(tenant.ID).SetName("Train").SetSlug("train").
		SetMonthlyBudgetMilli(100000).SetMaxExperimentMilli(20000).SetMaxRuntimeSeconds(3600).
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
	rawToken, prefix, err := secrets.RandomToken("gmc", 32)
	if err != nil {
		t.Fatal(err)
	}
	token, err := client.AgentToken.Create().
		SetProjectID(project.ID).SetLabel("flex-agent").SetPrefix(prefix).
		SetTokenHash(box.Digest("agent-token", rawToken)).SetScopes([]string{"read", "submit", "cancel"}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	git := &flexManageGit{archive: flexManageArchive(t)}
	experiments := experiment.NewService(client, box, git, experiment.WithPreparedExperiments(
		git, git, flexManageProvider{}, flexManageRuntime{}, experiment.ProposalConfig{
			SourceMaxBytes: 1 << 20, AutoDLOnly: true, ResearchShelved: true, FlexDatasetOptional: true,
		},
	))
	stock := &flexManageStock{snapshot: flex.StockSnapshot{Source: "fixture", Offers: []flex.StockOffer{
		{Region: "westDC2", GPUName: "RTX 4090", Idle: 2, Total: 2, PriceMilli: 3200, PriceQuoted: true},
	}}}
	flexService := flex.New(true, client, box, repositoryservice.NewService(client, box, flexManageProber{}), environmentcatalog.NewService(client, nil), datasetcatalog.NewService(client), experiments)
	flexService.SetStockReader(stock)
	handler := New(
		agentauth.NewService(client, box), experiments, "test", nil,
		WithEdition(edition.AutoDLTrain), WithFlex(flexService),
	).Handler()
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "gemcp-flex-manage", Version: "test"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: httpServer.URL, HTTPClient: &http.Client{Transport: bearerTransport{token: rawToken, base: http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	if !names["run_flex_training"] || !names["replace_flex_training"] {
		t.Fatalf("flex tools missing: %v", names)
	}
	for _, forbidden := range []string{"set_flex_lease", "clear_flex_lease", "update_flex_lease"} {
		if names[forbidden] {
			t.Fatalf("agent can set a lease via %s", forbidden)
		}
	}

	optionsResult := callIssue5Tool(t, ctx, session, "get_project_options", map[string]any{})
	var options experiment.ProjectOptions
	decodeStructured(t, optionsResult.StructuredContent, &options)
	if options.FlexLease == nil || options.FlexLease.Present {
		t.Fatalf("missing lease was omitted or present: %+v", options.FlexLease)
	}
	if options.ElasticStock == nil || options.ElasticStock.Source != "fixture" || len(options.ElasticStock.Offers) != 1 || !options.ElasticStock.Offers[0].PriceQuoted {
		t.Fatalf("stock = %+v", options.ElasticStock)
	}

	noLease := callFlex(t, ctx, session, "run_flex_training", flexRunArgs("flex-mcp-no-lease"))
	if noLease.Submitted || noLease.Reason != "no_lease" || noLease.Proposal == nil {
		t.Fatalf("no lease = %+v", noLease)
	}
	if count, err := client.Experiment.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("experiments after no lease = %d %v", count, err)
	}

	lease := flex.Lease{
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
	leasedOptions := callIssue5Tool(t, ctx, session, "get_project_options", map[string]any{})
	decodeStructured(t, leasedOptions.StructuredContent, &options)
	if options.FlexLease == nil || !options.FlexLease.Present || options.FlexLease.PriceToMilli != 3600 || len(options.FlexLease.Regions) != 2 {
		t.Fatalf("lease boundaries = %+v", options.FlexLease)
	}

	stock.snapshot = flex.StockSnapshot{Source: "fixture", Offers: []flex.StockOffer{
		{Region: "westDC2", GPUName: "RTX 4090", Idle: 0, Total: 2, PriceMilli: 3600, PriceQuoted: true},
		{Region: "westDC3", GPUName: "RTX 4090", Idle: 0, Total: 2, PriceMilli: 3600, PriceQuoted: true},
	}}
	noStock := callFlex(t, ctx, session, "run_flex_training", flexRunArgs("flex-mcp-no-stock"))
	if noStock.Submitted || noStock.Reason != "no_stock" || noStock.Stock == nil {
		t.Fatalf("no stock = %+v", noStock)
	}
	if count, err := client.Experiment.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("experiments after no stock = %d %v", count, err)
	}

	stock.snapshot.Offers[1].Idle = 2
	swapped := callFlex(t, ctx, session, "run_flex_training", flexRunArgs("flex-mcp-swap"))
	if !swapped.Submitted || !swapped.RegionSwapped || swapped.Region != "westDC3" || !strings.Contains(swapped.ConfirmationSummary, "westDC3") {
		t.Fatalf("swap = %+v", swapped)
	}
	audits, err := client.AuditEvent.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, audit := range audits {
		if audit.Action == "flex.auto_confirmed" && audit.Metadata["region"] == "westDC3" && audit.Metadata["requested_region"] == "westDC2" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatal("swap was not written to flex.auto_confirmed")
	}

	lease.ImageUUIDs = []string{"image-other"}
	encoded, err = lease.Map()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := token.Update().SetFlexLease(encoded).Save(ctx); err != nil {
		t.Fatal(err)
	}
	outside := callFlex(t, ctx, session, "run_flex_training", flexRunArgs("flex-mcp-outside"))
	if outside.Submitted || outside.Reason != "image_not_allowed" || outside.Proposal == nil || outside.Proposal.ConfirmationDigest == "" {
		t.Fatalf("outside lease = %+v", outside)
	}
}

func callFlex(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, arguments map[string]any) flex.RunResult {
	t.Helper()
	result := callIssue5Tool(t, ctx, session, name, arguments)
	var output flex.RunResult
	decodeStructured(t, result.StructuredContent, &output)
	return output
}

func flexRunArgs(key string) map[string]any {
	return map[string]any{
		"repository_url": "https://github.com/octocat/Hello-World", "ref": "main",
		"argv": []string{"python", "train.py"}, "image_uuid": "image-0123abcd", "region": "westDC2",
		"gpu_name": "RTX 4090", "price_to_milli": 1, "idempotency_key": key,
	}
}

type flexManageStock struct {
	snapshot flex.StockSnapshot
}

func (s *flexManageStock) PublicElasticStock(context.Context, int, []string, int64) (flex.StockSnapshot, error) {
	if s.snapshot.Offers == nil {
		s.snapshot.Offers = []flex.StockOffer{}
	}
	return s.snapshot, nil
}

type flexManageProber struct{}

func (flexManageProber) ProbePublicHTTPS(context.Context, string) error { return nil }
func (flexManageProber) VerifyAccess(context.Context, repositoryservice.FetchAuth) error {
	return nil
}
func (flexManageProber) VerifyCommit(context.Context, repositoryservice.FetchAuth, string) error {
	return nil
}

type flexManageGit struct{ archive []byte }

func (g *flexManageGit) VerifyCommit(context.Context, int, string) error { return nil }
func (g *flexManageGit) ResolveRef(context.Context, int, string) (string, error) {
	return "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil
}
func (g *flexManageGit) ArchiveCommit(context.Context, int, string, int64) (repositoryservice.Archive, error) {
	return flexManageArchiveReader{data: append([]byte(nil), g.archive...)}, nil
}

type flexManageArchiveReader struct{ data []byte }

func (a flexManageArchiveReader) Open() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(a.data)), nil
}
func (a flexManageArchiveReader) Close() error     { return nil }
func (a flexManageArchiveReader) SizeBytes() int64 { return int64(len(a.data)) }

type flexManageProvider struct{}

func (flexManageProvider) QueryResources(context.Context, int, string) (provider.ResourceSnapshot, error) {
	return provider.ResourceSnapshot{
		Provider: provider.Summary{Name: "elastic", Backend: "elastic", Status: "active"},
		GPUStock: []provider.GPUStock{
			{Name: "RTX 4090", Region: "westDC2", Idle: 2, Total: 2},
			{Name: "RTX 4090", Region: "westDC3", Idle: 2, Total: 2},
		},
	}, nil
}

type flexManageRuntime struct{}

func (flexManageRuntime) Status(context.Context) (execution.RuntimeStatus, error) {
	return execution.RuntimeStatus{SchedulerEnabled: true, SchedulerHealthy: true, WatchdogHealthy: true, PublicURLConfigured: true, PublicURLHTTPS: true, GlobalConcurrency: 1}, nil
}

func flexManageArchive(t *testing.T) []byte {
	t.Helper()
	var result bytes.Buffer
	gzipWriter := gzip.NewWriter(&result)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.WriteHeader(&tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}); err != nil {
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
