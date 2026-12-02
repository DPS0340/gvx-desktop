package overlay

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/ironpark/gvx-desktop/internal/overlay/guestcfg"
)

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }
func addr(s string) netip.Addr  { return netip.MustParseAddr(s) }

// newTestFabric is a Fabric whose upstream is a fake DNS server that
// answers every A query with 192.0.2.1.
func newTestFabric(t *testing.T) *Fabric {
	t.Helper()
	up := fakeUpstream(t)
	f := New(t.Logf)
	f.up.discover = func() upstreamConfig { return upstreamConfig{global: []string{up}} }
	t.Cleanup(f.Close)
	return f
}

func fakeUpstream(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Response = true
			m.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 1},
				Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}},
			}}
			out, _ := m.Pack()
			pc.WriteTo(out, a)
		}
	}()
	return pc.LocalAddr().String()
}

func query(t *testing.T, server netip.AddrPort, network, name string, typ dnsmessage.Type) dnsmessage.Message {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 77, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: typ, Class: dnsmessage.ClassINET})
	q, _ := b.Finish()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exchangeWith(ctx, server.String(), q, network)
	if err != nil {
		t.Fatalf("query %s over %s: %v", name, network, err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(out); err != nil {
		t.Fatal(err)
	}
	if m.ID != 77 {
		t.Fatalf("answer ID = %d", m.ID)
	}
	return m
}

func aRecords(m dnsmessage.Message) []string {
	var out []string
	for _, a := range m.Answers {
		if r, ok := a.Body.(*dnsmessage.AResource); ok {
			out = append(out, netip.AddrFrom4(r.A).String())
		}
	}
	return out
}

func TestJoinConfiguresTheGuestAndThePeer(t *testing.T) {
	f := newTestFabric(t)
	cfg, dns, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24"), pfx("172.30.0.5/16")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.PrivateKey) != 32 || len(cfg.HubPublicKey) != 32 {
		t.Fatal("keys missing")
	}
	if !strings.HasPrefix(cfg.Endpoint, HostGateway+":") {
		t.Fatalf("endpoint = %s", cfg.Endpoint)
	}
	if !slices.Equal(cfg.Routes, []string{"10.89.0.0/16", "172.30.0.0/16"}) {
		t.Fatalf("routes = %v", cfg.Routes)
	}
	if !dns.Addr().IsLoopback() {
		t.Fatalf("dns = %s", dns)
	}
	if _, err := guestcfg.Decode(mustEncode(t, cfg)); err != nil {
		t.Fatal(err)
	}
	ipc, err := f.hub.dev.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ipc, "allowed_ip=10.89.1.2/32") || !strings.Contains(ipc, "allowed_ip=172.30.0.5/32") {
		t.Fatalf("hub peer:\n%s", ipc)
	}

	f.Leave("c1")
	ipc, _ = f.hub.dev.IpcGet()
	if strings.Contains(ipc, "public_key=") {
		t.Fatalf("peer left behind:\n%s", ipc)
	}
}

func TestSetAddrsKeepsKeyAndUpdatesHub(t *testing.T) {
	f := newTestFabric(t)
	if _, _, ok, err := f.SetAddrs("missing", []netip.Prefix{pfx("10.89.1.2/24")}); err != nil || ok {
		t.Fatalf("SetAddrs(missing) = ok=%v err=%v", ok, err)
	}
	orig, _, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{MTU: 8920})
	if err != nil {
		t.Fatal(err)
	}
	updated, gen1, ok, err := f.SetAddrs("c1", []netip.Prefix{pfx("10.89.1.2/24"), pfx("10.89.2.7/24"), pfx("172.31.0.9/16")})
	if err != nil || !ok || gen1 == 0 {
		t.Fatalf("SetAddrs = gen=%d ok=%v err=%v", gen1, ok, err)
	}
	if !slices.Equal(updated.PrivateKey, orig.PrivateKey) {
		t.Fatal("SetAddrs changed private key")
	}
	if !slices.Equal(updated.HubPublicKey, orig.HubPublicKey) || updated.Endpoint != orig.Endpoint || updated.MTU != 8920 {
		t.Fatalf("SetAddrs lost peer settings: %+v vs %+v", updated, orig)
	}
	if !slices.Equal(updated.Addresses, []string{"10.89.1.2/24", "10.89.2.7/24", "172.31.0.9/16"}) {
		t.Fatalf("addresses = %v", updated.Addresses)
	}
	if !slices.Equal(updated.Routes, []string{"10.89.0.0/16", "172.31.0.0/16"}) {
		t.Fatalf("routes = %v", updated.Routes)
	}
	ipc, err := f.hub.dev.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"allowed_ip=10.89.1.2/32", "allowed_ip=10.89.2.7/32", "allowed_ip=172.31.0.9/32"} {
		if !strings.Contains(ipc, want) {
			t.Fatalf("hub missing %s:\n%s", want, ipc)
		}
	}
	// Disconnect removes old address from hub allowed IPs.
	shrunk, gen2, ok, err := f.SetAddrs("c1", []netip.Prefix{pfx("10.89.2.7/24")})
	if err != nil || !ok || gen2 <= gen1 {
		t.Fatalf("SetAddrs shrink = gen=%d ok=%v err=%v", gen2, ok, err)
	}
	// Stale generation rollback is ignored.
	if f.RevertAddrs("c1", gen1, []netip.Prefix{pfx("10.89.1.2/24")}) {
		t.Fatal("RevertAddrs accepted stale generation")
	}
	// Matching generation rollback succeeds.
	if !f.RevertAddrs("c1", gen2, []netip.Prefix{pfx("10.89.1.2/24")}) {
		t.Fatal("RevertAddrs rejected current generation")
	}
	if got, _ := f.PeerAddrs("c1"); !slices.Equal(got, []netip.Prefix{pfx("10.89.1.2/24")}) {
		t.Fatalf("after revert PeerAddrs = %v", got)
	}
	// Set back to shrunk, then empty.
	shrunk, _, ok, err = f.SetAddrs("c1", []netip.Prefix{pfx("10.89.2.7/24")})
	if err != nil || !ok {
		t.Fatalf("SetAddrs shrink = ok=%v err=%v", ok, err)
	}
	if !slices.Equal(shrunk.Addresses, []string{"10.89.2.7/24"}) {
		t.Fatalf("shrunk addresses = %v", shrunk.Addresses)
	}
	ipc, _ = f.hub.dev.IpcGet()
	if strings.Contains(ipc, "10.89.1.2/32") || !strings.Contains(ipc, "allowed_ip=10.89.2.7/32") {
		t.Fatalf("hub after shrink:\n%s", ipc)
	}
	// Disconnect all networks leaves empty allowed IPs and decodable config.
	empty, _, ok, err := f.SetAddrs("c1", nil)
	if err != nil || !ok || len(empty.Addresses) != 0 {
		t.Fatalf("SetAddrs empty = %+v ok=%v err=%v", empty, ok, err)
	}
	if _, err := guestcfg.Decode(mustEncode(t, empty)); err != nil {
		t.Fatalf("Decode empty config: %v", err)
	}
}

