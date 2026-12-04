package buildhist

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// Span is a piece of work a build's trace tells of: a call, a request, a
// step, with when it ran and under which other.
type Span struct {
	ID      string      `json:"id"`
	Parent  string      `json:"parent,omitempty"`
	Name    string      `json:"name"`
	Service string      `json:"service,omitempty"` // what made it: buildx, buildkitd
	Kind    int         `json:"kind,omitempty"`    // as OpenTelemetry numbers them: 2 a server's, 3 a client's
	Start   time.Time   `json:"start"`
	End     time.Time   `json:"end"`
	Failed  bool        `json:"failed,omitempty"`
	Status  string      `json:"status,omitempty"` // what it says of its failure
	Attrs   []KV        `json:"attrs,omitempty"`
	Events  []SpanEvent `json:"events,omitempty"`
}

// SpanEvent is a moment in a span.
type SpanEvent struct {
	Name  string    `json:"name"`
	Time  time.Time `json:"time"`
	Attrs []KV      `json:"attrs,omitempty"`
}

// Duration is how long the span took.
func (s Span) Duration() time.Duration { return max(0, s.End.Sub(s.Start)) }

// statusError is the code of a span that failed, as OpenTelemetry's SDK
// for Go numbers them.
const statusError = 1

// maxSpans bounds a trace: a build that tells of more is cut there.
const maxSpans = 20000

// The spans as BuildKit keeps them: one JSON object after another, each as
// the OpenTelemetry SDK for Go writes a span out for a test.
type spanStub struct {
	Name        string
	SpanContext struct{ SpanID string }
	Parent      struct{ SpanID string }
	SpanKind    int
	StartTime   time.Time
	EndTime     time.Time
	Attributes  []attrStub
	Events      []struct {
		Name       string
		Attributes []attrStub
		Time       time.Time
	}
	Status struct {
		Code        int
		Description string
	}
	Resource []attrStub
}

type attrStub struct {
	Key   string
	Value struct{ Value any }
}

func (a attrStub) kv() KV {
	switch v := a.Value.Value.(type) {
	case string:
		return KV{a.Key, v}
	case nil:
		return KV{a.Key, ""}
	case float64:
		if v == float64(int64(v)) {
			return KV{a.Key, fmt.Sprint(int64(v))}
		}
		return KV{a.Key, fmt.Sprint(v)}
	case []any:
		parts := make([]string, len(v))
		for i, x := range v {
			parts[i] = fmt.Sprint(x)
		}
		return KV{a.Key, strings.Join(parts, ", ")}
	default:
		return KV{a.Key, fmt.Sprint(v)}
	}
}

func kvs(in []attrStub) []KV {
	if len(in) == 0 {
		return nil
	}
	out := make([]KV, len(in))
	for i, a := range in {
		out[i] = a.kv()
	}
	return out
}

// ParseTrace reads a build's trace as the daemon keeps it.
func ParseTrace(r io.Reader) ([]Span, error) {
	dec := json.NewDecoder(r)
	var out []Span
	for len(out) < maxSpans {
		var st spanStub
		if err := dec.Decode(&st); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return out, err
		}
		s := Span{
			ID: st.SpanContext.SpanID, Parent: st.Parent.SpanID, Name: st.Name, Kind: st.SpanKind,
			Start: st.StartTime, End: st.EndTime,
			Failed: st.Status.Code == statusError, Status: st.Status.Description,
			Attrs: kvs(st.Attributes),
		}
		if s.Parent == "0000000000000000" {
			s.Parent = ""
		}
		for _, a := range st.Resource {
			if a.Key == "service.name" {
				s.Service = a.kv().Value
			}
		}
		for _, e := range st.Events {
			s.Events = append(s.Events, SpanEvent{Name: e.Name, Time: e.Time, Attrs: kvs(e.Attributes)})
		}
		out = append(out, s)
	}
	return out, nil
}

// SpanNode is a span in its place in a trace's tree.
type SpanNode struct {
	Span     Span
	Depth    int
	Children int // how many spans are under it, at any depth
}

// TraceTree puts the spans in the order a trace is read in: each under the
// one it was part of, the earlier first. A span whose parent the trace does
// not hold is at the top.
func TraceTree(spans []Span) []SpanNode {
	ids := make(map[string]bool, len(spans))
	for _, s := range spans {
		ids[s.ID] = true
	}
	kids := map[string][]int{}
	for i, s := range spans {
		parent := s.Parent
		if !ids[parent] || parent == s.ID {
			parent = ""
		}
		kids[parent] = append(kids[parent], i)
	}
	for _, list := range kids {
		slices.SortStableFunc(list, func(a, b int) int { return spans[a].Start.Compare(spans[b].Start) })
	}
	out := make([]SpanNode, 0, len(spans))
	seen := make([]bool, len(spans))
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, i := range kids[parent] {
			if seen[i] {
				continue // a loop in what the trace says
			}
			seen[i] = true
			at := len(out)
			out = append(out, SpanNode{Span: spans[i], Depth: depth})
			walk(spans[i].ID, depth+1)
			out[at].Children = len(out) - at - 1
		}
	}
	walk("", 0)
	return out
}

// TraceBounds are when the first of the spans started and the last ended.
func TraceBounds(spans []Span) (start, end time.Time) {
	for _, s := range spans {
		if start.IsZero() || s.Start.Before(start) {
			start = s.Start
		}
		if s.End.After(end) {
			end = s.End
		}
	}
	return start, end
}
