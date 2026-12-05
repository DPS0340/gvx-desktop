package ui

import (
	"image/color"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/dockercli"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// recipeStatus is the state of a preset's sandbox, or ok false when it
// has not been set up.
func recipeRow(m *Model, key string) ggui.Readable[Row] {
	return ggui.Map(m.Rows, func(rows []Row) Row {
		r, _ := m.RecipeSandbox(rows, key)
		return r
	}).WithEqual(Row.Equal)
}

// recipeHead is the head of a recipe's part of its page: its name, the
// state of its sandbox, and what is done to it, with extra after.
func recipeHead(m *Model, key string, row ggui.Readable[Row], title string, extra ...ggui.Widget) ggui.Widget {
	return ggui.View(row, func(r Row) ggui.Widget {
		var actions []ggui.Widget
		var state ggui.Widget
		switch {
		case r.Spec.ID == "":
			state = dimText(tr("Not set up yet."))
			actions = append(actions, ui.Button(tr("Set up and start"), func() { m.CreateFromRecipe(key) }).Size(ui.ButtonSmall).Icon(glyph(lucide.Play, 13)))
		case r.State.Status.Active() && r.State.Paused:
			state = statusLabel(r.State)
			actions = append(actions,
				smallButton(tr("Logs"), func() { m.ShowSandbox(r.Spec.ID, 0) }),
				ui.Button(tr("Resume"), func() { m.ResumeSandbox(r.Spec.ID) }).Size(ui.ButtonSmall).Icon(glyph(lucide.Play, 13)),
				smallButton(tr("Stop"), func() { m.StopSandbox(r.Spec.ID) }).Disabled(r.State.Status == sandbox.Stopping),
			)
		case r.State.Status.Active():
			state = statusLabel(r.State)
			actions = append(actions, smallButton(tr("Logs"), func() { m.ShowSandbox(r.Spec.ID, 0) }))
			if r.State.Control && r.State.Status != sandbox.Stopping {
				actions = append(actions, smallButton(tr("Pause"), func() { m.PauseSandbox(r.Spec.ID) }))
			}
			actions = append(actions, smallButton(tr("Stop"), func() { m.StopSandbox(r.Spec.ID) }).Disabled(r.State.Status == sandbox.Stopping))
		default:
			state = statusLabel(r.State)
			actions = append(actions,
				smallButton(tr("Settings"), func() { m.EditSandbox(r.Spec.ID) }),
				ui.Button(tr("Start"), func() { m.StartSandbox(r.Spec.ID) }).Size(ui.ButtonSmall).Icon(glyph(lucide.Play, 13)),
			)
		}
		beside := state
		if r.State.Status.Active() {
			started := r.State.StartedAt
			beside = widget.Row(state, widget.TextOf(ggui.Map(m.Now, func(now time.Time) string { return tr("up %s", uptime(started, now)) })).
				Size(12).Color(colorDim).NoWrap()).Gap(10).Align(widget.AlignCenter)
		}
		return sectionHead(title, beside, append(actions, extra...)...)
	})
}

// ---- Docker -------------------------------------------------------------

// dockerPage is the Docker engine as a source of sandboxes: the engine and
// how it runs, what it has started, and how docker in a terminal reaches
// it. Its containers are rows of the Sandboxes page.
func dockerPage(m *Model) ggui.Widget {
	return flatPage(
		widget.Box(pageTitleRow("Docker", nil)).Pad(18, 0, 0, 0),
		twoColumns(
			func() []ggui.Widget {
				return []ggui.Widget{dockerEngineSection(m), dockerContainersSection(m)}
			},
			func() []ggui.Widget { return []ggui.Widget{dockerCLISection(m), dockerNotes(m)} },
		),
	)
}

// dockerEngineSection is the engine: its state, what it is, and where its
// API is served.
func dockerEngineSection(m *Model) ggui.Widget {
	refresh := func() ggui.Widget {
		return tip(iconButton(lucide.RefreshCw, tr("Refresh containers"), func() {
			m.LoadDocker()
			m.LoadDockerImages()
			m.LoadDockerNetworks()
			m.CheckLink(m.DockerLink)
		}), tr("Refresh"))
	}
	type heroState struct {
		engine   Engine
		status   SandboxEngineStatus
		proxyErr string
	}
	hs := ggui.Derived(func() heroState {
		return heroState{engine: m.Engine.Get(), status: m.SandboxEngineStatus.Get(), proxyErr: m.DockerProxyErr.Get()}
	})
	head := ggui.View(hs, func(s heroState) ggui.Widget {
		state := stateLabel(colorGreen, tr("Running"), false, "")
		var actions []ggui.Widget
		switch {
		case s.engine.Checked && !s.engine.Ready():
			state = stateLabel(colorRed, tr("Engine unavailable"), false, s.engine.Err)
			actions = append(actions, smallButton(tr("Retry"), func() { m.DetectEngine(nil) }))
		case s.status.Opening:
			state = stateLabel(colorAmber, tr("Starting"), true, "")
		case s.status.Err != "":
			state = stateLabel(colorRed, tr("Failed"), false, s.status.Err)
			actions = append(actions, smallButton(tr("Retry"), m.RetrySandboxEngine))
		case s.proxyErr != "":
			state = stateLabel(colorAmber, tr("Listener failed"), false, s.proxyErr)
			actions = append(actions, smallButton(tr("Retry"), m.RetrySandboxEngine))
		}
		return sectionHead(tr("Sandbox engine"), state, append(actions, refresh())...)
	})
	text := partText(tr("Each container runs as its own unprivileged gvx sandbox, with no dockerd between them: the docker CLI talks to GVX Desktop."))
	type facts struct {
		open bool
		v    dockerapi.Version
		host string
	}
	known := ggui.Derived(func() facts {
		return facts{m.ContainersOpen.Get(), m.DockerVersion.Get(), m.DockerEndpoint.Get()}
	})
	rows := ggui.View(known, func(f facts) ggui.Widget {
		var out []ggui.Widget
		if f.open && f.v.Version != "" {
			out = append(out,
				factRow(tr("Version"), factText(f.v.Version, false), "API "+f.v.APIVersion),
				factRow(tr("Platform"), factText(f.v.OS+"/"+f.v.Arch, false), ""),
				factRow(tr("Kernel"), factText(f.v.KernelVersion, false), ""),
			)
		}
		out = append(out, factRow("DOCKER_HOST", factText(displayDockerHost(f.host), true), ""))
		return widget.Column(out...).Stretch()
	})
	parts := []ggui.Widget{head, text, rows, hairline()}
	// What builds images, and what runs those the engine cannot itself.
	parts = append(parts, widget.Box(widget.Column(
		sandboxBuilderStatus(m),
		ggui.If(ggui.Map(m.Settings, func(s storeSettings) bool { return s.Amd64Builds }), func() ggui.Widget { return amd64BuilderStatus(m) }),
		ggui.If(ggui.Map(m.Settings, func(s storeSettings) bool { return s.MicroVMContainers }), func() ggui.Widget { return microVMStatus(m) }),
	).Gap(8).Stretch()).Pad(12, 0, 0, 0))
	return widget.Column(parts...).Stretch()
}

// dockerOwner is what the engine started on its own: a Compose project,
// with its containers, or a container that docker run made.
type dockerOwner struct {
	row  containerRow
	busy bool
}

// dockerContainersSection lists what the engine runs by what started it: a
// Compose project in one line, where what is done to its containers
// together is done, and each container of none. Every container is a row
// of the Sandboxes page.
func dockerContainersSection(m *Model) ggui.Widget {
	owners := ggui.Derived(func() []dockerOwner {
		if !m.ContainersOpen.Get() {
			return nil
		}
		busy := m.BusyOps.Get()
		var out []dockerOwner
		for _, r := range containerRows(m.DockerContainers.Get().Items, "", nil) {
			switch {
			case r.Head:
				out = append(out, dockerOwner{r, busy["proj:"+r.Project]})
			case r.C.Project() == "":
				out = append(out, dockerOwner{r, busy["ctr:"+r.C.ID]})
			}
		}
		return out
	}).WithEqual(nil)
	count := widget.TextOf(ggui.Derived(func() string {
		if !m.ContainersOpen.Get() {
			return m.ContainersAccess.Get().Reason()
		}
		l := m.DockerContainers.Get()
		switch {
		case l.Err != "":
			return l.Err
		case !l.Loaded:
			return ""
		}
		return tr("%d of %d running", m.RunningContainers.Get(), len(l.Items))
	})).Size(12).Color(colorDim).NoWrap()
	head := sectionHead(tr("Containers"), count,
		smallButton(tr("Pull image"), func() { m.OpenDockerPull("") }).BindDisabled(ggui.Not(m.ContainersOpen)),
		quietLink(tr("Open in Sandboxes"), func() { m.ShowScope(ScopeDocker) }),
	)
	cols := []flatCol[dockerOwner]{
		{title: tr("Name"), col: listCol{flex: 1}, cell: func(r ggui.Readable[dockerOwner]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(o dockerOwner) string {
				if o.row.Head {
					return o.row.Project
				}
				return o.row.C.Name()
			})).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Started by"), col: listCol{width: 170}, cell: func(r ggui.Readable[dockerOwner]) ggui.Widget {
			return quietText(ggui.Map(r, func(o dockerOwner) string {
				if o.row.Head {
					return trn(len(o.row.Members), "Compose · %d container", "Compose · %d containers")
				}
				return "docker run"
			}))
		}},
		{title: tr("Status"), col: listCol{width: 150}, cell: func(r ggui.Readable[dockerOwner]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(o dockerOwner) containerRow { return o.row }).WithEqual(nil), func(row containerRow) ggui.Widget {
				if row.Head {
					return projectStatusLabel(row.Members)
				}
				return containerStatusLabel(row.C)
			})
		}},
	}
	actions := func(r ggui.Readable[dockerOwner]) ggui.Widget {
		return ggui.View(ggui.Map(r, func(o dockerOwner) dockerOwner { return o }).WithEqual(nil), func(o dockerOwner) ggui.Widget {
			if o.row.Head {
				return widget.Row(projectQuickAction(m, o.row, o.busy), projectMenu(m, o.row)).Gap(2)
			}
			return widget.Row(containerQuickAction(m, o.row.C, o.busy), containerMenu(m, o.row.C)).Gap(2)
		})
	}
	open := func(o dockerOwner) {
		if o.row.Head {
			m.ShowScope(ScopeDocker)
			m.Query.Set(o.row.Project)
			return
		}
		m.ShowContainer(o.row.C.ID, 0)
	}
	table := ggui.View(ggui.Map(owners, func(o []dockerOwner) bool { return len(o) > 0 }), func(any bool) ggui.Widget {
		if !any {
			return widget.Column(hairline(), widget.Box(dimText(tr("The engine has started nothing yet.")).Size(13)).Pad(11, 0)).Stretch()
		}
		return flatTable(owners, func(o dockerOwner) string { return o.row.key() }, func(o dockerOwner) string {
			if o.row.Head {
				return o.row.Project
			}
			return o.row.C.Name()
		}, cols, actions, open)
	})
	// What else the engine keeps, which is no sandbox.
	also := ggui.Derived(func() [2]int {
		if !m.ContainersOpen.Get() {
			return [2]int{-1, -1}
		}
		n := [2]int{-1, -1}
		if l := m.DockerImages.Get(); l.Loaded && l.Err == "" {
			n[0] = len(l.Items)
		}
		if l := m.DockerNetworks.Get(); l.Loaded && l.Err == "" {
			n[1] = len(l.Items)
		}
		return n
	})
	foot := ggui.View(also, func(n [2]int) ggui.Widget {
		if n[0] < 0 && n[1] < 0 {
			return ggui.Empty()
		}
		cells := []ggui.Widget{dimText(tr("Also on this engine")).Size(13)}
		if n[0] >= 0 {
			cells = append(cells, quietLink(trn(n[0], "%d image", "%d images"), func() { m.GoImages(ImagesDocker) }))
		}
		if n[1] >= 0 {
			cells = append(cells, quietLink(trn(n[1], "%d network", "%d networks"), func() { m.Go(PageNetworks) }))
		}
		return widget.Box(lineRow(cells...)).Pad(6, 0, 0, 0)
	})
	return widget.Column(head, table, foot).Stretch()
}

