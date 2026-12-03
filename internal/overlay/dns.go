package overlay

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// dnsServer answers one container's DNS queries, which its sandbox's DNS
// relay sends from the host (rungv -host-dns). It answers the names of the
// containers that share a network with it, and passes every other query
// to the host's resolvers, as Docker's embedded DNS server does.
type dnsServer struct {
	addr         netip.AddrPort
	udp          net.PacketConn
	tcp          net.Listener
	resolve      func(name string) []netip.Addr
	up           *upstreams // nil refuses other names
	transientErr func(error) bool
	wg           sync.WaitGroup
}

const answerTTL = 10

func startDNS(resolve func(string) []netip.Addr, up *upstreams) (*dnsServer, error) {
	var lastErr error
	for range 16 {
		udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		if sc, ok := udp.(syscall.Conn); ok {
			disableUDPConnReset(sc)
		}
		port := udp.LocalAddr().(*net.UDPAddr).Port
		tcp, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			udp.Close()
			lastErr = err
			continue
		}
		s := &dnsServer{
			addr:    netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(port)),
			udp:     udp,
			tcp:     tcp,
			resolve: resolve,
			up:      up,
		}
		s.wg.Add(2)
		go s.serveUDP()
		go s.serveTCP()
		return s, nil
	}
	return nil, lastErr
}

func (s *dnsServer) close() {
	s.udp.Close()
	s.tcp.Close()
	s.wg.Wait()
}

func (s *dnsServer) isTransient(err error) bool {
	if s.transientErr != nil {
		return s.transientErr(err)
	}
	return isPlatformTransientUDPErr(err)
}

const maxConcurrentUDPQueries = 64

func (s *dnsServer) serveUDP() {
	defer s.wg.Done()
	buf := make([]byte, 65535)
	sem := make(chan struct{}, maxConcurrentUDPQueries)
	for {
		n, addr, err := s.udp.ReadFrom(buf)
		if err != nil {
			if s.isTransient(err) {
				continue
			}
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			continue
		}
		q := append([]byte(nil), buf[:n]...)
		s.wg.Go(func() {
			defer func() { <-sem }()
			if out := s.answer(q, "udp"); out != nil {
				s.udp.WriteTo(out, addr)
			}
		})
	}
}

func (s *dnsServer) serveTCP() {
	defer s.wg.Done()
	for {
		c, err := s.tcp.Accept()
		if err != nil {
			return
		}
		s.wg.Go(func() {
			defer c.Close()
			for {
				c.SetDeadline(time.Now().Add(10 * time.Second))
				var l [2]byte
				if _, err := io.ReadFull(c, l[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(l[:]))
				if _, err := io.ReadFull(c, q); err != nil {
					return
				}
				out := s.answer(q, "tcp")
				if out == nil {
					return
				}
				binary.BigEndian.PutUint16(l[:], uint16(len(out)))
				if _, err := c.Write(append(l[:], out...)); err != nil {
					return
				}
			}
		})
	}
}

// answer returns the response to the query q, or nil to drop it.
func (s *dnsServer) answer(q []byte, network string) []byte {
	return answerDNS(q, network, s.resolve, s.up)
}

func answerDNS(q []byte, network string, resolve func(string) []netip.Addr, up *upstreams) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(q)
	if err != nil {
		return nil
	}
	question, err := p.Question()
	if err != nil {
		return nil
	}
	if h.Response {
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(question.Name.String(), "."))
	if addrs := resolve(name); len(addrs) > 0 {
		return local(h, question, addrs)
	}
	if up == nil {
		return failure(h, question, dnsmessage.RCodeRefused)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dnsQueryTimeout)
	defer cancel()
	out, err := up.exchange(ctx, q, network, question)
	if err != nil {
		return failure(h, question, dnsmessage.RCodeServerFailure)
	}
	return out
}

