package ui

import (
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// servicesView is the Services view of the cluster: the services of the
// cluster, filtered via the toolbar query and System services switch, with
// the NodePorts that reach this computer and a way to forward a port to any.
func servicesView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func() viewState {
		l := m.Services.Get()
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
			return ui.Alert(tr("Could not list the services"), s.err).Destructive().Icon(icons.Alert)
		}
		return servicesSection(m)
	})
}

func servicesSection(m *Model) ggui.Widget {
	type emptyState struct {
		visible  int
		total    int
		filtered bool
		system   bool
	}
	st := ggui.Derived(func() emptyState {
		total := m.Services.Get().Items
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := m.ServiceQuery.Get()
		vis := filterServices(namespaceServices(userServices(total, sys), ns), q)
		return emptyState{
			visible:  len(vis),
			total:    len(total),
			filtered: strings.TrimSpace(q) != "" || ns != "",
			system:   sys,
		}
	})
	note := ggui.View(st, func(s emptyState) ggui.Widget {
		if s.visible > 0 {
			return ggui.Empty()
		}
		if s.filtered {
			return widget.Padding(widget.Row(
				widget.Expanded(ui.Caption(tr("No services match the current filter.")).Size(13)),
				ui.Button(tr("Clear filter"), func() {
					m.ServiceQuery.Set("")
					m.KubeNamespace.Set("")
				}).Outline().Size(ui.ButtonExtraSmall),
			).Gap(8).Align(widget.AlignCenter), 10, flatGutter)
		}
		if !s.system && s.total > 0 {
			return widget.Padding(
				ui.Caption(trn(s.total, "%d system service hidden by the switch above.", "%d system services hidden by the switch above.")).Size(13),
				12, flatGutter,
			)
		}
		return widget.Padding(ui.Caption(tr("No services in the cluster yet.")).Size(13), 12, flatGutter)
	})
	return widget.Column(servicesTable(m), note).Stretch()
}

// clusterSpecOf follows the spec of the cluster's sandbox.
func clusterSpecOf(m *Model) ggui.Readable[sandbox.Spec] {
	return ggui.Map(m.Rows, func(rows []Row) sandbox.Spec {
		r, _ := m.RecipeSandbox(rows, recipes.Kubernetes)
		return r.Spec
	}).WithEqual(sandbox.Spec.Equal)
}

