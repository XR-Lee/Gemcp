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

type toolRegistry struct {
	server  *mcp.Server
	edition edition.Edition
}

func addTool[In, Out any](r toolRegistry, name, description string, handle mcp.ToolHandlerFor[In, Out]) {
	if !r.edition.ExposesTool(name) {
		return
	}
	tool := &mcp.Tool{Name: name, Description: description}
	if name == "update_research_workspace" {
		tool.InputSchema = updateResearchWorkspaceInputSchema()
	}
	mcp.AddTool(r.server, tool, handle)
}

// Service methods enforce their own scopes. Keep principal extraction and
// service availability in the same order for every direct MCP adapter.
type serviceTools struct {
	registry    toolRegistry
	unavailable error
	onError     func(string, error) error
}

func (r toolRegistry) service(available bool, label string, onError func(string, error) error) serviceTools {
	group := serviceTools{registry: r, onError: onError}
	if !available {
		group.unavailable = errors.New(label + " service is unavailable")
	}
	return group
}

func addServiceTool[In, Out any](group serviceTools, name, description string, call func(context.Context, agentauth.Principal, In) (Out, error)) {
	addTool(group.registry, name, description, func(ctx context.Context, req *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		principal, err := principalFrom(req)
		if err != nil {
			return nil, zero, err
		}
		if group.unavailable != nil {
			return nil, zero, group.unavailable
		}
		output, err := call(ctx, principal, input)
		return nil, output, group.onError(name, err)
	})
}

func withoutInput[Out any](call func(context.Context, agentauth.Principal) (Out, error)) func(context.Context, agentauth.Principal, emptyInput) (Out, error) {
	return func(ctx context.Context, principal agentauth.Principal, _ emptyInput) (Out, error) {
		return call(ctx, principal)
	}
}

