package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestAppHelpAndUnknownCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdout: &stdout,
		Stderr: &stderr,
	}

	if code := app.Run([]string{"help"}); code != 0 {
		t.Fatalf("help returned %d, want 0", code)
	}
	helpOut := stdout.String()
	if !strings.Contains(helpOut, "Usage: auto-backup") || !strings.Contains(helpOut, "test-notify") {
		t.Fatalf("unexpected help output: %s", helpOut)
	}
	if strings.Contains(helpOut, "sync") || strings.Contains(helpOut, ".env.cache") {
		t.Fatalf("help output should not mention sync or .env.cache:\n%s", helpOut)
	}

	for _, cmd := range []string{"sync", "unknown-cmd"} {
		stdout.Reset()
		stderr.Reset()
		if code := app.Run([]string{cmd}); code != 1 {
			t.Fatalf("%s returned %d, want 1", cmd, code)
		}
		if !strings.Contains(stderr.String(), "Unknown command: "+cmd) {
			t.Fatalf("unexpected stderr for %s: %s", cmd, stderr.String())
		}
	}
}
