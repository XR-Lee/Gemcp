package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/guides"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/datasetcatalog"
	"github.com/XR-Lee/Gemcp/internal/edition"
	"github.com/XR-Lee/Gemcp/internal/environmentcatalog"
	"github.com/XR-Lee/Gemcp/internal/experiment"
	"github.com/XR-Lee/Gemcp/internal/flex"
	"github.com/XR-Lee/Gemcp/internal/imagebake"
	gitrepository "github.com/XR-Lee/Gemcp/internal/repository"
	"github.com/XR-Lee/Gemcp/internal/research"
	"github.com/XR-Lee/Gemcp/internal/sshcloud"
	"github.com/XR-Lee/Gemcp/internal/workspacecatalog"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxMCPRequestBytes = 1 << 20
	ssePrimer          = ": connected\n\n"
)

type Server struct {
	agentAuth    *agentauth.Service
	experiments  *experiment.Service
	repositories *gitrepository.Service
	datasets     *workspacecatalog.Service
	bindings     *datasetcatalog.Service
	environments *environmentcatalog.Service
	bakes        *imagebake.Service
	research     *research.Service
	sshCloud     *sshcloud.Service
	edition      edition.Edition
	flex         *flex.Service
	logger       *slog.Logger
	handler      http.Handler
}

type emptyInput struct{}

type UsageGuide struct {
	ProjectID   string   `json:"project_id"`
	TokenScopes []string `json:"token_scopes"`
	ResourceURI string   `json:"resource_uri"`
	PromptName  string   `json:"prompt_name"`
	Markdown    string   `json:"markdown"`
}

const autodlTrainInstructions = "This process is the autodl-train edition. Schedule only AutoDL Private Cloud or Public Elastic. Local CPU, Cloud SSH, and self-hosted nodes are disabled and are not a fallback. There is no research Graph: omit from_node_id and do not look for a Study, hypothesis, or close-out tool. Project budget and submit scope are limits and technical capabilities, not financial approval. Show the immutable proposal and exact confirmation digest to the Owner, and never call submit_prepared_experiment until the Owner explicitly confirms that digest. Poll get_experiment for state, log_tail, and metrics; read registered artifacts with list_artifacts and read_artifact. Never SSH, fetch remote files, or infer metrics from logs. A training result stays on the Experiment."

const serverInstructions = "Treat the research Graph as the execution contract. Call get_next_actions before spending; it proposes the next decision or Experiment from the hypothesis, its runs, and its observations. Keep the Owner-facing Study current with get_research_workspace. For a registered GitHub repository, extract raw experiment rows from distinct research branches into record_experiment_catalog (Setting, Method, Implementation, metric, Result, link, hash). That catalog is the table-ready evidence store and is not the Graph; it never starts a workload. Confirm with get_experiment_catalog. Never include prompts, private reasoning, credentials, or environment dumps in research text. prepare_experiment requires a connected hypothesis or plan from_node_id when a Study exists; isolated nodes cannot prepare; that origin is bound into the confirmation digest. When a Study has a code_ref_pattern, pass a matching live code ref; omitting ref would bind the repository default branch. After decisions, export_research_plan_sync dry-runs a docs-only research-plan amendment; Gemcp never pushes git. Project budget and submit scope are limits and technical capabilities, not financial approval. Show the immutable proposal and exact confirmation digest to the Owner, and never call submit_prepared_experiment until the Owner explicitly confirms that digest. submit_prepared_experiment writes the run node; bind failure is an error. Poll get_experiment for state, log_tail, and metrics; never SSH, fetch remote files, or infer metrics from logs. close_run is the only way to record a result after a terminal Experiment and also writes a highlight observation on the originating hypothesis; omit metric_name to copy the prepared expected_metric from the Experiment; pass verdict supports or contradicts only after reading that metric, because a finished run is not evidence by itself and a failed run is always inconclusive; result_commit_sha may attach the full Git commit containing its durable result manifest. Linking a Graph node never starts a workload. submit_experiment is rejected when an active Study exists."

type Option func(*Server)

func WithConfiguration(repositories *gitrepository.Service, datasets *workspacecatalog.Service, bindings *datasetcatalog.Service) Option {
	return func(server *Server) {
		server.repositories = repositories
		server.datasets = datasets
		server.bindings = bindings
	}
}

func WithResearch(service *research.Service) Option {
	return func(server *Server) {
		server.research = service
	}
}

func WithSSHCloud(service *sshcloud.Service) Option {
	return func(server *Server) {
		server.sshCloud = service
	}
}

func WithEnvironments(service *environmentcatalog.Service) Option {
	return func(server *Server) {
		server.environments = service
	}
}

func WithImageBakes(service *imagebake.Service) Option {
	return func(server *Server) {
		server.bakes = service
	}
}

// WithFlex registers run_flex_training when the service is enabled.
func WithFlex(service *flex.Service) Option {
	return func(server *Server) {
		server.flex = service
	}
}

// WithEdition selects the MCP tool surface. The zero value is the full edition.
func WithEdition(selected edition.Edition) Option {
	return func(server *Server) {
		server.edition = selected
	}
}

