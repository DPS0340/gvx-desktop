package helmchart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"sigs.k8s.io/yaml"
)

// Source is where a chart is from, as a HelmChart resource names it.
type Source struct {
	// Repo is an HTTPS chart repository, "" for an OCI chart.
	Repo string
	// Chart is the chart's name in Repo, or an oci:// address.
	Chart string
	// Version is the chart's version, "" for the newest.
	Version string
	// ContentURL is the archive of that version when it is known
	// already, as Artifact Hub tells it: the repository's index is not
	// read then.
	ContentURL string
}

const (
	maxArchive = 64 << 20  // a packaged chart
	maxIndex   = 128 << 20 // a repository's index
	maxSmall   = 4 << 20   // a manifest, a token, a list of tags

	ociChartLayer = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
)

// ErrNoSource says a chart is named in no way it can be fetched by.
var ErrNoSource = errors.New("the chart has no repository to fetch it from")

// Fetch downloads a packaged chart from where a release would have it
// from: a repository anyone may read. One that asks who reads fails.
func Fetch(ctx context.Context, src Source) ([]byte, error) {
	switch {
	case strings.HasPrefix(src.Chart, "oci://"):
		return fetchOCI(ctx, src.Chart, src.Version)
	case isHTTP(src.ContentURL):
		return get(ctx, src.ContentURL, "", "", maxArchive)
	case isHTTP(src.Chart):
		// A chart may be named by its archive's address.
		return get(ctx, src.Chart, "", "", maxArchive)
	case isHTTP(src.Repo):
		u, err := indexed(ctx, src.Repo, src.Chart, src.Version)
		if err != nil {
			return nil, err
		}
		return get(ctx, u, "", "", maxArchive)
	}
	return nil, ErrNoSource
}

func isHTTP(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

// get reads what is at a URL, up to limit bytes.
func get(ctx context.Context, u, accept, token string, limit int64) ([]byte, error) {
	body, _, err := fetch(ctx, u, accept, token, limit)
	return body, err
}

// statusError is an answer that is no success.
type statusError struct {
	URL    string
	Status int
	// Challenge is what a 401 asks for.
	Challenge string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: %s", e.URL, http.StatusText(e.Status))
}

func fetch(ctx context.Context, u, accept, token string, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", "helm-chart-check")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &statusError{URL: u, Status: resp.StatusCode, Challenge: resp.Header.Get("WWW-Authenticate")}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > limit {
		return nil, nil, fmt.Errorf("%s: larger than %d MiB", u, limit>>20)
	}
	return body, resp.Header, nil
}

// newest is the highest of versions that is a release, or with none of
// those the highest there is.
func newest(versions []string) string {
	var best, bestAny *semver.Version
	var name, nameAny string
	for _, v := range versions {
		sv, err := semver.NewVersion(v)
		if err != nil {
			continue
		}
		if bestAny == nil || sv.GreaterThan(bestAny) {
			bestAny, nameAny = sv, v
		}
		if sv.Prerelease() == "" && (best == nil || sv.GreaterThan(best)) {
			best, name = sv, v
		}
	}
	if name != "" {
		return name
	}
	return nameAny
}

// sameVersion reports whether two versions are one, with or without a v.
func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// indexed finds a chart's archive in a repository's index.
func indexed(ctx context.Context, repo, name, version string) (string, error) {
	base := strings.TrimRight(repo, "/")
	raw, err := get(ctx, base+"/index.yaml", "", "", maxIndex)
	if err != nil {
		return "", fmt.Errorf("the repository's index: %w", err)
	}
	var index struct {
		Entries map[string][]struct {
			Version string   `json:"version"`
			URLs    []string `json:"urls"`
		} `json:"entries"`
	}
	if err := yaml.Unmarshal(raw, &index); err != nil {
		return "", fmt.Errorf("the repository's index: %w", err)
	}
	entries := index.Entries[name]
	if len(entries) == 0 {
		return "", fmt.Errorf("chart %q is not in %s", name, repo)
	}
	if version == "" {
		all := make([]string, len(entries))
		for i, e := range entries {
			all[i] = e.Version
		}
		version = newest(all)
	}
	for _, e := range entries {
		if !sameVersion(e.Version, version) || len(e.URLs) == 0 {
			continue
		}
		u := e.URLs[0]
		if isHTTP(u) {
			return u, nil
		}
		// An address in an index is told from where the index is.
		at, err := url.Parse(base + "/")
		if err != nil {
			return "", err
		}
		ref, err := url.Parse(u)
		if err != nil {
			return "", err
		}
		return at.ResolveReference(ref).String(), nil
	}
	return "", fmt.Errorf("chart %q has no version %s in %s", name, version, repo)
}

