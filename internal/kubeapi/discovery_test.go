package kubeapi

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

// What a cluster serves is listed as Helm names it to a chart: versions,
// and the kinds of each, without the subresources.
func TestAPIVersions(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api":
			_, _ = w.Write([]byte(`{"versions":["v1"]}`))
		case "/apis":
			_, _ = w.Write([]byte(`{"groups":[{"name":"apps","versions":[{"groupVersion":"apps/v1"}]},{"name":"metrics.k8s.io","versions":[{"groupVersion":"metrics.k8s.io/v1beta1"}]}]}`))
		case "/api/v1":
			_, _ = w.Write([]byte(`{"resources":[{"name":"pods","kind":"Pod"},{"name":"pods/log","kind":"Pod"},{"name":"services","kind":"Service"}]}`))
		case "/apis/apps/v1":
			_, _ = w.Write([]byte(`{"resources":[{"name":"deployments","kind":"Deployment"},{"name":"deployments/scale","kind":"Scale"}]}`))
		default:
			// An aggregated API that is down.
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	got, err := c.APIVersions(context.Background())
	want := []string{"apps/v1", "apps/v1/Deployment", "metrics.k8s.io/v1beta1", "v1", "v1/Pod", "v1/Service"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("APIVersions = %v, %v; want %v", got, err, want)
	}
}
