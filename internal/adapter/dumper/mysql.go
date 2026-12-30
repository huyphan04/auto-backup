package dumper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type MySQLDumper struct{}

func NewMySQL() *MySQLDumper { return &MySQLDumper{} }

func (d *MySQLDumper) Name() string { return "mysql" }

func WriteMySQLDefaultsFile(host, port, user, pass string) (string, error) {
	f, err := os.CreateTemp("", "auto-backup-mysql-*.cnf")
	if err != nil {
		return "", fmt.Errorf("failed to create mysql defaults file: %w", err)
	}
	name := f.Name()

	var b strings.Builder
	b.WriteString("[client]\n")
	if host != "" {
		fmt.Fprintf(&b, "host=%s\n", host)
	}
	if port != "" {
		fmt.Fprintf(&b, "port=%s\n", port)
	}
	if user != "" {
		fmt.Fprintf(&b, "user=%s\n", user)
	}
	if pass != "" {
		fmt.Fprintf(&b, "password=%s\n", domain.EscapeOptionQuoted(pass))
	}

	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func (d *MySQLDumper) Dump(req domain.DumpRequest, log usecase.Logger) (string, error) {
	mysqlDB := strings.TrimSpace(req.Env.Get("MYSQL_DATABASE"))
	if mysqlDB == "" {
		return "", fmt.Errorf("MYSQL_DATABASE is required")
	}

	if err := os.MkdirAll(req.BackupDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err)
	}

	defaultsFile, err := WriteMySQLDefaultsFile(
		strings.TrimSpace(req.Env.Get("MYSQL_HOST")),
		strings.TrimSpace(req.Env.Get("MYSQL_PORT")),
		strings.TrimSpace(req.Env.Get("MYSQL_USER")),
		req.Env.Get("MYSQL_PASS"),
	)
	if err != nil {
		return "", err
	}
	defer os.Remove(defaultsFile)

	dumpFile := filepath.Join(req.BackupDir, domain.BackupFileName(req.BaseName, "mysql", req.Timestamp, ".sql.gz"))
	log.Log("mysql", fmt.Sprintf("Starting backup of MySQL database '%s'", mysqlDB))

	bin := req.Env.GetOrDefault("MYSQL_DUMP_BIN", "mysqldump")
	cmd := exec.Command(bin, domain.BuildMySQLArgs(defaultsFile, mysqlDB)...)

	if err := runDumpCommand(log, "mysql", "mysqldump", cmd, dumpFile, true); err != nil {
		return "", err
	}
	return dumpFile, nil
}