// dockerCLISection is how docker in a terminal reaches the engine.
func dockerCLISection(m *Model) ggui.Widget {
	return widget.Column(
		sectionHead(tr("Use it from a terminal"), nil),
		partText(tr("docker on this machine reaches the engine through a context named gvx.")),
		bundledDockerBanner(m),
		linkPanel(m, m.DockerLink, func(v LinkView) []ggui.Widget {
			return dockerCommands(m, v, copyable(m, "docker run --rm -p 9000:80 nginx:alpine", tr("example")))
		}),
	).Stretch()
}

// dockerNotes are what is worth knowing of how the engine runs containers.
func dockerNotes(m *Model) ggui.Widget {
	parts := []ggui.Widget{sectionHead(tr("Good to know"), nil)}
	parts = append(parts,
		noteRow(tr("Host bind mounts"), tr("Host paths in docker run -v and Compose bind mounts mount directly into each container's sandbox — no shared-folder list is needed.")),
		noteRow(tr("Ports"), tr("Published ports default to 127.0.0.1 only. Opt in to local network (0.0.0.0) publishing in Settings → Docker.")),
		noteRow(tr("Architecture"), tr("The engine runs images for this CPU (linux/%s) natively.", goarch())),
		ggui.View(m.RungvFeatures, func(f rungv.Features) ggui.Widget {
			var text string
			switch {
			case f.Control && f.KeepBlobs:
				text = tr("Supports docker run, exec, cp, pause, top, update, stats (with BLOCK I/O), diff, export, commit, build (BuildKit and Compose), push, offline save, networks, and host Unix socket bind mounts (including /var/run/docker.sock).")
			case f.Control:
				text = tr("Works: docker run (-d, -i, -t, --rm), exec, cp, pause, top, update, stats, build (BuildKit and Compose), ps, logs, stop, start, rm, ports on 127.0.0.1, volumes, bind mounts, pull/images, networks between containers, and Compose with several services.")
			default:
				text = tr("Update rungvx to v0.20 or later for exec, cp, diff, export, commit, pause, top and update.")
			}
			return noteRow(tr("Capabilities"), text)
		}),
	)
	return widget.Column(parts...).Stretch()
}

