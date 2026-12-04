package buildhist

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"time"
)

// StepKind is what a step of a build spends its time on.
type StepKind int

// The kinds of steps, in the order a build's time is told by them.
const (
	KindTransfer StepKind = iota // files sent by the client: the context, the Dockerfile
	KindPull                     // images resolved and pulled
	KindExec                     // commands run
	KindFile                     // files copied and directories made
	KindExport                   // the result written out
	KindOther
	kindCount
)

// Kinds are the kinds of steps, in order.
var Kinds = [...]StepKind{KindTransfer, KindPull, KindExec, KindFile, KindExport, KindOther}

// Step is a step of a build with what is known of it by now.
type Step struct {
	Digest    string         `json:"digest"`
	Name      string         `json:"name"`
	Kind      StepKind       `json:"kind"`
	Cached    bool           `json:"cached,omitempty"`
	Started   time.Time      `json:"started,omitzero"`
	Completed time.Time      `json:"completed,omitzero"`
	Elapsed   time.Duration  `json:"elapsed,omitempty"` // of all its runs, ended ones
	Error     string         `json:"error,omitempty"`
	Log       []byte         `json:"log,omitempty"`
	Clipped   bool           `json:"clipped,omitempty"` // the log's start was dropped
	Items     []VertexStatus `json:"items,omitempty"`
}

// Running reports whether the step has started and not ended.
func (s Step) Running() bool { return !s.Started.IsZero() && s.Completed.IsZero() }

// Progress is a build's steps in the order they started, and its warnings.
type Progress struct {
	Steps    []Step          `json:"steps"`
	Warnings []VertexWarning `json:"warnings,omitempty"`
}

// maxStepLog is how much of a step's output is kept: its end.
const maxStepLog = 512 << 10

// Folder gathers a build's progress from the parts the daemon sends of it.
type Folder struct {
	steps map[string]*foldStep
	order []string
	warns []VertexWarning
}

type foldStep struct {
	Step
	runs  map[int64]time.Duration // by when each started
	items map[string]int
}

// Add takes in a part of the progress.
func (f *Folder) Add(s Status) {
	if f.steps == nil {
		f.steps = map[string]*foldStep{}
	}
	step := func(digest string) *foldStep {
		st := f.steps[digest]
		if st == nil {
			st = &foldStep{Step: Step{Digest: digest}, runs: map[int64]time.Duration{}, items: map[string]int{}}
			f.steps[digest] = st
			f.order = append(f.order, digest)
		}
		return st
	}
	for _, v := range s.Vertexes {
		st := step(v.Digest)
		if v.Name != "" {
			st.Name, st.Kind = v.Name, kindOf(v.Name)
		}
		if v.Error != "" {
			st.Error = v.Error
		}
		if v.Started.IsZero() {
			continue
		}
		st.Cached = v.Cached
		if st.Started.IsZero() || v.Started.Before(st.Started) {
			st.Started = v.Started
		}
		// A step may run more than once: its time is of all its runs, and
		// it has ended when the one told of last has.
		st.Completed = v.Completed
		if !v.Completed.IsZero() {
			st.runs[v.Started.UnixNano()] = max(0, v.Completed.Sub(v.Started))
			st.Elapsed = 0
			for _, d := range st.runs {
				st.Elapsed += d
			}
		}
	}
	for _, it := range s.Statuses {
		st := step(it.Vertex)
		if at, ok := st.items[it.ID]; ok {
			st.Items[at] = it
		} else {
			st.items[it.ID] = len(st.Items)
			st.Items = append(st.Items, it)
		}
	}
	for _, l := range s.Logs {
		st := step(l.Vertex)
		st.Log = append(st.Log, l.Data...)
		if over := len(st.Log) - maxStepLog; over > 0 {
			// Drop whole lines from the start.
			if nl := bytes.IndexByte(st.Log[over:], '\n'); nl >= 0 {
				over += nl + 1
			}
			st.Log = append(st.Log[:0], st.Log[over:]...)
			st.Clipped = true
		}
	}
	f.warns = append(f.warns, s.Warnings...)
}

// Progress is what the folder has gathered: the steps that started, in
// that order.
func (f *Folder) Progress() Progress {
	var p Progress
	for _, d := range f.order {
		st := f.steps[d]
		if st.Started.IsZero() && st.Error == "" {
			continue // never run: what a cached step would have needed
		}
		s := st.Step
		s.Log = slices.Clone(s.Log)
		s.Items = slices.Clone(s.Items)
		p.Steps = append(p.Steps, s)
	}
	slices.SortStableFunc(p.Steps, func(a, b Step) int { return a.Started.Compare(b.Started) })
	p.Warnings = slices.Clone(f.warns)
	return p
}

