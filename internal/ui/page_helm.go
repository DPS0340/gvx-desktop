package ui

import (
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

// helmView lists installed Helm releases (k3s HelmChart CRDs + Helm v3 secrets)
// with Artifact Hub browsing and one-click install/upgrade/uninstall.
func helmView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func() viewState {
		l := m.HelmReleases.Get()
		switch {
		case !l.Loaded:
			return viewState{stage: 0}
		case l.Err != "":
			return viewState{stage: 1, err: l.Err}
		}
		return viewState{stage: 2}
	})
	return ggui.View(state, func(s viewState) ggui.Widget {
		switch s.stage {
		case 0:
			return widget.Row(ui.Spinner(), ui.Caption(tr("Asking the API server…"))).Gap(8)
		case 1:
			return ui.Alert(tr("Could not list Helm releases"), s.err).Destructive().Icon(icons.Alert)
		}
		return helmSection(m)
	})
}

func helmSection(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.HelmRelease {
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := strings.ToLower(strings.TrimSpace(m.HelmQuery.Get()))
		var out []kubeapi.HelmRelease
		for _, r := range m.HelmReleases.Get().Items {
			if !sys && systemNamespace(r.Namespace) {
				continue
			}
			if ns != "" && r.Namespace != ns {
				continue
			}
			if q != "" {
				hay := r.Name + " " + r.Namespace + " " + r.Chart + " " + r.Status
				if !strings.Contains(strings.ToLower(hay), q) {
					continue
				}
			}
			out = append(out, r)
		}
		return out
	}).WithEqual(nil)

	type R = kubeapi.HelmRelease
	cols := []flatCol[R]{
		{title: tr("Release"), col: listCol{flex: 1.2}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(x R) string { return x.Name })).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), col: listCol{width: 112}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Map(r, func(x R) string { return x.Namespace }))
		}},
		{title: tr("Chart"), col: listCol{flex: 1.3}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(x R) [2]string { return [2]string{x.Chart, x.Repo} }), func(v [2]string) ggui.Widget {
				txt := v[0]
				if txt == "" {
					return dimText("—").Size(13)
				}
				tipText := txt
				if v[1] != "" {
					tipText = v[1] + " / " + txt
				}
				return tip(ui.Mono(txt).Size(12).Color(colorGray).NoWrap().Ellipsis(), tipText)
			})
		}},
		{title: tr("Version"), col: listCol{width: 84}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Map(r, func(x R) string {
				if x.Version == "" {
					return "—"
				}
				return x.Version
			}))
		}},
		{title: tr("Status"), col: listCol{width: 108}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(x R) string { return x.Status }), func(st string) ggui.Widget {
				col := colorGray
				changing := false
				switch st {
				case "deployed":
					col = colorGreen
				case "installing", "uninstalling", "pending-install", "pending-upgrade", "pending-rollback":
					col = colorAmber
					changing = true
				case "failed":
					col = colorRed
				}
				if st == "" {
					st = "—"
				}
				return stateLabel(col, st, changing, "")
			})
		}},
		{title: tr("Rev"), col: listCol{width: 56}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Map(r, func(x R) string {
				if x.Revision <= 0 {
					return "—"
				}
				return itoa(x.Revision)
			}))
		}},
		{title: tr("Age"), col: listCol{width: 86}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(x R, now time.Time) string {
				if x.Created.IsZero() {
					return "—"
				}
				return since(x.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[R]) ggui.Widget {
		return ggui.View(r, func(rel R) ggui.Widget {
			var acts []ggui.Widget
			var items []ggui.Widget
			if rel.JobName != "" && (rel.Status == "installing" || rel.Status == "failed") {
				acts = append(acts, tip(iconButton(lucide.ScrollText, tr("View install job pods"), func() { m.ShowHelmInstallPods(rel) }), tr("View install job pods")))
			} else if rel.ManagedByK3s {
				acts = append(acts, tip(iconButton(lucide.SlidersHorizontal, tr("Configure %s", rel.Name), func() { m.OpenHelmUpgrade(rel) }), tr("Configure / Upgrade")))
			}
			if rel.ManagedByK3s {
				items = append(items,
					ui.MenuItem(tr("Configure / Upgrade…"), func() { m.OpenHelmUpgrade(rel) }),
					ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML("HelmChart", rel.ChartNamespace, rel.Name) }),
				)
			}
			if rel.JobName != "" {
				items = append(items, ui.MenuItem(tr("View install job pods"), func() { m.ShowHelmInstallPods(rel) }))
			}
			items = append(items, ui.MenuItem(tr("Copy name"), func() { m.Copy(rel.Name, rel.Name) }))
			if rel.ManagedByK3s {
				items = append(items,
					ui.MenuSeparator(),
					ui.MenuItem(tr("Uninstall…"), func() { m.AskUninstallHelm(rel) }).Destructive(),
				)
			}
			acts = append(acts, moreMenu(tr("More actions for %s", rel.Name), items...))
			return widget.Row(acts...).Gap(2)
		})
	}

	note := ggui.View(ggui.Map(visible, func(v []R) int { return len(v) }), func(n int) ggui.Widget {
		if n > 0 {
			return ggui.Empty()
		}
		return widget.Box(widget.Center(ui.EmptyState(
			tr("No Helm releases yet"),
			tr("Search Artifact Hub to install Helm charts directly through k3s's built-in helm-controller."),
		).Media(glyph(lucide.Package, 28).Color(colorGray)).
			Action(ui.Button(tr("Browse Artifact Hub…"), m.OpenHelmInstall).Icon(glyph(lucide.Search, 14))))).Pad(24, 0)
	})

	return widget.Column(
		flatTable(visible, R.Key, func(x R) string { return x.Name }, cols, actions, func(rel R) {
			if rel.ManagedByK3s {
				m.OpenHelmUpgrade(rel)
			}
		}),
		note,
	).Stretch()
}

