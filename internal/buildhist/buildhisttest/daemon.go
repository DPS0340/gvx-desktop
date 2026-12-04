// Package buildhisttest stands in for a BuildKit daemon in tests: it
// answers the calls package buildhist makes with messages written field by
// field, as the daemon writes them.
package buildhisttest

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// The methods the daemon answers.
const (
	MethodListen = "/moby.buildkit.v1.Control/ListenBuildHistory"
	MethodUpdate = "/moby.buildkit.v1.Control/UpdateBuildHistory"
	MethodStatus = "/moby.buildkit.v1.Control/Status"
	MethodRead   = "/containerd.services.content.v1.Content/Read"
)

// The types of the events of a build's history.
const (
	Started  = 0
	Complete = 1
	Deleted  = 2
)

// Msg is a protobuf message being written.
type Msg []byte

// Str adds a string field.
func (m Msg) Str(num protowire.Number, s string) Msg {
	return Msg(protowire.AppendString(protowire.AppendTag(m, num, protowire.BytesType), s))
}

// Sub adds a field holding a message, or bytes.
func (m Msg) Sub(num protowire.Number, b Msg) Msg {
	return Msg(protowire.AppendBytes(protowire.AppendTag(m, num, protowire.BytesType), b))
}

// Num adds a number field.
func (m Msg) Num(num protowire.Number, v int64) Msg {
	return Msg(protowire.AppendVarint(protowire.AppendTag(m, num, protowire.VarintType), uint64(v)))
}

// Time adds a field holding a timestamp.
func (m Msg) Time(num protowire.Number, t time.Time) Msg {
	return m.Sub(num, Msg(nil).Num(1, t.Unix()).Num(2, int64(t.Nanosecond())))
}

// Entry adds an entry of a map of strings.
func (m Msg) Entry(num protowire.Number, k, v string) Msg {
	return m.Sub(num, Msg(nil).Str(1, k).Str(2, v))
}

// Record is the record of a build named tag that started at start. One
// that took no time still runs; one with an error code failed, and has its
// error kept under "sha256:fail"; one that completed has its trace under
// "sha256:trace" and its provenance under "sha256:prov".
func Record(ref, tag string, start time.Time, took time.Duration, errCode int, errText string) Msg {
	m := Msg(nil).Str(1, ref).
		Entry(3, "filename", "Dockerfile").Entry(3, "target", "app").
		Entry(3, "build-arg:B", "2").Entry(3, "build-arg:A", "1").Entry(3, "label:team", "core").
		Entry(3, "vcs:source", "https://example.com/acme/shop.git").Entry(3, "vcs:revision", "abc123").
		Sub(4, Msg(nil).Str(1, "docker").Entry(2, "name", tag)).
		Time(6, start).
		Entry(9, "refs.platforms", `{"Platforms":[{"ID":"linux/arm64"}]}`).
		Num(12, 1).Num(15, 2).Num(16, 5).Num(17, 5).Num(19, 1)
	if took > 0 {
		m = m.Time(7, start.Add(took))
	}
	if errCode != 0 {
		m = m.Sub(5, Msg(nil).Num(1, int64(errCode)).Str(2, errText)).
			Sub(18, Msg(nil).Str(1, "application/vnd.googleapis.google.rpc.status+proto").Str(2, "sha256:fail").Num(3, 10))
	} else if took > 0 {
		prov := Msg(nil).Str(1, "application/vnd.in-toto+json").Str(2, "sha256:prov").Num(3, 10).
			Entry(5, "in-toto.io/predicate-type", "https://slsa.dev/provenance/v1")
		m = m.Sub(10, Msg(nil).Sub(1, Msg(nil).Str(2, "sha256:image")).Sub(2, prov)).
			Sub(13, Msg(nil).Str(1, "application/vnd.buildkit.otlp.json.v0").Str(2, "sha256:trace").Num(3, 10))
	}
	return m
}

// Event is an event of the history about a record.
func Event(typ int, rec Msg) Msg { return Msg(nil).Num(1, int64(typ)).Sub(2, rec) }

// Vertex is what a daemon says of a step: its times are milliseconds
// after base, and a negative one is a time it does not have.
func Vertex(base time.Time, digest, name string, cached bool, start, end int, errText string) Msg {
	m := Msg(nil).Str(1, digest).Str(3, name)
	if cached {
		m = m.Num(4, 1)
	}
	if start >= 0 {
		m = m.Time(5, base.Add(time.Duration(start)*time.Millisecond))
	}
	if end >= 0 {
		m = m.Time(6, base.Add(time.Duration(end)*time.Millisecond))
	}
	if errText != "" {
		m = m.Str(7, errText)
	}
	return m
}

