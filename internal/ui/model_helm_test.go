package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

func TestHelmTabAndArtifactHubDialog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/packages/search":
			_, _ = w.Write([]byte(`{
				"packages": [
					{
						"package_id": "p1",
						"name": "redis",
						"normalized_name": "redis",
						"version": "19.5.0",
						"app_version": "7.2.5",
						"description": "In-memory data structure store",
						"stars": 320,
						"repository": {
							"name": "bitnami",
							"display_name": "Bitnami",
							"url": "oci://registry-1.docker.io/bitnamicharts",
							"verified_publisher": true
						}
					}
				]
			}`))
		case "/api/v1/packages/helm/bitnami/redis/19.5.0":
			_, _ = w.Write([]byte(`{
				"package_id": "p1",
				"name": "redis",
				"normalized_name": "redis",
				"version": "19.5.0",
				"default_values": "architecture: standalone\n",
				"repository": {
					"name": "bitnami",
					"url": "oci://registry-1.docker.io/bitnamicharts",
					"verified_publisher": true
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Cleanup(artifacthub.Endpoint(srv.URL))

	m, p, _ := kubeModel(t, true)
	m.Offline = true
	m.Pods.Set(Listing[kubeapi.Pod]{Loaded: true})
	m.HelmReleases.Set(Listing[kubeapi.HelmRelease]{
		Loaded: true,
		Items: []kubeapi.HelmRelease{
			{
				Name:           "cert-manager",
				Namespace:      "cert-manager",
				Chart:          "cert-manager",
				Repo:           "https://charts.jetstack.io",
				Version:        "v1.16.2",
				Status:         "deployed",
				Revision:       1,
				ManagedByK3s:   true,
				ChartNamespace: kubeapi.HelmChartNamespace,
			},
		},
	})
	m.Go(PageHelm)
	for range 3 {
		p.Frame()
	}

	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text {
				return true
			}
		}
		return false
	}
	if !shows("cert-manager") || !shows("v1.16.2") {
		t.Fatalf("Helm tab missing release row:\n%s", p.Semantics())
	}

	// Open Artifact Hub browser and search.
	m.Offline = false
	m.OpenHelmInstall()
	settle(t, p, func() bool { return len(ggui.Peek(m.HelmSearchResults)) == 1 }, "artifacthub search results")
	pkgs := ggui.Peek(m.HelmSearchResults)
	if pkgs[0].Name != "redis" || !pkgs[0].Verified() {
		t.Fatalf("unexpected search result: %+v", pkgs[0])
	}

	// Pick the OCI chart and confirm detail + default values load.
	m.PickArtifactHubPackage(pkgs[0])
	settle(t, p, func() bool { return ggui.Peek(m.HelmSelected).DefaultValues != "" }, "artifacthub package detail")
	if got := ggui.Peek(m.HelmChartName); got != "oci://registry-1.docker.io/bitnamicharts/redis" {
		t.Fatalf("HelmChartName = %q", got)
	}
	if got := ggui.Peek(m.HelmChartRepo); got != "" {
		t.Fatalf("HelmChartRepo = %q, want empty for OCI chart", got)
	}
	m.LoadDefaultHelmValues()
	if got := ggui.Peek(m.HelmValues); got != "architecture: standalone\n" {
		t.Fatalf("HelmValues = %q", got)
	}

	// Open upgrade mode for an existing release.
	m.OpenHelmUpgrade(ggui.Peek(m.HelmReleases).Items[0])
	p.Frame()
	if !ggui.Peek(m.HelmEditingExisting) || ggui.Peek(m.HelmReleaseName) != "cert-manager" {
		t.Fatalf("OpenHelmUpgrade did not prefill existing release")
	}
}
