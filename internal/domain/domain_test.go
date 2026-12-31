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
	if !strings.Contains(svc, "ExecStart=/opt/auto-backup/auto-backup run --scheduled") {
		t.Errorf("unexpected ExecStart in service:\n%s", svc)
	}
	if !strings.Contains(tmr, "OnCalendar=*-*-* *:00:00") {
		t.Errorf("unexpected OnCalendar in timer:\n%s", tmr)
	}
}

func TestBackupIntervalSchedule(t *testing.T) {
	if got := ResolveBackupIntervalHours(EnvMap{}); got != 4 {
		t.Errorf("default interval = %d, want 4", got)
	}
	if got := ResolveBackupIntervalHours(EnvMap{"BACKUP_INTERVAL_HOURS": "24"}); got != 24 {
		t.Errorf("24h interval = %d, want 24", got)
	}
	if got := ResolveBackupIntervalHours(EnvMap{"BACKUP_INTERVAL_HOURS": "0"}); got != 4 {
		t.Errorf("invalid 0 interval = %d, want fallback 4", got)
	}

	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if due, _ := IsBackupDue(time.Time{}, base, 24); !due {
		t.Error("expected due=true when no previous run exists")
	}
	if due, _ := IsBackupDue(base, base.Add(12*time.Hour), 24); due {
		t.Error("expected due=false after 12h with 24h interval")
	}
	if due, _ := IsBackupDue(base, base.Add(23*time.Hour+59*time.Minute), 24); !due {
		t.Error("expected due=true within 2-minute jitter tolerance of 24h")
	}
	if due, _ := IsBackupDue(base, base.Add(24*time.Hour), 24); !due {
		t.Error("expected due=true at exact 24h")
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

func TestParseDatabaseSpec(t *testing.T) {
	dbs, wild := ParseDatabaseSpec("  crm , erp, crm ,  ")
	if wild || strings.Join(dbs, ",") != "crm,erp" {
		t.Fatalf("got dbs=%v wild=%v, want [crm erp] false", dbs, wild)
	}

	dbs, wild = ParseDatabaseSpec("*")
	if !wild || len(dbs) != 0 {
		t.Fatalf("got dbs=%v wild=%v, want [] true", dbs, wild)
	}

	dbs, wild = ParseDatabaseSpec("*, postgres, app")
	if !wild || strings.Join(dbs, ",") != "postgres,app" {
		t.Fatalf("got dbs=%v wild=%v, want [postgres app] true", dbs, wild)
	}

	if got := ResolveBaseName(EnvMap{"POSTGRES_DATABASE": "*"}); got != "backup" {
		t.Errorf("ResolveBaseName(*) = %q, want backup", got)
	}
	if got := ResolveBaseName(EnvMap{"POSTGRES_DATABASE": "crm, erp"}); got != "crm" {
		t.Errorf("ResolveBaseName(crm, erp) = %q, want crm", got)
	}
}

func TestResolveMultiInstancesAndTagDisambiguation(t *testing.T) {
	env := EnvMap{
		"POSTGRES_ENABLED":    "true",
		"POSTGRES_NAME":       "crm",
		"POSTGRES_HOST":       "127.0.0.1",
		"POSTGRES_PORT":       "5432",
		"POSTGRES_DATABASE":   "db1, db2",
		"PG_DUMP_BIN":         "/usr/bin/pg_dump",
		"POSTGRES_10_ENABLED": "true",
		"POSTGRES_10_NAME":    "erp",
		"POSTGRES_10_PORT":    "5440",
		"POSTGRES_10_DATABASE": "*",
		"POSTGRES_2_ENABLED":  "true",
		"POSTGRES_2_NAME":     "CRM", // intentional case-insensitive duplicate of instance 1
		"POSTGRES_2_PORT":     "5433",
		"POSTGRES_2_DATABASE": "app",
		"POSTGRES_2_DUMP_BIN": "/usr/lib/postgresql/17/bin/pg_dump",
		"POSTGRES_3_ENABLED":  "false",
		"POSTGRES_3_DATABASE": "ignored",
	}

	instances := ResolvePostgresInstances(env)
	if len(instances) != 3 {
		t.Fatalf("expected 3 enabled postgres instances, got %d: %+v", len(instances), instances)
	}
	// Numeric order: 1, 2, 10
	if instances[0].Index != 1 || instances[1].Index != 2 || instances[2].Index != 10 {
		t.Fatalf("unexpected instance order: %d, %d, %d", instances[0].Index, instances[1].Index, instances[2].Index)
	}
	// Duplicate label disambiguated with _inst<N>
	if instances[0].Tag != "crm_inst1" || instances[1].Tag != "CRM_inst2" || instances[2].Tag != "erp" {
		t.Errorf("unexpected tags: %q, %q, %q", instances[0].Tag, instances[1].Tag, instances[2].Tag)
	}
	if instances[1].DumpBin != "/usr/lib/postgresql/17/bin/pg_dump" {
		t.Errorf("expected custom dump bin on instance 2, got %q", instances[1].DumpBin)
	}
	if instances[2].DumpBin != "/usr/bin/pg_dump" {
		t.Errorf("expected instance 10 to inherit PG_DUMP_BIN, got %q", instances[2].DumpBin)
	}

	// SourceEnabled true when only indexed instance is enabled
	onlySecond := EnvMap{
		"MYSQL_ENABLED":     "false",
		"MYSQL_2_ENABLED":   "true",
		"MYSQL_2_DATABASE":  "shop",
		"MONGO_ENABLED":     "false",
		"MONGO_2_ENABLED":   "true",
		"MONGO_2_HOST":      "127.0.0.1",
		"POSTGRES_ENABLED":  "false",
		"POSTGRES_2_ENABLED": "true",
		"POSTGRES_2_DATABASE": "pg2",
	}
	for _, src := range []string{"postgres", "mysql", "mongo"} {
		if !SourceEnabled(onlySecond, src) {
			t.Errorf("expected SourceEnabled(%s) = true when instance 2 is enabled", src)
		}
	}
}

func TestResolveProjectAndProjectFileName(t *testing.T) {
	projectCases := []struct {
		name  string
		label string
		tag   string
		db    string
		want  string
	}{
		{"labeled uses tag", "proj-a", "proj-a", "app", "proj-a"},
		{"duplicate label uses disambiguated tag", "proj-a", "proj-a_inst2", "app", "proj-a_inst2"},
		{"unlabeled multi-db uses db", "", "", "crm", "crm"},
		{"unlabeled extra container uses db", "", "inst3", "app", "app"},
		{"unlabeled full-instance mongo uses tag", "", "inst2", "", "inst2"},
	}
	for _, tc := range projectCases {
		if got := ResolveProject(tc.label, tc.tag, tc.db); got != tc.want {
			t.Errorf("%s: ResolveProject(%q, %q, %q) = %q, want %q", tc.name, tc.label, tc.tag, tc.db, got, tc.want)
		}
	}

	ts := "0800AM_01_01_2027"
	fileCases := []struct {
		name    string
		project string
		source  string
		db      string
		ext     string
		want    string
	}{
		{"project differs from db", "proj-a", "postgres", "app", ".sql.gz", "proj-a_postgres_app_0800AM_01_01_2027.sql.gz"},
		{"project equals db omits db", "kol", "postgres", "kol", ".sql.gz", "kol_postgres_0800AM_01_01_2027.sql.gz"},
		{"project equals db case-insensitive", "kol", "mysql", "KOL", ".sql.gz", "kol_mysql_0800AM_01_01_2027.sql.gz"},
		{"dash vs underscore keeps db", "adserver-dsp", "postgres", "adserver_dsp", ".sql.gz", "adserver-dsp_postgres_adserver_dsp_0800AM_01_01_2027.sql.gz"},
		{"empty db mongo full", "inst2", "mongo", "", ".archive.gz", "inst2_mongo_0800AM_01_01_2027.archive.gz"},
	}
	for _, tc := range fileCases {
		if got := ProjectFileName(tc.project, tc.source, tc.db, ts, tc.ext); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	if !IsPostgresSystemDB("template0") || !IsPostgresSystemDB("postgres") || IsPostgresSystemDB("crm") {
		t.Error("unexpected IsPostgresSystemDB result")
	}
	if !IsMySQLSystemDB("information_schema") || !IsMySQLSystemDB("MYSQL") || IsMySQLSystemDB("shop") {
		t.Error("unexpected IsMySQLSystemDB result")
	}
	if !IsMongoSystemDB("admin") || !IsMongoSystemDB("local") || !IsMongoSystemDB("config") || IsMongoSystemDB("app") {
		t.Error("unexpected IsMongoSystemDB result")
	}
}

func TestSecurityValidatorsAndRedaction(t *testing.T) {
	// Dump binary allowlist
	if err := ValidateDumpBin("postgres", "/usr/bin/pg_dump"); err != nil {
		t.Errorf("expected pg_dump allowed: %v", err)
	}
	if err := ValidateDumpBin("mysql", "mariadb-dump"); err != nil {
		t.Errorf("expected mariadb-dump allowed: %v", err)
	}
	if err := ValidateDumpBin("mongo", "mongodump"); err != nil {
		t.Errorf("expected mongodump allowed: %v", err)
	}
	for _, tc := range [][2]string{
		{"postgres", "/bin/sh"},
		{"mysql", "/usr/bin/curl"},
		{"mongo", "../pg_dump"},
		{"postgres", "/usr/bin/mysqldump"},
	} {
		if err := ValidateDumpBin(tc[0], tc[1]); err == nil {
			t.Errorf("ValidateDumpBin(%q, %q) expected error, got nil", tc[0], tc[1])
		}
	}

	// Database name validation & mysqldump '--' separator
	if err := ValidateDatabaseName("--result-file=/tmp/pwn"); err == nil {
		t.Error("expected leading '-' db name to be rejected")
	}
	if err := ValidateDatabaseName("app_prod"); err != nil {
		t.Errorf("expected normal db name allowed: %v", err)
	}
	args := BuildMySQLArgs("/tmp/x.cnf", "mydb")
	if len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != "mydb" {
		t.Errorf("expected '--' separator before db name in BuildMySQLArgs, got %v", args)
	}

	// Remote cache path confinement
	cleaned, warns := SanitizeRemoteCachePaths(EnvMap{
		"NGINX_CONFIG_DIR": "/opt/auto-backup",
		"BACKUP_DIR":       "/etc",
		"LOG_FILE":         "/etc/shadow",
		"POSTGRES_HOST":    "127.0.0.1",
	})
	if len(warns) != 3 {
		t.Errorf("expected 3 path warnings, got %v", warns)
	}
	for _, k := range []string{"NGINX_CONFIG_DIR", "BACKUP_DIR", "LOG_FILE"} {
		if _, ok := cleaned[k]; ok {
			t.Errorf("expected unsafe remote %s to be stripped", k)
		}
	}
	safeCleaned, safeWarns := SanitizeRemoteCachePaths(EnvMap{
		"NGINX_CONFIG_DIR": "/etc/nginx",
		"BACKUP_DIR":       "/opt/auto-backup/dumps",
		"LOG_FILE":         "/var/log/auto-backup.log",
	})
	if len(safeWarns) != 0 || safeCleaned["NGINX_CONFIG_DIR"] != "/etc/nginx" {
		t.Errorf("expected safe default paths preserved, got warns=%v cleaned=%v", safeWarns, safeCleaned)
	}

	// Secret collection & redaction
	secrets := CollectSecrets(EnvMap{
		"MONGO_URI":       "mongodb://u:supersecret@127.0.0.1:27017",
		"GSHEET_SYNC_URL": "https://script.google.com/macros/s/SECRET_DEPLOY/exec",
		"POSTGRES_HOST":   "127.0.0.1",
	})
	redacted := RedactSecrets("failed connecting to mongodb://u:supersecret@127.0.0.1:27017 and https://script.google.com/macros/s/SECRET_DEPLOY/exec", secrets)
	if strings.Contains(redacted, "supersecret") || strings.Contains(redacted, "SECRET_DEPLOY") {
		t.Errorf("secrets leaked after RedactSecrets: %q", redacted)
	}
}