// kindOf tells what a step does from its name, which the Dockerfile
// frontend makes of its instruction: "[stage 2/5] RUN make".
func kindOf(name string) StepKind {
	lower := strings.ToLower(name)
	instr := name
	if at := strings.Index(name, "] "); strings.HasPrefix(name, "[") && at >= 0 {
		instr = name[at+2:]
	}
	word, _, _ := strings.Cut(strings.TrimSpace(instr), " ")
	switch {
	case strings.HasPrefix(lower, "[internal] load build context"), strings.HasPrefix(lower, "[internal] load build definition"),
		strings.HasPrefix(lower, "[internal] load .dockerignore"), strings.HasPrefix(lower, "[context "),
		strings.HasPrefix(lower, "[internal] load remote build context"), strings.HasPrefix(lower, "[internal] preparing"):
		return KindTransfer
	case strings.HasPrefix(lower, "[internal] load metadata for"), strings.HasPrefix(lower, "resolve image config for"),
		strings.HasPrefix(lower, "docker-image://"), strings.HasPrefix(lower, "oci-layout://"), word == "FROM":
		return KindPull
	case word == "RUN":
		return KindExec
	case word == "COPY", word == "ADD", word == "WORKDIR":
		return KindFile
	case strings.HasPrefix(lower, "exporting"), strings.HasPrefix(lower, "importing cache"), strings.HasPrefix(lower, "pushing"),
		strings.HasPrefix(lower, "preparing build cache"), strings.HasPrefix(lower, "sending tarball"), strings.HasPrefix(lower, "writing "):
		return KindExport
	}
	return KindOther
}

// Timing is where a build's time went.
type Timing struct {
	Real        time.Duration            // from its first step's start to its last's end
	Accumulated time.Duration            // of all its steps together
	ByKind      [kindCount]time.Duration // the same, by what the steps did
	Steps       int
	Cached      int
}

// Parallel is how many steps ran at once, on average: the steps' time over
// the build's.
func (t Timing) Parallel() float64 {
	if t.Real <= 0 {
		return 0
	}
	return float64(t.Accumulated) / float64(t.Real)
}

// Timing is where the build's time went: by now for a build that runs,
// and for one that has ended, which the zero time says, in the steps that
// ended with it.
func (p Progress) Timing(now time.Time) Timing {
	var t Timing
	var first, last time.Time
	for _, s := range p.Steps {
		if s.Started.IsZero() {
			continue
		}
		t.Steps++
		if s.Cached {
			t.Cached++
		}
		d := s.Elapsed
		end := s.Completed
		switch {
		case !end.IsZero():
		case now.IsZero():
			// Left unended by a build that ended: it took what its ended
			// runs did.
			end = s.Started.Add(d)
		default:
			end = now
			d += max(0, now.Sub(s.Started))
		}
		t.Accumulated += d
		t.ByKind[s.Kind] += d
		if first.IsZero() || s.Started.Before(first) {
			first = s.Started
		}
		if end.After(last) {
			last = end
		}
	}
	if !first.IsZero() {
		t.Real = max(0, last.Sub(first))
	}
	return t
}

// Plain is the build's progress as text, as a terminal without colors
// shows a build: each step with its number, its output, and how it ended.
func (p Progress) Plain() string {
	var b strings.Builder
	for i, s := range p.Steps {
		n := i + 1
		fmt.Fprintf(&b, "#%d %s\n", n, s.Name)
		for _, it := range s.Items {
			line := it.ID
			if it.Total > 0 {
				line += fmt.Sprintf(" %s / %s", byteSize(it.Current), byteSize(it.Total))
			} else if it.Current > 0 {
				line += " " + byteSize(it.Current)
			}
			if !it.Completed.IsZero() {
				line += " done"
			}
			fmt.Fprintf(&b, "#%d %s\n", n, line)
		}
		if s.Clipped {
			fmt.Fprintf(&b, "#%d [output clipped]\n", n)
		}
		for line := range strings.Lines(string(s.Log)) {
			fmt.Fprintf(&b, "#%d %s\n", n, strings.TrimRight(line, "\r\n"))
		}
		switch {
		case s.Error != "":
			fmt.Fprintf(&b, "#%d ERROR: %s\n", n, s.Error)
		case s.Cached:
			fmt.Fprintf(&b, "#%d CACHED\n", n)
		case !s.Completed.IsZero():
			fmt.Fprintf(&b, "#%d DONE %.1fs\n", n, s.Elapsed.Seconds())
		}
		b.WriteByte('\n')
	}
	for _, w := range p.Warnings {
		fmt.Fprintf(&b, "WARNING: %s\n", w.Short)
	}
	return b.String()
}

func byteSize(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f%cB", float64(n)/float64(div), "kMGTPE"[exp])
}
