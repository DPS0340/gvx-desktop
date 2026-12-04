package kubeapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestHelmReleasesInstallAndDelete(t *testing.T) {
	var patchedPath string
	var patchedBody map[string]any
	var deletedPath string

	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/helm.cattle.io/v1/helmcharts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "redis", "namespace": "kube-system"},
					"spec": map[string]any{
						"chart":           "oci://registry-1.docker.io/bitnamicharts/redis",
						"version":         "20.1.0",
						"targetNamespace": "cache",
						"valuesContent":   "architecture: standalone\n",
					},
					"status": map[string]any{"jobName": "helm-install-redis"},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/secrets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"metadata": map[string]any{
							"name":      "sh.helm.release.v1.redis.v2",
							"namespace": "cache",
							"labels":    map[string]string{"owner": "helm", "name": "redis", "version": "2", "status": "deployed"},
						},
					},
					{
						"metadata": map[string]any{
							"name":      "sh.helm.release.v1.cli-app.v1",
							"namespace": "default",
							"labels":    map[string]string{"owner": "helm", "name": "cli-app", "version": "1", "status": "deployed"},
						},
					},
				},
			})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/apis/helm.cattle.io/v1/namespaces/kube-system/helmcharts/"):
			patchedPath = r.URL.Path + "?" + r.URL.RawQuery
			_ = json.NewDecoder(r.Body).Decode(&patchedBody)
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/apis/helm.cattle.io/v1/namespaces/"):
			deletedPath = r.URL.Path
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})

	rels, err := c.HelmReleases(context.Background())
	if err != nil {
		t.Fatalf("HelmReleases: %v", err)
	}
	if len(rels) != 2 {
		t.Fatalf("got %d releases, want 2: %+v", len(rels), rels)
	}
	// cache/redis merged HelmChart + Helm v3 secret
	if rels[0].Name != "redis" || rels[0].Namespace != "cache" || !rels[0].ManagedByK3s || rels[0].Status != "deployed" || rels[0].Revision != 2 || rels[0].JobName != "helm-install-redis" {
		t.Fatalf("unexpected merged release: %+v", rels[0])
	}
	// default/cli-app from helm CLI secret
	if rels[1].Name != "cli-app" || rels[1].ManagedByK3s || rels[1].Status != "deployed" {
		t.Fatalf("unexpected CLI release: %+v", rels[1])
	}

	err = c.InstallHelmChart(context.Background(), HelmInstallRequest{
		ReleaseName:     "cert-manager",
		TargetNamespace: "cert-manager",
		Repo:            "https://charts.jetstack.io",
		Chart:           "cert-manager",
		Version:         "1.16.1",
		ValuesContent:   "crds:\n  enabled: true\n",
	})
	if err != nil {
		t.Fatalf("InstallHelmChart: %v", err)
	}
	if !strings.Contains(patchedPath, "/helmcharts/cert-manager?fieldManager=gvx-desktop&force=true") {
		t.Fatalf("patchedPath = %q", patchedPath)
	}
	spec, _ := patchedBody["spec"].(map[string]any)
	if spec["repo"] != "https://charts.jetstack.io" || spec["chart"] != "cert-manager" || spec["targetNamespace"] != "cert-manager" || spec["createNamespace"] != true {
		t.Fatalf("unexpected patched spec: %+v", spec)
	}

	if err := c.DeleteHelmChart(context.Background(), "kube-system", "cert-manager"); err != nil {
		t.Fatalf("DeleteHelmChart: %v", err)
	}
	if deletedPath != "/apis/helm.cattle.io/v1/namespaces/kube-system/helmcharts/cert-manager" {
		t.Fatalf("deletedPath = %q", deletedPath)
	}
}
