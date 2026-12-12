package flex

import (
	"context"
	"strings"

	entexperiment "github.com/XR-Lee/Gemcp/ent/experiment"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/experiment"
	"github.com/google/uuid"
)

// ReplaceInput asks for another placement of a failed, preempted, or out-of-stock
// Public Elastic job. Repository, commit, argv, and image stay the same.
// Replica count cannot be expanded. gpu_num cannot exceed the original count
// or the lease max_gpu_num.
type ReplaceInput struct {
	ExperimentID   string `json:"experiment_id" jsonschema:"experiment to replace; must be a failed, preempted, or out-of-stock Public Elastic job"`
	Region         string `json:"region,omitempty" jsonschema:"optional Public Elastic region inside the lease allowlist"`
	GPUName        string `json:"gpu_name,omitempty" jsonschema:"optional GPU name inside the lease; defaults to the original"`
	GPUNum         int    `json:"gpu_num,omitempty" jsonschema:"optional GPU count; cannot exceed the original count or the lease max"`
	ReplicaNum     int    `json:"replica_num,omitempty" jsonschema:"must be omitted or 1; a replacement cannot expand replicas"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"retry key for this replacement"`
}

// Replace submits a same-commit replacement through the standing lease.
// It is not a spend path that bypasses the digest or the lease.
func (s *Service) Replace(ctx context.Context, principal agentauth.Principal, input ReplaceInput) (RunResult, error) {
	if !s.Enabled() {
		return RunResult{}, ErrDisabled
	}
	if !principal.HasScope("submit") {
		return RunResult{}, experiment.ErrForbidden
	}
	input.ExperimentID = strings.TrimSpace(input.ExperimentID)
	input.Region = strings.TrimSpace(input.Region)
	input.GPUName = strings.TrimSpace(input.GPUName)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	if input.ReplicaNum != 0 && input.ReplicaNum != 1 {
		return RunResult{}, runInvalid("replica_num cannot be expanded; a replacement stays one container")
	}
	if input.ExperimentID == "" || input.IdempotencyKey == "" {
		return RunResult{}, runInvalid("experiment_id and idempotency_key are required")
	}
	publicID, err := uuid.Parse(input.ExperimentID)
	if err != nil {
		return RunResult{}, experiment.ErrNotFound
	}
	record, err := s.client.Experiment.Query().Where(
		entexperiment.PublicIDEQ(publicID), entexperiment.ProjectIDEQ(principal.ProjectID),
	).Only(ctx)
	if err != nil {
		return RunResult{}, experiment.ErrNotFound
	}
	backend := snapshotString(record.ResourceSnapshot, "backend")
	if backend != "autodl_elastic" {
		return RunResult{Reason: "not_elastic", ConfirmationSummary: "Replacement stays on Public Elastic. Private Cloud, Cloud SSH, and self-hosted are not a fallback."}, nil
	}
	failureCode := pointerString(record.FailureCode)
	failureReason := pointerString(record.FailureReason)
	if !replacementAllowed(record.State, failureCode, failureReason, backend) {
		return RunResult{Reason: "not_replaceable", ConfirmationSummary: "Only a failed, preempted, or out-of-stock Public Elastic job can be replaced. Nothing was submitted."}, nil
	}
	gpuNum := snapshotInt(record.ResourceSnapshot, "gpu_num")
	if gpuNum < 1 {
		gpuNum = 1
	}
	if input.GPUNum == 0 {
		input.GPUNum = gpuNum
	}
	if input.GPUNum > gpuNum {
		return RunResult{}, runInvalid("gpu_num cannot expand a replacement")
	}
	gpuName := input.GPUName
	if gpuName == "" {
		names := snapshotStrings(record.ResourceSnapshot, "gpu_names")
		if len(names) == 0 {
			return RunResult{}, runInvalid("original experiment has no GPU name")
		}
		gpuName = names[0]
	}
	region := input.Region
	if region == "" {
		region = snapshotString(record.ResourceSnapshot, "region")
	}
	image := snapshotString(record.EnvironmentSnapshot, "image_uuid")
	repoURL := snapshotString(record.RepositorySnapshot, "ssh_url")
	if repoURL == "" || image == "" || len(record.Argv) == 0 || record.CommitSha == "" {
		return RunResult{}, runInvalid("original experiment is missing repository, commit, argv, or image")
	}
	preset := "smoke"
	if proposal, propErr := record.QueryProposal().Only(ctx); propErr == nil && proposal.RuntimePreset != "" {
		preset = proposal.RuntimePreset
	}
	runInput := RunInput{
		RepositoryURL: repoURL, Ref: record.CommitSha, Argv: append([]string(nil), record.Argv...),
		ImageUUID: image, Backend: "autodl_elastic", Region: region, GPUName: gpuName, GPUNum: input.GPUNum,
		DatasetRoot: datasetRoot(record.EnvironmentSnapshot), RuntimePreset: preset,
		MaxRuntimeSeconds: record.MaxRuntimeSeconds, IdempotencyKey: input.IdempotencyKey,
	}
	result, err := s.Run(withReplaces(ctx, record.PublicID.String()), principal, runInput)
	if result.ReplacesExperiment == "" {
		result.ReplacesExperiment = record.PublicID.String()
	}
	return result, err
}

func replacementAllowed(state, failureCode, failureReason, backend string) bool {
	if backend != "autodl_elastic" {
		return false
	}
	attention := experiment.Attention(failureCode, failureReason, "", "")
	switch state {
	case "failed", "provider_error", "timed_out":
		return true
	case "cancelled":
		return attention == "preempted" || attention == "no_stock"
	default:
		return attention == "preempted" || attention == "no_stock"
	}
}

func datasetRoot(snapshot map[string]any) string {
	raw, ok := snapshot["dataset_bindings"]
	if !ok {
		return ""
	}
	items, ok := raw.([]any)
	if !ok {
		return ""
	}
	for _, item := range items {
		fields, ok := item.(map[string]any)
		if !ok {
			continue
		}
		root, _ := fields["canonical_root"].(string)
		if strings.HasPrefix(root, "/root/autodl-fs/") {
			return root
		}
	}
	return ""
}

func snapshotString(snapshot map[string]any, key string) string {
	value, _ := snapshot[key].(string)
	return strings.TrimSpace(value)
}

func snapshotStrings(snapshot map[string]any, key string) []string {
	switch values := snapshot[key].(type) {
	case []string:
		return append([]string(nil), values...)
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if item, ok := value.(string); ok && strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
		return out
	default:
		return nil
	}
}

func snapshotInt(snapshot map[string]any, key string) int {
	switch value := snapshot[key].(type) {
	case int:
		return value
	case float64:
		return int(value)
	default:
		return 0
	}
}

func pointerString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
