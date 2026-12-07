package datasetcatalog

import (
	"context"
	"strings"
	"testing"

	"github.com/XR-Lee/Gemcp/internal/agentauth"
)

func TestAutoDLOnlyRejectsCloudSSHBindingBeforeStorage(t *testing.T) {
	service := NewService(nil, WithAutoDLOnly(true))
	_, err := service.Register(context.Background(), agentauth.Principal{Scopes: []string{"configure"}}, RegisterInput{
		Name: "local-fixture", Backend: "ssh_cloud",
	})
	if err == nil || !strings.Contains(err.Error(), "autodl-train") {
		t.Fatalf("Register(ssh_cloud) error = %v", err)
	}
}
