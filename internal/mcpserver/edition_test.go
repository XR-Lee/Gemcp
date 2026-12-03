package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	"github.com/XR-Lee/Gemcp/ent/enttest"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/datasetcatalog"
	"github.com/XR-Lee/Gemcp/internal/edition"
	"github.com/XR-Lee/Gemcp/internal/environmentcatalog"
	"github.com/XR-Lee/Gemcp/internal/experiment"
	repositoryservice "github.com/XR-Lee/Gemcp/internal/repository"
	"github.com/XR-Lee/Gemcp/internal/research"
	"github.com/XR-Lee/Gemcp/internal/secrets"
	"github.com/XR-Lee/Gemcp/internal/sshcloud"
	"github.com/XR-Lee/Gemcp/internal/workspacecatalog"
	_ "github.com/mattn/go-sqlite3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAutoDLTrainEditionMCPSurface(t *testing.T) {
	client := enttest.Open(t, dialect.SQLite, "file:mcp-autodl-train?mode=memory&cache=shared&_fk=1")
	defer client.Close()
	ctx := context.Background()
	tenant, err := client.Tenant.Create().SetName("Test").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	project, err := client.Project.Create().
		SetTenantID(tenant.ID).SetName("Project").SetSlug("project").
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
	if _, err := client.AgentToken.Create().
		SetProjectID(project.ID).SetLabel("train-agent").SetPrefix(prefix).
		SetTokenHash(box.Digest("agent-token", rawToken)).SetScopes([]string{"read", "submit", "cancel", "configure"}).Save(ctx); err != nil {
		t.Fatal(err)
	}
	sshConfig := sshcloud.DefaultConfig()
	sshConfig.Enabled = true
	sshService, err := sshcloud.NewService(client, box, sshConfig)
	if err != nil {
		t.Fatal(err)
	}
	handler := New(
		agentauth.NewService(client, box),
		experiment.NewService(client, box, allowCommitVerifier{}, experiment.WithPreparedExperiments(nil, nil, nil, nil, experiment.ProposalConfig{
			AutoDLOnly: true, ResearchShelved: true,
		})),
		"test", nil,
		WithEdition(edition.AutoDLTrain),
		WithConfiguration(repositoryservice.NewService(client, box, stubGitVerifier{}), workspacecatalog.NewService(client), datasetcatalog.NewService(client, datasetcatalog.WithAutoDLOnly(true))),
		WithEnvironments(environmentcatalog.NewService(client, nil)),
		WithResearch(research.NewService(client)),
		WithSSHCloud(sshService),
	).Handler()
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "gemcp-edition-test", Version: "test"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   httpServer.URL,
		HTTPClient: &http.Client{Transport: bearerTransport{token: rawToken, base: http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := edition.AutoDLTrainToolNames()
	if len(tools.Tools) != len(want) {
		t.Fatalf("tool count = %d, want %d", len(tools.Tools), len(want))
	}
	got := map[string]bool{}
	for _, tool := range tools.Tools {
		got[tool.Name] = true
		if tool.Name == "prepare_experiment" && !strings.Contains(tool.Description, "Omit from_node_id") {
			t.Fatalf("prepare description = %s", tool.Description)
		}
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing tool %s", name)
		}
	}
	for _, name := range []string{"close_run", "get_research_workspace", "register_ssh_cloud_node", "request_image_bake", "register_workspace_dataset"} {
		if got[name] {
			t.Fatalf("exposed %s", name)
		}
		rejected, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if callErr == nil && (rejected == nil || !rejected.IsError) {
			t.Fatalf("CallTool(%s) succeeded: %+v", name, rejected)
		}
	}
	usage, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_usage_guide", Arguments: map[string]any{}})
	if err != nil || usage.IsError {
		t.Fatalf("get_usage_guide = %+v, %v", usage, err)
	}
	var usageOutput UsageGuide
	decodeStructured(t, usage.StructuredContent, &usageOutput)
	if !strings.Contains(usageOutput.Markdown, "autodl-train") || strings.Contains(usageOutput.Markdown, "close_run") || !strings.Contains(usageOutput.Markdown, "confirmation digest") {
		t.Fatalf("usage guide = %s", usageOutput.Markdown)
	}
	rejected, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "register_environment", Arguments: map[string]any{
		"name": "cpu", "backend": "ssh_cloud", "image_uuid": "host",
	}})
	if err == nil && (rejected == nil || !rejected.IsError) {
		t.Fatalf("register_environment(ssh_cloud) = %+v, %v", rejected, err)
	}
	message := ""
	if err != nil {
		message = err.Error()
	} else if rejected != nil {
		for _, content := range rejected.Content {
			if text, ok := content.(*mcp.TextContent); ok {
				message += text.Text
			}
		}
	}
	if !strings.Contains(message, "autodl-train") && !strings.Contains(message, "disabled") {
		t.Fatalf("ssh environment rejection = %q", message)
	}
}
