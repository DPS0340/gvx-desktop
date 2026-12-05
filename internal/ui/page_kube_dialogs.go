package ui

import (
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/recipes"
)

// yamlViewDialog displays a Kubernetes resource's clean YAML manifest.
func yamlViewDialog(m *Model) ggui.Widget {
	type viewState struct {
		loading bool
		text    string
		err     string
	}
	st := ggui.Derived(func() viewState {
		return viewState{
			loading: m.YAMLViewLoading.Get(),
			text:    m.YAMLViewText.Get(),
			err:     m.YAMLViewErr.Get(),
		}
	})
	body := ggui.View(st, func(s viewState) ggui.Widget {
		switch {
		case s.loading:
			return widget.Box(widget.Row(ui.Spinner().Size(14), ui.Caption(tr("Loading YAML…"))).Gap(8).Align(widget.AlignCenter)).Pad(24, 0)
		case s.err != "":
			return ui.Alert(tr("Could not load YAML"), s.err).Destructive().Icon(icons.Alert)
		}
		return widget.Box(widget.Scroll(
			widget.Box(ui.Mono(s.text).Size(12).Selectable()).Pad(10, 12),
		)).Height(420).Radius(8).Fill(uitheme.Muted).Border(1, colorBorder)
	})
	return ui.Dialog(m.YAMLViewOpen, widget.Column(
		ui.HeadingOf(m.YAMLViewTitle).Size(16),
		body,
	).Gap(12).Stretch()).Width(680).Name(tr("Resource YAML")).Footer(
		ui.Button(tr("Copy YAML"), func() {
			if txt := ggui.Peek(m.YAMLViewText); txt != "" {
				m.Copy(txt, "YAML")
			}
		}).Outline().Icon(glyph(lucide.Copy, 14)).BindDisabled(ggui.Map(m.YAMLViewText, func(s string) bool { return s == "" })),
		ui.Button(tr("Close"), func() { m.YAMLViewOpen.Set(false) }),
	)
}

// applyYAMLDialog applies one or more Kubernetes YAML documents via Server-Side Apply.
func applyYAMLDialog(m *Model) ggui.Widget {
	pathSink := ggui.Bind(func() string { return "" }, func(p string) { m.LoadApplyYAMLFile(p) })
	errBox := ggui.View(m.ApplyYAMLErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not apply YAML"), err).Destructive().Icon(icons.Alert)
	})
	disabled := ggui.Combine(m.ApplyYAMLText, m.ApplyYAMLBusy, func(text string, busy bool) bool {
		return busy || strings.TrimSpace(text) == ""
	})
	return ui.Dialog(m.ApplyYAMLOpen, widget.Column(
		widget.Row(
			widget.Expanded(widget.Column(
				ui.Heading(tr("Apply YAML")).Size(16),
				ui.Caption(tr("Paste one or more Kubernetes manifests (separated by ---), or load a YAML file.")).Size(12.5),
			).Gap(3).Stretch()),
			ui.Button(tr("Choose file…"), func() { browseFile(m, pathSink, nil) }).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.FolderOpen, 14)),
		).Gap(12).Align(widget.AlignCenter),
		ui.TextField(m.ApplyYAMLText).Multiline().Lines(14).
			Placeholder("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: example\n  namespace: default\ndata:\n  key: value").
			Name(tr("YAML manifest")),
		errBox,
	).Gap(12).Stretch()).Width(660).Name(tr("Apply YAML")).Footer(
		ui.Button(tr("Cancel"), func() { m.ApplyYAMLOpen.Set(false) }).Outline(),
		ui.Button(tr("Apply"), m.SubmitApplyYAML).BindDisabled(disabled),
	)
}

// kubeNamespacePicker renders a compact namespace dropdown for Kubernetes views.
func kubeNamespacePicker(m *Model) ggui.Widget {
	opts := ggui.Derived(func() []string {
		all := kubeNamespaces(
			m.Pods.Get().Items,
			m.Workloads.Get().Items,
			m.Services.Get().Items,
			m.SystemPods.Get(),
		)
		return append([]string{""}, all...)
	}).WithEqual(slicesEqualStr)
	return ggui.View(opts, func(list []string) ggui.Widget {
		if len(list) <= 1 {
			return ggui.Empty()
		}
		return ui.Select(m.KubeNamespace).Options(list).Format(func(ns string) string {
			if ns == "" {
				return tr("All namespaces")
			}
			return ns
		}).Small().MinWidth(148).Name(tr("Namespace"))
	})
}

func slicesEqualStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// kubeClusterPicker renders a cluster switcher dropdown when more than one
// Kubernetes cluster exists.
func kubeClusterPicker(m *Model) ggui.Widget {
	clusters := ggui.Map(m.Specs, recipes.Clusters).WithEqual(slicesEqualStr)
	return ggui.View(clusters, func(list []string) ggui.Widget {
		if len(list) <= 1 {
			return ggui.Empty()
		}
		sel := ggui.Bind(func() string {
			cur := m.ActiveCluster.Get()
			if cur == "" {
				return list[0]
			}
			return cur
		}, m.SelectCluster)
		return ui.Select(sel).Options(list).Small().MinWidth(132).Name(tr("Cluster"))
	})
}

