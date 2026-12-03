//go:build !darwin && !linux

package netx

import "net"

// WaitPeerClose waits for done on platforms without kqueue/epoll peer-close
// detection.
func WaitPeerClose(_ net.Conn, done <-chan struct{}) bool {
	<-done
	return false
}
