//go:build !windows

package netx

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// IsSocketMode reports whether m represents a Unix domain socket file.
func IsSocketMode(m fs.FileMode) bool {
	return m&fs.ModeSocket != 0
}

// IsConnRefused reports whether err is ECONNREFUSED.
func IsConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}

// ValidateUnixSocketListenPath checks that both sockPath and its atomic staging
// path (<dir>/.s<rand>/s) fit within MaxSunPathLen (103 bytes on macOS).
func ValidateUnixSocketListenPath(sockPath string) error {
	if len(sockPath) > MaxSunPathLen {
		return fmt.Errorf("unix socket path %q exceeds %d-byte sun_path limit", sockPath, MaxSunPathLen)
	}
	dir := filepath.Dir(sockPath)
	if len(dir)+atomicStagingMargin > MaxSunPathLen {
		return fmt.Errorf("unix socket staging directory %q exceeds %d-byte sun_path limit", dir, MaxSunPathLen)
	}
	return nil
}

// bindUnixSocket creates a Unix socket inside a fresh 0700 directory beside
// path, sets it to perm, and atomically renames it onto path so the socket is
// never visible with wider permissions.
func bindUnixSocket(sockPath string, perm fs.FileMode, _ bool) (net.Listener, error) {
	tmpDir, err := os.MkdirTemp(filepath.Dir(sockPath), ".s*")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	tmpSock := filepath.Join(tmpDir, "s")
	ln, err := net.Listen("unix", tmpSock)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(tmpSock, perm); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if err := os.Rename(tmpSock, sockPath); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	_ = os.Remove(tmpDir)
	return ln, nil
}
