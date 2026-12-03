// Package edition is the runtime switch between the full research control
// plane and the AutoDL training edition. The default is full. Nothing in
// this package deletes research data or the other backends; it only decides
// what a process will expose and accept.
package edition

import (
	"fmt"
	"sort"
	"strings"
)

const (
	// Full is the research-and-experiment control plane. An empty
	// GEMCP_EDITION selects it.
	Full = "full"
	// AutoDLTrain schedules only AutoDL Private Cloud and Public Elastic
	// training jobs. The research Graph and the other compute backends are
	// shelved for that process.
	AutoDLTrain = "autodl-train"
)

// Edition is a parsed GEMCP_EDITION value.
type Edition string

// Parse accepts an empty value, "full", or "autodl-train".
func Parse(value string) (Edition, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", Full:
		return Full, nil
	case AutoDLTrain:
		return AutoDLTrain, nil
	default:
		return "", fmt.Errorf("GEMCP_EDITION must be %q or %q", Full, AutoDLTrain)
	}
}

// String returns the stable edition name. The zero value is full.
func (e Edition) String() string {
	if e == AutoDLTrain {
		return AutoDLTrain
	}
	return Full
}

// IsAutoDLTrain reports the slim AutoDL training edition.
func (e Edition) IsAutoDLTrain() bool { return e == AutoDLTrain }

// AllowsBackend reports whether a canonical compute backend may be scheduled.
// Full allows every backend the rest of the control plane already gates.
// AutoDL training allows only AutoDL Private Cloud and Public Elastic.
func (e Edition) AllowsBackend(backend string) bool {
	if !e.IsAutoDLTrain() {
		return true
	}
	switch strings.TrimSpace(backend) {
	case "autodl_elastic", "autodl_private":
		return true
	default:
		return false
	}
}

// ExposesTool reports whether an MCP tool is registered. Unknown tools stay
// hidden in the AutoDL training edition.
func (e Edition) ExposesTool(name string) bool {
	if !e.IsAutoDLTrain() {
		return true
	}
	_, ok := autodlTrainTools[name]
	return ok
}

// AutoDLTrainToolNames returns the MCP tools registered in the AutoDL
// training edition, sorted.
func AutoDLTrainToolNames() []string {
	names := make([]string, 0, len(autodlTrainTools))
	for name := range autodlTrainTools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ShelvedPath reports Owner and enrollment routes that the AutoDL training
// edition does not serve. Matching is on path segments so an experiment id
// cannot accidentally hide a training route.
func (e Edition) ShelvedPath(path string) bool {
	if !e.IsAutoDLTrain() {
		return false
	}
	path = strings.TrimSuffix(path, "/")
	if strings.HasPrefix(path, "/node/setup") {
		return true
	}
	if strings.Contains(path, "/self-hosted-") {
		return true
	}
	for _, part := range strings.Split(path, "/") {
		switch part {
		case "research", "experiment-catalog", "nodes", "node-enrollments", "node-assignments", "ssh-cloud-nodes", "image-bakes":
			return true
		}
	}
	return false
}

// autodlTrainTools is the training-job surface: provider setup, the
// human-confirmed spend gate, status, stop, and artifact reads.
// Research Graph tools, Cloud SSH, self-hosted workspace datasets, and
// Public Pro image bakes are absent on purpose.
var autodlTrainTools = map[string]struct{}{
	"get_usage_guide":               {},
	"get_project_options":           {},
	"list_repository_registrations": {},
	"register_repository":           {},
	"verify_repository":             {},
	"list_dataset_bindings":         {},
	"register_dataset_binding":      {},
	"remove_dataset_binding":        {},
	"register_environment":          {},
	"remove_environment":            {},
	"report_agent_activity":         {},
	"prepare_experiment":            {},
	"submit_prepared_experiment":    {},
	"submit_experiment":             {},
	"get_experiment":                {},
	"list_experiments":              {},
	"cancel_experiment":             {},
	"list_artifacts":                {},
	"read_artifact":                 {},
	"get_project_cost":              {},
}