// k3sVersionPicker renders a reactive dropdown of rancher/k3s image tags fetched
// from Docker Hub (merged with locally cached rancher/k3s images), plus a
// refresh button/spinner.
func k3sVersionPicker(m *Model, sel ggui.Binding[string], minWidth float64) ggui.Widget {
	type pickerState struct {
		versions []recipes.K3sVersion
		loading  bool
		err      string
	}
	state := ggui.Derived(func() pickerState {
		cur := sel.Get()
		var local []string
		for _, img := range m.Images.Get().Items {
			repo := strings.TrimPrefix(img.Repository, "docker.io/")
			if repo == recipes.K3sImageRepo && img.Tag != "" && img.Tag != "<none>" {
				local = append(local, recipes.K3sImageRepo+":"+img.Tag)
			}
		}
		return pickerState{
			versions: recipes.MergeK3sVersions(m.K3sVersions.Get(), local, cur),
			loading:  m.K3sVersionsLoading.Get(),
			err:      m.K3sVersionsErr.Get(),
		}
	}).WithEqual(nil)

	return ggui.View(state, func(st pickerState) ggui.Widget {
		opts := make([]string, 0, len(st.versions))
		labels := make(map[string]string, len(st.versions))
		for _, v := range st.versions {
			opts = append(opts, v.Image)
			labels[v.Image] = v.Label
		}
		dropdown := ui.Select(sel).Options(opts).Format(func(img string) string {
			if lbl, ok := labels[img]; ok {
				return lbl
			}
			return recipes.K3sTagOf(img)
		}).Name(tr("Kubernetes version"))
		if minWidth > 0 {
			dropdown = dropdown.MinWidth(minWidth)
		}
		var trailing ggui.Widget
		if st.loading {
			trailing = widget.Box(ui.Spinner().Size(14)).Pad(0, 6)
		} else {
			tipText := tr("Refresh Kubernetes versions")
			if st.err != "" {
				tipText = tipText + " — " + st.err
			}
			trailing = tip(iconButton(lucide.RefreshCw, tr("Refresh Kubernetes versions"), func() { m.LoadK3sVersions(true) }), tipText)
		}
		return widget.Row(dropdown, trailing).Gap(6).Align(widget.AlignCenter)
	})
}

// newClusterDialog creates a new k3s cluster (optionally populated from a Kind YAML file).
func newClusterDialog(m *Model) ggui.Widget {
	kindPath := ggui.Bind(func() string { return "" }, func(p string) { m.ImportKindYAMLFile(p) })
	warnings := ggui.View(m.NewClusterWarnings, func(ws []string) ggui.Widget {
		if len(ws) == 0 {
			return ggui.Empty()
		}
		return ui.Alert(tr("Kind import notes"), strings.Join(ws, "\n")).Icon(icons.Info)
	})
	errBox := ggui.View(m.NewClusterErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not create cluster"), err).Destructive().Icon(icons.Alert)
	})
	disabled := ggui.Map(m.NewClusterName, func(s string) bool { return recipes.SanitizeClusterName(s) == "" })
	return ui.Dialog(m.NewClusterOpen, widget.Column(
		widget.Row(
			widget.Expanded(widget.Column(
				ui.Heading(tr("New Kubernetes cluster")).Size(16),
				ui.Caption(tr("Runs an isolated k3s cluster with its own API port, volume and kubeconfig context.")).Size(12.5),
			).Gap(3).Stretch()),
			ui.Button(tr("Import kind.yaml…"), func() { browseFile(m, kindPath, nil) }).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.FolderOpen, 14)),
		).Gap(12).Align(widget.AlignCenter),
		ui.Field(tr("Cluster name"), ui.TextField(m.NewClusterName).Placeholder("staging").Name(tr("Cluster name"))),
		ui.Field(tr("Kubernetes version"), k3sVersionPicker(m, m.NewClusterImage, 260)),
		widget.Row(
			ui.Switch(m.NewClusterServiceLB, tr("Service load balancer")).Small(),
			ui.Switch(m.NewClusterTraefik, tr("Traefik ingress")).Small(),
		).Gap(20).Align(widget.AlignCenter),
		ui.Field(tr("Extra port mappings"), ui.TextField(m.NewClusterPorts).Multiline().Lines(2).
			Placeholder("127.0.0.1:8081:80\n127.0.0.1:8444:443").Name(tr("Extra port mappings"))),
		ui.Field(tr("Extra bind mounts"), ui.TextField(m.NewClusterMounts).Multiline().Lines(2).
			Placeholder("/path/on/host:/workspace:ro").Name(tr("Extra bind mounts"))),
		warnings,
		errBox,
	).Gap(12).Stretch()).Width(560).Name(tr("New Kubernetes cluster")).Footer(
		ui.Button(tr("Cancel"), func() { m.NewClusterOpen.Set(false) }).Outline(),
		ui.Button(tr("Create cluster"), m.SubmitNewCluster).BindDisabled(disabled),
	)
}
