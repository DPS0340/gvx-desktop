//go:build !windows

package overlay

import (
	"slices"
	"testing"
)

func TestParseResolvConf(t *testing.T) {
	got := parseResolvConf("# x\nnameserver 192.168.1.1\nnameserver ::ffff:192.168.1.1\nnameserver 0.0.0.0\nnameserver ::\nnameserver fe80::1%en0\nnameserver 2001:db8::53\nnameserver 192.168.1.1\nsearch lan\nnameserver bogus\n")
	if !slices.Equal(got, []string{"192.168.1.1:53", "[2001:db8::53]:53"}) {
		t.Fatalf("parseResolvConf = %v", got)
	}
}

func TestParseScutilDNS(t *testing.T) {
	sample := `DNS configuration

resolver #1
  nameserver[0] : 100.100.100.100
  nameserver[1] : fd7a:115c:a1e0::53
  flags    : Supplemental, Request A records
  reach    : 0x00000002 (Reachable)
  order    : 103400

resolver #2
  nameserver[0] : 1.1.1.1
  nameserver[1] : 1.0.0.1
  nameserver[2] : fe80::1%en0
  nameserver[3] : 0.0.0.0
  port     : 5353
  flags    : Request A records
  reach    : 0x00000002 (Reachable)
  order    : 200000

resolver #3
  domain   : local
  options  : mdns
  timeout  : 5
  nameserver[0] : 192.0.2.99
  flags    : Request A records
  reach    : 0x00000000 (Not Reachable)
  order    : 300000

resolver #4
  domain   : Corp.Internal.
  nameserver[0] : 10.10.10.10
  port     : 5354
  flags    : Request A records
  reach    : 0x00000002 (Reachable)
  order    : 300100

resolver #5
  domain   : us.corp.internal
  nameserver[0] : 10.20.20.20
  flags    : Request A records
  reach    : 0x00000002 (Reachable)
  order    : 300200

resolver #6
  nameserver[0] : 8.8.8.8
  flags    : Request A records
  reach    : 0x00000000 (Not Reachable)
  order    : 400000

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 9.9.9.9
  if_index : 18 (en1)
  flags    : Scoped, Request A records
  reach    : 0x00000002 (Reachable)
`
	cfg := parseScutilDNS(sample)
	wantGlobal := []string{
		"100.100.100.100:53",
		"[fd7a:115c:a1e0::53]:53",
		"1.1.1.1:5353",
		"1.0.0.1:5353",
	}
	if !slices.Equal(cfg.global, wantGlobal) {
		t.Fatalf("parseScutilDNS global = %v, want %v", cfg.global, wantGlobal)
	}
	if len(cfg.domains) != 2 {
		t.Fatalf("parseScutilDNS domains = %+v, want 2 entries", cfg.domains)
	}
	if cfg.domains[0].domain != "us.corp.internal" || !slices.Equal(cfg.domains[0].servers, []string{"10.20.20.20:53"}) {
		t.Fatalf("domains[0] = %+v", cfg.domains[0])
	}
	if cfg.domains[1].domain != "corp.internal" || !slices.Equal(cfg.domains[1].servers, []string{"10.10.10.10:5354"}) {
		t.Fatalf("domains[1] = %+v", cfg.domains[1])
	}

	// Longest domain suffix wins before shorter suffixes and global resolvers.
	wantSub := append([]string{"10.20.20.20:53", "10.10.10.10:5354"}, wantGlobal...)
	if got := cfg.serversFor("db.us.corp.internal."); !slices.Equal(got, wantSub) {
		t.Fatalf("serversFor(db.us.corp.internal.) = %v, want %v", got, wantSub)
	}
	wantCorp := append([]string{"10.10.10.10:5354"}, wantGlobal...)
	if got := cfg.serversFor("db.corp.internal."); !slices.Equal(got, wantCorp) {
		t.Fatalf("serversFor(db.corp.internal.) = %v, want %v", got, wantCorp)
	}
	// Label boundary check: notcorp.internal must not match corp.internal.
	if got := cfg.serversFor("notcorp.internal."); !slices.Equal(got, wantGlobal) {
		t.Fatalf("serversFor(notcorp.internal.) = %v, want %v", got, wantGlobal)
	}
	if got := cfg.serversFor("example.com."); !slices.Equal(got, wantGlobal) {
		t.Fatalf("serversFor(example.com.) = %v, want %v", got, wantGlobal)
	}
}

func TestParseScutilDNSStopsAtServiceSpecificSection(t *testing.T) {
	sample := `DNS configuration

resolver #1
  nameserver[0] : 1.1.1.1
  reach    : 0x00000002 (Reachable)

DNS configuration (for service-specific queries)

resolver #1
  nameserver[0] : 9.9.9.9
  reach    : 0x00000002 (Reachable)
`
	cfg := parseScutilDNS(sample)
	if !slices.Equal(cfg.global, []string{"1.1.1.1:53"}) {
		t.Fatalf("parseScutilDNS leaked service-specific server: %v", cfg.global)
	}
}

func TestMergeDNSServers(t *testing.T) {
	got := mergeDNSServers(
		[]string{"100.100.100.100:53", "1.1.1.1:53"},
		[]string{"100.100.100.100:53", "8.8.8.8:53", ""},
	)
	want := []string{"100.100.100.100:53", "1.1.1.1:53", "8.8.8.8:53"}
	if !slices.Equal(got, want) {
		t.Fatalf("mergeDNSServers = %v, want %v", got, want)
	}
}
