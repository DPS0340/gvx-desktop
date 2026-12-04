package kubeapi

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"time"
)

// Event is a Kubernetes v1 Event describing something that happened to an
// object (scheduling, image pulls, probe failures, OOMKills, rollouts).
type Event struct {
	Metadata       Meta        `json:"metadata"`
	Type           string      `json:"type"` // Normal or Warning
	Reason         string      `json:"reason"`
	Message        string      `json:"message"`
	Count          int         `json:"count,omitempty"`
	FirstTimestamp time.Time   `json:"firstTimestamp,omitempty"`
	LastTimestamp  time.Time   `json:"lastTimestamp,omitempty"`
	EventTime      time.Time   `json:"eventTime,omitempty"`
	InvolvedObject ObjectRef   `json:"involvedObject"`
	Source         EventSource `json:"source,omitempty"`
}

// ObjectRef identifies the resource an Event belongs to.
type ObjectRef struct {
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
	UID       string `json:"uid,omitempty"`
	FieldPath string `json:"fieldPath,omitempty"`
}

// EventSource is the component that reported an Event.
type EventSource struct {
	Component string `json:"component,omitempty"`
	Host      string `json:"host,omitempty"`
}

// Key uniquely identifies an Event.
func (e Event) Key() string {
	if e.Metadata.UID != "" {
		return e.Metadata.UID
	}
	return e.Metadata.Namespace + "/" + e.Metadata.Name
}

// Equal makes Event comparable for reactive signals.
func (e Event) Equal(o Event) bool { return reflect.DeepEqual(e, o) }

// IsWarning reports whether this event is a Warning.
func (e Event) IsWarning() bool { return e.Type == "Warning" }

// Time returns the most recent timestamp recorded on the event.
func (e Event) Time() time.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp
	case !e.EventTime.IsZero():
		return e.EventTime
	case !e.FirstTimestamp.IsZero():
		return e.FirstTimestamp
	default:
		return e.Metadata.Created
	}
}

// Events lists events in namespace (or across all namespaces when empty),
// ordered newest first.
func (c *Client) Events(ctx context.Context, namespace string) ([]Event, error) {
	return c.listEvents(ctx, namespace, "")
}

// ObjectEvents lists events targeting the object with uid in namespace,
// ordered newest first.
func (c *Client) ObjectEvents(ctx context.Context, namespace, uid string) ([]Event, error) {
	selector := ""
	if uid != "" {
		selector = "involvedObject.uid=" + uid
	}
	return c.listEvents(ctx, namespace, selector)
}

func (c *Client) listEvents(ctx context.Context, namespace, fieldSelector string) ([]Event, error) {
	path := "/api/v1/events"
	if namespace != "" {
		path = "/api/v1/namespaces/" + url.PathEscape(namespace) + "/events"
	}
	if fieldSelector != "" {
		q := url.Values{}
		q.Set("fieldSelector", fieldSelector)
		path += "?" + q.Encode()
	}
	var list struct {
		Items []Event `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, path, &list); err != nil {
		return nil, err
	}
	slices.SortStableFunc(list.Items, func(a, b Event) int {
		at, bt := a.Time(), b.Time()
		if !at.Equal(bt) {
			if at.After(bt) {
				return -1
			}
			return 1
		}
		if a.Metadata.Name < b.Metadata.Name {
			return -1
		}
		if a.Metadata.Name > b.Metadata.Name {
			return 1
		}
		return 0
	})
	return list.Items, nil
}
