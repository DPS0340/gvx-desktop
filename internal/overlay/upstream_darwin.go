//go:build darwin

package overlay

import (
	"context"
	"os/exec"
	"time"
)

const scutilDNSTimeout = 2 * time.Second

// hostDNSConfig discovers reachable global and domain-scoped nameservers on
// macOS via `scutil --dns`, merging any entries from /etc/resolv.conf as
// global fallback. On macOS, /etc/resolv.conf can omit primary resolvers or
// split-DNS domain blocks when a supplemental VPN resolver (such as Tailscale
// MagicDNS) is installed.
func hostDNSConfig() upstreamConfig {
	ctx, cancel := context.WithTimeout(context.Background(), scutilDNSTimeout)
	defer cancel()
	var cfg upstreamConfig
	if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output(); err == nil {
		cfg = parseScutilDNS(string(out))
	}
	cfg.global = mergeDNSServers(cfg.global, resolvConfServers())
	return cfg
}
