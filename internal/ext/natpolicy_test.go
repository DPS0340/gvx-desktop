package ext

import (
	"bytes"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"z.gfire.dev/gvx/pkg/netbackend"
)

func compileTestNATPolicy(t *testing.T, raw []byte) *netbackend.NATPolicy {
	t.Helper()
	cfg, err := netbackend.ParseNATPolicy(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseNATPolicy(%s): %v", raw, err)
	}
	compiled, err := netbackend.CompileNATPolicy(&cfg)
	if err != nil {
		t.Fatalf("CompileNATPolicy(%s): %v", raw, err)
	}
	return netbackend.NewNATPolicy(compiled, netip.AddrPort{})
}

func TestHostGatewayOnlyNATPolicyVerifiedByGVX(t *testing.T) {
	const (
		tcpProto = 6
		udpProto = 17
	)
	guest := netip.MustParseAddr("10.0.2.15")
	gw := netip.MustParseAddr("10.0.2.2")
	lo := netip.MustParseAddr("127.0.0.1")

	pol := compileTestNATPolicy(t, buildHostGatewayOnlyNATPolicy([]int{41111, 42222, 41111, 0, -1}, false))

	// Allowed TCP gateway flows (both Remote=10.0.2.2 and RemoteAlias=127.0.0.1).
	for _, port := range []uint16{41111, 42222} {
		if !pol.Allows(netbackend.NATPolicyFlow{
			Direction:   netbackend.NATPolicyEgress,
			Protocol:    tcpProto,
			Guest:       guest,
			Remote:      gw,
			RemoteAlias: lo,
			Port:        port,
			PortKnown:   true,
		}) {
			t.Fatalf("expected gateway TCP port %d to be allowed", port)
		}
	}

	// Child sandbox policy (allowLoopbackIngress=false) denies ALL ingress.
	for _, src := range []netip.Addr{lo, netip.MustParseAddr("192.168.1.5")} {
		if pol.Allows(netbackend.NATPolicyFlow{
			Direction: netbackend.NATPolicyIngress,
			Protocol:  tcpProto,
			Guest:     guest,
			Remote:    src,
			Port:      8080,
			PortKnown: true,
		}) {
			t.Fatalf("child policy unexpectedly allowed ingress from %s", src)
		}
	}

	// Parent runtime policy (allowLoopbackIngress=true) allows ONLY 127.0.0.1 TCP ingress.
	parentPol := compileTestNATPolicy(t, buildHostGatewayOnlyNATPolicy([]int{41111}, true))
	if !parentPol.Allows(netbackend.NATPolicyFlow{
		Direction: netbackend.NATPolicyIngress,
		Protocol:  tcpProto,
		Guest:     guest,
		Remote:    lo,
		Port:      8080,
		PortKnown: true,
	}) {
		t.Fatal("parent policy denied loopback TCP ingress")
	}
	if parentPol.Allows(netbackend.NATPolicyFlow{
		Direction: netbackend.NATPolicyIngress,
		Protocol:  tcpProto,
		Guest:     guest,
		Remote:    netip.MustParseAddr("192.168.1.5"),
		Port:      8080,
		PortKnown: true,
	}) {
		t.Fatal("parent policy unexpectedly allowed LAN ingress")
	}

	// Denied egress flows: other host port, UDP to allowed port, LAN, DNS, internet.
	denied := []struct {
		name string
		flow netbackend.NATPolicyFlow
	}{
		{
			name: "other host TCP port",
			flow: netbackend.NATPolicyFlow{Direction: netbackend.NATPolicyEgress, Protocol: tcpProto, Guest: guest, Remote: gw, RemoteAlias: lo, Port: 8080, PortKnown: true},
		},
		{
			name: "UDP to allowed port",
			flow: netbackend.NATPolicyFlow{Direction: netbackend.NATPolicyEgress, Protocol: udpProto, Guest: guest, Remote: gw, RemoteAlias: lo, Port: 41111, PortKnown: true},
		},
		{
			name: "LAN IP on allowed port",
			flow: netbackend.NATPolicyFlow{Direction: netbackend.NATPolicyEgress, Protocol: tcpProto, Guest: guest, Remote: netip.MustParseAddr("192.168.1.10"), Port: 41111, PortKnown: true},
		},
		{
			name: "public internet HTTPS",
			flow: netbackend.NATPolicyFlow{Direction: netbackend.NATPolicyEgress, Protocol: tcpProto, Guest: guest, Remote: netip.MustParseAddr("1.1.1.1"), Port: 443, PortKnown: true},
		},
		{
			name: "DNS UDP",
			flow: netbackend.NATPolicyFlow{Direction: netbackend.NATPolicyEgress, Protocol: udpProto, Guest: guest, Remote: netip.MustParseAddr("10.0.2.3"), Port: 53, PortKnown: true},
		},
	}
	for _, tc := range denied {
		if pol.Allows(tc.flow) {
			t.Fatalf("policy unexpectedly allowed %s", tc.name)
		}
	}

	// Empty ports list produces strict deny-all egress.
	denyAll := compileTestNATPolicy(t, buildHostGatewayOnlyNATPolicy(nil, false))
	if denyAll.Allows(netbackend.NATPolicyFlow{
		Direction:   netbackend.NATPolicyEgress,
		Protocol:    tcpProto,
		Guest:       guest,
		Remote:      gw,
		RemoteAlias: lo,
		Port:        41111,
		PortKnown:   true,
	}) {
		t.Fatal("empty port policy allowed gateway flow")
	}
}

