package usecase_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"auto-backup/internal/adapter/dumper"
	"auto-backup/internal/adapter/envfile"
	"auto-backup/internal/adapter/notifier"
	"auto-backup/internal/adapter/sheets"
	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

func TestGenerateClientToken(t *testing.T) {
	tok, hash, err := usecase.GenerateClientToken()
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

func TestRunLocalFallbackWhenSheetURLMissing(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	cachePath := filepath.Join(dir, ".env.cache")
	_ = os.WriteFile(envPath, []byte("SHAREPOINT_ENABLED=false\n"), 0o600)

	store := envfile.NewStore()
	syncSvc := usecase.NewSyncService(store, sheets.NewClient())
	svc := usecase.NewBackupService(store, envfile.NewLogResolver(time.Now), syncSvc, dumper.All(), nil, dumper.NewFSPruner(), nil, nil, time.Now)

	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath}); err == nil || !strings.Contains(err.Error(), "no backup source enabled") {
		t.Fatalf("expected no backup source enabled error from RunCycle, got: %v", err)
	}
	if _, err := svc.BackupOnly(usecase.BackupOptions{EnvFile: envPath, CacheFile: cachePath}); err == nil || !strings.Contains(err.Error(), "no backup source enabled") {
		t.Fatalf("expected no backup source enabled error from BackupOnly, got: %v", err)
	}
}

func TestScheduledRunRespectsBackupIntervalHours(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	backupDir := filepath.Join(dir, "dumps")
	logPath := filepath.Join(dir, "backup.log")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(backupDir, 0o755)

	pgOK := writeFakeDumper(t, binDir, "pg_dump", "ok")
	sheetEnv := map[string]string{
		"BACKUP_PROJECT_NAME":   "sched",
		"BACKUP_INTERVAL_HOURS": "24",
		"RETENTION_HOURS":       "168",
		"SHAREPOINT_ENABLED":    "false",
		"ONEDRIVE_ENABLED":      "false",
		"POSTGRES_DATABASE":     "app",
		"PG_DUMP_BIN":           pgOK,
	}
	sheetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "env": sheetEnv})
	}))
	defer sheetSrv.Close()

	envPath := filepath.Join(dir, ".env")
	cachePath := filepath.Join(dir, ".env.cache")
	_ = os.WriteFile(envPath, []byte(fmt.Sprintf(
		"GSHEET_SYNC_URL=%s\nGSHEET_CLIENT_ID=c1\nGSHEET_SYNC_TOKEN=t1\nGSHEET_WORKSHEET=sched\nBACKUP_DIR=%s\nLOG_FILE=%s\n",
		sheetSrv.URL, backupDir, logPath,
	)), 0o600)

	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	store := envfile.NewStore()
	syncSvc := usecase.NewSyncService(store, sheets.NewInsecureClientForTest())
	svc := usecase.NewBackupService(store, envfile.NewLogResolver(clock), syncSvc, dumper.All(), nil, dumper.NewFSPruner(), nil, nil, clock)

	// 1st scheduled run: no .last-backup -> runs backup.
	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath, Scheduled: true}); err != nil {
		t.Fatalf("first scheduled run failed: %v", err)
	}
	countDumps := func() int {
		entries, _ := os.ReadDir(backupDir)
		n := 0
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".sql.gz") {
				n++
			}
		}
		return n
	}
	if got := countDumps(); got != 1 {
		t.Fatalf("expected 1 dump after first run, got %d", got)
	}

	// 2nd scheduled run 12h later -> skipped.
	now = now.Add(12 * time.Hour)
	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath, Scheduled: true}); err != nil {
		t.Fatalf("second scheduled run failed: %v", err)
	}
	if got := countDumps(); got != 1 {
		t.Fatalf("expected dump count still 1 when skipped at +12h, got %d", got)
	}

	// 3rd scheduled run at +24h -> runs again.
	now = now.Add(12 * time.Hour)
	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath, Scheduled: true}); err != nil {
		t.Fatalf("third scheduled run failed: %v", err)
	}
	if got := countDumps(); got != 2 {
		t.Fatalf("expected 2 dumps after +24h run, got %d", got)
	}
}

func TestHelperDumperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	mode := os.Getenv("HELPER_MODE")
	if mode == "fail" {
		fmt.Fprintln(os.Stderr, "simulated dump failure")
		os.Exit(1)
	}
	if mode == "check-mysql-pass" {
		var defaultsFile string
		for _, a := range os.Args[1:] {
			if strings.HasPrefix(a, "--defaults-extra-file=") {
				defaultsFile = strings.TrimPrefix(a, "--defaults-extra-file=")
			}
		}
		b, err := os.ReadFile(defaultsFile)
		if err != nil || !strings.Contains(string(b), `password="sheet-secret"`) {
			fmt.Fprintf(os.Stderr, "unexpected mysql defaults: %v %s\n", err, string(b))
			os.Exit(2)
		}
	}
	fmt.Printf("FAKE DUMP (%s)\n", mode)
	os.Exit(0)
}

func writeFakeDumper(t *testing.T, dir, name, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		script := filepath.Join(dir, name+".cmd")
		content := fmt.Sprintf("@echo off\r\nset GO_WANT_HELPER_PROCESS=1\r\nset HELPER_MODE=%s\r\n\"%s\" -test.run=TestHelperDumperProcess -- %%*\r\n", mode, exe)
		if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
		return script
	}
	script := filepath.Join(dir, name)
	content := fmt.Sprintf("#!/bin/sh\nGO_WANT_HELPER_PROCESS=1 HELPER_MODE=%s exec '%s' -test.run=TestHelperDumperProcess -- \"$@\"\n", mode, exe)
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestRunContinuesAfterSourceFailureAndUsesSheetCreds(t *testing.T) {
	dir := t.TempDir()
	binOK := filepath.Join(dir, "bin-ok")
	binFail := filepath.Join(dir, "bin-fail")
	binCheck := filepath.Join(dir, "bin-check")
	backupDir := filepath.Join(dir, "dumps")
	logPath := filepath.Join(dir, "backup.log")
	_ = os.MkdirAll(binOK, 0o755)
	_ = os.MkdirAll(binFail, 0o755)
	_ = os.MkdirAll(binCheck, 0o755)
	_ = os.MkdirAll(backupDir, 0o755)

	pgFake := writeFakeDumper(t, binOK, "pg_dump", "ok")
	mysqlFail := writeFakeDumper(t, binFail, "mysqldump", "fail")
	mysqlCheck := writeFakeDumper(t, binCheck, "mysqldump", "check-mysql-pass")
	mongoFake := writeFakeDumper(t, binOK, "mongodump", "ok")

	sheetEnv := map[string]string{
		"BACKUP_PROJECT_NAME": "demo",
		"SHAREPOINT_ENABLED":  "false",
		"ONEDRIVE_ENABLED":    "false",
		"POSTGRES_DATABASE":   "pgdb",
		"PG_DUMP_BIN":         pgFake,
		"MYSQL_ENABLED":       "true",
		"MYSQL_DATABASE":      "mydb",
		"MYSQL_PASS":          "sheet-secret",
		"MYSQL_DUMP_BIN":      mysqlFail,
		"MONGO_ENABLED":       "true",
		"MONGO_DATABASE":      "mgdb",
		"MONGO_DUMP_BIN":      mongoFake,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "env": sheetEnv})
	}))
	defer srv.Close()

	envPath := filepath.Join(dir, ".env")
	cachePath := filepath.Join(dir, ".env.cache")
	_ = os.WriteFile(envPath, []byte(fmt.Sprintf(
		"GSHEET_SYNC_URL=%s\nGSHEET_CLIENT_ID=c1\nGSHEET_SYNC_TOKEN=t1\nGSHEET_WORKSHEET=demo\nBACKUP_DIR=%s\nLOG_FILE=%s\nMYSQL_PASS=local-wrong\n",
		srv.URL, backupDir, logPath,
	)), 0o600)

	store := envfile.NewStore()
	syncSvc := usecase.NewSyncService(store, sheets.NewInsecureClientForTest())
	svc := usecase.NewBackupService(store, envfile.NewLogResolver(time.Now), syncSvc, dumper.All(), nil, dumper.NewFSPruner(), nil, nil, time.Now)

	// Sub-test 1: MySQL fails, Postgres and Mongo still succeed, no .tmp left.
	err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath})
	if err == nil || !strings.Contains(err.Error(), "mysql") {
		t.Fatalf("expected error mentioning mysql, got: %v", err)
	}
	entries, _ := os.ReadDir(backupDir)
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file: %s", e.Name())
		}
		names = append(names, e.Name())
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, ".sql.gz") || !strings.Contains(joined, ".archive.gz") {
		t.Errorf("expected postgres and mongo dumps to exist, got: %v", names)
	}
	if strings.Contains(joined, "_mysql_") {
		t.Errorf("did not expect mysql dump on failure, got: %v", names)
	}

	logBytes, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logBytes), "WARNING: key MYSQL_PASS in .env is ignored") {
		t.Errorf("expected ignored MYSQL_PASS warning in log, got:\n%s", string(logBytes))
	}

	// Sub-test 2: sheet password wins over wrong local .env password.
	sheetEnv["MYSQL_DUMP_BIN"] = mysqlCheck
	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath}); err != nil {
		t.Fatalf("expected success using sheet password, got: %v", err)
	}
}

