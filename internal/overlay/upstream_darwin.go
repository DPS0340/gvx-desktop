//go:build darwin

package overlay

import (
	"context"
	"os/exec"
	"time"
)

const scutilDNSTimeout = 2 * time.Second

// hostDNSServers discovers reachable global nameservers on macOS via
// `scutil --dns`, merging any entries from /etc/resolv.conf as fallback.
// On macOS, /etc/resolv.conf can omit primary resolvers when a supplemental
// VPN resolver (such as Tailscale MagicDNS) is installed.
func hostDNSServers() []string {
	ctx, cancel := context.WithTimeout(context.Background(), scutilDNSTimeout)
	defer cancel()
	var fromScutil []string
	if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output(); err == nil {
		fromScutil = parseScutilDNS(string(out))
	}
	return mergeDNSServers(fromScutil, resolvConfServers())
}
