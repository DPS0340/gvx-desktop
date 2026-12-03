//go:build windows

package engine

import (
	"fmt"
	"net"

	"github.com/ironpark/gvx-desktop/internal/netx"
)

const defaultWindowsBuilderPort = 23760

// defaultBuilderEndpoint returns the loopback TCP endpoint advertised to
// docker buildx on Windows (buildx's remote driver uses url.Parse and cannot
// dial Windows drive-letter unix:// paths).
func defaultBuilderEndpoint(dir string) string {
	if dir == "" {
		return ""
	}
	return fmt.Sprintf("tcp://127.0.0.1:%d", defaultWindowsBuilderPort)
}

// listenBuilderFront binds a loopback TCP listener for docker buildx on
// Windows, trying the preferred port first and falling back to an ephemeral
// port when occupied.
func listenBuilderFront(_ string) (ln net.Listener, endpoint, sockFile string, err error) {
	ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", defaultWindowsBuilderPort))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, "", "", err
		}
	}
	return ln, "tcp://" + ln.Addr().String(), "", nil
}

func listenBuilderUnix(sockPath string) (net.Listener, error) {
	return netx.ListenUnixSocket(sockPath, 0o600)
}

func removeStaleBuilderSocket(sockPath string) error {
	return netx.RemoveStaleUnixSocket(sockPath)
}
