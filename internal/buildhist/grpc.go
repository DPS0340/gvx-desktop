// Package buildhist reads the build history a BuildKit daemon keeps: the
// records of its builds, their steps and logs, and their traces. It speaks
// to the daemon's control socket itself, over gRPC, with the few messages
// it needs read and written by hand, so that the app takes on neither the
// gRPC nor the BuildKit modules for it.
package buildhist

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
)

// Dialer opens a connection to a BuildKit daemon's control socket.
type Dialer func(ctx context.Context) (net.Conn, error)

// Client calls a BuildKit daemon over the connections its Dialer opens.
type Client struct {
	hc *http.Client
}

// NewClient is a Client of the daemon dial reaches.
func NewClient(dial Dialer) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		Protocols:   new(http.Protocols),
		// The daemon is on a socket of this computer: nothing to proxy.
		Proxy: nil,
	}
	// gRPC without TLS is HTTP/2 from the first byte.
	tr.Protocols.SetUnencryptedHTTP2(true)
	return &Client{hc: &http.Client{Transport: tr}}
}

// Close drops the connections the client holds.
func (c *Client) Close() { c.hc.CloseIdleConnections() }

// StatusError is a call the daemon answered with an error.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("buildkit: %s (code %d)", e.Message, e.Code)
}

// maxMessage bounds one message of a stream, as gRPC clients do by default
// for what they receive, with room for a record that holds much.
const maxMessage = 64 << 20

// stream calls method with req and gives each message of the answer to
// each, until the daemon ends the stream, each fails, or ctx is done.
func (c *Client) stream(ctx context.Context, method string, req []byte, each func(msg []byte) error) error {
	body := make([]byte, 5, 5+len(req))
	binary.BigEndian.PutUint32(body[1:], uint32(len(req)))
	body = append(body, req...)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, (&url.URL{Scheme: "http", Host: "buildkit", Path: method}).String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/grpc+proto")
	r.Header.Set("TE", "trailers")
	resp, err := c.hc.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("buildkit: %s", resp.Status)
	}
	// An error before any message comes in the headers alone.
	if err := grpcStatus(resp.Header); err != nil {
		return err
	}
	in := bufio.NewReader(resp.Body)
	var head [5]byte
	for {
		if _, err := io.ReadFull(in, head[:]); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		if head[0] != 0 {
			return errors.New("buildkit: compressed message")
		}
		n := binary.BigEndian.Uint32(head[1:])
		if n > maxMessage {
			return fmt.Errorf("buildkit: message of %d bytes", n)
		}
		msg := make([]byte, n)
		if _, err := io.ReadFull(in, msg); err != nil {
			return err
		}
		if err := each(msg); err != nil {
			return err
		}
	}
	return grpcStatus(resp.Trailer)
}

// call is stream for a method that answers with one message.
func (c *Client) call(ctx context.Context, method string, req []byte) ([]byte, error) {
	var out []byte
	err := c.stream(ctx, method, req, func(msg []byte) error { out = msg; return nil })
	return out, err
}

func grpcStatus(h http.Header) error {
	s := h.Get("Grpc-Status")
	if s == "" || s == "0" {
		return nil
	}
	code, _ := strconv.Atoi(s)
	msg, err := url.PathUnescape(h.Get("Grpc-Message"))
	if err != nil {
		msg = h.Get("Grpc-Message")
	}
	return &StatusError{Code: code, Message: msg}
}