// displayDockerHost shortens a unix:// host path under home with ~ for compact
// prose display, without altering the real DOCKER_HOST used in CLI commands.
func displayDockerHost(host string) string {
	if p, ok := strings.CutPrefix(host, "unix://"); ok {
		return "unix://" + tildePath(p)
	}
	return host
}

func bundledDockerBanner(m *Model) ggui.Widget {
	return ggui.View(m.BundledDocker, func(s BundledDockerState) ggui.Widget {
		if !s.Available || !s.Using {
			return ggui.Empty()
		}
		return widget.Column(hairline(), bundledDockerLine(m, s)).Stretch()
	})
}

// bundledDockerLine says where the docker the app brings is, and puts it
// on the PATH where it is not.
func bundledDockerLine(m *Model, s BundledDockerState) ggui.Widget {
	{
		bin := tildePath(s.BinDir)
		prof := tildePath(s.Profile)
		title := widget.Text(tr("Bundled Docker CLI (%s)", s.ToolsList())).Size(13).Weight(ggui.WeightMedium)
		if s.InPATH {
			return widget.Box(widget.Row(
				widget.Padding(glyph(lucide.CircleCheck, 16).Color(colorGreen), 1, 0, 0, 0),
				widget.Expanded(widget.Column(
					title,
					ui.Caption(tr("Available in terminals via %s.", bin)).Size(12),
				).Gap(3).Stretch()),
			).Gap(10).Align(widget.AlignStart)).Pad(10, 0)
		}
		return widget.Box(widget.Row(
			widget.Padding(glyph(lucide.Terminal, 16).Color(colorBlue), 1, 0, 0, 0),
			widget.Expanded(widget.Column(
				title,
				ui.Caption(tr("Add %s to %s to run docker from any new terminal.", bin, prof)).Size(12),
				widget.Padding(widget.Row(
					ui.Button(tr("Add to PATH"), m.AddBundledDockerToPATH).Outline().Size(ui.ButtonSmall).Disabled(s.Busy),
				), 4, 0, 0, 0),
			).Gap(3).Stretch()),
		).Gap(10).Align(widget.AlignStart)).Pad(10, 0)
	}
}

