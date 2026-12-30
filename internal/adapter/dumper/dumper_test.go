package dumper

import (
	"archive/tar"
	"compress/gzip"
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

	dst, err := NewNginx().Dump(domain.DumpRequest{
		BackupDir: backupDir,
		BaseName:  "scorex",
		Timestamp: "0800AM_30_12_2026",
		Env: domain.EnvMap{
			"NGINX_CONFIG_DIR": nginxDir,
			"NGINX_EXCLUDE":    "*.bak, snippets/secret*",
		},
	}, log)
	if err != nil {
		t.Fatalf("NginxDumper.Dump failed: %v", err)
	}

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
