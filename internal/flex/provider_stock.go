package flex

import (
	"context"
	"errors"

	"github.com/XR-Lee/Gemcp/internal/provider"
)

// ProviderStock reads Public Elastic stock through the Provider service.
// It does not create a deployment and does not fall back to another backend.
type ProviderStock struct {
	Providers *provider.Service
}

func (p ProviderStock) PublicElasticStock(ctx context.Context, tenantID int, regions []string, priceToMilli int64) (StockSnapshot, error) {
	snapshot := StockSnapshot{Source: "unavailable", Offers: []StockOffer{}}
	if p.Providers == nil {
		snapshot.Note = "Public Elastic stock reader is not configured. Nothing was queried and nothing was spent."
		return snapshot, nil
	}
	quotes, note, err := p.Providers.ReadPublicElasticStock(ctx, tenantID, regions, priceToMilli)
	if errors.Is(err, provider.ErrNotFound) {
		snapshot.Note = note
		if snapshot.Note == "" {
			snapshot.Note = "No Public Elastic Provider credential is configured. Stock was not queried and nothing was spent."
		}
		return snapshot, nil
	}
	if err != nil {
		return snapshot, err
	}
	snapshot.Source = "provider"
	snapshot.Note = note
	snapshot.Offers = make([]StockOffer, 0, len(quotes))
	for _, quote := range quotes {
		snapshot.Offers = append(snapshot.Offers, StockOffer{
			Region: quote.Region, GPUName: quote.GPUName, Idle: quote.Idle, Total: quote.Total,
			PriceMilli: quote.PriceMilli, PriceQuoted: quote.PriceQuoted,
		})
	}
	return snapshot, nil
}