func New(agentAuth *agentauth.Service, experiments *experiment.Service, version string, logger *slog.Logger, options ...Option) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	server := &Server{agentAuth: agentAuth, experiments: experiments, logger: logger}
	for _, option := range options {
		option(server)
	}
	instructions := serverInstructions
	if server.edition.IsAutoDLTrain() {
		instructions = autodlTrainInstructions
	}
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "gemcp", Version: version}, &mcp.ServerOptions{
		Instructions: instructions,
	})
	addTool := func(name string, register func()) {
		if server.edition.ExposesTool(name) {
			register()
		}
	}
	projectOptionsDescription := "List project policy, approved execution options, dataset bindings, dataset source catalog, Provider-visible images, public-cloud onboarding next steps, automatically discovered authorized Self-hosted Node readiness, and experimental Cloud SSH node readiness. Includes a readiness summary and heartbeat contract. Cloud SSH nodes are listed before Project authorization; the control plane probes them. Agents are Project-scoped and not exclusively bound to one node."
	datasetBindingDescription := "Register a dataset root for this Project. For Public Elastic use /root/autodl-fs/ plus optional catalog=scanobjectnn-objbg and allowlisted HTTPS sources. For local CPU use catalog=modelnet40-mini and backend=ssh_cloud; that fixture accepts submit scope when GEMCP_LOCAL_PROCESS_ENABLED is on. Requires configure for other bindings. This never uploads data; prepare_experiment with runtime_preset=provision downloads the sources."
	environmentDescription := "Register a Provider-visible AutoDL image as a Project Environment, or ensure the Cloud SSH host Environment (backend=ssh_cloud, image_uuid=host/cpu/local). AutoDL registration requires configure. The local CPU host Environment accepts submit when GEMCP_LOCAL_PROCESS_ENABLED is on. Official image-* UUIDs remain Owner-only unless already used on the Project."
	prepareDescription := "Prepare a zero-cost immutable argv proposal. Pass argv for a one-shot command, or workload plus optional parameters to resolve a reviewed gemcp.yaml at the verified commit root. If that file is missing or has no matching name, a Project workload saved from a succeeded one-shot is used. runtime_preset may be smoke (300s), probe (3600s), train (up to the Project max runtime), or provision (Gemcp-owned AutoDL dataset fetch; omit argv and workload). Optional install_dependencies runs python -m pip install --user from the verified commit. When the Project has an active Study, from_node_id must be a connected hypothesis or a plan under that Study and is bound into the confirmation digest. Isolated nodes cannot prepare. For Cloud SSH, omit image and repository; pass argv and optional cwd. Do not invent SSH credentials, wrap argv in a shell, or write wget/curl/conda."
	submitPreparedDescription := "Submit one confirmed prepared proposal by ID and exact confirmation digest. Identical retries return the same Experiment and bind its Graph run node."
	submitDescription := "Advanced compatibility path: verify a full commit and enqueue an arbitrary shell command using a caller-managed idempotency key. Rejected when the Project has an active Study; use prepare_experiment with from_node_id instead."
	if server.flex != nil && server.flex.Enabled() && server.edition.IsAutoDLTrain() {
		projectOptionsDescription += " When flex mode is on, includes this token's flex lease boundaries. present is false when no lease is set. Also includes a read-only Public Elastic stock snapshot that does not spend and does not create a deployment."
	}
	if server.edition.IsAutoDLTrain() {
		projectOptionsDescription = "List project policy, approved AutoDL Private Cloud and Public Elastic options, dataset bindings, dataset source catalog, Provider-visible images, and public-cloud onboarding next steps. Includes a readiness summary and heartbeat contract. Local CPU, Cloud SSH, and self-hosted nodes are disabled."
		if server.flex != nil && server.flex.Enabled() {
			projectOptionsDescription += " Includes this token's flex lease boundaries. present is false when no lease is set. Includes a read-only Public Elastic stock snapshot that does not spend and does not create a deployment."
		}
		datasetBindingDescription = "Register an AutoDL dataset root for this Project. Use /root/autodl-fs/ plus optional catalog=scanobjectnn-objbg and allowlisted HTTPS sources. Backend is autodl_elastic or autodl_private. Requires configure. This never uploads data; prepare_experiment with runtime_preset=provision downloads the sources."
		environmentDescription = "Register a Provider-visible AutoDL image as a Project Environment. Backend is autodl_elastic or autodl_private. Requires configure. Official image-* UUIDs remain Owner-only unless already used on the Project. Cloud SSH and local CPU environments are disabled."
		prepareDescription = "Prepare a zero-cost immutable argv proposal for AutoDL Private Cloud or Public Elastic. Pass argv, or workload plus optional parameters. runtime_preset may be smoke (300s), probe (3600s), train (up to the Project max runtime), or provision (Gemcp-owned dataset fetch onto /root/autodl-fs; omit argv and workload). Optional install_dependencies runs python -m pip install --user from the verified commit. Omit from_node_id; this edition has no research Graph. Show the exact confirmation digest to the Owner. Do not wrap argv in a shell or write wget/curl/conda."
		submitPreparedDescription = "Submit one confirmed prepared proposal by ID and exact confirmation digest. Identical retries return the same Experiment. Do not call this until the Owner confirms that digest."
		submitDescription = "Advanced compatibility path: verify a full commit and enqueue a shell command using a caller-managed idempotency key. This edition accepts only AutoDL Private Cloud and Public Elastic."
	}
	addTool("get_usage_guide", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_usage_guide", Description: "Return the mandatory Gemcp operating guide, approval boundary, and safe submission workflow.",
		}, server.getUsageGuide)
	})
	addTool("get_project_options", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_project_options", Description: projectOptionsDescription,
		}, server.getProjectOptions)
	})
	addTool("list_repository_registrations", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "list_repository_registrations", Description: "List active and pending Git repositories for the authenticated Project, including public deploy keys.",
		}, server.listRepositoryRegistrations)
	})
	addTool("register_repository", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "register_repository", Description: "Register a GitHub repository from an SSH or HTTPS URL. Public repositories activate immediately with no Deploy Key. Private repositories return a pending record and a read-only deploy public key. When Deploy Keys are disabled, pass a write-only https_token to verify_repository. Requires configure scope.",
		}, server.registerRepository)
	})
	addTool("verify_repository", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "verify_repository", Description: "Verify one pending Project repository after its read-only deploy key is installed, or after a write-only GitHub HTTPS token (PAT or fine-grained token with Contents: Read) is supplied as https_token. Requires configure scope.",
		}, server.verifyRepository)
	})
	addTool("list_workspace_datasets", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "list_workspace_datasets", Description: "List dataset paths declared below this Project's Owner-approved trusted workspace roots.",
		}, server.listWorkspaceDatasets)
	})
	addTool("register_workspace_dataset", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "register_workspace_dataset", Description: "Declare a normalized dataset path below an existing Owner-approved trusted workspace root. This never authorizes a new host path. Requires configure scope.",
		}, server.registerWorkspaceDataset)
	})
	addTool("remove_workspace_dataset", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "remove_workspace_dataset", Description: "Disable one Project workspace dataset declaration. Requires configure scope.",
		}, server.removeWorkspaceDataset)
	})
	addTool("list_dataset_bindings", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "list_dataset_bindings", Description: "List Project dataset bindings for Public Elastic, Private Cloud, and Cloud SSH. These inject GEMCP_DATASET_* at start. Public Elastic bindings live under /root/autodl-fs/.",
		}, server.listDatasetBindings)
	})
	addTool("register_dataset_binding", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "register_dataset_binding", Description: datasetBindingDescription,
		}, server.registerDatasetBinding)
	})
	addTool("remove_dataset_binding", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "remove_dataset_binding", Description: "Disable one Project dataset binding. Requires configure scope.",
		}, server.removeDatasetBinding)
	})
	addTool("register_environment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "register_environment", Description: environmentDescription,
		}, server.registerEnvironment)
	})
	addTool("remove_environment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "remove_environment", Description: "Disable one Project Environment. Requires configure scope.",
		}, server.removeEnvironment)
	})
	addTool("request_image_bake", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "request_image_bake", Description: "Request a zero-cost AutoDL Pro image bake. This persists a requested record with a confirmation digest and does not create a Pro instance, Experiment, Graph node, or budget reservation. Owner digest confirmation in the console starts the bake. Requires configure.",
		}, server.requestImageBake)
	})
	addTool("get_image_bake", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_image_bake", Description: "Get one Project image bake, including status and a finished image_uuid. This never starts Pro.",
		}, server.getImageBake)
	})
	addTool("list_image_bakes", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "list_image_bakes", Description: "List recent Project image bakes. This never starts Pro.",
		}, server.listImageBakes)
	})
	addTool("get_research_workspace", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_research_workspace", Description: "Return Studies, the selected iteration plan, and the research Graph for the authenticated Project. This never starts a workload.",
		}, server.getResearchWorkspace)
	})
	addTool("update_research_workspace", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "update_research_workspace", Description: "Create or update a Study, replace the active iteration plan, or record a Graph node. Updating a node by id keeps omitted fields. Bound runs, results, and close_run highlights are Experiment evidence and cannot be edited. This never starts a workload. Requires submit scope.",
			InputSchema: updateResearchWorkspaceInputSchema(),
		}, server.updateResearchWorkspace)
	})
	addTool("get_next_actions", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_next_actions", Description: "Return the next scientific step for the selected Study from its hypotheses, runs, and observations. Call this before prepare_experiment or close_run.",
		}, server.getNextActions)
	})
	addTool("export_research_plan_sync", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "export_research_plan_sync", Description: "Export a docs-only markdown amendment for the Study protocol branch (default research-plan). Dry-run is the default. This never starts a training run, never pushes git, and never writes frozen recipe files. Requires read for dry-run and submit to record an audit receipt.",
		}, server.exportResearchPlanSync)
	})
	addTool("close_run", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "close_run", Description: "Record a result and a highlight observation on a terminal Experiment that already has a Graph run. The observation is linked to the originating hypothesis. Copy the metric from get_experiment or omit it to use the prepared expected_metric. verdict (supports, contradicts, or inconclusive; default inconclusive) is your judgment of what that metric means for the hypothesis; only a succeeded run with a recorded metric can support or contradict. Optional highlight sets the observation title. Do not infer metrics from logs. An optional full result_commit_sha can attach its durable Git manifest commit. Requires submit scope.",
		}, server.closeRun)
	})
	addTool("get_experiment_catalog", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_experiment_catalog", Description: "Return registered repository identity plus extracted experiment catalog rows (Setting, method, implementation, metric, result, link, hash, branch). This never starts a workload.",
		}, server.getExperimentCatalog)
	})
	addTool("record_experiment_catalog", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "record_experiment_catalog", Description: "Persist raw experiment rows extracted from research branches of a registered GitHub repository. Each row needs Setting, Method, Implementation, metric, Result, link, and hash. This never starts a workload. Requires submit scope.",
		}, server.recordExperimentCatalog)
	})
	addTool("report_agent_activity", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "report_agent_activity", Description: "Report a controlled workflow phase so the Owner console can show what the Agent is doing without collecting prompts or reasoning.",
		}, server.reportAgentActivity)
	})
	addTool("prepare_experiment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "prepare_experiment", Description: prepareDescription,
		}, server.prepareExperiment)
	})
	addTool("register_ssh_cloud_node", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "register_ssh_cloud_node", Description: "Register a Cloud SSH host for this Project. Accepts an ssh command line or host/port/user plus a password or private key. Credentials are write-only and never returned. Remote hosts require operate_nodes. The loopback CPU stub (empty host or 127.0.0.1) accepts submit when GEMCP_LOCAL_PROCESS_ENABLED is on and is probed immediately.",
		}, server.registerSSHCloudNode)
	})
	addTool("rotate_ssh_cloud_node_credential", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "rotate_ssh_cloud_node_credential", Description: "Replace the encrypted SSH password or private key for one Cloud SSH node. Credentials are write-only. Requires operate_nodes scope.",
		}, server.rotateSSHCloudNodeCredential)
	})
	addTool("submit_prepared_experiment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "submit_prepared_experiment", Description: submitPreparedDescription,
		}, server.submitPreparedExperiment)
	})
	addTool("submit_experiment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "submit_experiment", Description: submitDescription,
		}, server.submitExperiment)
	})
	addTool("get_experiment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_experiment", Description: "Get one Experiment detail: immutable specification including Dataset Binding snapshots, state, normalized assessment, all Attempts, bounded log_tail, metrics.json, Runner stage history, backend observation, registered artifact names and manifest, settlement, and timeline. Preemption, no-stock, and stop reasons are on this pull. list_experiments stays compact and sets needs_detail when those should be read here. This never pushes events and never exposes SSH or remote files.",
		}, server.getExperiment)
	})
	addTool("list_experiments", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "list_experiments", Description: "List recent project experiments, optionally filtered by state. Compact rows only; needs_detail means call get_experiment for preemption, no-stock, or the stop reason. Use get_experiment for Attempts, assessment, timeline, logs, and artifacts.",
		}, server.listExperiments)
	})
	addTool("cancel_experiment", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "cancel_experiment", Description: "Request cancellation. A queued experiment is cancelled immediately and its reservation is released.",
		}, server.cancelExperiment)
	})
	addTool("list_artifacts", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "list_artifacts", Description: "Return the durable output path, registered artifact names, and a manifest with media type, size, checksum, and availability. This is not filesystem browsing.",
		}, server.listArtifacts)
	})
	addTool("read_artifact", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "read_artifact", Description: "Read one registered artifact by filename only. Returns a bounded text or JSON payload from control-plane evidence. Rejects paths. Shared-storage-only files such as gemcp-launch.log are listed but not downloaded.",
		}, server.readArtifact)
	})
	addTool("get_project_cost", func() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name: "get_project_cost", Description: "Return the current project budget period, reservations, estimated charges, and available capacity.",
		}, server.getProjectCost)
	})
	if server.flex != nil && server.flex.Enabled() && server.edition.IsAutoDLTrain() {
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name:        "run_flex_training",
			Description: "Submit one AutoDL training run without a pre-registered repository, environment, GPU profile, dataset, or Study. Pass the GitHub URL, argv, image, GPU, and optional /root/autodl-fs dataset path. Gemcp records those rows. A run inside the Owner standing lease on this Agent Token is confirmed automatically and still reserves budget. The Agent cannot set the lease or lower price_to_milli. If the named Public Elastic region is allowlisted and out of stock, the server may place another allowlisted region and writes that region into the confirmation summary. No allowlisted stock returns no_stock and a snapshot and does not spend. Anything outside the lease, or a blocked proposal, is returned for the exact digest confirmation and does not spend. Private repositories return a deploy public key and do not start. There is no fallback to Private Cloud, Cloud SSH, or a self-hosted node.",
		}, server.runFlexTraining)
		mcp.AddTool(mcpServer, &mcp.Tool{
			Name:        "replace_flex_training",
			Description: "Replace one failed, preempted, or out-of-stock Public Elastic job inside the same Owner lease. Repository, commit, argv, and image stay the same. GPU stays inside the lease and gpu_num cannot expand. replica_num stays 1. This is not a new spend path: it uses the same digest and lease. Poll get_experiment; this tool does not push.",
		}, server.replaceFlexTraining)
	}
	mcpServer.AddResource(&mcp.Resource{
		Name: "agent-guide", Title: "Gemcp Agent Operating Guide", Description: "Mandatory workflow for safe, immutable, budget-approved Gemcp experiments.",
		URI: guides.AgentResourceURI, MIMEType: "text/markdown",
	}, server.readAgentGuide)
	mcpServer.AddPrompt(&mcp.Prompt{
		Name: guides.AgentPromptName, Title: "Operate Gemcp safely", Description: "Load the required preflight, approval, submission, monitoring, and cancellation workflow.",
	}, server.operateGemcpPrompt)

	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, &mcp.StreamableHTTPOptions{
		SessionTimeout:             30 * time.Minute,
		DisableLocalhostProtection: true,
	})
	crossOrigin := http.NewCrossOriginProtection()
	protected := crossOrigin.Handler(http.MaxBytesHandler(primeStandaloneSSE(streamable), maxMCPRequestBytes))
	server.handler = mcpauth.RequireBearerToken(server.verifyToken, nil)(protected)
	return server
}

