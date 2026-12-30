package main

import (
	"fmt"
	"os"
	"strings"
)

func printUsage() {
	fmt.Print(`Usage: auto-backup <command> [options]

Commands:
  run                Run one full backup cycle (sync -> pg_dump -> SharePoint -> OneDrive)
  backup             Dump PostgreSQL to .sql.gz and prune old local dumps
  sync               Sync configuration from Google Sheet into .env.cache
  upload-sharepoint  Upload a file to SharePoint via Microsoft Graph
  upload-onedrive    Upload a file to OneDrive via Microsoft Graph
  install            Install auto-backup under /opt/auto-backup as a systemd timer service
  uninstall          Stop/remove systemd units (use --purge to remove data, log, and user)
  help               Show this help
`)
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := strings.ToLower(os.Args[1])
	args := os.Args[2:]

	var err error
	switch cmd {
	case "run":
		err = cmdRun(args)
	case "backup":
		err = cmdBackup(args)
	case "sync":
		err = cmdSync(args)
	case "upload-sharepoint":
		err = cmdUploadSharePoint(args)
	case "upload-onedrive":
		err = cmdUploadOneDrive(args)
	case "install":
		err = cmdInstall(args)
	case "uninstall":
		err = cmdUninstall(args)
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
