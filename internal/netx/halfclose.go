package netx

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultDrainTimeout bounds how long GracefulCloseConn waits for unread
	// client bytes after CloseWrite before closing the socket.
	DefaultDrainTimeout = 250 * time.Millisecond
	// DefaultDrainMaxBytes bounds unread bytes drained after CloseWrite.
	DefaultDrainMaxBytes = 64 * 1024
)

// CloseWrite half-closes c's write side if supported, otherwise closes c.
func CloseWrite(c net.Conn) {
	if c == nil {
		return
	}
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// GracefulCloseConn sends a write half-close (FIN), briefly drains unread bytes
// from r (or c when r is nil) so loopback TCP sockets do not emit a TCP RST
// that discards buffered response frames, and then closes c.
func GracefulCloseConn(c net.Conn, r io.Reader) {
	if c == nil {
		return
	}
	CloseWrite(c)
	if r == nil {
		r = c
	}
	_ = c.SetReadDeadline(time.Now().Add(DefaultDrainTimeout))
	_, _ = io.Copy(io.Discard, io.LimitReader(r, DefaultDrainMaxBytes))
	_ = c.Close()
}

// PipeHalfClose bidirectionally copies between client and backend with
// half-close propagation, peer-close detection on silent half-closed streams,
// and bounded client drain before close to prevent TCP RST data loss.
// Returns total bytes transferred in both directions.
func PipeHalfClose(client net.Conn, clientReader io.Reader, backend net.Conn, backendReader io.Reader) int64 {
	if clientReader == nil {
		clientReader = client
	}
	if backendReader == nil {
		backendReader = backend
	}

	clientDone := make(chan struct{})
	backendDone := make(chan struct{})
	var clientEOF atomic.Bool
	var n1, n2 int64
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(clientDone)
		var err error
		n1, err = io.Copy(backend, clientReader)
		if err != nil {
			_ = backend.Close()
			return
		}
		clientEOF.Store(true)
		CloseWrite(backend)
		if WaitPeerClose(client, backendDone) {
			_ = backend.Close()
		}
	}()
	go func() {
		defer wg.Done()
		n2, _ = io.Copy(client, backendReader)
		CloseWrite(client)
		close(backendDone)
		_ = backend.Close()
		// Unblock clientReader.Read() immediately so goroutine 1 exits cleanly,
		// then drain any unread client bytes with a fresh bounded deadline if
		// client has not already reached EOF.
		_ = client.SetReadDeadline(time.Now())
		<-clientDone
		if !clientEOF.Load() {
			_ = client.SetReadDeadline(time.Now().Add(DefaultDrainTimeout))
			_, _ = io.Copy(io.Discard, io.LimitReader(clientReader, DefaultDrainMaxBytes))
		}
		_ = client.Close()
	}()
	wg.Wait()
	return n1 + n2
}
