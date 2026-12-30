package graph

import (
	"strings"
	"testing"

	"auto-backup/internal/domain"
)

func TestResolveSharePointDriveIDRequiresConfig(t *testing.T) {
	client := NewClient()
	if _, err := client.ResolveSharePointDriveID(domain.EnvMap{}, "dummy-token"); err == nil || !strings.Contains(err.Error(), "SHAREPOINT_HOSTNAME") {
		t.Fatalf("expected error requiring SHAREPOINT_HOSTNAME and SHAREPOINT_SITE_PATH, got: %v", err)
	}
	env := domain.EnvMap{"SHAREPOINT_HOSTNAME": "tenant.sharepoint.com"}
	if _, err := client.ResolveSharePointDriveID(env, "dummy-token"); err == nil || !strings.Contains(err.Error(), "SHAREPOINT_SITE_PATH") {
		t.Fatalf("expected error requiring SHAREPOINT_SITE_PATH, got: %v", err)
	}
}
