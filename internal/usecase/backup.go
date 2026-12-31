package usecase

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"auto-backup/internal/domain"
)

type BackupOptions struct {
	EnvFile      string
	SourceFilter []string
}

type CycleOptions struct {
	EnvFile string
}

type BackupResult struct {
	DumpFiles []string
}

type BackupService struct {
	store     EnvStore
	logRes    LoggerResolver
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

func (b *BackupService) loadLocalEnv(envFile string) domain.EnvMap {
	localEnv, err := b.store.Read(envFile)
	if err != nil {
		localEnv = nil
	}
	return domain.MergeEnv(b.store.ProcessEnv(), localEnv)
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
	env := b.loadLocalEnv(opts.EnvFile)
	secrets := domain.CollectSecrets(env)

	log, logWarning := b.logRes.Resolve(env)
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
	res := &BackupResult{}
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
				failures = append(failures, fmt.Sprintf("%s: %s", target, domain.RedactSecrets(out.Err.Error(), secrets)))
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

	env := b.loadLocalEnv(opts.EnvFile)
	secrets := domain.CollectSecrets(env)

	log, logWarning := b.logRes.Resolve(env)
	log.Log("run", "=== Backup cycle started ===")

	var warnings []string
	if logWarning != "" {
		log.Log("run", "WARNING: "+logWarning)
	}

	req := b.newDumpRequest(env)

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
					failures = append(failures, fmt.Sprintf("%s (SharePoint upload): %s", target, domain.RedactSecrets(err.Error(), secrets)))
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
						warnings = append(warnings, fmt.Sprintf("%s (OneDrive upload): %s", target, domain.RedactSecrets(err.Error(), secrets)))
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

	log.Log("run", "=== Backup cycle finished ===")
	return nil
}

func (b *BackupService) TestNotify(envFile string) ([]string, error) {
	env := b.loadLocalEnv(envFile)

	var enabled []Notifier
	for _, n := range b.notifiers {
		if n.Enabled(env) {
			enabled = append(enabled, n)
		}
	}
	if len(enabled) == 0 {
		return nil, fmt.Errorf("no notification channel enabled (enable DISCORD_ENABLED or TELEGRAM_ENABLED in .env)")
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

func (b *BackupService) Upload(target, envFile, filePath string) (string, error) {
	uploader, ok := b.uploaders[target]
	if !ok {
		return "", fmt.Errorf("unknown upload target: %s", target)
	}
	localEnv, _ := b.store.Read(envFile)
	env := domain.MergeEnv(localEnv, b.store.ProcessEnv())
	log, _ := b.logRes.Resolve(env)
	return uploader.Upload(env, filePath, "", log)
}