var challengeRE = regexp.MustCompile(`(\w+)="([^"]*)"`)

// ociToken asks for what a registry's 401 says reads a repository.
func ociToken(ctx context.Context, challenge string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return "", errors.New("the registry asks who reads it")
	}
	params := map[string]string{}
	for _, m := range challengeRE.FindAllStringSubmatch(challenge, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	if !isHTTP(params["realm"]) {
		return "", errors.New("the registry asks who reads it")
	}
	q := url.Values{}
	for _, k := range []string{"service", "scope"} {
		if params[k] != "" {
			q.Set(k, params[k])
		}
	}
	raw, err := get(ctx, params["realm"]+"?"+q.Encode(), "", "", maxSmall)
	if err != nil {
		return "", err
	}
	var out struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Token != "" {
		return out.Token, nil
	}
	return out.AccessToken, nil
}

// fetchOCI pulls a chart that a registry keeps, as anyone may.
func fetchOCI(ctx context.Context, ref, version string) ([]byte, error) {
	rest := strings.TrimPrefix(ref, "oci://")
	host, repo, ok := strings.Cut(rest, "/")
	if !ok || host == "" || repo == "" {
		return nil, fmt.Errorf("%s names no chart", ref)
	}
	// The address may carry the version, as a tag.
	if i := strings.LastIndex(repo, ":"); i >= 0 && !strings.Contains(repo[i:], "/") {
		if version == "" {
			version = repo[i+1:]
		}
		repo = repo[:i]
	}
	scheme := "https"
	if h, _, err := net.SplitHostPort(host); err == nil && (h == "localhost" || net.ParseIP(h).IsLoopback()) {
		scheme = "http"
	}
	base := scheme + "://" + host + "/v2/" + repo
	// What the registry answers its first 401 with reads the rest.
	token := ""
	read := func(u, accept string, limit int64) ([]byte, error) {
		body, err := get(ctx, u, accept, token, limit)
		var se *statusError
		if token == "" && errors.As(err, &se) && se.Status == http.StatusUnauthorized {
			if token, err = ociToken(ctx, se.Challenge); err != nil {
				return nil, err
			}
			return get(ctx, u, accept, token, limit)
		}
		return body, err
	}
	if version == "" {
		raw, err := read(base+"/tags/list", "", maxSmall)
		if err != nil {
			return nil, fmt.Errorf("the chart's versions: %w", err)
		}
		var tags struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(raw, &tags); err != nil {
			return nil, err
		}
		// A + of a version is a _ in a tag.
		for i, t := range tags.Tags {
			tags.Tags[i] = strings.ReplaceAll(t, "_", "+")
		}
		if version = newest(tags.Tags); version == "" {
			return nil, fmt.Errorf("%s has no version", ref)
		}
	}
	tag := strings.ReplaceAll(version, "+", "_")
	raw, err := read(base+"/manifests/"+tag, "application/vnd.oci.image.manifest.v1+json", maxSmall)
	if err != nil {
		return nil, fmt.Errorf("the chart's manifest: %w", err)
	}
	var manifest struct {
		Layers []struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	for _, l := range manifest.Layers {
		if l.MediaType != ociChartLayer {
			continue
		}
		blob, err := read(base+"/blobs/"+l.Digest, "", maxArchive)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(blob)
		if want, ok := strings.CutPrefix(l.Digest, "sha256:"); ok && want != hex.EncodeToString(sum[:]) {
			return nil, fmt.Errorf("%s: the chart is not what its manifest names", ref)
		}
		return blob, nil
	}
	return nil, fmt.Errorf("%s is no Helm chart", ref)
}
