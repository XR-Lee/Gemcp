package experiment

import (
	"context"
	"strings"
	"testing"

	"github.com/XR-Lee/Gemcp/internal/agentauth"
)

func TestResearchShelvedSkipsGraphOrigin(t *testing.T) {
	service := &Service{proposalConfig: ProposalConfig{ResearchShelved: true}}
	id, metric, err := service.resolveGraphOrigin(context.Background(), agentauth.Principal{}, PrepareInput{ExpectedMetric: "accuracy"})
	if err != nil || id != "" || metric != "accuracy" {
		t.Fatalf("shelved origin = %q %q %v", id, metric, err)
	}
	_, _, err = service.resolveGraphOrigin(context.Background(), agentauth.Principal{}, PrepareInput{FromNodeID: "not-a-graph"})
	if err == nil || !strings.Contains(err.Error(), "research Graph is shelved") {
		t.Fatalf("from_node_id error = %v", err)
	}
	_, _, err = service.resolveGraphOrigin(context.Background(), agentauth.Principal{}, PrepareInput{ExpectedMetric: "bad metric"})
	if err == nil {
		t.Fatal("shelved edition accepted an invalid expected_metric")
	}
}
