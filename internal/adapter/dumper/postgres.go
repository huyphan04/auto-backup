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

type PostgresDumper struct{}

func NewPostgres() *PostgresDumper { return &PostgresDumper{} }

func (d *PostgresDumper) Name() string { return "postgres" }

func (d *PostgresDumper) Dump(req domain.DumpRequest, log usecase.Logger) (string, error) {
	pgDB := strings.TrimSpace(req.Env.Get("POSTGRES_DATABASE"))
	if pgDB == "" {
		return "", fmt.Errorf("POSTGRES_DATABASE is required")
	}

	if err := os.MkdirAll(req.BackupDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err)
	}

	dumpFile := filepath.Join(req.BackupDir, domain.BackupFileName(req.BaseName, "postgres", req.Timestamp, ".sql.gz"))
	log.Log("dump", fmt.Sprintf("Starting backup of database '%s'", pgDB))

	pgDumpBin := req.Env.GetOrDefault("PG_DUMP_BIN", "pg_dump")
	cmd := exec.Command(
		pgDumpBin,
		"-h", req.Env.Get("POSTGRES_HOST"),
		"-p", req.Env.Get("POSTGRES_PORT"),
		"-U", req.Env.Get("POSTGRES_USER"),
		"-d", pgDB,
	)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+req.Env.Get("POSTGRES_PASS"))

	if err := runDumpCommand(log, "dump", "pg_dump", cmd, dumpFile, true); err != nil {
		return "", err
	}
	return dumpFile, nil
}
