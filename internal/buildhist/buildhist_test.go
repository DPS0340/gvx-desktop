package buildhist

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/buildhist/buildhisttest"
)

var t0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

type msg = buildhisttest.Msg

func recordMsg(ref, tag string, start time.Time, took time.Duration, errCode int, errText string) msg {
	return buildhisttest.Record(ref, tag, start, took, errCode, errText)
}

func eventMsg(typ EventType, rec msg) msg { return buildhisttest.Event(int(typ), rec) }

func vertexMsg(digest, name string, cached bool, start, end int, errText string) msg {
	return buildhisttest.Vertex(t0, digest, name, cached, start, end, errText)
}

func statusMsg() msg {
	return msg(nil).
		Sub(1, vertexMsg("sha256:b", "[app 2/3] RUN make", false, -1, -1, "")). // told of before it starts
		Sub(1, vertexMsg("sha256:a", "[internal] load build context", false, 0, 400, "")).
		Sub(1, vertexMsg("sha256:c", "[app 1/3] FROM docker.io/library/alpine:3", false, 100, 300, "")).
		Sub(1, vertexMsg("sha256:c", "[app 1/3] FROM docker.io/library/alpine:3", true, 300, 301, "")).
		Sub(1, vertexMsg("sha256:b", "[app 2/3] RUN make", false, 400, -1, "")).
		Sub(1, vertexMsg("sha256:b", "[app 2/3] RUN make", false, 400, 2400, "")).
		Sub(1, vertexMsg("sha256:d", "[app 3/3] COPY . .", true, 2400, 2400, "")).
		Sub(1, vertexMsg("sha256:e", "exporting to image", false, 2400, 2900, "")).
		Sub(1, vertexMsg("sha256:never", "[other 1/1] RUN true", false, -1, -1, "")).
		Sub(1, vertexMsg("sha256:open", "[internal] load .dockerignore", false, 50, -1, "")).
		Sub(2, msg(nil).Str(1, "transferring context:").Str(2, "sha256:a").Num(4, 2048).Time(7, at(0)).Time(8, at(400))).
		Sub(3, msg(nil).Str(1, "sha256:b").Time(2, at(500)).Num(3, 1).Sub(4, msg("make: compiling\n"))).
		Sub(3, msg(nil).Str(1, "sha256:b").Time(2, at(900)).Num(3, 2).Sub(4, msg("make: done\n"))).
		Sub(4, msg(nil).Str(1, "sha256:a").Num(2, 1).Sub(3, msg("NoEmptyContinuation (line 4)")).Sub(4, msg("detail")).Str(5, "https://example.com/rule"))
}

const traceText = `{"Name":"build","SpanContext":{"SpanID":"aa"},"Parent":{"SpanID":"0000000000000000"},"SpanKind":1,
 "StartTime":"2026-03-01T10:00:00Z","EndTime":"2026-03-01T10:00:03Z","Status":{"Code":0},
 "Resource":[{"Key":"service.name","Value":{"Type":"STRING","Value":"buildx"}}]}
{"Name":"Solve","SpanContext":{"SpanID":"bb"},"Parent":{"SpanID":"aa"},"SpanKind":3,
 "StartTime":"2026-03-01T10:00:00.5Z","EndTime":"2026-03-01T10:00:02.5Z","Status":{"Code":1,"Description":"exit 1"},
 "Attributes":[{"Key":"rpc.method","Value":{"Type":"STRING","Value":"Solve"}},{"Key":"n","Value":{"Type":"INT64","Value":3}},
  {"Key":"list","Value":{"Type":"STRINGSLICE","Value":["a","b"]}}],
 "Events":[{"Name":"message","Time":"2026-03-01T10:00:01Z","Attributes":[{"Key":"k","Value":{"Type":"BOOL","Value":true}}]}],
 "Resource":[{"Key":"service.name","Value":{"Type":"STRING","Value":"buildkitd"}}]}
{"Name":"early","SpanContext":{"SpanID":"cc"},"Parent":{"SpanID":"aa"},"SpanKind":1,
 "StartTime":"2026-03-01T10:00:00.1Z","EndTime":"2026-03-01T10:00:00.2Z","Status":{"Code":2}}
{"Name":"lost","SpanContext":{"SpanID":"dd"},"Parent":{"SpanID":"gone"},"SpanKind":1,
 "StartTime":"2026-03-01T10:00:04Z","EndTime":"2026-03-01T10:00:05Z","Status":{"Code":0}}
`

const dockerfile = "FROM alpine:3 AS app\nRUN make\nCOPY . .\n"