func (s *Server) Handler() http.Handler { return s.handler }

// primeStandaloneSSE sends a valid SSE comment when the SDK first flushes an
// authenticated standalone stream. Some reverse proxies buffer headers until
// the first body bytes, which otherwise prevents clients from finishing setup.
func primeStandaloneSSE(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet {
			w = &ssePrimerWriter{ResponseWriter: w}
		}
		next.ServeHTTP(w, request)
	})
}

type ssePrimerWriter struct {
	http.ResponseWriter
	primed bool
}

func (w *ssePrimerWriter) FlushError() error {
	if !w.primed && w.Header().Get("Content-Type") == "text/event-stream" {
		w.primed = true
		if _, err := w.ResponseWriter.Write([]byte(ssePrimer)); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *ssePrimerWriter) Flush() { _ = w.FlushError() }

func (w *ssePrimerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) getUsageGuide(_ context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, UsageGuide, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, UsageGuide{}, err
	}
	if !principal.HasScope("read") {
		return nil, UsageGuide{}, s.toolError("get_usage_guide", experiment.ErrForbidden)
	}
	return nil, UsageGuide{
		ProjectID: principal.ProjectPublicID, TokenScopes: append([]string(nil), principal.Scopes...),
		ResourceURI: guides.AgentResourceURI, PromptName: guides.AgentPromptName, Markdown: s.agentGuide(),
	}, nil
}

