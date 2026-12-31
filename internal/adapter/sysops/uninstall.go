package sysops

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"auto-backup/internal/domain"
)

var (
	validUnitNameRe    = regexp.MustCompile(`^[A-Za-z0-9@._-]+$`)
	validServiceUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

func ValidateInstallDir(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return fmt.Errorf("invalid install dir %q: must be an absolute path under /opt", dir)
	}
	clean := path.Clean(trimmed)
	if path.Dir(clean) != "/opt" {
		return fmt.Errorf("invalid install dir %q: must be a direct child of /opt", dir)
	}
	base := path.Base(clean)
	if base == "" || base == "." || base == ".." || base == "/" {
		return fmt.Errorf("invalid install dir %q", dir)
	}
	return nil
}

func ValidateLogFile(logPath string) error {
	trimmed := strings.TrimSpace(logPath)
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(trimmed, "/") {
		return fmt.Errorf("invalid log file %q: must be an absolute path under /var/log", logPath)
	}
	clean := path.Clean(trimmed)
	if !strings.HasPrefix(clean, "/var/log/") || clean == "/var/log" {
		return fmt.Errorf("invalid log file %q: must be inside /var/log", logPath)
	}
	return nil
}

func ValidateUnitName(unit, expectedSuffix string) error {
	trimmed := strings.TrimSpace(unit)
	if trimmed == "" || strings.ContainsAny(trimmed, `/\`) || strings.Contains(trimmed, "..") {
		return fmt.Errorf("invalid systemd unit name %q", unit)
	}
	if !strings.HasSuffix(trimmed, expectedSuffix) || !validUnitNameRe.MatchString(trimmed) {
		return fmt.Errorf("invalid systemd unit name %q (expected *%s)", unit, expectedSuffix)
	}
	return nil
}

func ValidateServiceUser(user string) error {
	trimmed := strings.TrimSpace(user)
	if trimmed == "" {
		return nil
	}
	if trimmed == "root" || !validServiceUserRe.MatchString(trimmed) {
		return fmt.Errorf("invalid service user %q", user)
	}
	return nil
}

func (s *SystemdInstaller) discoverInstallations(out io.Writer) []domain.Installation {
	var found []domain.Installation

	// 1. Discover via /opt/*/.install-manifest (only trust root-owned, non-world-writable manifests).
	matches, _ := filepath.Glob("/opt/*/.install-manifest")
	for _, manifest := range matches {
		if !isRootOwnedSecureFile(manifest) {
			fmt.Fprintf(out, ">> WARNING: skipping untrusted manifest %s (must be root-owned regular file without group/other write)\n", manifest)
			continue
		}
		m, err := s.store.Read(manifest)
		if err != nil {
			continue
		}
		dir := strings.TrimSpace(m.Get("INSTALL_DIR"))
		svc := strings.TrimSpace(m.Get("UNIT_SERVICE"))
		if dir == "" || svc == "" {
			continue
		}
		tmr := strings.TrimSpace(m.Get("UNIT_TIMER"))
		if tmr == "" {
			tmr = strings.TrimSuffix(svc, ".service") + ".timer"
		}
		logFile := strings.TrimSpace(m.Get("LOG_FILE"))
		svcUser := strings.TrimSpace(m.Get("SERVICE_USER"))
		if err := ValidateInstallDir(dir); err != nil {
			fmt.Fprintf(out, ">> WARNING: skipping manifest %s: %v\n", manifest, err)
			continue
		}
		if err := ValidateUnitName(svc, ".service"); err != nil {
			fmt.Fprintf(out, ">> WARNING: skipping manifest %s: %v\n", manifest, err)
			continue
		}
		if err := ValidateUnitName(tmr, ".timer"); err != nil {
			fmt.Fprintf(out, ">> WARNING: skipping manifest %s: %v\n", manifest, err)
			continue
		}
		if err := ValidateLogFile(logFile); err != nil {
			fmt.Fprintf(out, ">> WARNING: ignoring unsafe LOG_FILE in %s: %v\n", manifest, err)
			logFile = ""
		}
		if err := ValidateServiceUser(svcUser); err != nil {
			fmt.Fprintf(out, ">> WARNING: ignoring unsafe SERVICE_USER in %s: %v\n", manifest, err)
			svcUser = ""
		}
		found = append(found, domain.Installation{
			InstallDir:  path.Clean(dir),
			LogFile:     logFile,
			ServiceUser: svcUser,
			UnitService: svc,
			UnitTimer:   tmr,
		})
	}
	if len(found) > 0 {
		return found
	}

	// 2. Fallback: scan /etc/systemd/system/*.service.
	fmt.Fprintf(out, ">> No .install-manifest found — scanning %s for backup units...\n", domain.SystemdUnitDir)
	unitMatches, _ := filepath.Glob(filepath.Join(domain.SystemdUnitDir, "*.service"))
	for _, unitPath := range unitMatches {
		contentBytes, err := os.ReadFile(unitPath)
		if err != nil {
			continue
		}
		var execStart, svcUser string
		for _, line := range strings.Split(string(contentBytes), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "ExecStart=") && execStart == "" {
				execStart = strings.TrimSpace(strings.TrimPrefix(trimmed, "ExecStart="))
			} else if strings.HasPrefix(trimmed, "User=") && svcUser == "" {
				svcUser = strings.TrimSpace(strings.TrimPrefix(trimmed, "User="))
			}
		}

		var dir string
		switch {
		case strings.HasSuffix(execStart, "/auto-backup run --scheduled"):
			dir = strings.TrimSuffix(execStart, "/auto-backup run --scheduled")
		case strings.HasSuffix(execStart, "/auto-backup run"):
			dir = strings.TrimSuffix(execStart, "/auto-backup run")
		case strings.HasSuffix(execStart, "/scripts/run_backup.sh"):
			dir = strings.TrimSuffix(execStart, "/scripts/run_backup.sh")
		default:
			continue
		}

		unitService := filepath.Base(unitPath)
		if err := ValidateInstallDir(dir); err != nil {
			continue
		}
		if err := ValidateUnitName(unitService, ".service"); err != nil {
			continue
		}
		var logFile string
		// Never read LOG_FILE from remote-synced .env.cache for root deletion; only check local .env.
		if m, err := s.store.Read(filepath.Join(dir, ".env")); err == nil {
			if v := strings.TrimSpace(m.Get("LOG_FILE")); v != "" && ValidateLogFile(v) == nil {
				logFile = path.Clean(v)
			}
		}
		if logFile == "" {
			guess := fmt.Sprintf("/var/log/%s.log", filepath.Base(dir))
			if ValidateLogFile(guess) == nil {
				if _, err := os.Stat(guess); err == nil {
					logFile = guess
				}
			}
		}
		if err := ValidateServiceUser(svcUser); err != nil {
			svcUser = ""
		}

		found = append(found, domain.Installation{
			InstallDir:  dir,
			LogFile:     logFile,
			ServiceUser: svcUser,
			UnitService: unitService,
			UnitTimer:   strings.TrimSuffix(unitService, ".service") + ".timer",
		})
	}
	return found
}

func dirStats(dir string) (size int64, dumpCount int) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	dumpsDir := filepath.Join(dir, "dumps")
	entries, err := os.ReadDir(dumpsDir)
	if err == nil {
		for _, e := range entries {
			if !e.IsDir() && domain.HasBackupExtension(e.Name()) {
				dumpCount++
			}
		}
	}
	return
}

func (s *SystemdInstaller) Uninstall(purge, assumeYes bool, in io.Reader, out io.Writer) error {
	if !isRoot() {
		return fmt.Errorf("please run this command as root (sudo auto-backup uninstall)")
	}

	installations := s.discoverInstallations(out)
	if len(installations) == 0 {
		fmt.Fprintln(out, ">> Nothing to uninstall: no manifest and no backup units found.")
		return nil
	}

	if purge && !assumeYes {
		fmt.Fprintln(out, ">> Purge mode — the following installations will be removed (INCLUDING data):")
		for _, inst := range installations {
			size, dumpCount := dirStats(inst.InstallDir)
			logLabel := inst.LogFile
			if logLabel == "" {
				logLabel = "<unknown>"
			}
			userLabel := inst.ServiceUser
			if userLabel == "" {
				userLabel = "<unknown>"
			}
			fmt.Fprintf(out, "   - %s  (%s, %d dump file(s))\n", inst.InstallDir, domain.HumanSize(size), dumpCount)
			fmt.Fprintf(out, "     unit : %s / %s\n", inst.UnitService, inst.UnitTimer)
			fmt.Fprintf(out, "     log  : %s\n", logLabel)
			fmt.Fprintf(out, "     user : %s\n", userLabel)
		}
		fmt.Fprintln(out)
		fmt.Fprint(out, "Type 'yes' to continue: ")
		reader := bufio.NewReader(in)
		answer, _ := reader.ReadString('\n')
		if strings.TrimSpace(answer) != "yes" {
			fmt.Fprintln(out, ">> Aborted.")
			return nil
		}
	}

	usersSeen := make(map[string]bool)
	var usersToDelete []string

	for _, inst := range installations {
		fmt.Fprintf(out, "\n>> Installation: %s (unit %s)\n", inst.InstallDir, inst.UnitService)

		cmdOut, _ := exec.Command("systemctl", "list-unit-files", inst.UnitTimer, "--no-legend").Output()
		if strings.TrimSpace(string(cmdOut)) != "" {
			fmt.Fprintf(out, ">> Disabling timer %s...\n", inst.UnitTimer)
			if err := exec.Command("systemctl", "disable", "--now", inst.UnitTimer).Run(); err != nil {
				fmt.Fprintln(out, "   (timer was not active)")
			}
		} else {
			fmt.Fprintf(out, "   (timer %s not installed — skipping)\n", inst.UnitTimer)
		}

		fmt.Fprintln(out, ">> Removing systemd unit files...")
		if ValidateUnitName(inst.UnitService, ".service") == nil {
			_ = os.Remove(filepath.Join(domain.SystemdUnitDir, inst.UnitService))
		}
		if ValidateUnitName(inst.UnitTimer, ".timer") == nil {
			_ = os.Remove(filepath.Join(domain.SystemdUnitDir, inst.UnitTimer))
		}

		if purge {
			if err := ValidateInstallDir(inst.InstallDir); err != nil {
				fmt.Fprintf(out, "   WARNING: refusing to remove unsafe install directory %q: %v\n", inst.InstallDir, err)
			} else if linfo, err := os.Lstat(inst.InstallDir); err == nil && linfo.IsDir() && linfo.Mode()&os.ModeSymlink == 0 {
				fmt.Fprintf(out, ">> Removing install directory %s...\n", inst.InstallDir)
				if err := os.RemoveAll(inst.InstallDir); err != nil {
					fmt.Fprintf(out, "   WARNING: failed to remove %s: %v\n", inst.InstallDir, err)
				}
			} else {
				fmt.Fprintf(out, "   (install directory %s already gone or not a real directory)\n", inst.InstallDir)
			}
			if inst.LogFile != "" {
				if err := ValidateLogFile(inst.LogFile); err != nil {
					fmt.Fprintf(out, "   WARNING: refusing to remove unsafe log file %q: %v\n", inst.LogFile, err)
				} else if linfo, err := os.Lstat(inst.LogFile); err == nil && linfo.Mode().IsRegular() {
					fmt.Fprintf(out, ">> Removing log file %s...\n", inst.LogFile)
					_ = os.Remove(inst.LogFile)
				}
			}
			if inst.ServiceUser != "" && ValidateServiceUser(inst.ServiceUser) == nil && !usersSeen[inst.ServiceUser] {
				usersSeen[inst.ServiceUser] = true
				usersToDelete = append(usersToDelete, inst.ServiceUser)
			}
		}
	}

	_ = exec.Command("systemctl", "daemon-reload").Run()

	for _, u := range usersToDelete {
		if userExists(u) {
			fmt.Fprintf(out, ">> Removing service user %s...\n", u)
			if err := exec.Command("userdel", u).Run(); err != nil {
				fmt.Fprintf(out, "   WARNING: userdel %s failed (user may still be in use) — remove manually with: userdel %s\n", u, u)
			}
		}
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, ">> Done.")
	fmt.Fprintln(out, "   Verify: systemctl list-unit-files '*backup*'   (backup units should be gone)")
	return nil
}
