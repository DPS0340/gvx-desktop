package helmchart

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// pack is a packaged chart of the files given, as helm package makes one.
func pack(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, text := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// suite is a chart with a chart under it that requires a value while a
// value of the suite's own says to: as a chart that issues certificates
// unless it is told not to.
func suite(extra map[string]string) map[string]string {
	files := map[string]string{
		"suite/Chart.yaml":  "apiVersion: v2\nname: suite\nversion: 1.2.3\nappVersion: \"9.0\"\nkubeVersion: \">=1.30.0-0\"\ndependencies:\n- name: issuer\n  version: \"*.*.*\"\n",
		"suite/values.yaml": "global:\n  tls:\n    issue: true\nreplicas: 1\nissuer: {}\n",
		"suite/templates/_helpers.tpl": `{{- define "suite.issues" -}}
{{- if .Values.global.tls.issue }}true{{ end -}}
{{- end -}}`,
		"suite/templates/deploy.yaml":     "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: {{ .Release.Name }}\nspec:\n  replicas: {{ .Values.replicas }}\n",
		"suite/charts/issuer/Chart.yaml":  "apiVersion: v2\nname: issuer\nversion: 0.1.0\n",
		"suite/charts/issuer/values.yaml": "{}\n",
		"suite/charts/issuer/templates/_helpers.tpl": `{{- define "issuer.on" -}}
{{- if .Values.global.tls.issue }}true{{ end -}}
{{- end -}}`,
		"suite/charts/issuer/templates/issuer.yaml": `{{- if eq "true" (include "issuer.on" .) }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}-issuer
data:
  email: {{ required "You must provide an email to associate with your TLS certificates. Please set issuer.email" .Values.email | quote }}
{{- end }}
`,
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

// A chart is rendered as helm renders it: what it requires is told while
// its own conditions ask for it, and not once they do not.
func TestCheckTellsWhatAChartRequires(t *testing.T) {
	chart := pack(t, suite(nil))
	rel := Release{Name: "suite", KubeVersion: "v1.33.1+k3s1", APIVersions: []string{"v1", "apps/v1", "apps/v1/Deployment"}}
	err := Check(chart, rel)
	if err == nil || !strings.Contains(err.Error(), "execution error at (suite/charts/issuer/templates/issuer.yaml:") ||
		!strings.Contains(err.Error(), "Please set issuer.email") {
		t.Fatalf("a chart without the value it requires: %v", err)
	}
	rel.Values = "issuer:\n  email: someone@example.com\n"
	if err := Check(chart, rel); err != nil {
		t.Errorf("with the value: %v", err)
	}
	// The condition is the chart's own, through a helper: turned off,
	// nothing is required.
	rel.Values = "global:\n  tls:\n    issue: false\n"
	if err := Check(chart, rel); err != nil {
		t.Errorf("with what requires it turned off: %v", err)
	}
	// Values that are no YAML are told as that.
	rel.Values = "issuer: [\n"
	if err := Check(chart, rel); err == nil || !strings.Contains(err.Error(), "values") {
		t.Errorf("values that are no YAML: %v", err)
	}

	info, err := Describe(chart)
	if err != nil || info != (Info{Name: "suite", Version: "1.2.3", AppVersion: "9.0", KubeVersion: ">=1.30.0-0"}) {
		t.Errorf("what the chart says of itself: %+v, %v", info, err)
	}
}

// What helm refuses before it renders is refused in helm's words: a
// cluster the chart does not run on, and values its schema does not take.
func TestCheckHoldsAChartToItsClusterAndSchema(t *testing.T) {
	off := "global:\n  tls:\n    issue: false\n"
	chart := pack(t, suite(nil))
	err := Check(chart, Release{Name: "suite", Values: off, KubeVersion: "v1.29.4+k3s1"})
	if err == nil || err.Error() != "chart requires kubeVersion: >=1.30.0-0 which is incompatible with Kubernetes v1.29.4" {
		t.Errorf("an older cluster: %v", err)
	}
	// A cluster that is not known holds no chart to its version.
	if err := Check(chart, Release{Name: "suite", Values: off}); err != nil {
		t.Errorf("a cluster that is not known: %v", err)
	}

	schema := pack(t, suite(map[string]string{
		"suite/values.schema.json": `{"type":"object","required":["domain"],"properties":{"replicas":{"type":"integer"},"domain":{"type":"string"}}}`,
	}))
	err = Check(schema, Release{Name: "suite", Values: off})
	if err == nil || !strings.Contains(err.Error(), "values don't meet the specifications of the schema") || !strings.Contains(err.Error(), "domain") {
		t.Errorf("values a schema does not take: %v", err)
	}
	if err := Check(schema, Release{Name: "suite", Values: off + "domain: a.test\n"}); err != nil {
		t.Errorf("values the schema takes: %v", err)
	}

	// A chart may render by what the cluster serves.
	caps := pack(t, suite(map[string]string{
		"suite/templates/monitor.yaml": `{{- if .Capabilities.APIVersions.Has "monitoring.example.io/v1/Monitor" }}
{{ fail "Monitors are served: set monitor.interval" }}
{{- end }}
`,
	}))
	if err := Check(caps, Release{Name: "suite", Values: off, APIVersions: []string{"v1", "apps/v1"}}); err != nil {
		t.Errorf("a cluster without the API: %v", err)
	}
	err = Check(caps, Release{Name: "suite", Values: off, APIVersions: []string{"v1", "monitoring.example.io/v1/Monitor"}})
	if err == nil || !strings.Contains(err.Error(), "Monitors are served") {
		t.Errorf("a cluster with the API: %v", err)
	}

	// Manifests that are no YAML are refused before any is sent.
	broken := pack(t, suite(map[string]string{
		"suite/templates/broken.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n data: {{ .Values.replicas }}\n",
	}))
	if err := Check(broken, Release{Name: "suite", Values: off}); err == nil || !strings.Contains(err.Error(), "YAML parse error on suite/templates/broken.yaml") {
		t.Errorf("a manifest that is no YAML: %v", err)
	}
	if err := Check([]byte("not a chart"), Release{Name: "x"}); err == nil {
		t.Errorf("what is no chart should not load")
	}
}

// A chart is fetched from where its release would have it from: the
// archive Artifact Hub names, or a repository's index.
func TestFetchFromARepository(t *testing.T) {
	old, cur := pack(t, map[string]string{"suite/Chart.yaml": "apiVersion: v2\nname: suite\nversion: 1.0.0\n"}), pack(t, suite(nil))
	var asked []string
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/charts/index.yaml", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		fmt.Fprintf(w, "apiVersion: v1\nentries:\n  suite:\n  - version: 1.2.3\n    urls: [files/suite-1.2.3.tgz]\n  - version: 2.0.0-rc.1\n    urls: [files/suite-rc.tgz]\n  - version: 1.0.0\n    urls: [%s/elsewhere/suite-1.0.0.tgz]\n", srv.URL)
	})
	mux.HandleFunc("/charts/files/suite-1.2.3.tgz", func(w http.ResponseWriter, r *http.Request) { w.Write(cur) })
	mux.HandleFunc("/elsewhere/suite-1.0.0.tgz", func(w http.ResponseWriter, r *http.Request) { w.Write(old) })
	ctx := context.Background()

	// The newest release, by an address told from where the index is.
	got, err := Fetch(ctx, Source{Repo: srv.URL + "/charts/", Chart: "suite"})
	if err != nil || !bytes.Equal(got, cur) {
		t.Fatalf("the newest version: %v", err)
	}
	// A version by its name, with or without a v, at a whole address.
	got, err = Fetch(ctx, Source{Repo: srv.URL + "/charts", Chart: "suite", Version: "v1.0.0"})
	if err != nil || !bytes.Equal(got, old) {
		t.Fatalf("a version: %v", err)
	}
	if _, err := Fetch(ctx, Source{Repo: srv.URL + "/charts", Chart: "suite", Version: "9.9.9"}); err == nil {
		t.Errorf("a version there is not should not be found")
	}
	if _, err := Fetch(ctx, Source{Repo: srv.URL + "/charts", Chart: "other"}); err == nil {
		t.Errorf("a chart there is not should not be found")
	}
	// The archive's own address spares the index.
	asked = nil
	got, err = Fetch(ctx, Source{Repo: srv.URL + "/charts", Chart: "suite", Version: "1.2.3", ContentURL: srv.URL + "/charts/files/suite-1.2.3.tgz"})
	if err != nil || !bytes.Equal(got, cur) || len(asked) != 0 {
		t.Errorf("an archive by its address: %v, index read %d times", err, len(asked))
	}
	if _, err := Fetch(ctx, Source{Chart: "suite"}); err != ErrNoSource {
		t.Errorf("a chart with no repository: %v", err)
	}
}

// A chart a registry keeps is pulled as anyone may: with the token the
// registry says reads it, and held to the digest its manifest names.
func TestFetchFromARegistry(t *testing.T) {
	chart := pack(t, suite(nil))
	sum := sha256.Sum256(chart)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer letmein" {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry.test",scope="repository:charts/suite:pull"`, srv.URL))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") != "repository:charts/suite:pull" || r.URL.Query().Get("service") != "registry.test" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"token":"letmein"}`)
	})
	mux.HandleFunc("/v2/charts/suite/tags/list", authed(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"name":"charts/suite","tags":["1.0.0","1.2.3_build.4","sha256-abc.sig","2.0.0-rc.1"]}`)
	}))
	layer := digest
	mux.HandleFunc("/v2/charts/suite/manifests/1.2.3_build.4", authed(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"schemaVersion":2,"layers":[{"mediaType":"application/vnd.cncf.helm.chart.provenance.v1.prov","digest":"sha256:00"},{"mediaType":%q,"digest":%q}]}`, ociChartLayer, layer)
	}))
	mux.HandleFunc("/v2/charts/suite/blobs/", authed(func(w http.ResponseWriter, r *http.Request) { w.Write(chart) }))
	ref := "oci://" + strings.TrimPrefix(srv.URL, "http://") + "/charts/suite"
	ctx := context.Background()

	got, err := Fetch(ctx, Source{Chart: ref})
	if err != nil || !bytes.Equal(got, chart) {
		t.Fatalf("the newest version of a chart in a registry: %v", err)
	}
	got, err = Fetch(ctx, Source{Chart: ref, Version: "1.2.3+build.4"})
	if err != nil || !bytes.Equal(got, chart) {
		t.Fatalf("a version of a chart in a registry: %v", err)
	}
	if _, err := Fetch(ctx, Source{Chart: ref, Version: "3.0.0"}); err == nil {
		t.Errorf("a version the registry has not should not be found")
	}
	// A chart that is not what its manifest names is not taken.
	layer = "sha256:" + strings.Repeat("0", 64)
	if _, err := Fetch(ctx, Source{Chart: ref, Version: "1.2.3+build.4"}); err == nil || !strings.Contains(err.Error(), "not what its manifest names") {
		t.Errorf("a chart of another digest: %v", err)
	}
}