func provenanceText() string {
	return `{"buildDefinition":{
  "resolvedDependencies":[
   {"uri":"pkg:docker/alpine@3?platform=linux%2Farm64","digest":{"sha256":"1111"}},
   {"uri":"https://example.com/file.tgz","digest":{"sha256":"2222"}}],
  "externalParameters":{"configSource":{"path":"Dockerfile"},
   "request":{"frontend":"gateway.v0","args":{"source":"docker/dockerfile:1"},
    "secrets":[{"id":"npm","optional":true}],"ssh":[{"id":"default"}],"locals":[{"name":"context"}]}},
  "internalParameters":{"builderPlatform":"linux/arm64",
   "buildConfig":{"digestMapping":{"sha256:b":"step1","sha256:d":"step2"}}}},
 "runDetails":{"metadata":{"buildkit_metadata":{"source":{
   "locations":{"step1":{"locations":[{"ranges":[{"start":{"line":2},"end":{"line":2}}]}]},
                "step2":{"locations":[{"ranges":[{"start":{"line":3},"end":{"line":3}}]}]}},
   "infos":[{"filename":"Dockerfile","data":"` + base64.StdEncoding.EncodeToString([]byte(dockerfile)) + `"}]}}}}}`
}

func failureMsg() msg {
	source, _ := json.Marshal(map[string]any{
		"info":   map[string]any{"filename": "Dockerfile", "data": []byte(dockerfile)},
		"ranges": []any{map[string]any{"start": map[string]int{"line": 2}, "end": map[string]int{"line": 2}}},
	})
	return msg(nil).Num(1, 2).Str(2, "process \"/bin/sh -c make\" did not complete successfully: exit code: 2").
		Sub(3, msg(nil).Str(1, "github.com/moby/buildkit/stack.Stack+json").Sub(2, msg(`{"frames":[]}`))).
		Sub(3, msg(nil).Str(1, "github.com/moby/buildkit/errdefs.Source+json").Sub(2, source)).
		Sub(3, msg(nil).Str(1, "github.com/moby/buildkit/errdefs.Vertex+json").Sub(2, msg(`{"digest":"sha256:b"}`)))
}

type daemon = buildhisttest.Daemon

func serve(t *testing.T, d *daemon) *Client {
	t.Helper()
	c := NewClient(Dialer(buildhisttest.Serve(t, d)))
	t.Cleanup(c.Close)
	return c
}

func newDaemon() *daemon {
	d := buildhisttest.New(
		eventMsg(EventComplete, recordMsg("old", "shop:1", t0.Add(-time.Hour), 3*time.Second, 0, "")),
		eventMsg(EventComplete, recordMsg("bad", "shop:2", t0, 2*time.Second, 2, "exit code: 2")),
		eventMsg(EventStarted, recordMsg("now", "shop:3", t0.Add(time.Minute), 0, 0, "")),
	)
	d.Status = statusMsg()
	d.Blobs = map[string][]byte{
		"sha256:trace": []byte(traceText),
		"sha256:prov":  []byte(provenanceText()),
		"sha256:fail":  failureMsg(),
	}
	return d
}

