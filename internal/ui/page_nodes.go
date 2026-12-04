package ui

import (
	"cmp"
	"slices"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// nodesSection lists the cluster's nodes on the Kubernetes page, with Add
// node, and Remove for each agent.
func nodesSection(m *Model) ggui.Widget {
	nodes := ggui.Combine(m.Rows, m.KubeNodes, clusterNodes).
		WithEqual(func(a, b []ClusterNode) bool { return slices.EqualFunc(a, b, ClusterNode.Equal) })
	type addState struct {
		why    string
		adding bool
	}
	blocked := ggui.Combine(m.Rows, m.AddingNode, func(rows []Row, adding bool) addState {
		return addState{why: AddNodeBlocked(rows), adding: adding}
	})
	add := ggui.View(blocked, func(st addState) ggui.Widget {
		if st.adding {
			return ui.ButtonWith(widget.Row(ui.Spinner().Size(12), widget.Text(tr("Adding node…"))).Gap(6).Align(widget.AlignCenter), nil).
				Outline().Size(ui.ButtonSmall).Name(tr("Add node")).Disabled(true)
		}
		b := ui.Button(tr("Add node"), m.AddNode).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Plus, 13)).Disabled(st.why != "")
		if st.why != "" {
			return tip(b, st.why)
		}
		return b
	})
	count := widget.TextOf(ggui.Map(nodes, func(ns []ClusterNode) string {
		if len(ns) == 0 {
			return ""
		}
		return trn(len(ns), "%d node", "%d nodes")
	})).Size(12).Color(colorDim).NoWrap()
	name := func(n ClusterNode) string { return n.Row.Spec.Name }
	cols := []flatCol[ClusterNode]{
		{tr("Name"), listCol{flex: 1.4}, func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{tr("Role"), listCol{width: 70}, func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return quietText(ggui.Map(r, func(n ClusterNode) string {
				if n.Server {
					return tr("server")
				}
				return tr("agent")
			}))
		}},
		{tr("Address"), listCol{width: 104}, func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(n ClusterNode) string { return cmp.Or(n.Addr, "—") }), func(addr string) ggui.Widget {
				return ui.Mono(addr).Size(12).Color(colorGray).NoWrap().Ellipsis()
			})
		}},
		{tr("Status"), listCol{width: 108}, func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(n ClusterNode) ClusterNode { return n }).WithEqual(ClusterNode.Equal), nodeStatusLabel)
		}},
		{tr("Version"), listCol{flex: 1}, func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return quietText(ggui.Map(r, func(n ClusterNode) string { return cmp.Or(n.Version, "—") }))
		}},
	}
	actions := func(r ggui.Readable[ClusterNode]) ggui.Widget {
		return ggui.View(ggui.Map(r, func(n ClusterNode) ClusterNode { return n }).WithEqual(ClusterNode.Equal), func(n ClusterNode) ggui.Widget {
			id := n.Row.Spec.ID
			acts := []ggui.Widget{
				tip(iconButton(lucide.ScrollText, tr("Logs of %s", n.Row.Spec.Name), func() { m.ShowSandbox(id, 0) }), tr("Logs")),
			}
			if !n.Server {
				acts = append(acts, tip(iconButton(lucide.Trash, tr("Remove %s", n.Row.Spec.Name), func() { m.AskRemoveNode(id) }), tr("Remove node")))
			}
			return widget.Row(acts...).Gap(2)
		})
	}
	table := ggui.View(ggui.Map(nodes, func(ns []ClusterNode) bool { return len(ns) > 0 }), func(any bool) ggui.Widget {
		if !any {
			return widget.Column(hairline(), widget.Box(dimText(tr("Set up Kubernetes to add nodes.")).Size(13)).Pad(11, 0)).Stretch()
		}
		return flatTable(nodes, func(n ClusterNode) string { return n.Row.Spec.ID }, name, cols, actions,
			func(n ClusterNode) { m.ShowSandbox(n.Row.Spec.ID, 0) })
	})
	return widget.Column(
		sectionHead(tr("Nodes"), count, add),
		table,
		widget.Box(widget.Text(tr("Each node runs in a sandbox of its own. Agents join the server on a network the app makes between them.")).
			Size(12.5).Color(colorDim)).Pad(10, 0, 0, 0),
	).Stretch()
}

// nodeStatusLabel is what the cluster says of a node, or its sandbox's
// state while it is in none.
func nodeStatusLabel(n ClusterNode) ggui.Widget {
	st := n.Row.State
	switch {
	case !st.Status.Active():
		return statusLabel(st)
	case st.Status == sandbox.Stopping:
		return stateLabel(colorAmber, tr("Stopping"), true, "")
	case st.Paused:
		return stateLabel(colorAmber, tr("Paused"), false, "")
	case n.Ready:
		return stateLabel(colorGreen, tr("Ready"), false, "")
	case n.Registered:
		return stateLabel(colorAmber, tr("Not ready"), false, "")
	}
	return stateLabel(colorAmber, tr("Joining…"), true, "")
}
