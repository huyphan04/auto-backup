package dumper

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"auto-backup/internal/adapter/envfile"
	"auto-backup/internal/domain"
)

func TestPruneOldBackups(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "test.log")
	log := envfile.NewFileLogger(logPath, time.Now)
	oldTime := time.Now().Add(-3 * time.Hour)
	newTime := time.Now().Add(-10 * time.Minute)

	files := map[string]time.Time{
		"old.sql.gz":     oldTime,
		"old.archive.gz": oldTime,
		"old.tar.gz":     oldTime,
		"new.sql.gz":     newTime,
		"new.archive.gz": newTime,
		"new.tar.gz":     newTime,
		"keep.txt":       oldTime,
	}
	for name, mtime := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	NewFSPruner().Prune(dir, time.Now().Add(-1*time.Hour), log)

	for _, removed := range []string{"old.sql.gz", "old.archive.gz", "old.tar.gz"} {
		if _, err := os.Stat(filepath.Join(dir, removed)); !os.IsNotExist(err) {
			t.Errorf("expected %s to be pruned", removed)
		}
	}
	for _, kept := range []string{"new.sql.gz", "new.archive.gz", "new.tar.gz", "keep.txt"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("expected %s to be kept: %v", kept, err)
		}
	}
}

func TestMySQLDefaultsFile(t *testing.T) {
	pass := `p@ss"w\ord with space`
	p, err := WriteMySQLDefaultsFile("127.0.0.1", "3306", "bkuser", pass)
	if err != nil {
		t.Fatalf("WriteMySQLDefaultsFile failed: %v", err)
	}
	defer os.Remove(p)

	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("expected mode 0600, got %o", info.Mode().Perm())
		}
	}

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	wantPass := `password="p@ss\"w\\ord with space"`
	if !strings.Contains(content, wantPass) {
		t.Errorf("expected %q in defaults file, got:\n%s", wantPass, content)
	}

	args := domain.BuildMySQLArgs(p, "mydb")
	for _, a := range args {
		if strings.Contains(a, pass) {
			t.Errorf("password leaked in mysql args: %v", args)
		}
	}
}

func TestMongoConfigFile(t *testing.T) {
	empty, err := WriteMongoConfigFile("", "")
	if err != nil || empty != "" {
		t.Fatalf("expected empty config path when no uri/pass, got %q err=%v", empty, err)
	}

	pass := `sec"ret\123`
	p, err := WriteMongoConfigFile("", pass)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)

	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("expected mode 0600, got %o", info.Mode().Perm())
		}
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), `password: "sec\"ret\\123"`) {
		t.Errorf("unexpected mongo config:\n%s", string(raw))
	}

	uri := `mongodb://user:p@ss@127.0.0.1:27017/admin`
	up, err := WriteMongoConfigFile(uri, pass)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(up)
	uraw, _ := os.ReadFile(up)
	if !strings.Contains(string(uraw), `uri: "mongodb://user:p@ss@127.0.0.1:27017/admin"`) {
		t.Errorf("unexpected mongo uri config:\n%s", string(uraw))
	}

	args := domain.BuildMongoArgs(up, uri, "127.0.0.1", "27017", "user", pass, "admin", "mydb")
	for _, a := range args {
		if strings.Contains(a, pass) || strings.Contains(a, "p@ss") || strings.HasPrefix(a, "--host=") {
			t.Errorf("unexpected arg with uri mode: %v", args)
		}
	}
}

