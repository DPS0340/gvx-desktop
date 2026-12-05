package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

func helmReleasesEqual(a, b Listing[kubeapi.HelmRelease]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.HelmRelease.Equal)
}

func artifactHubPackagesEqual(a, b []artifacthub.Package) bool {
	return slices.Equal(a, b)
}

// OpenHelmInstall opens the Artifact Hub chart browser and Helm install dialog.
func (m *Model) OpenHelmInstall() {
	m.HelmEditingExisting.Set(false)
	m.HelmInstallErr.Set("")
	m.HelmInstallBusy.Set(false)
	m.HelmReleaseName.Set("")
	m.HelmTargetNS.Set("default")
	m.HelmChartRepo.Set("")
	m.HelmChartName.Set("")
	m.HelmChartVersion.Set("")
	m.HelmValues.Set("")
	m.HelmSelected.Set(artifacthub.PackageDetail{})
	m.HelmInstallOpen.Set(true)
	if len(ggui.Peek(m.HelmSearchResults)) == 0 && !m.Offline {
		m.SearchArtifactHub()
	}
}

// OpenHelmUpgrade opens the Helm dialog pre-filled to edit values or upgrade
// an existing k3s-managed HelmChart release.
func (m *Model) OpenHelmUpgrade(rel kubeapi.HelmRelease) {
	m.HelmEditingExisting.Set(true)
	m.HelmInstallErr.Set("")
	m.HelmInstallBusy.Set(false)
	m.HelmReleaseName.Set(rel.Name)
	ns := rel.Namespace
	if ns == "" {
		ns = "default"
	}
	m.HelmTargetNS.Set(ns)
	m.HelmChartRepo.Set(rel.Repo)
	m.HelmChartName.Set(rel.Chart)
	m.HelmChartVersion.Set(rel.Version)
	m.HelmValues.Set(rel.ValuesContent)
	m.HelmSelected.Set(artifacthub.PackageDetail{})
	m.HelmInstallOpen.Set(true)
}

// SearchArtifactHub queries Artifact Hub for Helm charts matching HelmSearchQuery.
func (m *Model) SearchArtifactHub() {
	if m.Offline {
		return
	}
	query := strings.TrimSpace(ggui.Peek(m.HelmSearchQuery))
	verified := ggui.Peek(m.HelmVerifiedOnly)
	m.HelmSearching.Set(true)
	m.HelmSearchErr.Set("")
	var pkgs []artifacthub.Package
	m.async(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		pkgs, err = artifacthub.Search(ctx, query, artifacthub.SearchOptions{
			Limit:        20,
			VerifiedOnly: verified,
		})
		return err
	}, func(err error) {
		m.HelmSearching.Set(false)
		if err != nil {
			m.HelmSearchErr.Set(err.Error())
			return
		}
		m.HelmSearchResults.Set(pkgs)
	})
}

// PickArtifactHubPackage selects a chart from Artifact Hub search results,
// pre-filling install fields and fetching its versions and default values.yaml.
func (m *Model) PickArtifactHubPackage(pkg artifacthub.Package) {
	repo, chart := pkg.ChartSource()
	m.HelmChartRepo.Set(repo)
	m.HelmChartName.Set(chart)
	m.HelmChartVersion.Set(pkg.Version)
	if strings.TrimSpace(ggui.Peek(m.HelmReleaseName)) == "" || !ggui.Peek(m.HelmEditingExisting) {
		m.HelmReleaseName.Set(pkg.NormalizedName)
		if pkg.NormalizedName == "" {
			m.HelmReleaseName.Set(pkg.Name)
		}
	}
	m.HelmSelected.Set(artifacthub.PackageDetail{Package: pkg})
	m.HelmInstallErr.Set("")
	if m.Offline {
		return
	}
	m.HelmDetailLoading.Set(true)
	slug := pkg.Slug()
	var detail artifacthub.PackageDetail
	m.async(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		detail, err = artifacthub.GetPackage(ctx, pkg.Repository.Name, pkg.NormalizedName, pkg.Version)
		return err
	}, func(err error) {
		m.HelmDetailLoading.Set(false)
		if err != nil || ggui.Peek(m.HelmSelected).Slug() != slug {
			return
		}
		m.HelmSelected.Set(detail)
		r, ch := detail.ChartSource()
		if ch != "" {
			m.HelmChartRepo.Set(r)
			m.HelmChartName.Set(ch)
		}
	})
}

