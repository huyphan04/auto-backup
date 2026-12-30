package domain

import (
	"strings"
	"testing"
	"time"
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
		if got := UnquoteEnvValue(tc.raw); got != tc.want {
			t.Errorf("UnquoteEnvValue(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if got := FormatEnvValue("a b$c"); got != `'a b$c'` {
		t.Errorf("FormatEnvValue unexpected: %q", got)
	}
	if got := FormatEnvValue("simple"); got != "simple" {
		t.Errorf("FormatEnvValue simple unexpected: %q", got)
	}
}

func TestMaskValue(t *testing.T) {
	if got := MaskValue("POSTGRES_PASS", "secret"); got != "***" {
		t.Errorf("expected masked password, got %q", got)
	}
	if got := MaskValue("POSTGRES_PASS", ""); got != "" {
		t.Errorf("expected empty masked password, got %q", got)
	}
	if got := MaskValue("POSTGRES_HOST", "localhost"); got != "localhost" {
		t.Errorf("expected unmasked host, got %q", got)
	}
	if got := MaskValue("MONGO_URI", "mongodb://user:pass@localhost/db"); got != "***" {
		t.Errorf("expected masked MONGO_URI, got %q", got)
	}
	if got := MaskValue("DISCORD_WEBHOOK_URL", "https://discord.com/api/webhooks/123/secret"); got != "***" {
		t.Errorf("expected masked DISCORD_WEBHOOK_URL, got %q", got)
	}
	if got := MaskValue("TELEGRAM_BOT_TOKEN", "12345:ABCDEF"); got != "***" {
		t.Errorf("expected masked TELEGRAM_BOT_TOKEN, got %q", got)
	}
	if got := MaskValue("TELEGRAM_CHAT_ID", "-1001234567890"); got != "-1001234567890" {
		t.Errorf("expected unmasked TELEGRAM_CHAT_ID, got %q", got)
	}
}

func TestNotifyFormattingHelpers(t *testing.T) {
	if got := ResolveServerLabel(EnvMap{"SERVER_NAME": "vps-hn-01", "BACKUP_PROJECT_NAME": "proj"}, "base"); got != "vps-hn-01" {
		t.Errorf("ResolveServerLabel = %q, want vps-hn-01", got)
	}
	if got := ResolveServerLabel(EnvMap{"BACKUP_PROJECT_NAME": "proj"}, "base"); got != "proj" {
		t.Errorf("ResolveServerLabel = %q, want proj", got)
	}

	ts := time.Date(2026, 12, 30, 23, 23, 8, 0, time.UTC)
	if got := FormatBackupTime(ts, 3400*time.Millisecond); got != "2026-12-30 23:23:08 UTC (3.4s)" {
		t.Errorf("FormatBackupTime = %q", got)
	}
	if got := FormatDuration(75 * time.Second); got != "1m 15s" {
		t.Errorf("FormatDuration(75s) = %q, want 1m 15s", got)
	}

	emptyLines := FormatArtifactLines(nil, "scorex")
	if len(emptyLines) != 1 || emptyLines[0] != "scorex (chưa tạo được file)" {
		t.Errorf("unexpected empty artifact lines: %v", emptyLines)
	}

	lines := FormatArtifactLines([]BackupArtifact{
		{Source: "postgres", FileName: "scorex_1123PM_30_12_2026.sql.gz", Size: 2048},
		{Source: "nginx", FileName: "scorex_nginx_1123PM_30_12_2026.tar.gz", Size: 0},
	}, "scorex")
	if len(lines) != 2 || lines[0] != "scorex_1123PM_30_12_2026.sql.gz (2.0K)" || lines[1] != "scorex_nginx_1123PM_30_12_2026.tar.gz" {
		t.Errorf("unexpected artifact lines: %v", lines)
	}
}

func TestSanitizeBaseName(t *testing.T) {
	cases := []struct {
		raw, fallback, want string
	}{
		{"my project/prod", "db", "my_project_prod"},
		{"backup.sql.gz", "db", "backup"},
		{"mongo.archive.gz", "db", "mongo"},
		{"nginx.tar.gz", "db", "nginx"},
		{"...", "db", "db"},
		{"", "db", "db"},
	}
	for _, tc := range cases {
		if got := SanitizeBaseName(tc.raw, tc.fallback); got != tc.want {
			t.Errorf("SanitizeBaseName(%q, %q) = %q, want %q", tc.raw, tc.fallback, got, tc.want)
		}
	}
}

func TestRenderUnitNoLeftoverPlaceholders(t *testing.T) {
	svc := RenderUnit(ServiceTemplate)
	tmr := RenderUnit(TimerTemplate)
	if HasLeftoverPlaceholder(svc) {
		t.Errorf("leftover placeholder in service:\n%s", svc)
	}
	if HasLeftoverPlaceholder(tmr) {
		t.Errorf("leftover placeholder in timer:\n%s", tmr)
	}
	if !strings.Contains(svc, "ExecStart=/opt/auto-backup/auto-backup run") {
		t.Errorf("unexpected ExecStart in service:\n%s", svc)
	}
}

func TestComputeDiffAndValidate(t *testing.T) {
	diff := ComputeDiff(
		EnvMap{"A": "1", "B": "2", "C": "3"},
		EnvMap{"B": "20", "C": "3", "D": "4"},
	)
	if strings.Join(diff.Added, ",") != "D" || strings.Join(diff.Updated, ",") != "B" || strings.Join(diff.Removed, ",") != "A" {
		t.Errorf("unexpected diff: %+v", diff)
	}

	if _, err := ValidateEnvEntries(map[string]any{"BAD-KEY": "1"}); err == nil {
		t.Error("expected error for invalid key")
	}
	if _, err := ValidateEnvEntries(map[string]any{"GOOD_KEY": "a\nb"}); err == nil {
		t.Error("expected error for newline in value")
	}
}

func TestBackupFileName(t *testing.T) {
	ts := "0800AM_30_12_2026"
	cases := []struct {
		source, ext, want string
	}{
		{"postgres", ".sql.gz", "scorex_0800AM_30_12_2026.sql.gz"},
		{"mysql", ".sql.gz", "scorex_mysql_0800AM_30_12_2026.sql.gz"},
		{"mongo", ".archive.gz", "scorex_mongo_0800AM_30_12_2026.archive.gz"},
		{"nginx", ".tar.gz", "scorex_nginx_0800AM_30_12_2026.tar.gz"},
	}
	for _, tc := range cases {
		if got := BackupFileName("scorex", tc.source, ts, tc.ext); got != tc.want {
			t.Errorf("BackupFileName(%s) = %q, want %q", tc.source, got, tc.want)
		}
	}
}

func TestPostgresEnabledDefault(t *testing.T) {
	if PostgresEnabled(EnvMap{}) {
		t.Fatal("expected postgres disabled when neither var is set")
	}
	if !PostgresEnabled(EnvMap{"POSTGRES_DATABASE": "appdb"}) {
		t.Fatal("expected postgres enabled when POSTGRES_DATABASE is set")
	}
	if PostgresEnabled(EnvMap{"POSTGRES_DATABASE": "appdb", "POSTGRES_ENABLED": "false"}) {
		t.Fatal("expected postgres disabled when POSTGRES_ENABLED=false")
	}
	if !PostgresEnabled(EnvMap{"POSTGRES_ENABLED": "true"}) {
		t.Fatal("expected postgres enabled when POSTGRES_ENABLED=true")
	}
}

func TestFilterLocalBootstrapIgnoresSheetOnlyKeys(t *testing.T) {
	raw := EnvMap{
		"GSHEET_SYNC_URL":     "https://sheet.example/exec",
		"MYSQL_PASS":          "local-wrong",
		"POSTGRES_HOST":       "10.0.0.1",
		"MONGO_URI":           "mongodb://bad",
		"NGINX_ENABLED":       "true",
		"BACKUP_PROJECT_NAME": "localproj",
	}
	allowed, ignored := FilterLocalBootstrap(raw)
	if allowed.Get("GSHEET_SYNC_URL") != "https://sheet.example/exec" {
		t.Error("expected GSHEET_SYNC_URL to be allowed")
	}
	for _, k := range []string{"MYSQL_PASS", "POSTGRES_HOST", "MONGO_URI", "NGINX_ENABLED", "BACKUP_PROJECT_NAME"} {
		if _, ok := allowed[k]; ok {
			t.Errorf("expected sheet-only key %s to be ignored", k)
		}
	}
	want := "BACKUP_PROJECT_NAME,MONGO_URI,MYSQL_PASS,NGINX_ENABLED,POSTGRES_HOST"
	if strings.Join(ignored, ",") != want {
		t.Errorf("ignored = %v, want %s", ignored, want)
	}
}
