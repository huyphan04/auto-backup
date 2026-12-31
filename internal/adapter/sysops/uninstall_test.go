package sysops

import "testing"

func TestValidateInstallDir(t *testing.T) {
	valid := []string{"/opt/auto-backup", "/opt/my-backup/"}
	for _, v := range valid {
		if err := ValidateInstallDir(v); err != nil {
			t.Errorf("ValidateInstallDir(%q) unexpected error: %v", v, err)
		}
	}

	invalid := []string{"", "/", "/etc", "/opt", "/opt/", "/opt/a/b", "/opt/..", "/opt/../etc", "opt/auto-backup"}
	for _, v := range invalid {
		if err := ValidateInstallDir(v); err == nil {
			t.Errorf("ValidateInstallDir(%q) expected error, got nil", v)
		}
	}
}

func TestValidateLogFile(t *testing.T) {
	valid := []string{"", "/var/log/auto-backup.log", "/var/log/backup/run.log"}
	for _, v := range valid {
		if err := ValidateLogFile(v); err != nil {
			t.Errorf("ValidateLogFile(%q) unexpected error: %v", v, err)
		}
	}

	invalid := []string{"/var/log", "/var/log/", "/etc/shadow", "/var/log/../../etc/shadow", "var/log/a.log"}
	for _, v := range invalid {
		if err := ValidateLogFile(v); err == nil {
			t.Errorf("ValidateLogFile(%q) expected error, got nil", v)
		}
	}
}

func TestValidateUnitName(t *testing.T) {
	if err := ValidateUnitName("auto-backup.service", ".service"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if err := ValidateUnitName("auto-backup.timer", ".timer"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}

	invalid := []string{"", "../etc/passwd.service", "/etc/systemd/system/a.service", "auto-backup.timer", "bad unit.service"}
	for _, v := range invalid {
		if err := ValidateUnitName(v, ".service"); err == nil {
			t.Errorf("ValidateUnitName(%q, .service) expected error, got nil", v)
		}
	}
}

func TestValidateServiceUser(t *testing.T) {
	for _, v := range []string{"", "backup_user", "_backup-1"} {
		if err := ValidateServiceUser(v); err != nil {
			t.Errorf("ValidateServiceUser(%q) unexpected error: %v", v, err)
		}
	}
	for _, v := range []string{"root", "-f", "--force", "user name", "bad;cmd"} {
		if err := ValidateServiceUser(v); err == nil {
			t.Errorf("ValidateServiceUser(%q) expected error, got nil", v)
		}
	}
}