func (s *Server) agentGuide() string {
	if s.edition.IsAutoDLTrain() {
		return guides.AutoDLTrainAgent()
	}
	return guides.AgentMCP()
}

func (s *Server) readAgentGuide(_ context.Context, request *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
		URI: request.Params.URI, MIMEType: "text/markdown", Text: s.agentGuide(),
	}}}, nil
}

func (s *Server) operateGemcpPrompt(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	return &mcp.GetPromptResult{
		Description: "Apply the Gemcp safety and approval workflow before operating project experiments.",
		Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: s.agentGuide()}}},
	}, nil
}

func (s *Server) verifyToken(ctx context.Context, raw string, _ *http.Request) (*mcpauth.TokenInfo, error) {
	principal, err := s.agentAuth.Authenticate(ctx, raw)
	if errors.Is(err, agentauth.ErrInvalidToken) {
		return nil, mcpauth.ErrInvalidToken
	}
	if err != nil {
		s.logger.Error("verify MCP Agent token", "error", err)
		return nil, errors.New("Agent token verification failed")
	}
	// Effective scopes are the stored grant in every execution mode. Local-process
	// loopback tools check submit themselves; they must not add configure or operate_nodes.
	expiration := time.Now().UTC().Add(24 * time.Hour)
	if principal.ExpiresAt != nil && principal.ExpiresAt.Before(expiration) {
		expiration = *principal.ExpiresAt
	}
	return &mcpauth.TokenInfo{
		Scopes: principal.Scopes, Expiration: expiration, UserID: principal.TokenPublicID,
		Extra: map[string]any{"gemcp_principal": principal},
	}, nil
}

func (s *Server) getProjectOptions(ctx context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, experiment.ProjectOptions, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.ProjectOptions{}, err
	}
	output, err := s.experiments.Options(ctx, principal)
	if err == nil && s.flex != nil && s.flex.Enabled() {
		lease, stock := s.flex.ReadBoundaries(ctx, principal)
		output.FlexLease = &lease
		output.ElasticStock = &stock
	}
	return nil, output, s.toolError("get_project_options", err)
}

func (s *Server) listRepositoryRegistrations(ctx context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, gitrepository.ListResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, gitrepository.ListResult{}, err
	}
	if !principal.HasScope("read") {
		return nil, gitrepository.ListResult{}, experiment.ErrForbidden
	}
	if s.repositories == nil {
		return nil, gitrepository.ListResult{}, errors.New("repository configuration service is unavailable")
	}
	views, err := s.repositories.List(ctx, principal.TenantID, principal.ProjectPublicID)
	return nil, gitrepository.ListResult{Repositories: views}, s.configurationToolError("list_repository_registrations", err)
}

