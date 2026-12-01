//go:build !windows && !darwin

package overlay

// hostDNSServers reads the nameservers of /etc/resolv.conf. The app runs
// on the host, so a loopback resolver such as systemd-resolved's works.
func hostDNSServers() []string {
	return resolvConfServers()
}