// dockerCommands are the commands that set the gvx context up by hand, with
// extra after the one that selects it.
func dockerCommands(m *Model, v LinkView, extra ...ggui.Widget) []ggui.Widget {
	verb := "create"
	if v.C.Exists {
		verb = "update"
	}
	var out []ggui.Widget
	if bd := ggui.Peek(m.BundledDocker); bd.Available && bd.Using && !bd.InPATH {
		out = append(out, copyable(m, dockercli.ManualPathCommand(), tr("PATH")))
	}
	out = append(out,
		copyable(m, "docker context "+verb+" gvx --docker host="+v.Want, "docker context "+verb),
		copyable(m, "docker context use gvx", "docker context use"),
	)
	out = append(out, extra...)
	return append(out, copyable(m, "docker context use "+v.Back, tr("switch back")))
}

// linkPanel tells whether a command-line tool on this machine reaches a
// recipe's engine, and offers the one action that would make it so; the
// commands that do the same by hand are folded away under it.
func linkPanel(m *Model, l *Link, commands func(LinkView) []ggui.Widget) ggui.Widget {
	type linkPanelState struct {
		v  LinkView
		bd BundledDockerState
	}
	combined := ggui.Combine(l.View, m.BundledDocker, func(v LinkView, bd BundledDockerState) linkPanelState {
		return linkPanelState{v: v, bd: bd}
	})
	status := ggui.View(combined, func(s linkPanelState) ggui.Widget {
		v := s.v
		mark, title, detail := linkWordsFor(l, v, s.bd)
		text := []ggui.Widget{widget.Text(title).Size(13).Weight(ggui.WeightMedium)}
		if detail != "" {
			text = append(text, ui.Caption(detail).Size(12))
		}
		if v.C.Env != "" && v.Status > ContextFailed {
			text = append(text, widget.Row(glyph(lucide.Info, 12).Color(colorAmber),
				widget.Expanded(ui.Caption(tr("%s is set in the environment the app started from. Where it is set, %s follows it, not this context.", v.C.Env, l.Tool)).Size(12)),
			).Gap(6).Align(widget.AlignStart))
		}
		if b := linkButton(m, l, v); b != nil {
			text = append(text, widget.Padding(widget.Row(b), 4, 0, 0, 0))
		}
		return widget.Row(
			widget.Padding(mark, 1, 0, 0, 0),
			widget.Expanded(widget.Column(text...).Gap(3).Stretch()),
			tip(iconButton(lucide.RefreshCw, tr("Check %s again", l.Tool), func() { m.CheckLink(l) }), tr("Check again")),
		).Gap(10).Align(widget.AlignStart)
	})
	cmds := ggui.View(combined, func(s linkPanelState) ggui.Widget {
		return widget.Padding(widget.Column(commands(s.v)...).Gap(8).Stretch(), 4, 0, 0, 0)
	})
	return widget.Column(
		hairline(),
		widget.Box(status).Pad(10, 0),
		hairline(),
		widget.Box(ui.Collapsible(m.LinkCommandsOpen, tr("Commands to type instead"), cmds)).Pad(6, 0, 0, 0),
	).Stretch()
}