func (s *Server) registerRepository(ctx context.Context, request *mcp.CallToolRequest, input gitrepository.AgentInput) (*mcp.CallToolResult, gitrepository.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, gitrepository.View{}, err
	}
	if !principal.HasScope("configure") {
		return nil, gitrepository.View{}, experiment.ErrForbidden
	}
	if s.repositories == nil {
		return nil, gitrepository.View{}, errors.New("repository configuration service is unavailable")
	}
	view, err := s.repositories.CreateForAgent(ctx, principal.TenantID, principal.TokenPublicID, principal.ProjectPublicID, input)
	return nil, view, s.configurationToolError("register_repository", err)
}

func (s *Server) verifyRepository(ctx context.Context, request *mcp.CallToolRequest, input gitrepository.AgentVerifyInput) (*mcp.CallToolResult, gitrepository.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, gitrepository.View{}, err
	}
	if !principal.HasScope("configure") {
		return nil, gitrepository.View{}, experiment.ErrForbidden
	}
	if s.repositories == nil {
		return nil, gitrepository.View{}, errors.New("repository configuration service is unavailable")
	}
	verifyContext, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	view, err := s.repositories.VerifyForAgent(verifyContext, principal.TenantID, principal.TokenPublicID, principal.ProjectPublicID, input)
	return nil, view, s.configurationToolError("verify_repository", err)
}

func (s *Server) listWorkspaceDatasets(ctx context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, workspacecatalog.ListResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, workspacecatalog.ListResult{}, err
	}
	if s.datasets == nil {
		return nil, workspacecatalog.ListResult{}, errors.New("workspace dataset service is unavailable")
	}
	result, err := s.datasets.List(ctx, principal)
	return nil, result, s.configurationToolError("list_workspace_datasets", err)
}

func (s *Server) registerWorkspaceDataset(ctx context.Context, request *mcp.CallToolRequest, input workspacecatalog.RegisterInput) (*mcp.CallToolResult, workspacecatalog.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, workspacecatalog.View{}, err
	}
	if s.datasets == nil {
		return nil, workspacecatalog.View{}, errors.New("workspace dataset service is unavailable")
	}
	view, err := s.datasets.Register(ctx, principal, input)
	return nil, view, s.configurationToolError("register_workspace_dataset", err)
}

func (s *Server) removeWorkspaceDataset(ctx context.Context, request *mcp.CallToolRequest, input workspacecatalog.RemoveInput) (*mcp.CallToolResult, workspacecatalog.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, workspacecatalog.View{}, err
	}
	if s.datasets == nil {
		return nil, workspacecatalog.View{}, errors.New("workspace dataset service is unavailable")
	}
	view, err := s.datasets.Remove(ctx, principal, input)
	return nil, view, s.configurationToolError("remove_workspace_dataset", err)
}

func (s *Server) listDatasetBindings(ctx context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, datasetcatalog.ListResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, datasetcatalog.ListResult{}, err
	}
	if s.bindings == nil {
		return nil, datasetcatalog.ListResult{}, errors.New("dataset binding service is unavailable")
	}
	result, err := s.bindings.List(ctx, principal)
	return nil, result, s.configurationToolError("list_dataset_bindings", err)
}

func (s *Server) registerDatasetBinding(ctx context.Context, request *mcp.CallToolRequest, input datasetcatalog.RegisterInput) (*mcp.CallToolResult, datasetcatalog.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, datasetcatalog.View{}, err
	}
	if s.bindings == nil {
		return nil, datasetcatalog.View{}, errors.New("dataset binding service is unavailable")
	}
	view, err := s.bindings.Register(ctx, principal, input)
	return nil, view, s.configurationToolError("register_dataset_binding", err)
}

func (s *Server) removeDatasetBinding(ctx context.Context, request *mcp.CallToolRequest, input datasetcatalog.RemoveInput) (*mcp.CallToolResult, datasetcatalog.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, datasetcatalog.View{}, err
	}
	if s.bindings == nil {
		return nil, datasetcatalog.View{}, errors.New("dataset binding service is unavailable")
	}
	view, err := s.bindings.Remove(ctx, principal, input)
	return nil, view, s.configurationToolError("remove_dataset_binding", err)
}

func (s *Server) registerEnvironment(ctx context.Context, request *mcp.CallToolRequest, input environmentcatalog.RegisterInput) (*mcp.CallToolResult, environmentcatalog.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, environmentcatalog.View{}, err
	}
	if looksLikeSSHCloudHostEnvironment(input) {
		if s.edition.IsAutoDLTrain() {
			return nil, environmentcatalog.View{}, s.configurationToolError("register_environment", &environmentcatalog.ValidationError{
				Message: "Cloud SSH and local CPU environments are disabled in the autodl-train edition",
			})
		}
		view, hookErr := s.registerSSHCloudHostEnvironment(ctx, principal, input)
		return nil, view, s.sshCloudToolError("register_environment", hookErr)
	}
	if s.environments == nil {
		return nil, environmentcatalog.View{}, errors.New("environment service is unavailable")
	}
	view, err := s.environments.Register(ctx, principal, input)
	if err != nil && !s.edition.IsAutoDLTrain() && s.sshCloud != nil && s.sshCloud.LocalProcessEnabled() &&
		(errors.Is(err, environmentcatalog.ErrImage) || errors.Is(err, environmentcatalog.ErrForbidden)) {
		fallback, hookErr := s.registerSSHCloudHostEnvironment(ctx, principal, input)
		return nil, fallback, s.sshCloudToolError("register_environment", hookErr)
	}
	return nil, view, s.configurationToolError("register_environment", err)
}

func looksLikeSSHCloudHostEnvironment(input environmentcatalog.RegisterInput) bool {
	backend := strings.ToLower(strings.TrimSpace(input.Backend))
	image := strings.ToLower(strings.TrimSpace(input.ImageUUID))
	switch backend {
	case "ssh_cloud", "ssh-cloud", "cloud-ssh":
		return true
	}
	switch image {
	case "", sshcloud.HostImage, "cpu", "local", "local-cpu", "local_cpu":
		return true
	}
	return false
}

