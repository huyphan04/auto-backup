package cli

import (
	"bytes"
	"strings"
	"testing"

	"auto-backup/internal/adapter/envfile"
	"auto-backup/internal/adapter/sheets"
	"auto-backup/internal/usecase"
)

func TestAppHelpAndGenerateToken(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := &App{
		Sync:   usecase.NewSyncService(envfile.NewStore(), sheets.NewClient()),
		Stdout: &stdout,
		Stderr: &stderr,
	}

	if code := app.Run([]string{"help"}); code != 0 {
		t.Fatalf("help returned %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "Usage: auto-backup") || !strings.Contains(stdout.String(), "test-notify") {
		t.Fatalf("unexpected help output: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run([]string{"sync", "--generate-token", "--client-id", "vps-test"}); code != 0 {
		t.Fatalf("sync --generate-token returned %d, stderr: %s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "GSHEET_CLIENT_ID=vps-test") || !strings.Contains(out, "token_hash=sha256:") {
		t.Fatalf("unexpected token output:\n%s", out)
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run([]string{"unknown-cmd"}); code != 1 {
		t.Fatalf("unknown-cmd returned %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "Unknown command: unknown-cmd") {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
}
