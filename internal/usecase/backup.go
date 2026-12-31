package usecase

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auto-backup/internal/domain"
)

type BackupOptions struct {
	EnvFile      string
	CacheFile    string
	SourceFilter []string
}

type CycleOptions struct {
	EnvFile   string
	CacheFile string
	Scheduled bool
}

type BackupResult struct {
	DumpFiles   []string
	IgnoredKeys []string
}

type BackupService struct {
	store     EnvStore
	logRes    LoggerResolver
	syncSvc   *SyncService
	dumpers   map[string]Dumper
	uploaders map[string]Uploader
	pruner    RetentionPruner
	notifiers []Notifier
	ipRes     IPResolver
	clock     Clock
}

func NewBackupService(
	store EnvStore,
	logRes LoggerResolver,
	syncSvc *SyncService,
	dumpers []Dumper,
	uploaders []Uploader,
	pruner RetentionPruner,
	notifiers []Notifier,
	ipRes IPResolver,
	clock Clock,
) *BackupService {
	dMap := make(map[string]Dumper, len(dumpers))
	for _, d := range dumpers {
		dMap[d.Name()] = d
	}
	uMap := make(map[string]Uploader, len(uploaders))
	for _, u := range uploaders {
		uMap[u.Name()] = u
	}
	if clock == nil {
		clock = time.Now
	}
	return &BackupService{
		store:     store,
		logRes:    logRes,
		syncSvc:   syncSvc,
		dumpers:   dMap,
		uploaders: uMap,
		pruner:    pruner,
		notifiers: notifiers,
		ipRes:     ipRes,
		clock:     clock,
	}
}

func (b *BackupService) resolveServerIP(env domain.EnvMap) string {
	if b.ipRes != nil {
		if ip := strings.TrimSpace(b.ipRes.ResolveServerIP(env)); ip != "" {
			return ip
		}
	}
	return domain.FirstNonEmpty(env.Get("SERVER_IP"), "unknown")
}

func mergeRuntimeEnv(baseEnv, cacheEnv domain.EnvMap) (domain.EnvMap, []string) {
	safeCache, pathWarnings := domain.SanitizeRemoteCachePaths(cacheEnv)
	env := domain.MergeEnv(baseEnv, safeCache)
	// Local host-path overrides in .env / process env always win over remote sheet paths.
	for _, hostKey := range []string{"BACKUP_DIR", "LOG_FILE", "NGINX_CONFIG_DIR"} {
		if v := strings.TrimSpace(baseEnv.Get(hostKey)); v != "" {
			env[hostKey] = v
		}
	}
	return env, pathWarnings
}

func redactSlice(items []string, secrets []string) []string {
	if len(items) == 0 || len(secrets) == 0 {
		return items
	}
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = domain.RedactSecrets(s, secrets)
	}
	return out
}

func (b *BackupService) buildReport(
	env domain.EnvMap,
	baseName string,
	startedAt time.Time,
	artifacts []domain.BackupArtifact,
	targets []string,
	warnings []string,
	failures []string,
) domain.BackupReport {
	finishedAt := b.clock()
	dur := finishedAt.Sub(startedAt)
	if dur < 0 {
		dur = 0
	}
	status := domain.BackupStatusSuccess
	if len(failures) > 0 {
		status = domain.BackupStatusFailed
	}
	secrets := domain.CollectSecrets(env)
	return domain.BackupReport{
		Status:     status,
		ServerName: domain.ResolveServerLabel(env, baseName),
		BaseName:   baseName,
		ServerIP:   b.resolveServerIP(env),
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
		Duration:   dur,
		Artifacts:  artifacts,
		Targets:    targets,
		Warnings:   redactSlice(warnings, secrets),
		Errors:     redactSlice(failures, secrets),
	}
}

func (b *BackupService) dispatchNotifications(env domain.EnvMap, report domain.BackupReport, log Logger) {
	for _, n := range b.notifiers {
		if !n.Enabled(env) {
			continue
		}
		if err := n.Notify(env, report); err != nil {
			log.Log("notify", fmt.Sprintf("WARNING: %s notification failed: %v", n.Name(), err))
		} else {
			log.Log("notify", fmt.Sprintf("INFO: %s notification sent (%s)", n.Name(), report.Status))
		}
	}
}

func (b *BackupService) loadBootstrapEnv(envFile string) (domain.EnvMap, []string) {
	rawLocal, err := b.store.Read(envFile)
	if err != nil {
		rawLocal = nil
	}
	allowedLocal, ignored := domain.FilterLocalBootstrap(rawLocal)
	return domain.MergeEnv(b.store.ProcessEnv(), allowedLocal), ignored
}