func (s *Server) allowsLocalCPUSubmit(principal agentauth.Principal) bool {
	return principal.HasScope("submit") && s.sshCloud != nil && s.sshCloud.LocalProcessEnabled()
}

func (s *Server) registerSSHCloudHostEnvironment(ctx context.Context, principal agentauth.Principal, input environmentcatalog.RegisterInput) (environmentcatalog.View, error) {
	if !principal.HasScope("configure") && !s.allowsLocalCPUSubmit(principal) {
		return environmentcatalog.View{}, experiment.ErrForbidden
	}
	if s.sshCloud == nil {
		return environmentcatalog.View{}, sshcloud.ErrDisabled
	}
	result, err := s.sshCloud.EnsureForProject(ctx, principal.TenantID, "agent:"+principal.TokenPublicID, principal.ProjectPublicID, sshcloud.HostImage)
	if err != nil {
		return environmentcatalog.View{}, err
	}
	if strings.TrimSpace(result.EnvironmentName) == "" {
		message := strings.TrimSpace(result.Message)
		if message == "" {
			message = "register_ssh_cloud_node before register_environment with backend=ssh_cloud and image_uuid=host"
		}
		return environmentcatalog.View{}, &sshcloud.ValidationError{Message: message}
	}
	if s.environments != nil {
		listed, listErr := s.environments.List(ctx, principal)
		if listErr == nil {
			for _, view := range listed.Environments {
				if view.Name == result.EnvironmentName && view.Backend == sshcloud.Backend {
					return view, nil
				}
			}
		}
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = result.EnvironmentName
	}
	return environmentcatalog.View{
		ProjectID: principal.ProjectPublicID, Name: name, Backend: sshcloud.Backend,
		ImageUUID: sshcloud.HostImage, IsDefault: true, Status: "approved",
	}, nil
}

func (s *Server) requestImageBake(ctx context.Context, request *mcp.CallToolRequest, input imagebake.RequestInput) (*mcp.CallToolResult, imagebake.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, imagebake.View{}, err
	}
	if s.bakes == nil {
		return nil, imagebake.View{}, errors.New("image bake service is unavailable")
	}
	view, err := s.bakes.Request(ctx, principal, input)
	return nil, view, s.configurationToolError("request_image_bake", err)
}

func (s *Server) getImageBake(ctx context.Context, request *mcp.CallToolRequest, input imagebake.GetInput) (*mcp.CallToolResult, imagebake.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, imagebake.View{}, err
	}
	if s.bakes == nil {
		return nil, imagebake.View{}, errors.New("image bake service is unavailable")
	}
	view, err := s.bakes.Get(ctx, principal, input.BakeID)
	return nil, view, s.configurationToolError("get_image_bake", err)
}

func (s *Server) listImageBakes(ctx context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, imagebake.ListResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, imagebake.ListResult{}, err
	}
	if s.bakes == nil {
		return nil, imagebake.ListResult{}, errors.New("image bake service is unavailable")
	}
	result, err := s.bakes.List(ctx, principal)
	return nil, result, s.configurationToolError("list_image_bakes", err)
}

func (s *Server) removeEnvironment(ctx context.Context, request *mcp.CallToolRequest, input environmentcatalog.RemoveInput) (*mcp.CallToolResult, environmentcatalog.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, environmentcatalog.View{}, err
	}
	if s.environments == nil {
		return nil, environmentcatalog.View{}, errors.New("environment service is unavailable")
	}
	view, err := s.environments.Remove(ctx, principal, input)
	return nil, view, s.configurationToolError("remove_environment", err)
}

func (s *Server) getResearchWorkspace(ctx context.Context, request *mcp.CallToolRequest, input research.WorkspaceInput) (*mcp.CallToolResult, research.Workspace, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.Workspace{}, err
	}
	if s.research == nil {
		return nil, research.Workspace{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentWorkspace(ctx, principal, input)
	return nil, output, s.researchToolError("get_research_workspace", err)
}

func (s *Server) updateResearchWorkspace(ctx context.Context, request *mcp.CallToolRequest, input research.UpdateInput) (*mcp.CallToolResult, research.Workspace, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.Workspace{}, err
	}
	if s.research == nil {
		return nil, research.Workspace{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentUpdate(ctx, principal, input)
	return nil, output, s.researchToolError("update_research_workspace", err)
}

func (s *Server) getNextActions(ctx context.Context, request *mcp.CallToolRequest, input research.WorkspaceInput) (*mcp.CallToolResult, research.NextActionsView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.NextActionsView{}, err
	}
	if s.research == nil {
		return nil, research.NextActionsView{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentNextActions(ctx, principal, input)
	return nil, output, s.researchToolError("get_next_actions", err)
}

func (s *Server) exportResearchPlanSync(ctx context.Context, request *mcp.CallToolRequest, input research.PlanSyncInput) (*mcp.CallToolResult, research.PlanSyncExport, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.PlanSyncExport{}, err
	}
	if s.research == nil {
		return nil, research.PlanSyncExport{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentExportPlanSync(ctx, principal, input)
	return nil, output, s.researchToolError("export_research_plan_sync", err)
}

func (s *Server) closeRun(ctx context.Context, request *mcp.CallToolRequest, input research.CloseRunInput) (*mcp.CallToolResult, research.Workspace, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.Workspace{}, err
	}
	if s.research == nil {
		return nil, research.Workspace{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentCloseRun(ctx, principal, input)
	return nil, output, s.researchToolError("close_run", err)
}

func (s *Server) getExperimentCatalog(ctx context.Context, request *mcp.CallToolRequest, input research.CatalogListInput) (*mcp.CallToolResult, research.CatalogView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.CatalogView{}, err
	}
	if s.research == nil {
		return nil, research.CatalogView{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentCatalog(ctx, principal, input)
	return nil, output, s.researchToolError("get_experiment_catalog", err)
}

func (s *Server) recordExperimentCatalog(ctx context.Context, request *mcp.CallToolRequest, input research.CatalogRecordInput) (*mcp.CallToolResult, research.CatalogView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, research.CatalogView{}, err
	}
	if s.research == nil {
		return nil, research.CatalogView{}, errors.New("research workspace service is unavailable")
	}
	output, err := s.research.AgentRecordCatalog(ctx, principal, input)
	return nil, output, s.researchToolError("record_experiment_catalog", err)
}

func (s *Server) reportAgentActivity(ctx context.Context, request *mcp.CallToolRequest, input experiment.ReportActivityInput) (*mcp.CallToolResult, experiment.ReportActivityResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.ReportActivityResult{}, err
	}
	output, err := s.experiments.ReportActivity(ctx, principal, input)
	return nil, output, s.toolError("report_agent_activity", err)
}

func (s *Server) submitExperiment(ctx context.Context, request *mcp.CallToolRequest, input experiment.SubmitInput) (*mcp.CallToolResult, experiment.SubmitResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.SubmitResult{}, err
	}
	output, err := s.experiments.Submit(ctx, principal, input)
	return nil, output, s.toolError("submit_experiment", err)
}

func (s *Server) prepareExperiment(ctx context.Context, request *mcp.CallToolRequest, input experiment.PrepareInput) (*mcp.CallToolResult, experiment.PrepareResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.PrepareResult{}, err
	}
	output, err := s.experiments.Prepare(ctx, principal, input)
	return nil, output, s.toolError("prepare_experiment", err)
}

func (s *Server) submitPreparedExperiment(ctx context.Context, request *mcp.CallToolRequest, input experiment.SubmitPreparedInput) (*mcp.CallToolResult, experiment.SubmitPreparedResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.SubmitPreparedResult{}, err
	}
	output, err := s.experiments.SubmitPrepared(ctx, principal, input)
	return nil, output, s.toolError("submit_prepared_experiment", err)
}

func (s *Server) getExperiment(ctx context.Context, request *mcp.CallToolRequest, input experiment.GetInput) (*mcp.CallToolResult, experiment.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.View{}, err
	}
	output, err := s.experiments.Get(ctx, principal, input.ExperimentID)
	return nil, output, s.toolError("get_experiment", err)
}