func TestDumpNginxExcludesSSLAndCustom(t *testing.T) {
	nginxDir := t.TempDir()
	backupDir := t.TempDir()
	logPath := filepath.Join(backupDir, "nginx.log")
	log := envfile.NewFileLogger(logPath, time.Now)

	writeFile := func(rel, content string) {
		full := filepath.Join(nginxDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("nginx.conf", "worker_processes auto;\n")
	writeFile("sites-available/app.conf", "server { listen 80; }\n")
	writeFile("conf.d/dh.pem", "DH")
	writeFile("conf.d/temp.bak", "BAK")
	writeFile("ssl/site.key", "SECRET")
	writeFile("ssl/site.crt", "CERT")
	writeFile("certs/ca.cer", "CA")
	writeFile("private/priv.key", "PRIV")
	writeFile("letsencrypt/live/app/fullchain.pem", "LE")
	writeFile("snippets/secret-headers.conf", "add_header X-Secret 1;\n")
	writeFile("snippets/common.conf", "add_header X-Ok 1;\n")

	if runtime.GOOS != "windows" {
		_ = os.MkdirAll(filepath.Join(nginxDir, "sites-enabled"), 0o755)
		if err := os.Symlink("../sites-available/app.conf", filepath.Join(nginxDir, "sites-enabled", "app.conf")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../ssl/site.crt", filepath.Join(nginxDir, "conf.d", "linked.crt")); err != nil {
			t.Fatal(err)
		}
		if os.Geteuid() != 0 {
			unreadable := filepath.Join(nginxDir, "conf.d", "noperm.conf")
			if err := os.WriteFile(unreadable, []byte("locked"), 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })
		}
	}

	outs := NewNginx().Dump(domain.DumpRequest{
		BackupDir: backupDir,
		BaseName:  "scorex",
		Timestamp: "0800AM_30_12_2026",
		Env: domain.EnvMap{
			"NGINX_CONFIG_DIR": nginxDir,
			"NGINX_EXCLUDE":    "*.bak, snippets/secret*",
		},
	}, log)
	if len(outs) != 1 || outs[0].Err != nil {
		t.Fatalf("NginxDumper.Dump failed: %+v", outs)
	}
	dst := outs[0].FilePath

	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)

	entries := make(map[string]tar.Header)
	contents := make(map[string]string)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[hdr.Name] = *hdr
		if hdr.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(tr)
			contents[hdr.Name] = string(b)
		}
	}

	if got := contents["nginx/nginx.conf"]; got != "worker_processes auto;\n" {
		t.Errorf("unexpected nginx.conf content: %q", got)
	}
	if _, ok := entries["nginx/sites-available/app.conf"]; !ok {
		t.Error("expected nginx/sites-available/app.conf")
	}
	if _, ok := entries["nginx/snippets/common.conf"]; !ok {
		t.Error("expected nginx/snippets/common.conf")
	}

	for name := range entries {
		lower := strings.ToLower(name)
		for _, bad := range []string{"/ssl/", "/certs/", "/private/", "/letsencrypt/", ".key", ".pem", ".crt", ".cer", "temp.bak", "secret-headers.conf"} {
			if strings.Contains(lower, bad) {
				t.Errorf("excluded entry leaked into archive: %s", name)
			}
		}
	}

	if runtime.GOOS != "windows" {
		sym, ok := entries["nginx/sites-enabled/app.conf"]
		if !ok || sym.Typeflag != tar.TypeSymlink || sym.Linkname != "../sites-available/app.conf" {
			t.Errorf("expected symlink entry, got ok=%v hdr=%+v", ok, sym)
		}
	}

	logData, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logData), "excluded ") || !strings.Contains(string(logData), "SSL entries") {
		t.Errorf("expected SSL exclusion summary in log, got:\n%s", string(logData))
	}
}

