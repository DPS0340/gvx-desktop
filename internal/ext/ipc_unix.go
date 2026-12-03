//go:build !windows

package ext

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/ironpark/gvx-desktop/internal/netx"
)

func listenPrivateUnixSocket(sockPath string) (net.Listener, error) {
	if err := netx.ValidateUnixSocketListenPath(sockPath); err != nil {
		return nil, err
	}
	if err := ensurePrivateSocketDir(filepath.Dir(sockPath)); err != nil {
		return nil, err
	}
	return netx.ListenUnixSocket(sockPath, 0o600)
}

func removeSocketIfSocket(sockPath string) {
	netx.RemoveSocketIfSocket(sockPath)
}

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalTerminate(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
}

func signalForceKill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

func isFileExecutable(info os.FileInfo) bool {
	return info != nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func randomHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
