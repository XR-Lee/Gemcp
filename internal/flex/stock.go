package flex

import (
	"context"
	"strings"
)

// StockOffer is one read-only Public Elastic card quote. It never creates a
// deployment. PriceQuoted is true only when the source returned a unit price.
// When it is false, PriceMilli is the ceiling used to filter the query, not a
// market quote. AutoDL's region stock endpoint does not return a unit price.
type StockOffer struct {
	Region      string `json:"region"`
	GPUName     string `json:"gpu_name"`
	Idle        int    `json:"idle"`
	Total       int    `json:"total,omitempty"`
	PriceMilli  int64  `json:"price_milli"`
	PriceQuoted bool   `json:"price_quoted"`
}

// StockSnapshot is the inventory an Agent can read without spending.
type StockSnapshot struct {
	Source string       `json:"source"`
	Note   string       `json:"note,omitempty"`
	Offers []StockOffer `json:"offers"`
}

// StockReader lists Public Elastic stock. Implementations must not create a
// deployment, spend budget, or fall back to Private Cloud, Cloud SSH, or a
// self-hosted node.
type StockReader interface {
	PublicElasticStock(ctx context.Context, tenantID int, regions []string, priceToMilli int64) (StockSnapshot, error)
}

// SelectRegion picks a Public Elastic region that has enough idle cards.
// A swap happens only when the named region is in the lease allowlist and has
// no stock, and another allowlisted region does. It never leaves the allowlist
// and never selects private, Cloud SSH, or self-hosted.
func SelectRegion(offers []StockOffer, requested string, allowed []string, gpu string, gpuNum int, priceCeiling int64) (string, bool, bool) {
	requested = strings.TrimSpace(requested)
	if gpuNum < 1 {
		gpuNum = 1
	}
	if len(allowed) == 0 {
		if regionHasStock(offers, requested, gpu, gpuNum, priceCeiling) {
			return requested, false, true
		}
		return "", false, false
	}
	if !containsFold(allowed, requested) {
		return "", false, false
	}
	if regionHasStock(offers, requested, gpu, gpuNum, priceCeiling) {
		return requested, false, true
	}
	for _, region := range allowed {
		region = strings.TrimSpace(region)
		if strings.EqualFold(region, requested) || !publicElasticRegion(region) {
			continue
		}
		if regionHasStock(offers, region, gpu, gpuNum, priceCeiling) {
			return region, true, true
		}
	}
	return "", false, false
}

func regionHasStock(offers []StockOffer, region, gpu string, gpuNum int, priceCeiling int64) bool {
	idle := 0
	for _, offer := range offers {
		if !strings.EqualFold(strings.TrimSpace(offer.Region), strings.TrimSpace(region)) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(offer.GPUName), strings.TrimSpace(gpu)) {
			continue
		}
		if offer.PriceQuoted && priceCeiling > 0 && offer.PriceMilli > priceCeiling {
			continue
		}
		if offer.Idle > 0 {
			idle += offer.Idle
		}
	}
	return idle >= gpuNum
}