func servicesTable(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.Service {
		items := userServices(m.Services.Get().Items, m.SystemPods.Get())
		items = namespaceServices(items, m.KubeNamespace.Get())
		items = filterServices(items, m.ServiceQuery.Get())
		return sortServicesBy(items, m.ServiceSort.Get())
	}).WithEqual(nil)
	spec := clusterSpecOf(m)
	type S = kubeapi.Service
	cols := []flatCol[S]{
		{title: tr("Name"), sortKey: ServiceSortName, col: listCol{flex: 1.2}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, S.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), sortKey: ServiceSortNamespace, col: listCol{width: 104}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Map(r, S.Namespace))
		}},
		{title: tr("Type"), sortKey: ServiceSortType, col: listCol{width: 96}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(s S) string { return s.Spec.Type })).Size(13).NoWrap().Ellipsis()
		}},
		{title: tr("Cluster IP"), sortKey: ServiceSortClusterIP, col: listCol{width: 104}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(s S) string {
				if ip := s.Spec.ClusterIP; ip != "" && ip != "None" {
					return ip
				}
				return tr("headless")
			}), func(ip string) ggui.Widget { return ui.Mono(ip).Size(12).Color(colorGray).NoWrap().Ellipsis() })
		}},
		{title: tr("Ports"), col: listCol{flex: 1}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(s S) string {
				var parts []string
				for _, p := range s.Spec.Ports {
					parts = append(parts, portText(p))
				}
				return strings.Join(parts, ", ")
			}), func(s string) ggui.Widget {
				if s == "" {
					return dimText("—").Size(13)
				}
				return ui.OverflowTooltip(ui.Mono(s).Size(12).Color(colorGray).NoWrap().Ellipsis())
			})
		}},
		{title: tr("On this computer"), col: listCol{width: 196}, cell: func(r ggui.Readable[S]) ggui.Widget {
			type reachInfo struct {
				ports []NodePortReach
				proxy string
			}
			info := ggui.Derived(func() reachInfo {
				svc := r.Get()
				lp := m.LocalProxy.Get()
				proxyURL := ""
				if lp.Running {
					key := svc.Namespace() + "/" + svc.Name()
					for _, rt := range lp.Routes {
						if rt.Kind == "k8s" && rt.Name == key {
							proxyURL = localproxy.FormatURL("https", rt.Host, lp.HTTPSPort)
							break
						}
					}
				}
				return reachInfo{ports: nodePortReach(svc, spec.Get()), proxy: proxyURL}
			}).WithEqual(nil)
			return ggui.View(info, func(ri reachInfo) ggui.Widget {
				if len(ri.ports) > 0 {
					return nodePortCell(m, ri.ports)
				}
				if ri.proxy != "" {
					label := widget.Row(
						ui.Mono(strings.TrimPrefix(ri.proxy, "https://")).Size(12).Color(colorLink).NoWrap().Ellipsis(),
						glyph(lucide.ExternalLink, 12).Color(colorLink),
					).Gap(4).Align(widget.AlignCenter)
					return tip(ui.ButtonWith(label, func() { m.Open(ri.proxy) }).Ghost().Size(ui.ButtonExtraSmall).Pad(2, 4).
						Name(tr("Open %s", ri.proxy)), tr("Open %s", ri.proxy))
				}
				return dimText("—").Size(13)
			})
		}},
		{title: tr("Selector"), col: listCol{flex: 1}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Map(r, func(s S) string {
				if sel := s.SelectorText(); sel != "" {
					return sel
				}
				return "—"
			}))
		}},
		{title: tr("Age"), sortKey: ServiceSortAge, col: listCol{width: 92}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(s S, now time.Time) string {
				if s.Metadata.Created.IsZero() {
					return "—"
				}
				return since(s.Metadata.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[S]) ggui.Widget {
		return ggui.View(r, func(s S) ggui.Widget {
			why := forwardable(s)
			forward := iconButton(lucide.ArrowLeftRight, tr("Forward a port to %s", s.Name()), func() { m.AskForwardService(s) }).Disabled(why != "")
			if why == "" {
				why = tr("Forward a port…")
			}
			return widget.Row(tip(forward, why), serviceMenu(m, s, ggui.Peek(spec))).Gap(2)
		})
	}
	return sortableFlatTable(visible, S.Key, S.Name, cols, m.ServiceSort, m.ToggleServiceSort, actions, nil)
}

// nodePortCell tells of the ports a service takes on the node: the first,
// as a link that opens it when this computer reaches it, or why it does
// not, and how many more there are.
func nodePortCell(m *Model, list []NodePortReach) ggui.Widget {
	if len(list) == 0 {
		return dimText("—").Size(13)
	}
	r := list[0]
	var first ggui.Widget
	if r.Address != "" {
		url := r.URL()
		label := widget.Row(
			ui.Mono(r.Address).Size(12).Color(colorLink).NoWrap(),
			glyph(lucide.ExternalLink, 12).Color(colorLink),
		).Gap(4).Align(widget.AlignCenter)
		first = tip(ui.ButtonWith(label, func() { m.Open(url) }).Ghost().Size(ui.ButtonExtraSmall).Pad(2, 4).
			Name(tr("Open %s", url)), tr("Open %s", url))
	} else {
		first = tip(widget.Row(
			glyph(lucide.TriangleExclamationPoint, 13).Color(colorAmber),
			ui.Caption(tr("%d · not reachable", r.Port)).Size(12).NoWrap().Ellipsis(),
		).Gap(6).Align(widget.AlignCenter), r.Why)
	}
	if len(list) == 1 {
		return first
	}
	return widget.Row(first, ui.Caption("+"+itoa(len(list)-1)).Size(12)).Gap(6).Align(widget.AlignCenter)
}

// serviceMenu is what can be done with a service.
func serviceMenu(m *Model, s kubeapi.Service, spec sandbox.Spec) ggui.Widget {
	link := ggui.Peek(m.KubeLink.View)
	items := []ggui.Widget{
		ui.MenuItem(tr("Forward a port…"), func() { m.AskForwardService(s) }).Disabled(forwardable(s) != ""),
		ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML("Service", s.Namespace(), s.Name()) }),
	}
	for _, r := range nodePortReach(s, spec) {
		if r.Address == "" {
			continue
		}
		url, addr := r.URL(), r.Address
		items = append(items,
			ui.MenuItem(tr("Open %s", url), func() { m.Open(url) }),
			ui.MenuItem(tr("Copy address %s", addr), func() { m.Copy(addr, addr) }),
		)
	}
	items = append(items,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Copy name"), func() { m.Copy(s.Name(), s.Name()) }),
		ui.MenuItem(tr("Copy kubectl describe command"), func() {
			m.Copy(kubectlCommand(link, "describe", "service", "-n", s.Namespace(), s.Name()), "kubectl describe")
		}),
	)
	if len(s.Spec.Ports) > 0 && forwardable(s) == "" {
		p := s.Spec.Ports[0].Port
		f := PortForward{Target: kubeapi.Target{Namespace: s.Namespace(), Service: s.Name(), Port: p}, Local: defaultLocal(p)}
		items = append(items, ui.MenuItem(tr("Copy kubectl port-forward command"), func() { m.Copy(kubectlForward(link, f), "kubectl port-forward") }))
	}
	return moreMenu(tr("More actions for %s", s.Name()), items...)
}
