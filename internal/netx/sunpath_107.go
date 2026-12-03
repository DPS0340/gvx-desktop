//go:build linux || windows

package netx

// MaxSunPathLen is the maximum non-NUL Unix domain socket path length
// supported by Linux and Windows sockaddr_un.sun_path (108 bytes including NUL).
const MaxSunPathLen = 107
