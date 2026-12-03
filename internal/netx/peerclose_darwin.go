//go:build darwin

package netx

import (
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
		syscall.ForkLock.RLock()
		dupFD, dupErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
		syscall.ForkLock.RUnlock()
	}); err != nil || dupErr != nil || dupFD < 0 {
		return -1, false
	}
	return dupFD, true
}

// WaitPeerClose blocks until c's remote peer closes its read end (or c is
// closed locally via trackedConn) or until done is closed. On Unix domain
// sockets EVFILT_WRITE EV_EOF distinguishes a full peer close from a write-only
// CloseWrite half-close. Returns true iff the peer or local socket closed
// before done.
//
// All kernel FDs are created with FD_CLOEXEC under syscall.ForkLock and wakeup
// uses EVFILT_USER (zero extra pipe FDs), so concurrent child fork/exec cannot
// inherit FDs or deadlock Kevent.
func WaitPeerClose(c net.Conn, done <-chan struct{}) bool {
	dupFD, ok := dupSocketCloexec(c)
	if !ok {
		return waitDoneOrClosed(c, done)
	}

	syscall.ForkLock.RLock()
	kq, err := unix.Kqueue()
	if err == nil {
		unix.CloseOnExec(kq)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		_ = unix.Close(dupFD)
		return waitDoneOrClosed(c, done)
	}

	const userWakeIdent = 1
	reg := []unix.Kevent_t{
		{
			Ident:  uint64(dupFD),
			Filter: unix.EVFILT_WRITE,
			Flags:  unix.EV_ADD | unix.EV_CLEAR,
		},
		{
			Ident:  userWakeIdent,
			Filter: unix.EVFILT_USER,
			Flags:  unix.EV_ADD | unix.EV_CLEAR,
		},
	}
	if _, err := unix.Kevent(kq, reg, nil, nil); err != nil {
		_ = unix.Close(kq)
		_ = unix.Close(dupFD)
		return waitDoneOrClosed(c, done)
	}

	defer unix.Close(dupFD)
	defer unix.Close(kq)

	closedCh := localClosedChan(c)
	var localClosed atomic.Bool
	wakeDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		triggerWake := func() {
			trigger := []unix.Kevent_t{{
				Ident:  userWakeIdent,
				Filter: unix.EVFILT_USER,
				Fflags: unix.NOTE_TRIGGER,
			}}
			_, _ = unix.Kevent(kq, trigger, nil, nil)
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
	// Ensure the watcher goroutine exits before defer unix.Close(kq) runs.
	defer func() {
		close(wakeDone)
		<-watcherDone
	}()

	events := make([]unix.Kevent_t, 2)
	for {
		n, err := unix.Kevent(kq, nil, events, nil)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return localClosed.Load()
		}
		for i := range n {
			ev := events[i]
			if ev.Filter == unix.EVFILT_USER && ev.Ident == userWakeIdent {
				return localClosed.Load()
			}
			if int(ev.Ident) == dupFD && ev.Flags&unix.EV_EOF != 0 {
				return true
			}
		}
	}
}