func (b *BackupService) requireSheetURL(env domain.EnvMap, ignored []string) error {
	if strings.TrimSpace(env.Get("GSHEET_SYNC_URL")) != "" {
		return nil
	}
	return &MissingSheetURLError{IgnoredKeys: ignored}
}

// MissingSheetURLError allows the CLI layer to print ignored-key warnings to stderr
// without the usecase writing directly to os.Stderr.
type MissingSheetURLError struct {
	IgnoredKeys []string
}

func (e *MissingSheetURLError) Error() string {
	return "GSHEET_SYNC_URL is required: database credentials must come from the Google Sheet"
}

func logIgnoredLocalKeys(log Logger, ignored []string) {
	for _, k := range ignored {
		log.Log("run", fmt.Sprintf("WARNING: key %s in .env is ignored, declare it in the Google Sheet", k))
	}
}

func lastBackupStatePath(backupDir string) string {
	return filepath.Join(backupDir, ".last-backup")
}

func readLastBackupTime(backupDir string) time.Time {
	data, err := os.ReadFile(lastBackupStatePath(backupDir))
	if err != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}
	}
	return t
}

func (b *BackupService) writeLastBackupTime(backupDir string, t time.Time) {
	if backupDir == "" {
		return
	}
	_, _ = b.store.WriteAtomic(lastBackupStatePath(backupDir), []byte(t.UTC().Format(time.RFC3339)+"\n"), 0o600, false)
}

func (b *BackupService) newDumpRequest(env domain.EnvMap) domain.DumpRequest {
	return domain.DumpRequest{
		BackupDir: env.GetOrDefault("BACKUP_DIR", domain.DefaultBackupDir),
		BaseName:  domain.ResolveBaseName(env),
		Timestamp: b.clock().Format("0304PM_02_01_2006"),
		Env:       env,
	}
}

func (b *BackupService) pruneCutoff(env domain.EnvMap) time.Time {
	hours := domain.ResolveRetentionHours(env)
	return b.clock().Add(-time.Duration(hours*60) * time.Minute)
}

func (b *BackupService) BackupOnly(opts BackupOptions) (*BackupResult, error) {
	rawLocal, err := b.store.Read(opts.EnvFile)
	if err != nil {
		rawLocal = nil
	}
	procEnv := b.store.ProcessEnv()
	sheetURL := strings.TrimSpace(domain.FirstNonEmpty(procEnv.Get("GSHEET_SYNC_URL"), rawLocal.Get("GSHEET_SYNC_URL")))

	var (
		env          domain.EnvMap
		ignored      []string
		pathWarnings []string
	)
	if sheetURL != "" {
		allowedLocal, ign := domain.FilterLocalBootstrap(rawLocal)
		ignored = ign
		baseEnv := domain.MergeEnv(procEnv, allowedLocal)
		cacheEnv, _ := b.store.Read(opts.CacheFile)
		env, pathWarnings = mergeRuntimeEnv(baseEnv, cacheEnv)
	} else {
		env = domain.MergeEnv(procEnv, rawLocal)
	}

	log, logWarning := b.logRes.Resolve(env)
	logIgnoredLocalKeys(log, ignored)
	for _, w := range pathWarnings {
		log.Log("run", "WARNING: "+w)
	}
	if logWarning != "" {
		log.Log("run", "WARNING: "+logWarning)
	}

	sourceNames, err := domain.SelectSources(env, opts.SourceFilter)
	if err != nil {
		return nil, err
	}
	if len(sourceNames) == 0 {
		return nil, fmt.Errorf("no backup source enabled")
	}

	req := b.newDumpRequest(env)
	res := &BackupResult{IgnoredKeys: ignored}
	var failures []string

	for _, name := range sourceNames {
		dumper, ok := b.dumpers[name]
		if !ok {
			failures = append(failures, fmt.Sprintf("%s: dumper not registered", name))
			continue
		}
		for _, out := range dumper.Dump(req, log) {
			target := out.Target
			if target == "" {
				target = name
			}
			if out.Err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", target, out.Err))
				continue
			}
			res.DumpFiles = append(res.DumpFiles, out.FilePath)
		}
	}

	b.pruner.Prune(req.BackupDir, b.pruneCutoff(env), log)
	if len(failures) > 0 {
		return res, fmt.Errorf("backup failed: %s", strings.Join(failures, "; "))
	}
	return res, nil
}

