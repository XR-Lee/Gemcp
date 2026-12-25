package sshcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var datasetEnvironmentVariable = regexp.MustCompile(`^GEMCP_DATASET_[A-Z0-9_]{1,112}$`)

type datasetEnv struct {
	Name  string
	Value string
}

type remoteWorkload struct {
	AssignmentID     string
	Image            string
	ExecutionMode    string
	Command          string
	Argv             []string
	WorkingDir       string
	GPUUUID          string
	CPULimit         int
	MemoryLimitBytes int64
	RemoteDir        string
	GraceSeconds     int
	Network          string
	DatasetEnv       []datasetEnv
}

type remoteState struct {
	Running bool
	// ExitCode is nil when a stopped process left no exit status.
	ExitCode   *int
	OOMKilled  bool
	StartedAt  time.Time
	FinishedAt time.Time
}

// runEvidence is what Gemcp keeps of a run directory.
type runEvidence struct {
	logTail string
	metrics map[string]any
}

// collectEvidence fails when the host could not be asked, so that a run is not
// settled, and its directory not deleted, without its log and metrics.
func collectEvidence(ctx context.Context, conn Conn, spec remoteWorkload) (*runEvidence, error) {
	logTail, err := logsHostProcess(ctx, conn, spec)
	if err != nil {
		return nil, err
	}
	metrics, err := metricsRemote(ctx, conn, spec.RemoteDir)
	if err != nil {
		return nil, err
	}
	return &runEvidence{logTail: truncateLog(logTail), metrics: metrics}, nil
}

func metricsRemote(ctx context.Context, conn Conn, remoteDir string) (map[string]any, error) {
	if !strings.HasPrefix(remoteDir, "/var/tmp/gemcp/") {
		return map[string]any{}, nil
	}
	path := remoteDir + "/outputs/metrics.json"
	output, err := conn.Run(ctx, "umask 077; test -f "+shellQuote(path)+" && cat -- "+shellQuote(path)+" || true", maxMetricsBytes)
	if err != nil {
		return nil, err
	}
	return parseMetricsJSON(output), nil
}

func parseMetricsJSON(raw string) map[string]any {
	payload := []byte(strings.TrimSpace(raw))
	if len(payload) == 0 || len(payload) > maxMetricsBytes || !utf8.Valid(payload) {
		return map[string]any{}
	}
	var result map[string]any
	if json.Unmarshal(payload, &result) != nil || result == nil {
		return map[string]any{}
	}
	encoded, err := json.Marshal(result)
	// PostgreSQL jsonb cannot hold NUL. One in the metrics would fail every
	// attempt to settle the run.
	if err != nil || len(encoded) > maxMetricsBytes || bytes.Contains(encoded, []byte(`\u0000`)) {
		return map[string]any{}
	}
	return result
}

// storableText replaces what a PostgreSQL text column rejects: bytes that are
// not UTF-8 and NUL. Logs and error output come from the host in any encoding.
func storableText(value string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(value, "\ufffd"), "\x00", "")
}

// truncateLog keeps the end of a log. The host already cuts the tail at an
// arbitrary byte, which can split a character.
func truncateLog(value string) string {
	value = storableText(value)
	if len(value) <= maxLogTailBytes {
		return value
	}
	return strings.ToValidUTF8(value[len(value)-maxLogTailBytes:], "")
}

func mergeMetrics(existing, observed map[string]any) map[string]any {
	if len(observed) > 0 {
		return observed
	}
	if len(existing) > 0 {
		return existing
	}
	return map[string]any{}
}

func joinQuoted(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	return strings.Join(quoted, " ")
}

func snapshotDatasetEnv(snapshot map[string]any) []datasetEnv {
	raw, ok := snapshot["dataset_bindings"]
	if !ok || raw == nil {
		return nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var bindings []struct {
		EnvironmentVariable string `json:"environment_variable"`
		CanonicalRoot       string `json:"canonical_root"`
	}
	if json.Unmarshal(encoded, &bindings) != nil {
		return nil
	}
	result := make([]datasetEnv, 0, len(bindings))
	for _, binding := range bindings {
		if env, ok := sanitizeDatasetEnv(binding.EnvironmentVariable, binding.CanonicalRoot); ok {
			result = append(result, env)
		}
	}
	return result
}

func sanitizeDatasetEnv(name, value string) (datasetEnv, bool) {
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	if !datasetEnvironmentVariable.MatchString(name) {
		return datasetEnv{}, false
	}
	if value == "" || !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\x00\n\r") || len(value) > 1024 {
		return datasetEnv{}, false
	}
	return datasetEnv{Name: name, Value: value}, true
}
