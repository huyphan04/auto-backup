package cli

import "flag"

func (a *App) cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	dryRun := false
	fs.BoolVar(&dryRun, "dry-run", false, "Run preflight checks only without changing the system")
	fs.BoolVar(&dryRun, "n", false, "Alias for --dry-run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return a.System.Install(dryRun, a.Stdout)
}

func (a *App) cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var purge, assumeYes bool
	fs.BoolVar(&purge, "purge", false, "Also remove install dir, dumps, .env, log file, and service user")
	fs.BoolVar(&assumeYes, "yes", false, "Skip confirmation prompt")
	fs.BoolVar(&assumeYes, "y", false, "Alias for --yes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return a.System.Uninstall(purge, assumeYes, a.Stdin, a.Stdout)
}
