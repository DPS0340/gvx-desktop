//go:build !linux && !windows

package netx

// MaxSunPathLen is the maximum non-NUL Unix domain socket path length
// supported by macOS/BSD sockaddr_un.sun_path (104 bytes including NUL).
const MaxSunPathLen = 103
