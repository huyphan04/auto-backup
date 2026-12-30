package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultLogFile    = "/var/log/auto-backup.log"
	defaultBackupDir  = "/opt/auto-backup/dumps"
	defaultInstallDir = "/opt/auto-backup"
	defaultUnitName   = "auto-backup"
	defaultUser       = "backup_user"
	defaultIntervalH  = "4"
)

var (
	sensitiveTokens   = []string{"PASS", "SECRET", "TOKEN", "KEY"}
	shellSpecialChars = " \t$`\"';&|#*?()<>\\"
)

func baseDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe)
}

func defaultEnvPath() string {
	return filepath.Join(baseDir(), ".env")
}

func defaultCachePath() string {
	return filepath.Join(baseDir(), ".env.cache")
}

func unquoteEnvValue(value string) string {
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		inner := value[1 : len(value)-1]
		return strings.ReplaceAll(inner, "'\\''", "'")
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return value[1 : len(value)-1]
	}
	return value
}

func formatEnvValue(value string) string {
	if strings.ContainsAny(value, shellSpecialChars) {
		escaped := strings.ReplaceAll(value, "'", "'\\''")
		return "'" + escaped + "'"
	}
	return value
}

func isSensitiveKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, tok := range sensitiveTokens {
		if strings.Contains(upper, tok) {
			return true
		}
	}
	return false
}

func maskValue(key, value string) string {
	if isSensitiveKey(key) {
		if value != "" {
			return "***"
		}
		return ""
	}
	return value
}

func parseEnvFile(path string) (map[string]string, error) {
	result := make(map[string]string)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return result, nil
		}
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	// Support long env values (up to 1 MiB per line)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := unquoteEnvValue(strings.TrimSpace(line[idx+1:]))
		result[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// loadEnvDefaults populates os.Environ() with keys from path only if not already set.
func loadEnvDefaults(path string) {
	m, err := parseEnvFile(path)
	if err != nil {
		return
	}
	for k, v := range m {
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

// loadEnvOverride sets os.Environ() keys from path, overriding existing values
// (matching bash `set -a; source file; set +a`).
func loadEnvOverride(path string) {
	m, err := parseEnvFile(path)
	if err != nil {
		return
	}
	for k, v := range m {
		_ = os.Setenv(k, v)
	}
}

func envOrDefault(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func atomicWriteFile(targetPath string, content []byte, perm os.FileMode, backup bool) (string, error) {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	var backupPath string
	if backup {
		if info, err := os.Stat(targetPath); err == nil && !info.IsDir() {
			backupPath = targetPath + ".bak"
			if err := copyFile(targetPath, backupPath, perm); err != nil {
				return "", err
			}
		}
	}

	tmpPath := targetPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return backupPath, nil
}

func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o664)
}

func resolveLogFile() (logPath string, warning string) {
	configured := envOrDefault("LOG_FILE", defaultLogFile)
	if f, err := openLogFile(configured); err == nil {
		_ = f.Close()
		_ = os.Setenv("LOG_FILE", configured)
		return configured, ""
	}
	if configured != defaultLogFile {
		if f, err := openLogFile(defaultLogFile); err == nil {
			_ = f.Close()
			_ = os.Setenv("LOG_FILE", defaultLogFile)
			return defaultLogFile, fmt.Sprintf("Configured LOG_FILE '%s' is not writable; falling back to '%s'", configured, defaultLogFile)
		}
	}
	return configured, ""
}

func appendLog(logPath, tag, msg string) {
	line := fmt.Sprintf("[%s] [%s] %s\n", nowFormatted(), tag, msg)
	if f, err := openLogFile(logPath); err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
		return
	}
	fmt.Fprint(os.Stderr, line)
}

func nowFormatted() string {
	return currentTime().Format("2006-01-02 15:04:05")
}
