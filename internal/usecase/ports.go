package usecase

import (
	"io"
	"time"

	"auto-backup/internal/domain"
)

type Clock func() time.Time

type Logger interface {
	Log(tag, msg string)
}

type LoggerResolver interface {
	Resolve(env domain.EnvMap) (logger Logger, warning string)
}

type EnvStore interface {
	Read(path string) (domain.EnvMap, error)
	WriteAtomic(path string, content []byte, perm uint32, backup bool) (backupPath string, err error)
	Exists(path string) bool
	ProcessEnv() domain.EnvMap
}

type SheetClient interface {
	ListProjects(url, clientID, token string) ([]string, error)
	GetProjectEnv(url, clientID, token, worksheet string) (map[string]any, error)
}

type DumpOutput struct {
	Target   string
	Project  string
	FilePath string
	Err      error
}

type Dumper interface {
	Name() string
	Dump(req domain.DumpRequest, log Logger) []DumpOutput
}

type Uploader interface {
	Name() string
	Upload(env domain.EnvMap, filePath, subDir string, log Logger) (string, error)
}

type RetentionPruner interface {
	Prune(backupDir string, cutoff time.Time, log Logger)
	FileExists(path string) bool
	FileSize(path string) (int64, bool)
}

type Notifier interface {
	Name() string
	Enabled(env domain.EnvMap) bool
	Notify(env domain.EnvMap, report domain.BackupReport) error
}

type IPResolver interface {
	ResolveServerIP(env domain.EnvMap) string
}

type SystemInstaller interface {
	Install(dryRun bool, out io.Writer) error
	Uninstall(purge, assumeYes bool, in io.Reader, out io.Writer) error
}
