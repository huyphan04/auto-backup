package domain

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	AllSourceNames   = []string{"postgres", "mysql", "mongo", "nginx"}
	BackupExtensions = []string{".sql.gz", ".archive.gz", ".tar.gz"}

	sslDirNames = map[string]bool{
		"ssl":         true,
		"certs":       true,
		"private":     true,
		"letsencrypt": true,
	}
	sslExtensions = []string{".key", ".pem", ".crt", ".cer", ".csr", ".p12", ".pfx", ".der", ".jks"}

	unsafeNameChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)
	onlyPunctChars  = regexp.MustCompile(`^[._-]+$`)
)

// DumpRequest carries immutable parameters for a single backup source execution.
type DumpRequest struct {
	BackupDir string
	BaseName  string
	Timestamp string
	Env       EnvMap
}

func HasBackupExtension(name string) bool {
	for _, ext := range BackupExtensions {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

func SanitizeBaseName(raw, fallback string) string {
	name := unsafeNameChars.ReplaceAllString(raw, "_")
	for _, ext := range BackupExtensions {
		name = strings.TrimSuffix(name, ext)
	}
	if name == "" || onlyPunctChars.MatchString(name) {
		return fallback
	}
	return name
}

func ResolveBaseName(env EnvMap) string {
	fallback := FirstNonEmpty(
		env.Get("POSTGRES_DATABASE"),
		env.Get("MYSQL_DATABASE"),
		env.Get("MONGO_DATABASE"),
		"backup",
	)
	rawName := FirstNonEmpty(
		env.Get("BACKUP_PROJECT_NAME"),
		env.Get("BACKUP_FILE_NAME"),
		fallback,
	)
	return SanitizeBaseName(rawName, fallback)
}

func ResolveRetentionHours(env EnvMap) int {
	retentionHours := 24
	if raw := strings.TrimSpace(env.Get("RETENTION_HOURS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			retentionHours = n
		}
	}
	return retentionHours
}

func BackupFileName(base, source, timestamp, ext string) string {
	if source == "postgres" {
		return fmt.Sprintf("%s_%s%s", base, timestamp, ext)
	}
	return fmt.Sprintf("%s_%s_%s%s", base, source, timestamp, ext)
}

func HumanSize(bytes int64) string {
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

func PostgresEnabled(env EnvMap) bool {
	if raw := strings.TrimSpace(env.Get("POSTGRES_ENABLED")); raw != "" {
		return strings.EqualFold(raw, "true")
	}
	return strings.TrimSpace(env.Get("POSTGRES_DATABASE")) != ""
}

func SourceEnabled(env EnvMap, name string) bool {
	switch name {
	case "postgres":
		return PostgresEnabled(env)
	case "mysql":
		return env.Bool("MYSQL_ENABLED", false)
	case "mongo":
		return env.Bool("MONGO_ENABLED", false)
	case "nginx":
		return env.Bool("NGINX_ENABLED", false)
	default:
		return false
	}
}

func SelectSources(env EnvMap, filter []string) ([]string, error) {
	if len(filter) == 0 {
		var out []string
		for _, name := range AllSourceNames {
			if SourceEnabled(env, name) {
				out = append(out, name)
			}
		}
		return out, nil
	}

	known := make(map[string]bool, len(AllSourceNames))
	for _, name := range AllSourceNames {
		known[name] = true
	}
	want := make(map[string]bool, len(filter))
	for _, raw := range filter {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if !known[name] {
			return nil, fmt.Errorf("unknown backup source %q (valid: postgres, mysql, mongo, nginx)", raw)
		}
		want[name] = true
	}

	var out []string
	for _, name := range AllSourceNames {
		if want[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

func EscapeOptionQuoted(val string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(val) + `"`
}

func BuildMySQLArgs(defaultsFile, db string) []string {
	return []string{
		"--defaults-extra-file=" + defaultsFile,
		"--single-transaction",
		"--quick",
		"--routines",
		"--triggers",
		db,
	}
}

func BuildMongoArgs(cfgFile, uri, host, port, user, pass, authDB, db string) []string {
	var args []string
	if cfgFile != "" {
		args = append(args, "--config="+cfgFile)
	}
	if uri == "" {
		if host != "" {
			args = append(args, "--host="+host)
		}
		if port != "" {
			args = append(args, "--port="+port)
		}
		if user != "" {
			args = append(args, "--username="+user)
		}
		if authDB != "" && (user != "" || pass != "") {
			args = append(args, "--authenticationDatabase="+authDB)
		}
	}
	if db != "" {
		args = append(args, "--db="+db)
	}
	args = append(args, "--archive", "--gzip")
	return args
}

func ParseNginxExcludes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, filepath.ToSlash(trimmed))
		}
	}
	return out
}

func IsSSLPath(rel string) bool {
	slashed := filepath.ToSlash(rel)
	for _, seg := range strings.Split(slashed, "/") {
		if sslDirNames[strings.ToLower(seg)] {
			return true
		}
	}
	base := strings.ToLower(path.Base(slashed))
	for _, ext := range sslExtensions {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	return false
}

func MatchesExtraExclude(rel string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	slashed := filepath.ToSlash(rel)
	base := path.Base(slashed)
	for _, pat := range patterns {
		if ok, _ := path.Match(pat, slashed); ok {
			return true
		}
		if ok, _ := path.Match(pat, base); ok {
			return true
		}
	}
	return false
}
