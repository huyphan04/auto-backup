package main

import (
	"os"
	"path/filepath"
	"time"

	"auto-backup/internal/adapter/dumper"
	"auto-backup/internal/adapter/envfile"
	"auto-backup/internal/adapter/graph"
	"auto-backup/internal/adapter/notifier"
	"auto-backup/internal/adapter/sheets"
	"auto-backup/internal/adapter/sysops"
	"auto-backup/internal/cli"
	"auto-backup/internal/usecase"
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

func main() {
	dir := baseDir()

	store := envfile.NewStore()
	logRes := envfile.NewLogResolver(time.Now)
	sheetClient := sheets.NewClient()
	graphClient := graph.NewClient()

	syncSvc := usecase.NewSyncService(store, sheetClient)
	backupSvc := usecase.NewBackupService(
		store,
		logRes,
		syncSvc,
		dumper.All(),
		[]usecase.Uploader{
			graph.NewSharePointUploader(graphClient),
			graph.NewOneDriveUploader(graphClient),
		},
		dumper.NewFSPruner(),
		notifier.All(),
		notifier.NewHostIPResolver(),
		time.Now,
	)
	sysInstaller := sysops.NewSystemdInstaller(store)

	app := &cli.App{
		Sync:             syncSvc,
		Backup:           backupSvc,
		System:           sysInstaller,
		DefaultEnvPath:   filepath.Join(dir, ".env"),
		DefaultCachePath: filepath.Join(dir, ".env.cache"),
		Stdin:            os.Stdin,
		Stdout:           os.Stdout,
		Stderr:           os.Stderr,
	}

	os.Exit(app.Run(os.Args[1:]))
}
