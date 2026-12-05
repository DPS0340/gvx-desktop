package ui

import (
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

// ---- Ingresses ----------------------------------------------------------

func ingressesView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func() viewState {
		l := m.Ingresses.Get()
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
			return ui.Alert(tr("Could not list ingresses"), s.err).Destructive().Icon(icons.Alert)
		}
		return ingressesSection(m)
	})
}

func ingressesSection(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.Ingress {
		all := m.Ingresses.Get().Items
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := strings.ToLower(strings.TrimSpace(m.IngressQuery.Get()))
		var out []kubeapi.Ingress
		for _, ing := range all {
			if !sys && systemNamespace(ing.Namespace()) {
				continue
			}
			if ns != "" && ing.Namespace() != ns {
				continue
			}
			if q != "" {
				hay := ing.Name() + " " + ing.Namespace() + " " + ing.ClassName() + " " + strings.Join(ing.Hosts(), " ") + " " + strings.Join(ing.Backends(), " ")
				if !strings.Contains(strings.ToLower(hay), q) {
					continue
				}
			}
			out = append(out, ing)
		}
		return out
	}).WithEqual(nil)

	type I = kubeapi.Ingress
	cols := []flatCol[I]{
		{title: tr("Name"), col: listCol{flex: 1.2}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, I.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), col: listCol{width: 112}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return quietText(ggui.Map(r, I.Namespace))
		}},
		{title: tr("Class"), col: listCol{width: 96}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return quietText(ggui.Map(r, func(i I) string {
				if c := i.ClassName(); c != "" {
					return c
				}
				return "—"
			}))
		}},
		{title: tr("Hosts"), col: listCol{flex: 1.2}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(i I) string { return strings.Join(i.Hosts(), ", ") }), func(h string) ggui.Widget {
				if h == "" {
					return dimText("*").Size(13)
				}
				return ui.OverflowTooltip(ui.Mono(h).Size(12).Color(colorGray).NoWrap().Ellipsis())
			})
		}},
		{title: tr("Backends"), col: listCol{flex: 1.3}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(i I) string { return strings.Join(i.Backends(), ", ") }), func(b string) ggui.Widget {
				if b == "" {
					return dimText("—").Size(13)
				}
				return ui.OverflowTooltip(ui.Mono(b).Size(12).Color(colorGray).NoWrap().Ellipsis())
			})
		}},
		{title: tr("Address"), col: listCol{width: 120}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(i I) string { return strings.Join(i.Addresses(), ", ") }), func(a string) ggui.Widget {
				if a == "" {
					return dimText("—").Size(13)
				}
				return ui.Mono(a).Size(12).Color(colorGray).NoWrap().Ellipsis()
			})
		}},
		{title: tr("Age"), col: listCol{width: 90}, cell: func(r ggui.Readable[I]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(i I, now time.Time) string {
				if i.Metadata.Created.IsZero() {
					return "—"
				}
				return since(i.Metadata.Created, now)
			}))
		}},
	}
	// Where this computer reaches an ingress, which the cluster's sandbox
	// says with the ports it publishes.
	type reach struct {
		ing I
		url string
	}
	actions := func(r ggui.Readable[I]) ggui.Widget {
		return ggui.View(ggui.Derived(func() reach {
			ing := r.Get()
			m.Rows.Get()
			return reach{ing, ingressURL(ing, m.clusterSpec())}
		}).WithEqual(func(a, b reach) bool { return a.url == b.url && a.ing.Equal(b.ing) }), func(v reach) ggui.Widget {
			ing := v.ing
			items := []ggui.Widget{
				ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML("Ingress", ing.Namespace(), ing.Name()) }),
				ui.MenuItem(tr("Copy name"), func() { m.Copy(ing.Name(), ing.Name()) }),
			}
			open := iconButton(lucide.ExternalLink, tr("Open %s", ing.Name()), func() { m.Open(v.url) }).Disabled(v.url == "")
			why := tr("Not reachable from this computer: the cluster publishes neither of the node's ports 80 and 443, or the host has a wildcard.")
			if v.url != "" {
				why = v.url
				items = append(items, ui.MenuItem(tr("Copy URL"), func() { m.Copy(v.url, v.url) }))
			}
			items = append(items,
				ui.MenuSeparator(),
				ui.MenuItem(tr("Delete…"), func() { m.AskDeleteIngress(ing) }).Destructive(),
			)
			return widget.Row(tip(open, why), moreMenu(tr("More actions for %s", ing.Name()), items...)).Gap(2)
		})
	}
	type emptyState struct {
		visible  int
		total    int
		filtered bool
		system   bool
		traefik  bool
	}
	empty := ggui.Derived(func() emptyState {
		all := m.Ingresses.Get().Items
		return emptyState{
			visible:  len(visible.Get()),
			total:    len(all),
			filtered: strings.TrimSpace(m.IngressQuery.Get()) != "" || m.KubeNamespace.Get() != "",
			system:   m.SystemPods.Get(),
			traefik:  m.Traefik(),
		}
	})
	note := ggui.View(empty, func(s emptyState) ggui.Widget {
		if s.visible > 0 {
			return ggui.Empty()
		}
		if s.filtered {
			return widget.Padding(widget.Row(
				widget.Expanded(ui.Caption(tr("No ingresses match the current filter.")).Size(13)),
				ui.Button(tr("Clear filter"), func() {
					m.IngressQuery.Set("")
					m.KubeNamespace.Set("")
				}).Outline().Size(ui.ButtonExtraSmall),
			).Gap(8).Align(widget.AlignCenter), 10, flatGutter)
		}
		if !s.system && s.total > 0 {
			return widget.Padding(widget.Row(
				widget.Expanded(ui.Caption(trn(s.total, "%d system ingress hidden by the switch above.", "%d system ingresses hidden by the switch above.")).Size(13)),
				ui.Button(tr("Show system"), func() { m.SystemPods.Set(true) }).Outline().Size(ui.ButtonExtraSmall),
			).Gap(8).Align(widget.AlignCenter), 10, flatGutter)
		}
		desc := tr("Apply an Ingress manifest to route HTTP/HTTPS traffic to services in your cluster.")
		action := ui.Button(tr("Apply YAML…"), m.OpenApplyYAML).Outline().Icon(glyph(lucide.FilePlus, 14))
		if !s.traefik {
			desc = tr("Turn on Traefik in Settings → Kubernetes to route Ingress resources to your cluster.")
			action = ui.Button(tr("Open Settings"), func() { m.Go(PageSettings) }).Outline().Icon(glyph(lucide.Settings, 14))
		}
		return widget.Box(widget.Center(ui.EmptyState(tr("No ingresses yet"), desc).
			Media(glyph(lucide.Globe, 28).Color(colorGray)).
			Action(action))).Pad(24, 0)
	})
	return widget.Column(flatTable(visible, I.Key, I.Name, cols, actions, nil), note).Stretch()
}