func TestHistoryListsTheNewestFirst(t *testing.T) {
	c := serve(t, newDaemon())
	recs, err := c.History(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, r := range recs {
		refs = append(refs, r.Ref)
	}
	if !slices.Equal(refs, []string{"now", "bad", "old"}) {
		t.Fatalf("listed %v", refs)
	}
	now, bad, old := recs[0], recs[1], recs[2]
	if now.State() != Running || bad.State() != Failed || old.State() != Completed {
		t.Errorf("states %v %v %v", now.State(), bad.State(), old.State())
	}
	if old.Name() != "shop:1" || old.Target() != "app" || old.Dockerfile() != "Dockerfile" || !slices.Equal(old.Platforms(), []string{"linux/arm64"}) {
		t.Errorf("record %q %q %q %v", old.Name(), old.Target(), old.Dockerfile(), old.Platforms())
	}
	if args := old.BuildArgs(); !slices.Equal(args, []KV{{"A", "1"}, {"B", "2"}}) || !slices.Equal(old.Labels(), []KV{{"team", "core"}}) {
		t.Errorf("args %v labels %v", args, old.Labels())
	}
	if src, rev := old.VCS(); src != "https://example.com/acme/shop.git" || rev != "abc123" {
		t.Errorf("vcs %q %q", src, rev)
	}
	if old.Duration(t0) != 3*time.Second || old.CachedSteps != 2 || old.TotalSteps != 5 || old.Warnings != 1 || old.ImageDigest() != "sha256:image" {
		t.Errorf("counts of %+v", old)
	}
	if bad.Error != "exit code: 2" || bad.ExternalError == nil || old.Trace == nil || old.provenance() == nil {
		t.Errorf("descriptors of %+v and %+v", bad, old)
	}
	if now.Duration(t0.Add(90*time.Second)) != 30*time.Second {
		t.Errorf("a running build took %v", now.Duration(t0.Add(90*time.Second)))
	}
	// Canceled is not failed, and a build with no name for its result is
	// called by where it came from.
	canceled := Record{CompletedAt: t0, ErrorCode: 1, Error: "context canceled",
		FrontendAttrs: map[string]string{"vcs:source": "ssh://git@example.com/acme/shop.git", "vcs:localdir:context": "api", "filename": "Dockerfile.dev"}}
	if canceled.State() != Canceled || canceled.Name() != "shop/api/Dockerfile.dev" || (Record{}).Name() != "Dockerfile" {
		t.Errorf("canceled: %v %q %q", canceled.State(), canceled.Name(), Record{}.Name())
	}
}

func TestListenTellsOfWhatChanges(t *testing.T) {
	d := newDaemon()
	c := serve(t, d)
	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan Event, 8)
	done := make(chan error, 1)
	go func() { done <- c.Listen(ctx, func(ev Event) { got <- ev }) }()
	for range 3 {
		<-got
	}
	d.Events <- eventMsg(EventDeleted, msg(nil).Str(1, "old"))
	if ev := <-got; ev.Type != EventDeleted || ev.Record.Ref != "old" {
		t.Errorf("got %+v", ev)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
}

func TestDetailReadsStepsTraceProvenanceAndFailure(t *testing.T) {
	c := serve(t, newDaemon())
	recs, err := c.History(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Detail(t.Context(), recs[2]) // old: completed
	if err != nil || len(d.Notes) > 0 {
		t.Fatalf("detail: %v, notes %v", err, d.Notes)
	}
	var names []string
	for _, s := range d.Progress.Steps {
		names = append(names, s.Name)
	}
	want := []string{"[internal] load build context", "[internal] load .dockerignore", "[app 1/3] FROM docker.io/library/alpine:3",
		"[app 2/3] RUN make", "[app 3/3] COPY . .", "exporting to image"}
	if !slices.Equal(names, want) {
		t.Fatalf("steps %q", names)
	}
	steps := d.Progress.Steps
	if run := steps[3]; run.Kind != KindExec || run.Elapsed != 2*time.Second || string(run.Log) != "make: compiling\nmake: done\n" || run.Cached {
		t.Errorf("the RUN step: %+v", run)
	}
	if from := steps[2]; from.Kind != KindPull || !from.Cached || from.Elapsed != 201*time.Millisecond {
		t.Errorf("the FROM step: %+v", from)
	}
	if ctxStep := steps[0]; ctxStep.Kind != KindTransfer || len(ctxStep.Items) != 1 || ctxStep.Items[0].Current != 2048 {
		t.Errorf("the context: %+v", ctxStep)
	}
	if steps[4].Kind != KindFile || steps[5].Kind != KindExport || !steps[1].Running() {
		t.Errorf("kinds %v %v, running %v", steps[4].Kind, steps[5].Kind, steps[1].Running())
	}
	// A build that ended: the step left open adds nothing.
	tm := d.Progress.Timing(time.Time{})
	if tm.Real != 2900*time.Millisecond || tm.Accumulated != 400*time.Millisecond+201*time.Millisecond+2*time.Second+500*time.Millisecond ||
		tm.Steps != 6 || tm.Cached != 2 || tm.ByKind[KindExec] != 2*time.Second || tm.Parallel() < 1 {
		t.Errorf("timing %+v", tm)
	}
	// One that runs: it counts to now.
	if live := d.Progress.Timing(at(3050)); live.Accumulated != tm.Accumulated+3*time.Second || live.Real != 3050*time.Millisecond {
		t.Errorf("live timing %+v", live)
	}
	if len(d.Progress.Warnings) != 1 || d.Progress.Warnings[0].Short != "NoEmptyContinuation (line 4)" || d.Progress.Warnings[0].URL == "" {
		t.Errorf("warnings %+v", d.Progress.Warnings)
	}
	plain := d.Progress.Plain()
	for _, part := range []string{"#1 [internal] load build context\n#1 transferring context: 2.05kB done\n#1 DONE 0.4s\n",
		"#3 CACHED\n", "#4 make: compiling\n#4 make: done\n#4 DONE 2.0s\n", "WARNING: NoEmptyContinuation (line 4)\n"} {
		if !strings.Contains(plain, part) {
			t.Errorf("the plain log lacks %q:\n%s", part, plain)
		}
	}

	if len(d.Spans) != 4 {
		t.Fatalf("spans %+v", d.Spans)
	}
	tree := TraceTree(d.Spans)
	var order []string
	for _, n := range tree {
		order = append(order, fmt.Sprintf("%d%s/%d", n.Depth, n.Span.Name, n.Children))
	}
	if !slices.Equal(order, []string{"0build/2", "1early/0", "1Solve/0", "0lost/0"}) {
		t.Errorf("tree %v", order)
	}
	solve := tree[2].Span
	if solve.Service != "buildkitd" || !solve.Failed || solve.Status != "exit 1" || solve.Duration() != 2*time.Second ||
		!slices.Equal(solve.Attrs, []KV{{"rpc.method", "Solve"}, {"n", "3"}, {"list", "a, b"}}) ||
		len(solve.Events) != 1 || !slices.Equal(solve.Events[0].Attrs, []KV{{"k", "true"}}) {
		t.Errorf("span %+v", solve)
	}
	if start, end := TraceBounds(d.Spans); !start.Equal(t0) || !end.Equal(t0.Add(5*time.Second)) {
		t.Errorf("bounds %v %v", start, end)
	}

	p := d.Provenance
	if p == nil || p.Frontend != "docker/dockerfile:1" || p.Dockerfile != "Dockerfile" || p.Source != dockerfile || p.Platform != "linux/arm64" ||
		!slices.Equal(p.Secrets, []string{"npm"}) || !slices.Equal(p.SSH, []string{"default"}) || !slices.Equal(p.Locals, []string{"context"}) ||
		!slices.Equal(p.Lines["sha256:b"], []int{2}) || !slices.Equal(p.Lines["sha256:d"], []int{3}) {
		t.Fatalf("provenance %+v", p)
	}
	if len(p.Dependencies) != 2 || p.Dependencies[0].Name() != "alpine:3" || p.Dependencies[0].Platform() != "linux/arm64" ||
		p.Dependencies[0].Digest != "sha256:1111" || p.Dependencies[1].Name() != "https://example.com/file.tgz" || p.Dependencies[1].Platform() != "" {
		t.Errorf("dependencies %+v", p.Dependencies)
	}

	bad, err := c.Detail(t.Context(), recs[1])
	if err != nil {
		t.Fatal(err)
	}
	f := bad.Failure
	if f == nil || !strings.HasPrefix(f.Message, "process ") || f.File != "Dockerfile" || f.Source != dockerfile || !slices.Equal(f.Lines, []int{2}) || f.Step != "sha256:b" {
		t.Errorf("failure %+v", f)
	}
	if bad.Provenance != nil || len(bad.Spans) != 0 {
		t.Errorf("a failed build has %+v", bad)
	}
}

func TestFailureDetailsAsMessages(t *testing.T) {
	source := msg(nil).Sub(1, msg(nil).Str(1, "Dockerfile").Sub(2, msg(dockerfile))).
		Sub(2, msg(nil).Sub(1, msg(nil).Num(1, 2)).Sub(2, msg(nil).Num(1, 3)))
	data := msg(nil).Num(1, 2).Str(2, "failed").
		Sub(3, msg(nil).Str(1, "type.googleapis.com/errdefs.Source").Sub(2, source)).
		Sub(3, msg(nil).Str(1, "type.googleapis.com/errdefs.Vertex").Sub(2, msg(nil).Str(1, "sha256:x")))
	f, err := ParseFailure(data)
	if err != nil || f.Message != "failed" || f.Source != dockerfile || !slices.Equal(f.Lines, []int{2, 3}) || f.Step != "sha256:x" {
		t.Errorf("failure %+v: %v", f, err)
	}
}

func TestBlobLimitsDeleteAndErrors(t *testing.T) {
	d := newDaemon()
	c := serve(t, d)
	ctx := t.Context()
	if data, err := c.Blob(ctx, "sha256:trace", 1<<20); err != nil || string(data) != traceText {
		t.Errorf("blob: %d bytes, %v", len(data), err)
	}
	if _, err := c.Blob(ctx, "sha256:trace", 16); !errors.Is(err, errTooLarge) {
		t.Errorf("a blob past its limit: %v", err)
	}
	var st *StatusError
	if _, err := c.Blob(ctx, "sha256:none", 1<<20); !errors.As(err, &st) || st.Code != 5 {
		t.Errorf("a blob that is not there: %v", err)
	}
	if err := c.Delete(ctx, "old"); err != nil || !slices.Equal(d.Deleted(), []string{"old"}) {
		t.Errorf("delete: %v, %v", err, d.Deleted())
	}
	d.Fail = map[string]int{methodListen: 14}
	if _, err := c.History(ctx); !errors.As(err, &st) || st.Code != 14 || st.Message != "not here" {
		t.Errorf("a call the daemon refuses: %v", err)
	}
	// What cannot be read of a detail is told of, and the rest stands.
	delete(d.Blobs, "sha256:trace")
	d.Fail = nil
	recs, _ := c.History(ctx)
	det, err := c.Detail(ctx, recs[2])
	if err != nil || len(det.Notes) != 1 || !strings.HasPrefix(det.Notes[0], "trace: ") || det.Provenance == nil || len(det.Progress.Steps) == 0 {
		t.Errorf("detail without its trace: %v, %+v", err, det.Notes)
	}
}

func TestMalformedMessagesAreErrors(t *testing.T) {
	if _, err := decodeEvent([]byte{0x12, 0x7f, 0x01}); !errors.Is(err, errProto) {
		t.Errorf("a cut message: %v", err)
	}
	if _, err := ParseTrace(strings.NewReader(`{"Name":"a"} {bad`)); err == nil {
		t.Error("a broken trace parsed")
	}
	if _, err := ParseProvenance([]byte("nope")); err == nil {
		t.Error("a broken provenance parsed")
	}
	if p, err := ParseProvenance([]byte(`{"predicate":` + provenanceText() + `}`)); err != nil || p.Source != dockerfile {
		t.Errorf("a statement's predicate: %v", err)
	}
}

func TestStepLogKeepsItsEnd(t *testing.T) {
	var f Folder
	line := strings.Repeat("x", 1023) + "\n"
	f.Add(Status{Vertexes: []Vertex{{Digest: "d", Name: "RUN big", Started: at(0)}}})
	for range (maxStepLog >> 10) + 8 {
		f.Add(Status{Logs: []VertexLog{{Vertex: "d", Data: []byte(line)}}})
	}
	p := f.Progress()
	if s := p.Steps[0]; !s.Clipped || len(s.Log) > maxStepLog || len(s.Log)%1024 != 0 || !strings.Contains(p.Plain(), "[output clipped]") {
		t.Errorf("kept %d bytes, clipped %v", len(s.Log), s.Clipped)
	}
}

func TestCacheKeepsRecordsAndDetails(t *testing.T) {
	c := Cache{Dir: t.TempDir() + "/builds"}
	if c.Records() != nil {
		t.Error("an empty cache lists builds")
	}
	a := Record{Ref: "a", Generation: 2, CreatedAt: t0, CompletedAt: t0.Add(time.Second), FrontendAttrs: map[string]string{"target": "x"}}
	b := Record{Ref: "../b", CreatedAt: t0}
	if err := c.SaveRecords([]Record{a, b}); err != nil {
		t.Fatal(err)
	}
	got := c.Records()
	if len(got) != 2 || !got[0].Same(a) || got[0].Target() != "x" || got[1].Ref != "../b" {
		t.Fatalf("kept %+v", got)
	}
	da := Detail{Ref: "a", Generation: 2, Progress: Progress{Steps: []Step{{Name: "RUN x", Log: []byte("out\n"), Elapsed: time.Second}}},
		Spans: []Span{{ID: "s", Name: "span", Start: t0, End: t0.Add(time.Second)}}, Provenance: &Provenance{Source: "FROM x\n"}}
	if err := c.SaveDetail(da); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveDetail(Detail{Ref: "../b"}); err != nil {
		t.Fatal(err)
	}
	d, ok := c.Detail(a)
	if !ok || string(d.Progress.Steps[0].Log) != "out\n" || d.Spans[0].Duration() != time.Second || d.Provenance.Source != "FROM x\n" {
		t.Errorf("detail %+v, %v", d, ok)
	}
	// One of a build as it was before it was built again is not its detail.
	a.Generation = 3
	if _, ok := c.Detail(a); ok {
		t.Error("a detail of another generation was kept")
	}
	// A build that left the list takes its detail with it; none is written
	// outside the cache's directory.
	if err := c.SaveRecords([]Record{b}); err != nil {
		t.Fatal(err)
	}
	a.Generation = 2
	if _, ok := c.Detail(a); ok {
		t.Error("the detail of a build that is gone was kept")
	}
	if _, ok := c.Detail(b); !ok {
		t.Error("the detail of a build that is listed was dropped")
	}
	c.RemoveDetail("../b")
	if _, ok := c.Detail(b); ok {
		t.Error("a removed detail was kept")
	}
}