// linkWordsFor returns a context's mark, its state in a few words, and what
// those leave to say.
func linkWordsFor(l *Link, v LinkView, bd BundledDockerState) (ggui.Widget, string, string) {
	mark := func(g *icons.Glyph, c color.Color) ggui.Widget { return glyph(g, 16).Color(c) }
	docker := l.Tool == "docker"
	switch v.Status {
	case ContextUnknown:
		return ui.Spinner().Size(14), tr("Checking %s…", l.Tool), ""
	case ContextNoCLI:
		if docker {
			return mark(lucide.CircleX, colorGray), tr("The docker command was not found."),
				tr("Install the Docker CLI alone (no local engine is needed), or name it in Settings → Docker.")
		}
		return mark(lucide.CircleX, colorGray), tr("The kubectl command was not found."), tr("Install kubectl, then check again.")
	case ContextPending:
		return mark(lucide.Clock, colorAmber), tr("The cluster has not written its kubeconfig yet."),
			tr("The kubeconfig appears at %s once the server is up.", recipes.Kubeconfig())
	case ContextFailed:
		return mark(lucide.TriangleExclamationPoint, colorAmber), tr("%s did not answer", l.Tool), v.C.Err
	case ContextMissing:
		if docker {
			return mark(lucide.CircleDashed, colorGray), tr("No %s context yet.", l.Name), tr("Create it to point docker at %s.", v.Want)
		}
		return mark(lucide.CircleDashed, colorGray), tr("No %s context yet.", l.Name),
			tr("kubectl adds it to %s; the file as it was is kept as %s.", tildePath(UserKubeconfig()), filepath.Base(KubeconfigBackup()))
	case ContextStale:
		if docker {
			return mark(lucide.TriangleExclamationPoint, colorAmber), tr("The %s context is out of date.", l.Name),
				tr("It points at %s; the engine is at %s.", v.C.Host, v.Want)
		}
		return mark(lucide.TriangleExclamationPoint, colorAmber), tr("The %s context is out of date.", l.Name),
			tr("It does not match the cluster's kubeconfig: the cluster was made anew, or its certificates changed.")
	case ContextElsewhere:
		if v.C.Current == "" {
			return mark(lucide.CircleDot, colorBlue), tr("The %s context exists; %s uses no context.", l.Name, l.Tool), ""
		}
		return mark(lucide.CircleDot, colorBlue), tr("The %s context exists; %s is using %s.", l.Name, l.Tool, v.C.Current), ""
	}
	if docker {
		if bd.Available && bd.Using && !bd.InPATH {
			return mark(lucide.Info, colorBlue), tr("docker uses the gvx context."),
				tr("Add %s to your PATH above to run docker from any terminal.", tildePath(bd.BinDir))
		}
		return mark(lucide.CircleCheck, colorGreen), tr("docker uses the gvx context."), tr("docker in a terminal reaches this engine.")
	}
	return mark(lucide.CircleCheck, colorGreen), tr("kubectl uses the gvx-k3s context."), tr("kubectl in a terminal reaches this cluster.")
}

// linkButton is the one action that fits a context's state, or nil.
func linkButton(m *Model, l *Link, v LinkView) *ui.ButtonWidget {
	var b *ui.ButtonWidget
	switch v.Status {
	case ContextNoCLI:
		if l.Tool != "docker" {
			return nil
		}
		b = ui.Button(tr("Open Settings"), func() { m.Go(PageSettings) }).Outline()
	case ContextMissing:
		b = ui.Button(tr("Create & use context"), func() { m.SetUpLink(l) })
	case ContextStale:
		b = ui.Button(tr("Update the context"), func() { m.UpdateLink(l) })
	case ContextElsewhere:
		b = ui.Button(tr("Use the %s context", l.Name), func() { m.UseLink(l) })
	case ContextInUse:
		label := tr("Switch back to %s", v.Back)
		if v.Back == "" {
			label = tr("Stop using %s", l.Name)
		}
		b = ui.Button(label, func() { m.SwitchLinkBack(l) }).Outline()
	default:
		return nil
	}
	return b.Size(ui.ButtonSmall).Disabled(v.C.Busy)
}

// ---- Kubernetes ---------------------------------------------------------