// ---- Config & Storage (ConfigMaps / Secrets / PVCs) ---------------------

// kubeResourceKindSwitcher renders the ConfigMaps / Secrets / PVCs segmented
// control with live counts for the Config & Storage toolbar.
func kubeResourceKindSwitcher(m *Model) ggui.Widget {
	counts := ggui.Derived(func() [3]int {
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		var c [3]int
		for _, cm := range m.ConfigMaps.Get().Items {
			if (!sys && systemNamespace(cm.Namespace())) || (ns != "" && cm.Namespace() != ns) {
				continue
			}
			c[0]++
		}
		for _, sec := range m.Secrets.Get().Items {
			if (!sys && systemNamespace(sec.Namespace())) || (ns != "" && sec.Namespace() != ns) {
				continue
			}
			c[1]++
		}
		for _, pvc := range m.PVCs.Get().Items {
			if (!sys && systemNamespace(pvc.Namespace())) || (ns != "" && pvc.Namespace() != ns) {
				continue
			}
			c[2]++
		}
		return c
	})
	return ggui.View(counts, func(c [3]int) ggui.Widget {
		fmtLabel := func(label string, n int) string {
			if n > 0 {
				return label + " " + itoa(n)
			}
			return label
		}
		return ui.ToggleGroup(m.KubeResKind).
			Options([]int{0, 1, 2}).
			Format(func(k int) string {
				switch k {
				case 1:
					return fmtLabel(tr("Secrets"), c[1])
				case 2:
					return fmtLabel(tr("PVCs"), c[2])
				}
				return fmtLabel(tr("ConfigMaps"), c[0])
			}).
			Outline().Spacing(0).Size(ui.ButtonSmall).Name(tr("Resource type"))
	})
}

