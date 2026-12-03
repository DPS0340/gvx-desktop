//go:build !windows

package engine

import (
	"net"
	"path/filepath"

	"github.com/ironpark/gvx-desktop/internal/netx"
)

func defaultBuilderEndpoint(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "buildkit.sock")
}

func listenBuilderFront(dir string) (ln net.Listener, endpoint, sockFile string, err error) {
	sockPath := filepath.Join(dir, "buildkit.sock")
	ln, err = listenBuilderUnix(sockPath)
	if err != nil {
		return nil, "", "", err
	}
	return ln, sockPath, sockPath, nil
}

func listenBuilderUnix(sockPath string) (net.Listener, error) {
	return netx.ListenUnixSocket(sockPath, 0o600)
}

func removeStaleBuilderSocket(sockPath string) error {
	return netx.RemoveStaleUnixSocket(sockPath)
}