func TestRunCycleDispatchesDiscordAndTelegramNotificationsAndIsolatesErrors(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	backupDir := filepath.Join(dir, "dumps")
	logPath := filepath.Join(dir, "backup.log")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(backupDir, 0o755)

	pgFake := writeFakeDumper(t, binDir, "pg_dump", "ok")
	mysqlFail := writeFakeDumper(t, binDir, "mysqldump", "fail")

	var discordBodies []string
	discordFail := false
	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if discordFail {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		discordBodies = append(discordBodies, string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discordSrv.Close()

	var telegramBodies []string
	telegramSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		telegramBodies = append(telegramBodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer telegramSrv.Close()

	sheetEnv := map[string]string{
		"SERVER_NAME":         "vps-prod-01",
		"SERVER_IP":           "203.0.113.10",
		"BACKUP_PROJECT_NAME": "billing",
		"SHAREPOINT_ENABLED":  "false",
		"ONEDRIVE_ENABLED":    "false",
		"POSTGRES_DATABASE":   "billingdb",
		"PG_DUMP_BIN":         pgFake,
		"MYSQL_ENABLED":       "true",
		"MYSQL_DATABASE":      "mydb",
		"MYSQL_DUMP_BIN":      mysqlFail,
		"DISCORD_ENABLED":     "true",
		"DISCORD_WEBHOOK_URL": discordSrv.URL + "/webhook",
		"TELEGRAM_ENABLED":    "true",
		"TELEGRAM_BOT_TOKEN":  "123:ABC",
		"TELEGRAM_CHAT_ID":    "-100987654321",
	}

	sheetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "env": sheetEnv})
	}))
	defer sheetSrv.Close()

	envPath := filepath.Join(dir, ".env")
	cachePath := filepath.Join(dir, ".env.cache")
	_ = os.WriteFile(envPath, []byte(fmt.Sprintf(
		"GSHEET_SYNC_URL=%s\nGSHEET_CLIENT_ID=c1\nGSHEET_SYNC_TOKEN=t1\nGSHEET_WORKSHEET=billing\nBACKUP_DIR=%s\nLOG_FILE=%s\n",
		sheetSrv.URL, backupDir, logPath,
	)), 0o600)

	fixedNow := time.Date(2026, 12, 30, 23, 30, 0, 0, time.UTC)
	ticks := 0
	clock := func() time.Time {
		ticks++
		return fixedNow.Add(time.Duration(ticks) * time.Second)
	}

	store := envfile.NewStore()
	syncSvc := usecase.NewSyncService(store, sheets.NewInsecureClientForTest())
	notifiers := []usecase.Notifier{
		notifier.NewDiscordWithAllowAnyURL(),
		notifier.NewTelegramWithRoot(telegramSrv.URL),
	}
	svc := usecase.NewBackupService(
		store,
		envfile.NewLogResolver(clock),
		syncSvc,
		dumper.All(),
		nil,
		dumper.NewFSPruner(),
		notifiers,
		notifier.NewHostIPResolver(),
		clock,
	)

	// 1) Partial failure -> 1 summary notification per channel with error + created PG file + IP.
	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath}); err == nil {
		t.Fatal("expected cycle error when mysql fails")
	}
	if len(discordBodies) != 1 || len(telegramBodies) != 1 {
		t.Fatalf("expected 1 notification each, got discord=%d telegram=%d", len(discordBodies), len(telegramBodies))
	}
	for _, want := range []string{"Lỗi", "vps-prod-01", "203.0.113.10", "billing_", ".sql.gz", "mysql"} {
		if !strings.Contains(discordBodies[0], want) {
			t.Errorf("discord summary missing %q: %s", want, discordBodies[0])
		}
	}
	for _, want := range []string{"-100987654321", "BACKUP LỖI", "203.0.113.10", "billing_", ".sql.gz"} {
		if !strings.Contains(telegramBodies[0], want) {
			t.Errorf("telegram summary missing %q: %s", want, telegramBodies[0])
		}
	}

	// 2) Full success when Discord fails (HTTP 429) -> cycle still succeeds and Telegram still receives notification.
	sheetEnv["MYSQL_ENABLED"] = "false"
	discordFail = true
	if err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath}); err != nil {
		t.Fatalf("expected cycle success despite discord webhook failure, got: %v", err)
	}
	if len(telegramBodies) != 2 || !strings.Contains(telegramBodies[1], "BACKUP THÀNH CÔNG") {
		t.Fatalf("expected second telegram notification with success, got: %v", telegramBodies)
	}
	logBytes, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logBytes), "WARNING: discord notification failed") {
		t.Errorf("expected discord warning in log, got:\n%s", string(logBytes))
	}

	// 3) TestNotify sends test message when discord recovers.
	discordFail = false
	sent, err := svc.TestNotify(envPath, cachePath)
	if err != nil {
		t.Fatalf("TestNotify failed: %v", err)
	}
	if strings.Join(sent, ",") != "discord,telegram" {
		t.Errorf("unexpected TestNotify sent channels: %v", sent)
	}
	_ = domain.BackupStatusSuccess
}

