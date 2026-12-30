package sysops

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"auto-backup/internal/domain"
)

func (s *SystemdInstaller) discoverInstallations(out io.Writer) []domain.Installation {
	var found []domain.Installation

	// 1. Discover via /opt/*/.install-manifest.
	matches, _ := filepath.Glob("/opt/*/.install-manifest")
	for _, manifest := range matches {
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
		found = append(found, domain.Installation{
			InstallDir:  dir,
			LogFile:     strings.TrimSpace(m.Get("LOG_FILE")),
			ServiceUser: strings.TrimSpace(m.Get("SERVICE_USER")),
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
		case strings.HasSuffix(execStart, "/auto-backup run"):
			dir = strings.TrimSuffix(execStart, "/auto-backup run")
		case strings.HasSuffix(execStart, "/scripts/run_backup.sh"):
			dir = strings.TrimSuffix(execStart, "/scripts/run_backup.sh")
		default:
			continue
		}

		unitService := filepath.Base(unitPath)
		var logFile string
		for _, ef := range []string{filepath.Join(dir, ".env.cache"), filepath.Join(dir, ".env")} {
			if m, err := s.store.Read(ef); err == nil {
				if v := strings.TrimSpace(m.Get("LOG_FILE")); v != "" {
					logFile = v
					break
				}
			}
		}
		if logFile == "" {
			guess := fmt.Sprintf("/var/log/%s.log", filepath.Base(dir))
			if _, err := os.Stat(guess); err == nil {
				logFile = guess
			}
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
		_ = os.Remove(filepath.Join(domain.SystemdUnitDir, inst.UnitService))
		_ = os.Remove(filepath.Join(domain.SystemdUnitDir, inst.UnitTimer))

		if purge {
			if info, err := os.Stat(inst.InstallDir); err == nil && info.IsDir() {
				fmt.Fprintf(out, ">> Removing install directory %s...\n", inst.InstallDir)
				if err := os.RemoveAll(inst.InstallDir); err != nil {
					fmt.Fprintf(out, "   WARNING: failed to remove %s: %v\n", inst.InstallDir, err)
				}
			} else {
				fmt.Fprintf(out, "   (install directory %s already gone)\n", inst.InstallDir)
			}
			if inst.LogFile != "" {
				if _, err := os.Stat(inst.LogFile); err == nil {
					fmt.Fprintf(out, ">> Removing log file %s...\n", inst.LogFile)
					_ = os.Remove(inst.LogFile)
				}
			}
			if inst.ServiceUser != "" && !usersSeen[inst.ServiceUser] {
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
