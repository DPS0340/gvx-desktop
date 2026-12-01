//go:build !windows

package overlay

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// resolvConfServers reads the nameservers of /etc/resolv.conf.
func resolvConfServers() []string {
	b, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil
	}
	return parseResolvConf(string(b))
}

func parseResolvConf(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		if srv, ok := normalizeNameserver(f[1]); ok && !slices.Contains(out, srv) {
			out = append(out, srv)
		}
	}
	return out
}

// parseScutilDNS extracts reachable global nameservers from `scutil --dns`
// output in resolver order. On macOS, /etc/resolv.conf frequently lists only a
// subset of resolvers (for example, a VPN's supplemental resolver such as
// Tailscale MagicDNS) while omitting the primary fallback resolvers listed in
// scutil's main "DNS configuration" section.
//
// Scoped query resolvers, domain-specific resolvers, mDNS resolvers, and
// unreachable resolvers are skipped.
func parseScutilDNS(s string) []string {
	var (
		out         []string
		inBlock     bool
		hasDomain   bool
		isMDNS      bool
		unreachable bool
		block       []string
	)
	flush := func() {
		if inBlock && !hasDomain && !isMDNS && !unreachable {
			for _, srv := range block {
				if !slices.Contains(out, srv) {
					out = append(out, srv)
				}
			}
		}
		inBlock = false
		hasDomain = false
		isMDNS = false
		unreachable = false
		block = block[:0]
	}

	for raw := range strings.SplitSeq(s, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "DNS configuration (for scoped queries)") {
			break
		}
		if strings.HasPrefix(line, "resolver #") {
			flush()
			inBlock = true
			continue
		}
		if !inBlock || line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch {
		case strings.HasPrefix(key, "nameserver["):
			if srv, ok := normalizeNameserver(val); ok {
				block = append(block, srv)
			}
		case key == "domain":
			if val != "" {
				hasDomain = true
			}
		case key == "options":
			if slices.Contains(strings.Fields(strings.ToLower(val)), "mdns") {
				isMDNS = true
			}
		case key == "reach":
			if strings.Contains(strings.ToLower(val), "not reachable") || strings.HasPrefix(val, "0x00000000") {
				unreachable = true
			}
		}
	}
	flush()
	return out
}

func normalizeNameserver(raw string) (string, bool) {
	host, _, _ := strings.Cut(strings.TrimSpace(raw), "%") // fe80::1%en0
	a, err := netip.ParseAddr(host)
	if err != nil {
		return "", false
	}
	if a.Is6() && a.IsLinkLocalUnicast() {
		return "", false
	}
	return net.JoinHostPort(a.String(), "53"), true
}

func mergeDNSServers(lists ...[]string) []string {
	var out []string
	for _, list := range lists {
		for _, srv := range list {
			if srv != "" && !slices.Contains(out, srv) {
				out = append(out, srv)
			}
		}
	}
	return out
}