func kubeResourcesView(m *Model) ggui.Widget {
	return ggui.View(m.KubeResKind, func(kind int) ggui.Widget {
		switch kind {
		case 1:
			return secretsSection(m)
		case 2:
			return pvcsSection(m)
		}
		return configMapsSection(m)
	})
}

func configMapsSection(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.ConfigMap {
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := strings.ToLower(strings.TrimSpace(m.KubeResQuery.Get()))
		var out []kubeapi.ConfigMap
		for _, cm := range m.ConfigMaps.Get().Items {
			if !sys && systemNamespace(cm.Namespace()) {
				continue
			}
			if ns != "" && cm.Namespace() != ns {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(cm.Name()+" "+cm.Namespace()), q) {
				continue
			}
			out = append(out, cm)
		}
		return out
	}).WithEqual(nil)

	type CM = kubeapi.ConfigMap
	cols := []flatCol[CM]{
		{title: tr("Name"), col: listCol{flex: 1.5}, cell: func(r ggui.Readable[CM]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, CM.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), col: listCol{width: 120}, cell: func(r ggui.Readable[CM]) ggui.Widget {
			return quietText(ggui.Map(r, CM.Namespace))
		}},
		{title: tr("Keys"), col: listCol{width: 64}, cell: func(r ggui.Readable[CM]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(c CM) string { return itoa(c.KeyCount()) })).Size(13).NoWrap()
		}},
		{title: tr("Age"), col: listCol{width: 96}, cell: func(r ggui.Readable[CM]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(c CM, now time.Time) string {
				if c.Metadata.Created.IsZero() {
					return "—"
				}
				return since(c.Metadata.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[CM]) ggui.Widget {
		return ggui.View(r, func(cm CM) ggui.Widget {
			return widget.Row(
				tip(iconButton(lucide.FileCode, tr("View YAML"), func() { m.OpenResourceYAML("ConfigMap", cm.Namespace(), cm.Name()) }), tr("View YAML")),
				moreMenu(tr("More actions for %s", cm.Name()),
					ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML("ConfigMap", cm.Namespace(), cm.Name()) }),
					ui.MenuItem(tr("Copy name"), func() { m.Copy(cm.Name(), cm.Name()) }),
					ui.MenuSeparator(),
					ui.MenuItem(tr("Delete…"), func() { m.AskDeleteConfigMap(cm) }).Destructive(),
				),
			).Gap(2)
		})
	}
	note := kubeResourceEmptyNote(m, ggui.Map(visible, func(v []CM) int { return len(v) }), ggui.Map(m.ConfigMaps, func(l Listing[CM]) int { return len(l.Items) }), tr("No ConfigMaps found."))
	return widget.Column(
		flatTable(visible, CM.Key, CM.Name, cols, actions, func(cm CM) { m.OpenResourceYAML("ConfigMap", cm.Namespace(), cm.Name()) }),
		note,
	).Stretch()
}

func secretsSection(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.Secret {
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := strings.ToLower(strings.TrimSpace(m.KubeResQuery.Get()))
		var out []kubeapi.Secret
		for _, sec := range m.Secrets.Get().Items {
			if !sys && systemNamespace(sec.Namespace()) {
				continue
			}
			if ns != "" && sec.Namespace() != ns {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(sec.Name()+" "+sec.Namespace()+" "+sec.Type), q) {
				continue
			}
			out = append(out, sec)
		}
		return out
	}).WithEqual(nil)

	type S = kubeapi.Secret
	cols := []flatCol[S]{
		{title: tr("Name"), col: listCol{flex: 1.4}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, S.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), col: listCol{width: 120}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Map(r, S.Namespace))
		}},
		{title: tr("Type"), col: listCol{flex: 1}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Map(r, func(s S) string { return s.Type }))
		}},
		{title: tr("Keys"), col: listCol{width: 64}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(s S) string { return itoa(s.KeyCount()) })).Size(13).NoWrap()
		}},
		{title: tr("Age"), col: listCol{width: 96}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(s S, now time.Time) string {
				if s.Metadata.Created.IsZero() {
					return "—"
				}
				return since(s.Metadata.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[S]) ggui.Widget {
		return ggui.View(r, func(sec S) ggui.Widget {
			return widget.Row(
				tip(iconButton(lucide.Eye, tr("Inspect secret"), func() { m.OpenSecretInspector(sec) }), tr("Inspect secret")),
				moreMenu(tr("More actions for %s", sec.Name()),
					ui.MenuItem(tr("Inspect secret"), func() { m.OpenSecretInspector(sec) }),
					ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML("Secret", sec.Namespace(), sec.Name()) }),
					ui.MenuItem(tr("Copy name"), func() { m.Copy(sec.Name(), sec.Name()) }),
					ui.MenuSeparator(),
					ui.MenuItem(tr("Delete…"), func() { m.AskDeleteSecret(sec) }).Destructive(),
				),
			).Gap(2)
		})
	}
	note := kubeResourceEmptyNote(m, ggui.Map(visible, func(v []S) int { return len(v) }), ggui.Map(m.Secrets, func(l Listing[S]) int { return len(l.Items) }), tr("No Secrets found."))
	return widget.Column(
		flatTable(visible, S.Key, S.Name, cols, actions, func(sec S) { m.OpenSecretInspector(sec) }),
		note,
	).Stretch()
}

