//go:build windows

package netx

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"syscall"
)

const wsaeconnrefused = syscall.Errno(10061)

// IsConnRefused reports whether err is WSAECONNREFUSED.
func IsConnRefused(err error) bool {
	return errors.Is(err, wsaeconnrefused)
}

// ValidateUnixSocketPathMargin checks sockPath against Windows's 107-byte
// sockaddr_un.sun_path limit (atomic staging directories are not used on Windows).
func ValidateUnixSocketPathMargin(sockPath string, _ int) error {
	if len(sockPath) > MaxSunPathLen {
		return fmt.Errorf("unix socket path %q exceeds %d-byte sun_path limit", sockPath, MaxSunPathLen)
	}
	return nil
}

func shutdownConn(_ net.Conn) {}

func bindUnixSocket(sockPath string, _ fs.FileMode, staleInfo fs.FileInfo) (net.Listener, error) {
	if staleInfo != nil {
		if cur, err := os.Lstat(sockPath); err == nil {
			if !os.SameFile(staleInfo, cur) {
				return nil, fmt.Errorf("%s changed while replacing stale socket", sockPath)
			}
			if err := os.Remove(sockPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
	}
	return net.Listen("unix", sockPath)
}
