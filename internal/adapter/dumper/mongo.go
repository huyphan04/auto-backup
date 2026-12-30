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

type MongoDumper struct{}

func NewMongo() *MongoDumper { return &MongoDumper{} }

func (d *MongoDumper) Name() string { return "mongo" }

func WriteMongoConfigFile(uri, pass string) (string, error) {
	if uri == "" && pass == "" {
		return "", nil
	}
	f, err := os.CreateTemp("", "auto-backup-mongo-*.yml")
	if err != nil {
		return "", fmt.Errorf("failed to create mongo config file: %w", err)
	}
	name := f.Name()

	var b strings.Builder
	if uri != "" {
		fmt.Fprintf(&b, "uri: %s\n", domain.EscapeOptionQuoted(uri))
	} else {
		fmt.Fprintf(&b, "password: %s\n", domain.EscapeOptionQuoted(pass))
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

func (d *MongoDumper) Dump(req domain.DumpRequest, log usecase.Logger) (string, error) {
	if err := os.MkdirAll(req.BackupDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create backup dir %s: %w", req.BackupDir, err)
	}

	uri := strings.TrimSpace(req.Env.Get("MONGO_URI"))
	host := strings.TrimSpace(req.Env.Get("MONGO_HOST"))
	port := strings.TrimSpace(req.Env.Get("MONGO_PORT"))
	user := strings.TrimSpace(req.Env.Get("MONGO_USER"))
	pass := req.Env.Get("MONGO_PASS")
	authDB := strings.TrimSpace(req.Env.Get("MONGO_AUTH_DB"))
	db := strings.TrimSpace(req.Env.Get("MONGO_DATABASE"))

	cfgFile, err := WriteMongoConfigFile(uri, pass)
	if err != nil {
		return "", err
	}
	if cfgFile != "" {
		defer os.Remove(cfgFile)
	}

	target := db
	if target == "" {
		target = "all databases"
	}
	dumpFile := filepath.Join(req.BackupDir, domain.BackupFileName(req.BaseName, "mongo", req.Timestamp, ".archive.gz"))
	log.Log("mongo", fmt.Sprintf("Starting backup of MongoDB (%s)", target))

	bin := req.Env.GetOrDefault("MONGO_DUMP_BIN", "mongodump")
	args := domain.BuildMongoArgs(cfgFile, uri, host, port, user, pass, authDB, db)
	cmd := exec.Command(bin, args...)

	if err := runDumpCommand(log, "mongo", "mongodump", cmd, dumpFile, false); err != nil {
		return "", err
	}
	return dumpFile, nil
}
