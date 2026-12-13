package flex

import "testing"

func TestSelectRegionSwapsOnlyInsideTheAllowlist(t *testing.T) {
	offers := []StockOffer{
		{Region: "westDC2", GPUName: "RTX 4090", Idle: 0, Total: 4, PriceMilli: 3600, PriceQuoted: true},
		{Region: "westDC3", GPUName: "RTX 4090", Idle: 2, Total: 4, PriceMilli: 3000, PriceQuoted: true},
		{Region: "beijingDC1", GPUName: "RTX 4090", Idle: 8, Total: 8, PriceMilli: 1000, PriceQuoted: true},
		{Region: "private", GPUName: "RTX 4090", Idle: 4, Total: 4, PriceMilli: 1000, PriceQuoted: true},
	}
	actual, swapped, ok := SelectRegion(offers, "westDC2", []string{"westDC2", "westDC3"}, "RTX 4090", 1, 3600)
	if !ok || !swapped || actual != "westDC3" {
		t.Fatalf("swap = %q swapped=%v ok=%v", actual, swapped, ok)
	}
	actual, swapped, ok = SelectRegion(offers, "westDC2", []string{"westDC2"}, "RTX 4090", 1, 3600)
	if ok || swapped || actual != "" {
		t.Fatalf("no alternate = %q swapped=%v ok=%v", actual, swapped, ok)
	}
	actual, swapped, ok = SelectRegion(offers, "beijingDC1", []string{"westDC2", "westDC3"}, "RTX 4090", 1, 3600)
	if ok || swapped {
		t.Fatalf("named region outside allowlist was placed: %q swapped=%v", actual, swapped)
	}
	actual, swapped, ok = SelectRegion(offers, "westDC2", nil, "RTX 4090", 1, 3600)
	if ok || swapped {
		t.Fatalf("empty allowlist swapped or placed an empty region: %q swapped=%v", actual, swapped)
	}
}

func TestSelectRegionKeepsNamedRegionWhenItHasStock(t *testing.T) {
	offers := []StockOffer{
		{Region: "westDC2", GPUName: "RTX 4090", Idle: 1, Total: 2, PriceMilli: 2000, PriceQuoted: true},
		{Region: "westDC3", GPUName: "RTX 4090", Idle: 9, Total: 9, PriceMilli: 100, PriceQuoted: true},
	}
	actual, swapped, ok := SelectRegion(offers, "westDC2", []string{"westDC2", "westDC3"}, "RTX 4090", 1, 3600)
	if !ok || swapped || actual != "westDC2" {
		t.Fatalf("kept named = %q swapped=%v ok=%v", actual, swapped, ok)
	}
}

func TestSelectRegionIgnoresQuotedPriceAboveTheCeiling(t *testing.T) {
	offers := []StockOffer{
		{Region: "westDC3", GPUName: "RTX 4090", Idle: 4, Total: 4, PriceMilli: 9000, PriceQuoted: true},
	}
	_, _, ok := SelectRegion(offers, "westDC2", []string{"westDC2", "westDC3"}, "RTX 4090", 1, 3600)
	if ok {
		t.Fatal("accepted a quoted price above the lease ceiling")
	}
}
