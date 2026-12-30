package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"auto-backup/internal/usecase"
)

type App struct {
	Sync             *usecase.SyncService
	Backup           *usecase.BackupService
	System           usecase.SystemInstaller
	DefaultEnvPath   string
	DefaultCachePath string
	Stdin            io.Reader
	Stdout           io.Writer
	Stderr           io.Writer
}

func (a *App) PrintUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: auto-backup <command> [options]

Commands:
  run                Run one full backup cycle (sync -> dump enabled sources -> SharePoint -> OneDrive)
  backup             Dump enabled sources (use --source NAME to filter) and prune old local dumps
  sync               Sync configuration from Google Sheet into .env.cache
  upload-sharepoint  Upload a file to SharePoint via Microsoft Graph
  upload-onedrive    Upload a file to OneDrive via Microsoft Graph
  test-notify        Send a test notification to enabled Discord / Telegram channels
  install            Install auto-backup under /opt/auto-backup as a systemd timer service
  uninstall          Stop/remove systemd units (use --purge to remove data, log, and user)
  help               Show this help
`)
}

// Run dispatches CLI arguments and returns an exit code (0 on success, 1 on error).
func (a *App) Run(args []string) int {
	if len(args) < 1 {
		a.PrintUsage(a.Stdout)
		return 1
	}

	cmd := strings.ToLower(args[0])
	rest := args[1:]

	var err error
	switch cmd {
	case "run":
		err = a.cmdRun(rest)
	case "backup":
		err = a.cmdBackup(rest)
	case "sync":
		err = a.cmdSync(rest)
	case "upload-sharepoint":
		err = a.cmdUpload("sharepoint", "upload-sharepoint", rest)
	case "upload-onedrive":
		err = a.cmdUpload("onedrive", "upload-onedrive", rest)
	case "test-notify":
		err = a.cmdTestNotify(rest)
	case "install":
		err = a.cmdInstall(rest)
	case "uninstall":
		err = a.cmdUninstall(rest)
	case "help", "-h", "--help":
		a.PrintUsage(a.Stdout)
		return 0
	default:
		fmt.Fprintf(a.Stderr, "Unknown command: %s\n\n", args[0])
		a.PrintUsage(a.Stdout)
		return 1
	}

	if err != nil {
		var missingSheet *usecase.MissingSheetURLError
		if errors.As(err, &missingSheet) {
			for _, k := range missingSheet.IgnoredKeys {
				fmt.Fprintf(a.Stderr, "WARNING: key %s in .env is ignored, declare it in the Google Sheet\n", k)
			}
		}
		fmt.Fprintf(a.Stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}
