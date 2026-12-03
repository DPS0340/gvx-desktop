package netx

import (
	"bufio"
	"net"
	"net/http"
	"sync"
	"syscall"
)

// HijackTracker tracks active net.Conn instances (both hijacked ResponseWriter
// connections and explicitly tracked backend connections) so a server or proxy
// Close() can terminate every open bidirectional stream immediately, including
// connections hijacked by wrapped local handlers.
type HijackTracker struct {
	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
}

// NewHijackTracker returns an initialized tracker.
func NewHijackTracker() *HijackTracker {
	return &HijackTracker{conns: map[net.Conn]struct{}{}}
}

// Track registers c and returns a wrapper that automatically untracks c on
// Close. Returns (nil, false) after closing c if CloseAll has already run.
func (t *HijackTracker) Track(c net.Conn) (net.Conn, bool) {
	if c == nil {
		return nil, false
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = c.Close()
		return nil, false
	}
	tc := &trackedConn{Conn: c, tracker: t}
	t.conns[tc] = struct{}{}
	t.mu.Unlock()
	return tc, true
}

// Active returns the number of currently tracked connections.
func (t *HijackTracker) Active() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.conns)
}

// CloseAll marks the tracker closed and closes every tracked connection.
func (t *HijackTracker) CloseAll() {
	t.mu.Lock()
	t.closed = true
	conns := make([]net.Conn, 0, len(t.conns))
	for c := range t.conns {
		conns = append(conns, c)
	}
	clear(t.conns)
	t.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// Reset re-opens a closed tracker (for proxies that restart listeners).
func (t *HijackTracker) Reset() {
	t.mu.Lock()
	t.closed = false
	t.mu.Unlock()
}

func (t *HijackTracker) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

// Wrap wraps w so any Hijack() (direct or via http.NewResponseController)
// registers the returned net.Conn with t.
func (t *HijackTracker) Wrap(w http.ResponseWriter) http.ResponseWriter {
	if t == nil || w == nil {
		return w
	}
	return &hijackTrackingWriter{ResponseWriter: w, tracker: t}
}

type hijackTrackingWriter struct {
	http.ResponseWriter
	tracker *HijackTracker
}

// Unwrap lets http.ResponseController delegate Flush, EnableFullDuplex, and
// deadlines to the underlying ResponseWriter while still calling our Hijack.
func (w *hijackTrackingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Hijack intercepts connection hijacking and wraps the returned net.Conn in a
// trackedConn bound to w.tracker's lifecycle.
func (w *hijackTrackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	tc, ok := w.tracker.Track(conn)
	if !ok {
		return nil, nil, net.ErrClosed
	}
	return tc, rw, nil
}

type trackedConn struct {
	net.Conn
	tracker   *HijackTracker
	closeOnce sync.Once
	closeErr  error
}

func (c *trackedConn) Close() error {
	c.closeOnce.Do(func() {
		c.tracker.untrack(c)
		c.closeErr = c.Conn.Close()
	})
	return c.closeErr
}

// CloseWrite preserves half-close support for the underlying socket.
func (c *trackedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

// SyscallConn preserves syscall.Conn so WaitPeerClose can inspect the
// underlying socket FD through the tracked wrapper.
func (c *trackedConn) SyscallConn() (syscall.RawConn, error) {
	if sc, ok := c.Conn.(syscall.Conn); ok {
		return sc.SyscallConn()
	}
	return nil, syscall.EINVAL
}