// local answers a name of the containers' own: A records for addresses,
// and an empty answer for other types, which tells resolvers the name
// exists so they do not ask on.
func local(h dnsmessage.Header, q dnsmessage.Question, addrs []netip.Addr) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 h.ID,
		Response:           true,
		Authoritative:      true,
		RecursionDesired:   h.RecursionDesired,
		RecursionAvailable: true,
	})
	b.EnableCompression()
	if b.StartQuestions() != nil || b.Question(q) != nil || b.StartAnswers() != nil {
		return nil
	}
	if q.Type == dnsmessage.TypeA && q.Class == dnsmessage.ClassINET {
		for _, a := range addrs {
			if !a.Is4() {
				continue
			}
			rh := dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: answerTTL}
			if b.AResource(rh, dnsmessage.AResource{A: a.As4()}) != nil {
				return nil
			}
		}
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}

func failure(h dnsmessage.Header, q dnsmessage.Question, rcode dnsmessage.RCode) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 h.ID,
		Response:           true,
		RecursionDesired:   h.RecursionDesired,
		RecursionAvailable: true,
		RCode:              rcode,
	})
	if b.StartQuestions() != nil || b.Question(q) != nil {
		return nil
	}
	out, _ := b.Finish()
	return out
}

// domainServers pairs a normalized lowercase domain suffix (without leading or
// trailing dots, e.g. "corp.test") with its upstream DNS servers (host:port).
type domainServers struct {
	domain  string
	servers []string
}

// upstreamConfig holds the host's discovered DNS configuration: global
// fallback servers and optional domain-scoped split-DNS servers (such as macOS
// `scutil --dns` domain blocks).
type upstreamConfig struct {
	global  []string
	domains []domainServers
	// partial is true when primary discovery (e.g. macOS `scutil --dns`) failed
	// and only fallback sources such as /etc/resolv.conf were read.
	partial bool
}

func (c upstreamConfig) empty() bool {
	return len(c.global) == 0 && len(c.domains) == 0
}

// serversFor returns the ordered, deduplicated upstream servers for qname.
// When one or more domain-scoped resolvers match qname, only the servers for
// the longest matching domain suffix are returned — matching macOS resolver(5)
// so private names never leak to global resolvers or pick up false NXDOMAIN
// responses when a VPN resolver is degraded. Otherwise, global resolvers are
// returned.
func (c upstreamConfig) serversFor(qname string) []string {
	if len(c.domains) == 0 {
		return c.global
	}
	name := strings.ToLower(strings.TrimSuffix(qname, "."))
	if name == "" {
		return c.global
	}
	var matched []domainServers
	for _, d := range c.domains {
		if matchesDomain(name, d.domain) {
			matched = append(matched, d)
		}
	}
	if len(matched) == 0 {
		return c.global
	}
	slices.SortStableFunc(matched, func(a, b domainServers) int {
		return len(b.domain) - len(a.domain)
	})
	longest := len(matched[0].domain)
	lists := make([][]string, 0, len(matched))
	for _, d := range matched {
		if len(d.domain) != longest {
			break
		}
		lists = append(lists, d.servers)
	}
	return mergeDNSServers(lists...)
}

