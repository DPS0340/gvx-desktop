package ui

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/helmchart"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

func helmReleasesEqual(a, b Listing[kubeapi.HelmRelease]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.HelmRelease.Equal)
}

func artifactHubPackagesEqual(a, b []artifacthub.Package) bool {
	return slices.Equal(a, b)
}

// The steps of installing a chart: which chart, then what it is installed
// as and with which values.
const (
	HelmStepChart = iota
	HelmStepSettings
)

// OpenHelmInstall opens the Helm install dialog at its first step, the
// Artifact Hub chart browser.
func (m *Model) OpenHelmInstall() {
	m.HelmInstallStep.Set(HelmStepChart)
	m.HelmValuesNote.Set("")
	m.HelmCheckErr.Set("")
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
	m.HelmValuesNote.Set("")
	m.HelmCheckErr.Set("")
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

// FixHelmValues opens a release's values with the ones its chart says it
// needs in them, empty, for the user to fill in.
func (m *Model) FixHelmValues(rel kubeapi.HelmRelease, missing []string) {
	m.OpenHelmUpgrade(rel)
	m.AddHelmValues(missing)
}

// HelmSettingsStep goes on to what a chart is installed as: with the chart
// that was picked, or with none for one that is named by hand.
func (m *Model) HelmSettingsStep() { m.HelmInstallStep.Set(HelmStepSettings) }

// HelmChartStep goes back to choosing a chart.
func (m *Model) HelmChartStep() {
	m.HelmInstallErr.Set("")
	m.HelmCheckErr.Set("")
	m.HelmInstallStep.Set(HelmStepChart)
}

// openListedHelm shows the install of the release that was just asked
// for, once the cluster lists it and while its page still shows.
func (m *Model) openListedHelm() {
	key := m.helmOpenWhenListed
	if key == "" {
		return
	}
	rel, ok := chosenHelm(ggui.Peek(m.HelmReleases).Items, key)
	if !ok {
		return
	}
	m.helmOpenWhenListed = ""
	if ggui.Peek(m.Page) != PageHelm || ggui.Peek(m.HelmInstallOpen) {
		return
	}
	m.OpenHelmRelease(rel)
	m.HelmTab.Set(HelmTabInstall)
	if ggui.Peek(m.SheetHeight) < helmInstallHeight {
		m.SheetHeight.Set(helmInstallHeight)
	}
	m.LoadHelmLog()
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
	m.HelmInstallStep.Set(HelmStepSettings)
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

// helmArchive is a packaged chart that was fetched, and where from.
type helmArchive struct {
	mu   sync.Mutex
	key  string
	data []byte
}

// checkHelmChart fetches a chart and renders it as a release. refused is
// what helm would fail with, in its words; err says the chart could not
// be fetched, and so not checked.
func (m *Model) checkHelmChart(ctx context.Context, src helmchart.Source, rel helmchart.Release) (refused string, err error) {
	key := src.Repo + "\n" + src.Chart + "\n" + src.Version + "\n" + src.ContentURL
	m.helmFetched.mu.Lock()
	data := m.helmFetched.data
	if m.helmFetched.key != key {
		data = nil
	}
	m.helmFetched.mu.Unlock()
	if data == nil {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		if data, err = helmchart.Fetch(ctx, src); err != nil {
			return "", err
		}
		m.helmFetched.mu.Lock()
		m.helmFetched.key, m.helmFetched.data = key, data
		m.helmFetched.mu.Unlock()
	}
	if err := helmchart.Check(data, rel); err != nil {
		return err.Error(), nil
	}
	return "", nil
}

// helmProblemOfCheck reads what rendering a chart here told as helm's own
// failure is read.
func helmProblemOfCheck(refused string) helmProblem {
	if refused == "" {
		return helmProblem{}
	}
	return helmProblemOf(strings.Split("Error: INSTALLATION FAILED: "+refused, "\n"))
}

// AddHelmValues puts the values a chart says it needs in the values that
// are being written, empty, for the user to fill in.
func (m *Model) AddHelmValues(missing []string) {
	if len(missing) == 0 {
		return
	}
	m.HelmValues.Set(yamlWithPaths(ggui.Peek(m.HelmValues), missing))
	m.HelmValuesNote.Set(tr("Added to the values for you to fill in: %s", strings.Join(missing, ", ")))
	m.HelmCheckErr.Set("")
}

// SubmitHelmInstall installs or upgrades the configured HelmChart via
// k3s's built-in helm-controller. The chart is rendered here with the
// values first, as helm will render it: what it would fail with is told
// in place of installing.
func (m *Model) SubmitHelmInstall() { m.submitHelm(true) }

// SubmitHelmInstallUnchecked installs what rendering the chart here
// refused: the cluster's helm has the last word.
func (m *Model) SubmitHelmInstallUnchecked() { m.submitHelm(false) }

func (m *Model) submitHelm(check bool) {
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
	m.HelmCheckErr.Set("")
	// Without a cluster nothing is fetched either, but by a test's own.
	checker := m.helmCheck
	if checker == nil && !m.Offline {
		checker = m.checkHelmChart
	}
	if !check {
		checker = nil
	}
	if m.Offline && checker == nil {
		m.HelmInstallOpen.Set(false)
		m.toastOK(tr("Installed %s", name), "")
		return
	}
	src := helmchart.Source{Repo: req.Repo, Chart: req.Chart, Version: req.Version}
	// Artifact Hub told where the archive of the version it showed is.
	if d := ggui.Peek(m.HelmSelected); d.ContentURL != "" && d.Version == req.Version {
		if r, c := d.ChartSource(); r == req.Repo && c == req.Chart {
			src.ContentURL = d.ContentURL
		}
	}
	rel := helmchart.Release{Name: req.ReleaseName, Namespace: req.TargetNamespace, Values: req.ValuesContent, Upgrade: editing}
	if nodes := ggui.Peek(m.KubeNodes); len(nodes) > 0 {
		rel.KubeVersion = nodes[0].Status.NodeInfo.KubeletVersion
	}
	m.HelmInstallBusy.Set(true)
	file := m.activeKubeconfig()
	offline := m.Offline
	refused := ""
	m.async(func(ctx context.Context) error {
		var c *kubeapi.Client
		if !offline {
			var err error
			if c, err = kubeapi.Open(file); err != nil {
				return err
			}
			defer c.Close()
		}
		if checker != nil {
			// A chart may render by what the cluster serves: one that
			// does not tell is not what the chart is held to.
			ok := true
			if c != nil {
				apiCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				versions, err := c.APIVersions(apiCtx)
				cancel()
				rel.APIVersions, ok = versions, err == nil
			}
			if ok {
				// A chart that cannot be fetched from here is left to
				// the cluster's helm, which may reach what this cannot.
				if r, err := checker(ctx, src, rel); err == nil && r != "" {
					refused = r
					return nil
				}
			}
		}
		if c == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.InstallHelmChart(ctx, req)
	}, func(err error) {
		m.HelmInstallBusy.Set(false)
		if err != nil {
			m.HelmInstallErr.Set(err.Error())
			return
		}
		if refused != "" {
			m.HelmCheckErr.Set(refused)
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
			// What helm makes of the chart shows as it runs: what only
			// the cluster can refuse is told there.
			m.helmOpenWhenListed = ns + "/" + name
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
