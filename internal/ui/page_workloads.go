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
)

// workloadsView is the Workloads view of the cluster: the Deployments,
// StatefulSets, DaemonSets and Jobs that make the cluster's pods, filtered
// via the toolbar query and System workloads switch.
func workloadsView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func() viewState {
		l := m.Workloads.Get()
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
			return ui.Alert(tr("Could not list the workloads"), s.err).Destructive().Icon(icons.Alert)
		}
		return workloadsSection(m)
	})
}

func workloadsSection(m *Model) ggui.Widget {
	type emptyState struct {
		visible  int
		total    int
		filtered bool
		system   bool
	}
	st := ggui.Derived(func() emptyState {
		total := m.Workloads.Get().Items
		sys := m.SystemPods.Get()
		ns := m.KubeNamespace.Get()
		q := m.WorkloadQuery.Get()
		vis := filterWorkloads(namespaceWorkloads(userWorkloads(total, sys), ns), q)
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
				widget.Expanded(ui.Caption(tr("No workloads match the current filter.")).Size(13)),
				ui.Button(tr("Clear filter"), func() {
					m.WorkloadQuery.Set("")
					m.KubeNamespace.Set("")
				}).Outline().Size(ui.ButtonExtraSmall),
			).Gap(8).Align(widget.AlignCenter), 10, flatGutter)
		}
		if !s.system && s.total > 0 {
			return widget.Padding(
				ui.Caption(trn(s.total, "%d system workload hidden by the switch above.", "%d system workloads hidden by the switch above.")).Size(13),
				12, flatGutter,
			)
		}
		return widget.Padding(ui.Caption(tr("No workloads in the cluster yet.")).Size(13), 12, flatGutter)
	})
	return widget.Column(workloadsTable(m), note).Stretch()
}

func workloadsTable(m *Model) ggui.Widget {
	visible := ggui.Derived(func() []kubeapi.Workload {
		items := userWorkloads(m.Workloads.Get().Items, m.SystemPods.Get())
		items = namespaceWorkloads(items, m.KubeNamespace.Get())
		items = filterWorkloads(items, m.WorkloadQuery.Get())
		return sortWorkloadsBy(items, m.WorkloadSort.Get())
	}).WithEqual(nil)
	pods := ggui.Map(m.Pods, func(l Listing[kubeapi.Pod]) []kubeapi.Pod { return l.Items }).WithEqual(nil)
	type W = kubeapi.Workload
	cols := []flatCol[W]{
		{title: tr("Kind"), sortKey: WorkloadSortKind, col: listCol{width: 132}, cell: func(r ggui.Readable[W]) ggui.Widget {
			type state struct {
				kind string
				h    kubeapi.Health
				why  string
			}
			return ggui.View(ggui.Combine(r, pods, func(w W, p []kubeapi.Pod) state {
				h, why := workloadHealth(w, p)
				return state{w.Kind, h, why}
			}), func(s state) ggui.Widget {
				return stateLabel(healthColor(s.h), s.kind, s.h == kubeapi.Changing, s.why)
			})
		}},
		{title: tr("Name"), sortKey: WorkloadSortName, col: listCol{flex: 1.4}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, W.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), sortKey: WorkloadSortNamespace, col: listCol{width: 116}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return quietText(ggui.Map(r, W.Namespace))
		}},
		{title: tr("Ready"), sortKey: WorkloadSortReady, col: listCol{width: 68}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, W.ReadyText)).Size(13).NoWrap()
		}},
		{title: tr("Up to date"), col: listCol{width: 76}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(w W) string {
				if w.Kind == kubeapi.KindJob || w.Kind == kubeapi.KindCronJob {
					return "—"
				}
				return itoa(w.UpToDate)
			})).Size(13).NoWrap()
		}},
		{title: tr("Age"), sortKey: WorkloadSortAge, col: listCol{width: 96}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(w W, now time.Time) string {
				if w.Metadata.Created.IsZero() {
					return "—"
				}
				return since(w.Metadata.Created, now)
			}))
		}},
		{title: tr("Images"), col: listCol{flex: 1}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(w W) string { return strings.Join(w.Images, ", ") }), func(s string) ggui.Widget {
				return ui.OverflowTooltip(widget.Text(s).Size(13).Color(colorGray).NoWrap().Ellipsis())
			})
		}},
	}
	actions := func(r ggui.Readable[W]) ggui.Widget {
		return ggui.View(r, func(w W) ggui.Widget {
			if w.Triggerable() {
				return widget.Row(
					tip(iconButton(lucide.Play, tr("Run %s now", w.Name()), func() { m.TriggerCronJob(w) }), tr("Run now")),
					workloadMenu(m, w),
				).Gap(2)
			}
			return widget.Row(
				tip(iconButton(lucide.Hexagon, tr("Pods of %s", w.Name()), func() { m.ShowWorkloadPods(w) }), tr("Show pods")),
				workloadMenu(m, w),
			).Gap(2)
		})
	}
	return sortableFlatTable(visible, W.Key, W.Name, cols, m.WorkloadSort, m.ToggleWorkloadSort, actions, func(w W) { m.ShowWorkloadPods(w) })
}

