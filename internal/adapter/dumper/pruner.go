package dumper

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type FSPruner struct{}

func NewFSPruner() *FSPruner { return &FSPruner{} }

func (p *FSPruner) Prune(backupDir string, cutoff time.Time, log usecase.Logger) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !domain.HasBackupExtension(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			oldPath := filepath.Join(backupDir, entry.Name())
			if err := os.Remove(oldPath); err == nil {
				log.Log("dump", fmt.Sprintf("Removed old local backup: %s", oldPath))
			}
		}
	}
}

func (p *FSPruner) FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (p *FSPruner) FileSize(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return info.Size(), true
}
