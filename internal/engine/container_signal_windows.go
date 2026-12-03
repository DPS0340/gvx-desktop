//go:build windows

package engine

// Owner: workstream B. Host-OS signal conversion for legacy non-control
// fallback signaling on Windows.

import "syscall"

func hostSignal(sig syscall.Signal) syscall.Signal {
	return sig
}
