package flex

import (
	"context"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/experiment"
)

// ReadBoundaries returns this token's lease and a read-only stock snapshot.
// A missing lease is present=false, not an omitted object.
func (s *Service) ReadBoundaries(ctx context.Context, principal agentauth.Principal) (experiment.FlexLeaseStatus, experiment.ElasticStockStatus) {
	leaseStatus := experiment.FlexLeaseStatus{Present: false}
	stockStatus := experiment.ElasticStockStatus{
		Source: "unavailable", Offers: []experiment.ElasticStockOffer{},
		Note: "Public Elastic stock was not read. Nothing was spent.",
	}
	if s == nil || s.client == nil {
		return leaseStatus, stockStatus
	}
	var lease Lease
	var hasLease bool
	token, err := s.client.AgentToken.Get(ctx, principal.TokenID)
	if err == nil {
		parsed, ok, parseErr := ParseLease(token.FlexLease)
		if parseErr == nil && ok {
			lease = parsed
			hasLease = true
			expires := lease.ExpiresAt.UTC()
			leaseStatus = experiment.FlexLeaseStatus{
				Present: true, ExpiresAt: &expires,
				PerRunMilli: lease.PerRunMilli, PeriodMilli: lease.PeriodMilli, PriceToMilli: lease.PriceToMilli,
				MaxGPUNum:  lease.MaxGPUNum,
				GPUNames:   append([]string(nil), lease.GPUNames...),
				ImageUUIDs: append([]string(nil), lease.ImageUUIDs...),
				Regions:    append([]string(nil), lease.Regions...),
			}
		}
	}
	if s.stock == nil {
		stockStatus.Note = "No Public Elastic stock reader is configured. Nothing was queried and nothing was spent."
		return leaseStatus, stockStatus
	}
	price := int64(0)
	var regions []string
	if hasLease {
		price = lease.PriceToMilli
		regions = append([]string(nil), lease.Regions...)
	}
	snapshot, err := s.stock.PublicElasticStock(ctx, principal.TenantID, regions, price)
	if err != nil {
		stockStatus.Source = "unavailable"
		stockStatus.Note = "Public Elastic stock could not be read. Nothing was spent."
		return leaseStatus, stockStatus
	}
	stockStatus.Source = snapshot.Source
	stockStatus.Note = snapshot.Note
	if stockStatus.Source == "" {
		stockStatus.Source = "unavailable"
	}
	stockStatus.Offers = make([]experiment.ElasticStockOffer, 0, len(snapshot.Offers))
	for _, offer := range snapshot.Offers {
		stockStatus.Offers = append(stockStatus.Offers, experiment.ElasticStockOffer{
			Region: offer.Region, GPUName: offer.GPUName, Idle: offer.Idle, Total: offer.Total,
			PriceMilli: offer.PriceMilli, PriceQuoted: offer.PriceQuoted,
		})
	}
	return leaseStatus, stockStatus
}
