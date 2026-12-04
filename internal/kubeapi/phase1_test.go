package kubeapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	dns, ips := k3sNames()
	return connect(t, newCluster(t, handler, dns, ips).entry)
}

func TestEventsAndObjectEvents(t *testing.T) {
	var gotPath, gotQuery string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"metadata":       map[string]any{"name": "ev-old", "namespace": "default", "uid": "u1"},
					"type":           "Normal",
					"reason":         "Scheduled",
					"message":        "Successfully assigned",
					"count":          1,
					"lastTimestamp":  "2026-12-04T10:00:00Z",
					"involvedObject": map[string]any{"kind": "Pod", "name": "api", "uid": "pod-1"},
				},
				{
					"metadata":       map[string]any{"name": "ev-new", "namespace": "default", "uid": "u2"},
					"type":           "Warning",
					"reason":         "BackOff",
					"message":        "Back-off restarting failed container",
					"count":          4,
					"eventTime":      "2026-12-04T10:05:00Z",
					"involvedObject": map[string]any{"kind": "Pod", "name": "api", "uid": "pod-1"},
				},
			},
		})
	})

	evs, err := c.ObjectEvents(context.Background(), "default", "pod-1")
	if err != nil {
		t.Fatalf("ObjectEvents: %v", err)
	}
	if gotPath != "/api/v1/namespaces/default/events" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotQuery != "fieldSelector=involvedObject.uid%3Dpod-1" {
		t.Fatalf("query = %q", gotQuery)
	}
	if len(evs) != 2 || evs[0].Reason != "BackOff" || !evs[0].IsWarning() || evs[1].Reason != "Scheduled" {
		t.Fatalf("unexpected events order/content: %+v", evs)
	}
}

func TestLogsWithOptionsAndStreamLogs(t *testing.T) {
	var gotQuery string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "2026-12-04T10:00:01Z line-one\n2026-12-04T10:00:02Z line-two\n")
	})

	lines, err := c.LogsWithOptions(context.Background(), "default", "api", "app", LogOptions{Tail: 50, Previous: true})
	if err != nil {
		t.Fatalf("LogsWithOptions: %v", err)
	}
	if !strings.Contains(gotQuery, "previous=true") || !strings.Contains(gotQuery, "tailLines=50") || strings.Contains(gotQuery, "follow=true") {
		t.Fatalf("unexpected query: %q", gotQuery)
	}
	if len(lines) != 2 || lines[0].Text != "line-one" || lines[1].Text != "line-two" {
		t.Fatalf("unexpected lines: %+v", lines)
	}

	var streamed []LogLine
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.StreamLogs(ctx, "default", "api", "app", LogOptions{Tail: 10, Follow: true}, func(l LogLine) {
		streamed = append(streamed, l)
	}); err != nil {
		t.Fatalf("StreamLogs: %v", err)
	}
	if !strings.Contains(gotQuery, "follow=true") {
		t.Fatalf("expected follow=true in query, got %q", gotQuery)
	}
	if len(streamed) != 2 || streamed[1].Text != "line-two" {
		t.Fatalf("unexpected streamed lines: %+v", streamed)
	}
}

func TestObjectYAMLAndApplyYAML(t *testing.T) {
	var patched []string
	var contentTypes []string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/default/pods/web":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]any{
					"name":          "web",
					"namespace":     "default",
					"managedFields": []any{map[string]any{"manager": "kubelet"}},
				},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "nginx", "image": "nginx:alpine"}},
				},
			})
		case r.Method == http.MethodPatch:
			patched = append(patched, r.URL.Path+"?"+r.URL.RawQuery)
			contentTypes = append(contentTypes, r.Header.Get("Content-Type"))
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})

	yml, err := c.ObjectYAML(context.Background(), "Pod", "default", "web")
	if err != nil {
		t.Fatalf("ObjectYAML: %v", err)
	}
	if strings.Contains(yml, "managedFields") {
		t.Fatalf("managedFields should be stripped:\n%s", yml)
	}
	if !strings.HasPrefix(yml, "apiVersion: v1\nkind: Pod\nmetadata:\n") {
		t.Fatalf("unexpected YAML key ordering:\n%s", yml)
	}

	manifest := `
apiVersion: v1
kind: Namespace
metadata:
  name: demo
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
spec:
  replicas: 2
`
	res, err := c.ApplyYAML(context.Background(), manifest)
	if err != nil {
		t.Fatalf("ApplyYAML: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(res), res)
	}
	if patched[0] != "/api/v1/namespaces/demo?fieldManager=gvx-desktop&force=true" {
		t.Fatalf("patched[0] = %q", patched[0])
	}
	if patched[1] != "/apis/apps/v1/namespaces/demo/deployments/web?fieldManager=gvx-desktop&force=true" {
		t.Fatalf("patched[1] = %q", patched[1])
	}
	for i, ct := range contentTypes {
		if ct != "application/apply-patch+yaml" {
			t.Fatalf("contentTypes[%d] = %q", i, ct)
		}
	}
}
