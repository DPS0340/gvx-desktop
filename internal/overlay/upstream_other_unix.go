//go:build !windows && !darwin

package overlay

import "context"

// hostDNSConfigContext reads the nameservers of /etc/resolv.conf. The app runs
// on the host, so a loopback resolver such as systemd-resolved's works.
func hostDNSConfigContext(context.Context) upstreamConfig {
	return upstreamConfig{global: resolvConfServers()}
}