// Daemon is a BuildKit daemon as far as package buildhist calls one. It
// answers Listen with its history and then with what is sent to Events,
// Status with the message kept for the build, or with what its channel in
// Live carries until that is closed, and Read with its blobs.
type Daemon struct {
	mu      sync.Mutex
	history []Msg
	deleted []string

	Events chan Msg
	Blobs  map[string][]byte
	Status Msg                 // of any build that has none in Live
	Live   map[string]chan Msg // the progress of builds that run
	Fail   map[string]int      // methods that answer with a gRPC error
}

// New is a daemon with the events given as its history.
func New(history ...Msg) *Daemon {
	return &Daemon{history: history, Events: make(chan Msg, 16), Blobs: map[string][]byte{}}
}

// Tell adds an event to the history and to what listeners hear.
func (d *Daemon) Tell(ev Msg) {
	d.mu.Lock()
	d.history = append(d.history, ev)
	d.mu.Unlock()
	d.Events <- ev
}

// Deleted are the builds the daemon was told to delete.
func (d *Daemon) Deleted() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.deleted...)
}

func frame(b []byte) []byte {
	out := make([]byte, 5, 5+len(b))
	binary.BigEndian.PutUint32(out[1:], uint32(len(b)))
	return append(out, b...)
}

// request reads a call's one message: the first string in it, which is
// the build or the blob it is about, and the fields that are set.
func request(r *http.Request) (ref string, set map[protowire.Number]bool, err error) {
	var head [5]byte
	if _, err := io.ReadFull(r.Body, head[:]); err != nil {
		return "", nil, err
	}
	b := make([]byte, binary.BigEndian.Uint32(head[1:]))
	if _, err := io.ReadFull(r.Body, b); err != nil {
		return "", nil, err
	}
	set = map[protowire.Number]bool{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", nil, protowire.ParseError(n)
		}
		b = b[n:]
		switch typ {
		case protowire.VarintType:
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return "", nil, protowire.ParseError(n)
			}
			set[num] = v != 0
			b = b[n:]
		case protowire.BytesType:
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return "", nil, protowire.ParseError(n)
			}
			if ref == "" {
				ref = string(v)
			}
			b = b[n:]
		default:
			n := protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return "", nil, protowire.ParseError(n)
			}
			b = b[n:]
		}
	}
	return ref, set, nil
}

// ServeHTTP implements http.Handler.
func (d *Daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ref, set, err := request(r)
	if err != nil {
		http.Error(w, "no request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/grpc+proto")
	w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
	if code, ok := d.Fail[r.URL.Path]; ok {
		// As gRPC does for a call that fails at once: in the headers alone.
		w.Header().Set("Grpc-Status", fmt.Sprint(code))
		w.Header().Set("Grpc-Message", "not%20here")
		return
	}
	send := func(m Msg) {
		_, _ = w.Write(frame(m))
		w.(http.Flusher).Flush()
	}
	switch r.URL.Path {
	case MethodListen:
		d.mu.Lock()
		history := append([]Msg(nil), d.history...)
		d.mu.Unlock()
		w.(http.Flusher).Flush()
		for _, m := range history {
			send(m)
		}
		if !set[3] { // not EarlyExit
			for {
				select {
				case m := <-d.Events:
					send(m)
				case <-r.Context().Done():
					return
				}
			}
		}
	case MethodStatus:
		live, ok := d.Live[ref]
		if !ok {
			send(d.Status)
			break
		}
		w.(http.Flusher).Flush()
	stream:
		for {
			select {
			case m, more := <-live:
				if !more {
					break stream
				}
				send(m)
			case <-r.Context().Done():
				return
			}
		}
	case MethodRead:
		data, ok := d.Blobs[ref]
		if !ok {
			w.Header().Set("Grpc-Status", "5")
			w.Header().Set("Grpc-Message", "not found")
			return
		}
		// In two parts, as a large blob comes.
		half := len(data) / 2
		send(Msg(nil).Num(1, 0).Sub(2, data[:half]))
		send(Msg(nil).Num(1, int64(half)).Sub(2, data[half:]))
	case MethodUpdate:
		if set[3] {
			d.mu.Lock()
			d.deleted = append(d.deleted, ref)
			d.mu.Unlock()
		}
		send(nil)
	}
	w.Header().Set("Grpc-Status", "0")
}

// Serve starts the daemon and returns the way to connect to it; it stops
// when the test ends.
func Serve(t testing.TB, d *Daemon) func(ctx context.Context) (net.Conn, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d, Protocols: new(http.Protocols)}
	srv.Protocols.SetUnencryptedHTTP2(true)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return func(ctx context.Context) (net.Conn, error) {
		var dial net.Dialer
		return dial.DialContext(ctx, "tcp", ln.Addr().String())
	}
}