// helmInstallDialog browses Artifact Hub Helm charts and installs or upgrades
// a k3s HelmChart resource.
func helmInstallDialog(m *Model) ggui.Widget {
	searchArea := ggui.If(ggui.Not(m.HelmEditingExisting), func() ggui.Widget {
		verifiedBind := ggui.Bind(m.HelmVerifiedOnly.Get, func(v bool) {
			m.HelmVerifiedOnly.Set(v)
			m.SearchArtifactHub()
		})
		searchRow := widget.Row(
			widget.Expanded(ui.TextField(m.HelmSearchQuery).
				Placeholder(tr("Search Artifact Hub (e.g. redis, postgres, cert-manager)…")).
				OnSubmit(func(string) { m.SearchArtifactHub() }).
				Name(tr("Search Artifact Hub"))),
			ui.Switch(verifiedBind, tr("Verified")).Small(),
			ui.Button(tr("Search"), m.SearchArtifactHub).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Search, 14)).
				BindDisabled(m.HelmSearching),
		).Gap(10).Align(widget.AlignCenter)

		type searchState struct {
			busy     bool
			err      string
			pkgs     []artifacthub.Package
			selected string
		}
		ss := ggui.Derived(func() searchState {
			return searchState{
				busy:     m.HelmSearching.Get(),
				err:      m.HelmSearchErr.Get(),
				pkgs:     m.HelmSearchResults.Get(),
				selected: m.HelmSelected.Get().Slug(),
			}
		}).WithEqual(nil)

		results := ggui.View(ss, func(st searchState) ggui.Widget {
			if st.busy {
				return widget.Box(widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Searching Artifact Hub…"))).Gap(8).Align(widget.AlignCenter)).Pad(16, 12)
			}
			if st.err != "" {
				return widget.Box(ui.Alert(tr("Artifact Hub search failed"), st.err).Destructive().Icon(icons.Alert)).Pad(8)
			}
			if len(st.pkgs) == 0 {
				return widget.Box(ui.Caption(tr("No Helm charts found.")).Size(12.5)).Pad(12)
			}
			rows := make([]ggui.Widget, 0, len(st.pkgs))
			for _, p := range st.pkgs {
				pkg := p
				picked := pkg.Slug() == st.selected
				titleRow := []ggui.Widget{
					widget.Text(pkg.Name).Size(13).Weight(ggui.WeightSemibold).NoWrap(),
					ui.Caption(pkg.Publisher()).Size(12).NoWrap(),
				}
				if pkg.Verified() {
					titleRow = append(titleRow, ui.Badge(tr("Verified")).Outline())
				}
				titleRow = append(titleRow,
					widget.Spacer(),
					ui.Mono(pkg.Version).Size(11.5).Color(colorDim).NoWrap(),
				)
				if pkg.Stars > 0 {
					titleRow = append(titleRow, widget.Row(glyph(lucide.Star, 11).Color(colorAmber), dimText(itoa(pkg.Stars))).Gap(3).Align(widget.AlignCenter))
				}
				card := widget.Column(
					widget.Row(titleRow...).Gap(6).Align(widget.AlignCenter),
					widget.Text(pkg.Description).Size(12).Color(colorGray).NoWrap().Ellipsis(),
				).Gap(3).Stretch()
				box := widget.Box(card).Pad(7, 10).Radius(6)
				if picked {
					box = box.Fill(uitheme.Accent).Border(1, colorBlue)
				}
				rows = append(rows, ui.ButtonWith(box, func() { m.PickArtifactHubPackage(pkg) }).Ghost().Name(pkg.Slug()))
			}
			return widget.Scroll(widget.Box(widget.Column(rows...).Gap(3).Stretch()).Pad(4))
		})
		return widget.Column(
			searchRow,
			widget.Box(results).Height(180).Radius(8).Fill(uitheme.Muted).Border(1, colorBorder),
		).Gap(8).Stretch()
	})

	selectedBar := ggui.View(ggui.Combine(m.HelmSelected, m.HelmDetailLoading, func(d artifacthub.PackageDetail, loading bool) struct {
		detail  artifacthub.PackageDetail
		loading bool
	} {
		return struct {
			detail  artifacthub.PackageDetail
			loading bool
		}{d, loading}
	}), func(v struct {
		detail  artifacthub.PackageDetail
		loading bool
	}) ggui.Widget {
		if v.detail.Name == "" {
			return ggui.Empty()
		}
		var acts []ggui.Widget
		if v.loading {
			acts = append(acts, widget.Row(ui.Spinner().Size(12), ui.Caption(tr("Loading chart details…")).Size(12)).Gap(6).Align(widget.AlignCenter))
		}
		if strings.TrimSpace(v.detail.DefaultValues) != "" {
			acts = append(acts, ui.Button(tr("Load default values"), m.LoadDefaultHelmValues).Outline().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.FileText, 12)))
		}
		pageURL := v.detail.PageURL()
		acts = append(acts, ui.Button("Artifact Hub", func() { m.Open(pageURL) }).Ghost().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.ExternalLink, 12)))
		return widget.Row(
			widget.Text(v.detail.Slug()).Size(12.5).Weight(ggui.WeightMedium).NoWrap(),
			widget.Spacer(),
			widget.Row(acts...).Gap(6).Align(widget.AlignCenter),
		).Gap(8).Align(widget.AlignCenter)
	})

	errBox := ggui.View(m.HelmInstallErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not install chart"), err).Destructive().Icon(icons.Alert)
	})

	title := ggui.Map(m.HelmEditingExisting, func(edit bool) string {
		if edit {
			return tr("Configure Helm release")
		}
		return tr("Install Helm chart")
	})
	submitLabel := ggui.Map(m.HelmEditingExisting, func(edit bool) string {
		if edit {
			return tr("Upgrade")
		}
		return tr("Install")
	})
	disabled := ggui.Derived(func() bool {
		return m.HelmInstallBusy.Get() ||
			strings.TrimSpace(m.HelmReleaseName.Get()) == "" ||
			strings.TrimSpace(m.HelmChartName.Get()) == ""
	})

	return ui.Dialog(m.HelmInstallOpen, widget.Column(
		widget.Column(
			ui.HeadingOf(title).Size(16),
			ui.Caption(tr("Installs via k3s's built-in helm-controller (supports HTTPS repositories and oci:// charts).")).Size(12.5),
		).Gap(2).Stretch(),
		searchArea,
		selectedBar,
		widget.Row(
			widget.Expanded(ui.Field(tr("Release name"), ui.TextField(m.HelmReleaseName).Placeholder("redis").Name(tr("Release name")).BindDisabled(m.HelmEditingExisting))),
			widget.Expanded(ui.Field(tr("Namespace"), ui.TextField(m.HelmTargetNS).Placeholder("default").Name(tr("Namespace")))),
			widget.Box(ui.Field(tr("Version"), ui.TextField(m.HelmChartVersion).Placeholder(tr("latest")).Name(tr("Version")))).Width(120),
		).Gap(10).Align(widget.AlignStart),
		widget.Row(
			widget.Expanded(ui.Field(tr("Chart"), ui.TextField(m.HelmChartName).Placeholder("nginx or oci://...").Name(tr("Chart")))),
			widget.Expanded(ui.Field(tr("Repository URL"), ui.TextField(m.HelmChartRepo).Placeholder("https://charts.jetstack.io").Name(tr("Repository URL")))),
		).Gap(10).Align(widget.AlignStart),
		ui.Field(tr("Values (YAML)"), ui.TextField(m.HelmValues).Multiline().Lines(6).
			Placeholder("# Optional values.yaml overrides\nreplicaCount: 1").Name(tr("Values (YAML)"))),
		errBox,
	).Gap(10).Stretch()).Width(720).Name(tr("Install Helm chart")).Footer(
		ui.Button(tr("Cancel"), func() { m.HelmInstallOpen.Set(false) }).Outline(),
		ui.ButtonWith(widget.TextOf(submitLabel).Size(13).Weight(ggui.WeightMedium), m.SubmitHelmInstall).BindDisabled(disabled).Name(tr("Install")),
	)
}
