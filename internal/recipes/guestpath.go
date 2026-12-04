package recipes

import (
	"errors"
	"path"
	"runtime"
	"strings"
)

// A folder of this computer is shared with a sandbox at the same path, as
// Docker Desktop does, so that a path in a bind mount names the same files
// there. Windows paths cannot be guest paths: C:\Users\me is shared at
// /c/Users/me, the form compose writes with COMPOSE_CONVERT_WINDOWS_PATHS=1.

// ErrNoGuestPath reports a host path no guest path stands for.
var ErrNoGuestPath = errors.New("the path has no guest path")

// GuestPath is the path in the sandbox a shared host folder is at: the
// same path, or on Windows the drive as a folder, /c/Users/me.
func GuestPath(host string) (string, error) { return guestPath(runtime.GOOS, host) }

// WindowsGuestPath is the guest path of a Windows path, C:\Users\me or
// C:/Users/me, whatever system this is: what docker on Windows names a
// folder by is at /c/Users/me in a sandbox.
func WindowsGuestPath(host string) (string, error) { return guestPath("windows", host) }

func guestPath(goos, host string) (string, error) {
	if goos != "windows" {
		if !strings.HasPrefix(host, "/") {
			return "", ErrNoGuestPath
		}
		return path.Clean(host), nil
	}
	p := strings.ReplaceAll(host, `\`, "/")
	if len(p) < 3 || p[1] != ':' || p[2] != '/' || !(p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z') {
		return "", ErrNoGuestPath // relative, a UNC share, or a drive alone
	}
	return path.Clean("/" + strings.ToLower(p[:1]) + p[2:]), nil
}

// reservedGuestPaths are where the sandbox's own system is: a folder
// shared at one of them, or above one, would hide what the sandbox runs on.
var reservedGuestPaths = []string{
	"/bin", "/sbin", "/lib", "/lib64", "/usr", "/etc", "/proc", "/sys", "/dev",
	"/run", "/var/run", "/var/lib/docker", "/root", "/tmp",
}

// under reports whether p is dir or inside it.
func under(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}

// ReservedGuestPath reports whether a folder cannot be shared at the guest
// path g: g is the sandbox's system's, inside it, or above it.
func ReservedGuestPath(g string) bool {
	for _, r := range reservedGuestPaths {
		if under(g, r) || under(r, g) {
			return true
		}
	}
	return false
}
