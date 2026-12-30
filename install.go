package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const serviceTemplate = `[Unit]
Description=__PROJECT_NAME__ PostgreSQL backup and SharePoint upload
Wants=network-online.target
After=network-online.target postgresql.service

[Service]
Type=oneshot
User=__SERVICE_USER__
Group=__SERVICE_USER__
ExecStart=__INSTALL_DIR__/auto-backup run
`

const timerTemplate = `[Unit]
Description=Run __PROJECT_NAME__ backup every __INTERVAL_HOURS__ hour(s)

[Timer]
OnCalendar=*-*-* 00/__INTERVAL_HOURS__:00:00
Persistent=true
RandomizedDelaySec=60

[Install]
WantedBy=timers.target
`

const defaultEnvExample = `# Bootstrap configuration for auto-backup (Google Sheet sync mode)
GSHEET_SYNC_URL=
GSHEET_CLIENT_ID=
GSHEET_SYNC_TOKEN=
GSHEET_WORKSHEET=
`

var leftoverPlaceholderRe = regexp.MustCompile(`__[A-Z_]+__`)

func renderUnit(tmpl string) string {
	r := strings.NewReplacer(
		"__PROJECT_NAME__", defaultUnitName,
		"__SERVICE_USER__", defaultUser,
		"__INSTALL_DIR__", defaultInstallDir,
		"__INTERVAL_HOURS__", defaultIntervalH,
	)
	return r.Replace(tmpl)
}