func (b *BackupService) RunCycle(opts CycleOptions) error {
	startedAt := b.clock()

	rawLocal, err := b.store.Read(opts.EnvFile)
	if err != nil {
		rawLocal = nil
	}
	procEnv := b.store.ProcessEnv()
	sheetURL := strings.TrimSpace(domain.FirstNonEmpty(procEnv.Get("GSHEET_SYNC_URL"), rawLocal.Get("GSHEET_SYNC_URL")))

	var (
		env          domain.EnvMap
		ignored      []string
		pathWarnings []string
		syncWarning  string
	)
	if sheetURL != "" {
		allowedLocal, ign := domain.FilterLocalBootstrap(rawLocal)
		ignored = ign
		baseEnv := domain.MergeEnv(procEnv, allowedLocal)

		_, err := b.syncSvc.Sync(SyncOptions{
			EnvFile:   opts.EnvFile,
			CacheFile: opts.CacheFile,
			Quiet:     true,
		})
		if err != nil {
			if b.store.Exists(opts.CacheFile) {
				syncWarning = fmt.Sprintf("Google Sheet sync failed; falling back to existing cache %s", opts.CacheFile)
			} else {
				syncErr := fmt.Errorf("Google Sheet sync failed and no cache file exists at %s: %w", opts.CacheFile, err)
				log, _ := b.logRes.Resolve(baseEnv)
				baseName := domain.ResolveBaseName(baseEnv)
				b.dispatchNotifications(baseEnv, b.buildReport(baseEnv, baseName, startedAt, nil, nil, nil, []string{syncErr.Error()}), log)
				return syncErr
			}
		}

		cacheEnv, _ := b.store.Read(opts.CacheFile)
		env, pathWarnings = mergeRuntimeEnv(baseEnv, cacheEnv)
	} else {
		env = domain.MergeEnv(procEnv, rawLocal)
	}

	secrets := domain.CollectSecrets(env)

	log, logWarning := b.logRes.Resolve(env)
	log.Log("run", "=== Backup cycle started ===")
	logIgnoredLocalKeys(log, ignored)

	var warnings []string
	for _, w := range pathWarnings {
		log.Log("run", "WARNING: "+w)
		warnings = append(warnings, w)
	}
	if syncWarning != "" {
		log.Log("run", "WARNING: "+syncWarning)
		warnings = append(warnings, syncWarning)
	}
	if logWarning != "" {
		log.Log("run", "WARNING: "+logWarning)
	}

	req := b.newDumpRequest(env)

	if opts.Scheduled {
		intervalHours := domain.ResolveBackupIntervalHours(env)
		lastRun := readLastBackupTime(req.BackupDir)
		due, nextDue := domain.IsBackupDue(lastRun, startedAt, intervalHours)
		if !due {
			log.Log("run", fmt.Sprintf("INFO: skipping scheduled backup (BACKUP_INTERVAL_HOURS=%d, last run=%s, next due=%s)", intervalHours, lastRun.UTC().Format(time.RFC3339), nextDue.UTC().Format(time.RFC3339)))
			return nil
		}
	}

	sourceNames, err := domain.SelectSources(env, nil)
	if err != nil {
		log.Log("run", fmt.Sprintf("ERROR: %v", err))
		b.dispatchNotifications(env, b.buildReport(env, req.BaseName, startedAt, nil, nil, warnings, []string{err.Error()}), log)
		return err
	}
	if len(sourceNames) == 0 {
		err := fmt.Errorf("no backup source enabled")
		log.Log("run", fmt.Sprintf("ERROR: %v", err))
		b.dispatchNotifications(env, b.buildReport(env, req.BaseName, startedAt, nil, nil, warnings, []string{err.Error()}), log)
		return err
	}

	spEnabled := env.Bool("SHAREPOINT_ENABLED", true)
	odEnabled := env.Bool("ONEDRIVE_ENABLED", false)
	var (
		artifacts  []domain.BackupArtifact
		failures   []string
		spUploaded bool
		odUploaded bool
	)

	for _, name := range sourceNames {
		dumper, ok := b.dumpers[name]
		if !ok {
			log.Log("run", fmt.Sprintf("ERROR: %s dumper not registered", name))
			failures = append(failures, fmt.Sprintf("%s: dumper not registered", name))
			continue
		}

		for _, out := range dumper.Dump(req, log) {
			target := out.Target
			if target == "" {
				target = name
			}
			if out.Err != nil {
				safeErr := domain.RedactSecrets(out.Err.Error(), secrets)
				log.Log("run", fmt.Sprintf("ERROR: %s backup failed: %s", target, safeErr))
				failures = append(failures, fmt.Sprintf("%s: %s", target, safeErr))
				continue
			}
			dumpFile := out.FilePath
			size, exists := b.pruner.FileSize(dumpFile)
			if !exists {
				log.Log("run", fmt.Sprintf("ERROR: %s backup did not produce a valid dump file", target))
				failures = append(failures, fmt.Sprintf("%s: missing dump file", target))
				continue
			}
			artifacts = append(artifacts, domain.BackupArtifact{
				Source:   target,
				FileName: filepath.Base(dumpFile),
				Size:     size,
			})

			if spEnabled {
				log.Log("run", fmt.Sprintf("Dump created: %s, uploading to SharePoint...", dumpFile))
				if up, ok := b.uploaders["sharepoint"]; !ok {
					failures = append(failures, fmt.Sprintf("%s (SharePoint upload): uploader not registered", target))
				} else if _, err := up.Upload(env, dumpFile, out.Project, log); err != nil {
					log.Log("run", fmt.Sprintf("ERROR: upload failed for %s (file kept locally for the next retry)", dumpFile))
					failures = append(failures, fmt.Sprintf("%s (SharePoint upload): %v", target, err))
				} else {
					log.Log("run", fmt.Sprintf("Upload succeeded for %s", dumpFile))
					spUploaded = true
				}
			} else {
				log.Log("run", fmt.Sprintf("Dump created: %s (SharePoint upload disabled via SHAREPOINT_ENABLED=false)", dumpFile))
			}

			if odEnabled {
				log.Log("run", fmt.Sprintf("Uploading %s to OneDrive...", dumpFile))
				if up, ok := b.uploaders["onedrive"]; ok {
					if _, err := up.Upload(env, dumpFile, out.Project, log); err != nil {
						log.Log("run", fmt.Sprintf("WARNING: OneDrive upload failed for %s (kept locally)", dumpFile))
						warnings = append(warnings, fmt.Sprintf("%s (OneDrive upload): %v", target, err))
					} else {
						log.Log("run", fmt.Sprintf("OneDrive upload succeeded for %s", dumpFile))
						odUploaded = true
					}
				}
			}
		}
	}

	b.pruner.Prune(req.BackupDir, b.pruneCutoff(env), log)

	var targets []string
	if spUploaded {
		targets = append(targets, "SharePoint")
	}
	if odUploaded {
		targets = append(targets, "OneDrive")
	}
	if !spEnabled && !odEnabled && len(artifacts) > 0 {
		targets = append(targets, "Local VPS")
	}

	report := b.buildReport(env, req.BaseName, startedAt, artifacts, targets, warnings, failures)
	b.dispatchNotifications(env, report, log)

	if len(failures) > 0 {
		msg := domain.RedactSecrets(strings.Join(failures, "; "), secrets)
		log.Log("run", fmt.Sprintf("ERROR: backup cycle completed with failures: %s", msg))
		log.Log("run", "=== Backup cycle finished with errors ===")
		return fmt.Errorf("backup cycle failed: %s", msg)
	}

	b.writeLastBackupTime(req.BackupDir, startedAt)
	log.Log("run", "=== Backup cycle finished ===")
	return nil
}