func TestHelperCLIProcess(t *testing.T) {
	if os.Getenv("GO_WANT_DUMPER_HELPER") != "1" {
		return
	}
	mode := os.Getenv("HELPER_TOOL")
	switch mode {
	case "psql-list":
		fmt.Println("template0")
		fmt.Println("template1")
		fmt.Println("postgres")
		fmt.Println("crm")
		fmt.Println("erp")
	case "mysql-list":
		fmt.Println("information_schema")
		fmt.Println("mysql")
		fmt.Println("performance_schema")
		fmt.Println("sys")
		fmt.Println("shop")
		fmt.Println("blog")
	case "mongosh-list":
		var scriptPath string
		for _, a := range os.Args[1:] {
			if strings.HasSuffix(a, ".js") {
				scriptPath = a
			}
			if strings.Contains(a, "secret-pass") {
				fmt.Fprintln(os.Stderr, "password leaked in mongosh argv")
				os.Exit(3)
			}
		}
		if scriptPath == "" {
			fmt.Fprintln(os.Stderr, "missing script path")
			os.Exit(2)
		}
		raw, err := os.ReadFile(scriptPath)
		if err != nil || !strings.Contains(string(raw), "listDatabases") {
			fmt.Fprintf(os.Stderr, "unexpected mongo list script: %v\n%s\n", err, string(raw))
			os.Exit(4)
		}
		fmt.Println("admin")
		fmt.Println("local")
		fmt.Println("config")
		fmt.Println("orders")
		fmt.Println("users")
	case "dump-ok":
		fmt.Printf("DUMP OK args=%s\n", strings.Join(os.Args[1:], " "))
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %s\n", mode)
		os.Exit(1)
	}
	os.Exit(0)
}