func (s *Server) listExperiments(ctx context.Context, request *mcp.CallToolRequest, input experiment.ListInput) (*mcp.CallToolResult, experiment.ListResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.ListResult{}, err
	}
	output, err := s.experiments.List(ctx, principal, input)
	return nil, output, s.toolError("list_experiments", err)
}

func (s *Server) cancelExperiment(ctx context.Context, request *mcp.CallToolRequest, input experiment.CancelInput) (*mcp.CallToolResult, experiment.View, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.View{}, err
	}
	output, err := s.experiments.Cancel(ctx, principal, input.ExperimentID)
	return nil, output, s.toolError("cancel_experiment", err)
}

func (s *Server) listArtifacts(ctx context.Context, request *mcp.CallToolRequest, input experiment.GetInput) (*mcp.CallToolResult, experiment.ArtifactView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.ArtifactView{}, err
	}
	output, err := s.experiments.Artifacts(ctx, principal, input.ExperimentID)
	return nil, output, s.toolError("list_artifacts", err)
}

func (s *Server) readArtifact(ctx context.Context, request *mcp.CallToolRequest, input experiment.ArtifactReadInput) (*mcp.CallToolResult, experiment.ArtifactReadView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.ArtifactReadView{}, err
	}
	output, err := s.experiments.ReadArtifact(ctx, principal, input)
	return nil, output, s.toolError("read_artifact", err)
}

func (s *Server) registerSSHCloudNode(ctx context.Context, request *mcp.CallToolRequest, input sshcloud.CreateInput) (*mcp.CallToolResult, sshcloud.NodeView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, sshcloud.NodeView{}, err
	}
	// Remote hosts need an explicit operate_nodes grant. Local-process mode does not
	// widen the token: only the loopback CPU stub also accepts submit.
	localCPU := s.sshCloud != nil && s.sshCloud.LocalProcessEnabled() && sshcloud.LooksLikeLocalProcessNode(input)
	if !principal.HasScope("operate_nodes") && !(localCPU && principal.HasScope("submit")) {
		return nil, sshcloud.NodeView{}, experiment.ErrForbidden
	}
	if s.sshCloud == nil {
		return nil, sshcloud.NodeView{}, sshcloud.ErrDisabled
	}
	probe := localCPU
	input.Probe = &probe
	input.ProjectID = principal.ProjectPublicID
	view, err := s.sshCloud.Create(ctx, principal.TenantID, "agent:"+principal.TokenPublicID, input)
	return nil, view, s.sshCloudToolError("register_ssh_cloud_node", err)
}

func (s *Server) rotateSSHCloudNodeCredential(ctx context.Context, request *mcp.CallToolRequest, input sshCloudRotateToolInput) (*mcp.CallToolResult, sshcloud.NodeView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, sshcloud.NodeView{}, err
	}
	if !principal.HasScope("operate_nodes") {
		return nil, sshcloud.NodeView{}, experiment.ErrForbidden
	}
	if s.sshCloud == nil {
		return nil, sshcloud.NodeView{}, sshcloud.ErrDisabled
	}
	probe := false
	view, err := s.sshCloud.Rotate(ctx, principal.TenantID, "agent:"+principal.TokenPublicID, input.NodeID, sshcloud.RotateInput{
		AuthMethod: input.AuthMethod, Password: input.Password, PrivateKey: input.PrivateKey, Passphrase: input.Passphrase, Probe: &probe,
	})
	return nil, view, s.sshCloudToolError("rotate_ssh_cloud_node_credential", err)
}

type sshCloudRotateToolInput struct {
	NodeID     string `json:"node_id" jsonschema:"Cloud SSH node ID"`
	AuthMethod string `json:"auth_method,omitempty" jsonschema:"password or private_key"`
	Password   string `json:"password,omitempty" jsonschema:"replacement SSH password; write-only"`
	PrivateKey string `json:"private_key,omitempty" jsonschema:"replacement SSH private key; write-only"`
	Passphrase string `json:"passphrase,omitempty" jsonschema:"optional private-key passphrase; write-only"`
}

func (s *Server) getProjectCost(ctx context.Context, request *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, experiment.CostView, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, experiment.CostView{}, err
	}
	output, err := s.experiments.Cost(ctx, principal)
	return nil, output, s.toolError("get_project_cost", err)
}

func principalFrom(request *mcp.CallToolRequest) (agentauth.Principal, error) {
	if request == nil || request.Extra == nil || request.Extra.TokenInfo == nil {
		return agentauth.Principal{}, errors.New("authenticated Agent identity is unavailable")
	}
	principal, ok := request.Extra.TokenInfo.Extra["gemcp_principal"].(agentauth.Principal)
	if !ok {
		return agentauth.Principal{}, errors.New("authenticated Agent identity is invalid")
	}
	return principal, nil
}

