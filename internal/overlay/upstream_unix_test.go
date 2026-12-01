//go:build !windows

package overlay

import (
	"slices"
	"testing"
)

func TestParseResolvConf(t *testing.T) {
	got := parseResolvConf("# x\nnameserver 192.168.1.1\nnameserver fe80::1%en0\nnameserver 2001:db8::53\nnameserver 192.168.1.1\nsearch lan\nnameserver bogus\n")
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
  domain   : corp.internal
  nameserver[0] : 10.10.10.10
  flags    : Request A records
  reach    : 0x00000002 (Reachable)
  order    : 300100

resolver #5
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
	got := parseScutilDNS(sample)
	want := []string{
		"100.100.100.100:53",
		"[fd7a:115c:a1e0::53]:53",
		"1.1.1.1:53",
		"1.0.0.1:53",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseScutilDNS = %v, want %v", got, want)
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