func mustEncode(t *testing.T, c guestcfg.Config) string {
	s, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNetworksSeparateContainers(t *testing.T) {
	f := newTestFabric(t)
	f.SetMembers([]Member{
		{ID: "web", Endpoints: map[string]Endpoint{
			"front": {Addr: addr("10.89.1.2"), Names: []string{"web", "Web-1"}},
			"back":  {Addr: addr("10.89.2.2"), Names: []string{"web"}},
		}},
		{ID: "db", Endpoints: map[string]Endpoint{
			"back": {Addr: addr("10.89.2.3"), Names: []string{"db", "postgres"}},
		}},
		{ID: "proxy", Endpoints: map[string]Endpoint{
			"front": {Addr: addr("10.89.1.3"), Names: []string{"proxy"}},
		}},
		{ID: "stopped", Endpoints: map[string]Endpoint{
			"back": {Addr: addr("10.89.2.4"), Names: []string{"db"}},
		}},
	})
	var dns = map[string]netip.AddrPort{}
	for id, addrs := range map[string][]netip.Prefix{
		"web":   {pfx("10.89.1.2/24"), pfx("10.89.2.2/24")},
		"db":    {pfx("10.89.2.3/24")},
		"proxy": {pfx("10.89.1.3/24")},
	} {
		_, d, err := f.Join(id, addrs, JoinOptions{})
		if err != nil {
			t.Fatal(err)
		}
		dns[id] = d
	}

	allow := []struct {
		src, dst string
		want     bool
	}{
		{"10.89.1.2", "10.89.1.3", true},  // web → proxy on front
		{"10.89.2.3", "10.89.2.2", true},  // db → web on back
		{"10.89.2.3", "10.89.1.2", true},  // db → web's other address
		{"10.89.1.3", "10.89.2.3", false}, // proxy → db: no shared network
		{"10.89.2.3", "10.89.2.4", false}, // to a container that is not running
		{"10.89.9.9", "10.89.2.3", false}, // from nobody
	}
	for _, c := range allow {
		if got := f.allow(addr(c.src), addr(c.dst)); got != c.want {
			t.Errorf("allow(%s, %s) = %v", c.src, c.dst, got)
		}
	}

	// web sees db and proxy; proxy does not see db; names fold case.
	if got := aRecords(query(t, dns["web"], "udp", "db", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.2.3"}) {
		t.Errorf("web: db = %v", got)
	}
	if got := aRecords(query(t, dns["web"], "tcp", "POSTGRES", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.2.3"}) {
		t.Errorf("web: POSTGRES over tcp = %v", got)
	}
	if got := aRecords(query(t, dns["proxy"], "udp", "web-1", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.1.2"}) {
		t.Errorf("proxy: web-1 = %v", got)
	}
	if got := aRecords(query(t, dns["db"], "udp", "web", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.2.2"}) {
		t.Errorf("db: web = %v", got)
	}
	// A name of the containers' own has no AAAA, and says so without an error.
	if m := query(t, dns["web"], "udp", "db", dnsmessage.TypeAAAA); m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 {
		t.Errorf("web: db AAAA = %v %v", m.RCode, m.Answers)
	}
	// db is not on proxy's network, so the upstream answers.
	if got := aRecords(query(t, dns["proxy"], "udp", "db", dnsmessage.TypeA)); !slices.Equal(got, []string{"192.0.2.1"}) {
		t.Errorf("proxy: db = %v", got)
	}
	if got := aRecords(query(t, dns["web"], "udp", "example.com", dnsmessage.TypeA)); !slices.Equal(got, []string{"192.0.2.1"}) {
		t.Errorf("web: example.com = %v", got)
	}

	// proxy joins back at run time: it answers with the address its link
	// has, and reaches db.
	f.SetMembers([]Member{
		{ID: "web", Endpoints: map[string]Endpoint{"front": {Addr: addr("10.89.1.2"), Names: []string{"web"}}, "back": {Addr: addr("10.89.2.2"), Names: []string{"web"}}}},
		{ID: "db", Endpoints: map[string]Endpoint{"back": {Addr: addr("10.89.2.3"), Names: []string{"db"}}}},
		{ID: "proxy", Endpoints: map[string]Endpoint{"front": {Addr: addr("10.89.1.3"), Names: []string{"proxy"}}, "back": {Addr: addr("10.89.2.9"), Names: []string{"proxy"}}}},
	})
	if got := aRecords(query(t, dns["db"], "udp", "proxy", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.1.3"}) {
		t.Errorf("db: proxy after connect = %v", got)
	}
	if !f.allow(addr("10.89.1.3"), addr("10.89.2.3")) {
		t.Error("proxy cannot reach db after connect")
	}

	f.Leave("db")
	if f.allow(addr("10.89.2.2"), addr("10.89.2.3")) {
		t.Error("a container that left is still reachable")
	}
}

func TestIsolatedContainersResolveOnlyContainers(t *testing.T) {
	f := newTestFabric(t)
	f.SetMembers([]Member{
		{ID: "db", Endpoints: map[string]Endpoint{"back": {Addr: addr("10.89.2.3"), Names: []string{"db"}}}},
		{ID: "api", Endpoints: map[string]Endpoint{"back": {Addr: addr("10.89.2.4"), Names: []string{"api"}}}},
	})
	_, dns, err := f.Join("db", []netip.Prefix{pfx("10.89.2.3/24")}, JoinOptions{Isolated: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Join("api", []netip.Prefix{pfx("10.89.2.4/24")}, JoinOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := aRecords(query(t, dns, "udp", "api", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.2.4"}) {
		t.Errorf("api = %v", got)
	}
	if m := query(t, dns, "udp", "example.com", dnsmessage.TypeA); m.RCode != dnsmessage.RCodeRefused {
		t.Errorf("example.com = %v %v, want refused", m.RCode, m.Answers)
	}
}

func TestRouterDropsWhatItMayNotPass(t *testing.T) {
	r := newRouter(func(src, dst netip.Addr) bool { return dst == addr("10.89.1.3") }, nil)
	pkt := func(dst [4]byte) []byte {
		p := make([]byte, 28)
		p[0] = 0x45
		copy(p[12:], []byte{10, 89, 1, 2})
		copy(p[16:], dst[:])
		return p
	}
	if _, err := r.Write([][]byte{pkt([4]byte{10, 89, 1, 3}), pkt([4]byte{10, 89, 1, 4}), {0x60, 0}}, 0); err != nil {
		t.Fatal(err)
	}
	bufs := [][]byte{make([]byte, 100), make([]byte, 100)}
	sizes := make([]int, 2)
	n, err := r.Read(bufs, sizes, 0)
	if err != nil || n != 1 || sizes[0] != 28 || bufs[0][19] != 3 {
		t.Fatalf("Read = %d %v, sizes %v", n, err, sizes)
	}
	r.Close()
	if _, err := r.Read(bufs, sizes, 0); err == nil {
		t.Fatal("Read after Close did not fail")
	}
}

type flakyPacketConn struct {
	net.PacketConn
	mu        sync.Mutex
	failCount int
	err       error
}

func (c *flakyPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	c.mu.Lock()
	if c.failCount > 0 {
		c.failCount--
		err := c.err
		c.mu.Unlock()
		return 0, nil, err
	}
	c.mu.Unlock()
	return c.PacketConn.ReadFrom(p)
}

func TestServeUDPSurvivesTransientError(t *testing.T) {
	transientErr := errors.New("simulated WSAECONNRESET")

	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		udp.Close()
		t.Fatal(err)
	}
	flaky := &flakyPacketConn{PacketConn: udp, failCount: 3, err: transientErr}
	s := &dnsServer{
		addr:         netip.MustParseAddrPort(udp.LocalAddr().String()),
		udp:          flaky,
		tcp:          tcp,
		resolve:      func(name string) []netip.Addr { return []netip.Addr{addr("10.89.1.9")} },
		transientErr: func(err error) bool { return errors.Is(err, transientErr) },
	}
	s.wg.Add(2)
	go s.serveUDP()
	go s.serveTCP()
	t.Cleanup(s.close)

	if got := aRecords(query(t, s.addr, "udp", "web", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.1.9"}) {
		t.Fatalf("UDP query after transient errors = %v, want [10.89.1.9]", got)
	}
}

func makeIPv4Packet(src, dst [4]byte, payload byte) []byte {
	p := make([]byte, 24)
	p[0] = 0x45
	copy(p[12:16], src[:])
	copy(p[16:20], dst[:])
	p[20] = payload
	return p
}

func TestDirectPeerPacketsDNSAndHubBridge(t *testing.T) {
	f := newTestFabric(t)
	f.SetMembers([]Member{
		{ID: "mvm-a", Endpoints: map[string]Endpoint{
			"app": {Addr: addr("10.89.1.2"), Names: []string{"mvm-a", "api"}},
		}},
		{ID: "mvm-b", Endpoints: map[string]Endpoint{
			"app": {Addr: addr("10.89.1.3"), Names: []string{"mvm-b", "db"}},
		}},
		{ID: "gvx-c", Endpoints: map[string]Endpoint{
			"app": {Addr: addr("10.89.1.4"), Names: []string{"gvx-c", "cache"}},
		}},
		{ID: "other", Endpoints: map[string]Endpoint{
			"isolated-net": {Addr: addr("10.89.2.2"), Names: []string{"other"}},
		}},
	})

	dpA, cfgA, err := f.JoinDirect("mvm-a", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{MTU: 60000})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfgA.Addresses, []string{"10.89.1.2/24"}) || cfgA.MTU != 60000 {
		t.Fatalf("cfgA = %+v", cfgA)
	}
	dpB, _, err := f.JoinDirect("mvm-b", []netip.Prefix{pfx("10.89.1.3/24")}, JoinOptions{Isolated: true})
	if err != nil {
		t.Fatal(err)
	}
	dpOther, _, err := f.JoinDirect("other", []netip.Prefix{pfx("10.89.2.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// 1. DirectPeer -> DirectPeer on shared network succeeds.
	dpA.Send(makeIPv4Packet([4]byte{10, 89, 1, 2}, [4]byte{10, 89, 1, 3}, 0x55))
	pkt, ok := dpB.Recv()
	if !ok || pkt[20] != 0x55 {
		t.Fatalf("dpB.Recv = (%x, %v)", pkt, ok)
	}

	// 2. Spoofed source IP and unshared network packets are dropped.
	dpA.Send(makeIPv4Packet([4]byte{10, 89, 1, 99}, [4]byte{10, 89, 1, 3}, 0x66))
	dpA.Send(makeIPv4Packet([4]byte{10, 89, 1, 2}, [4]byte{10, 89, 2, 2}, 0x77))
	select {
	case p := <-dpB.rx:
		t.Fatalf("spoofed packet delivered to dpB: %x", p)
	case p := <-dpOther.rx:
		t.Fatalf("cross-network packet delivered to dpOther: %x", p)
	case <-time.After(30 * time.Millisecond):
	}

	// 3. DirectPeer <-> WireGuard hub bridge (mvm-a <-> gvx-c).
	_, gvxDNS, err := f.Join("gvx-c", []netip.Prefix{pfx("10.89.1.4/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// gvx-c's DNS resolves direct peer mvm-a!
	if got := aRecords(query(t, gvxDNS, "udp", "api", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.1.2"}) {
		t.Fatalf("gvx-c DNS api = %v, want [10.89.1.2]", got)
	}
	// WireGuard router.Write delivers directly to dpA without going back to router.queue.
	if _, err := f.hub.router.Write([][]byte{makeIPv4Packet([4]byte{10, 89, 1, 4}, [4]byte{10, 89, 1, 2}, 0x88)}, 0); err != nil {
		t.Fatal(err)
	}
	pkt, ok = dpA.Recv()
	if !ok || pkt[20] != 0x88 {
		t.Fatalf("dpA.Recv from hub = (%x, %v)", pkt, ok)
	}
	// DirectPeer -> WireGuard peer enqueues onto hub router.
	dpA.Send(makeIPv4Packet([4]byte{10, 89, 1, 2}, [4]byte{10, 89, 1, 4}, 0x99))
	if !f.CanReach(addr("10.89.1.2"), addr("10.89.1.4")) {
		t.Fatal("CanReach(mvm-a, gvx-c) = false")
	}

	// 4. DirectPeer.ExchangeDNS: local names, upstream, and isolated refusal.
	buildQuery := func(name string, typ dnsmessage.Type) []byte {
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 55, RecursionDesired: true})
		_ = b.StartQuestions()
		_ = b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: typ, Class: dnsmessage.ClassINET})
		q, _ := b.Finish()
		return q
	}
	unpack := func(raw []byte) dnsmessage.Message {
		var m dnsmessage.Message
		if err := m.Unpack(raw); err != nil {
			t.Fatalf("unpack dns: %v", err)
		}
		return m
	}
	if got := aRecords(unpack(dpA.ExchangeDNS(buildQuery("cache", dnsmessage.TypeA), "tcp"))); !slices.Equal(got, []string{"10.89.1.4"}) {
		t.Fatalf("dpA DNS cache (tcp) = %v, want [10.89.1.4]", got)
	}
	if got := aRecords(unpack(dpA.ExchangeDNS(buildQuery("example.com", dnsmessage.TypeA), "udp"))); !slices.Equal(got, []string{"192.0.2.1"}) {
		t.Fatalf("dpA DNS example.com = %v, want [192.0.2.1]", got)
	}
	if m := unpack(dpB.ExchangeDNS(buildQuery("example.com", dnsmessage.TypeA), "udp")); m.RCode != dnsmessage.RCodeRefused {
		t.Fatalf("isolated dpB DNS example.com RCode = %v, want REFUSED", m.RCode)
	}
	if got := aRecords(unpack(dpB.ExchangeDNS(buildQuery("api", dnsmessage.TypeA), "udp"))); !slices.Equal(got, []string{"10.89.1.2"}) {
		t.Fatalf("isolated dpB DNS api = %v, want [10.89.1.2]", got)
	}

	// 5. SetAddrs / RevertAddrs / Leave on DirectPeer.
	upd, gen, ok, err := f.SetAddrs("mvm-a", []netip.Prefix{pfx("10.89.1.2/24"), pfx("10.89.3.5/24")})
	if err != nil || !ok || gen == 0 || len(upd.Addresses) != 2 {
		t.Fatalf("SetAddrs direct = (%+v, gen=%d, ok=%v, err=%v)", upd, gen, ok, err)
	}
	if !f.RevertAddrs("mvm-a", gen, []netip.Prefix{pfx("10.89.1.2/24")}) {
		t.Fatal("RevertAddrs direct failed")
	}
	f.Leave("mvm-a")
	if _, ok := dpA.Recv(); ok {
		t.Fatal("dpA.Recv should return ok=false after Leave")
	}
}

func fakeUpstreamWithRCode(t *testing.T, rcode dnsmessage.RCode, ip [4]byte) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Response = true
			m.RCode = rcode
			if rcode == dnsmessage.RCodeSuccess {
				m.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 1},
					Body:   &dnsmessage.AResource{A: ip},
				}}
			}
			out, _ := m.Pack()
			pc.WriteTo(out, a)
		}
	}()
	return pc.LocalAddr().String()
}

func fakeBlackholeUpstream(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := pc.ReadFrom(buf); err != nil {
				return
			}
		}
	}()
	return pc.LocalAddr().String()
}

func fakeRawUpstream(t *testing.T, respond func(req []byte) []byte) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if out := respond(buf[:n]); out != nil {
				pc.WriteTo(out, a)
			}
		}
	}()
	return pc.LocalAddr().String()
}

func buildDNSQuery(name string, typ dnsmessage.Type, class dnsmessage.Class) ([]byte, dnsmessage.Question) {
	q := dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: typ, Class: class}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 77, RecursionDesired: true})
	_ = b.StartQuestions()
	_ = b.Question(q)
	raw, _ := b.Finish()
	return raw, q
}