// kubernetesPage is the cluster: itself and its nodes, and what is in it,
// its workloads, the pods those make, its services and the rest, a view
// each. The page says which shows, as when each was a page, and the
// details of a pod that is opened come up in a sheet under the views.
func kubernetesPage(m *Model) ggui.Widget {
	views := []string{PageKubernetes, PageWorkloads, PagePods, PageServices, PageIngresses, PageKubeResources, PageHelm}
	view := ggui.Map(m.Page, func(p string) string {
		if slices.Contains(views, p) {
			return p
		}
		return PageKubernetes
	})
	tab := ggui.Bind(func() int { return slices.Index(views, view.Get()) }, func(i int) { m.Go(views[i]) })
	// A tab says how many it lists, once the cluster has said.
	counted := tabHead
	workloads := ggui.Derived(func() string {
		if l := m.Workloads.Get(); m.PodsOpen.Get() && l.Loaded && l.Err == "" && len(l.Items) > 0 {
			return itoa(len(l.Items))
		}
		return ""
	})
	pods := ggui.Derived(func() string {
		if l := m.Pods.Get(); m.PodsOpen.Get() && l.Loaded && l.Err == "" && len(l.Items) > 0 {
			return itoa(len(l.Items))
		}
		return ""
	})
	services := ggui.Derived(func() string {
		if l := m.Services.Get(); m.PodsOpen.Get() && l.Loaded && l.Err == "" && len(l.Items) > 0 {
			return itoa(len(l.Items))
		}
		return ""
	})
	ingresses := ggui.Derived(func() string {
		if l := m.Ingresses.Get(); m.PodsOpen.Get() && l.Loaded && l.Err == "" && len(l.Items) > 0 {
			return itoa(len(l.Items))
		}
		return ""
	})
	helmCount := ggui.Derived(func() string {
		if l := m.HelmReleases.Get(); m.PodsOpen.Get() && l.Loaded && l.Err == "" && len(l.Items) > 0 {
			return itoa(len(l.Items))
		}
		return ""
	})
	// What is in the cluster opens while it runs, as Go has it.
	tabs := ggui.View(m.PodsOpen, func(open bool) ggui.Widget {
		return ui.Tabs(tab,
			headTab(tr("Cluster"), nil),
			ui.Tab(tr("Workloads"), nil).Header(counted(tr("Workloads"), workloads)).Disabled(!open),
			ui.Tab(tr("Pods"), nil).Header(counted(tr("Pods"), pods)).Disabled(!open),
			ui.Tab(tr("Services"), nil).Header(counted(tr("Services"), services)).Disabled(!open),
			ui.Tab(tr("Ingresses"), nil).Header(counted(tr("Ingresses"), ingresses)).Disabled(!open),
			headTab(tr("Config & Storage"), nil).Disabled(!open),
			ui.Tab("Helm", nil).Header(counted("Helm", helmCount)).Disabled(!open),
		).Line().Name("Kubernetes")
	})
	refresh := tip(iconButton(lucide.RefreshCw, tr("Refresh"), func() {
		m.CheckKubeconfig()
		m.LoadPods()
		m.LoadPodLogs()
		m.CheckLink(m.KubeLink)
	}), tr("Refresh"))
	applyBtn := ui.Button(tr("Apply YAML…"), m.OpenApplyYAML).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.FilePlus, 14)).
		BindDisabled(ggui.Not(m.PodsOpen))
	resetBtn := ggui.View(ggui.Map(m.Rows, func(rows []Row) bool {
		_, ok := m.RecipeSandbox(rows, recipes.Kubernetes)
		return ok
	}), func(exists bool) ggui.Widget {
		if !exists {
			return ggui.Empty()
		}
		return tip(ui.Button(tr("Reset…"), m.AskResetCluster).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.RotateCcw, 14)), tr("Reset Kubernetes cluster"))
	})
	// Filter and contextual action bar below the tabs so the tab strip never crowds.
	toolbar := ggui.View(ggui.Combine(view, m.PodsOpen, func(p string, open bool) struct {
		page string
		open bool
	} {
		return struct {
			page string
			open bool
		}{p, open}
	}), func(s struct {
		page string
		open bool
	}) ggui.Widget {
		if !s.open {
			return ggui.Empty()
		}
		var row ggui.Widget
		switch s.page {
		case PageWorkloads:
			row = widget.Row(
				kubeNamespacePicker(m),
				quietSwitch(m.SystemPods, tr("System workloads")),
				widget.Spacer(),
				quietFilterWidth(m.WorkloadQuery, 200, tr("Filter"), tr("Filter by kind, name, namespace or image")),
			).Gap(14).Align(widget.AlignCenter)
		case PagePods:
			row = widget.Row(
				kubeNamespacePicker(m),
				quietSwitch(m.SystemPods, tr("System pods")),
				podsScope(m),
				widget.Spacer(),
				quietFilterWidth(m.PodQuery, 200, tr("Filter"), tr("Filter by name, namespace, node or status")),
			).Gap(14).Align(widget.AlignCenter)
		case PageServices:
			row = widget.Row(
				kubeNamespacePicker(m),
				quietSwitch(m.SystemPods, tr("System services")),
				widget.Spacer(),
				quietFilterWidth(m.ServiceQuery, 200, tr("Filter"), tr("Filter by name, namespace, type or selector")),
			).Gap(14).Align(widget.AlignCenter)
		case PageIngresses:
			row = widget.Row(
				kubeNamespacePicker(m),
				quietSwitch(m.SystemPods, tr("System")),
				widget.Spacer(),
				quietFilterWidth(m.IngressQuery, 200, tr("Filter"), tr("Filter ingresses")),
			).Gap(14).Align(widget.AlignCenter)
		case PageKubeResources:
			row = widget.Row(
				kubeResourceKindSwitcher(m),
				widget.Spacer(),
				kubeNamespacePicker(m),
				quietSwitch(m.SystemPods, tr("System")),
				quietFilterWidth(m.KubeResQuery, 180, tr("Filter"), tr("Filter resources")),
			).Gap(12).Align(widget.AlignCenter)
		case PageHelm:
			row = widget.Row(
				kubeNamespacePicker(m),
				quietSwitch(m.SystemPods, tr("System")),
				quietFilterWidth(m.HelmQuery, 200, tr("Filter"), tr("Filter Helm releases")),
				widget.Spacer(),
				ui.Button(tr("Install chart…"), m.OpenHelmInstall).Size(ui.ButtonSmall).Icon(glyph(lucide.Plus, 14)),
			).Gap(12).Align(widget.AlignCenter)
		default:
			return ggui.Empty()
		}
		return widget.Box(row).Pad(12, pageSide, 0, pageSide)
	})
	newClusterBtn := ui.Button(tr("New cluster"), m.OpenNewCluster).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Plus, 14))
	page := widget.Column(
		pageTitleBar("Kubernetes", nil, kubeClusterPicker(m), newClusterBtn, resetBtn, applyBtn, refresh),
		tabBar(tabs),
		toolbar,
		widget.Expanded(entering(view, func(p string) ggui.Widget {
			switch p {
			case PageWorkloads:
				return flatPage(kubeViewBody(m, KubeWorkloads, workloadsView))
			case PagePods:
				return flatPage(kubeViewBody(m, KubePods, podsView))
			case PageServices:
				return flatPage(kubeViewBody(m, KubeServices, servicesView))
			case PageIngresses:
				return flatPage(kubeViewBody(m, KubeIngresses, ingressesView))
			case PageKubeResources:
				return flatPage(kubeViewBody(m, KubeResources, kubeResourcesView))
			case PageHelm:
				return flatPage(kubeViewBody(m, KubeHelm, helmView))
			}
			return flatPage(clusterView(m))
		})),
	).Stretch()
	// The details of the pod that is opened rise over the page's end.
	return sheetOverlay(page, podDetail(m), ggui.Derived(m.podOpen), m.SheetSize, m.SheetSize.Set)
}

