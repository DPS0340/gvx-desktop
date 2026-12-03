//go:build linux

package netx

import (
	"encoding/binary"
	"net"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

func dupSocketCloexec(c net.Conn) (int, bool) {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return -1, false
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return -1, false
	}
	dupFD := -1
	var dupErr error
	if err := rc.Control(func(fd uintptr) {
		dupFD, dupErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil || dupErr != nil || dupFD < 0 {
		return -1, false
	}
	return dupFD, true
}

// WaitPeerClose blocks until c's remote peer closes its read end (EPOLLHUP or
// EPOLLERR) or c is closed locally via trackedConn, or until done is closed.
// On Unix domain sockets this distinguishes a full peer close from a write-only
// CloseWrite half-close. Returns true iff the peer or local socket closed
// before done.
func WaitPeerClose(c net.Conn, done <-chan struct{}) bool {
	dupFD, ok := dupSocketCloexec(c)
	if !ok {
		return waitDoneOrClosed(c, done)
	}

	epfd, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		_ = unix.Close(dupFD)
		return waitDoneOrClosed(c, done)
	}

	efd, err := unix.Eventfd(0, unix.EFD_NONBLOCK|unix.EFD_CLOEXEC)
	if err != nil {
		_ = unix.Close(epfd)
		_ = unix.Close(dupFD)
		return waitDoneOrClosed(c, done)
	}

	// Events: 0 still receives EPOLLHUP and EPOLLERR on Linux without firing
	// on EPOLLIN, EPOLLOUT, or write-only shutdown (EPOLLRDHUP).
	sockEv := unix.EpollEvent{Events: 0, Fd: int32(dupFD)}
	if err := unix.EpollCtl(epfd, unix.EPOLL_CTL_ADD, dupFD, &sockEv); err != nil {
		_ = unix.Close(efd)
		_ = unix.Close(epfd)
		_ = unix.Close(dupFD)
		return waitDoneOrClosed(c, done)
	}
	wakeEv := unix.EpollEvent{Events: unix.EPOLLIN, Fd: int32(efd)}
	if err := unix.EpollCtl(epfd, unix.EPOLL_CTL_ADD, efd, &wakeEv); err != nil {
		_ = unix.Close(efd)
		_ = unix.Close(epfd)
		_ = unix.Close(dupFD)
		return waitDoneOrClosed(c, done)
	}

	defer unix.Close(dupFD)
	defer unix.Close(epfd)
	defer unix.Close(efd)

	closedCh := localClosedChan(c)
	var localClosed atomic.Bool
	wakeDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		triggerWake := func() {
			var one [8]byte
			binary.LittleEndian.PutUint64(one[:], 1)
			_, _ = unix.Write(efd, one[:])
		}
		select {
		case <-done:
			triggerWake()
		case <-closedCh:
			localClosed.Store(true)
			triggerWake()
		case <-wakeDone:
		}
	}()
	// Ensure the watcher goroutine exits before defer unix.Close(efd/epfd) runs.
	defer func() {
		close(wakeDone)
		<-watcherDone
	}()

	events := make([]unix.EpollEvent, 2)
	for {
		n, err := unix.EpollWait(epfd, events, -1)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return localClosed.Load()
		}
		for i := range n {
			ev := events[i]
			if int(ev.Fd) == efd {
				return localClosed.Load()
			}
			if int(ev.Fd) == dupFD && ev.Events&(unix.EPOLLHUP|unix.EPOLLERR) != 0 {
				return true
			}
		}
	}
}
