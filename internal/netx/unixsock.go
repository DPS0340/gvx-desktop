package netx

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	// StaleDialTimeout bounds the probe used to distinguish a live Unix socket
	// from a stale one left behind by a crashed process.
	StaleDialTimeout = 500 * time.Millisecond

	// atomicStagingMargin is the extra bytes needed beside sockPath's directory
	// for the temporary staging path "<dir>/.s<10-digit>/s".
	atomicStagingMargin = len("/.s0123456789/s")
)

// IsSocketMode reports whether m represents a Unix domain socket file.
// Go 1.23+ maps Windows IO_REPARSE_TAG_AF_UNIX directly to fs.ModeSocket,
// keeping non-socket reparse points (fs.ModeIrregular) excluded.
func IsSocketMode(m fs.FileMode) bool {
	return m&fs.ModeSocket != 0
}

// ValidateUnixSocketListenPath checks that sockPath and its atomic staging path
// ("<dir>/.s<10-digit>/s" on Unix) fit within MaxSunPathLen.
func ValidateUnixSocketListenPath(sockPath string) error {
	return ValidateUnixSocketPathMargin(sockPath, atomicStagingMargin)
}

// RemoveStaleUnixSocket removes sockPath only if Lstat confirms it is a socket
// file and dialing it fails with connection refused. Live sockets, symlinks,
// directories, and regular files are left untouched.
func RemoveStaleUnixSocket(sockPath string) error {
	fi, err := os.Lstat(sockPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !IsSocketMode(fi.Mode()) {
		return fmt.Errorf("%s already exists and is not a socket", sockPath)
	}
	c, derr := net.DialTimeout("unix", sockPath, StaleDialTimeout)
	if derr == nil {
		_ = c.Close()
		return fmt.Errorf("another process is already listening on %s", sockPath)
	}
	if !IsConnRefused(derr) {
		return fmt.Errorf("cannot check existing socket %s: %w", sockPath, derr)
	}
	if err := os.Remove(sockPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveSocketIfSocket removes sockPath only when Lstat confirms it is a socket.
func RemoveSocketIfSocket(sockPath string) {
	if sockPath == "" {
		return
	}
	if fi, err := os.Lstat(sockPath); err == nil && IsSocketMode(fi.Mode()) {
		_ = os.Remove(sockPath)
	}
}

// ListenUnixSocket safely binds a Unix domain socket at sockPath with mode perm
// (typically 0600). Existing paths are replaced only if Lstat confirms they are
// stale sockets (dial fails with connection refused).
func ListenUnixSocket(sockPath string, perm fs.FileMode) (net.Listener, error) {
	if err := ValidateUnixSocketListenPath(sockPath); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, err
	}
	var staleInfo fs.FileInfo
	if fi, err := os.Lstat(sockPath); err == nil {
		if !IsSocketMode(fi.Mode()) {
			return nil, fmt.Errorf("%s already exists and is not a socket", sockPath)
		}
		c, derr := net.DialTimeout("unix", sockPath, StaleDialTimeout)
		if derr == nil {
			_ = c.Close()
			return nil, fmt.Errorf("another process is already listening on %s", sockPath)
		}
		if !IsConnRefused(derr) {
			return nil, fmt.Errorf("cannot check existing socket %s: %w", sockPath, derr)
		}
		staleInfo = fi
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return bindUnixSocket(sockPath, perm, staleInfo)
}
