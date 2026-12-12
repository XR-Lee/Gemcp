package flex

import (
	"encoding/json"
	"strings"
	"time"
)

// Lease is the Owner standing authorization stored on one Agent Token.
// Caps can only be tighter than the Project budget. They never raise it.
type Lease struct {
	PerRunMilli  int64     `json:"per_run_milli"`
	PeriodMilli  int64     `json:"period_milli"`
	PriceToMilli int64     `json:"price_to_milli"`
	MaxGPUNum    int       `json:"max_gpu_num"`
	GPUNames     []string  `json:"gpu_names"`
	ImageUUIDs   []string  `json:"image_uuids"`
	Regions      []string  `json:"regions,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// ParseLease reports whether a stored JSON object is a lease.
func ParseLease(raw map[string]any) (Lease, bool, error) {
	if len(raw) == 0 {
		return Lease{}, false, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return Lease{}, false, err
	}
	var lease Lease
	if err := json.Unmarshal(encoded, &lease); err != nil {
		return Lease{}, false, err
	}
	return lease, true, nil
}

// Map stores the lease as the JSON object Ent persists.
func (l Lease) Map() (map[string]any, error) {
	encoded, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(encoded, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ValidateLease rejects a lease that is empty, open-ended, or above the
// Project's hard per-run and monthly caps.
func ValidateLease(lease Lease, maxExperimentMilli, monthlyBudgetMilli int64, now time.Time) error {
	if lease.PerRunMilli <= 0 || lease.PeriodMilli <= 0 || lease.PriceToMilli <= 0 {
		return errInvalid("per_run_milli, period_milli, and price_to_milli must be positive")
	}
	if lease.MaxGPUNum < 1 || lease.MaxGPUNum > 8 {
		return errInvalid("max_gpu_num must be from 1 to 8")
	}
	if len(lease.GPUNames) == 0 || len(lease.ImageUUIDs) == 0 {
		return errInvalid("gpu_names and image_uuids must each list at least one allowed value")
	}
	if err := validateRegions(lease.Regions); err != nil {
		return err
	}
	if !lease.ExpiresAt.After(now) {
		return errInvalid("expires_at must be in the future")
	}
	if maxExperimentMilli > 0 && lease.PerRunMilli > maxExperimentMilli {
		return errInvalid("per_run_milli cannot exceed the Project per-run cap")
	}
	if monthlyBudgetMilli > 0 && lease.PeriodMilli > monthlyBudgetMilli {
		return errInvalid("period_milli cannot exceed the Project monthly budget")
	}
	return nil
}

// Decide reports whether this lease may auto-confirm a resolved proposal.
// A missing lease is not an error: the caller returns the proposal for the
// manual digest confirmation. region is checked only when the lease lists
// allowed Public Elastic regions. An empty list does not authorize a swap.
func Decide(lease *Lease, now time.Time, reservation, periodCommitted int64, image, gpu, region string, gpuNum int) (bool, string) {
	if lease == nil {
		return false, "no_lease"
	}
	if !lease.ExpiresAt.After(now) {
		return false, "lease_expired"
	}
	if !containsFold(lease.ImageUUIDs, image) {
		return false, "image_not_allowed"
	}
	if !containsFold(lease.GPUNames, gpu) {
		return false, "gpu_not_allowed"
	}
	if len(lease.Regions) > 0 && !containsFold(lease.Regions, region) {
		return false, "region_not_allowed"
	}
	if gpuNum < 1 || gpuNum > lease.MaxGPUNum {
		return false, "gpu_num"
	}
	if reservation <= 0 || reservation > lease.PerRunMilli {
		return false, "per_run_cap"
	}
	if periodCommitted > lease.PeriodMilli || reservation > lease.PeriodMilli-periodCommitted {
		return false, "period_cap"
	}
	return true, ""
}

func containsFold(values []string, want string) bool {
	want = strings.TrimSpace(want)
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), want) {
			return true
		}
	}
	return false
}

func validateRegions(regions []string) error {
	if len(regions) > 16 {
		return errInvalid("regions must list at most 16 values")
	}
	seen := map[string]struct{}{}
	for _, region := range regions {
		region = strings.TrimSpace(region)
		if region == "" {
			return errInvalid("regions must not contain an empty value")
		}
		if !publicElasticRegion(region) {
			return errInvalid("regions must be Public Elastic region codes; private cloud, Cloud SSH, and self-hosted are not lease regions")
		}
		key := strings.ToLower(region)
		if _, ok := seen[key]; ok {
			return errInvalid("regions must not repeat a region")
		}
		seen[key] = struct{}{}
	}
	return nil
}

func publicElasticRegion(region string) bool {
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "", "private", "ssh_cloud", "self_hosted", "local", "local_cpu":
		return false
	default:
		return true
	}
}

type leaseError string

func (e leaseError) Error() string { return string(e) }

func errInvalid(message string) error { return leaseError(message) }