// LoadDefaultHelmValues copies the selected Artifact Hub chart's default
// values.yaml into the values editor.
func (m *Model) LoadDefaultHelmValues() {
	d := ggui.Peek(m.HelmSelected)
	if strings.TrimSpace(d.DefaultValues) != "" {
		m.HelmValues.Set(d.DefaultValues)
	}
}

// SubmitHelmInstall installs or upgrades the configured HelmChart via k3s's
// built-in helm-controller.
func (m *Model) SubmitHelmInstall() {
	name := strings.TrimSpace(ggui.Peek(m.HelmReleaseName))
	chart := strings.TrimSpace(ggui.Peek(m.HelmChartName))
	if name == "" || chart == "" || ggui.Peek(m.HelmInstallBusy) {
		return
	}
	req := kubeapi.HelmInstallRequest{
		ReleaseName:     name,
		TargetNamespace: strings.TrimSpace(ggui.Peek(m.HelmTargetNS)),
		Repo:            strings.TrimSpace(ggui.Peek(m.HelmChartRepo)),
		Chart:           chart,
		Version:         strings.TrimSpace(ggui.Peek(m.HelmChartVersion)),
		ValuesContent:   ggui.Peek(m.HelmValues),
	}
	editing := ggui.Peek(m.HelmEditingExisting)
	m.HelmInstallErr.Set("")
	if m.Offline {
		m.HelmInstallOpen.Set(false)
		m.toastOK(tr("Installed %s", name), "")
		return
	}
	m.HelmInstallBusy.Set(true)
	file := m.activeKubeconfig()
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.InstallHelmChart(ctx, req)
	}, func(err error) {
		m.HelmInstallBusy.Set(false)
		if err != nil {
			m.HelmInstallErr.Set(err.Error())
			return
		}
		m.HelmInstallOpen.Set(false)
		if editing {
			m.toastOK(tr("Updated %s", name), tr("k3s helm-controller is applying the chart changes."))
		} else {
			ns := req.TargetNamespace
			if ns == "" {
				ns = "default"
			}
			m.toastOK(tr("Installing %s", name), tr("k3s helm-controller is deploying the chart into %s.", ns))
		}
		m.LoadPods()
	})
}

// AskUninstallHelm confirms and deletes a k3s-managed HelmChart release.
func (m *Model) AskUninstallHelm(rel kubeapi.HelmRelease) {
	if !rel.ManagedByK3s {
		return
	}
	m.Confirm(
		tr("Uninstall %s?", rel.Name),
		tr("Deletes the HelmChart resource so k3s uninstalls %s from namespace %s.", rel.Name, rel.Namespace),
		tr("Uninstall"),
		func() {
			m.kubeDo(tr("Could not uninstall %s", rel.Name), func(ctx context.Context, c *kubeapi.Client) error {
				return c.DeleteHelmChart(ctx, rel.ChartNamespace, rel.Name)
			})
		},
	)
}

// ShowHelmInstallPods opens the Pods view on the helm-controller Job's
// pods, which are the system's whatever namespace the chart names.
func (m *Model) ShowHelmInstallPods(rel kubeapi.HelmRelease) {
	if rel.JobName == "" {
		return
	}
	m.SystemPods.Set(true)
	m.showPods(WorkloadRef{Kind: kubeapi.KindJob, Namespace: rel.ChartNamespace, Name: rel.JobName}, "")
}
