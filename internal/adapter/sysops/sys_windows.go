//go:build windows

package sysops

import (
	"fmt"
	"os"
)

func isRoot() bool {
	return false
}

func isRootOwnedSecureFile(path string) bool {
	return false
}

func chownRoot(path string) error {
	return fmt.Errorf("chown is only supported on Linux")
}

func isDirWritable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func chownByUser(path, user string) error {
	return fmt.Errorf("chown is only supported on Linux")
}

func chownRecursive(path, user string) error {
	return fmt.Errorf("chown is only supported on Linux")
}
