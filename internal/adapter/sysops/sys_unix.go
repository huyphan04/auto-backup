//go:build !windows

package sysops

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func isRoot() bool {
	return os.Geteuid() == 0
}

func isRootOwnedSecureFile(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if info.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return st.Uid == 0
}

func chownRoot(path string) error {
	out, err := exec.Command("chown", "0:0", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("chown 0:0 %s failed: %v: %s", path, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func isDirWritable(path string) bool {
	tmp, err := os.CreateTemp(path, ".perm-check-*")
	if err != nil {
		return false
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)
	return true
}

func chownByUser(path, user string) error {
	out, err := exec.Command("chown", user+":"+user, path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("chown %s failed: %v: %s", path, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func chownRecursive(path, user string) error {
	out, err := exec.Command("chown", "-R", user+":"+user, path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("chown -R %s failed: %v: %s", path, err, strings.TrimSpace(string(out)))
	}
	return nil
}