// clusterView is the Cluster tab: the cluster's state and actions, its
// nodes, and how kubectl reaches it.
func clusterView(m *Model) ggui.Widget {
	row := recipeRow(m, recipes.Kubernetes)
	ggui.Effect(func() ggui.Cleanup {
		st := row.Get().State
		if !st.Status.Active() || st.Paused {
			return nil
		}
		stop := make(chan struct{})
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					m.post(m.CheckKubeconfig)
				}
			}
		}()
		return func() { close(stop) }
	})
	cluster := func() ggui.Widget {
		version := ggui.Map(row, func(r Row) string {
			if r.Spec.Image == "" {
				return recipes.K3sTagOf(m.K3sImage())
			}
			return recipes.K3sTagOf(r.Spec.Image)
		})
		apiAddr := ggui.Map(row, func(r Row) string {
			return "127.0.0.1:" + itoa(recipes.ClusterAPIPort(r.Spec))
		})
		nodePorts := ggui.Map(row, func(r Row) string {
			if rs := recipes.NodePortRanges(r.Spec); len(rs) > 0 {
				return strings.Join(rs, ", ")
			}
			return "—"
		})
		// Where the node's ports 80 and 443 are on this computer, and what
		// answers there.
		type webFact struct{ ports, who string }
		web := ggui.Map(row, func(r Row) webFact {
			h, s := recipes.WebPorts(r.Spec)
			lb, traefik := recipes.ServiceLBOf(r.Spec), recipes.TraefikOf(r.Spec)
			if r.Spec.ID == "" {
				// No cluster yet: as a new one is made.
				h, s = m.WebPorts()
				lb, traefik = m.ServiceLB(), m.Traefik()
			}
			if h == 0 && s == 0 || !lb && !traefik {
				return webFact{}
			}
			f := webFact{ports: "127.0.0.1:" + itoa(h) + " · :" + itoa(s), who: tr("the load balancer")}
			if traefik {
				f.who = tr("Traefik and the load balancer")
			}
			return f
		})
		volName := ggui.Map(row, func(r Row) string {
			for _, mt := range r.Spec.Mounts {
				if mt.Type == sandbox.MountVolume && mt.Target == "/var/lib/rancher" {
					return mt.Source
				}
			}
			return "k3s"
		})
		return widget.Column(
			recipeHead(m, recipes.Kubernetes, row, tr("k3s cluster")),
			partText(tr("Unmodified k3s nodes with their kubelet, containerd and flannel, each in an unprivileged sandbox of its own. Starting takes up to two minutes.")),
			factRow(tr("Version"), ui.MonoOf(version).Size(12).NoWrap().Ellipsis(), ""),
			factRow(tr("API server"), ui.MonoOf(apiAddr).Size(12).NoWrap().Ellipsis(), ""),
			factRow("NodePorts", ui.MonoOf(nodePorts).Size(12).NoWrap().Ellipsis(), tr("on this computer")),
			ggui.View(web, func(w webFact) ggui.Widget {
				if w.ports == "" {
					return factRow("HTTP · HTTPS", dimText("—").Size(13), tr("the load balancer and Traefik are off"))
				}
				return factRow("HTTP · HTTPS", ui.Mono(w.ports).Size(12).NoWrap().Ellipsis(), w.who)
			}),
			factRow(tr("State"), ui.MonoOf(volName).Size(12).NoWrap().Ellipsis(), tr("volume")),
			podsFact(m),
			hairline(),
		).Stretch()
	}
	return widget.Column(
		clusterProblemsCard(m),
		forwardsCard(m),
		twoColumns(
			func() []ggui.Widget { return []ggui.Widget{cluster(), nodesSection(m)} },
			func() []ggui.Widget { return []ggui.Widget{kubectlSection(m), kubeNotes()} },
		),
	).Stretch()
}

