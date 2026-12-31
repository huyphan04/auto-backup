package envfile

import (
	"path/filepath"
	"testing"

	"auto-backup/internal/domain"
)

func TestAtomicWriteAndReadEnv(t *testing.T) {
	store := NewStore()
	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env.cache")
	content := domain.RenderEnvContent("scorex", domain.EnvMap{
		"BACKUP_PROJECT_NAME": "scorex",
		"POSTGRES_PASS":       "p@ss word",
	})

	if _, err := store.WriteAtomic(envPath, []byte(content), 0o600, true); err != nil {
		t.Fatalf("WriteAtomic failed: %v", err)
	}
	parsed, err := store.Read(envPath)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if parsed["POSTGRES_PASS"] != "p@ss word" || parsed["BACKUP_PROJECT_NAME"] != "scorex" {
		t.Errorf("round-trip mismatch: %+v", parsed)
	}
	bak, err := store.WriteAtomic(envPath, []byte(content), 0o600, true)
	if err != nil || bak == "" {
		t.Fatalf("expected backup file on second write, got bak=%q err=%v", bak, err)
	}
}
