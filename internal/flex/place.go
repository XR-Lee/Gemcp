package flex

import (
	"context"
	"fmt"
	"strings"

	"github.com/XR-Lee/Gemcp/internal/agentauth"
)

type replacesContextKey struct{}

func withReplaces(ctx context.Context, experimentID string) context.Context {
	return context.WithValue(ctx, replacesContextKey{}, strings.TrimSpace(experimentID))
}

func replacesExperiment(ctx context.Context) string {
	value, _ := ctx.Value(replacesContextKey{}).(string)
	return strings.TrimSpace(value)
}

func (s *Service) placeElastic(ctx context.Context, principal agentauth.Principal, lease Lease, input RunInput, price int64) (RunInput, *StockSnapshot, bool, error) {
	if s == nil || s.stock == nil {
		return input, nil, false, nil
	}
	regions := []string{input.Region}
	if len(lease.Regions) > 0 {
		regions = append([]string(nil), lease.Regions...)
	}
	snapshot, err := s.stock.PublicElasticStock(ctx, principal.TenantID, regions, price)
	if err != nil {
		return input, &snapshot, false, err
	}
	if snapshot.Source == "unavailable" {
		return input, &snapshot, false, nil
	}
	if len(lease.Regions) > 0 && !containsFold(lease.Regions, input.Region) {
		return input, &snapshot, false, nil
	}
	actual, swapped, ok := SelectRegion(snapshot.Offers, input.Region, lease.Regions, input.GPUName, input.GPUNum, price)
	if !ok {
		input.Region = ""
		return input, &snapshot, false, nil
	}
	input.Region = actual
	return input, &snapshot, swapped, nil
}

func confirmationSummary(requested, actual, gpu string, gpuNum int, digest string, swapped bool) string {
	if gpuNum < 1 {
		gpuNum = 1
	}
	if strings.TrimSpace(actual) == "" {
		actual = requested
	}
	var summary string
	if swapped && requested != "" && !strings.EqualFold(requested, actual) {
		summary = fmt.Sprintf("Public Elastic placement moved from %s to %s because %s had no idle %s. Confirmed region is %s. gpu_num=%d. replica_num stays 1.", requested, actual, requested, gpu, actual, gpuNum)
	} else if actual == "private" {
		summary = fmt.Sprintf("Confirmed Private Cloud placement for %d %s. replica_num stays 1.", gpuNum, gpu)
	} else {
		summary = fmt.Sprintf("Confirmed Public Elastic region is %s for %d %s. replica_num stays 1.", actual, gpuNum, gpu)
	}
	if digest != "" {
		summary += " Digest " + digest + "."
	}
	return summary
}