func TestUpstreamsFailoverOnServfailAndRefused(t *testing.T) {
	servfailSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeServerFailure, [4]byte{})
	refusedSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeRefused, [4]byte{})
	goodSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeSuccess, [4]byte{198, 51, 100, 7})

	f := New(t.Logf)
	f.up.discover = func() upstreamConfig {
		return upstreamConfig{global: []string{servfailSrv, refusedSrv, goodSrv}}
	}
	t.Cleanup(f.Close)

	_, dnsAddr, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := aRecords(query(t, dnsAddr, "udp", "example.com", dnsmessage.TypeA))
	if !slices.Equal(got, []string{"198.51.100.7"}) {
		t.Fatalf("failover A records = %v, want [198.51.100.7]", got)
	}
}

func TestUpstreamsFailoverOnMalformedResponse(t *testing.T) {
	// Echoes the query back (QR=0, not a response).
	queryEchoSrv := fakeRawUpstream(t, func(req []byte) []byte {
		return append([]byte(nil), req...)
	})
	// Valid header with QR=1, QDCOUNT=1, TC=0, but truncated before question bytes.
	truncatedSrv := fakeRawUpstream(t, func(req []byte) []byte {
		if len(req) < 12 {
			return nil
		}
		out := make([]byte, 12)
		out[0], out[1] = req[0], req[1]
		out[2] = 0x81 // QR=1, RD=1, TC=0
		out[3] = 0x80 // RA=1, NOERROR
		out[5] = 0x01 // QDCOUNT=1, missing question section
		return out
	})
	// Valid header and question, but A answer has invalid 3-byte RDATA.
	badARDataSrv := fakeRawUpstream(t, func(req []byte) []byte {
		var m dnsmessage.Message
		if m.Unpack(req) != nil || len(m.Questions) == 0 {
			return nil
		}
		m.Response = true
		m.RCode = dnsmessage.RCodeSuccess
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 1},
			Body:   &dnsmessage.UnknownResource{Type: dnsmessage.TypeA, Data: []byte{198, 51, 100}},
		}}
		out, _ := m.Pack()
		return out
	})
	goodSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeSuccess, [4]byte{198, 51, 100, 9})

	f := New(t.Logf)
	f.up.discover = func() upstreamConfig {
		return upstreamConfig{global: []string{queryEchoSrv, truncatedSrv, badARDataSrv, goodSrv}}
	}
	t.Cleanup(f.Close)

	_, dnsAddr, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := aRecords(query(t, dnsAddr, "udp", "example.com", dnsmessage.TypeA))
	if !slices.Equal(got, []string{"198.51.100.9"}) {
		t.Fatalf("malformed failover A records = %v, want [198.51.100.9]", got)
	}

	// Mismatched response ID must be rejected (covers TCP exchangeWith as well).
	qRaw, _ := buildDNSQuery("example.com.", dnsmessage.TypeA, dnsmessage.ClassINET)
	var resp dnsmessage.Message
	if err := resp.Unpack(qRaw); err != nil {
		t.Fatal(err)
	}
	resp.ID++
	resp.Response = true
	badIDWire, err := resp.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dnsResponseRCode(badIDWire, 77); ok {
		t.Fatal("dnsResponseRCode accepted response with mismatched ID")
	}
}

