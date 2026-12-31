package sysops

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"auto-backup/internal/adapter/envfile"
	"auto-backup/internal/domain"
	"auto-backup/internal/usecase"
)

type SystemdInstaller struct {
	store usecase.EnvStore
}

func NewSystemdInstaller(store usecase.EnvStore) *SystemdInstaller {
	return &SystemdInstaller{store: store}
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func userExists(name string) bool {
	cmd := exec.Command("id", name)
	return cmd.Run() == nil
}

func (s *SystemdInstaller) Install(dryRun bool, out io.Writer) error {
	fmt.Fprintln(out, ">> Preflight checks (dry-run phase)...")
	fmt.Fprintln(out)

	errors := 0
	ok := func(msg string) { fmt.Fprintf(out, "  [ok]   %s\n", msg) }
	fail := func(msg string) {
		fmt.Fprintf(out, "  [FAIL] %s\n", msg)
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
	if userExists(domain.DefaultUser) {
		fmt.Fprintf(out, "  [info] user %s already exists — kept as-is\n", domain.DefaultUser)
	} else {
		fmt.Fprintf(out, "  [info] user %s will be created\n", domain.DefaultUser)
	}

	if commandExists("pg_dump") {
		ok("pg_dump available")
	} else {
		fmt.Fprintln(out, "  [warn] pg_dump not found in PATH (install postgresql-client if backing up PostgreSQL)")
	}
	if commandExists("psql") {
		ok("psql available (for POSTGRES_DATABASE=*)")
	} else {
		fmt.Fprintln(out, "  [info] psql not found in PATH (needed only when using POSTGRES_DATABASE=*)")
	}
	if commandExists("mysqldump") || commandExists("mariadb-dump") {
		ok("mysqldump/mariadb-dump available")
	} else {
		fmt.Fprintln(out, "  [warn] mysqldump/mariadb-dump not found in PATH (install mysql-client/mariadb-client if backing up MySQL)")
	}
	if commandExists("mysql") || commandExists("mariadb") {
		ok("mysql/mariadb client available (for MYSQL_DATABASE=*)")
	} else {
		fmt.Fprintln(out, "  [info] mysql/mariadb client not found in PATH (needed only when using MYSQL_DATABASE=*)")
	}
	if commandExists("mongodump") {
		ok("mongodump available")
	} else {
		fmt.Fprintln(out, "  [warn] mongodump not found in PATH (install mongodb-database-tools if backing up MongoDB)")
	}
	if commandExists("mongosh") || commandExists("mongo") {
		ok("mongosh/mongo available (for MONGO_DATABASE=*)")
	} else {
		fmt.Fprintln(out, "  [info] mongosh/mongo not found in PATH (needed only when using MONGO_DATABASE=*; empty MONGO_DATABASE does not require it)")
	}

	if isDirWritable("/var/log") {
		ok(fmt.Sprintf("/var/log writable (log file: %s)", domain.DefaultLogFile))
	} else {
		fail(fmt.Sprintf("/var/log writable (log file: %s)", domain.DefaultLogFile))
	}

	if _, err := os.Stat(filepath.Join(domain.DefaultInstallDir, ".env")); err == nil {
		fmt.Fprintf(out, "  [info] %s/.env exists — kept as-is\n", domain.DefaultInstallDir)
	} else {
		fmt.Fprintf(out, "  [info] %s/.env will be created from .env.example (or embedded default)\n", domain.DefaultInstallDir)
	}

	renderedService := domain.RenderUnit(domain.ServiceTemplate)
	renderedTimer := domain.RenderUnit(domain.TimerTemplate)
	if domain.HasLeftoverPlaceholder(renderedService) || domain.HasLeftoverPlaceholder(renderedTimer) {
		fail("templates render without leftover __PLACEHOLDER__ tokens")
	} else {
		ok("templates render without leftover __PLACEHOLDER__ tokens")
	}

	if commandExists("systemd-analyze") {
		if info, err := os.Stat("/run/systemd/system"); err == nil && info.IsDir() {
			if tmpDir, err := os.MkdirTemp("", "auto-backup-verify-*"); err == nil {
				svcPath := filepath.Join(tmpDir, domain.DefaultUnitName+".service")
				tmrPath := filepath.Join(tmpDir, domain.DefaultUnitName+".timer")
				_ = os.WriteFile(svcPath, []byte(renderedService), 0o644)
				_ = os.WriteFile(tmrPath, []byte(renderedTimer), 0o644)
				cmdOut, _ := exec.Command("systemd-analyze", "verify", svcPath, tmrPath).CombinedOutput()
				if msg := strings.TrimSpace(string(cmdOut)); msg != "" {
					fmt.Fprintln(out, "  [warn] systemd-analyze verify:")
					for _, line := range strings.Split(msg, "\n") {
						fmt.Fprintf(out, "         %s\n", line)
					}
				}
				_ = os.RemoveAll(tmpDir)
			}
		}
	}

	fmt.Fprintln(out)
	if errors > 0 {
		fmt.Fprintf(out, ">> Preflight result: %d failure(s).\n\n", errors)
		return fmt.Errorf("preflight FAILED — nothing was installed")
	}
	fmt.Fprintln(out, ">> Preflight result: all checks passed.")
	fmt.Fprintln(out)

	if dryRun {
		fmt.Fprintln(out, ">> Dry run passed — no changes were made.")
		fmt.Fprintln(out, "   To install for real, run: sudo ./auto-backup install")
		return nil
	}

	fmt.Fprintln(out, ">> Preflight passed — installing...")
	fmt.Fprintln(out)

	// Step 1: service user.
	fmt.Fprintln(out, ">> Creating service user (if needed)...")
	if !userExists(domain.DefaultUser) {
		cmd := exec.Command("useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", domain.DefaultUser)
		if cmdOut, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("useradd failed: %v: %s", err, strings.TrimSpace(string(cmdOut)))
		}
	} else {
		fmt.Fprintf(out, "   (user %s already exists)\n", domain.DefaultUser)
	}

	// Step 2: directories.
	fmt.Fprintln(out, ">> Creating directories...")
	if err := os.MkdirAll(domain.DefaultInstallDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s failed: %w", domain.DefaultInstallDir, err)
	}
	dumpsDir := filepath.Join(domain.DefaultInstallDir, "dumps")
	if err := os.MkdirAll(dumpsDir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s failed: %w", dumpsDir, err)
	}
	if err := os.Chmod(dumpsDir, 0o700); err != nil {
		return fmt.Errorf("chmod %s failed: %w", dumpsDir, err)
	}

	// Step 3: log file.
	fmt.Fprintln(out, ">> Creating log file with correct permissions...")
	f, err := os.OpenFile(domain.DefaultLogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", domain.DefaultLogFile, err)
	}
	_ = f.Close()
	if err := chownByUser(domain.DefaultLogFile, domain.DefaultUser); err != nil {
		return err
	}
	if err := os.Chmod(domain.DefaultLogFile, 0o640); err != nil {
		return err
	}

	// Step 4: copy binary and .env.
	fmt.Fprintln(out, ">> Installing binary and config...")
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	targetBin := filepath.Join(domain.DefaultInstallDir, "auto-backup")
	if filepath.Clean(exePath) != filepath.Clean(targetBin) {
		if err := envfile.CopyFile(exePath, targetBin, 0o755); err != nil {
			return fmt.Errorf("failed to install binary to %s: %w", targetBin, err)
		}
	} else {
		_ = os.Chmod(targetBin, 0o755)
	}

	targetEnv := filepath.Join(domain.DefaultInstallDir, ".env")
	if _, err := os.Stat(targetEnv); os.IsNotExist(err) {
		srcEnvExample := filepath.Join(filepath.Dir(exePath), ".env.example")
		if _, err := os.Stat(srcEnvExample); err == nil {
			if err := envfile.CopyFile(srcEnvExample, targetEnv, 0o600); err != nil {
				return fmt.Errorf("failed to copy .env.example: %w", err)
			}
		} else {
			if _, err := s.store.WriteAtomic(targetEnv, []byte(domain.DefaultEnvExample), 0o600, false); err != nil {
				return fmt.Errorf("failed to create .env: %w", err)
			}
		}
	} else {
		fmt.Fprintf(out, "   (existing %s kept as-is)\n", targetEnv)
	}
	_ = os.Chmod(targetEnv, 0o600)

	fmt.Fprintln(out, ">> Setting ownership...")
	// Keep install directory and binary owned by root so backup_user cannot
	// tamper with the binary or .install-manifest executed/read under sudo.
	if err := chownRoot(domain.DefaultInstallDir); err != nil {
		return err
	}
	if err := os.Chmod(domain.DefaultInstallDir, 0o755); err != nil {
		return err
	}
	if err := chownRoot(targetBin); err != nil {
		return err
	}
	if err := os.Chmod(targetBin, 0o755); err != nil {
		return err
	}
	if err := chownRecursive(dumpsDir, domain.DefaultUser); err != nil {
		return err
	}
	if err := chownByUser(targetEnv, domain.DefaultUser); err != nil {
		return err
	}
	for _, cacheFile := range []string{".env.cache", ".env.cache.bak"} {
		p := filepath.Join(domain.DefaultInstallDir, cacheFile)
		if _, err := os.Stat(p); err == nil {
			_ = chownByUser(p, domain.DefaultUser)
			_ = os.Chmod(p, 0o600)
		}
	}

	// Step 5: install manifest (root-owned, read-only for non-root).
	fmt.Fprintln(out, ">> Writing install manifest...")
	manifestPath := filepath.Join(domain.DefaultInstallDir, ".install-manifest")
	manifestContent := domain.RenderInstallManifest(
		domain.DefaultInstallDir,
		dumpsDir,
		domain.DefaultLogFile,
		domain.DefaultUser,
		domain.DefaultUnitName,
	)
	if _, err := s.store.WriteAtomic(manifestPath, []byte(manifestContent), 0o644, false); err != nil {
		return err
	}
	if err := chownRoot(manifestPath); err != nil {
		return err
	}
	if err := os.Chmod(manifestPath, 0o644); err != nil {
		return err
	}

	// Step 6: systemd units.
	fmt.Fprintln(out, ">> Installing systemd units...")
	svcPath := filepath.Join(domain.SystemdUnitDir, domain.DefaultUnitName+".service")
	tmrPath := filepath.Join(domain.SystemdUnitDir, domain.DefaultUnitName+".timer")
	if err := os.WriteFile(svcPath, []byte(renderedService), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(tmrPath, []byte(renderedTimer), 0o644); err != nil {
		return err
	}
	if cmdOut, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl daemon-reload failed: %v: %s", err, strings.TrimSpace(string(cmdOut)))
	}
	if cmdOut, err := exec.Command("systemctl", "enable", "--now", domain.DefaultUnitName+".timer").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl enable failed: %v: %s", err, strings.TrimSpace(string(cmdOut)))
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, ">> Done.")
	fmt.Fprintf(out, "   Check timer status : systemctl status %s.timer\n", domain.DefaultUnitName)
	fmt.Fprintf(out, "   Check next run time: systemctl list-timers %s.timer\n", domain.DefaultUnitName)
	fmt.Fprintf(out, "   Test run manually  : sudo -u %s %s run\n", domain.DefaultUser, targetBin)
	fmt.Fprintf(out, "   Check GSheet sync  : sudo -u %s %s sync --dry-run\n", domain.DefaultUser, targetBin)
	fmt.Fprintf(out, "   Watch logs         : tail -f %s\n", domain.DefaultLogFile)
	fmt.Fprintf(out, "   Uninstall          : sudo %s uninstall         (keep data)\n", targetBin)
	fmt.Fprintf(out, "                        sudo %s uninstall --purge (remove everything)\n", targetBin)
	return nil
}
