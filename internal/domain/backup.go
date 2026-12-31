package domain

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultBackupIntervalHours = 4
	scheduleJitterTolerance    = 2 * time.Minute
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

	allowedDumpBins = map[string]map[string]bool{
		"postgres": {"pg_dump": true},
		"mysql":    {"mysqldump": true, "mariadb-dump": true},
		"mongo":    {"mongodump": true},
	}

	postgresSystemDBs = map[string]bool{
		"template0":         true,
		"template1":         true,
		"postgres":          true,
		"rdsadmin":          true,
		"azure_maintenance": true,
		"azure_sys":         true,
	}
	mysqlSystemDBs = map[string]bool{
		"information_schema": true,
		"performance_schema": true,
		"mysql":              true,
		"sys":                true,
	}
	mongoSystemDBs = map[string]bool{
		"admin":  true,
		"local":  true,
		"config": true,
	}
)

// DumpRequest carries immutable parameters for a single backup source execution.
type DumpRequest struct {
	BackupDir string
	BaseName  string
	Timestamp string
	Env       EnvMap
}

type PostgresInstance struct {
	Index     int
	Label     string
	Tag       string
	Host      string
	Port      string
	User      string
	Pass      string
	Databases []string
	Wildcard  bool
	DumpBin   string
}

type MySQLInstance struct {
	Index     int
	Label     string
	Tag       string
	Host      string
	Port      string
	User      string
	Pass      string
	Databases []string
	Wildcard  bool
	DumpBin   string
}

