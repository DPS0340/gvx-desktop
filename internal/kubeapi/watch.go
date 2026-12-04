package kubeapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// ErrWatchExpired is returned when the API server answers 410 Gone because the
// requested resourceVersion is too old; callers should perform a fresh list.
var ErrWatchExpired = errors.New("kubeapi: watch resourceVersion expired (410 Gone)")

// WatchEvent is a single event emitted by a Kubernetes ?watch=true stream.
type WatchEvent struct {
	Type   string          `json:"type"`   // ADDED, MODIFIED, DELETED, BOOKMARK, ERROR
	Object json.RawMessage `json:"object"` // raw JSON of the Kubernetes object
}

// Watch streams Kubernetes watch events from path (e.g. "/api/v1/pods") starting
// at resourceVersion until ctx is canceled or the stream closes.
func (c *Client) Watch(ctx context.Context, path, resourceVersion string, onEvent func(WatchEvent)) error {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	q := url.Values{}
	q.Set("watch", "true")
	if resourceVersion != "" {
		q.Set("resourceVersion", resourceVersion)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+sep+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	streamClient := &http.Client{Transport: c.http.Transport}
	res, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusGone {
		return ErrWatchExpired
	}
	if res.StatusCode >= 300 {
		return failure(res, http.MethodGet, path)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev WatchEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return err
		}
		if ev.Type == "ERROR" {
			var st status
			if json.Unmarshal(ev.Object, &st) == nil && st.Reason == "Expired" {
				return ErrWatchExpired
			}
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}
	return sc.Err()
}
