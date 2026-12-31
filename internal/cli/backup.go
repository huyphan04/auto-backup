package cli

import (
	"flag"
	"fmt"
	"strings"

	"auto-backup/internal/usecase"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*s = append(*s, trimmed)
		}
	}
	return nil
}

func (a *App) cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	scheduled := false
	fs.BoolVar(&scheduled, "scheduled", false, "Check BACKUP_INTERVAL_HOURS and skip if not yet due")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return a.Backup.RunCycle(usecase.CycleOptions{
		EnvFile:   a.DefaultEnvPath,
		CacheFile: a.DefaultCachePath,
		Scheduled: scheduled,
	})
}

func (a *App) cmdBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var sources stringSliceFlag
	fs.Var(&sources, "source", "Backup source to run (postgres, mysql, mongo, nginx); may be repeated")
	if err := fs.Parse(args); err != nil {
		return err
	}

	res, err := a.Backup.BackupOnly(usecase.BackupOptions{
		EnvFile:      a.DefaultEnvPath,
		CacheFile:    a.DefaultCachePath,
		SourceFilter: sources,
	})
	if res != nil {
		for _, dumpFile := range res.DumpFiles {
			fmt.Fprintln(a.Stdout, dumpFile)
		}
	}
	return err
}

func (a *App) cmdUpload(target, cmdName string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: auto-backup %s <path-to-file>", cmdName)
	}
	webURL, err := a.Backup.Upload(target, a.DefaultEnvPath, a.DefaultCachePath, args[0])
	if err != nil {
		return err
	}
	fmt.Fprintln(a.Stdout, webURL)
	return nil
}

func (a *App) cmdTestNotify(_ []string) error {
	sent, err := a.Backup.TestNotify(a.DefaultEnvPath, a.DefaultCachePath)
	if len(sent) > 0 {
		fmt.Fprintf(a.Stdout, "Test notification sent to: %s\n", strings.Join(sent, ", "))
	}
	return err
}