func TestUpstreamsFallbackToSystemResolverWhenAllFail(t *testing.T) {
	servfailSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeServerFailure, [4]byte{})
	refusedSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeRefused, [4]byte{})

	f := New(t.Logf)
	f.up.discover = func() upstreamConfig {
		return upstreamConfig{global: []string{servfailSrv}}
	}
	f.up.system = func(_ context.Context, q []byte, question dnsmessage.Question) ([]byte, error) {
		var p dnsmessage.Parser
		h, err := p.Start(q)
		if err != nil {
			return nil, err
		}
		return local(h, question, []netip.Addr{addr("203.0.113.42")}), nil
	}
	t.Cleanup(f.Close)

	_, dnsAddr, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := aRecords(query(t, dnsAddr, "udp", "example.com", dnsmessage.TypeA))
	if !slices.Equal(got, []string{"203.0.113.42"}) {
		t.Fatalf("system fallback A records = %v, want [203.0.113.42]", got)
	}
	// Non-A/AAAA queries must preserve the upstream SERVFAIL rather than
	// synthesizing NOTIMP from systemAnswer.
	if m := query(t, dnsAddr, "udp", "example.com", dnsmessage.TypeTXT); m.RCode != dnsmessage.RCodeServerFailure {
		t.Fatalf("TXT RCode when upstream fails = %v, want SERVFAIL", m.RCode)
	}

	// Non-IN classes (e.g. CH A) must not fall back to systemAnswer and
	// fabricate IN A records; preserve the upstream REFUSED response.
	upChaos := &upstreams{
		discover: func() upstreamConfig { return upstreamConfig{global: []string{refusedSrv}} },
		system: func(context.Context, []byte, dnsmessage.Question) ([]byte, error) {
			t.Fatal("system fallback must not run for non-IN queries")
			return nil, nil
		},
	}
	t.Cleanup(upChaos.close)
	qRaw, q := buildDNSQuery("version.bind.", dnsmessage.TypeA, dnsmessage.ClassCHAOS)
	out, err := upChaos.exchange(context.Background(), qRaw, "udp", q)
	if err != nil {
		t.Fatalf("CH A exchange: %v", err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack CH A: %v", err)
	}
	if m.RCode != dnsmessage.RCodeRefused || len(m.Answers) != 0 {
		t.Fatalf("CH A response = (%v, %d answers), want REFUSED with 0 answers", m.RCode, len(m.Answers))
	}
}

