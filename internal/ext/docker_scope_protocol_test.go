package ext

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/dockerproxy"
)

func TestScopedDockerProxyProtocolRegressions(t *testing.T) {
	// 1. Half-closed (CloseWrite) hijack on /exec/{id}/start must still pass
	// ownership check instead of failing with 403 due to r.Context() cancel.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/exec/exec1/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ID":"exec1","ContainerID":"owned-ctr"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/owned-ctr/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"owned-ctr","Config":{"Labels":{"io.gvx.extension":"acme-demo"}}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/exec/exec1/start"):
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", 500)
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\nhi-from-exec\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/v1.52/containers/json":
			// Return host container first (newest) and extension container second.
			// Proxy must strip limit=1 before calling backend, then apply limit=1 after filtering.
			if r.URL.Query().Get("limit") != "" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"Id":"host-newest","Labels":{}}]`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"Id":"host-newest","Labels":{}},
				{"Id":"ext-ctr-1","Labels":{"io.gvx.extension":"acme-demo"}},
				{"Id":"ext-ctr-2","Labels":{"io.gvx.extension":"acme-demo"}}
			]`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1.52/images/create" && r.URL.Query().Get("fromSrc") == "-":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"status\":\"Importing\"}\n{\"status\":\"sha256:abcdef0123456789\"}\n"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1.52/containers/create":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"new-ctr"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	dataDir := t.TempDir()
	grants := newTestGrantStoreWithDocker(t, dataDir, "acme-demo", nil)
	manifestPerms := []string{PermDocker}
	dp := newScopedDockerProxy(
		"acme-demo",
		dataDir,
		grants,
		manifestPerms,
		nil,
		dockerproxy.DialAddress("tcp", backend.Listener.Addr().String()),
		nil,
	)

	// Listen on loopback TCP so we can test real CloseWrite() half-close over TCP.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: dp}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	// 1. Half-close TCP immediately after sending POST /exec/exec1/start.
	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"Detach":false,"Tty":true}`
	rawReq := "POST /v1.52/exec/exec1/start HTTP/1.1\r\n" +
		"Host: docker\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: tcp\r\n" +
		"Content-Type: application/json\r\n" +
		"Content-Length: 27\r\n\r\n" + body
	if _, err := conn.Write([]byte(rawReq)); err != nil {
		t.Fatal(err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("half-closed exec/start ReadResponse: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("half-closed exec/start status = %d %s, want 101", resp.StatusCode, b)
	}
	streamOut, _ := io.ReadAll(br)
	if !strings.Contains(string(streamOut), "hi-from-exec") {
		t.Fatalf("half-closed exec/start output = %q, want hi-from-exec", string(streamOut))
	}

	// 2. GET /containers/json?limit=1 returns ext-ctr-1 despite host-newest being newer.
	st, out := doScopedDockerReq(t, dp, http.MethodGet, "/v1.52/containers/json?limit=1", nil)
	if st != http.StatusOK {
		t.Fatalf("limit=1 status = %d %s", st, out)
	}
	var listed []struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("unmarshal limit=1: %v (%s)", err, out)
	}
	if len(listed) != 1 || listed[0].ID != "ext-ctr-1" {
		t.Fatalf("limit=1 listed = %+v, want [ext-ctr-1]", listed)
	}

	// 3. IpcMode/CgroupnsMode "private" and case-sensitive Labels/Volumes keys
	// are accepted, while struct key collisions remain rejected.
	createPayload := `{
		"Image": "alpine:3.20",
		"Labels": {"env": "prod", "Env": "1"},
		"Volumes": {"/App": {}, "/app": {}},
		"HostConfig": {
			"IpcMode": "private",
			"CgroupnsMode": "private"
		}
	}`
	st, out = doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/containers/create", []byte(createPayload))
	if st != http.StatusCreated {
		t.Fatalf("valid private + map keys create = %d %s, want 201", st, out)
	}

	// Case-colliding struct keys (Privileged/privileged) must still be rejected with 400.
	badPayload := `{"Image":"alpine","HostConfig":{"Privileged":false,"privileged":true}}`
	st, _ = doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/containers/create", []byte(badPayload))
	if st != http.StatusBadRequest {
		t.Fatalf("colliding struct key status = %d, want 400", st)
	}

	// 4. POST /images/create?fromSrc=- multi-line NDJSON records owned sha256 ID.
	st, out = doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/images/create?fromSrc=-", []byte("tar"))
	if st != http.StatusOK {
		t.Fatalf("fromSrc=- status = %d %s", st, out)
	}
	if !dp.isMarkedOwnedImage("sha256:abcdef0123456789", "") {
		t.Fatal("multi-line NDJSON fromSrc=- did not mark sha256:abcdef0123456789 as owned")
	}

	// 5. backendDispatch with cancelled context never fabricates HTTP 200.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	reqCancelled, _ := http.NewRequestWithContext(cancelledCtx, http.MethodGet, "http://docker/v1.52/containers/owned-ctr/json", http.NoBody)
	status, _, _ := dp.backendDispatch(reqCancelled)
	if status == http.StatusOK {
		t.Fatal("backendDispatch returned 200 for cancelled context")
	}

	// 6. writeBackendRawResponse strips hop-by-hop headers and suppresses body on 204.
	rec := httptest.NewRecorder()
	hdr := http.Header{
		"Content-Type":      {"application/json"},
		"Connection":        {"keep-alive, X-Custom-Hop"},
		"Transfer-Encoding": {"chunked"},
		"X-Custom-Hop":      {"drop-me"},
		"X-Keep":            {"yes"},
	}
	writeBackendRawResponse(rec, http.StatusNoContent, hdr, []byte("ignored-on-204"))
	if rec.Header().Get("Transfer-Encoding") != "" || rec.Header().Get("Connection") != "" || rec.Header().Get("X-Custom-Hop") != "" {
		t.Fatalf("hop-by-hop headers leaked: %v", rec.Header())
	}
	if rec.Header().Get("X-Keep") != "yes" || rec.Body.Len() != 0 {
		t.Fatalf("expected X-Keep=yes and empty 204 body, got hdr=%v body=%q", rec.Header(), rec.Body.String())
	}
}

func TestScopedDockerProxyCloseTerminatesActiveHijack(t *testing.T) {
	handlerDone := make(chan struct{})
	engineHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/owned-ctr/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"owned-ctr","Config":{"Labels":{"io.gvx.extension":"acme-demo"}}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/owned-ctr/attach"):
			defer close(handlerDone)
			conn, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = rw.Flush()
			_, _ = io.Copy(io.Discard, rw.Reader)
		default:
			http.NotFound(w, r)
		}
	})

	dataDir := t.TempDir()
	grants := newTestGrantStoreWithDocker(t, dataDir, "acme-demo", nil)
	dp := newScopedDockerProxy(
		"acme-demo",
		dataDir,
		grants,
		[]string{PermDocker},
		nil,
		nil,
		func() http.Handler { return engineHandler },
	)
	endpoint, err := dp.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	var conn net.Conn
	if sock, ok := strings.CutPrefix(endpoint, "unix://"); ok {
		conn, err = net.DialTimeout("unix", sock, 2*time.Second)
	} else {
		addr := strings.TrimPrefix(strings.TrimPrefix(endpoint, "tcp://"), "http://")
		conn, err = net.DialTimeout("tcp", addr, 2*time.Second)
	}
	if err != nil {
		t.Fatalf("dial %s: %v", endpoint, err)
	}
	defer conn.Close()

	rawReq := "POST /v1.52/containers/owned-ctr/attach?stdin=1&stdout=1&stream=1 HTTP/1.1\r\n" +
		"Host: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"
	if _, err := conn.Write([]byte(rawReq)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(br)
		readDone <- err
	}()

	start := time.Now()
	if err := dp.Close(); err != nil {
		t.Fatalf("scopedDockerProxy.Close: %v", err)
	}
	select {
	case <-readDone:
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("client hijack took %v to close, want < 500ms", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("scopedDockerProxy.Close() did not terminate active hijacked stream")
	}
	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatal("engine hijack handler did not exit after scopedDockerProxy.Close()")
	}
}

func TestScopedDockerProxyEngineHandlerStreamingFlush(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	engineHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/owned-ctr/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"owned-ctr","Config":{"Labels":{"io.gvx.extension":"acme-demo"}}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/owned-ctr/logs"):
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("log-line-1\n"))
			fl, ok := w.(http.Flusher)
			if !ok {
				t.Error("scoped engineHandler ResponseWriter does not implement http.Flusher")
				return
			}
			fl.Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	})

	dataDir := t.TempDir()
	grants := newTestGrantStoreWithDocker(t, dataDir, "acme-demo", nil)
	dp := newScopedDockerProxy(
		"acme-demo",
		dataDir,
		grants,
		[]string{PermDocker},
		nil,
		nil,
		func() http.Handler { return engineHandler },
	)
	endpoint, err := dp.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer dp.Close()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				if sock, ok := strings.CutPrefix(endpoint, "unix://"); ok {
					return (&net.Dialer{}).DialContext(ctx, "unix", sock)
				}
				addr := strings.TrimPrefix(strings.TrimPrefix(endpoint, "tcp://"), "http://")
				return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
			},
		},
	}
	defer client.CloseIdleConnections()

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := client.Get("http://docker/v1.52/containers/owned-ctr/logs?follow=1&stdout=1")
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	var resp *http.Response
	select {
	case err := <-errCh:
		t.Fatal(err)
	case resp = <-respCh:
	case <-time.After(time.Second):
		t.Fatal("scoped engineHandler logs headers were not flushed promptly")
	}
	defer resp.Body.Close()

	lineCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		lineCh <- line
	}()
	select {
	case line := <-lineCh:
		if line != "log-line-1\n" {
			t.Fatalf("flushed log line = %q, want log-line-1\\n", line)
		}
	case <-time.After(time.Second):
		t.Fatal("scoped engineHandler logs chunk was not flushed promptly")
	}
}

func TestScopedDockerProxySlashedNetworkAndStartNetworkReverify(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := stripDockerVersion(r.URL.Path)
		switch {
		case r.Method == http.MethodGet && p == "/containers/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"Id":"ctr-owned","Labels":{"io.gvx.extension":"acme-demo"}}]`))
		case r.Method == http.MethodGet && p == "/networks/org/net":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"net-owned-id","Name":"org/net","Driver":"bridge","Labels":{"io.gvx.extension":"acme-demo"},"Containers":{}}`))
		case r.Method == http.MethodGet && p == "/networks/net-owned-id":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"net-owned-id","Name":"org/net","Driver":"bridge","Labels":{"io.gvx.extension":"acme-demo"},"Containers":{}}`))
		case r.Method == http.MethodGet && (p == "/networks/org/foreign" || p == "/networks/net-foreign-id"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"net-foreign-id","Name":"org/foreign","Driver":"bridge","Labels":{"io.gvx.extension":"other-ext"},"Containers":{}}`))
		case r.Method == http.MethodGet && p == "/networks/nat":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"net-nat-foreign","Name":"nat","Driver":"bridge","Labels":{"io.gvx.extension":"other-ext"},"Containers":{}}`))
		case r.Method == http.MethodGet && p == "/networks/org/net/connect":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"net-connect-named","Name":"org/net/connect","Driver":"bridge","Labels":{"io.gvx.extension":"acme-demo"},"Containers":{}}`))
		case r.Method == http.MethodPost && (p == "/networks/org/net/connect" || p == "/networks/org/net/disconnect"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && p == "/networks/org/net":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && p == "/containers/ctr-owned/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"ctr-owned","Config":{"Labels":{"io.gvx.extension":"acme-demo"}},"HostConfig":{"NetworkMode":"org/net"},"NetworkSettings":{"Networks":{"org/net":{"NetworkID":"net-owned-id"}}}}`))
		case r.Method == http.MethodGet && p == "/containers/ctr-foreign-mode/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"ctr-foreign-mode","Config":{"Labels":{"io.gvx.extension":"acme-demo"}},"HostConfig":{"NetworkMode":"org/foreign"},"NetworkSettings":{"Networks":{}}}`))
		case r.Method == http.MethodGet && p == "/containers/ctr-foreign-nat/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"ctr-foreign-nat","Config":{"Labels":{"io.gvx.extension":"acme-demo"}},"HostConfig":{"NetworkMode":"nat"},"NetworkSettings":{"Networks":{}}}`))
		case r.Method == http.MethodGet && p == "/containers/ctr-foreign-attached/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"ctr-foreign-attached","Config":{"Labels":{"io.gvx.extension":"acme-demo"}},"HostConfig":{"NetworkMode":"bridge"},"NetworkSettings":{"Networks":{"org/foreign":{"NetworkID":"net-foreign-id"}}}}`))
		case r.Method == http.MethodGet && p == "/containers/ctr-host-mode/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"ctr-host-mode","Config":{"Labels":{"io.gvx.extension":"acme-demo"}},"HostConfig":{"NetworkMode":"host"},"NetworkSettings":{"Networks":{}}}`))
		case r.Method == http.MethodPost && (p == "/containers/ctr-owned/start" || p == "/containers/ctr-owned/restart" || p == "/containers/ctr-owned/unpause"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	dataDir := t.TempDir()
	grants := newTestGrantStoreWithDocker(t, dataDir, "acme-demo", nil)
	dp := newScopedDockerProxy(
		"acme-demo",
		dataDir,
		grants,
		[]string{PermDocker},
		nil,
		dockerproxy.DialAddress("tcp", backend.Listener.Addr().String()),
		nil,
	)

	// 1. Slashed network names ("org/net") work for inspect, connect, disconnect, delete.
	if st, out := doScopedDockerReq(t, dp, http.MethodGet, "/v1.52/networks/org/net", nil); st != http.StatusOK {
		t.Fatalf("GET /networks/org/net = %d %s, want 200", st, out)
	}
	if st, out := doScopedDockerReq(t, dp, http.MethodGet, "/v1.52/networks/org/foreign", nil); st != http.StatusForbidden {
		t.Fatalf("GET /networks/org/foreign = %d %s, want 403", st, out)
	}
	if st, out := doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/networks/org/net/connect", []byte(`{"Container":"ctr-owned"}`)); st != http.StatusOK {
		t.Fatalf("POST /networks/org/net/connect = %d %s, want 200", st, out)
	}
	if st, out := doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/networks/org/net/disconnect", []byte(`{"Container":"ctr-owned"}`)); st != http.StatusOK {
		t.Fatalf("POST /networks/org/net/disconnect = %d %s, want 200", st, out)
	}
	if st, out := doScopedDockerReq(t, dp, http.MethodDelete, "/v1.52/networks/org/foreign", nil); st != http.StatusForbidden {
		t.Fatalf("DELETE /networks/org/foreign = %d %s, want 403", st, out)
	}
	if st, out := doScopedDockerReq(t, dp, http.MethodDelete, "/v1.52/networks/org/net", nil); st != http.StatusNoContent {
		t.Fatalf("DELETE /networks/org/net = %d %s, want 204", st, out)
	}
	if st, out := doScopedDockerReq(t, dp, http.MethodGet, "/v1.52/networks/org/net/connect", nil); st != http.StatusOK {
		t.Fatalf("GET /networks/org/net/connect = %d %s, want 200", st, out)
	}
	if st, _ := doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/networks/org/net/unknown", nil); st != http.StatusForbidden {
		t.Fatalf("POST /networks/org/net/unknown = %d, want 403", st)
	}

	// 2. Start/restart/unpause re-verifies container NetworkMode (including custom "nat") and attached Networks.
	for _, action := range []string{"start", "restart", "unpause"} {
		if st, out := doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/containers/ctr-owned/"+action, nil); st != http.StatusNoContent {
			t.Fatalf("owned container %s = %d %s, want 204", action, st, out)
		}
		for _, cid := range []string{"ctr-foreign-mode", "ctr-foreign-nat", "ctr-foreign-attached", "ctr-host-mode"} {
			if st, out := doScopedDockerReq(t, dp, http.MethodPost, "/v1.52/containers/"+cid+"/"+action, nil); st != http.StatusForbidden {
				t.Fatalf("%s %s = %d %s, want 403", cid, action, st, out)
			}
		}
	}
}
