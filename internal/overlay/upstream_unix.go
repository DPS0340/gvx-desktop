//go:build !windows

package overlay

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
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

// parseScutilDNS extracts reachable global and domain-scoped nameservers from
// `scutil --dns` output in resolver order. On macOS, /etc/resolv.conf
// frequently lists only a subset of resolvers (for example, a VPN's
// supplemental resolver such as Tailscale MagicDNS) while omitting the primary
// fallback resolvers or split-DNS domain blocks listed in scutil's primary
// "DNS configuration" section.
//
// Secondary sections (scoped queries, service-specific queries), mDNS
// resolvers, and unreachable resolvers are skipped.
func parseScutilDNS(s string) upstreamConfig {
	var (
		cfg         upstreamConfig
		domainIndex = map[string]int{}
		inBlock     bool
		domain      string
		port        string
		isMDNS      bool
		unreachable bool
		addrs       []netip.Addr
	)
	flush := func() {
		if inBlock && !isMDNS && !unreachable && len(addrs) > 0 {
			if port == "" {
				port = "53"
			}
			var srvs []string
			for _, a := range addrs {
				srv := net.JoinHostPort(a.String(), port)
				if !slices.Contains(srvs, srv) {
					srvs = append(srvs, srv)
				}
			}
			if domain == "" {
				cfg.global = mergeDNSServers(cfg.global, srvs)
			} else if idx, ok := domainIndex[domain]; ok {
				cfg.domains[idx].servers = mergeDNSServers(cfg.domains[idx].servers, srvs)
			} else {
				domainIndex[domain] = len(cfg.domains)
				cfg.domains = append(cfg.domains, domainServers{domain: domain, servers: srvs})
			}
		}
		inBlock = false
		domain = ""
		port = "53"
		isMDNS = false
		unreachable = false
		addrs = addrs[:0]
	}

	for raw := range strings.SplitSeq(s, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "DNS configuration (") {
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
			if a, ok := parseNameserverAddr(val); ok {
				addrs = append(addrs, a)
			}
		case key == "port":
			if p, err := strconv.Atoi(val); err == nil && p >= 1 && p <= 65535 {
				port = strconv.Itoa(p)
			}
		case key == "domain":
			domain = strings.ToLower(strings.Trim(val, "."))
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
	slices.SortStableFunc(cfg.domains, func(a, b domainServers) int {
		return len(b.domain) - len(a.domain)
	})
	return cfg
}

func parseNameserverAddr(raw string) (netip.Addr, bool) {
	host, _, _ := strings.Cut(strings.TrimSpace(raw), "%") // fe80::1%en0
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() {
		return netip.Addr{}, false
	}
	if a.Is6() && a.IsLinkLocalUnicast() {
		return netip.Addr{}, false
	}
	return a, true
}

func normalizeNameserver(raw string) (string, bool) {
	a, ok := parseNameserverAddr(raw)
	if !ok {
		return "", false
	}
	return net.JoinHostPort(a.String(), "53"), true
}
