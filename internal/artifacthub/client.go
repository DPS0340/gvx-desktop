// Package artifacthub queries the public Artifact Hub REST API for Helm
// charts (kind=0): searching/browsing charts and fetching chart metadata,
// available versions, repository URLs, and default values.yaml.
package artifacthub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	baseURL    = "https://artifacthub.io"
	httpClient = &http.Client{Timeout: 15 * time.Second}
)

// Endpoint overrides the Artifact Hub base URL for tests and returns a restore
// function.
func Endpoint(raw string) func() {
	prev := baseURL
	baseURL = strings.TrimRight(raw, "/")
	return func() { baseURL = prev }
}

// Repository describes the upstream Helm chart repository indexed on Artifact Hub.
type Repository struct {
	Name              string `json:"name"`
	DisplayName       string `json:"display_name"`
	URL               string `json:"url"`
	Official          bool   `json:"official"`
	VerifiedPublisher bool   `json:"verified_publisher"`
	OrganizationName  string `json:"organization_name"`
	UserAlias         string `json:"user_alias"`
}

// Package is one Helm chart returned by Artifact Hub search.
type Package struct {
	PackageID      string     `json:"package_id"`
	Name           string     `json:"name"`
	NormalizedName string     `json:"normalized_name"`
	Description    string     `json:"description"`
	Version        string     `json:"version"`
	AppVersion     string     `json:"app_version"`
	Stars          int        `json:"stars"`
	Official       bool       `json:"official"`
	CNCF           bool       `json:"cncf"`
	Deprecated     bool       `json:"deprecated"`
	Repository     Repository `json:"repository"`
}

// Verified reports whether the chart is official or from a verified publisher.
func (p Package) Verified() bool {
	return p.Official || p.Repository.Official || p.Repository.VerifiedPublisher
}

// Publisher returns a human-readable publisher label.
func (p Package) Publisher() string {
	switch {
	case p.Repository.DisplayName != "":
		return p.Repository.DisplayName
	case p.Repository.OrganizationName != "":
		return p.Repository.OrganizationName
	case p.Repository.Name != "":
		return p.Repository.Name
	default:
		return p.Repository.UserAlias
	}
}

// Slug returns "repo/name" uniquely identifying the chart on Artifact Hub.
func (p Package) Slug() string {
	n := p.NormalizedName
	if n == "" {
		n = p.Name
	}
	return p.Repository.Name + "/" + n
}

// PageURL returns the public Artifact Hub web page URL for this chart.
func (p Package) PageURL() string {
	n := p.NormalizedName
	if n == "" {
		n = p.Name
	}
	return "https://artifacthub.io/packages/helm/" + url.PathEscape(p.Repository.Name) + "/" + url.PathEscape(n)
}

// ChartSource resolves the k3s HelmChart spec (repo, chart) pair.
// For standard HTTPS Helm repositories, repo is Repository.URL and chart is Name.
// For OCI repositories (oci://...), k3s expects repo="" and chart="oci://...".
func (p Package) ChartSource() (repo, chart string) {
	u := strings.TrimSpace(p.Repository.URL)
	if strings.HasPrefix(u, "oci://") {
		u = strings.TrimRight(u, "/")
		// Artifact Hub OCI repository URLs may either point directly to the
		// chart (oci://registry/org/chart) or to a parent prefix.
		if strings.HasSuffix(u, "/"+p.Name) {
			return "", u
		}
		return "", u + "/" + p.Name
	}
	return u, p.Name
}

// VersionInfo describes one published chart version on Artifact Hub.
type VersionInfo struct {
	Version                 string `json:"version"`
	ContainsSecurityUpdates bool   `json:"contains_security_updates"`
	Prerelease              bool   `json:"prerelease"`
	TS                      int64  `json:"ts"`
}

// PackageDetail is the full metadata for a Helm chart on Artifact Hub,
// including available versions and default values.yaml.
type PackageDetail struct {
	Package
	ContentURL        string        `json:"content_url"`
	HomeURL           string        `json:"home_url"`
	DefaultValues     string        `json:"default_values"`
	AvailableVersions []VersionInfo `json:"available_versions"`
}

// SearchOptions filters Artifact Hub Helm chart search results.
type SearchOptions struct {
	Limit        int
	OfficialOnly bool
	VerifiedOnly bool
}

// Search queries Artifact Hub for Helm charts (kind=0). When query is empty,
// popular charts ordered by stars are returned.
func Search(ctx context.Context, query string, opts SearchOptions) ([]Package, error) {
	limit := opts.Limit
	if limit <= 0 || limit > 60 {
		limit = 20
	}
	q := url.Values{}
	q.Set("kind", "0")
	q.Set("limit", strconv.Itoa(limit))
	q.Set("facets", "false")
	q.Set("deprecated", "false")
	if trimmed := strings.TrimSpace(query); trimmed != "" {
		q.Set("ts_query_web", trimmed)
	} else {
		q.Set("sort", "stars")
	}
	if opts.OfficialOnly {
		q.Set("official", "true")
	}
	if opts.VerifiedOnly {
		q.Set("verified_publisher", "true")
	}
	var resp struct {
		Packages []Package `json:"packages"`
	}
	if err := getJSON(ctx, baseURL+"/api/v1/packages/search?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	return resp.Packages, nil
}

// GetPackage fetches detailed metadata (versions, repo URL, default values.yaml)
// for a Helm chart on Artifact Hub. When version is empty, the latest version
// is returned.
func GetPackage(ctx context.Context, repo, name, version string) (PackageDetail, error) {
	path := baseURL + "/api/v1/packages/helm/" + url.PathEscape(repo) + "/" + url.PathEscape(name)
	if v := strings.TrimSpace(version); v != "" {
		path += "/" + url.PathEscape(v)
	}
	var detail PackageDetail
	if err := getJSON(ctx, path, &detail); err != nil {
		return PackageDetail{}, err
	}
	return detail, nil
}

func getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "gvx-desktop")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("artifacthub: %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
