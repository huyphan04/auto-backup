package main

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	unsafeNameChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)
	onlyPunctChars  = regexp.MustCompile(`^[._-]+$`)
)

func sanitizeBaseName(raw, fallback string) string {
	name := unsafeNameChars.ReplaceAllString(raw, "_")
	name = strings.TrimSuffix(name, ".sql.gz")
	if name == "" || onlyPunctChars.MatchString(name) {
		return fallback
	}
	return name
}

func humanSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%dB", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%c", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func runBackupPostgres(logPath string) (string, error) {
	backupDir := envOrDefault("BACKUP_DIR", defaultBackupDir)
	retentionHours := 24
	if raw := strings.TrimSpace(os.Getenv("RETENTION_HOURS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			retentionHours = n
		}
	}

	pgDB := os.Getenv("POSTGRES_DATABASE")
	if pgDB == "" {
		return "", fmt.Errorf("POSTGRES_DATABASE is required")
	}

	rawName := firstNonEmpty(
		os.Getenv("BACKUP_PROJECT_NAME"),
		os.Getenv("BACKUP_FILE_NAME"),
		pgDB,
	)
	baseName := sanitizeBaseName(rawName, pgDB)
	timestamp := currentTime().Format("0304PM_02_01_2006")
	dumpFile := filepath.Join(backupDir, fmt.Sprintf("%s_%s.sql.gz", baseName, timestamp))
	tmpFile := dumpFile + ".tmp"

	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create backup dir %s: %w", backupDir, err)
	}

	appendLog(logPath, "dump", fmt.Sprintf("Starting backup of database '%s'", pgDB))

	pgDumpBin := envOrDefault("PG_DUMP_BIN", "pg_dump")
	cmd := exec.Command(
		pgDumpBin,
		"-h", os.Getenv("POSTGRES_HOST"),
		"-p", os.Getenv("POSTGRES_PORT"),
		"-U", os.Getenv("POSTGRES_USER"),
		"-d", pgDB,
	)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+os.Getenv("POSTGRES_PASS"))
	cmd.Stderr = os.Stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		appendLog(logPath, "dump", fmt.Sprintf("ERROR: pg_dump pipe failed: %v", err))
		return "", err
	}

	outFile, err := os.OpenFile(tmpFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		appendLog(logPath, "dump", fmt.Sprintf("ERROR: cannot create temp dump file: %v", err))
		return "", err
	}

	if err := cmd.Start(); err != nil {
		_ = outFile.Close()
		_ = os.Remove(tmpFile)
		appendLog(logPath, "dump", fmt.Sprintf("ERROR: pg_dump failed to start: %v", err))
		return "", err
	}

	gz := gzip.NewWriter(outFile)
	_, copyErr := io.Copy(gz, stdout)
	closeGzErr := gz.Close()
	closeFileErr := outFile.Close()
	waitErr := cmd.Wait()

	if copyErr != nil || closeGzErr != nil || closeFileErr != nil || waitErr != nil {
		_ = os.Remove(tmpFile)
		appendLog(logPath, "dump", "ERROR: pg_dump failed")
		if waitErr != nil {
			return "", fmt.Errorf("pg_dump failed: %w", waitErr)
		}
		if copyErr != nil {
			return "", fmt.Errorf("gzip stream failed: %w", copyErr)
		}
		if closeGzErr != nil {
			return "", fmt.Errorf("gzip close failed: %w", closeGzErr)
		}
		return "", closeFileErr
	}

	if err := os.Rename(tmpFile, dumpFile); err != nil {
		_ = os.Remove(tmpFile)
		appendLog(logPath, "dump", fmt.Sprintf("ERROR: failed to rename dump file: %v", err))
		return "", err
	}

	var sizeStr string
	if info, err := os.Stat(dumpFile); err == nil {
		sizeStr = humanSize(info.Size())
	} else {
		sizeStr = "?"
	}
	appendLog(logPath, "dump", fmt.Sprintf("Backup completed successfully: %s (%s)", dumpFile, sizeStr))

	// Prune local dumps older than RETENTION_HOURS.
	cutoff := currentTime().Add(-time.Duration(retentionHours*60) * time.Minute)
	entries, err := os.ReadDir(backupDir)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql.gz") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				oldPath := filepath.Join(backupDir, entry.Name())
				if err := os.Remove(oldPath); err == nil {
					appendLog(logPath, "dump", fmt.Sprintf("Removed old local backup: %s", oldPath))
				}
			}
		}
	}

	return dumpFile, nil
}

