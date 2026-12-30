package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestUnquoteAndFormatEnvValue(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`plain`, `plain`},
		{`'hello world'`, `hello world`},
		{`"double quoted"`, `double quoted`},
		{`'it'\''s ok'`, `it's ok`},
	}
	for _, tc := range cases {
		if got := unquoteEnvValue(tc.raw); got != tc.want {
			t.Errorf("unquoteEnvValue(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if got := formatEnvValue("a b$c"); got != `'a b$c'` {
		t.Errorf("formatEnvValue unexpected: %q", got)
	}
	if got := formatEnvValue("simple"); got != "simple" {
		t.Errorf("formatEnvValue simple unexpected: %q", got)
	}
}

func TestMaskValue(t *testing.T) {
	if got := maskValue("POSTGRES_PASS", "secret"); got != "***" {
		t.Errorf("expected masked password, got %q", got)
	}
	if got := maskValue("POSTGRES_PASS", ""); got != "" {
		t.Errorf("expected empty masked password, got %q", got)
	}
	if got := maskValue("POSTGRES_HOST", "localhost"); got != "localhost" {
		t.Errorf("expected unmasked host, got %q", got)
	}
}

func TestSanitizeBaseName(t *testing.T) {
	cases := []struct {
		raw, fallback, want string
	}{
		{"my project/prod", "db", "my_project_prod"},
		{"backup.sql.gz", "db", "backup"},
		{"...", "db", "db"},
		{"", "db", "db"},
	}
	for _, tc := range cases {
		if got := sanitizeBaseName(tc.raw, tc.fallback); got != tc.want {
			t.Errorf("sanitizeBaseName(%q, %q) = %q, want %q", tc.raw, tc.fallback, got, tc.want)
		}
	}
}

func TestRenderUnitNoLeftoverPlaceholders(t *testing.T) {
	svc := renderUnit(serviceTemplate)
	tmr := renderUnit(timerTemplate)
	if leftoverPlaceholderRe.MatchString(svc) {
		t.Errorf("leftover placeholder in service:\n%s", svc)
	}
	if leftoverPlaceholderRe.MatchString(tmr) {
		t.Errorf("leftover placeholder in timer:\n%s", tmr)
	}
	if !strings.Contains(svc, "ExecStart=/opt/auto-backup/auto-backup run") {
		t.Errorf("unexpected ExecStart in service:\n%s", svc)
	}
}

func TestComputeDiffAndValidate(t *testing.T) {
	added, updated, removed := computeDiff(
		map[string]string{"A": "1", "B": "2", "C": "3"},
		map[string]string{"B": "20", "C": "3", "D": "4"},
	)
	if strings.Join(added, ",") != "D" || strings.Join(updated, ",") != "B" || strings.Join(removed, ",") != "A" {
		t.Errorf("unexpected diff: added=%v updated=%v removed=%v", added, updated, removed)
	}

	if _, err := validateEnvEntries(map[string]any{"BAD-KEY": "1"}); err == nil {
		t.Error("expected error for invalid key")
	}
	if _, err := validateEnvEntries(map[string]any{"GOOD_KEY": "a\nb"}); err == nil {
		t.Error("expected error for newline in value")
	}
}

func TestGenerateClientToken(t *testing.T) {
	tok, hash, err := generateClientToken()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tok) != 64 {
		t.Errorf("expected 64-char hex token, got %d", len(tok))
	}
	if !strings.HasPrefix(hash, "sha256:") || len(hash) != len("sha256:")+64 {
		t.Errorf("unexpected hash format: %q", hash)
	}
}

func TestAtomicWriteAndParseEnv(t *testing.T) {
	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env.cache")
	content := renderEnvContent("scorex", map[string]string{
		"BACKUP_PROJECT_NAME": "scorex",
		"POSTGRES_PASS":       "p@ss word",
	})
	if _, err := atomicWriteFile(envPath, []byte(content), 0o600, true); err != nil {
		t.Fatalf("atomicWriteFile failed: %v", err)
	}
	parsed, err := parseEnvFile(envPath)
	if err != nil {
		t.Fatalf("parseEnvFile failed: %v", err)
	}
	if parsed["POSTGRES_PASS"] != "p@ss word" || parsed["BACKUP_PROJECT_NAME"] != "scorex" {
		t.Errorf("round-trip mismatch: %+v", parsed)
	}
	bak, err := atomicWriteFile(envPath, []byte(content), 0o600, true)
	if err != nil || bak == "" {
		t.Fatalf("expected backup file on second write, got bak=%q err=%v", bak, err)
	}
}