func byExperimentID[Out any](call func(context.Context, agentauth.Principal, string) (Out, error)) func(context.Context, agentauth.Principal, experiment.GetInput) (Out, error) {
	return func(ctx context.Context, principal agentauth.Principal, input experiment.GetInput) (Out, error) {
		return call(ctx, principal, input.ExperimentID)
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
	tools := toolRegistry{mcpServer, server.edition}
	projectOptionsDescription := "List project policy, approved execution options, dataset bindings, dataset source catalog, Provider-visible images, public-cloud onboarding next steps, automatically discovered authorized Self-hosted Node readiness, and experimental Cloud SSH node readiness. Includes a readiness summary and heartbeat contract. Cloud SSH nodes are listed before Project authorization; the control plane probes them. Agents are Project-scoped and not exclusively bound to one node."
	datasetBindingDescription := "Register a dataset root for this Project. For Public Elastic use /root/autodl-fs/ plus optional catalog=scanobjectnn-objbg and allowlisted HTTPS sources. For local CPU use catalog=modelnet40-mini and backend=ssh_cloud; that fixture accepts submit scope when GEMCP_LOCAL_PROCESS_ENABLED is on. Requires configure for other bindings. This never uploads data; prepare_experiment with runtime_preset=provision downloads the sources."
	environmentDescription := "Register a Provider-visible AutoDL image as a Project Environment, or ensure the Cloud SSH host Environment (backend=ssh_cloud, image_uuid=host/cpu/local). AutoDL registration requires configure. The local CPU host Environment accepts submit when GEMCP_LOCAL_PROCESS_ENABLED is on. Official image-* UUIDs remain Owner-only unless already used on the Project."
	prepareDescription := "Prepare a zero-cost immutable argv proposal. Pass argv for a one-shot command, or workload plus optional parameters to resolve a reviewed gemcp.yaml at the verified commit root. If that file is missing or has no matching name, a Project workload saved from a succeeded one-shot is used. runtime_preset may be smoke (300s), probe (3600s), train (up to the Project max runtime), or provision (Gemcp-owned AutoDL dataset fetch; omit argv and workload). Optional install_dependencies runs python -m pip install --user from the verified commit. When the Project has an active Study, from_node_id must be a connected hypothesis or a plan under that Study and is bound into the confirmation digest. Isolated nodes cannot prepare. For Cloud SSH, omit image and repository; pass argv and optional cwd. Do not invent SSH credentials, wrap argv in a shell, or write wget/curl/conda."
	submitPreparedDescription := "Submit one confirmed prepared proposal by ID and exact confirmation digest. Identical retries return the same Experiment and bind its Graph run node."
	submitDescription := "Advanced compatibility path: verify a full commit and enqueue an arbitrary shell command using a caller-managed idempotency key. Rejected when the Project has an active Study; use prepare_experiment with from_node_id instead."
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
	addTool(tools, "get_usage_guide",
		"Return the mandatory Gemcp operating guide, approval boundary, and safe submission workflow.",
		server.getUsageGuide)
	addTool(tools, "get_project_options", projectOptionsDescription, server.getProjectOptions)
	addTool(tools, "list_repository_registrations",
		"List active and pending Git repositories for the authenticated Project, including public deploy keys.",
		server.listRepositoryRegistrations)
	addTool(tools, "register_repository",
		"Register a GitHub repository from an SSH or HTTPS URL. Public repositories activate immediately with no Deploy Key. Private repositories return a pending record and a read-only deploy public key. When Deploy Keys are disabled, pass a write-only https_token to verify_repository. Requires configure scope.",
		server.registerRepository)
	addTool(tools, "verify_repository",
		"Verify one pending Project repository after its read-only deploy key is installed, or after a write-only GitHub HTTPS token (PAT or fine-grained token with Contents: Read) is supplied as https_token. Requires configure scope.",
		server.verifyRepository)

	datasetTools := tools.service(server.datasets != nil, "workspace dataset", server.configurationToolError)
	addServiceTool(datasetTools, "list_workspace_datasets",
		"List dataset paths declared below this Project's Owner-approved trusted workspace roots.",
		withoutInput(server.datasets.List))
	addServiceTool(datasetTools, "register_workspace_dataset",
		"Declare a normalized dataset path below an existing Owner-approved trusted workspace root. This never authorizes a new host path. Requires configure scope.",
		server.datasets.Register)
	addServiceTool(datasetTools, "remove_workspace_dataset",
		"Disable one Project workspace dataset declaration. Requires configure scope.",
		server.datasets.Remove)

	bindingTools := tools.service(server.bindings != nil, "dataset binding", server.configurationToolError)
	addServiceTool(bindingTools, "list_dataset_bindings",
		"List Project dataset bindings for Public Elastic, Private Cloud, and Cloud SSH. These inject GEMCP_DATASET_* at start. Public Elastic bindings live under /root/autodl-fs/.",
		withoutInput(server.bindings.List))
	addServiceTool(bindingTools, "register_dataset_binding", datasetBindingDescription, server.bindings.Register)
	addServiceTool(bindingTools, "remove_dataset_binding",
		"Disable one Project dataset binding. Requires configure scope.",
		server.bindings.Remove)
	addTool(tools, "register_environment", environmentDescription, server.registerEnvironment)

	environmentTools := tools.service(server.environments != nil, "environment", server.configurationToolError)
	addServiceTool(environmentTools, "remove_environment",
		"Disable one Project Environment. Requires configure scope.",
		server.environments.Remove)

	bakeTools := tools.service(server.bakes != nil, "image bake", server.configurationToolError)
	addServiceTool(bakeTools, "request_image_bake",
		"Request a zero-cost AutoDL Pro image bake. This persists a requested record with a confirmation digest and does not create a Pro instance, Experiment, Graph node, or budget reservation. Owner digest confirmation in the console starts the bake. Requires configure.",
		server.bakes.Request)
	addServiceTool(bakeTools, "get_image_bake",
		"Get one Project image bake, including status and a finished image_uuid. This never starts Pro.",
		func(ctx context.Context, principal agentauth.Principal, input imagebake.GetInput) (imagebake.View, error) {
			return server.bakes.Get(ctx, principal, input.BakeID)
		})
	addServiceTool(bakeTools, "list_image_bakes",
		"List recent Project image bakes. This never starts Pro.",
		withoutInput(server.bakes.List))

	researchTools := tools.service(server.research != nil, "research workspace", server.researchToolError)
	addServiceTool(researchTools, "get_research_workspace",
		"Return Studies, the selected iteration plan, and the research Graph for the authenticated Project. This never starts a workload.",
		server.research.AgentWorkspace)
	addServiceTool(researchTools, "update_research_workspace",
		"Create or update a Study, replace the active iteration plan, or record a Graph node. Updating a node by id keeps omitted fields. Bound runs, results, and close_run highlights are Experiment evidence and cannot be edited. This never starts a workload. Requires submit scope.",
		server.research.AgentUpdate)
	addServiceTool(researchTools, "get_next_actions",
		"Return the next scientific step for the selected Study from its hypotheses, runs, and observations. Call this before prepare_experiment or close_run.",
		server.research.AgentNextActions)
	addServiceTool(researchTools, "export_research_plan_sync",
		"Export a docs-only markdown amendment for the Study protocol branch (default research-plan). Dry-run is the default. This never starts a training run, never pushes git, and never writes frozen recipe files. Requires read for dry-run and submit to record an audit receipt.",
		server.research.AgentExportPlanSync)
	addServiceTool(researchTools, "close_run",
		"Record a result and a highlight observation on a terminal Experiment that already has a Graph run. The observation is linked to the originating hypothesis. Copy the metric from get_experiment or omit it to use the prepared expected_metric. verdict (supports, contradicts, or inconclusive; default inconclusive) is your judgment of what that metric means for the hypothesis; only a succeeded run with a recorded metric can support or contradict. Optional highlight sets the observation title. Do not infer metrics from logs. An optional full result_commit_sha can attach its durable Git manifest commit. Requires submit scope.",
		server.research.AgentCloseRun)
	addServiceTool(researchTools, "get_experiment_catalog",
		"Return registered repository identity plus extracted experiment catalog rows (Setting, method, implementation, metric, result, link, hash, branch). This never starts a workload.",
		server.research.AgentCatalog)
	addServiceTool(researchTools, "record_experiment_catalog",
		"Persist raw experiment rows extracted from research branches of a registered GitHub repository. Each row needs Setting, Method, Implementation, metric, Result, link, and hash. This never starts a workload. Requires submit scope.",
		server.research.AgentRecordCatalog)

	experimentTools := serviceTools{registry: tools, onError: server.toolError}
	addServiceTool(experimentTools, "report_agent_activity",
		"Report a controlled workflow phase so the Owner console can show what the Agent is doing without collecting prompts or reasoning.",
		server.experiments.ReportActivity)
	addServiceTool(experimentTools, "prepare_experiment", prepareDescription, server.experiments.Prepare)
	addTool(tools, "register_ssh_cloud_node",
		"Register a Cloud SSH host for this Project. Accepts an ssh command line or host/port/user plus a password or private key. Credentials are write-only and never returned. Remote hosts require operate_nodes. The loopback CPU stub (empty host or 127.0.0.1) accepts submit when GEMCP_LOCAL_PROCESS_ENABLED is on and is probed immediately.",
		server.registerSSHCloudNode)
	addTool(tools, "rotate_ssh_cloud_node_credential",
		"Replace the encrypted SSH password or private key for one Cloud SSH node. Credentials are write-only. Requires operate_nodes scope.",
		server.rotateSSHCloudNodeCredential)
	addServiceTool(experimentTools, "submit_prepared_experiment", submitPreparedDescription, server.experiments.SubmitPrepared)
	addServiceTool(experimentTools, "submit_experiment", submitDescription, server.experiments.Submit)
	addServiceTool(experimentTools, "get_experiment",
		"Get one Experiment detail: immutable specification including Dataset Binding snapshots, state, normalized assessment, all Attempts, bounded log_tail, metrics.json, Runner stage history, backend observation, registered artifact names and manifest, settlement, and timeline. Preemption, no-stock, and stop reasons are on this pull. list_experiments stays compact and sets needs_detail when those should be read here. This never pushes events and never exposes SSH or remote files.",
		byExperimentID(server.experiments.Get))
	addServiceTool(experimentTools, "list_experiments",
		"List recent project experiments, optionally filtered by state. Compact rows only; needs_detail means call get_experiment for preemption, no-stock, or the stop reason. Use get_experiment for Attempts, assessment, timeline, logs, and artifacts.",
		server.experiments.List)
	addServiceTool(experimentTools, "cancel_experiment",
		"Request cancellation. A queued experiment is cancelled immediately and its reservation is released.",
		byExperimentID(server.experiments.Cancel))
	addServiceTool(experimentTools, "list_artifacts",
		"Return the durable output path, registered artifact names, and a manifest with media type, size, checksum, and availability. This is not filesystem browsing.",
		byExperimentID(server.experiments.Artifacts))
	addServiceTool(experimentTools, "read_artifact",
		"Read one registered artifact by filename only. Returns a bounded text or JSON payload from control-plane evidence. Rejects paths. Shared-storage-only files such as gemcp-launch.log are listed but not downloaded.",
		server.experiments.ReadArtifact)
	addServiceTool(experimentTools, "get_project_cost",
		"Return the current project budget period, reservations, estimated charges, and available capacity.",
		withoutInput(server.experiments.Cost))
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

// The embedded text is immutable. Only the project and scopes vary by request.
var (
	fullAgentGuide  = guides.AgentMCP()
	trainAgentGuide = guides.AutoDLTrainAgent()
)

func (s *Server) agentGuide() string {
	if s.edition.IsAutoDLTrain() {
		return trainAgentGuide
	}
	return fullAgentGuide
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
