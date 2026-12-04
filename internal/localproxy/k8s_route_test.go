package localproxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCustomDialContextK8sRoute(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Got-Host", r.Host)
		_, _ = io.WriteString(w, "hello-from-k8s-pod")
	}))
	defer upstream.Close()
	upAddr := upstream.Listener.Addr().String()

	srv := New(Config{Dir: t.TempDir(), HTTPPort: -1, HTTPSPort: -1})
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	dialed := false
	srv.SetRoutes([]Route{{
		Host:      BuildHost("web", "default", "k8s"),
		Target:    "k8s:default/web:80",
		Kind:      "k8s",
		Name:      "default/web",
		GuestPort: 80,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			dialed = true
			var d net.Dialer
			return d.DialContext(ctx, "tcp", upAddr)
		},
	}})

	req, err := http.NewRequest(http.MethodGet, "http://"+srv.HTTPAddr()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "web.default.k8s.localhost"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "hello-from-k8s-pod" || !dialed {
		t.Fatalf("status=%d body=%q dialed=%v", resp.StatusCode, string(body), dialed)
	}
	if got := resp.Header.Get("X-Got-Host"); got != "web.default.k8s.localhost" {
		t.Fatalf("X-Got-Host = %q", got)
	}
}