type MongoInstance struct {
	Index     int
	Label     string
	Tag       string
	URI       string
	Host      string
	Port      string
	User      string
	Pass      string
	AuthDB    string
	Databases []string
	Wildcard  bool
	DumpBin   string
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

func firstConcreteDB(raw string) string {
	dbs, _ := ParseDatabaseSpec(raw)
	if len(dbs) > 0 {
		return dbs[0]
	}
	return ""
}

func ResolveBaseName(env EnvMap) string {
	fallback := FirstNonEmpty(
		firstConcreteDB(env.Get("POSTGRES_DATABASE")),
		firstConcreteDB(env.Get("MYSQL_DATABASE")),
		firstConcreteDB(env.Get("MONGO_DATABASE")),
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

func ResolveBackupIntervalHours(env EnvMap) int {
	if raw := strings.TrimSpace(env.Get("BACKUP_INTERVAL_HOURS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			return n
		}
	}
	return DefaultBackupIntervalHours
}

func IsBackupDue(lastRun, now time.Time, intervalHours int) (due bool, nextDue time.Time) {
	if lastRun.IsZero() || intervalHours <= 0 {
		return true, now
	}
	nextDue = lastRun.Add(time.Duration(intervalHours) * time.Hour)
	return !now.Add(scheduleJitterTolerance).Before(nextDue), nextDue
}

func BackupFileName(base, source, timestamp, ext string) string {
	if source == "postgres" {
		return fmt.Sprintf("%s_%s%s", base, timestamp, ext)
	}
	return fmt.Sprintf("%s_%s_%s%s", base, source, timestamp, ext)
}

func ResolveProject(label, tag, db string) string {
	if strings.TrimSpace(label) != "" {
		return tag
	}
	if d := strings.TrimSpace(db); d != "" {
		return SanitizeBaseName(d, "db")
	}
	return tag
}

func ProjectFileName(project, source, db, timestamp, ext string) string {
	parts := []string{project, source}
	if d := SanitizeBaseName(strings.TrimSpace(db), ""); d != "" && !strings.EqualFold(d, project) {
		parts = append(parts, d)
	}
	parts = append(parts, timestamp)
	return strings.Join(parts, "_") + ext
}

func FormatTargetLabel(source, instanceTag, db string, legacySingle bool) string {
	if legacySingle {
		return source
	}
	tag := strings.TrimSpace(instanceTag)
	dbName := strings.TrimSpace(db)
	switch {
	case tag != "" && dbName != "":
		return fmt.Sprintf("%s[%s/%s]", source, tag, dbName)
	case tag != "":
		return fmt.Sprintf("%s[%s]", source, tag)
	case dbName != "":
		return fmt.Sprintf("%s[%s]", source, dbName)
	default:
		return source
	}
}

func InstanceKey(prefix string, index int, field string) string {
	if index <= 1 {
		return prefix + "_" + field
	}
	return fmt.Sprintf("%s_%d_%s", prefix, index, field)
}

func ParseDatabaseSpec(raw string) (dbs []string, wildcard bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		if name == "*" {
			wildcard = true
			continue
		}
		if !seen[name] {
			seen[name] = true
			dbs = append(dbs, name)
		}
	}
	return dbs, wildcard
}

func IsPostgresSystemDB(name string) bool {
	return postgresSystemDBs[strings.ToLower(strings.TrimSpace(name))]
}

func IsMySQLSystemDB(name string) bool {
	return mysqlSystemDBs[strings.ToLower(strings.TrimSpace(name))]
}

func IsMongoSystemDB(name string) bool {
	return mongoSystemDBs[strings.ToLower(strings.TrimSpace(name))]
}

func discoverExtraInstanceIndices(env EnvMap, prefix string) []int {
	lead := prefix + "_"
	seen := make(map[int]bool)
	for k := range env {
		if !strings.HasPrefix(k, lead) {
			continue
		}
		rest := k[len(lead):]
		sep := strings.IndexByte(rest, '_')
		if sep <= 0 || sep == len(rest)-1 {
			continue
		}
		seg := rest[:sep]
		n, err := strconv.Atoi(seg)
		if err != nil || n < 2 || strconv.Itoa(n) != seg {
			continue
		}
		seen[n] = true
	}
	if len(seen) == 0 {
		return nil
	}
	indices := make([]int, 0, len(seen))
	for n := range seen {
		indices = append(indices, n)
	}
	sort.Ints(indices)
	return indices
}

func assignTags(count int, getIndex func(int) int, getLabel func(int) string, setTag func(int, string)) {
	if count == 0 {
		return
	}
	if count == 1 && getIndex(0) == 1 && strings.TrimSpace(getLabel(0)) == "" {
		setTag(0, "")
		return
	}
	rawTags := make([]string, count)
	freq := make(map[string]int, count)
	for i := 0; i < count; i++ {
		idx := getIndex(i)
		defTag := fmt.Sprintf("inst%d", idx)
		tag := defTag
		if lbl := strings.TrimSpace(getLabel(i)); lbl != "" {
			tag = SanitizeBaseName(lbl, defTag)
		}
		rawTags[i] = tag
		freq[strings.ToLower(tag)]++
	}
	for i := 0; i < count; i++ {
		tag := rawTags[i]
		if freq[strings.ToLower(tag)] > 1 {
			tag = fmt.Sprintf("%s_inst%d", tag, getIndex(i))
		}
		setTag(i, tag)
	}
}

func postgresPrimaryEnabled(env EnvMap) bool {
	if raw := strings.TrimSpace(env.Get("POSTGRES_ENABLED")); raw != "" {
		return strings.EqualFold(raw, "true")
	}
	return strings.TrimSpace(env.Get("POSTGRES_DATABASE")) != ""
}

func postgresIndexedEnabled(env EnvMap, index int) bool {
	if raw := strings.TrimSpace(env.Get(InstanceKey("POSTGRES", index, "ENABLED"))); raw != "" {
		return strings.EqualFold(raw, "true")
	}
	return strings.TrimSpace(env.Get(InstanceKey("POSTGRES", index, "DATABASE"))) != ""
}

func PrimaryPostgresInstance(env EnvMap) PostgresInstance {
	dbs, wildcard := ParseDatabaseSpec(env.Get("POSTGRES_DATABASE"))
	inst := PostgresInstance{
		Index:     1,
		Label:     strings.TrimSpace(env.Get("POSTGRES_NAME")),
		Host:      strings.TrimSpace(env.Get("POSTGRES_HOST")),
		Port:      strings.TrimSpace(env.Get("POSTGRES_PORT")),
		User:      strings.TrimSpace(env.Get("POSTGRES_USER")),
		Pass:      env.Get("POSTGRES_PASS"),
		Databases: dbs,
		Wildcard:  wildcard,
		DumpBin:   env.GetOrDefault("PG_DUMP_BIN", "pg_dump"),
	}
	if inst.Label != "" {
		inst.Tag = SanitizeBaseName(inst.Label, "inst1")
	}
	return inst
}

func ResolvePostgresInstances(env EnvMap) []PostgresInstance {
	defaultDumpBin := env.GetOrDefault("PG_DUMP_BIN", "pg_dump")
	var instances []PostgresInstance
	if postgresPrimaryEnabled(env) {
		instances = append(instances, PrimaryPostgresInstance(env))
	}
	for _, idx := range discoverExtraInstanceIndices(env, "POSTGRES") {
		if !postgresIndexedEnabled(env, idx) {
			continue
		}
		dbs, wildcard := ParseDatabaseSpec(env.Get(InstanceKey("POSTGRES", idx, "DATABASE")))
		instances = append(instances, PostgresInstance{
			Index:     idx,
			Label:     strings.TrimSpace(env.Get(InstanceKey("POSTGRES", idx, "NAME"))),
			Host:      strings.TrimSpace(env.Get(InstanceKey("POSTGRES", idx, "HOST"))),
			Port:      strings.TrimSpace(env.Get(InstanceKey("POSTGRES", idx, "PORT"))),
			User:      strings.TrimSpace(env.Get(InstanceKey("POSTGRES", idx, "USER"))),
			Pass:      env.Get(InstanceKey("POSTGRES", idx, "PASS")),
			Databases: dbs,
			Wildcard:  wildcard,
			DumpBin:   FirstNonEmpty(env.Get(InstanceKey("POSTGRES", idx, "DUMP_BIN")), defaultDumpBin),
		})
	}
	assignTags(
		len(instances),
		func(i int) int { return instances[i].Index },
		func(i int) string { return instances[i].Label },
		func(i int, tag string) { instances[i].Tag = tag },
	)
	return instances
}

func PrimaryMySQLInstance(env EnvMap) MySQLInstance {
	dbs, wildcard := ParseDatabaseSpec(env.Get("MYSQL_DATABASE"))
	inst := MySQLInstance{
		Index:     1,
		Label:     strings.TrimSpace(env.Get("MYSQL_NAME")),
		Host:      strings.TrimSpace(env.Get("MYSQL_HOST")),
		Port:      strings.TrimSpace(env.Get("MYSQL_PORT")),
		User:      strings.TrimSpace(env.Get("MYSQL_USER")),
		Pass:      env.Get("MYSQL_PASS"),
		Databases: dbs,
		Wildcard:  wildcard,
		DumpBin:   env.GetOrDefault("MYSQL_DUMP_BIN", "mysqldump"),
	}
	if inst.Label != "" {
		inst.Tag = SanitizeBaseName(inst.Label, "inst1")
	}
	return inst
}

func ResolveMySQLInstances(env EnvMap) []MySQLInstance {
	defaultDumpBin := env.GetOrDefault("MYSQL_DUMP_BIN", "mysqldump")
	var instances []MySQLInstance
	if env.Bool("MYSQL_ENABLED", false) {
		instances = append(instances, PrimaryMySQLInstance(env))
	}
	for _, idx := range discoverExtraInstanceIndices(env, "MYSQL") {
		if !env.Bool(InstanceKey("MYSQL", idx, "ENABLED"), false) {
			continue
		}
		dbs, wildcard := ParseDatabaseSpec(env.Get(InstanceKey("MYSQL", idx, "DATABASE")))
		instances = append(instances, MySQLInstance{
			Index:     idx,
			Label:     strings.TrimSpace(env.Get(InstanceKey("MYSQL", idx, "NAME"))),
			Host:      strings.TrimSpace(env.Get(InstanceKey("MYSQL", idx, "HOST"))),
			Port:      strings.TrimSpace(env.Get(InstanceKey("MYSQL", idx, "PORT"))),
			User:      strings.TrimSpace(env.Get(InstanceKey("MYSQL", idx, "USER"))),
			Pass:      env.Get(InstanceKey("MYSQL", idx, "PASS")),
			Databases: dbs,
			Wildcard:  wildcard,
			DumpBin:   FirstNonEmpty(env.Get(InstanceKey("MYSQL", idx, "DUMP_BIN")), defaultDumpBin),
		})
	}
	assignTags(
		len(instances),
		func(i int) int { return instances[i].Index },
		func(i int) string { return instances[i].Label },
		func(i int, tag string) { instances[i].Tag = tag },
	)
	return instances
}

func PrimaryMongoInstance(env EnvMap) MongoInstance {
	dbs, wildcard := ParseDatabaseSpec(env.Get("MONGO_DATABASE"))
	inst := MongoInstance{
		Index:     1,
		Label:     strings.TrimSpace(env.Get("MONGO_NAME")),
		URI:       strings.TrimSpace(env.Get("MONGO_URI")),
		Host:      strings.TrimSpace(env.Get("MONGO_HOST")),
		Port:      strings.TrimSpace(env.Get("MONGO_PORT")),
		User:      strings.TrimSpace(env.Get("MONGO_USER")),
		Pass:      env.Get("MONGO_PASS"),
		AuthDB:    strings.TrimSpace(env.Get("MONGO_AUTH_DB")),
		Databases: dbs,
		Wildcard:  wildcard,
		DumpBin:   env.GetOrDefault("MONGO_DUMP_BIN", "mongodump"),
	}
	if inst.Label != "" {
		inst.Tag = SanitizeBaseName(inst.Label, "inst1")
	}
	return inst
}

func ResolveMongoInstances(env EnvMap) []MongoInstance {
	defaultDumpBin := env.GetOrDefault("MONGO_DUMP_BIN", "mongodump")
	var instances []MongoInstance
	if env.Bool("MONGO_ENABLED", false) {
		instances = append(instances, PrimaryMongoInstance(env))
	}
	for _, idx := range discoverExtraInstanceIndices(env, "MONGO") {
		if !env.Bool(InstanceKey("MONGO", idx, "ENABLED"), false) {
			continue
		}
		dbs, wildcard := ParseDatabaseSpec(env.Get(InstanceKey("MONGO", idx, "DATABASE")))
		instances = append(instances, MongoInstance{
			Index:     idx,
			Label:     strings.TrimSpace(env.Get(InstanceKey("MONGO", idx, "NAME"))),
			URI:       strings.TrimSpace(env.Get(InstanceKey("MONGO", idx, "URI"))),
			Host:      strings.TrimSpace(env.Get(InstanceKey("MONGO", idx, "HOST"))),
			Port:      strings.TrimSpace(env.Get(InstanceKey("MONGO", idx, "PORT"))),
			User:      strings.TrimSpace(env.Get(InstanceKey("MONGO", idx, "USER"))),
			Pass:      env.Get(InstanceKey("MONGO", idx, "PASS")),
			AuthDB:    strings.TrimSpace(env.Get(InstanceKey("MONGO", idx, "AUTH_DB"))),
			Databases: dbs,
			Wildcard:  wildcard,
			DumpBin:   FirstNonEmpty(env.Get(InstanceKey("MONGO", idx, "DUMP_BIN")), defaultDumpBin),
		})
	}
	assignTags(
		len(instances),
		func(i int) int { return instances[i].Index },
		func(i int) string { return instances[i].Label },
		func(i int, tag string) { instances[i].Tag = tag },
	)
	return instances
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
	return len(ResolvePostgresInstances(env)) > 0
}

func SourceEnabled(env EnvMap, name string) bool {
	switch name {
	case "postgres":
		return len(ResolvePostgresInstances(env)) > 0
	case "mysql":
		return len(ResolveMySQLInstances(env)) > 0
	case "mongo":
		return len(ResolveMongoInstances(env)) > 0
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

func ValidateDumpBin(engine, bin string) error {
	trimmed := strings.TrimSpace(bin)
	if trimmed == "" {
		return fmt.Errorf("%s dump binary path cannot be empty", engine)
	}
	if strings.ContainsAny(trimmed, "\n\r\x00") {
		return fmt.Errorf("invalid control character in %s dump binary %q", engine, bin)
	}
	for _, seg := range strings.Split(filepath.ToSlash(trimmed), "/") {
		if seg == ".." {
			return fmt.Errorf("path traversal not allowed in %s dump binary %q", engine, bin)
		}
	}
	base := strings.ToLower(filepath.Base(trimmed))
	for _, suf := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, suf)
	}
	allowed, ok := allowedDumpBins[engine]
	if !ok || !allowed[base] {
		return fmt.Errorf("disallowed %s dump binary %q (basename %q not in allowlist)", engine, bin, base)
	}
	return nil
}

func ValidateDatabaseName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("database name cannot be empty")
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("invalid database name %q: cannot start with '-'", name)
	}
	if strings.ContainsAny(trimmed, "\n\r\x00") {
		return fmt.Errorf("invalid database name %q: contains control characters", name)
	}
	return nil
}

func BuildMySQLArgs(defaultsFile, db string) []string {
	return []string{
		"--defaults-extra-file=" + defaultsFile,
		"--single-transaction",
		"--quick",
		"--routines",
		"--triggers",
		"--",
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