func TestSystemAnswerAAAANodataAndAbsoluteName(t *testing.T) {
	var seenNetwork, seenHost string
	ipv4OnlyLookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		seenNetwork, seenHost = network, host
		return []netip.Addr{
			netip.MustParseAddr("::ffff:192.0.2.10"), // v4-mapped must unmap cleanly
		}, nil
	}

	// AAAA on an IPv4-only name must return NOERROR with 0 answers (NODATA),
	// never NXDOMAIN or SERVFAIL, and must preserve the trailing dot.
	qAAAA, questionAAAA := buildDNSQuery("github.com.", dnsmessage.TypeAAAA, dnsmessage.ClassINET)
	out, err := systemAnswerWith(context.Background(), qAAAA, questionAAAA, ipv4OnlyLookup)
	if err != nil {
		t.Fatalf("systemAnswerWith AAAA: %v", err)
	}
	if seenNetwork != "ip" || seenHost != "github.com." {
		t.Fatalf("lookup called with (%q, %q), want (\"ip\", \"github.com.\")", seenNetwork, seenHost)
	}
	var m dnsmessage.Message
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack AAAA: %v", err)
	}
	if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 {
		t.Fatalf("AAAA on IPv4-only host = (%v, %d answers), want NOERROR NODATA", m.RCode, len(m.Answers))
	}

	// A on the same v4-mapped result must return the unmapped IPv4 address.
	qA, questionA := buildDNSQuery("github.com.", dnsmessage.TypeA, dnsmessage.ClassINET)
	out, err = systemAnswerWith(context.Background(), qA, questionA, ipv4OnlyLookup)
	if err != nil {
		t.Fatalf("systemAnswerWith A: %v", err)
	}
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack A: %v", err)
	}
	if got := aRecords(m); !slices.Equal(got, []string{"192.0.2.10"}) {
		t.Fatalf("A records = %v, want [192.0.2.10]", got)
	}

	// Truly non-existent host returns NXDOMAIN.
	notFoundLookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "missing.invalid.", IsNotFound: true}
	}
	qMissing, questionMissing := buildDNSQuery("missing.invalid.", dnsmessage.TypeAAAA, dnsmessage.ClassINET)
	out, err = systemAnswerWith(context.Background(), qMissing, questionMissing, notFoundLookup)
	if err != nil {
		t.Fatalf("systemAnswerWith NXDOMAIN: %v", err)
	}
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack NXDOMAIN: %v", err)
	}
	if m.RCode != dnsmessage.RCodeNameError {
		t.Fatalf("missing host RCode = %v, want NXDOMAIN", m.RCode)
	}

	// Root "." returns empty NOERROR without calling lookup with ".".
	qRoot, questionRoot := buildDNSQuery(".", dnsmessage.TypeA, dnsmessage.ClassINET)
	out, err = systemAnswerWith(context.Background(), qRoot, questionRoot, func(context.Context, string, string) ([]netip.Addr, error) {
		t.Fatal("lookup must not be called for root '.'")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("systemAnswerWith root: %v", err)
	}
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack root: %v", err)
	}
	if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 {
		t.Fatalf("root A = (%v, %d answers), want NOERROR NODATA", m.RCode, len(m.Answers))
	}

	// Non-IN class returns NOTIMP directly rather than synthesizing IN answers.
	qChaos, questionChaos := buildDNSQuery("version.bind.", dnsmessage.TypeA, dnsmessage.ClassCHAOS)
	out, err = systemAnswerWith(context.Background(), qChaos, questionChaos, ipv4OnlyLookup)
	if err != nil {
		t.Fatalf("systemAnswerWith CH A: %v", err)
	}
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack CH A: %v", err)
	}
	if m.RCode != dnsmessage.RCodeNotImplemented {
		t.Fatalf("CH A RCode = %v, want NOTIMP", m.RCode)
	}
}