func (b *BackupService) TestNotify(envFile, cacheFile string) ([]string, error) {
	baseEnv, _ := b.loadBootstrapEnv(envFile)
	cacheEnv, _ := b.store.Read(cacheFile)
	env := domain.MergeEnv(baseEnv, cacheEnv)

	var enabled []Notifier
	for _, n := range b.notifiers {
		if n.Enabled(env) {
			enabled = append(enabled, n)
		}
	}
	if len(enabled) == 0 {
		return nil, fmt.Errorf("no notification channel enabled (enable DISCORD_ENABLED or TELEGRAM_ENABLED in Google Sheet and run sync)")
	}

	now := b.clock()
	baseName := domain.ResolveBaseName(env)
	sampleFile := domain.BackupFileName(baseName, "postgres", now.Format("0304PM_02_01_2006"), ".sql.gz")
	report := domain.BackupReport{
		Status:     domain.BackupStatusSuccess,
		ServerName: domain.ResolveServerLabel(env, baseName),
		BaseName:   baseName,
		ServerIP:   b.resolveServerIP(env),
		StartedAt:  now,
		FinishedAt: now,
		Duration:   0,
		Artifacts: []domain.BackupArtifact{
			{Source: "test", FileName: sampleFile, Size: 0},
		},
		IsTest: true,
	}

	var sent []string
	var errs []string
	for _, n := range enabled {
		if err := n.Notify(env, report); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", n.Name(), err))
		} else {
			sent = append(sent, n.Name())
		}
	}
	if len(errs) > 0 {
		return sent, fmt.Errorf("notification test failed: %s", strings.Join(errs, "; "))
	}
	return sent, nil
}

func (b *BackupService) Upload(target, envFile, cacheFile, filePath string) (string, error) {
	uploader, ok := b.uploaders[target]
	if !ok {
		return "", fmt.Errorf("unknown upload target: %s", target)
	}
	localEnv, _ := b.store.Read(envFile)
	cacheEnv, _ := b.store.Read(cacheFile)
	// Precedence matches original loadEnvDefaults(cache) then loadEnvDefaults(env):
	// process env > .env.cache > .env.
	env := domain.MergeEnv(localEnv, cacheEnv, b.store.ProcessEnv())
	log, _ := b.logRes.Resolve(env)
	return uploader.Upload(env, filePath, "", log)
}