func TestFormatScopedDockerEndpointUsesTCPScheme(t *testing.T) {
	if got := formatScopedDockerEndpoint("/tmp/d.sock", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}); got != "unix:///tmp/d.sock" {
		t.Fatalf("unix endpoint = %q", got)
	}
	if got := formatScopedDockerEndpoint("", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 23750}); got != "tcp://127.0.0.1:23750" {
		t.Fatalf("tcp endpoint = %q, want tcp://127.0.0.1:23750", got)
	}
	ge, port, ok := guestGatewayDockerEndpoint("tcp://127.0.0.1:23750")
	if !ok || port != 23750 || ge != "tcp://10.0.2.2:23750" {
		t.Fatalf("guestGatewayDockerEndpoint = (%q, %d, %v)", ge, port, ok)
	}

	// Repeated Listen() on a TCP-backed scopedDockerProxy must still return tcp://.
	dataDir := t.TempDir()
	grants := newTestGrantStoreWithDocker(t, dataDir, "acme-demo", nil)
	dp := newScopedDockerProxy("acme-demo", dataDir, grants, []string{PermDocker}, nil, nil, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dp.mu.Lock()
	dp.ln = ln
	dp.sockPath = ""
	dp.mu.Unlock()
	ep, err := dp.Listen()
	if err != nil {
		t.Fatalf("second Listen(): %v", err)
	}
	want := "tcp://" + ln.Addr().String()
	if ep != want {
		t.Fatalf("second Listen() endpoint = %q, want %q", ep, want)
	}
}