func writeFakeCLI(t *testing.T, dir, name, toolMode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		script := filepath.Join(dir, name+".cmd")
		content := fmt.Sprintf("@echo off\r\nset GO_WANT_DUMPER_HELPER=1\r\nset HELPER_TOOL=%s\r\n\"%s\" -test.run=TestHelperCLIProcess -- %%*\r\n", toolMode, exe)
		if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
		return script
	}
	script := filepath.Join(dir, name)
	content := fmt.Sprintf("#!/bin/sh\nGO_WANT_DUMPER_HELPER=1 HELPER_TOOL=%s exec '%s' -test.run=TestHelperCLIProcess -- \"$@\"\n", toolMode, exe)
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestWildcardAndMultiDatabaseDumpers(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	backupDir := filepath.Join(dir, "dumps")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(backupDir, 0o755)

	pgDumpBin := writeFakeCLI(t, binDir, "pg_dump", "dump-ok")
	_ = writeFakeCLI(t, binDir, "psql", "psql-list")
	mysqlDumpBin := writeFakeCLI(t, binDir, "mysqldump", "dump-ok")
	_ = writeFakeCLI(t, binDir, "mysql", "mysql-list")
	mongoDumpBin := writeFakeCLI(t, binDir, "mongodump", "dump-ok")
	_ = writeFakeCLI(t, binDir, "mongosh", "mongosh-list")

	log := envfile.NewFileLogger(filepath.Join(dir, "test.log"), time.Now)
	ts := "0800AM_01_01_2027"

	// 1. Postgres wildcard (* + explicit postgres) -> crm, erp, postgres (template0/template1 excluded)
	pgOuts := NewPostgres().Dump(domain.DumpRequest{
		BackupDir: backupDir,
		BaseName:  "vps",
		Timestamp: ts,
		Env: domain.EnvMap{
			"POSTGRES_ENABLED":  "true",
			"POSTGRES_HOST":     "127.0.0.1",
			"POSTGRES_PORT":     "5432",
			"POSTGRES_USER":     "admin",
			"POSTGRES_PASS":     "secret-pass",
			"POSTGRES_DATABASE": "*, postgres",
			"PG_DUMP_BIN":       pgDumpBin,
		},
	}, log)
	if len(pgOuts) != 3 {
		t.Fatalf("expected 3 postgres outputs (crm, erp, postgres), got %+v", pgOuts)
	}
	wantPG := []struct {
		project string
		file    string
	}{
		{"crm", "crm_postgres_" + ts + ".sql.gz"},
		{"erp", "erp_postgres_" + ts + ".sql.gz"},
		{"postgres", "postgres_postgres_" + ts + ".sql.gz"},
	}
	for i, w := range wantPG {
		if pgOuts[i].Err != nil || pgOuts[i].Project != w.project || filepath.Base(pgOuts[i].FilePath) != w.file {
			t.Errorf("pg[%d] = (project=%q, file=%q, err=%v), want (%q, %q)", i, pgOuts[i].Project, filepath.Base(pgOuts[i].FilePath), pgOuts[i].Err, w.project, w.file)
		}
	}

	// 2. MySQL wildcard -> shop, blog (system DBs excluded)
	myOuts := NewMySQL().Dump(domain.DumpRequest{
		BackupDir: backupDir,
		BaseName:  "vps",
		Timestamp: ts,
		Env: domain.EnvMap{
			"MYSQL_ENABLED":  "true",
			"MYSQL_HOST":     "127.0.0.1",
			"MYSQL_PORT":     "3306",
			"MYSQL_USER":     "root",
			"MYSQL_PASS":     "secret-pass",
			"MYSQL_DATABASE": "*",
			"MYSQL_DUMP_BIN": mysqlDumpBin,
		},
	}, log)
	if len(myOuts) != 2 {
		t.Fatalf("expected 2 mysql outputs (shop, blog), got %+v", myOuts)
	}
	wantMy := []struct {
		project string
		file    string
	}{
		{"shop", "shop_mysql_" + ts + ".sql.gz"},
		{"blog", "blog_mysql_" + ts + ".sql.gz"},
	}
	for i, w := range wantMy {
		if myOuts[i].Err != nil || myOuts[i].Project != w.project || filepath.Base(myOuts[i].FilePath) != w.file {
			t.Errorf("mysql[%d] = (project=%q, file=%q, err=%v), want (%q, %q)", i, myOuts[i].Project, filepath.Base(myOuts[i].FilePath), myOuts[i].Err, w.project, w.file)
		}
	}

	// 3. MongoDB wildcard -> orders, users (admin/local/config excluded; password never in argv)
	mgOuts := NewMongo().Dump(domain.DumpRequest{
		BackupDir: backupDir,
		BaseName:  "vps",
		Timestamp: ts,
		Env: domain.EnvMap{
			"MONGO_ENABLED":  "true",
			"MONGO_HOST":     "127.0.0.1",
			"MONGO_PORT":     "27017",
			"MONGO_USER":     "root",
			"MONGO_PASS":     "secret-pass",
			"MONGO_AUTH_DB":  "admin",
			"MONGO_DATABASE": "*",
			"MONGO_DUMP_BIN": mongoDumpBin,
		},
	}, log)
	if len(mgOuts) != 2 {
		t.Fatalf("expected 2 mongo outputs (orders, users), got %+v", mgOuts)
	}
	wantMg := []struct {
		project string
		file    string
	}{
		{"orders", "orders_mongo_" + ts + ".archive.gz"},
		{"users", "users_mongo_" + ts + ".archive.gz"},
	}
	for i, w := range wantMg {
		if mgOuts[i].Err != nil || mgOuts[i].Project != w.project || filepath.Base(mgOuts[i].FilePath) != w.file {
			t.Errorf("mongo[%d] = (project=%q, file=%q, err=%v), want (%q, %q)", i, mgOuts[i].Project, filepath.Base(mgOuts[i].FilePath), mgOuts[i].Err, w.project, w.file)
		}
	}
}

func TestMongoListScriptFilePermissionsAndContent(t *testing.T) {
	p, err := WriteMongoListScriptFile(domain.MongoInstance{
		Host:   "127.0.0.1",
		Port:   "27018",
		User:   "u@1",
		Pass:   `p@ss/w"ord`,
		AuthDB: "admin",
	})
	if err != nil {
		t.Fatalf("WriteMongoListScriptFile failed: %v", err)
	}
	defer os.Remove(p)

	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("expected mode 0600, got %o", info.Mode().Perm())
		}
	}
	raw, _ := os.ReadFile(p)
	content := string(raw)
	if !strings.Contains(content, "127.0.0.1:27018") || !strings.Contains(content, "authSource=admin") || !strings.Contains(content, "listDatabases") {
		t.Errorf("unexpected mongo list script:\n%s", content)
	}
}
