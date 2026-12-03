//go:build windows

package netx

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"syscall"
)

const wsaeconnrefused = syscall.Errno(10061)

// IsSocketMode reports whether m represents a Unix domain socket on Windows
// (NTFS AF_UNIX sockets report fs.ModeIrregular via os.Lstat).
func IsSocketMode(m fs.FileMode) bool {
	return !m.IsDir() && m&fs.ModeSymlink == 0 && m&(fs.ModeSocket|fs.ModeIrregular) != 0
}

// IsConnRefused reports whether err is WSAECONNREFUSED.
func IsConnRefused(err error) bool {
	return errors.Is(err, wsaeconnrefused)
}

// ValidateUnixSocketListenPath is a no-op on Windows where atomic staging
// renames are not used.
func ValidateUnixSocketListenPath(_ string) error { return nil }

func bindUnixSocket(sockPath string, _ fs.FileMode, stale bool) (net.Listener, error) {
	if stale {
		if err := os.Remove(sockPath); err != nil {
			return nil, err
		}
	}
	return net.Listen("unix", sockPath)
}
