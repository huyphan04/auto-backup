package main

import (
	"bufio"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const systemdUnitDir = "/etc/systemd/system"

type installation struct {
	installDir  string
	logFile     string
	serviceUser string
	unitService string
	unitTimer   string
}

func discoverInstallations() []installation {
	var found []installation

	// 1. Discover via /opt/*/.install-manifest.
	matches, _ := filepath.Glob("/opt/*/.install-manifest")
	for _, manifest := range matches {
		m, err := parseEnvFile(manifest)
		if err != nil {
			continue
		}
		dir := strings.TrimSpace(m["INSTALL_DIR"])
		svc := strings.TrimSpace(m["UNIT_SERVICE"])
		if dir == "" || svc == "" {
			continue
		}
		tmr := strings.TrimSpace(m["UNIT_TIMER"])
		if tmr == "" {
			tmr = strings.TrimSuffix(svc, ".service") + ".timer"
		}
		found = append(found, installation{
			installDir:  dir,
			logFile:     strings.TrimSpace(m["LOG_FILE"]),
			serviceUser: strings.TrimSpace(m["SERVICE_USER"]),
			unitService: svc,
			unitTimer:   tmr,
		})
	}
	if len(found) > 0 {
		return found
	}

	// 2. Fallback: scan /etc/systemd/system/*.service.
	fmt.Printf(">> No .install-manifest found — scanning %s for backup units...\n", systemdUnitDir)
	unitMatches, _ := filepath.Glob(filepath.Join(systemdUnitDir, "*.service"))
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
			if m, err := parseEnvFile(ef); err == nil {
				if v := strings.TrimSpace(m["LOG_FILE"]); v != "" {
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

		found = append(found, installation{
			installDir:  dir,
			logFile:     logFile,
			serviceUser: svcUser,
			unitService: unitService,
			unitTimer:   strings.TrimSuffix(unitService, ".service") + ".timer",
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
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql.gz") {
				dumpCount++
			}
		}
	}
	return
}

func runUninstall(purge, assumeYes bool) error {
	if !isRoot() {
		return fmt.Errorf("please run this command as root (sudo auto-backup uninstall)")
	}

	installations := discoverInstallations()
	if len(installations) == 0 {
		fmt.Println(">> Nothing to uninstall: no manifest and no backup units found.")
		return nil
	}

	if purge && !assumeYes {
		fmt.Println(">> Purge mode — the following installations will be removed (INCLUDING data):")
		for _, inst := range installations {
			size, dumpCount := dirStats(inst.installDir)
			logLabel := inst.logFile
			if logLabel == "" {
				logLabel = "<unknown>"
			}
			userLabel := inst.serviceUser
			if userLabel == "" {
				userLabel = "<unknown>"
			}
			fmt.Printf("   - %s  (%s, %d dump file(s))\n", inst.installDir, humanSize(size), dumpCount)
			fmt.Printf("     unit : %s / %s\n", inst.unitService, inst.unitTimer)
			fmt.Printf("     log  : %s\n", logLabel)
			fmt.Printf("     user : %s\n", userLabel)
		}
		fmt.Println()
		fmt.Print("Type 'yes' to continue: ")
		reader := bufio.NewReader(os.Stdin)
		answer, _ := reader.ReadString('\n')
		if strings.TrimSpace(answer) != "yes" {
			fmt.Println(">> Aborted.")
			return nil
		}
	}

	usersSeen := make(map[string]bool)
	var usersToDelete []string

	for _, inst := range installations {
		fmt.Printf("\n>> Installation: %s (unit %s)\n", inst.installDir, inst.unitService)

		out, _ := exec.Command("systemctl", "list-unit-files", inst.unitTimer, "--no-legend").Output()
		if strings.TrimSpace(string(out)) != "" {
			fmt.Printf(">> Disabling timer %s...\n", inst.unitTimer)
			if err := exec.Command("systemctl", "disable", "--now", inst.unitTimer).Run(); err != nil {
				fmt.Println("   (timer was not active)")
			}
		} else {
			fmt.Printf("   (timer %s not installed — skipping)\n", inst.unitTimer)
		}

		fmt.Println(">> Removing systemd unit files...")
		_ = os.Remove(filepath.Join(systemdUnitDir, inst.unitService))
		_ = os.Remove(filepath.Join(systemdUnitDir, inst.unitTimer))

		if purge {
			if info, err := os.Stat(inst.installDir); err == nil && info.IsDir() {
				fmt.Printf(">> Removing install directory %s...\n", inst.installDir)
				if err := os.RemoveAll(inst.installDir); err != nil {
					fmt.Printf("   WARNING: failed to remove %s: %v\n", inst.installDir, err)
				}
			} else {
				fmt.Printf("   (install directory %s already gone)\n", inst.installDir)
			}
			if inst.logFile != "" {
				if _, err := os.Stat(inst.logFile); err == nil {
					fmt.Printf(">> Removing log file %s...\n", inst.logFile)
					_ = os.Remove(inst.logFile)
				}
			}
			if inst.serviceUser != "" && !usersSeen[inst.serviceUser] {
				usersSeen[inst.serviceUser] = true
				usersToDelete = append(usersToDelete, inst.serviceUser)
			}
		}
	}

	_ = exec.Command("systemctl", "daemon-reload").Run()

	for _, u := range usersToDelete {
		if userExists(u) {
			fmt.Printf(">> Removing service user %s...\n", u)
			if err := exec.Command("userdel", u).Run(); err != nil {
				fmt.Printf("   WARNING: userdel %s failed (user may still be in use) — remove manually with: userdel %s\n", u, u)
			}
		}
	}

	fmt.Println()
	fmt.Println(">> Done.")
	fmt.Println("   Verify: systemctl list-unit-files '*backup*'   (backup units should be gone)")
	return nil
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	var purge, assumeYes bool
	fs.BoolVar(&purge, "purge", false, "Also remove install dir, dumps, .env, log file, and service user")
	fs.BoolVar(&assumeYes, "yes", false, "Skip confirmation prompt")
	fs.BoolVar(&assumeYes, "y", false, "Alias for --yes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runUninstall(purge, assumeYes)
}