func matchesDomain(name, domain string) bool {
	if name == "" || domain == "" {
		return false
	}
	if name == domain {
		return true
	}
	return len(name) > len(domain) &&
		name[len(name)-len(domain)-1] == '.' &&
		strings.HasSuffix(name, domain)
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

// upstreams are the host's DNS servers, read again now and then so a
// change of network reaches the containers.
type upstreams struct {
	mu         sync.Mutex
	discoverMu sync.Mutex
	wg         sync.WaitGroup
	cfg        upstreamConfig
	read       time.Time
	retryShort bool
	refreshing bool
	closed     bool
	ctx        context.Context
	cancel     context.CancelFunc
	// discover returns the host's DNS config; tests replace it.
	discover func() upstreamConfig
	// discoverCtx is the context-aware discovery function used in production
	// when discover is nil so close() can cancel in-flight scutil calls.
	discoverCtx func(context.Context) upstreamConfig
	// system resolves A/AAAA queries via the host OS when no upstream succeeds;
	// nil uses systemAnswer.
	system func(ctx context.Context, q []byte, question dnsmessage.Question) ([]byte, error)
	// now returns the current time; nil uses time.Now.
	now func() time.Time
}

const (
	upstreamsTTL          = 30 * time.Second
	upstreamsEmptyTTL     = 1 * time.Second
	dnsQueryTimeout       = 5 * time.Second
	dnsFallbackReserve    = 1500 * time.Millisecond
	dnsPerServerTimeout   = 1500 * time.Millisecond
	dnsDefaultDialTimeout = 2 * time.Second
)

func (u *upstreams) nowTime() time.Time {
	if u.now != nil {
		return u.now()
	}
	return time.Now()
}

func (u *upstreams) closeCtxLocked() context.Context {
	if u.ctx == nil {
		u.ctx, u.cancel = context.WithCancel(context.Background())
		if u.closed {
			u.cancel()
		}
	}
	return u.ctx
}

func (u *upstreams) ttlLocked() time.Duration {
	if u.cfg.empty() || u.cfg.partial || u.retryShort {
		return upstreamsEmptyTTL
	}
	return upstreamsTTL
}

func (u *upstreams) discoverFnLocked() func(context.Context) upstreamConfig {
	if u.discover != nil {
		fn := u.discover
		return func(context.Context) upstreamConfig { return fn() }
	}
	return u.discoverCtx
}

func (u *upstreams) storeLocked(cfg upstreamConfig, now time.Time) upstreamConfig {
	if u.closed {
		return u.cfg
	}
	// Preserve an existing healthy config if a refresh transiently returned
	// empty or partial (e.g. macOS scutil --dns timed out), and retry quickly.
	if !u.cfg.empty() && (cfg.empty() || cfg.partial) {
		u.read = now
		u.retryShort = true
		return u.cfg
	}
	u.cfg = cfg
	u.read = now
	u.retryShort = cfg.empty() || cfg.partial
	return u.cfg
}

func (u *upstreams) close() {
	u.mu.Lock()
	u.closed = true
	cancel := u.cancel
	u.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	u.wg.Wait()
}

func (u *upstreams) refreshAsync(ctx context.Context, discover func(context.Context) upstreamConfig) {
	defer u.wg.Done()
	defer func() {
		u.mu.Lock()
		u.refreshing = false
		u.mu.Unlock()
	}()
	u.discoverMu.Lock()
	defer u.discoverMu.Unlock()
	if discover == nil || ctx.Err() != nil {
		return
	}
	cfg := discover(ctx)
	now := u.nowTime()
	u.mu.Lock()
	u.storeLocked(cfg, now)
	u.mu.Unlock()
}

func (u *upstreams) current() upstreamConfig {
	now := u.nowTime()
	u.mu.Lock()
	if u.closed {
		cfg := u.cfg
		u.mu.Unlock()
		return cfg
	}
	if !u.read.IsZero() {
		if now.Sub(u.read) <= u.ttlLocked() {
			cfg := u.cfg
			u.mu.Unlock()
			return cfg
		}
		// Stale-while-revalidate: when we already have a non-empty config,
		// return it immediately and refresh asynchronously in one goroutine so
		// concurrent queries do not stall behind `scutil --dns`.
		if !u.cfg.empty() {
			cfg := u.cfg
			if !u.refreshing {
				if discover := u.discoverFnLocked(); discover != nil {
					u.refreshing = true
					ctx := u.closeCtxLocked()
					u.wg.Add(1)
					go u.refreshAsync(ctx, discover)
				}
			}
			u.mu.Unlock()
			return cfg
		}
	}
	// Track synchronous discovery with wg while holding u.mu and !u.closed so
	// close() cancels and waits for in-flight cold discoveries too.
	u.wg.Add(1)
	ctx := u.closeCtxLocked()
	u.mu.Unlock()
	defer u.wg.Done()

	u.discoverMu.Lock()
	defer u.discoverMu.Unlock()

	now = u.nowTime()
	u.mu.Lock()
	if u.closed {
		cfg := u.cfg
		u.mu.Unlock()
		return cfg
	}
	if !u.read.IsZero() && now.Sub(u.read) <= u.ttlLocked() {
		cfg := u.cfg
		u.mu.Unlock()
		return cfg
	}
	discover := u.discoverFnLocked()
	u.mu.Unlock()

	var cfg upstreamConfig
	if discover != nil && ctx.Err() == nil {
		cfg = discover(ctx)
	}
	now = u.nowTime()

	u.mu.Lock()
	res := u.storeLocked(cfg, now)
	u.mu.Unlock()
	return res
}

// exchange sends q to the matching upstream servers in turn, failing over when
// a server errors, returns a malformed response, or returns SERVFAIL/REFUSED.
// When no configured server returns a usable answer, IN A and IN AAAA queries
// fall back to the host system resolver using a reserved slice of ctx's budget.
func (u *upstreams) exchange(ctx context.Context, q []byte, network string, question dnsmessage.Question) ([]byte, error) {
	servers := u.current().serversFor(question.Name.String())
	canFallback := question.Class == dnsmessage.ClassINET &&
		(question.Type == dnsmessage.TypeA || question.Type == dnsmessage.TypeAAAA)

	var qID uint16
	if len(q) >= 2 {
		qID = binary.BigEndian.Uint16(q[:2])
	}

	var (
		lastErr          error = errors.New("no DNS servers")
		failedResp       []byte
		upstreamDeadline time.Time
		hasDeadline      bool
	)
	if dl, ok := ctx.Deadline(); ok {
		hasDeadline = true
		upstreamDeadline = dl
		if canFallback && len(servers) > 0 {
			totalLeft := time.Until(dl)
			reserve := dnsFallbackReserve
			if totalLeft <= 0 {
				reserve = 0
			} else if totalLeft < 2*reserve {
				reserve = totalLeft / 3
			}
			upstreamDeadline = dl.Add(-reserve)
		}
	}

	for i, srv := range servers {
		perServer := dnsPerServerTimeout
		if hasDeadline {
			rem := time.Until(upstreamDeadline)
			if rem <= 0 {
				lastErr = context.DeadlineExceeded
				break
			}
			left := time.Duration(len(servers) - i)
			if share := rem / left; share < perServer {
				perServer = share
			}
		}
		srvCtx, cancel := context.WithTimeout(ctx, perServer)
		out, err := exchangeWith(srvCtx, srv, q, network)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		rcode, ok := dnsResponseRCode(out, qID)
		if !ok {
			lastErr = errors.New("malformed DNS response")
			continue
		}
		// Fail over on SERVFAIL/REFUSED so a degraded supplemental or VPN
		// resolver does not break lookups when a later upstream is healthy.
		// Note that failing over on SERVFAIL can bypass DNSSEC validation
		// errors if a later upstream is non-validating.
		if rcode == dnsmessage.RCodeServerFailure || rcode == dnsmessage.RCodeRefused {
			if failedResp == nil {
				failedResp = out
			}
			continue
		}
		return out, nil
	}
	if len(servers) == 0 || canFallback {
		fallback := u.system
		if fallback == nil {
			fallback = systemAnswer
		}
		if out, err := fallback(ctx, q, question); err == nil {
			return out, nil
		}
	}
	if failedResp != nil {
		return failedResp, nil
	}
	return nil, lastErr
}

func dnsResponseRCode(msg []byte, qID uint16) (dnsmessage.RCode, bool) {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil || !h.Response || h.ID != qID {
		return 0, false
	}
	if !h.Truncated {
		if err := p.SkipAllQuestions(); err != nil {
			return 0, false
		}
		if !validateAnswerSection(&p) {
			return 0, false
		}
		if err := p.SkipAllAuthorities(); err != nil {
			return 0, false
		}
		if err := p.SkipAllAdditionals(); err != nil {
			return 0, false
		}
	}
	return h.RCode, true
}

func validateAnswerSection(p *dnsmessage.Parser) bool {
	for {
		rh, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			return true
		}
		if err != nil {
			return false
		}
		switch {
		case rh.Class == dnsmessage.ClassINET && rh.Type == dnsmessage.TypeA:
			if _, err := p.AResource(); err != nil {
				return false
			}
		case rh.Class == dnsmessage.ClassINET && rh.Type == dnsmessage.TypeAAAA:
			if _, err := p.AAAAResource(); err != nil {
				return false
			}
		default:
			if err := p.SkipAnswer(); err != nil {
				return false
			}
		}
	}
}