func envValueFromInstalled(key, def string) string {
	for _, f := range []string{
		filepath.Join(defaultInstallDir, ".env.cache"),
		filepath.Join(defaultInstallDir, ".env"),
	} {
		m, err := parseEnvFile(f)
		if err != nil {
			continue
		}
		if v := strings.TrimSpace(m[key]); v != "" {
			return v
		}
	}
	return def
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func userExists(name string) bool {
	cmd := exec.Command("id", name)
	return cmd.Run() == nil
}

func runInstall(dryRun bool) error {
	fmt.Println(">> Preflight checks (dry-run phase)...")
	fmt.Println()

	errors := 0
	ok := func(msg string) { fmt.Printf("  [ok]   %s\n", msg) }
	fail := func(msg string) {
		fmt.Printf("  [FAIL] %s\n", msg)
		errors++
	}

	if isRoot() {
		ok("running as root")
	} else {
		fail("running as root (use: sudo ./auto-backup install)")
	}

	if commandExists("systemctl") {
		ok("systemctl available")
	} else {
		fail("systemctl available")
	}
	if info, err := os.Stat("/run/systemd/system"); err == nil && info.IsDir() {
		ok("systemd is running (/run/systemd/system)")
	} else {
		fail("systemd is running (/run/systemd/system missing)")
	}

	if commandExists("useradd") {
		ok("useradd available")
	} else {
		fail("useradd available")
	}
	if userExists(defaultUser) {
		fmt.Printf("  [info] user %s already exists — kept as-is\n", defaultUser)
	} else {
		fmt.Printf("  [info] user %s will be created\n", defaultUser)
	}

	if commandExists("pg_dump") {
		ok("pg_dump available")
	} else {
		fmt.Println("  [warn] pg_dump not found in PATH (install postgresql-client before running backups)")
	}

	if isDirWritable("/var/log") {
		ok(fmt.Sprintf("/var/log writable (log file: %s)", defaultLogFile))
	} else {
		fail(fmt.Sprintf("/var/log writable (log file: %s)", defaultLogFile))
	}

	if _, err := os.Stat(filepath.Join(defaultInstallDir, ".env")); err == nil {
		fmt.Printf("  [info] %s/.env exists — kept as-is\n", defaultInstallDir)
	} else {
		fmt.Printf("  [info] %s/.env will be created from .env.example\n", defaultInstallDir)
	}

	renderedService := renderUnit(serviceTemplate)
	renderedTimer := renderUnit(timerTemplate)
	if leftoverPlaceholderRe.MatchString(renderedService) || leftoverPlaceholderRe.MatchString(renderedTimer) {
		fail("templates render without leftover __PLACEHOLDER__ tokens")
	} else {
		ok("templates render without leftover __PLACEHOLDER__ tokens")
	}

	if commandExists("systemd-analyze") {
		if info, err := os.Stat("/run/systemd/system"); err == nil && info.IsDir() {
			if tmpDir, err := os.MkdirTemp("", "auto-backup-verify-*"); err == nil {
				svcPath := filepath.Join(tmpDir, defaultUnitName+".service")
				tmrPath := filepath.Join(tmpDir, defaultUnitName+".timer")
				_ = os.WriteFile(svcPath, []byte(renderedService), 0o644)
				_ = os.WriteFile(tmrPath, []byte(renderedTimer), 0o644)
				out, _ := exec.Command("systemd-analyze", "verify", svcPath, tmrPath).CombinedOutput()
				if s := strings.TrimSpace(string(out)); s != "" {
					fmt.Println("  [warn] systemd-analyze verify:")
					for _, line := range strings.Split(s, "\n") {
						fmt.Printf("         %s\n", line)
					}
				}
				_ = os.RemoveAll(tmpDir)
			}
		}
	}

	fmt.Println()
	if errors > 0 {
		fmt.Printf(">> Preflight result: %d failure(s).\n\n", errors)
		return fmt.Errorf("preflight FAILED — nothing was installed")
	}
	fmt.Println(">> Preflight result: all checks passed.")
	fmt.Println()

	if dryRun {
		fmt.Println(">> Dry run passed — no changes were made.")
		fmt.Println("   To install for real, run: sudo ./auto-backup install")
		return nil
	}

	fmt.Println(">> Preflight passed — installing...")
	fmt.Println()

	// Step 1: service user.
	fmt.Println(">> Creating service user (if needed)...")
	if !userExists(defaultUser) {
		cmd := exec.Command("useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", defaultUser)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("useradd failed: %v: %s", err, strings.TrimSpace(string(out)))
		}
	} else {
		fmt.Printf("   (user %s already exists)\n", defaultUser)
	}

	// Step 2: directories.
	fmt.Println(">> Creating directories...")
	dumpsDir := filepath.Join(defaultInstallDir, "dumps")
	if err := os.MkdirAll(dumpsDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s failed: %w", dumpsDir, err)
	}

	// Step 3: log file.
	fmt.Println(">> Creating log file with correct permissions...")
	f, err := os.OpenFile(defaultLogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o664)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", defaultLogFile, err)
	}
	_ = f.Close()
	if err := chownByUser(defaultLogFile, defaultUser); err != nil {
		return err
	}
	if err := os.Chmod(defaultLogFile, 0o664); err != nil {
		return err
	}

	// Step 4: copy binary and .env.
	fmt.Println(">> Installing binary and config...")
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	targetBin := filepath.Join(defaultInstallDir, "auto-backup")
	if filepath.Clean(exePath) != filepath.Clean(targetBin) {
		if err := copyFile(exePath, targetBin, 0o755); err != nil {
			return fmt.Errorf("failed to install binary to %s: %w", targetBin, err)
		}
	} else {
		_ = os.Chmod(targetBin, 0o755)
	}

	targetEnv := filepath.Join(defaultInstallDir, ".env")
	if _, err := os.Stat(targetEnv); os.IsNotExist(err) {
		srcEnvExample := filepath.Join(filepath.Dir(exePath), ".env.example")
		if _, err := os.Stat(srcEnvExample); err == nil {
			if err := copyFile(srcEnvExample, targetEnv, 0o600); err != nil {
				return fmt.Errorf("failed to copy .env.example: %w", err)
			}
		} else {
			if _, err := atomicWriteFile(targetEnv, []byte(defaultEnvExample), 0o600, false); err != nil {
				return fmt.Errorf("failed to create .env: %w", err)
			}
		}
	} else {
		fmt.Printf("   (existing %s kept as-is)\n", targetEnv)
	}
	_ = os.Chmod(targetEnv, 0o600)

	fmt.Println(">> Setting ownership...")
	if err := chownRecursive(defaultInstallDir, defaultUser); err != nil {
		return err
	}

	// Step 5: install manifest.
	fmt.Println(">> Writing install manifest...")
	manifestPath := filepath.Join(defaultInstallDir, ".install-manifest")
	manifestContent := fmt.Sprintf(
		"# Written by auto-backup install — consumed by auto-backup uninstall.\n"+
			"INSTALL_DIR=%s\nBACKUP_DIR=%s\nLOG_FILE=%s\nSERVICE_USER=%s\nUNIT_SERVICE=%s.service\nUNIT_TIMER=%s.timer\n",
		defaultInstallDir,
		envValueFromInstalled("BACKUP_DIR", dumpsDir),
		envValueFromInstalled("LOG_FILE", defaultLogFile),
		defaultUser,
		defaultUnitName,
		defaultUnitName,
	)
	if _, err := atomicWriteFile(manifestPath, []byte(manifestContent), 0o644, false); err != nil {
		return err
	}
	_ = chownByUser(manifestPath, defaultUser)

	// Step 6: systemd units.
	fmt.Println(">> Installing systemd units...")
	svcPath := filepath.Join("/etc/systemd/system", defaultUnitName+".service")
	tmrPath := filepath.Join("/etc/systemd/system", defaultUnitName+".timer")
	if err := os.WriteFile(svcPath, []byte(renderedService), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(tmrPath, []byte(renderedTimer), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl daemon-reload failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("systemctl", "enable", "--now", defaultUnitName+".timer").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl enable failed: %v: %s", err, strings.TrimSpace(string(out)))
	}

	fmt.Println()
	fmt.Println(">> Done.")
	fmt.Printf("   Check timer status : systemctl status %s.timer\n", defaultUnitName)
	fmt.Printf("   Check next run time: systemctl list-timers %s.timer\n", defaultUnitName)
	fmt.Printf("   Test run manually  : sudo -u %s %s run\n", defaultUser, targetBin)
	fmt.Printf("   Check GSheet sync  : sudo -u %s %s sync --dry-run\n", defaultUser, targetBin)
	fmt.Printf("   Watch logs         : tail -f %s\n", defaultLogFile)
	fmt.Printf("   Uninstall          : sudo %s uninstall         (keep data)\n", targetBin)
	fmt.Printf("                        sudo %s uninstall --purge (remove everything)\n", targetBin)
	return nil
}

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	dryRun := false
	fs.BoolVar(&dryRun, "dry-run", false, "Run preflight checks only without changing the system")
	fs.BoolVar(&dryRun, "n", false, "Alias for --dry-run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runInstall(dryRun)
}
