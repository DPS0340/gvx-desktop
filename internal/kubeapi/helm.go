package kubeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// HelmChartNamespace is the namespace where k3s's built-in helm-controller
// tracks HelmChart custom resources.
const HelmChartNamespace = "kube-system"

// HelmChart represents a k3s helm.cattle.io/v1 HelmChart resource.
type HelmChart struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Repo            string `json:"repo,omitempty"`
		Chart           string `json:"chart,omitempty"`
		Version         string `json:"version,omitempty"`
		TargetNamespace string `json:"targetNamespace,omitempty"`
		CreateNamespace bool   `json:"createNamespace,omitempty"`
		ValuesContent   string `json:"valuesContent,omitempty"`
		Bootstrap       bool   `json:"bootstrap,omitempty"`
	} `json:"spec"`
	Status struct {
		JobName string `json:"jobName,omitempty"`
	} `json:"status"`
}

// HelmRelease is a unified view of a Helm release in the cluster, combining
// k3s HelmChart CRDs (managed by helm-controller) and standard Helm v3
// release Secrets (owner=helm).
type HelmRelease struct {
	Name           string
	Namespace      string // target namespace where workloads live
	ChartNamespace string // namespace of the HelmChart CRD (usually kube-system)
	Repo           string
	Chart          string
	Version        string
	Status         string // deployed, pending-install, failed, managed, etc.
	Revision       int
	ValuesContent  string
	JobName        string
	ManagedByK3s   bool // true if backed by a helm.cattle.io/v1 HelmChart CRD
	Created        time.Time
}

func (r HelmRelease) Key() string              { return r.Namespace + "/" + r.Name }
func (r HelmRelease) Equal(o HelmRelease) bool { return reflect.DeepEqual(r, o) }

// HelmInstallRequest describes a HelmChart to install or upgrade via k3s's
// built-in helm-controller.
type HelmInstallRequest struct {
	ReleaseName     string
	TargetNamespace string
	Repo            string // HTTPS Helm repo URL (empty for oci:// charts)
	Chart           string // chart name (or oci://... / https://...tgz URL)
	Version         string // optional chart version
	ValuesContent   string // optional YAML values overrides
}

// HelmReleases lists installed Helm releases by merging k3s HelmChart CRDs
// with Helm v3 release secrets (owner=helm).
func (c *Client) HelmReleases(ctx context.Context) ([]HelmRelease, error) {
	byKey := map[string]HelmRelease{}

	// 1. k3s helm.cattle.io/v1 HelmCharts
	charts, err := list[HelmChart](ctx, c, "/apis/helm.cattle.io/v1/helmcharts")
	if err != nil {
		// Tolerate clusters without the k3s helm-controller CRD (404).
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
			return nil, err
		}
	}
	for _, ch := range charts {
		targetNS := ch.Spec.TargetNamespace
		if targetNS == "" {
			targetNS = ch.Metadata.Namespace
		}
		status := "installing"
		if ch.Metadata.Deleted != nil {
			status = "uninstalling"
		}
		rel := HelmRelease{
			Name:           ch.Metadata.Name,
			Namespace:      targetNS,
			ChartNamespace: ch.Metadata.Namespace,
			Repo:           ch.Spec.Repo,
			Chart:          ch.Spec.Chart,
			Version:        ch.Spec.Version,
			Status:         status,
			ValuesContent:  ch.Spec.ValuesContent,
			JobName:        ch.Status.JobName,
			ManagedByK3s:   true,
			Created:        ch.Metadata.Created,
		}
		byKey[rel.Key()] = rel
	}

	// 2. Standard Helm v3 release secrets (owner=helm) — enriches status/revision
	// of HelmChart-managed releases and also surfaces CLI-installed releases.
	var secretList struct {
		Items []Secret `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/secrets?labelSelector=owner%3Dhelm", &secretList); err == nil {
		type latestRev struct {
			rev     int
			status  string
			created time.Time
		}
		latest := map[string]latestRev{}
		for _, sec := range secretList.Items {
			name := sec.Metadata.Labels["name"]
			if name == "" {
				continue
			}
			rev, _ := strconv.Atoi(sec.Metadata.Labels["version"])
			key := sec.Namespace() + "/" + name
			prev, exists := latest[key]
			if !exists || rev >= prev.rev {
				latest[key] = latestRev{
					rev:     rev,
					status:  sec.Metadata.Labels["status"],
					created: sec.Metadata.Created,
				}
			}
		}
		for key, lr := range latest {
			ns, name, _ := strings.Cut(key, "/")
			if existing, ok := byKey[key]; ok {
				existing.Revision = lr.rev
				if lr.status != "" && existing.Status != "uninstalling" {
					existing.Status = lr.status
				}
				byKey[key] = existing
			} else {
				byKey[key] = HelmRelease{
					Name:      name,
					Namespace: ns,
					Status:    lr.status,
					Revision:  lr.rev,
					Created:   lr.created,
				}
			}
		}
	}

	out := make([]HelmRelease, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b HelmRelease) int {
		sa, sb := strings.HasPrefix(a.Namespace, "kube-"), strings.HasPrefix(b.Namespace, "kube-")
		if sa != sb {
			if sa {
				return 1
			}
			return -1
		}
		if c := strings.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// InstallHelmChart installs or upgrades a Helm release by applying a
// helm.cattle.io/v1 HelmChart custom resource in kube-system.
func (c *Client) InstallHelmChart(ctx context.Context, req HelmInstallRequest) error {
	name := strings.TrimSpace(req.ReleaseName)
	chart := strings.TrimSpace(req.Chart)
	if name == "" {
		return errors.New("release name is required")
	}
	if chart == "" {
		return errors.New("chart name or URL is required")
	}
	targetNS := strings.TrimSpace(req.TargetNamespace)
	if targetNS == "" {
		targetNS = "default"
	}
	spec := map[string]any{
		"chart":           chart,
		"targetNamespace": targetNS,
		"createNamespace": true,
	}
	if repo := strings.TrimSpace(req.Repo); repo != "" {
		spec["repo"] = repo
	}
	if ver := strings.TrimSpace(req.Version); ver != "" {
		spec["version"] = ver
	}
	if vals := strings.TrimSpace(req.ValuesContent); vals != "" {
		spec["valuesContent"] = req.ValuesContent
	}
	obj := map[string]any{
		"apiVersion": "helm.cattle.io/v1",
		"kind":       "HelmChart",
		"metadata": map[string]any{
			"name":      name,
			"namespace": HelmChartNamespace,
		},
		"spec": spec,
	}
	body, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/apis/helm.cattle.io/v1/namespaces/%s/helmcharts/%s?fieldManager=gvx-desktop&force=true",
		url.PathEscape(HelmChartNamespace), url.PathEscape(name))
	return c.doBody(ctx, http.MethodPatch, path, "application/apply-patch+yaml", body, nil)
}

// DeleteHelmChart deletes a k3s HelmChart resource, triggering k3s's
// helm-controller to uninstall the release.
func (c *Client) DeleteHelmChart(ctx context.Context, chartNamespace, name string) error {
	if chartNamespace == "" {
		chartNamespace = HelmChartNamespace
	}
	path := fmt.Sprintf("/apis/helm.cattle.io/v1/namespaces/%s/helmcharts/%s",
		url.PathEscape(chartNamespace), url.PathEscape(name))
	return c.do(ctx, http.MethodDelete, path, nil)
}