func exchangeWith(ctx context.Context, server string, q []byte, network string) ([]byte, error) {
	var d net.Dialer
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, dnsDefaultDialTimeout)
		defer cancel()
	}
	c, err := d.DialContext(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	if network == "tcp" {
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(q)))
		if _, err := c.Write(append(l[:], q...)); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return nil, err
		}
		out := make([]byte, binary.BigEndian.Uint16(l[:]))
		if _, err := io.ReadFull(c, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 12 && buf[0] == q[0] && buf[1] == q[1] {
			return buf[:n], nil
		}
	}
}

// systemAnswer answers an IN A or IN AAAA query with the system resolver, for
// a host whose DNS servers could not be read or all failed.
func systemAnswer(ctx context.Context, q []byte, question dnsmessage.Question) ([]byte, error) {
	return systemAnswerWith(ctx, q, question, net.DefaultResolver.LookupNetIP)
}

func systemAnswerWith(
	ctx context.Context,
	q []byte,
	question dnsmessage.Question,
	lookup func(ctx context.Context, network, host string) ([]netip.Addr, error),
) ([]byte, error) {
	var p dnsmessage.Parser
	h, err := p.Start(q)
	if err != nil {
		return nil, err
	}
	if question.Class != dnsmessage.ClassINET || (question.Type != dnsmessage.TypeA && question.Type != dnsmessage.TypeAAAA) {
		return failure(h, question, dnsmessage.RCodeNotImplemented), nil
	}
	name := question.Name.String()
	var addrs []netip.Addr
	// Root "." has no A/AAAA records; return empty NOERROR (NODATA) without
	// passing "." to the host resolver. For all other names, keep the trailing
	// dot so the host resolver treats the QNAME as absolute and does not append
	// search domains.
	if name != "." {
		// Query "ip" rather than "ip4"/"ip6" so IPv4-only hosts produce empty
		// NOERROR (NODATA) for AAAA queries instead of NXDOMAIN, and v4-mapped
		// addresses do not trigger *net.AddrError (SERVFAIL). Note that Go's
		// net.DNSError.IsNotFound cannot distinguish NXDOMAIN from a name that
		// only has non-address records (e.g. TXT-only) in this fallback path.
		addrs, err = lookup(ctx, "ip", name)
		if err != nil {
			var dnsErr *net.DNSError
			if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
				return failure(h, question, dnsmessage.RCodeNameError), nil
			}
			return nil, err
		}
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 h.ID,
		Response:           true,
		RecursionDesired:   h.RecursionDesired,
		RecursionAvailable: true,
	})
	b.EnableCompression()
	if b.StartQuestions() != nil || b.Question(question) != nil || b.StartAnswers() != nil {
		return nil, errors.New("dns: build")
	}
	for _, a := range addrs {
		a = a.Unmap()
		rh := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 30}
		switch {
		case question.Type == dnsmessage.TypeA && a.Is4():
			rh.Type = dnsmessage.TypeA
			if b.AResource(rh, dnsmessage.AResource{A: a.As4()}) != nil {
				return nil, errors.New("dns: build")
			}
		case question.Type == dnsmessage.TypeAAAA && a.Is6():
			rh.Type = dnsmessage.TypeAAAA
			if b.AAAAResource(rh, dnsmessage.AAAAResource{AAAA: a.As16()}) != nil {
				return nil, errors.New("dns: build")
			}
		}
	}
	return b.Finish()
}
