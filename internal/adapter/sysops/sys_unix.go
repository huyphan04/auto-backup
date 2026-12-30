//go:build !windows

package sysops

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func isRoot() bool {
	return os.Geteuid() == 0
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