// workloadMenu is what can be done to a workload.
func workloadMenu(m *Model, w kubeapi.Workload) ggui.Widget {
	link := ggui.Peek(m.KubeLink.View)
	deleting := w.Metadata.Deleted != nil
	items := []ggui.Widget{
		ui.MenuItem(tr("Show pods"), func() { m.ShowWorkloadPods(w) }),
		ui.MenuItem(tr("View YAML"), func() { m.OpenResourceYAML(w.Kind, w.Namespace(), w.Name()) }),
	}
	if w.Triggerable() {
		items = append(items, ui.MenuItem(tr("Run now"), func() { m.TriggerCronJob(w) }).Disabled(deleting))
	}
	if w.Scalable() {
		items = append(items, ui.MenuItem(tr("Scale…"), func() { m.AskScale(w) }).Disabled(deleting))
	}
	if w.Restartable() {
		items = append(items, ui.MenuItem(tr("Restart…"), func() { m.AskRestart(w) }).Disabled(deleting))
	}
	items = append(items,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Copy name"), func() { m.Copy(w.Name(), w.Name()) }),
		ui.MenuItem(tr("Copy kubectl describe command"), func() { m.Copy(kubectlWorkload(link, w, "describe"), "kubectl describe") }),
	)
	if w.Triggerable() {
		items = append(items, ui.MenuItem(tr("Run now"), func() { m.TriggerCronJob(w) }).Disabled(deleting))
	}
	if w.Scalable() {
		cmd := kubectlWorkload(link, w, "scale", "--replicas="+itoa(w.Desired))
		items = append(items, ui.MenuItem(tr("Copy kubectl scale command"), func() { m.Copy(cmd, "kubectl scale") }))
	}
	if w.Restartable() {
		cmd := kubectlCommand(link, "rollout", "restart", strings.ToLower(w.Kind)+"/"+w.Name(), "-n", w.Namespace())
		items = append(items, ui.MenuItem(tr("Copy kubectl rollout restart command"), func() { m.Copy(cmd, "kubectl rollout restart") }))
	}
	items = append(items,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Delete…"), func() { m.AskDeleteWorkload(w) }).Destructive().Disabled(deleting),
	)
	return moreMenu(tr("More actions for %s", w.Name()), items...)
}

// scaleDialog sets how many pods a Deployment or StatefulSet runs.
func scaleDialog(m *Model) ggui.Widget {
	title := ui.HeadingOf(ggui.Map(m.ScaleTarget, func(w kubeapi.Workload) string { return tr("Scale %s", w.Name()) })).Size(17)
	text := ui.CaptionOf(ggui.Map(m.ScaleTarget, func(w kubeapi.Workload) string {
		return tr("%s %s · wanted now: %d · ready: %d", w.Kind, w.Name(), w.Desired, w.Ready)
	}))
	scale := func() {
		w, n := ggui.Peek(m.ScaleTarget), int(ggui.Peek(m.ScaleReplicas))
		m.ScaleOpen.Set(false)
		if n == w.Desired {
			return
		}
		m.ScaleWorkload(w, n)
	}
	note := ggui.View(ggui.Combine(m.ScaleTarget, m.ScaleReplicas, func(w kubeapi.Workload, n float64) string {
		switch {
		case n == 0:
			return tr("At 0, all its pods stop; it stays, to be scaled up again.")
		case w.Kind == kubeapi.KindStatefulSet:
			return tr("A StatefulSet adds and removes its pods one at a time, the last first.")
		}
		return ""
	}), func(s string) ggui.Widget {
		if s == "" {
			return ggui.Empty()
		}
		return widget.Padding(ui.Caption(s).Size(12), 14, 0, 0, 0)
	})
	return ui.Dialog(m.ScaleOpen, widget.Column(
		widget.Padding(widget.Column(title, text).Gap(4), 0, 32, 0, 0),
		widget.Column(
			ui.Field(tr("Replicas"), ui.NumberInput(m.ScaleReplicas).Range(0, 100).Step(1).Precision(0).Name(tr("Replicas"))),
			note,
		).Stretch(),
	).Gap(14).Stretch()).
		Name(tr("Scale")).Width(420).
		Footer(
			ui.Button(tr("Cancel"), func() { m.ScaleOpen.Set(false) }).Outline(),
			ui.Button(tr("Scale"), scale),
		)
}
