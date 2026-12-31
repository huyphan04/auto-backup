package cli

import (
	"flag"
	"fmt"

	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

func (a *App) cmdSync(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var opts usecase.SyncOptions

	fs.StringVar(&opts.Worksheet, "worksheet", "", "Worksheet tab name")
	fs.StringVar(&opts.Worksheet, "project", "", "Alias for --worksheet")
	fs.StringVar(&opts.URL, "url", "", "Google Apps Script Web App URL")
	fs.StringVar(&opts.ClientID, "client-id", "", "Client ID registered in _access tab")
	fs.StringVar(&opts.Token, "token", "", "Client token")
	fs.BoolVar(&opts.GenerateToken, "generate-token", false, "Generate random token and sha256 hash")
	fs.StringVar(&opts.EnvFile, "env-file", a.DefaultEnvPath, "Bootstrap .env file")
	fs.StringVar(&opts.CacheFile, "output", "", "Target cache file path")
	fs.StringVar(&opts.CacheFile, "cache-file", "", "Alias for --output")
	fs.BoolVar(&opts.List, "list", false, "List all project tabs in Google Sheet")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "Fetch and show masked diff without modifying files")
	fs.BoolVar(&opts.Quiet, "quiet", false, "Suppress normal stdout output")
	fs.BoolVar(&opts.Quiet, "q", false, "Alias for --quiet")

	if err := fs.Parse(args); err != nil {
		return err
	}

	res, err := a.Sync.Sync(opts)
	if err != nil {
		return err
	}

	if res.GeneratedToken != nil {
		fmt.Fprintf(a.Stdout, "GSHEET_CLIENT_ID=%s\n", res.GeneratedToken.ClientID)
		fmt.Fprintf(a.Stdout, "GSHEET_SYNC_TOKEN=%s\n", res.GeneratedToken.Token)
		fmt.Fprintf(a.Stdout, "token_hash=%s\n\n", res.GeneratedToken.TokenHash)
		fmt.Fprintln(a.Stdout, "Row to paste into the '_access' tab:")
		fmt.Fprintf(a.Stdout, "  %s\t%s\t<allowed_projects>\tapproved\t\t\n", res.GeneratedToken.ClientID, res.GeneratedToken.TokenHash)
		return nil
	}

	if opts.List {
		fmt.Fprintf(a.Stdout, "Available worksheets (%d):\n", len(res.Projects))
		for _, name := range res.Projects {
			fmt.Fprintf(a.Stdout, "  - %s\n", name)
		}
		return nil
	}

	if !opts.Quiet {
		a.printDiffSummary(res.Worksheet, res.OldEnv, res.NewEnv, res.Diff, res.DryRun)
	}
	if res.DryRun {
		if !opts.Quiet {
			fmt.Fprintln(a.Stdout, "Dry run complete — no files were modified.")
		}
		return nil
	}
	if !opts.Quiet {
		fmt.Fprintf(a.Stdout, "Updated %s (mode 600).\n", res.CacheFile)
		if res.BackupPath != "" {
			fmt.Fprintf(a.Stdout, "Previous cache backed up to %s (mode 600).\n", res.BackupPath)
		}
	}
	return nil
}

func (a *App) printDiffSummary(worksheet string, oldEnv, newEnv domain.EnvMap, diff domain.EnvDiff, dryRun bool) {
	mode := "SYNC"
	if dryRun {
		mode = "DRY-RUN"
	}
	fmt.Fprintf(a.Stdout, "[%s] Worksheet: %s (total keys: %d)\n", mode, worksheet, len(newEnv))
	if diff.Empty() {
		fmt.Fprintln(a.Stdout, "  No changes detected.")
		return
	}
	for _, k := range diff.Added {
		fmt.Fprintf(a.Stdout, "  + %s=%s\n", k, domain.MaskValue(k, newEnv[k]))
	}
	for _, k := range diff.Updated {
		fmt.Fprintf(a.Stdout, "  ~ %s: %s -> %s\n", k, domain.MaskValue(k, oldEnv[k]), domain.MaskValue(k, newEnv[k]))
	}
	for _, k := range diff.Removed {
		fmt.Fprintf(a.Stdout, "  - %s\n", k)
	}
}
