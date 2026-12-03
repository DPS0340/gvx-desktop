//go:build darwin

package netx

import (
	"net"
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

// WaitPeerClose blocks until c's remote peer closes its read end (distinguishing
// a full close or process death from a write-only CloseWrite half-close) or until
// done is closed. Returns true iff the peer closed before done.
//
// All kernel FDs are created with FD_CLOEXEC under syscall.ForkLock and wakeup
// uses EVFILT_USER (zero extra pipe FDs), so concurrent child fork/exec cannot
// inherit FDs or deadlock Kevent.
func WaitPeerClose(c net.Conn, done <-chan struct{}) bool {
	dupFD, ok := dupSocketCloexec(c)
	if !ok {
		<-done
		return false
	}
	defer unix.Close(dupFD)

	syscall.ForkLock.RLock()
	kq, err := unix.Kqueue()
	if err == nil {
		unix.CloseOnExec(kq)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		<-done
		return false
	}
	defer unix.Close(kq)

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
		<-done
		return false
	}

	wakeDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-done:
			trigger := []unix.Kevent_t{{
				Ident:  userWakeIdent,
				Filter: unix.EVFILT_USER,
				Fflags: unix.NOTE_TRIGGER,
			}}
			_, _ = unix.Kevent(kq, trigger, nil, nil)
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
			return false
		}
		for i := range n {
			ev := events[i]
			if ev.Filter == unix.EVFILT_USER && ev.Ident == userWakeIdent {
				return false
			}
			if int(ev.Ident) == dupFD && ev.Flags&unix.EV_EOF != 0 {
				return true
			}
		}
	}
}
