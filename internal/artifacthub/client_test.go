package artifacthub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchAndGetPackage(t *testing.T) {
	var gotSearchQuery, gotDetailPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/packages/search":
			gotSearchQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"packages": []map[string]any{
					{
						"package_id":      "p1",
						"name":            "redis",
						"normalized_name": "redis",
						"description":     "Redis in-memory data store",
						"version":         "20.1.0",
						"app_version":     "7.4.0",
						"stars":           420,
						"repository": map[string]any{
							"name":               "bitnami",
							"display_name":       "Bitnami",
							"url":                "oci://registry-1.docker.io/bitnamicharts/redis",
							"verified_publisher": true,
						},
					},
					{
						"package_id":      "p2",
						"name":            "cert-manager",
						"normalized_name": "cert-manager",
						"description":     "X.509 certificate management",
						"version":         "1.16.1",
						"app_version":     "v1.16.1",
						"stars":           900,
						"official":        true,
						"repository": map[string]any{
							"name": "jetstack",
							"url":  "https://charts.jetstack.io",
						},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v1/packages/helm/"):
			gotDetailPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"package_id":      "p2",
				"name":            "cert-manager",
				"normalized_name": "cert-manager",
				"version":         "1.16.1",
				"app_version":     "v1.16.1",
				"content_url":     "https://charts.jetstack.io/charts/cert-manager-v1.16.1.tgz",
				"default_values":  "installCRDs: true\nreplicaCount: 1\n",
				"available_versions": []map[string]any{
					{"version": "1.16.1"},
					{"version": "1.16.0"},
				},
				"repository": map[string]any{
					"name": "jetstack",
					"url":  "https://charts.jetstack.io",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer Endpoint(srv.URL)()

	pkgs, err := Search(context.Background(), "redis", SearchOptions{Limit: 10, VerifiedOnly: true})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !strings.Contains(gotSearchQuery, "kind=0") || !strings.Contains(gotSearchQuery, "ts_query_web=redis") || !strings.Contains(gotSearchQuery, "verified_publisher=true") {
		t.Fatalf("unexpected search query: %q", gotSearchQuery)
	}
	if len(pkgs) != 2 {
		t.Fatalf("got %d packages, want 2", len(pkgs))
	}
	// OCI chart source
	if repo, chart := pkgs[0].ChartSource(); repo != "" || chart != "oci://registry-1.docker.io/bitnamicharts/redis" {
		t.Fatalf("OCI ChartSource = (%q, %q)", repo, chart)
	}
	// HTTPS chart source
	if repo, chart := pkgs[1].ChartSource(); repo != "https://charts.jetstack.io" || chart != "cert-manager" {
		t.Fatalf("HTTPS ChartSource = (%q, %q)", repo, chart)
	}

	detail, err := GetPackage(context.Background(), "jetstack", "cert-manager", "1.16.1")
	if err != nil {
		t.Fatalf("GetPackage: %v", err)
	}
	if gotDetailPath != "/api/v1/packages/helm/jetstack/cert-manager/1.16.1" {
		t.Fatalf("detail path = %q", gotDetailPath)
	}
	if !strings.Contains(detail.DefaultValues, "installCRDs: true") || len(detail.AvailableVersions) != 2 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
}
