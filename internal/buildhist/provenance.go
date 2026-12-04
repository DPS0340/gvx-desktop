package buildhist

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// Provenance is what a build's record says it was made from: the file
// that defined it, what it pulled in, and what it was given.
type Provenance struct {
	Frontend     string       `json:"frontend,omitempty"`   // the image of the frontend, where one was pulled
	Dockerfile   string       `json:"dockerfile,omitempty"` // the name of the file
	Source       string       `json:"source,omitempty"`     // its text
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Secrets      []string     `json:"secrets,omitempty"` // by id: their values are in no record
	SSH          []string     `json:"ssh,omitempty"`
	Locals       []string     `json:"locals,omitempty"`
	Platform     string       `json:"platform,omitempty"` // of the builder
	// Lines are the lines of the file each step was made from, by the
	// step's digest.
	Lines map[string][]int `json:"lines,omitempty"`
}

// Dependency is something a build pulled in: an image, a repository, a
// file from the network.
type Dependency struct {
	URI    string `json:"uri"`
	Digest string `json:"digest,omitempty"`
}

// Name is the dependency as a person writes it: an image's reference for a
// package URL of one, and the URI as it is otherwise.
func (d Dependency) Name() string {
	rest, ok := strings.CutPrefix(d.URI, "pkg:docker/")
	if !ok {
		return d.URI
	}
	rest, _, _ = strings.Cut(rest, "?")
	name, tag, _ := strings.Cut(rest, "@")
	if n, err := url.PathUnescape(name); err == nil {
		name = n
	}
	if t, err := url.PathUnescape(tag); err == nil {
		tag = t
	}
	if tag == "" {
		return name
	}
	return name + ":" + tag
}

// Platform is the platform an image was pulled for, where its URI says.
func (d Dependency) Platform() string {
	_, query, ok := strings.Cut(d.URI, "?")
	if !ok || !strings.HasPrefix(d.URI, "pkg:") {
		return ""
	}
	v, err := url.ParseQuery(query)
	if err != nil {
		return ""
	}
	return v.Get("platform")
}

// The parts of a SLSA provenance, version 1, that BuildKit writes and the
// package reads.
type slsaV1 struct {
	BuildDefinition struct {
		ResolvedDependencies []struct {
			URI    string            `json:"uri"`
			Digest map[string]string `json:"digest"`
		} `json:"resolvedDependencies"`
		ExternalParameters struct {
			ConfigSource struct {
				Path string `json:"path"`
			} `json:"configSource"`
			Request struct {
				Args    map[string]string `json:"args"`
				Secrets []struct {
					ID string `json:"id"`
				} `json:"secrets"`
				SSH []struct {
					ID string `json:"id"`
				} `json:"ssh"`
				Locals []struct {
					Name string `json:"name"`
				} `json:"locals"`
			} `json:"request"`
		} `json:"externalParameters"`
		InternalParameters struct {
			BuildConfig struct {
				DigestMapping map[string]string `json:"digestMapping"`
			} `json:"buildConfig"`
			BuilderPlatform string `json:"builderPlatform"`
		} `json:"internalParameters"`
	} `json:"buildDefinition"`
	RunDetails struct {
		Metadata struct {
			BuildKit struct {
				Source struct {
					Locations map[string]struct {
						Locations []struct {
							SourceIndex int `json:"sourceIndex"`
							Ranges      []struct {
								Start struct {
									Line int `json:"line"`
								} `json:"start"`
								End struct {
									Line int `json:"line"`
								} `json:"end"`
							} `json:"ranges"`
						} `json:"locations"`
					} `json:"locations"`
					Infos []struct {
						Filename string `json:"filename"`
						Data     string `json:"data"`
					} `json:"infos"`
				} `json:"source"`
			} `json:"buildkit_metadata"`
		} `json:"metadata"`
	} `json:"runDetails"`
}

// ParseProvenance reads a build's provenance: a SLSA version 1 predicate,
// alone or in the statement that holds one.
func ParseProvenance(data []byte) (Provenance, error) {
	var wrap struct {
		Predicate json.RawMessage `json:"predicate"`
	}
	if json.Unmarshal(data, &wrap) == nil && len(wrap.Predicate) > 0 {
		data = wrap.Predicate
	}
	var in slsaV1
	if err := json.Unmarshal(data, &in); err != nil {
		return Provenance{}, err
	}
	def := in.BuildDefinition
	req := def.ExternalParameters.Request
	p := Provenance{
		Frontend:   req.Args["source"],
		Dockerfile: def.ExternalParameters.ConfigSource.Path,
		Platform:   def.InternalParameters.BuilderPlatform,
	}
	for _, d := range def.ResolvedDependencies {
		dep := Dependency{URI: d.URI}
		for _, alg := range slices.Sorted(func(yield func(string) bool) {
			for k := range d.Digest {
				if !yield(k) {
					return
				}
			}
		}) {
			dep.Digest = alg + ":" + d.Digest[alg]
			break
		}
		p.Dependencies = append(p.Dependencies, dep)
	}
	for _, s := range req.Secrets {
		p.Secrets = append(p.Secrets, s.ID)
	}
	for _, s := range req.SSH {
		p.SSH = append(p.SSH, s.ID)
	}
	for _, l := range req.Locals {
		p.Locals = append(p.Locals, l.Name)
	}
	src := in.RunDetails.Metadata.BuildKit.Source
	if len(src.Infos) > 0 {
		if p.Dockerfile == "" {
			p.Dockerfile = src.Infos[0].Filename
		}
		if text, err := base64.StdEncoding.DecodeString(src.Infos[0].Data); err == nil {
			p.Source = string(text)
		}
	}
	// The steps are named by digest in the build and by "stepN" where the
	// file's lines are told.
	for digest, step := range def.InternalParameters.BuildConfig.DigestMapping {
		var lines []int
		for _, loc := range src.Locations[step].Locations {
			if loc.SourceIndex != 0 {
				continue
			}
			for _, r := range loc.Ranges {
				for l := r.Start.Line; l <= max(r.Start.Line, r.End.Line) && len(lines) < 4096; l++ {
					if l > 0 && !slices.Contains(lines, l) {
						lines = append(lines, l)
					}
				}
			}
		}
		if len(lines) > 0 {
			if p.Lines == nil {
				p.Lines = map[string][]int{}
			}
			slices.Sort(lines)
			p.Lines[digest] = lines
		}
	}
	return p, nil
}
