//go:build !windows

package engine

// Owner: workstream B. Host-OS signal conversion for legacy non-control
// fallback signaling on Unix.

import "syscall"

// hostSignal converts a canonical Linux signal number to the host OS signal
// number for fallback host-process signaling when no control socket is present.
func hostSignal(sig syscall.Signal) syscall.Signal {
	switch sig {
	case linuxSIGHUP:
		return syscall.SIGHUP
	case linuxSIGINT:
		return syscall.SIGINT
	case linuxSIGQUIT:
		return syscall.SIGQUIT
	case linuxSIGABRT:
		return syscall.SIGABRT
	case linuxSIGKILL:
		return syscall.SIGKILL
	case linuxSIGUSR1:
		return syscall.SIGUSR1
	case linuxSIGUSR2:
		return syscall.SIGUSR2
	case linuxSIGPIPE:
		return syscall.SIGPIPE
	case linuxSIGALRM:
		return syscall.SIGALRM
	case linuxSIGTERM:
		return syscall.SIGTERM
	case linuxSIGCHLD:
		return syscall.SIGCHLD
	case linuxSIGCONT:
		return syscall.SIGCONT
	case linuxSIGSTOP:
		return syscall.SIGSTOP
	case linuxSIGTSTP:
		return syscall.SIGTSTP
	case linuxSIGWINCH:
		return syscall.SIGWINCH
	default:
		return sig
	}
}
