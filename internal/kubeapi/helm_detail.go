package kubeapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// HelmResource is one object a release's manifest makes.
type HelmResource struct {
	Kind      string
	Namespace string // "" for the release's own, or an object of the cluster
	Name      string
}

// HelmRevision is one revision Helm keeps of a release.
type HelmRevision struct {
	Revision int
	Status   string
	Updated  time.Time
}

// HelmDependency is a chart a release's chart brings with it.
type HelmDependency struct {
	Name    string
	Version string
}

// HelmDetail is what Helm itself recorded of a release at its latest
// revision: the chart it is of, what Helm last did and said of it, the
// values its user set, the notes the chart wrote and the objects it made.
// Found is false for a release Helm has no record of yet, as one that has
// not been installed once.
type HelmDetail struct {
	Found bool

	Name      string
	Namespace string
	Revision  int
	Status    string
	// Description is what Helm said of its last step, as "Install complete"
	// or why it failed.
	Description   string
	FirstDeployed time.Time
	LastDeployed  time.Time

	Chart            string
	ChartVersion     string
	AppVersion       string
	ChartDescription string
	Home             string
	KubeVersion      string // the Kubernetes versions the chart says it runs on
	Dependencies     []HelmDependency

	Values    string // the values set over the chart's own, as YAML
	Notes     string
	Resources []HelmResource
	History   []HelmRevision // newest first
}

// helmRecord is the part of a Helm release record that is read. The
// chart's templates and files, most of the record, are passed over.
type helmRecord struct {
	Name string `json:"name"`
	Info struct {
		FirstDeployed time.Time `json:"first_deployed"`
		LastDeployed  time.Time `json:"last_deployed"`
		Description   string    `json:"description"`
		Status        string    `json:"status"`
		Notes         string    `json:"notes"`
	} `json:"info"`
	Chart struct {
		Metadata struct {
			Name         string `json:"name"`
			Version      string `json:"version"`
			AppVersion   string `json:"appVersion"`
			Description  string `json:"description"`
			Home         string `json:"home"`
			KubeVersion  string `json:"kubeVersion"`
			Dependencies []struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"dependencies"`
		} `json:"metadata"`
	} `json:"chart"`
	Config    json.RawMessage `json:"config"`
	Manifest  string          `json:"manifest"`
	Version   int             `json:"version"`
	Namespace string          `json:"namespace"`
}

// maxHelmRecord bounds a release record as it is unpacked: Helm keeps one
// in a Secret, which holds a megabyte, packed.
const maxHelmRecord = 64 << 20

// decodeHelmRecord unpacks a release record as Helm keeps it in a Secret's
// "release" key, already out of the Secret's own base64: base64 once more,
// then gzip, when it is packed, then JSON.
func decodeHelmRecord(data []byte) (helmRecord, error) {
	var rec helmRecord
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return rec, fmt.Errorf("release record: %w", err)
	}
	if len(raw) > 3 && raw[0] == 0x1f && raw[1] == 0x8b && raw[2] == 0x08 {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return rec, fmt.Errorf("release record: %w", err)
		}
		defer zr.Close()
		raw, err = io.ReadAll(io.LimitReader(zr, maxHelmRecord))
		if err != nil {
			return rec, fmt.Errorf("release record: %w", err)
		}
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, fmt.Errorf("release record: %w", err)
	}
	return rec, nil
}

// helmManifestResources reads the objects of a release's manifest: each
// document's kind, and the name and namespace under its metadata. It reads
// the manifest's lines as Helm writes them and no more of YAML than that.
func helmManifestResources(manifest string) []HelmResource {
	var out []HelmResource
	var cur HelmResource
	inMeta := false
	flush := func() {
		if cur.Kind != "" && cur.Name != "" {
			out = append(out, cur)
		}
		cur, inMeta = HelmResource{}, false
	}
	value := func(s string) string {
		if i := strings.Index(s, " #"); i >= 0 {
			s = s[:i]
		}
		return strings.Trim(strings.TrimSpace(s), `"'`)
	}
	for line := range strings.SplitSeq(manifest, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "---" || strings.HasPrefix(line, "--- "):
			flush()
		case strings.HasPrefix(line, "kind:"):
			if cur.Kind == "" {
				cur.Kind = value(line[len("kind:"):])
			}
			inMeta = false
		case strings.HasPrefix(line, "metadata:"):
			inMeta = true
		case line != "" && line[0] != ' ' && line[0] != '#':
			inMeta = false
		case inMeta && strings.HasPrefix(line, "  name:"):
			if cur.Name == "" {
				cur.Name = value(line[len("  name:"):])
			}
		case inMeta && strings.HasPrefix(line, "  namespace:"):
			if cur.Namespace == "" {
				cur.Namespace = value(line[len("  namespace:"):])
			}
		}
	}
	flush()
	slices.SortStableFunc(out, func(a, b HelmResource) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// HelmReleaseDetail reads what Helm recorded of the release name in
// namespace, from the Secrets Helm keeps its revisions in. A release with
// none, as one whose first install has not ended, is not Found.
func (c *Client) HelmReleaseDetail(ctx context.Context, namespace, name string) (HelmDetail, error) {
	d := HelmDetail{Name: name, Namespace: namespace}
	if namespace == "" || name == "" {
		return d, errors.New("a release has a namespace and a name")
	}
	var list struct {
		Items []Secret `json:"items"`
	}
	sel := url.QueryEscape("owner=helm,name=" + name)
	path := fmt.Sprintf("/api/v1/namespaces/%s/secrets?labelSelector=%s", url.PathEscape(namespace), sel)
	if err := c.do(ctx, http.MethodGet, path, &list); err != nil {
		return d, err
	}
	var latest *Secret
	for i := range list.Items {
		sec := &list.Items[i]
		rev, _ := strconv.Atoi(sec.Metadata.Labels["version"])
		d.History = append(d.History, HelmRevision{Revision: rev, Status: sec.Metadata.Labels["status"], Updated: sec.Metadata.Created})
		if rev >= d.Revision {
			d.Revision, latest = rev, sec
		}
	}
	slices.SortFunc(d.History, func(a, b HelmRevision) int { return b.Revision - a.Revision })
	if latest == nil {
		return d, nil
	}
	d.Found, d.Status = true, latest.Metadata.Labels["status"]
	packed, err := base64.StdEncoding.DecodeString(latest.Data["release"])
	if err != nil {
		return d, fmt.Errorf("release record: %w", err)
	}
	rec, err := decodeHelmRecord(packed)
	if err != nil {
		return d, err
	}
	if rec.Info.Status != "" {
		d.Status = rec.Info.Status
	}
	d.Description = rec.Info.Description
	d.FirstDeployed, d.LastDeployed = rec.Info.FirstDeployed, rec.Info.LastDeployed
	meta := rec.Chart.Metadata
	d.Chart, d.ChartVersion, d.AppVersion = meta.Name, meta.Version, meta.AppVersion
	d.ChartDescription, d.Home, d.KubeVersion = meta.Description, meta.Home, meta.KubeVersion
	for _, dep := range meta.Dependencies {
		d.Dependencies = append(d.Dependencies, HelmDependency{Name: dep.Name, Version: dep.Version})
	}
	if v := strings.TrimSpace(string(rec.Config)); v != "" && v != "null" && v != "{}" {
		var values any
		if json.Unmarshal(rec.Config, &values) == nil {
			d.Values = MarshalYAML(values)
		}
	}
	d.Notes = strings.TrimSpace(rec.Info.Notes)
	d.Resources = helmManifestResources(rec.Manifest)
	return d, nil
}
