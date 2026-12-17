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
	uitheme "github.com/ironpark/ggui/ui/theme"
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
			actions = append(actions, ui.Button(tr("Set up and start"), func(u ggui.UI) { m.CreateFromRecipe(u, key) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Play, 13)))
		case r.State.Status.Active() && r.State.Paused:
			state = statusLabel(r.State)
			actions = append(actions,
				smallButton(tr("Logs"), func(u ggui.UI) { m.ShowSandbox(u, r.Spec.ID, 0) }),
				ui.Button(tr("Resume"), func(u ggui.UI) { m.ResumeSandbox(u, r.Spec.ID) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Play, 13)),
				smallButton(tr("Stop"), func(u ggui.UI) { m.StopSandbox(u, r.Spec.ID) }).Disabled(r.State.Status == sandbox.Stopping),
			)
		case r.State.Status.Active():
			state = statusLabel(r.State)
			actions = append(actions, smallButton(tr("Logs"), func(u ggui.UI) { m.ShowSandbox(u, r.Spec.ID, 0) }))
			if r.State.Control && r.State.Status != sandbox.Stopping {
				actions = append(actions, smallButton(tr("Pause"), func(u ggui.UI) { m.PauseSandbox(u, r.Spec.ID) }))
			}
			actions = append(actions, smallButton(tr("Stop"), func(u ggui.UI) { m.StopSandbox(u, r.Spec.ID) }).Disabled(r.State.Status == sandbox.Stopping))
		default:
			state = statusLabel(r.State)
			actions = append(actions,
				smallButton(tr("Settings"), func(u ggui.UI) { m.EditSandbox(u, r.Spec.ID) }),
				ui.Button(tr("Start"), func(u ggui.UI) { m.StartSandbox(u, r.Spec.ID) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Play, 13)),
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
		return tip(iconButton(lucide.RefreshCw, tr("Refresh containers"), func(u ggui.UI) {
			m.LoadDocker(u)
			m.LoadDockerImages(u)
			m.LoadDockerNetworks(u)
			m.CheckLink(m.DockerLink)
		}), tr("Refresh"))
	}
	type heroState struct {
		engine   Engine
		status   SandboxEngineStatus
		proxyErr string
	}
	hs := ggui.Derived(func(r ggui.Read) heroState {
		return heroState{engine: r.Get(m.Engine), status: r.Get(m.SandboxEngineStatus), proxyErr: r.Get(m.DockerProxyErr)}
	})
	head := ggui.View(hs, func(s heroState) ggui.Widget {
		state := stateLabel(colorGreen, tr("Running"), false, "")
		var actions []ggui.Widget
		switch {
		case s.engine.Checked && !s.engine.Ready():
			state = stateLabel(colorRed, tr("Engine unavailable"), false, s.engine.Err)
			actions = append(actions, smallButton(tr("Retry"), func(u ggui.UI) { m.DetectEngine(u, nil) }))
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
	known := ggui.Derived(func(r ggui.Read) facts {
		return facts{r.Get(m.ContainersOpen), r.Get(m.DockerVersion), r.Get(m.DockerEndpoint)}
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
	owners := ggui.Derived(func(rd ggui.Read) []dockerOwner {
		if !rd.Get(m.ContainersOpen) {
			return nil
		}
		busy := rd.Get(m.BusyOps)
		var out []dockerOwner
		for _, r := range containerRows(rd.Get(m.DockerContainers).Items, "", nil) {
			switch {
			case r.Head:
				out = append(out, dockerOwner{r, busy["proj:"+r.Project]})
			case r.C.Project() == "":
				out = append(out, dockerOwner{r, busy["ctr:"+r.C.ID]})
			}
		}
		return out
	}).WithEqual(nil)
	count := widget.TextOf(ggui.Derived(func(r ggui.Read) string {
		if !r.Get(m.ContainersOpen) {
			return r.Get(m.ContainersAccess).Reason()
		}
		l := r.Get(m.DockerContainers)
		switch {
		case l.Err != "":
			return l.Err
		case !l.Loaded:
			return ""
		}
		return tr("%d of %d running", r.Get(m.RunningContainers), len(l.Items))
	})).Size(12).Color(colorDim).NoWrap()
	head := sectionHead(tr("Containers"), count,
		smallButton(tr("Pull image"), func(u ggui.UI) { m.OpenDockerPull(u, "") }).BindDisabled(ggui.Not(m.ContainersOpen)),
		quietLink(tr("Open in Sandboxes"), func(u ggui.UI) { m.ShowScope(u, ScopeDocker) }),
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
	open := func(u ggui.UI, o dockerOwner) {
		if o.row.Head {
			m.ShowScope(u, ScopeDocker)
			u.Set(m.Query, o.row.Project)
			return
		}
		m.ShowContainer(u, o.row.C.ID, 0)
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
	also := ggui.Derived(func(r ggui.Read) [2]int {
		if !r.Get(m.ContainersOpen) {
			return [2]int{-1, -1}
		}
		n := [2]int{-1, -1}
		if l := r.Get(m.DockerImages); l.Loaded && l.Err == "" {
			n[0] = len(l.Items)
		}
		if l := r.Get(m.DockerNetworks); l.Loaded && l.Err == "" {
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
			cells = append(cells, quietLink(trn(n[0], "%d image", "%d images"), func(u ggui.UI) { m.GoImages(u, ImagesDocker) }))
		}
		if n[1] >= 0 {
			cells = append(cells, quietLink(trn(n[1], "%d network", "%d networks"), func(u ggui.UI) { m.Go(u, PageNetworks) }))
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
	return ggui.View(m.RungvFeatures, func(f rungv.Features) ggui.Widget {
		var can string
		old := false
		switch {
		case f.Control && f.KeepBlobs:
			can = tr("Supports docker run, exec, cp, pause, top, update, stats (with BLOCK I/O), diff, export, commit, build (BuildKit and Compose), push, offline save, networks, and host Unix socket bind mounts (including /var/run/docker.sock).")
		case f.Control:
			can = tr("Works: docker run (-d, -i, -t, --rm), exec, cp, pause, top, update, stats, build (BuildKit and Compose), ps, logs, stop, start, rm, ports on 127.0.0.1, volumes, bind mounts, pull/images, networks between containers, and Compose with several services.")
		default:
			// Something to do, which is not folded away.
			can, old = tr("Update rungvx to v0.20 or later for exec, cp, diff, export, commit, pause, top and update."), true
		}
		return notesSection(m.NotesOpen,
			note{title: tr("Capabilities"), text: can, full: old},
			note{title: tr("Host bind mounts"), text: tr("Host paths in docker run -v and Compose bind mounts mount directly into each container's sandbox — no shared-folder list is needed.")},
			note{title: tr("Ports"), text: tr("Published ports default to 127.0.0.1 only. Opt in to local network (0.0.0.0) publishing in Settings → Docker.")},
			note{title: tr("Architecture"), text: tr("The engine runs images for this CPU (linux/%s) natively.", goarch())},
		)
	})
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
	if bd := snapshot(m.BundledDocker); bd.Available && bd.Using && !bd.InPATH {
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
			tip(iconButton(lucide.RefreshCw, tr("Check %s again", l.Tool), func(ggui.UI) { m.CheckLink(l) }), tr("Check again")),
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
		b = ui.Button(tr("Open Settings"), func(u ggui.UI) { m.GoSettings(u, SettingsDocker) }).Outline()
	case ContextMissing:
		b = ui.Button(tr("Create & use context"), func(u ggui.UI) { m.SetUpLink(u, l) })
	case ContextStale:
		b = ui.Button(tr("Update the context"), func(u ggui.UI) { m.UpdateLink(u, l) })
	case ContextElsewhere:
		b = ui.Button(tr("Use the %s context", l.Name), func(u ggui.UI) { m.UseLink(u, l) })
	case ContextInUse:
		label := tr("Switch back to %s", v.Back)
		if v.Back == "" {
			label = tr("Stop using %s", l.Name)
		}
		b = ui.Button(label, func(u ggui.UI) { m.SwitchLinkBack(u, l) }).Outline()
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
	tab := ggui.Bind(func(r ggui.Read) int { return slices.Index(views, r.Get(view)) }, func(u ggui.UI, i int) { m.Go(u, views[i]) })
	// A tab says how many it lists, once the cluster has said: what its
	// view shows with the System switch as it is, so that a tab with a
	// count never opens on an empty list.
	counted := tabHead
	count := func(n func(system bool) (int, bool)) ggui.Readable[string] {
		return ggui.Derived(func(r ggui.Read) string {
			if !r.Get(m.PodsOpen) {
				return ""
			}
			if c, ok := n(r.Get(m.SystemPods)); ok && c > 0 {
				return itoa(c)
			}
			return ""
		})
	}
	workloads := count(func(sys bool) (int, bool) {
		l := snapshot(m.Workloads)
		return len(userWorkloads(l.Items, sys)), l.Loaded && l.Err == ""
	})
	pods := count(func(sys bool) (int, bool) {
		l := snapshot(m.Pods)
		return len(userPods(l.Items, sys)), l.Loaded && l.Err == ""
	})
	services := count(func(sys bool) (int, bool) {
		l := snapshot(m.Services)
		return len(userServices(l.Items, sys)), l.Loaded && l.Err == ""
	})
	ingresses := count(func(sys bool) (int, bool) {
		l := snapshot(m.Ingresses)
		n := 0
		for _, ing := range l.Items {
			if sys || !systemNamespace(ing.Namespace()) {
				n++
			}
		}
		return n, l.Loaded && l.Err == ""
	})
	helmCount := count(func(sys bool) (int, bool) {
		l := snapshot(m.HelmReleases)
		n := 0
		for _, r := range l.Items {
			if sys || !systemNamespace(r.Namespace) {
				n++
			}
		}
		return n, l.Loaded && l.Err == ""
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
	refresh := tip(iconButton(lucide.RefreshCw, tr("Refresh"), func(u ggui.UI) {
		m.CheckKubeconfig(u)
		m.LoadPods(u)
		m.LoadPodLogs(u)
		m.CheckLink(m.KubeLink)
	}), tr("Refresh"))
	applyBtn := ui.Button(tr("Apply YAML…"), m.OpenApplyYAML).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.FilePlus, 14)).
		BindDisabled(ggui.Not(m.PodsOpen))
	// What is done to the cluster as a whole, in one menu: another
	// version, a restart, a clean start and its deletion.
	clusterMenu := ggui.View(ggui.Map(activeClusterRowOf(m), func(r Row) string {
		if r.Spec.ID == "" {
			return ""
		}
		return recipes.ClusterNameOf(r.Spec)
	}), func(name string) ggui.Widget {
		if name == "" {
			return ggui.Empty()
		}
		menu := ui.MenuWith(widget.Row(
			glyph(lucide.ShipWheel, 14),
			widget.Text(tr("Cluster")).Size(13).NoWrap(),
			glyph(lucide.ChevronDown, 13),
		).Gap(6).Align(widget.AlignCenter),
			ui.MenuLabel(name),
			ui.MenuItem(tr("Change Kubernetes version…"), m.OpenClusterVersion),
			ui.MenuItem(tr("Restart cluster"), m.AskRestartCluster),
			ui.MenuSeparator(),
			ui.MenuItem(tr("Reset cluster…"), m.AskResetCluster),
			ui.MenuItem(tr("Delete cluster…"), m.AskDeleteCluster).Destructive(),
		).Name(tr("Cluster actions"))
		menu.Popup().Align(widget.PopupEnd)
		return restyled(func(t *uitheme.Theme) *uitheme.Theme { return ui.ButtonDefault.Restyle(t, ui.ButtonSmall.Base) }, menu)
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
		// Every view narrows its list the same way, in the same places:
		// the namespace and the System switch at the start, the filter and
		// what the view makes at the end.
		system := quietSwitch(m.SystemPods, tr("Show system"))
		filter := func(query ggui.Binding[string], name string) ggui.Widget {
			return quietFilterWidth(query, 200, tr("Filter"), name)
		}
		var cells []ggui.Widget
		switch s.page {
		case PageWorkloads:
			cells = []ggui.Widget{kubeNamespacePicker(m), system, widget.Spacer(),
				filter(m.WorkloadQuery, tr("Filter by kind, name, namespace or image"))}
		case PagePods:
			cells = []ggui.Widget{kubeNamespacePicker(m), system, podsScope(m), widget.Spacer(),
				filter(m.PodQuery, tr("Filter by name, namespace, node or status"))}
		case PageServices:
			cells = []ggui.Widget{kubeNamespacePicker(m), system, widget.Spacer(),
				filter(m.ServiceQuery, tr("Filter by name, namespace, type or selector"))}
		case PageIngresses:
			cells = []ggui.Widget{kubeNamespacePicker(m), system, widget.Spacer(),
				filter(m.IngressQuery, tr("Filter ingresses"))}
		case PageKubeResources:
			cells = []ggui.Widget{kubeResourceKindSwitcher(m), kubeNamespacePicker(m), system, widget.Spacer(),
				filter(m.KubeResQuery, tr("Filter resources"))}
		case PageHelm:
			cells = []ggui.Widget{kubeNamespacePicker(m), system, widget.Spacer(),
				filter(m.HelmQuery, tr("Filter Helm releases")),
				ui.Button(tr("Install chart…"), m.OpenHelmInstall).Size(ui.ButtonSmall).Leading(glyph(lucide.Plus, 14))}
		default:
			return ggui.Empty()
		}
		row := widget.Row(cells...).Gap(14).Align(widget.AlignCenter)
		return widget.Box(row).Pad(12, pageSide, 0, pageSide)
	})
	newClusterBtn := ui.Button(tr("New cluster"), m.OpenNewCluster).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.Plus, 14))
	page := widget.Column(
		pageTitleBar("Kubernetes", nil, kubeClusterPicker(m), applyBtn, newClusterBtn, clusterMenu, refresh),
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
	// The details of the pod or the release that is opened rise over the
	// page's end: each on its own view, so never both.
	helm := ggui.Derived(m.helmOpen)
	sheet := ggui.View(helm, func(release bool) ggui.Widget {
		if release {
			return helmDetail(m)
		}
		return podDetail(m)
	})
	return sheetOverlay(m, page, sheet, ggui.Derived(func(r ggui.Read) bool { return m.podOpen(r) || r.Get(helm) }))
}

// clusterView is the Cluster tab: the cluster's state and actions, its
// nodes, and how kubectl reaches it.
func clusterView(m *Model) ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		row := activeClusterRowOf(m)
		b.Effect(func(r ggui.Read) ggui.Cleanup {
			st := r.Get(row).State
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
			// The step up from a cluster made with an older release than new
			// ones are: Kubernetes takes one minor version at a time.
			upgrade := ggui.Derived(func(rd ggui.Read) ClusterUpgrade {
				r := rd.Get(row)
				version := rd.Get(m.Engine).Version.Version
				if r.Spec.ID == "" || r.Spec.Image == "" {
					return ClusterUpgrade{}
				}
				return clusterUpgradeOf(r.Spec.Image, m.recipeK3sImage(rd), rd.Get(m.K3sVersions), recipes.OldRungvxForK3s(version))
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
			// Where the node's ports 80 and 443 are on this computer and what
			// answers there, or what keeps them from it and the way past that.
			type webFact struct {
				ports, note string
				action      string // what makes them reach this computer, "" when they do
				traefik     bool   // the action turns Traefik on
			}
			web := ggui.Map(row, func(r Row) webFact {
				h, s := recipes.WebPorts(r.Spec)
				lb, traefik := recipes.ServiceLBOf(r.Spec), recipes.TraefikOf(r.Spec)
				made := r.Spec.ID != ""
				if !made {
					// No cluster yet: as a new one is made.
					h, s = m.WebPorts()
					lb, traefik = compute(func(r ggui.Read) bool { return m.ServiceLB(r) }), compute(func(r ggui.Read) bool { return m.Traefik(r) })
				}
				who := tr("the load balancer")
				if traefik {
					who = tr("Traefik and the load balancer")
				}
				switch {
				case !lb && !traefik:
					f := webFact{note: tr("the load balancer and Traefik are off")}
					if made {
						f.action, f.traefik = tr("Turn on"), true
					}
					return f
				case h == 0 && s == 0:
					// They run in the cluster, and nothing leads to them.
					return webFact{note: tr("%s run, but the node's ports 80 and 443 are not published", who), action: tr("Publish ports")}
				}
				var at []string
				if h > 0 {
					at = append(at, "127.0.0.1:"+itoa(h))
				}
				if s > 0 {
					at = append(at, ":"+itoa(s))
				}
				return webFact{ports: strings.Join(at, " · "), note: who}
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
				// The version, and the way to another: an upgrade is a tap
				// from where the version is read.
				ggui.View(ggui.Map(row, func(r Row) bool { return r.Spec.ID != "" }), func(made bool) ggui.Widget {
					if !made {
						return factRow(tr("Version"), ui.MonoOf(version).Size(12).NoWrap().Ellipsis(), "")
					}
					return widget.Column(hairline(), widget.Box(widget.Row(
						widget.Box(dimText(tr("Version")).Size(13)).Width(132),
						widget.Expanded(ui.MonoOf(version).Size(12).NoWrap().Ellipsis()),
						ui.Button(tr("Change…"), m.OpenClusterVersion).Outline().Size(ui.ButtonExtraSmall).Name(tr("Change Kubernetes version")),
					).Gap(12).Align(widget.AlignCenter)).Height(35)).Stretch()
				}),
				ggui.View(upgrade, func(u ClusterUpgrade) ggui.Widget {
					if u.Next == "" {
						return ggui.Empty()
					}
					text := tr("A newer Kubernetes is ready: %s.", recipes.K3sTagOf(u.To))
					if u.Next != u.To {
						text = tr("A newer Kubernetes is ready: %s. An upgrade goes one minor version at a time: the next step is %s.", recipes.K3sTagOf(u.To), recipes.K3sTagOf(u.Next))
					}
					return widget.Box(widget.Row(
						widget.EmptyBox().Width(132),
						widget.Expanded(ui.Caption(text).Size(12)),
						ui.Button(tr("Upgrade to %s", recipes.K3sTagOf(u.Next)), func(uc ggui.UI) { m.UpgradeCluster(uc, u.Next) }).Outline().Size(ui.ButtonExtraSmall),
					).Gap(12).Align(widget.AlignCenter)).Pad(0, 0, 8, 0)
				}),
				factRow(tr("API server"), ui.MonoOf(apiAddr).Size(12).NoWrap().Ellipsis(), ""),
				factRow("NodePorts", ui.MonoOf(nodePorts).Size(12).NoWrap().Ellipsis(), tr("on this computer")),
				ggui.View(web, func(w webFact) ggui.Widget {
					if w.ports != "" {
						return factRow("HTTP · HTTPS", ui.Mono(w.ports).Size(12).NoWrap().Ellipsis(), w.note)
					}
					cells := []ggui.Widget{
						widget.Box(dimText("HTTP · HTTPS").Size(13)).Width(132),
						dimText("—").Size(13),
						widget.Expanded(ui.OverflowTooltip(widget.Text(w.note).Size(13).Color(colorGray).NoWrap().Ellipsis())),
					}
					if w.action != "" {
						cells = append(cells, ui.Button(w.action, func(u ggui.UI) { m.ReachWeb(u, w.traefik) }).Outline().Size(ui.ButtonExtraSmall))
					}
					return widget.Column(hairline(), widget.Box(widget.Row(cells...).Gap(12).Align(widget.AlignCenter)).Height(35)).Stretch()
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
				func() []ggui.Widget { return []ggui.Widget{kubectlSection(m), kubeNotes(m)} },
			),
		).Stretch()
	})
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
			smallButton(tr("Reveal"), func(u ggui.UI) { m.Open(u, cfg) })).Gap(10).Align(widget.AlignCenter)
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
func kubeNotes(m *Model) ggui.Widget {
	return notesSection(m.NotesOpen,
		note{title: "iptables", text: tr("The node uses iptables-legacy (IPTABLES_MODE=legacy); nftables, IPVS and eBPF are not available, so kube-proxy runs in iptables mode.")},
		note{title: "CNI", text: tr("flannel and Calico (VXLAN) work, with NetworkPolicy. Cilium needs eBPF and does not run.")},
		note{title: "NodePorts", text: tr("Only the published range 30000–30019 reaches the host. Widen it in the sandbox settings.")},
		note{title: tr("Load balancers"), text: tr("A LoadBalancer service's ports 80 and 443 reach this computer on the cluster's HTTP · HTTPS ports, shown with the cluster. With the load balancer off, such a service stays pending: use a NodePort instead.")},
		note{title: tr("Images built here"), text: tr("Load them directly into the cluster's nodes (Images → Load into cluster) with a tag other than latest. For docker push, buildx --push, Tilt/Skaffold, or :latest tags, push to the built-in local registry (%s / %s), which starts automatically with Docker or Kubernetes.", recipes.RegistryLocal(), recipes.RegistryHost())},
		note{title: tr("Memory limits"), text: tr("Pod memory limits are enforced by polling, so a short burst can pass them.")},
	)
}

// ---- Settings -----------------------------------------------------------