// kubectlSection is how kubectl in a terminal reaches the cluster.
func kubectlSection(m *Model) ggui.Widget {
	cfg := recipes.Kubeconfig()
	kubeconfig := ggui.View(m.KubeconfigReady, func(ok bool) ggui.Widget {
		if !ok {
			return widget.Row(glyph(lucide.Clock, 16).Color(colorAmber),
				widget.Expanded(widget.Text(tr("The kubeconfig appears at %s once the server is up.", cfg)).Size(13).Color(colorGray))).Gap(10).Align(widget.AlignCenter)
		}
		return widget.Row(glyph(lucide.CircleCheck, 16).Color(colorGreen),
			widget.Expanded(widget.Text(tr("kubeconfig written to %s", cfg)).Size(13).NoWrap().Ellipsis()),
			smallButton(tr("Reveal"), func() { m.Open(cfg) })).Gap(10).Align(widget.AlignCenter)
	})
	return widget.Column(
		sectionHead(tr("Use it with kubectl"), nil),
		partText(tr("kubectl on this machine reaches the cluster through a context named gvx-k3s.")),
		hairline(),
		widget.Box(kubeconfig).Pad(10, 0),
		linkPanel(m, m.KubeLink, func(LinkView) []ggui.Widget {
			return []ggui.Widget{
				copyable(m, "export KUBECONFIG="+cfg, "KUBECONFIG"),
				copyable(m, "kubectl get nodes", "kubectl get nodes"),
				copyable(m, "kubectl create deployment web --image=nginx:alpine", tr("example deployment")),
				copyable(m, "kubectl expose deployment web --type=NodePort --port=80 --overrides='{\"spec\":{\"ports\":[{\"port\":80,\"nodePort\":30000}]}}'", tr("example service")),
				ui.Caption(tr("Then open http://127.0.0.1:30000.")),
			}
		}),
	).Stretch()
}

// kubeNotes are what is worth knowing of a cluster in a user-space kernel.
func kubeNotes() ggui.Widget {
	return widget.Column(
		sectionHead(tr("Good to know"), nil),
		noteRow("iptables", tr("The node uses iptables-legacy (IPTABLES_MODE=legacy); nftables, IPVS and eBPF are not available, so kube-proxy runs in iptables mode.")),
		noteRow("CNI", tr("flannel and Calico (VXLAN) work, with NetworkPolicy. Cilium needs eBPF and does not run.")),
		noteRow("NodePorts", tr("Only the published range 30000–30019 reaches the host. Widen it in the sandbox settings.")),
		noteRow(tr("Load balancers"), tr("With the service load balancer on (Settings → Kubernetes), a LoadBalancer service's ports 80 and 443 reach 127.0.0.1:8080 and :8443. Off, such a service stays pending; use a NodePort instead.")),
		noteRow(tr("Images built here"), tr("Load them directly into the cluster's nodes (Images → Load into cluster) with a tag other than latest. For docker push, buildx --push, Tilt/Skaffold, or :latest tags, push to the built-in local registry (%s / %s), which starts automatically with Docker or Kubernetes.", recipes.RegistryLocal(), recipes.RegistryHost())),
		noteRow(tr("Memory limits"), tr("Pod memory limits are enforced by polling, so a short burst can pass them.")),
	).Stretch()
}

// ---- Settings -----------------------------------------------------------