func TestHostAPIDynamicDockerPortReinjectionAndNATPolicy(t *testing.T) {
	// Permissions: sandboxes + docker, NO PermNetwork.
	srv, _, _, gs, dataDir := setupTestHostAPI(t, []string{PermSandboxes, PermDocker}, &fakeUIHost{})
	curEndpoint := "tcp://127.0.0.1:41111"
	srv.cfg.dockerSockFn = func() string { return curEndpoint }

	spec := sandbox.Spec{
		ID:     "sbx-win-dyn",
		Name:   "win-dyn",
		Image:  "alpine:3.20",
		Labels: map[string]string{"io.gvx.extension": "host-test-ext", labelMountDockerSock: "true"},
	}

	// 0. Child sandbox without PermNetwork must reject published Ports even when MountDockerSock is true.
	specWithPort := spec
	specWithPort.Ports = []string{"0.0.0.0:4444:4444"}
	if st, c, err := srv.applySandboxNetworkAndDockerPolicyLocked(&specWithPort, true); st != http.StatusForbidden || c != "permission_denied" || err == nil {
		t.Fatalf("expected 403 permission_denied for published port without PermNetwork, got st=%d code=%s err=%v", st, c, err)
	}

	// 1. Create path without PermNetwork + TCP docker endpoint -> gateway-only NAT policy on 41111.
	status, code, err := srv.applySandboxNetworkAndDockerPolicyLocked(&spec, true)
	if status != 0 || err != nil {
		t.Fatalf("create apply failed: status=%d code=%s err=%v", status, code, err)
	}
	if spec.Network != "nat" || spec.IsolateLAN {
		t.Fatalf("network=%q isolateLAN=%v, want nat/false", spec.Network, spec.IsolateLAN)
	}
	if !slices.Contains(spec.Env, "DOCKER_HOST=tcp://10.0.2.2:41111") {
		t.Fatalf("env = %v, want DOCKER_HOST=tcp://10.0.2.2:41111", spec.Env)
	}
	rawPol1, err := os.ReadFile(spec.NATPolicyFile)
	if err != nil {
		t.Fatalf("read policy 1: %v", err)
	}
	pol1 := compileTestNATPolicy(t, rawPol1)
	if !pol1.Allows(netbackend.NATPolicyFlow{
		Direction:   netbackend.NATPolicyEgress,
		Protocol:    6,
		Guest:       netip.MustParseAddr("10.0.2.15"),
		Remote:      netip.MustParseAddr("10.0.2.2"),
		RemoteAlias: netip.MustParseAddr("127.0.0.1"),
		Port:        41111,
		PortKnown:   true,
	}) {
		t.Fatal("policy 1 did not allow port 41111")
	}

	// 2. Restart/start path after scoped proxy moved to a new ephemeral port 42222.
	curEndpoint = "tcp://127.0.0.1:42222"
	status, code, err = srv.applySandboxNetworkAndDockerPolicyLocked(&spec, false)
	if status != 0 || err != nil {
		t.Fatalf("start apply failed: status=%d code=%s err=%v", status, code, err)
	}
	if !slices.Contains(spec.Env, "DOCKER_HOST=tcp://10.0.2.2:42222") {
		t.Fatalf("env after port change = %v, want DOCKER_HOST=tcp://10.0.2.2:42222", spec.Env)
	}
	if slices.Contains(spec.Env, "DOCKER_HOST=tcp://10.0.2.2:41111") {
		t.Fatalf("stale DOCKER_HOST left in env: %v", spec.Env)
	}
	rawPol2, err := os.ReadFile(spec.NATPolicyFile)
	if err != nil {
		t.Fatalf("read policy 2: %v", err)
	}
	pol2 := compileTestNATPolicy(t, rawPol2)
	if pol2.Allows(netbackend.NATPolicyFlow{
		Direction:   netbackend.NATPolicyEgress,
		Protocol:    6,
		Guest:       netip.MustParseAddr("10.0.2.15"),
		Remote:      netip.MustParseAddr("10.0.2.2"),
		RemoteAlias: netip.MustParseAddr("127.0.0.1"),
		Port:        41111,
		PortKnown:   true,
	}) {
		t.Fatal("policy 2 still allowed stale port 41111")
	}
	if !pol2.Allows(netbackend.NATPolicyFlow{
		Direction:   netbackend.NATPolicyEgress,
		Protocol:    6,
		Guest:       netip.MustParseAddr("10.0.2.15"),
		Remote:      netip.MustParseAddr("10.0.2.2"),
		RemoteAlias: netip.MustParseAddr("127.0.0.1"),
		Port:        42222,
		PortKnown:   true,
	}) {
		t.Fatal("policy 2 did not allow new port 42222")
	}

	// 3. Revoke PermDocker -> start/restore must reject with 403 permission_denied.
	downgraded := &Manifest{
		SchemaVersion: 1,
		ID:            "host-test-ext",
		Version:       "1.2.4",
		Publisher:     "acme",
		Name:          "Host Test",
		Permissions:   []string{PermSandboxes},
	}
	srv.cfg.manifest = downgraded
	if err := gs.Approve("host-test-ext", downgraded, ""); err != nil {
		t.Fatalf("Approve downgraded: %v", err)
	}
	status, code, err = srv.applySandboxNetworkAndDockerPolicyLocked(&spec, false)
	if status != http.StatusForbidden || code != "permission_denied" || err == nil {
		t.Fatalf("expected 403 permission_denied after PermDocker revocation, got status=%d code=%s err=%v", status, code, err)
	}
	_ = dataDir
}