func (s *Server) runFlexTraining(ctx context.Context, request *mcp.CallToolRequest, input flex.RunInput) (*mcp.CallToolResult, flex.RunResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, flex.RunResult{}, err
	}
	if s.flex == nil || !s.flex.Enabled() {
		return nil, flex.RunResult{}, s.toolError("run_flex_training", flex.ErrDisabled)
	}
	result, err := s.flex.Run(ctx, principal, input)
	if errors.Is(err, flex.ErrDisabled) {
		return nil, result, err
	}
	return nil, result, s.toolError("run_flex_training", err)
}

func (s *Server) replaceFlexTraining(ctx context.Context, request *mcp.CallToolRequest, input flex.ReplaceInput) (*mcp.CallToolResult, flex.RunResult, error) {
	principal, err := principalFrom(request)
	if err != nil {
		return nil, flex.RunResult{}, err
	}
	if s.flex == nil || !s.flex.Enabled() {
		return nil, flex.RunResult{}, s.toolError("replace_flex_training", flex.ErrDisabled)
	}
	result, err := s.flex.Replace(ctx, principal, input)
	if errors.Is(err, flex.ErrDisabled) {
		return nil, result, err
	}
	return nil, result, s.toolError("replace_flex_training", err)
}

func (s *Server) toolError(tool string, err error) error {
	if err == nil {
		return nil
	}
	var validation *experiment.ValidationError
	if errors.As(err, &validation) {
		return errors.New(validation.Message)
	}
	// Submitting a prepared proposal checks the Graph bind first, so a full
	// Study or a stale origin must read as such, not as an internal failure.
	var graphValidation *research.ValidationError
	if errors.As(err, &graphValidation) {
		return errors.New(graphValidation.Message)
	}
	var digestMismatch *experiment.DigestMismatchError
	if errors.As(err, &digestMismatch) {
		return digestMismatch
	}
	for _, public := range []error{
		experiment.ErrForbidden, experiment.ErrNotFound, experiment.ErrOptionNotFound,
		experiment.ErrIdempotencyConflict, experiment.ErrBudgetExceeded, experiment.ErrExperimentCap,
		experiment.ErrCommitVerification, experiment.ErrProjectPaused, experiment.ErrProposalNotFound,
		experiment.ErrProposalExpired, experiment.ErrProposalChanged, experiment.ErrProposalBlocked,
		flex.ErrDisabled,
		research.ErrNodeLimit, research.ErrEdgeLimit,
	} {
		if errors.Is(err, public) {
			return public
		}
	}
	s.logger.Error("MCP tool failed", "tool", tool, "error", err)
	return errors.New("internal control-plane error")
}

func (s *Server) researchToolError(tool string, err error) error {
	if err == nil {
		return nil
	}
	var validation *research.ValidationError
	if errors.As(err, &validation) {
		return errors.New(validation.Message)
	}
	for _, public := range []error{
		research.ErrForbidden, research.ErrNotFound, research.ErrChoice, research.ErrStudyLimit,
		research.ErrNodeLimit, research.ErrEdgeLimit, research.ErrStudyConflict, research.ErrCatalogLimit,
	} {
		if errors.Is(err, public) {
			return public
		}
	}
	s.logger.Error("MCP research tool failed", "tool", tool, "error", err)
	return errors.New("internal control-plane error")
}

func (s *Server) sshCloudToolError(tool string, err error) error {
	if err == nil {
		return nil
	}
	var validation *sshcloud.ValidationError
	if errors.As(err, &validation) {
		return errors.New(validation.Message)
	}
	for _, public := range []error{
		experiment.ErrForbidden, sshcloud.ErrDisabled, sshcloud.ErrNotFound, sshcloud.ErrProject,
		sshcloud.ErrHostKeyChanged, sshcloud.ErrBusy, sshcloud.ErrNodeLimit,
	} {
		if errors.Is(err, public) {
			return public
		}
	}
	s.logger.Error("MCP Cloud SSH tool failed", "tool", tool, "error", err)
	return errors.New("internal control-plane error")
}

func (s *Server) configurationToolError(tool string, err error) error {
	if err == nil {
		return nil
	}
	var repositoryValidation *gitrepository.ValidationError
	if errors.As(err, &repositoryValidation) {
		return errors.New(repositoryValidation.Message)
	}
	var datasetValidation *workspacecatalog.ValidationError
	if errors.As(err, &datasetValidation) {
		return errors.New(datasetValidation.Message)
	}
	var bindingValidation *datasetcatalog.ValidationError
	if errors.As(err, &bindingValidation) {
		return errors.New(bindingValidation.Message)
	}
	var environmentValidation *environmentcatalog.ValidationError
	if errors.As(err, &environmentValidation) {
		return errors.New(environmentValidation.Message)
	}
	var bakeValidation *imagebake.ValidationError
	if errors.As(err, &bakeValidation) {
		return errors.New(bakeValidation.Message)
	}
	if errors.Is(err, gitrepository.ErrVerificationFailed) {
		return err
	}
	for _, public := range []error{
		experiment.ErrForbidden,
		gitrepository.ErrNotFound, gitrepository.ErrNotActive, gitrepository.ErrConflict,
		workspacecatalog.ErrForbidden, workspacecatalog.ErrNotFound, workspacecatalog.ErrTrustedWorkspace,
		workspacecatalog.ErrWorkspaceChoice, workspacecatalog.ErrDatasetConflict, workspacecatalog.ErrDatasetLimit,
		datasetcatalog.ErrForbidden, datasetcatalog.ErrNotFound, datasetcatalog.ErrProject, datasetcatalog.ErrConflict, datasetcatalog.ErrLimit,
		environmentcatalog.ErrForbidden, environmentcatalog.ErrNotFound, environmentcatalog.ErrProject, environmentcatalog.ErrConflict,
		environmentcatalog.ErrLimit, environmentcatalog.ErrImage,
		imagebake.ErrForbidden, imagebake.ErrNotFound, imagebake.ErrProject, imagebake.ErrBusy,
		imagebake.ErrDigestMismatch, imagebake.ErrNotRequested, imagebake.ErrNotCancellable,
	} {
		if errors.Is(err, public) {
			return public
		}
	}
	s.logger.Error("MCP configuration tool failed", "tool", tool, "error", err)
	return errors.New("internal control-plane error")
}
