package dockerapi

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLogsRespectsContentTypeAndSystemErrStream(t *testing.T) {
	// 1. Explicit raw-stream header prevents binary control bytes from being
	// misclassified as multiplexed headers.
	rawPayload := []byte{1, 0, 0, 0, 0, 0, 0, 5, 'h', 'e', 'l', 'l', 'o', '\n'}
	cRaw := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
		_, _ = w.Write(rawPayload)
	})
	lines, err := cRaw.Logs(context.Background(), "ctr1", 10)
	if err != nil {
		t.Fatalf("Logs raw: %v", err)
	}
	if len(lines) != 1 || !strings.HasSuffix(lines[0].Text, "hello") || len(lines[0].Text) != len(rawPayload)-1 {
		t.Fatalf("raw stream misparsed as mux: %+v", lines)
	}

	// 2. Explicit multiplexed-stream header handles stream=3 (systemerr) as stderr.
	msg := "2026-01-01T00:00:00Z daemon warning\n"
	hdr := make([]byte, 8)
	hdr[0] = 3
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(msg)))
	cMux := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		_, _ = w.Write(append(hdr, []byte(msg)...))
	})
	lines, err = cMux.Logs(context.Background(), "ctr2", 10)
	if err != nil {
		t.Fatalf("Logs mux stream=3: %v", err)
	}
	if len(lines) != 1 || !lines[0].Stderr || lines[0].Text != "daemon warning" {
		t.Fatalf("mux stream=3 lines = %+v, want stderr 'daemon warning'", lines)
	}
}

func TestStreamDecodesConcatenatedJSONFrames(t *testing.T) {
	c := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Two JSON objects on the same line without separating newline.
		_, _ = w.Write([]byte(`{"status":"Pulling"}{"errorDetail":{"message":"unauthorized"}}`))
	})
	var got []string
	err := c.PullImage(context.Background(), "private/img:1", func(s string) {
		got = append(got, s)
	})
	if err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("PullImage err = %v, want unauthorized", err)
	}
	if len(got) != 1 || got[0] != "Pulling" {
		t.Fatalf("progress lines = %v, want [Pulling]", got)
	}
}

func TestExecRespectsCancelWithoutDeadline(t *testing.T) {
	// Server answers POST /exec create, then stalls on /exec/{id}/start.
	var startAccepted atomic.Bool
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/exec") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"Id":"exec-stall"}` + "\n"))
				return
			}
			startAccepted.Store(true)
			time.Sleep(5 * time.Second)
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	c, err := New("tcp://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for !startAccepted.Load() {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()

	start := time.Now()
	_, err = c.Exec(ctx, "ctr", []string{"sh"}, nil, 24, 80)
	if err == nil {
		t.Fatal("expected Exec error on cancel")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Exec ignored context cancel without deadline (took %v)", elapsed)
	}
}

func TestInspectImagePlatformAppliesDefaultTimeout(t *testing.T) {
	var hit atomic.Bool
	c := engine(t, func(w http.ResponseWriter, r *http.Request) {
		hit.Store(true)
		// Flush 200 headers immediately, then stall the body so we also prove
		// cancelOnCloseReadCloser keeps the deadline active until body Close.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	})
	c.timeout = 120 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchdog := time.AfterFunc(2*time.Second, cancel)
	defer watchdog.Stop()

	_, err := c.InspectImagePlatform(ctx, "alpine:3.20", "linux/amd64")
	if !hit.Load() {
		t.Fatal("InspectImagePlatform never reached server handler")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("InspectImagePlatform err = %v, want context.DeadlineExceeded", err)
	}
}

func TestExecHandshakeDefaultTimeoutAndPostUpgradeClear(t *testing.T) {
	// 1. Stalled /exec/{id}/start with no caller deadline times out via c.timeout.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var startHit atomic.Bool
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/exec") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"Id":"exec-hs-timeout"}` + "\n"))
				return
			}
			startHit.Store(true)
			<-r.Context().Done()
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	c, err := New("tcp://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.timeout = 150 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchdog := time.AfterFunc(2*time.Second, cancel)
	defer watchdog.Stop()

	_, err = c.Exec(ctx, "ctr", []string{"sh"}, nil, 24, 80)
	if !startHit.Load() {
		t.Fatal("Exec never reached /exec/{id}/start")
	}
	var netErr net.Error
	if !errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &netErr) && netErr.Timeout()) {
		t.Fatalf("Exec handshake err = %v, want timeout error", err)
	}

	// 2. Successful upgrade clears the handshake deadline so streams live beyond c.timeout.
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()

	srv2 := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/exec") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"Id":"exec-live"}` + "\n"))
				return
			}
			conn, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = rw.Flush()
			// Wait well past c.timeout before sending payload.
			time.Sleep(400 * time.Millisecond)
			_, _ = conn.Write([]byte("still-alive"))
		}),
	}
	go func() { _ = srv2.Serve(ln2) }()
	defer srv2.Close()

	c2, err := New("tcp://" + ln2.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	c2.timeout = 250 * time.Millisecond

	ex, err := c2.Exec(context.Background(), "ctr", []string{"sh"}, nil, 24, 80)
	if err != nil {
		t.Fatalf("Exec upgrade failed: %v", err)
	}
	defer ex.Close()

	buf := make([]byte, 32)
	n, err := ex.Read(buf)
	if err != nil {
		t.Fatalf("post-upgrade Read failed after c.timeout: %v", err)
	}
	if string(buf[:n]) != "still-alive" {
		t.Fatalf("post-upgrade Read = %q, want still-alive", buf[:n])
	}
}