func TestRunCycleMultiContainerAndMultiDBPartialFailure(t *testing.T) {
	dir := t.TempDir()
	binOK := filepath.Join(dir, "bin-ok")
	binFail := filepath.Join(dir, "bin-fail")
	backupDir := filepath.Join(dir, "dumps")
	logPath := filepath.Join(dir, "backup.log")
	_ = os.MkdirAll(binOK, 0o755)
	_ = os.MkdirAll(binFail, 0o755)
	_ = os.MkdirAll(backupDir, 0o755)

	pgOK := writeFakeDumper(t, binOK, "pg_dump", "ok")
	pgFail := writeFakeDumper(t, binFail, "pg_dump", "fail")

	var discordBody string
	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		discordBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discordSrv.Close()

	nginxDir := filepath.Join(dir, "nginx")
	_ = os.MkdirAll(nginxDir, 0o755)
	_ = os.WriteFile(filepath.Join(nginxDir, "nginx.conf"), []byte("events {}\n"), 0o644)

	sheetEnv := map[string]string{
		"SERVER_NAME":         "vps-docker-01",
		"SERVER_IP":           "10.0.0.5",
		"BACKUP_PROJECT_NAME": "vps-docker",
		"SHAREPOINT_ENABLED":  "false",
		"ONEDRIVE_ENABLED":    "true",
		// Container 1: 2 DBs (succeeds)
		"POSTGRES_ENABLED":  "true",
		"POSTGRES_NAME":     "proj-a",
		"POSTGRES_HOST":     "127.0.0.1",
		"POSTGRES_PORT":     "5432",
		"POSTGRES_DATABASE": "auth, billing",
		"PG_DUMP_BIN":       pgOK,
		// Container 2: fails
		"POSTGRES_2_ENABLED":  "true",
		"POSTGRES_2_NAME":     "proj-b",
		"POSTGRES_2_HOST":     "127.0.0.1",
		"POSTGRES_2_PORT":     "5433",
		"POSTGRES_2_DATABASE": "app",
		"POSTGRES_2_DUMP_BIN": pgFail,
		// Container 3: unlabeled container with DB "app" (succeeds -> project = "app")
		"POSTGRES_3_ENABLED":  "true",
		"POSTGRES_3_HOST":     "127.0.0.1",
		"POSTGRES_3_PORT":     "5434",
		"POSTGRES_3_DATABASE": "app",
		// nginx: server-level backup stays in root (subDir = "")
		"NGINX_ENABLED":       "true",
		"DISCORD_ENABLED":     "true",
		"DISCORD_WEBHOOK_URL": discordSrv.URL + "/hook",
	}

	sheetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "env": sheetEnv})
	}))
	defer sheetSrv.Close()

	envPath := filepath.Join(dir, ".env")
	cachePath := filepath.Join(dir, ".env.cache")
	_ = os.WriteFile(envPath, []byte(fmt.Sprintf(
		"GSHEET_SYNC_URL=%s\nGSHEET_CLIENT_ID=c1\nGSHEET_SYNC_TOKEN=t1\nGSHEET_WORKSHEET=vps-docker\nBACKUP_DIR=%s\nLOG_FILE=%s\nNGINX_CONFIG_DIR=%s\n",
		sheetSrv.URL, backupDir, logPath, nginxDir,
	)), 0o600)

	fixedNow := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return fixedNow }

	fakeOD := &recordingUploader{name: "onedrive"}
	store := envfile.NewStore()
	syncSvc := usecase.NewSyncService(store, sheets.NewInsecureClientForTest())
	svc := usecase.NewBackupService(
		store,
		envfile.NewLogResolver(clock),
		syncSvc,
		dumper.All(),
		[]usecase.Uploader{fakeOD},
		dumper.NewFSPruner(),
		[]usecase.Notifier{notifier.NewDiscordWithAllowAnyURL()},
		notifier.NewHostIPResolver(),
		clock,
	)

	err := svc.RunCycle(usecase.CycleOptions{EnvFile: envPath, CacheFile: cachePath})
	if err == nil || !strings.Contains(err.Error(), "postgres[proj-b/app]") {
		t.Fatalf("expected failure naming postgres[proj-b/app], got: %v", err)
	}

	entries, _ := os.ReadDir(backupDir)
	gotFiles := make(map[string]bool)
	for _, e := range entries {
		gotFiles[e.Name()] = true
	}
	wantFiles := map[string]string{
		"proj-a_postgres_auth_0800AM_01_01_2027.sql.gz":    "proj-a",
		"proj-a_postgres_billing_0800AM_01_01_2027.sql.gz": "proj-a",
		"app_postgres_0800AM_01_01_2027.sql.gz":            "app",
		"vps-docker_nginx_0800AM_01_01_2027.tar.gz":        "",
	}
	for wf := range wantFiles {
		if !gotFiles[wf] {
			t.Errorf("expected dump file %s to exist, got: %v", wf, gotFiles)
		}
	}
	if len(gotFiles) != len(wantFiles) {
		t.Errorf("expected %d dump files, got %d: %v", len(wantFiles), len(gotFiles), gotFiles)
	}

	if len(fakeOD.uploads) != len(wantFiles) {
		t.Fatalf("expected %d OneDrive uploads, got %+v", len(wantFiles), fakeOD.uploads)
	}
	for _, rec := range fakeOD.uploads {
		wantSub, ok := wantFiles[rec.fileName]
		if !ok {
			t.Errorf("unexpected upload file %q (subDir=%q)", rec.fileName, rec.subDir)
			continue
		}
		if rec.subDir != wantSub {
			t.Errorf("upload %q: subDir = %q, want %q", rec.fileName, rec.subDir, wantSub)
		}
	}

	for _, want := range []string{
		"proj-a_postgres_auth_0800AM_01_01_2027.sql.gz",
		"proj-a_postgres_billing_0800AM_01_01_2027.sql.gz",
		"app_postgres_0800AM_01_01_2027.sql.gz",
		"vps-docker_nginx_0800AM_01_01_2027.tar.gz",
		"postgres[proj-b/app]",
	} {
		if !strings.Contains(discordBody, want) {
			t.Errorf("discord notification missing %q: %s", want, discordBody)
		}
	}
}

type uploadRecord struct {
	fileName string
	subDir   string
}

type recordingUploader struct {
	name    string
	uploads []uploadRecord
}

func (u *recordingUploader) Name() string { return u.name }

func (u *recordingUploader) Upload(_ domain.EnvMap, filePath, subDir string, _ usecase.Logger) (string, error) {
	u.uploads = append(u.uploads, uploadRecord{
		fileName: filepath.Base(filePath),
		subDir:   subDir,
	})
	return "uploaded", nil
}