func pvcsSection(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.PersistentVolumeClaim {
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := strings.ToLower(strings.TrimSpace(m.KubeResQuery.Get()))
		var out []kubeapi.PersistentVolumeClaim
		for _, pvc := range m.PVCs.Get().Items {
			if !sys && systemNamespace(pvc.Namespace()) {
				continue
			}
			if ns != "" && pvc.Namespace() != ns {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(pvc.Name()+" "+pvc.Namespace()+" "+pvc.StorageClass()), q) {
				continue
			}
			out = append(out, pvc)
		}
		return out
	}).WithEqual(nil)

	type P = kubeapi.PersistentVolumeClaim
	cols := []flatCol[P]{
		{title: tr("Name"), col: listCol{flex: 1.3}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, P.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), col: listCol{width: 112}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Map(r, P.Namespace))
		}},
		{title: tr("Status"), col: listCol{width: 92}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(p P) string { return p.Status.Phase }), func(phase string) ggui.Widget {
				col := colorGray
				switch phase {
				case "Bound":
					col = colorGreen
				case "Pending":
					col = colorAmber
				case "Lost":
					col = colorRed
				}
				return stateLabel(col, phase, false, "")
			})
		}},
		{title: tr("Capacity"), col: listCol{width: 84}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(p P) string {
				if c := p.Capacity(); c != "" {
					return c
				}
				return "—"
			})).Size(13).NoWrap()
		}},
		{title: tr("Access"), col: listCol{width: 84}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Map(r, func(p P) string { return p.AccessModesText() }))
		}},
		{title: tr("Storage class"), col: listCol{flex: 1}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Map(r, func(p P) string {
				if sc := p.StorageClass(); sc != "" {
					return sc
				}
				return "—"
			}))
		}},
		{title: tr("Age"), col: listCol{width: 90}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(p P, now time.Time) string {
				if p.Metadata.Created.IsZero() {
					return "—"
				}
				return since(p.Metadata.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[P]) ggui.Widget {
		return ggui.View(r, func(pvc P) ggui.Widget {
			return widget.Row(
				tip(iconButton(lucide.FileCode, tr("View YAML"), func() { m.OpenResourceYAML("PersistentVolumeClaim", pvc.Namespace(), pvc.Name()) }), tr("View YAML")),
				moreMenu(tr("More actions for %s", pvc.Name()),
					ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML("PersistentVolumeClaim", pvc.Namespace(), pvc.Name()) }),
					ui.MenuItem(tr("Copy name"), func() { m.Copy(pvc.Name(), pvc.Name()) }),
					ui.MenuSeparator(),
					ui.MenuItem(tr("Delete…"), func() { m.AskDeletePVC(pvc) }).Destructive(),
				),
			).Gap(2)
		})
	}
	note := kubeResourceEmptyNote(m, ggui.Map(visible, func(v []P) int { return len(v) }), ggui.Map(m.PVCs, func(l Listing[P]) int { return len(l.Items) }), tr("No PersistentVolumeClaims found."))
	return widget.Column(
		flatTable(visible, P.Key, P.Name, cols, actions, func(pvc P) { m.OpenResourceYAML("PersistentVolumeClaim", pvc.Namespace(), pvc.Name()) }),
		note,
	).Stretch()
}

