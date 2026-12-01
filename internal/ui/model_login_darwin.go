//go:build darwin

package ui

import "os"

// setDarwinBundleLoginItem writes the macOS LaunchAgent plist directly for an
// enclosing .app bundle so launchd launches it via `/usr/bin/open` in a single
// atomic write rather than writing a direct-exec plist via ggui first. It
// reports handled=false when the current binary is not inside a .app bundle.
func setDarwinBundleLoginItem(args ...string) (bool, error) {
	exe, err := loginExecutableFunc()
	if err != nil {
		return false, err
	}
	if appBundleForExecutable(exe) == "" {
		return false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true, err
	}
	return true, writeBundleLaunchAgent(home, loginAppIDFunc(), exe, args...)
}