func cmdBackup(args []string) error {
	loadEnvOverride(defaultEnvPath())
	loadEnvOverride(defaultCachePath())
	logPath, _ := resolveLogFile()

	dumpFile, err := runBackupPostgres(logPath)
	if err != nil {
		return err
	}
	fmt.Println(dumpFile)
	return nil
}

func cmdRun(args []string) error {
	envFile := defaultEnvPath()
	cacheFile := defaultCachePath()

	loadEnvOverride(envFile)

	// Accept typo GSJEET_WORKSHEET until renamed in .env.
	if os.Getenv("GSHEET_WORKSHEET") == "" && os.Getenv("GSJEET_WORKSHEET") != "" {
		_ = os.Setenv("GSHEET_WORKSHEET", os.Getenv("GSJEET_WORKSHEET"))
	}

	var syncWarning string
	if strings.TrimSpace(os.Getenv("GSHEET_SYNC_URL")) != "" {
		err := runSync(syncOptions{
			envFile:   envFile,
			cacheFile: cacheFile,
			quiet:     true,
		})
		if err != nil {
			if _, statErr := os.Stat(cacheFile); statErr == nil {
				syncWarning = fmt.Sprintf("Google Sheet sync failed; falling back to existing cache %s", cacheFile)
			} else {
				return fmt.Errorf("Google Sheet sync failed and no cache file exists at %s: %w", cacheFile, err)
			}
		}
	}

	loadEnvOverride(cacheFile)
	logPath, logWarning := resolveLogFile()

	appendLog(logPath, "run", "=== Backup cycle started ===")
	if syncWarning != "" {
		appendLog(logPath, "run", "WARNING: "+syncWarning)
	}
	if logWarning != "" {
		appendLog(logPath, "run", "WARNING: "+logWarning)
	}

	dumpFile, err := runBackupPostgres(logPath)
	if err != nil {
		appendLog(logPath, "run", fmt.Sprintf("ERROR: backup script did not produce a valid dump file: %v", err))
		return err
	}
	if _, err := os.Stat(dumpFile); err != nil {
		appendLog(logPath, "run", "ERROR: backup script did not produce a valid dump file")
		return err
	}

	spEnabled := strings.ToLower(envOrDefault("SHAREPOINT_ENABLED", "true"))
	if spEnabled == "true" {
		appendLog(logPath, "run", fmt.Sprintf("Dump created: %s, uploading to SharePoint...", dumpFile))
		if _, err := uploadSharePoint(logPath, dumpFile); err != nil {
			appendLog(logPath, "run", fmt.Sprintf("ERROR: upload failed for %s (file kept locally for the next retry)", dumpFile))
			return err
		}
		appendLog(logPath, "run", fmt.Sprintf("Upload succeeded for %s", dumpFile))
	} else {
		appendLog(logPath, "run", fmt.Sprintf("Dump created: %s (SharePoint upload disabled via SHAREPOINT_ENABLED=false)", dumpFile))
	}

	odEnabled := strings.ToLower(envOrDefault("ONEDRIVE_ENABLED", "false"))
	if odEnabled == "true" {
		appendLog(logPath, "run", fmt.Sprintf("Uploading %s to OneDrive...", dumpFile))
		if _, err := uploadOneDrive(logPath, dumpFile); err != nil {
			appendLog(logPath, "run", fmt.Sprintf("WARNING: OneDrive upload failed for %s (kept locally)", dumpFile))
		} else {
			appendLog(logPath, "run", fmt.Sprintf("OneDrive upload succeeded for %s", dumpFile))
		}
	}

	appendLog(logPath, "run", "=== Backup cycle finished ===")
	return nil
}