func kubeResourceEmptyNote(m *Model, visibleCount, totalCount ggui.Readable[int], emptyMsg string) ggui.Widget {
	type st struct {
		vis, total int
		filtered   bool
		system     bool
	}
	state := ggui.Derived(func() st {
		return st{
			vis:      visibleCount.Get(),
			total:    totalCount.Get(),
			filtered: strings.TrimSpace(m.KubeResQuery.Get()) != "" || m.KubeNamespace.Get() != "",
			system:   m.SystemPods.Get(),
		}
	})
	return ggui.View(state, func(s st) ggui.Widget {
		if s.vis > 0 {
			return ggui.Empty()
		}
		if s.filtered {
			return widget.Padding(widget.Row(
				widget.Expanded(ui.Caption(tr("No resources match the current filter.")).Size(13)),
				ui.Button(tr("Clear filter"), func() {
					m.KubeResQuery.Set("")
					m.KubeNamespace.Set("")
				}).Outline().Size(ui.ButtonExtraSmall),
			).Gap(8).Align(widget.AlignCenter), 10, flatGutter)
		}
		if !s.system && s.total > 0 {
			return widget.Padding(widget.Row(
				widget.Expanded(ui.Caption(trn(s.total, "%d system resource hidden by the switch above.", "%d system resources hidden by the switch above.")).Size(13)),
				ui.Button(tr("Show system"), func() { m.SystemPods.Set(true) }).Outline().Size(ui.ButtonExtraSmall),
			).Gap(8).Align(widget.AlignCenter), 10, flatGutter)
		}
		return widget.Padding(ui.Caption(emptyMsg).Size(13), 12, flatGutter)
	})
}

// secretViewDialog inspects a Kubernetes Secret with per-key reveal and copy.
func secretViewDialog(m *Model) ggui.Widget {
	revealed := ggui.State(map[string]bool{})
	ggui.Watch(m.SecretViewOpen, func(open bool) {
		if !open {
			revealed.Set(map[string]bool{})
		}
	})
	body := ggui.View(m.SecretViewTarget, func(sec kubeapi.Secret) ggui.Widget {
		keys := make([]string, 0, len(sec.Data))
		for k := range sec.Data {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if len(keys) == 0 {
			return ui.Caption(tr("This Secret has no data entries.")).Size(13)
		}
		rows := make([]ggui.Widget, 0, len(keys))
		for _, k := range keys {
			key := k
			decoded := sec.Decoded(key)
			valView := ggui.View(ggui.Map(revealed, func(r map[string]bool) bool { return r[key] }), func(show bool) ggui.Widget {
				txt := "••••••••••••"
				if show {
					txt = decoded
				}
				return widget.Row(
					widget.Expanded(ui.Mono(txt).Size(12).Selectable()),
					tip(iconButton(lucide.Eye, tr("Toggle visibility"), func() {
						next := map[string]bool{}
						for rk, rv := range ggui.Peek(revealed) {
							next[rk] = rv
						}
						next[key] = !next[key]
						revealed.Set(next)
					}), tr("Toggle visibility")),
					tip(iconButton(lucide.Copy, tr("Copy value"), func() { m.Copy(decoded, key) }), tr("Copy")),
				).Gap(6).Align(widget.AlignCenter)
			})
			rows = append(rows, widget.Column(
				hairline(),
				widget.Box(widget.Column(
					widget.Text(key).Size(12.5).Weight(ggui.WeightSemibold).NoWrap(),
					valView,
				).Gap(4).Stretch()).Pad(8, 2),
			).Stretch())
		}
		return widget.Box(widget.Scroll(widget.Column(rows...).Stretch())).MaxHeight(380).Radius(8).Fill(uitheme.Muted).Border(1, colorBorder).Pad(0, 10)
	})
	title := ggui.Map(m.SecretViewTarget, func(s kubeapi.Secret) string {
		if s.Name() == "" {
			return tr("Secret")
		}
		return s.Namespace() + "/" + s.Name()
	})
	sub := ggui.Map(m.SecretViewTarget, func(s kubeapi.Secret) string { return s.Type })
	return ui.Dialog(m.SecretViewOpen, widget.Column(
		widget.Column(
			ui.HeadingOf(title).Size(16),
			ui.CaptionOf(sub).Size(12.5),
		).Gap(2).Stretch(),
		body,
	).Gap(12).Stretch()).Width(620).Name(tr("Inspect secret")).Footer(
		ui.Button(tr("Close"), func() { m.SecretViewOpen.Set(false) }),
	)
}
