//go:build darwin

package ui

import (
	"os"
	"path/filepath"
)

func rewriteDarwinBundleLoginItem(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if appBundleForExecutable(exe) == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return rewriteBundleLaunchAgent(home, exe, args...)
}
