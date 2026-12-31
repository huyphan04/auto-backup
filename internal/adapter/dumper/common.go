package dumper

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

func All() []usecase.Dumper {
	return []usecase.Dumper{
		NewPostgres(),
		NewMySQL(),
		NewMongo(),
		NewNginx(),
	}
}

func writeAtomic(dst string, gzipIt bool, fill func(w io.Writer) error) error {
	tmpFile := dst + ".tmp"
	outFile, err := os.OpenFile(tmpFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("cannot create temp file: %w", err)
	}

	var gz *gzip.Writer
	var w io.Writer = outFile
	if gzipIt {
		gz = gzip.NewWriter(outFile)
		w = gz
	}

	fillErr := fill(w)
	var closeGzErr error
	if gz != nil {
		closeGzErr = gz.Close()
	}
	closeFileErr := outFile.Close()

	if fillErr != nil || closeGzErr != nil || closeFileErr != nil {
		_ = os.Remove(tmpFile)
		if fillErr != nil {
			return fillErr
		}
		if closeGzErr != nil {
			return fmt.Errorf("gzip close failed: %w", closeGzErr)
		}
		return closeFileErr
	}

	if err := os.Rename(tmpFile, dst); err != nil {
		_ = os.Remove(tmpFile)
		return fmt.Errorf("failed to rename temp file: %w", err)
	}
	return nil
}

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.max <= 0 {
		return len(p), nil
	}
	if len(p) >= c.max {
		c.buf.Reset()
		_, _ = c.buf.Write(p[len(p)-c.max:])
		return len(p), nil
	}
	overflow := c.buf.Len() + len(p) - c.max
	if overflow > 0 {
		data := append([]byte(nil), c.buf.Bytes()[overflow:]...)
		c.buf.Reset()
		_, _ = c.buf.Write(data)
	}
	_, _ = c.buf.Write(p)
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	return strings.TrimSpace(c.buf.String())
}

func runDumpCommand(log usecase.Logger, tag, binLabel string, cmd *exec.Cmd, dst string, gzipIt bool) error {
	stderrTail := &cappedBuffer{max: 8192}
	cmd.Stderr = io.MultiWriter(os.Stderr, stderrTail)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		log.Log(tag, fmt.Sprintf("ERROR: %s pipe failed: %v", binLabel, err))
		return err
	}

	if err := cmd.Start(); err != nil {
		log.Log(tag, fmt.Sprintf("ERROR: %s failed to start: %v", binLabel, err))
		return err
	}

	err = writeAtomic(dst, gzipIt, func(w io.Writer) error {
		if _, copyErr := io.Copy(w, stdout); copyErr != nil {
			_ = cmd.Wait()
			return fmt.Errorf("%s stream failed: %w", binLabel, copyErr)
		}
		if waitErr := cmd.Wait(); waitErr != nil {
			if msg := stderrTail.String(); msg != "" {
				return fmt.Errorf("%s failed: %w: %s", binLabel, waitErr, strings.ReplaceAll(msg, "\n", " | "))
			}
			return fmt.Errorf("%s failed: %w", binLabel, waitErr)
		}
		return nil
	})
	if err != nil {
		log.Log(tag, fmt.Sprintf("ERROR: %v", err))
		return err
	}

	logDumpCompleted(log, tag, dst)
	return nil
}

func logDumpCompleted(log usecase.Logger, tag, dst string) {
	sizeStr := "?"
	if info, err := os.Stat(dst); err == nil {
		sizeStr = domain.HumanSize(info.Size())
	}
	log.Log(tag, fmt.Sprintf("Backup completed successfully: %s (%s)", dst, sizeStr))
}

func resolveCompanionBin(dumpBin string, candidates ...string) (string, bool) {
	if strings.ContainsAny(dumpBin, `/\`) {
		dir := filepath.Dir(dumpBin)
		suffixes := []string{""}
		if runtime.GOOS == "windows" {
			suffixes = []string{".exe", ".cmd", ".bat", ""}
		}
		for _, cand := range candidates {
			for _, suf := range suffixes {
				p := filepath.Join(dir, cand+suf)
				if info, err := os.Stat(p); err == nil && !info.IsDir() {
					return p, true
				}
			}
		}
	}
	for _, cand := range candidates {
		if p, err := exec.LookPath(cand); err == nil {
			return p, true
		}
	}
	return "", false
}

func runQueryCommand(cmd *exec.Cmd, binLabel string) ([]string, error) {
	var stdout bytes.Buffer
	stderrTail := &cappedBuffer{max: 8192}
	cmd.Stdout = &stdout
	cmd.Stderr = stderrTail

	if err := cmd.Run(); err != nil {
		if msg := stderrTail.String(); msg != "" {
			return nil, fmt.Errorf("%s failed: %w: %s", binLabel, err, strings.ReplaceAll(msg, "\n", " | "))
		}
		return nil, fmt.Errorf("%s failed: %w", binLabel, err)
	}

	var lines []string
	for _, raw := range strings.Split(stdout.String(), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

func filterDiscoveredDBs(discovered, explicit []string, isSystem func(string) bool) []string {
	seen := make(map[string]bool)
	var out []string
	for _, raw := range discovered {
		name := strings.TrimSpace(raw)
		if name == "" || isSystem(name) || seen[name] || domain.ValidateDatabaseName(name) != nil {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, raw := range explicit {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] || domain.ValidateDatabaseName(name) != nil {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func uniqueDumpPath(dir, fileName string, used map[string]int) string {
	key := strings.ToLower(fileName)
	count := used[key]
	used[key] = count + 1
	if count == 0 {
		return filepath.Join(dir, fileName)
	}

	for _, ext := range domain.BackupExtensions {
		if strings.HasSuffix(fileName, ext) {
			stem := strings.TrimSuffix(fileName, ext)
			return filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, count+1, ext))
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d", fileName, count+1))
}
