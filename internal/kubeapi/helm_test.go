package kubeapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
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

// packHelmRecord packs a release record as Helm keeps it in a Secret: JSON,
// gzip, base64, and the Secret's own base64 over that.
func packHelmRecord(t *testing.T, rec map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	inner := base64.StdEncoding.EncodeToString(buf.Bytes())
	return base64.StdEncoding.EncodeToString([]byte(inner))
}

func TestHelmReleaseDetail(t *testing.T) {
	record := map[string]any{
		"name": "redis", "namespace": "cache", "version": 2,
		"info": map[string]any{
			"first_deployed": "2026-12-01T10:00:00Z", "last_deployed": "2026-12-02T11:30:00Z",
			"description": "Upgrade complete", "status": "deployed", "notes": "\nConnect with redis-cli.\n",
		},
		"chart": map[string]any{
			"metadata": map[string]any{
				"name": "redis", "version": "20.1.0", "appVersion": "7.4.1", "description": "An in-memory store",
				"home": "https://example.com/redis", "kubeVersion": ">=1.25.0-0",
				"dependencies": []map[string]any{{"name": "common", "version": "2.x.x"}},
			},
			"templates": []map[string]any{{"name": "templates/a.yaml", "data": "aGVsbG8="}},
		},
		"config": map[string]any{"architecture": "standalone", "auth": map[string]any{"enabled": false}},
		"manifest": "---\n# Source: redis/templates/sa.yaml\napiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: redis\n  namespace: \"cache\"\n  labels:\n    name: not-this\n" +
			"---\n# Source: redis/templates/sts.yaml\napiVersion: apps/v1\nkind: StatefulSet\nmetadata:\n  labels:\n    app: redis\n  name: redis-master # the one\nspec:\n  template:\n    metadata:\n      name: nor-this\n    spec:\n      containers:\n        - name: redis\n" +
			"---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: redis-reader\nrules: []\n",
	}
	var asked string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/secrets") {
			http.NotFound(w, r)
			return
		}
		asked = r.URL.Path + "?" + r.URL.Query().Get("labelSelector")
		if r.URL.Path != "/api/v1/namespaces/cache/secrets" {
			_, _ = io.WriteString(w, `{"items":[]}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{
				"metadata": map[string]any{"name": "sh.helm.release.v1.redis.v1", "creationTimestamp": "2026-12-01T10:00:00Z",
					"labels": map[string]string{"owner": "helm", "name": "redis", "version": "1", "status": "superseded"}},
				"data": map[string]string{"release": "bm90IHJlYWQ="},
			},
			{
				"metadata": map[string]any{"name": "sh.helm.release.v1.redis.v2", "creationTimestamp": "2026-12-02T11:30:00Z",
					"labels": map[string]string{"owner": "helm", "name": "redis", "version": "2", "status": "deployed"}},
				"data": map[string]string{"release": packHelmRecord(t, record)},
			},
		}})
	})
	d, err := c.HelmReleaseDetail(context.Background(), "cache", "redis")
	if err != nil {
		t.Fatal(err)
	}
	if asked != "/api/v1/namespaces/cache/secrets?owner=helm,name=redis" {
		t.Errorf("asked %q", asked)
	}
	if !d.Found || d.Revision != 2 || d.Status != "deployed" || d.Description != "Upgrade complete" ||
		d.Chart != "redis" || d.ChartVersion != "20.1.0" || d.AppVersion != "7.4.1" || d.KubeVersion != ">=1.25.0-0" ||
		d.Home != "https://example.com/redis" || d.Notes != "Connect with redis-cli." || d.LastDeployed.Hour() != 11 {
		t.Errorf("the record: %+v", d)
	}
	if len(d.Dependencies) != 1 || d.Dependencies[0] != (HelmDependency{"common", "2.x.x"}) {
		t.Errorf("dependencies: %+v", d.Dependencies)
	}
	if !strings.Contains(d.Values, "architecture: standalone") || !strings.Contains(d.Values, "enabled: false") {
		t.Errorf("values: %q", d.Values)
	}
	want := []HelmResource{{"ClusterRole", "", "redis-reader"}, {"ServiceAccount", "cache", "redis"}, {"StatefulSet", "", "redis-master"}}
	if !slices.Equal(d.Resources, want) {
		t.Errorf("resources: %+v", d.Resources)
	}
	if len(d.History) != 2 || d.History[0].Revision != 2 || d.History[1].Status != "superseded" {
		t.Errorf("history: %+v", d.History)
	}

	// A release Helm has no record of: not found, and no error.
	none, err := c.HelmReleaseDetail(context.Background(), "default", "gitlab")
	if err != nil || none.Found || none.Name != "gitlab" {
		t.Errorf("no record: %+v, %v", none, err)
	}
}
