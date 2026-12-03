package dockerproxy

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProxyFullDuplexStreaming(t *testing.T) {
	// Backend writes 200 OK + initial progress frame BEFORE reading the full
	// request body, exercising net/http.Server full-duplex mode in Proxy.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"stream":"started\n"}` + "\n"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		got, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("backend read body: %v", err)
			return
		}
		_, _ = w.Write([]byte(`{"stream":"bytes=` + strconv.Itoa(len(got)) + `\n"}` + "\n"))
	}))
	defer backend.Close()

	p := New(DialAddress("tcp", backend.Listener.Addr().String()))
	defer p.Close()
	if err := p.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, "http://"+p.Addr().String()+"/v1.52/images/load", pr)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := client.Do(req)
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	// Write first chunk so request headers flush, wait for backend's early 200,
	// then write remaining body while response is already open.
	if _, err := pw.Write(bytes.Repeat([]byte("A"), 4096)); err != nil {
		t.Fatal(err)
	}
	var resp *http.Response
	select {
	case err := <-errCh:
		t.Fatalf("client Do failed: %v", err)
	case resp = <-respCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for early 200 response")
	}
	defer resp.Body.Close()

	if _, err := pw.Write(bytes.Repeat([]byte("B"), 8192)); err != nil {
		t.Fatalf("second body write failed (half-duplex aborted body?): %v", err)
	}
	_ = pw.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "bytes=12288") {
		t.Fatalf("full-duplex response body = %q, want bytes=12288", string(body))
	}
}

func TestProxyPostDialErrorReturns502AndCheckCreateSyncsContentLength(t *testing.T) {
	// 1. Backend accepts TCP connection then immediately closes without sending HTTP response -> 502 (not 503).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	p := New(DialAddress("tcp", ln.Addr().String()))
	defer p.Close()
	if err := p.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}

	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + p.Addr().String() + "/v1.52/version")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("post-dial reset status = %d, want 502", resp.StatusCode)
	}

	// 2. checkCreate syncs r.Header["Content-Length"] and deletes Transfer-Encoding after Rewrite.
	var sawHeaderCL string
	p2 := New(func(ctx context.Context) (net.Conn, error) { return nil, io.EOF })
	p2.Rewrite = func(r *http.Request, body []byte) []byte {
		return []byte(`{"Image":"alpine","Labels":{"rewritten":"true"}}`)
	}
	p2.Check = func(r *http.Request, body []byte) error {
		return nil
	}
	req := httptest.NewRequest(http.MethodPost, "/v1.52/containers/create", strings.NewReader(`{"Image":"alpine"}`))
	req.Header.Set("Transfer-Encoding", "chunked")
	req.Header.Set("Content-Length", "18")
	rec := httptest.NewRecorder()
	nextReq, ok := p2.checkCreate(rec, req)
	if !ok {
		t.Fatalf("checkCreate failed: %d %s", rec.Code, rec.Body.String())
	}
	sawHeaderCL = nextReq.Header.Get("Content-Length")
	wantCL := strconv.Itoa(len(`{"Image":"alpine","Labels":{"rewritten":"true"}}`))
	if sawHeaderCL != wantCL || nextReq.Header.Get("Transfer-Encoding") != "" {
		t.Fatalf("checkCreate headers Content-Length=%q (want %q), Transfer-Encoding=%q", sawHeaderCL, wantCL, nextReq.Header.Get("Transfer-Encoding"))
	}
}
