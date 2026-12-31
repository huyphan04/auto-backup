package envfile

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type Store struct{}

func NewStore() *Store {
	return &Store{}
}

func (s *Store) Read(path string) (domain.EnvMap, error) {
	result := make(domain.EnvMap)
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
		val := domain.UnquoteEnvValue(strings.TrimSpace(line[idx+1:]))
		result[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) WriteAtomic(targetPath string, content []byte, perm uint32, backup bool) (string, error) {
	mode := os.FileMode(perm)
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	var backupPath string
	if backup {
		if info, err := os.Stat(targetPath); err == nil && !info.IsDir() {
			backupPath = targetPath + ".bak"
			if err := CopyFile(targetPath, backupPath, mode); err != nil {
				return "", err
			}
		}
	}

	tmpPath := targetPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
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
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return backupPath, nil
}

func (s *Store) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (s *Store) ProcessEnv() domain.EnvMap {
	raw := os.Environ()
	out := make(domain.EnvMap, len(raw))
	for _, entry := range raw {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}

func CopyFile(src, dst string, perm os.FileMode) error {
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

type FileLogger struct {
	path  string
	clock usecase.Clock
}

func NewFileLogger(path string, clock usecase.Clock) *FileLogger {
	if clock == nil {
		clock = time.Now
	}
	return &FileLogger{path: path, clock: clock}
}

func (l *FileLogger) Log(tag, msg string) {
	line := fmt.Sprintf("[%s] [%s] %s\n", l.clock().Format("2006-01-02 15:04:05"), tag, msg)
	if f, err := openLogFile(l.path); err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
		return
	}
	fmt.Fprint(os.Stderr, line)
}

type LogResolver struct {
	clock usecase.Clock
}

func NewLogResolver(clock usecase.Clock) *LogResolver {
	if clock == nil {
		clock = time.Now
	}
	return &LogResolver{clock: clock}
}

func (r *LogResolver) Resolve(env domain.EnvMap) (usecase.Logger, string) {
	configured := env.GetOrDefault("LOG_FILE", domain.DefaultLogFile)
	if f, err := openLogFile(configured); err == nil {
		_ = f.Close()
		return NewFileLogger(configured, r.clock), ""
	}
	if configured != domain.DefaultLogFile {
		if f, err := openLogFile(domain.DefaultLogFile); err == nil {
			_ = f.Close()
			return NewFileLogger(domain.DefaultLogFile, r.clock), fmt.Sprintf("Configured LOG_FILE '%s' is not writable; falling back to '%s'", configured, domain.DefaultLogFile)
		}
	}
	return NewFileLogger(configured, r.clock), ""
}

func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
}
