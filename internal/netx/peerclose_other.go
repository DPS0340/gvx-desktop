//go:build !darwin && !linux

package netx

import "net"

// WaitPeerClose waits for done or local close of a tracked connection on
// platforms without kqueue/epoll peer-close detection.
func WaitPeerClose(c net.Conn, done <-chan struct{}) bool {
	return waitDoneOrClosed(c, done)
}
