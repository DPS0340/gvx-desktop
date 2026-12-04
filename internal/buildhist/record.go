package buildhist

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"
)

// State is how a build ended, or that it has not.
type State int

// The states of a build.
const (
	Running State = iota
	Completed
	Failed
	Canceled
)

// codeCanceled is gRPC's code for a call its caller gave up.
const codeCanceled = 1

// State is how the build ended, or that it still runs.
func (r Record) State() State {
	switch {
	case r.CompletedAt.IsZero():
		return Running
	case r.Error == "" && r.ErrorCode == 0:
		return Completed
	case r.ErrorCode == codeCanceled:
		return Canceled
	}
	return Failed
}

// Duration is how long the build took, or has taken by now.
func (r Record) Duration(now time.Time) time.Duration {
	end := r.CompletedAt
	if end.IsZero() {
		end = now
	}
	if r.CreatedAt.IsZero() || end.Before(r.CreatedAt) {
		return 0
	}
	return end.Sub(r.CreatedAt)
}

// Tags are the names the build's result was given.
func (r Record) Tags() []string {
	var out []string
	for _, e := range r.Exporters {
		for name := range strings.SplitSeq(e.Attrs["name"], ",") {
			if name = strings.TrimSpace(name); name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// Target is the stage the build was told to stop at, if any.
func (r Record) Target() string { return r.FrontendAttrs["target"] }

// Dockerfile is the name of the file the build was made from.
func (r Record) Dockerfile() string {
	if f := r.FrontendAttrs["filename"]; f != "" {
		return f
	}
	return "Dockerfile"
}

// VCS is the repository the build's context was in and its revision, where
// the client said.
func (r Record) VCS() (source, revision string) {
	return r.FrontendAttrs["vcs:source"], r.FrontendAttrs["vcs:revision"]
}

// Compose is the Compose project the build was part of and its service
// in it, which Compose tells in the labels it gives the image.
func (r Record) Compose() (project, service string) {
	return r.FrontendAttrs["label:com.docker.compose.project"], r.FrontendAttrs["label:com.docker.compose.service"]
}

// Name is what to call the build: the first name of its result, or else
// where it was built from.
func (r Record) Name() string {
	if tags := r.Tags(); len(tags) > 0 {
		return tags[0]
	}
	var parts []string
	if src, _ := r.VCS(); src != "" {
		parts = append(parts, strings.TrimSuffix(path.Base(strings.TrimRight(src, "/")), ".git"))
	}
	if dir := r.FrontendAttrs["vcs:localdir:context"]; dir != "" && dir != "." {
		parts = append(parts, dir)
	}
	if f := r.Dockerfile(); f != "Dockerfile" || len(parts) == 0 {
		parts = append(parts, f)
	}
	return strings.Join(parts, "/")
}

// Platforms are the platforms the build was for, where it or its result
// says.
func (r Record) Platforms() []string {
	var out []string
	for p := range strings.SplitSeq(r.FrontendAttrs["platform"], ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) > 0 {
		return out
	}
	var refs struct {
		Platforms []struct{ ID string }
	}
	if json.Unmarshal([]byte(r.ExporterResponse["refs.platforms"]), &refs) == nil {
		for _, p := range refs.Platforms {
			if p.ID != "" {
				out = append(out, p.ID)
			}
		}
	}
	return out
}

// KV is a name and its value.
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// attrs are the build's attributes under a prefix, by name.
func (r Record) attrs(prefix string) []KV {
	var out []KV
	for k, v := range r.FrontendAttrs {
		if name, ok := strings.CutPrefix(k, prefix); ok {
			out = append(out, KV{name, v})
		}
	}
	slices.SortFunc(out, func(a, b KV) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// BuildArgs are the build's arguments, by name.
func (r Record) BuildArgs() []KV { return r.attrs("build-arg:") }

// Labels are the labels the build gave its result, by name.
func (r Record) Labels() []KV { return r.attrs("label:") }

// ImageDigest is the digest of the image the build made, where it made one.
func (r Record) ImageDigest() string {
	if d := r.ExporterResponse["containerimage.digest"]; d != "" {
		return d
	}
	if r.Result != nil && r.Result.Result != nil {
		return r.Result.Result.Digest
	}
	return ""
}

// provenance is the descriptor of the build's provenance, where it has one.
func (r Record) provenance() *Descriptor {
	find := func(info *ResultInfo) *Descriptor {
		if info == nil {
			return nil
		}
		for i, a := range info.Attestations {
			if strings.Contains(a.Annotations["in-toto.io/predicate-type"], "slsa.dev/provenance") {
				return &info.Attestations[i]
			}
		}
		return nil
	}
	if d := find(r.Result); d != nil {
		return d
	}
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range r.Results {
			if !yield(k) {
				return
			}
		}
	}) {
		info := r.Results[k]
		if d := find(&info); d != nil {
			return d
		}
	}
	return nil
}

// Same reports whether the records say the same of a build, in what a
// list of builds shows.
func (r Record) Same(o Record) bool {
	return r.Ref == o.Ref && r.Generation == o.Generation && r.CreatedAt.Equal(o.CreatedAt) && r.CompletedAt.Equal(o.CompletedAt) &&
		r.Error == o.Error && r.ErrorCode == o.ErrorCode && r.Pinned == o.Pinned &&
		r.CachedSteps == o.CachedSteps && r.TotalSteps == o.TotalSteps && r.CompletedSteps == o.CompletedSteps &&
		r.Warnings == o.Warnings && r.Name() == o.Name()
}
