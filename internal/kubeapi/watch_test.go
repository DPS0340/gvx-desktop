package kubeapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWatchStreamAndExpired(t *testing.T) {
	var gotQuery string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		if r.URL.Query().Get("resourceVersion") == "old" {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"ADDED","object":{"metadata":{"name":"web-1"}}}`+"\n")
		_, _ = io.WriteString(w, `{"type":"MODIFIED","object":{"metadata":{"name":"web-1"}}}`+"\n")
	})

	var events []WatchEvent
	if err := c.Watch(context.Background(), "/api/v1/pods", "42", func(ev WatchEvent) {
		events = append(events, ev)
	}); err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if !strings.Contains(gotQuery, "watch=true") || !strings.Contains(gotQuery, "resourceVersion=42") {
		t.Fatalf("unexpected query: %q", gotQuery)
	}
	if len(events) != 2 || events[0].Type != "ADDED" || events[1].Type != "MODIFIED" {
		t.Fatalf("unexpected events: %+v", events)
	}

	err := c.Watch(context.Background(), "/api/v1/pods", "old", nil)
	if !errors.Is(err, ErrWatchExpired) {
		t.Fatalf("Watch(old) = %v, want ErrWatchExpired", err)
	}
}
