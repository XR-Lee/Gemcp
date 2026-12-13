package flex

import (
	"strings"
	"testing"
	"time"
)

func allowLease(now time.Time) Lease {
	return Lease{
		PerRunMilli: 1000, PeriodMilli: 5000, PriceToMilli: 3600, MaxGPUNum: 1,
		GPUNames: []string{"RTX 4090"}, ImageUUIDs: []string{"image-0123abcd"},
		ExpiresAt: now.Add(time.Hour),
	}
}

func TestDecideRejectsOverLimitAndAllowsInside(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lease := allowLease(now)
	if ok, reason := Decide(&lease, now, 930, 0, "image-0123abcd", "RTX 4090", "westDC2", 1); !ok || reason != "" {
		t.Fatalf("inside lease = %v %q", ok, reason)
	}
	if ok, reason := Decide(&lease, now, 1001, 0, "image-0123abcd", "RTX 4090", "westDC2", 1); ok || reason != "per_run_cap" {
		t.Fatalf("over per-run = %v %q", ok, reason)
	}
	if ok, reason := Decide(&lease, now, 930, 4500, "image-0123abcd", "RTX 4090", "westDC2", 1); ok || reason != "period_cap" {
		t.Fatalf("over period = %v %q", ok, reason)
	}
	if ok, reason := Decide(&lease, now, 930, 0, "image-other", "RTX 4090", "westDC2", 1); ok || reason != "image_not_allowed" {
		t.Fatalf("image = %v %q", ok, reason)
	}
	if ok, reason := Decide(&lease, now, 930, 0, "image-0123abcd", "RTX 3090", "westDC2", 1); ok || reason != "gpu_not_allowed" {
		t.Fatalf("gpu = %v %q", ok, reason)
	}
	expired := lease
	expired.ExpiresAt = now.Add(-time.Minute)
	if ok, reason := Decide(&expired, now, 930, 0, "image-0123abcd", "RTX 4090", "westDC2", 1); ok || reason != "lease_expired" {
		t.Fatalf("expired = %v %q", ok, reason)
	}
	if ok, reason := Decide(nil, now, 930, 0, "image-0123abcd", "RTX 4090", "westDC2", 1); ok || reason != "no_lease" {
		t.Fatalf("missing = %v %q", ok, reason)
	}
}

func TestValidateLeaseCannotRaiseTheProjectCap(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lease := allowLease(now)
	if err := ValidateLease(lease, 2000, 8000, now); err != nil {
		t.Fatal(err)
	}
	over := lease
	over.PerRunMilli = 9000
	if err := ValidateLease(over, 2000, 8000, now); err == nil || !strings.Contains(err.Error(), "per-run") {
		t.Fatalf("per-run above project cap = %v", err)
	}
	over = lease
	over.PeriodMilli = 9000
	if err := ValidateLease(over, 2000, 8000, now); err == nil || !strings.Contains(err.Error(), "monthly") {
		t.Fatalf("period above project budget = %v", err)
	}
}

func TestDecideRejectsRegionOutsideTheLease(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lease := allowLease(now)
	lease.Regions = []string{"westDC2", "westDC3"}
	if ok, reason := Decide(&lease, now, 930, 0, "image-0123abcd", "RTX 4090", "beijingDC1", 1); ok || reason != "region_not_allowed" {
		t.Fatalf("outside region = %v %q", ok, reason)
	}
	if ok, reason := Decide(&lease, now, 930, 0, "image-0123abcd", "RTX 4090", "westDC3", 1); !ok || reason != "" {
		t.Fatalf("allowed region = %v %q", ok, reason)
	}
}

func TestValidateLeaseRejectsNonPublicRegions(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lease := allowLease(now)
	lease.Regions = []string{"westDC2"}
	if err := ValidateLease(lease, 2000, 8000, now); err != nil {
		t.Fatal(err)
	}
	for _, region := range []string{"private", "ssh_cloud", "self_hosted", "local"} {
		blocked := lease
		blocked.Regions = []string{region}
		if err := ValidateLease(blocked, 2000, 8000, now); err == nil {
			t.Fatalf("accepted region %q", region)
		}
	}
}
