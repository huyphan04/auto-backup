package graph

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"auto-backup/internal/domain"
)

type nopLogger struct{}

func (nopLogger) Log(string, string) {}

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

func TestBuildRemotePath(t *testing.T) {
	cases := []struct {
		folder, subDir, file, want string
	}{
		{"BACKUP_SERVER/S165", "kol", "kol_postgres_0800AM.sql.gz", "BACKUP_SERVER/S165/kol/kol_postgres_0800AM.sql.gz"},
		{"/BACKUP_SERVER/S165/", "/proj-a/", "a.sql.gz", "BACKUP_SERVER/S165/proj-a/a.sql.gz"},
		{"BACKUP_SERVER/S165", "", "nwa-brx_nginx.tar.gz", "BACKUP_SERVER/S165/nwa-brx_nginx.tar.gz"},
		{"", "proj-a", "a.sql.gz", "proj-a/a.sql.gz"},
		{"", "", "a.sql.gz", "a.sql.gz"},
	}
	for _, tc := range cases {
		if got := buildRemotePath(tc.folder, tc.subDir, tc.file); got != tc.want {
			t.Errorf("buildRemotePath(%q, %q, %q) = %q, want %q", tc.folder, tc.subDir, tc.file, got, tc.want)
		}
	}
}

func TestOneDriveUploadUsesProjectSubDir(t *testing.T) {
	var putPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok"})
		case r.Method == http.MethodPut:
			putPaths = append(putPaths, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"webUrl": "https://example.test/file"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	f1 := filepath.Join(dir, "kol_postgres_0800AM_01_01_2027.sql.gz")
	f2 := filepath.Join(dir, "nwa-brx_nginx_0800AM_01_01_2027.tar.gz")
	_ = os.WriteFile(f1, []byte("pg"), 0o600)
	_ = os.WriteFile(f2, []byte("ng"), 0o600)

	client := &Client{graphRoot: srv.URL, loginRoot: srv.URL}
	od := NewOneDriveUploader(client)
	env := domain.EnvMap{
		"TENANT_ID":         "t",
		"CLIENT_ID":         "c",
		"CLIENT_SECRET":     "s",
		"ONEDRIVE_DRIVE_ID": "drv1",
		"ONEDRIVE_FOLDER":   "BACKUP_SERVER/S165",
	}

	if _, err := od.Upload(env, f1, "kol", nopLogger{}); err != nil {
		t.Fatalf("upload with subDir failed: %v", err)
	}
	if _, err := od.Upload(env, f2, "", nopLogger{}); err != nil {
		t.Fatalf("upload without subDir failed: %v", err)
	}

	want := []string{
		"/drives/drv1/root:/BACKUP_SERVER/S165/kol/kol_postgres_0800AM_01_01_2027.sql.gz:/content",
		"/drives/drv1/root:/BACKUP_SERVER/S165/nwa-brx_nginx_0800AM_01_01_2027.tar.gz:/content",
	}
	if len(putPaths) != len(want) {
		t.Fatalf("got %d PUT requests (%v), want %d", len(putPaths), putPaths, len(want))
	}
	for i := range want {
		if putPaths[i] != want[i] {
			t.Errorf("PUT[%d] = %q, want %q", i, putPaths[i], want[i])
		}
	}
}

func TestEscapeRemotePathRejectsTraversal(t *testing.T) {
	if _, err := escapeRemotePath("BACKUP/../secret/a.sql.gz"); err == nil {
		t.Error("expected error for '..' segment in remote path")
	}
	got, err := escapeRemotePath("BACKUP SERVER/proj:1/file#1.sql.gz")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(got, " ") || strings.Contains(got, "#") {
		t.Errorf("expected URL-escaped segments, got %q", got)
	}
}