func TestUpstreamsSplitDNSRouting(t *testing.T) {
	globalSrv := fakeRawUpstream(t, func(req []byte) []byte {
		var m dnsmessage.Message
		if m.Unpack(req) != nil {
			return nil
		}
		m.Response = true
		if strings.HasSuffix(strings.ToLower(m.Questions[0].Name.String()), "corp.test.") {
			m.RCode = dnsmessage.RCodeNameError
		} else {
			m.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 1},
				Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}},
			}}
		}
		out, _ := m.Pack()
		return out
	})
	corpSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeSuccess, [4]byte{10, 50, 0, 5})

	f := New(t.Logf)
	f.up.discover = func() upstreamConfig {
		return upstreamConfig{
			global:  []string{globalSrv},
			domains: []domainServers{{domain: "corp.test", servers: []string{corpSrv}}},
		}
	}
	t.Cleanup(f.Close)

	_, dnsAddr, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := aRecords(query(t, dnsAddr, "udp", "db.corp.test", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.50.0.5"}) {
		t.Fatalf("split-DNS db.corp.test = %v, want [10.50.0.5]", got)
	}
	if got := aRecords(query(t, dnsAddr, "udp", "example.com", dnsmessage.TypeA)); !slices.Equal(got, []string{"192.0.2.1"}) {
		t.Fatalf("global example.com = %v, want [192.0.2.1]", got)
	}

	// When a domain-scoped resolver fails (SERVFAIL), the private QNAME must
	// never leak to global resolvers or pick up their NXDOMAIN.
	var globalHits int
	var globalMu sync.Mutex
	leakedGlobalSrv := fakeRawUpstream(t, func(req []byte) []byte {
		globalMu.Lock()
		globalHits++
		globalMu.Unlock()
		var m dnsmessage.Message
		if m.Unpack(req) != nil {
			return nil
		}
		m.Response = true
		m.RCode = dnsmessage.RCodeNameError
		out, _ := m.Pack()
		return out
	})
	failingCorpSrv := fakeUpstreamWithRCode(t, dnsmessage.RCodeServerFailure, [4]byte{})
	upScopedFail := &upstreams{
		discover: func() upstreamConfig {
			return upstreamConfig{
				global:  []string{leakedGlobalSrv},
				domains: []domainServers{{domain: "corp.test", servers: []string{failingCorpSrv}}},
			}
		},
		system: func(context.Context, []byte, dnsmessage.Question) ([]byte, error) {
			return nil, errors.New("system resolver unavailable")
		},
	}
	t.Cleanup(upScopedFail.close)
	qRaw, q := buildDNSQuery("payroll.corp.test.", dnsmessage.TypeA, dnsmessage.ClassINET)
	out, err := upScopedFail.exchange(context.Background(), qRaw, "udp", q)
	if err != nil {
		t.Fatalf("scoped SERVFAIL exchange: %v", err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack scoped SERVFAIL: %v", err)
	}
	if m.RCode != dnsmessage.RCodeServerFailure {
		t.Fatalf("scoped SERVFAIL RCode = %v, want SERVFAIL (not global NXDOMAIN)", m.RCode)
	}
	globalMu.Lock()
	hits := globalHits
	globalMu.Unlock()
	if hits != 0 {
		t.Fatalf("private QNAME leaked to global resolver %d times, want 0", hits)
	}
}

func TestUpstreamsTimeoutBudgetReachesLaterServerAndFallback(t *testing.T) {
	black1 := fakeBlackholeUpstream(t)
	black2 := fakeBlackholeUpstream(t)
	black3 := fakeBlackholeUpstream(t)
	good := fakeUpstreamWithRCode(t, dnsmessage.RCodeSuccess, [4]byte{198, 51, 100, 8})

	// 1. With 3 unresponsive servers ahead of a healthy 4th server, per-server
	// timeout slicing reaches the 4th server well within the 5s answerDNS budget.
	f := New(t.Logf)
	f.up.discover = func() upstreamConfig {
		return upstreamConfig{global: []string{black1, black2, black3, good}}
	}
	t.Cleanup(f.Close)

	_, dnsAddr, err := f.Join("c1", []netip.Prefix{pfx("10.89.1.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := aRecords(query(t, dnsAddr, "udp", "example.com", dnsmessage.TypeA)); !slices.Equal(got, []string{"198.51.100.8"}) {
		t.Fatalf("4th server after 3 blackholes = %v, want [198.51.100.8]", got)
	}

	// 2. When all configured upstreams time out, systemAnswer still receives a
	// live context with reserved budget instead of DeadlineExceeded.
	var fallbackRemaining time.Duration
	up := &upstreams{
		discover: func() upstreamConfig {
			return upstreamConfig{global: []string{black1, black2, black3}}
		},
		system: func(ctx context.Context, q []byte, question dnsmessage.Question) ([]byte, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if dl, ok := ctx.Deadline(); ok {
				fallbackRemaining = time.Until(dl)
			}
			var p dnsmessage.Parser
			h, err := p.Start(q)
			if err != nil {
				return nil, err
			}
			return local(h, question, []netip.Addr{addr("203.0.113.99")}), nil
		},
	}
	t.Cleanup(up.close)

	qRaw, q := buildDNSQuery("example.com.", dnsmessage.TypeA, dnsmessage.ClassINET)
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	out, err := up.exchange(ctx, qRaw, "udp", q)
	if err != nil {
		t.Fatalf("exchange with all blackholes failed: %v", err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(out); err != nil {
		t.Fatalf("unpack fallback: %v", err)
	}
	if got := aRecords(m); !slices.Equal(got, []string{"203.0.113.99"}) {
		t.Fatalf("fallback after all blackholes = %v, want [203.0.113.99]", got)
	}
	if fallbackRemaining < 100*time.Millisecond {
		t.Fatalf("reserved fallback budget too small: %v", fallbackRemaining)
	}
}

func TestUpstreamsStaleWhileRevalidateAndEmptyRecovery(t *testing.T) {
	var (
		mu      sync.Mutex
		now     = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		calls   int
		started = make(chan struct{}, 1)
		release = make(chan struct{})
	)
	getNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	// 1. Stale-while-revalidate: expired non-empty cache returns stale servers
	// immediately while refreshing asynchronously in the background.
	up := &upstreams{
		now: getNow,
		discover: func() upstreamConfig {
			mu.Lock()
			calls++
			c := calls
			mu.Unlock()
			if c == 1 {
				return upstreamConfig{global: []string{"1.1.1.1:53"}}
			}
			started <- struct{}{}
			<-release
			return upstreamConfig{global: []string{"8.8.8.8:53"}}
		},
	}
	t.Cleanup(up.close)
	var releaseOnce sync.Once
	releaseRefresh := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRefresh)

	if got := up.current().global; !slices.Equal(got, []string{"1.1.1.1:53"}) {
		t.Fatalf("initial current = %v", got)
	}
	advance(upstreamsTTL + time.Second)
	// Must return stale list immediately without blocking on `release`.
	if got := up.current().global; !slices.Equal(got, []string{"1.1.1.1:53"}) {
		t.Fatalf("stale current = %v, want [1.1.1.1:53]", got)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("async refresh did not start")
	}
	releaseRefresh()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if slices.Equal(up.current().global, []string{"8.8.8.8:53"}) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := up.current().global; !slices.Equal(got, []string{"8.8.8.8:53"}) {
		t.Fatalf("refreshed current = %v, want [8.8.8.8:53]", got)
	}

	// 2. Transiently empty discovery is cached for the short retry TTL (avoiding
	// repeated scutil calls while offline) and recovers promptly once TTL elapses.
	var emptyCalls int
	upEmpty := &upstreams{
		now: getNow,
		discover: func() upstreamConfig {
			emptyCalls++
			if emptyCalls == 1 {
				return upstreamConfig{}
			}
			return upstreamConfig{global: []string{"9.9.9.9:53"}}
		},
	}
	t.Cleanup(upEmpty.close)

	if !upEmpty.current().empty() {
		t.Fatal("expected initial empty config")
	}
	if !upEmpty.current().empty() || emptyCalls != 1 {
		t.Fatalf("empty discovery should stay cached within short TTL: calls=%d", emptyCalls)
	}
	advance(upstreamsEmptyTTL + 100*time.Millisecond)
	if got := upEmpty.current().global; !slices.Equal(got, []string{"9.9.9.9:53"}) {
		t.Fatalf("empty config stayed cached past short retry TTL: %v", got)
	}

	// 3. A partial refresh (e.g. macOS scutil --dns timeout) must preserve the
	// existing split-DNS config and schedule a short retry instead of wiping
	// domains for 30s.
	var partialCalls int
	var partialMu sync.Mutex
	upPartial := &upstreams{
		now: getNow,
		discover: func() upstreamConfig {
			partialMu.Lock()
			partialCalls++
			c := partialCalls
			partialMu.Unlock()
			switch c {
			case 1:
				return upstreamConfig{
					global:  []string{"1.1.1.1:53"},
					domains: []domainServers{{domain: "corp.test", servers: []string{"10.10.10.10:53"}}},
				}
			case 2:
				return upstreamConfig{global: []string{"1.1.1.1:53"}, partial: true}
			default:
				return upstreamConfig{
					global:  []string{"1.1.1.1:53"},
					domains: []domainServers{{domain: "corp.test", servers: []string{"10.20.20.20:53"}}},
				}
			}
		},
	}
	t.Cleanup(upPartial.close)

	if got := upPartial.current().serversFor("db.corp.test."); !slices.Equal(got, []string{"10.10.10.10:53"}) {
		t.Fatalf("initial split-DNS = %v", got)
	}
	advance(upstreamsTTL + time.Second)
	_ = upPartial.current()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		partialMu.Lock()
		c := partialCalls
		partialMu.Unlock()
		if c >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := upPartial.current().serversFor("db.corp.test."); !slices.Equal(got, []string{"10.10.10.10:53"}) {
		t.Fatalf("partial refresh wiped split-DNS config: %v", got)
	}
	advance(upstreamsEmptyTTL + 100*time.Millisecond)
	_ = upPartial.current()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if slices.Equal(upPartial.current().serversFor("db.corp.test."), []string{"10.20.20.20:53"}) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := upPartial.current().serversFor("db.corp.test."); !slices.Equal(got, []string{"10.20.20.20:53"}) {
		t.Fatalf("split-DNS did not recover after short retry: %v", got)
	}

	// 4. close() cancels and waits for an in-flight synchronous cold discovery.
	syncStarted := make(chan struct{})
	syncCanceled := make(chan struct{})
	upSync := &upstreams{
		discoverCtx: func(ctx context.Context) upstreamConfig {
			close(syncStarted)
			<-ctx.Done()
			close(syncCanceled)
			return upstreamConfig{global: []string{"1.1.1.1:53"}}
		},
	}
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		_ = upSync.current()
	}()
	select {
	case <-syncStarted:
	case <-time.After(time.Second):
		t.Fatal("sync discovery did not start")
	}
	upSync.close()
	select {
	case <-syncCanceled:
	default:
		t.Fatal("close() returned before cancelling in-flight sync discovery")
	}
	select {
	case <-syncDone:
	case <-time.After(time.Second):
		t.Fatal("sync discovery goroutine did not exit after close()")
	}
}
