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

	"golang.org/x/sys/unix"
)

// IsConnRefused reports whether err is ECONNREFUSED.
func IsConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}

// ValidateUnixSocketPathMargin checks that both sockPath and a staging path
// requiring stagingMargin extra bytes beside sockPath's directory fit within
// MaxSunPathLen.
func ValidateUnixSocketPathMargin(sockPath string, stagingMargin int) error {
	if len(sockPath) > MaxSunPathLen {
		return fmt.Errorf("unix socket path %q exceeds %d-byte sun_path limit", sockPath, MaxSunPathLen)
	}
	if stagingMargin > 0 {
		dir := filepath.Dir(sockPath)
		if len(dir)+stagingMargin > MaxSunPathLen {
			return fmt.Errorf("unix socket staging directory %q exceeds %d-byte sun_path limit", dir, MaxSunPathLen)
		}
	}
	return nil
}

func shutdownConn(c net.Conn) {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return
	}
	_ = rc.Control(func(fd uintptr) {
		_ = unix.Shutdown(int(fd), unix.SHUT_RDWR)
	})
}

// bindUnixSocket creates a Unix socket inside a fresh 0700 directory beside
// sockPath, sets it to perm, and publishes it at sockPath so the socket is
// never visible with wider permissions. When staleInfo is nil, POSIX link(2)
// enforces atomic no-replace publication so a concurrent listener cannot be
// clobbered; when replacing a verified stale socket, identity is re-checked
// immediately before rename.
func bindUnixSocket(sockPath string, perm fs.FileMode, staleInfo fs.FileInfo) (net.Listener, error) {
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

	publishExclusive := func() error {
		if err := os.Link(tmpSock, sockPath); err != nil {
			return err
		}
		_ = os.Remove(tmpSock)
		return nil
	}

	if staleInfo == nil {
		if err := publishExclusive(); err != nil {
			_ = ln.Close()
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
	} else {
		cur, lerr := os.Lstat(sockPath)
		switch {
		case errors.Is(lerr, fs.ErrNotExist):
			if err := publishExclusive(); err != nil {
				_ = ln.Close()
				_ = os.RemoveAll(tmpDir)
				return nil, err
			}
		case lerr != nil:
			_ = ln.Close()
			_ = os.RemoveAll(tmpDir)
			return nil, lerr
		case !os.SameFile(staleInfo, cur):
			_ = ln.Close()
			_ = os.RemoveAll(tmpDir)
			return nil, fmt.Errorf("%s changed while replacing stale socket", sockPath)
		default:
			if err := os.Rename(tmpSock, sockPath); err != nil {
				_ = ln.Close()
				_ = os.RemoveAll(tmpDir)
				return nil, err
			}
		}
	}
	_ = os.Remove(tmpDir)
	return ln, nil
}
