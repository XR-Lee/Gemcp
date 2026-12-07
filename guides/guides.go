package guides

import (
	_ "embed"
	"strings"
)

const (
	AgentResourceURI = "gemcp://docs/agent-guide"
	AgentPromptName  = "operate_gemcp"
)

//go:embed agent-mcp.md
var agentMCP string

//go:embed owner-mcp.md
var ownerMCP string

//go:embed pi-setup.md
var piSetup string

//go:embed pi-setup-installer.mjs
var piSetupInstaller string

//go:embed node-setup.md
var nodeSetup string

//go:embed node-setup.zh.md
var nodeSetupZH string

//go:embed gemcp-tool.mjs
var gemcpTool string

//go:embed autodl-train-agent.md
var autodlTrainAgent string

//go:embed autodl-train-owner.md
var autodlTrainOwner string

func AgentMCP() string { return strings.TrimSpace(agentMCP) + "\n" }

func OwnerMCP() string { return strings.TrimSpace(ownerMCP) + "\n" }

// AutoDLTrainAgent is the Agent guide served when GEMCP_EDITION=autodl-train.
func AutoDLTrainAgent() string { return strings.TrimSpace(autodlTrainAgent) + "\n" }

// AutoDLTrainOwner is the Owner guide served when GEMCP_EDITION=autodl-train.
func AutoDLTrainOwner() string { return strings.TrimSpace(autodlTrainOwner) + "\n" }

func PiSetup(publicURL string) string { return renderPublicURL(piSetup, publicURL) }

func PiSetupInstaller(publicURL string) string { return renderPublicURL(piSetupInstaller, publicURL) }

func NodeSetup(publicURL, version, commit, language string) string {
	template := nodeSetup
	if strings.EqualFold(strings.TrimSpace(language), "zh") {
		template = nodeSetupZH
	}
	return strings.NewReplacer(
		"{{GEMCP_VERSION}}", strings.TrimSpace(version),
		"{{GEMCP_COMMIT}}", strings.TrimSpace(commit),
	).Replace(renderPublicURL(template, publicURL))
}

func GemcpTool() string { return strings.TrimSpace(gemcpTool) + "\n" }

func renderPublicURL(content, publicURL string) string {
	origin := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	return strings.ReplaceAll(strings.TrimSpace(content)+"\n", "{{GEMCP_PUBLIC_URL}}", origin)
}
