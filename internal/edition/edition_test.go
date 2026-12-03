package edition

import "testing"

func TestParse(t *testing.T) {
	for _, value := range []string{"", "  ", "full", "FULL"} {
		got, err := Parse(value)
		if err != nil || got != Full || got.IsAutoDLTrain() || got.String() != Full {
			t.Fatalf("Parse(%q) = %q, %v", value, got, err)
		}
	}
	got, err := Parse("autodl-train")
	if err != nil || !got.IsAutoDLTrain() || got.String() != AutoDLTrain {
		t.Fatalf("Parse(autodl-train) = %q, %v", got, err)
	}
	if _, err := Parse("lite"); err == nil {
		t.Fatal("Parse accepted an unknown edition")
	}
}

func TestAutoDLTrainHidesResearchAndOtherBackends(t *testing.T) {
	slim, err := Parse(AutoDLTrain)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{
		"get_research_workspace", "update_research_workspace", "get_next_actions",
		"export_research_plan_sync", "close_run", "get_experiment_catalog", "record_experiment_catalog",
		"register_workspace_dataset", "list_workspace_datasets", "remove_workspace_dataset",
		"register_ssh_cloud_node", "rotate_ssh_cloud_node_credential",
		"request_image_bake", "get_image_bake", "list_image_bakes",
		"brand_new_tool",
	} {
		if slim.ExposesTool(tool) {
			t.Fatalf("autodl-train exposed %s", tool)
		}
	}
	for _, tool := range []string{
		"prepare_experiment", "submit_prepared_experiment", "get_experiment",
		"list_artifacts", "read_artifact", "cancel_experiment", "get_project_cost",
		"register_environment", "register_dataset_binding",
	} {
		if !slim.ExposesTool(tool) {
			t.Fatalf("autodl-train hid %s", tool)
		}
	}
	if !FullEdition().ExposesTool("close_run") || !FullEdition().ExposesTool("brand_new_tool") {
		t.Fatal("full edition hid a tool")
	}
	names := AutoDLTrainToolNames()
	if len(names) != 20 {
		t.Fatalf("tool count = %d, want 20: %v", len(names), names)
	}
	if names[0] > names[len(names)-1] {
		t.Fatalf("tool names are not sorted: %v", names)
	}
	for _, backend := range []string{"ssh_cloud", "self_hosted", "local", ""} {
		if slim.AllowsBackend(backend) {
			t.Fatalf("autodl-train allowed backend %q", backend)
		}
	}
	if !slim.AllowsBackend("autodl_elastic") || !slim.AllowsBackend("autodl_private") {
		t.Fatal("autodl-train rejected an AutoDL backend")
	}
	if !Edition(Full).AllowsBackend("ssh_cloud") {
		t.Fatal("full edition rejected Cloud SSH")
	}
}

func TestShelvedPaths(t *testing.T) {
	slim := Edition(AutoDLTrain)
	full := Edition(Full)
	shelved := []string{
		"/api/v1/projects/11111111-1111-1111-1111-111111111111/research",
		"/api/v1/projects/abc/research/close-run",
		"/api/v1/projects/abc/research/plan-sync",
		"/api/v1/projects/abc/experiment-catalog",
		"/api/v1/nodes",
		"/api/v1/node-enrollments",
		"/api/v1/node-enrollments/abc/approve",
		"/api/v1/nodes/sync",
		"/api/v1/node-assignments/abc/source",
		"/api/v1/ssh-cloud-nodes",
		"/api/v1/ssh-cloud-nodes/abc/probe",
		"/api/v1/projects/abc/self-hosted-runtimes",
		"/api/v1/projects/abc/self-hosted-trusted-workspace",
		"/api/v1/projects/abc/image-bakes",
		"/api/v1/projects/abc/image-bakes/bake/confirm",
		"/node/setup",
		"/node/setup?lang=zh",
	}
	open := []string{
		"/healthz",
		"/readyz",
		"/api/v1/version",
		"/api/v1/experiments",
		"/api/v1/experiments/abc",
		"/api/v1/experiments/abc/artifacts",
		"/api/v1/experiments/abc/artifacts/metrics.json",
		"/api/v1/projects/abc/experiment-proposals",
		"/api/v1/projects/abc/cost",
		"/api/v1/provider",
		"/api/v1/provider/deployments/dep/stop",
		"/api/v1/provider/emergency-stop",
		"/api/v1/finance",
		"/api/v1/projects/abc/diagnostics",
		"/api/v1/projects/abc/agent-tokens",
		"/mcp",
		"/docs/agent-mcp.md",
	}
	for _, path := range shelved {
		if !slim.ShelvedPath(path) {
			t.Fatalf("autodl-train left %s open", path)
		}
		if full.ShelvedPath(path) {
			t.Fatalf("full edition shelved %s", path)
		}
	}
	for _, path := range open {
		if slim.ShelvedPath(path) {
			t.Fatalf("autodl-train shelved %s", path)
		}
	}
}

func FullEdition() Edition { return Full }
