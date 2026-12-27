package ui

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/platform"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// hasProgramPrefix reports whether line starts with rungv or rungvx followed by sep.
func hasProgramPrefix(line, sep string) bool {
	_, ok := rungv.CutProgram(line, sep)
	return ok
}

func portsSummary(r Row) string {
	if len(r.State.Ports) > 0 && r.State.Status.Active() {
		var parts []string
		for i, p := range r.State.Ports {
			if i == 3 {
				parts = append(parts, fmt.Sprintf("+%d", len(r.State.Ports)-3))
				break
			}
			guest := strconv.Itoa(p.Guest)
			if p.GuestSocket != "" {
				guest = shortHost(p.GuestSocket)
			}
			parts = append(parts, shortHost(p.Host)+"→"+guest)
		}
		return strings.Join(parts, ", ")
	}
	if len(r.Spec.Ports) == 0 {
		return "—"
	}
	return strings.Join(r.Spec.Ports, ", ")
}

func shortHost(h string) string {
	if strings.HasPrefix(h, "/") || strings.Contains(h, `\`) {
		return "unix:" + h[strings.LastIndexAny(h, `/\`)+1:]
	}
	return strings.TrimPrefix(h, "127.0.0.1:")
}

// sandboxPauseAction returns "pause", "resume", or "" for a sandbox's state.
func sandboxPauseAction(st sandbox.State) string {
	if !st.Status.Active() || st.Status == sandbox.Stopping {
		return ""
	}
	if st.Paused {
		return "resume"
	}
	if st.Control {
		return "pause"
	}
	return ""
}

func rowMenu(m *Model, r Row) ggui.Widget {
	id := r.Spec.ID
	entries := []ui.MenuEntry{
		ui.MenuItem(tr("Logs"), func(u ggui.UI) { m.ShowSandbox(u, id, 0) }),
		ui.MenuItem(tr("Edit…"), func(u ggui.UI) { m.EditSandbox(u, id) }),
		ui.MenuItem(tr("Duplicate…"), func(u ggui.UI) { m.Duplicate(u, id) }),
		ui.MenuItem(tr("Copy command line"), func(u ggui.UI) { m.Copy(u, r.Spec.CommandLine(m.previewPaths()), tr("rungvx command line")) }),
	}
	switch sandboxPauseAction(r.State) {
	case "pause":
		entries = append(entries, ui.MenuItem(tr("Pause"), func(u ggui.UI) { m.PauseSandbox(u, id) }))
	case "resume":
		entries = append(entries, ui.MenuItem(tr("Resume"), func(u ggui.UI) { m.ResumeSandbox(u, id) }))
	}
	if r.State.Status == sandbox.Running && !r.State.Paused {
		entries = append(entries, ui.MenuItem(tr("Restart"), func(ggui.UI) { m.RestartSandbox(id) }))
	}
	if r.State.Status.Active() && r.State.Control {
		entries = append(entries, ui.Submenu(tr("Sentry log level"),
			ui.MenuItem(tr("Warning"), func(u ggui.UI) { m.SetSandboxLogLevel(u, id, "warning") }),
			ui.MenuItem(tr("Info"), func(u ggui.UI) { m.SetSandboxLogLevel(u, id, "info") }),
			ui.MenuItem(tr("Debug"), func(u ggui.UI) { m.SetSandboxLogLevel(u, id, "debug") }),
		))
	}
	entries = append(entries, ui.MenuSeparator(), ui.MenuItem(tr("Delete…"), func(u ggui.UI) { m.AskDelete(u, id) }).Destructive())
	return moreMenu(tr("More actions for %s", r.Spec.Name), entries...)
}

// ---- Detail -------------------------------------------------------------

// sandboxDetail is the chosen sandbox in the sheet: its state and
// actions, and tabs with its logs, how to reach it and what it is made of.
func sandboxDetail(m *Model) ggui.Widget {
	current := ggui.Combine(m.Rows, m.Selected, func(rows []Row, id string) Row {
		for _, r := range rows {
			if r.Spec.ID == id {
				return r
			}
		}
		return Row{}
	})
	return entering(m.Selected, func(string) ggui.Widget {
		header := ggui.View(current, func(r Row) ggui.Widget {
			if r.Spec.ID == "" {
				return ggui.Empty()
			}
			return detailHeader(m, r)
		})
		tabs := ui.Tabs(m.Detail,
			headTab(tr("Logs"), logsView(m, current)),
			headTab(tr("Connect"), sheetScroll(ggui.View(current, func(r Row) ggui.Widget { return connectView(m, r) }))),
			headTab(tr("Configuration"), sheetScroll(ggui.View(ggui.Map(current, func(r Row) sandbox.Spec { return r.Spec }).WithEqual(sandbox.Spec.Equal), func(s sandbox.Spec) ggui.Widget { return configView(m, s) }))),
			headTab(tr("Snapshots"), sheetScroll(ggui.View(current, func(r Row) ggui.Widget { return sandboxSnapshots(m, r) }))),
			headTab(tr("Terminal"), sandboxTerminal(m)),
			// Last, so that the tabs before it keep their places.
			headTab(tr("Network"), sheetScroll(ggui.View(current, func(r Row) ggui.Widget { return networkView(m, r) }))),
		).Line().Name(tr("Sandbox details"))
		return sheetFrame(m, header, tabs, ggui.View(current, sandboxProblem))
	})
}

func detailHeader(m *Model, r Row) ggui.Widget {
	id := r.Spec.ID
	st := r.State
	var actions []ggui.Widget
	switch {
	case st.Status == sandbox.Stopping:
		actions = append(actions, ui.Button(tr("Stopping…"), nil).Outline().Disabled(true))
	case st.Status.Active() && st.Paused:
		actions = append(actions,
			ui.Button(tr("Resume"), func(u ggui.UI) { m.ResumeSandbox(u, id) }).Leading(glyph(lucide.Play, 14)),
			ui.Button(tr("Stop"), func(u ggui.UI) { m.StopSandbox(u, id) }).Outline().Leading(glyph(lucide.Square, 14)),
		)
	case st.Status.Active():
		if st.Control {
			actions = append(actions, ui.Button(tr("Pause"), func(u ggui.UI) { m.PauseSandbox(u, id) }).Outline().Leading(glyph(lucide.Pause, 14)))
		}
		actions = append(actions,
			ui.Button(tr("Stop"), func(u ggui.UI) { m.StopSandbox(u, id) }).Outline().Leading(glyph(lucide.Square, 14)),
			ui.Button(tr("Restart"), func(ggui.UI) { m.RestartSandbox(id) }).Outline().Leading(glyph(lucide.RotateCcw, 14)),
		)
	default:
		actions = append(actions, ui.Button(tr("Start"), func(u ggui.UI) { m.StartSandbox(u, id) }).Leading(glyph(lucide.Play, 14)))
	}
	actions = append(actions,
		ui.Button(tr("Edit"), func(u ggui.UI) { m.EditSandbox(u, id) }).Outline().Leading(glyph(lucide.Pencil, 14)),
		rowMenu(m, r),
	)
	meta := []string{r.Spec.Image}
	if st.Platform != "" {
		meta = append(meta, st.Platform)
	}
	if st.PID != 0 {
		meta = append(meta, tr("pid %d", st.PID))
	}
	if st.Restored != "" {
		meta = append(meta, tr("restored from %s", shortPath(st.Restored)))
	}
	usage := usageLine(ggui.Map(m.SandboxUsage, func(all map[string]Usage) usageView {
		u, ok := all[id]
		return usageOf(u, ok && st.Status.Active())
	}))
	state := widget.Row(statusLabel(st), usage).Gap(12).Align(widget.AlignCenter)
	return sheetHead(r.Spec.Name, state, quietText(ggui.Derived(func(ggui.Read) string { return strings.Join(meta, " · ") })), actions...)
}

// sandboxProblem says why a sandbox failed, under its head.
func sandboxProblem(r Row) ggui.Widget {
	st := r.State
	if r.Spec.ID == "" || st.Status != sandbox.Failed {
		return ggui.Empty()
	}
	desc := st.Error
	if st.Advice != "" {
		desc = st.Advice + "\n" + st.Error
	}
	return widget.Box(ui.Alert(tr("Exited with code %d", st.ExitCode), desc).Destructive().Icon(icons.Alert)).Pad(0, 0, 8, 0)
}

func shortPath(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// logsView follows the selected sandbox's output, and on running gvx-ctrl/2
// sandboxes allows switching to buffered guest kernel logs (rungvx dmesg).
func logsView(m *Model, current ggui.Readable[Row]) ggui.Widget {
	hasCtrl := ggui.Map(current, func(r Row) bool {
		return r.State.Status.Active() && r.State.Control
	})
	mode := ggui.Combine(hasCtrl, m.DmesgMode, func(ctrl, dmesg bool) bool {
		return ctrl && dmesg
	})
	return ggui.View(mode, func(showDmesg bool) ggui.Widget {
		switchBtn := ggui.If(hasCtrl, func() ggui.Widget {
			if showDmesg {
				return ui.Button(tr("Output"), func(u ggui.UI) { u.Set(m.DmesgMode, false) }).Outline().Size(ui.ButtonExtraSmall)
			}
			return ui.Button(tr("Kernel (dmesg)"), func(u ggui.UI) {
				u.Set(m.DmesgMode, true)
				m.LoadSandboxDmesg(u, u.Peek(m.Selected))
			}).Outline().Size(ui.ButtonExtraSmall)
		})
		if showDmesg {
			return logViewer(m, m.DmesgLines, tr("No kernel log entries."),
				switchBtn,
				tip(iconButton(lucide.RefreshCw, tr("Refresh kernel logs"), func(u ggui.UI) { m.LoadSandboxDmesg(u, u.Peek(m.Selected)) }).BindDisabled(m.DmesgLoading), tr("Refresh")))
		}
		return logViewer(m, m.Logs, tr("No output yet. Start the sandbox to see what it writes."),
			switchBtn,
			tip(iconButton(lucide.Eraser, tr("Clear logs"), func(u ggui.UI) { m.ClearLogs(u, u.Peek(m.Selected)) }), tr("Clear")))
	})
}

// logViewer shows lines of a log, with a field that filters them, their
// count, a wrap toggle, a button that copies them and the actions given after it.
func logViewer(m *Model, lines ggui.Readable[[]sandbox.LogLine], empty string, actions ...ggui.Widget) ggui.Widget {
	filter := ggui.State("")
	wrap := ggui.State(false)
	shown := ggui.Combine(lines, filter, func(lines []sandbox.LogLine, f string) []sandbox.LogLine {
		f = strings.ToLower(strings.TrimSpace(f))
		if f == "" {
			return lines
		}
		var out []sandbox.LogLine
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l.Text), f) {
				out = append(out, l)
			}
		}
		return out
	}).WithEqual(nil)
	// A line is its time, where it says one, and its words in the color
	// of what wrote them.
	line := func(l sandbox.LogLine) []widget.TextSpan {
		text := widget.Span(l.Text)
		switch l.Stream {
		case sandbox.System:
			text = text.Color(colorLink)
		case sandbox.Stderr:
			lower := strings.ToLower(l.Text)
			switch {
			case hasProgramPrefix(l.Text, ":"):
				text = text.Color(colorGray)
			case strings.Contains(lower, "[error]") || strings.Contains(lower, "error:") || strings.Contains(lower, "fatal") || strings.Contains(lower, "panic"):
				text = text.Color(colorRed)
			case strings.Contains(lower, "[warn]") || strings.Contains(lower, "warning:"):
				text = text.Color(colorAmber)
			}
		}
		if l.Time.IsZero() {
			// A line that does not say when it was written.
			return []widget.TextSpan{text}
		}
		return []widget.TextSpan{widget.Span(l.Time.Format("15:04:05") + "  ").Size(11).Color(colorGray), text}
	}
	none := ggui.Map(shown, func(l []sandbox.LogLine) bool { return len(l) == 0 })
	list := ggui.View(ggui.Combine(wrap, none, func(wrapped, none bool) [2]bool { return [2]bool{wrapped, none} }), func(st [2]bool) ggui.Widget {
		if st[1] {
			return ggui.View(ggui.Map(filter, func(s string) bool { return strings.TrimSpace(s) != "" }), func(filtered bool) ggui.Widget {
				if filtered {
					return widget.Padding(ui.Caption(tr("No matching lines.")), 20, 12)
				}
				return widget.Padding(ui.Caption(empty), 20, 12)
			})
		}
		// Only the lines in view are built, and a selection runs across
		// them: a drag past the edge scrolls, and copying takes the
		// lines out of view between its ends too.
		var body ggui.Widget = widget.Padding(widget.LinesKeyed(shown, func(l sandbox.LogLine) int64 { return l.Seq }, line).
			StyleKey(uitheme.MonoKey, uitheme.Default().Mono).Style(ggui.TextStyle{Size: 12}).Wrap(st[0]), 8, 12)
		if !st[0] {
			// A long line is scrolled to, not cut.
			body = widget.Scroll(body).Horizontal()
		}
		return widget.Scroll(body).FollowEnd().Gutter()
	})
	clearFilter := ggui.If(ggui.Map(filter, func(s string) bool { return s != "" }), func() ggui.Widget {
		return iconButton(lucide.X, tr("Clear the filter"), func(u ggui.UI) { u.Set(filter, "") })
	})
	lineCount := ui.CaptionOf(ggui.Combine(shown, lines, func(s, all []sandbox.LogLine) string {
		if len(s) == len(all) {
			return fmt.Sprintf(tr("%d lines"), len(all))
		}
		return tr("%d of %d", len(s), len(all))
	})).Size(12).NoWrap()
	wrapBtn := ggui.View(wrap, func(on bool) ggui.Widget {
		b := ui.ButtonWith(glyph(lucide.TextWrap, 15), func(u ggui.UI) { u.Set(wrap, !on) }).Name(tr("Wrap lines")).Size(ui.ButtonIconSmall)
		if on {
			b = b.Secondary()
		} else {
			b = b.Ghost()
		}
		return tip(b, tr("Wrap lines"))
	})
	bar := []ggui.Widget{
		widget.Box(ui.TextField(filter).Placeholder(tr("Filter lines")).Name(tr("Filter logs"))).Width(240),
		clearFilter,
		widget.Spacer(),
		lineCount,
		wrapBtn,
		tip(iconButton(lucide.Copy, tr("Copy logs"), func(u ggui.UI) {
			var b strings.Builder
			for _, l := range u.Peek(shown) {
				b.WriteString(l.Text)
				b.WriteByte('\n')
			}
			m.Copy(u, b.String(), tr("The visible log lines are on the clipboard."))
		}), tr("Copy")),
	}
	toolbar := widget.Row(append(bar, actions...)...).Gap(6).Align(widget.AlignCenter)
	// The lines take what the sheet has left under the toolbar.
	return widget.Column(
		toolbar,
		widget.Expanded(widget.Box(list).Radius(8).Outline(1, colorBorder).Fill(colorSurfaceInset)),
	).Gap(10).Stretch()
}

// connectView tells how to reach what the sandbox serves.
func connectView(m *Model, r Row) ggui.Widget {
	var parts []ggui.Widget
	switch r.Spec.Recipe {
	case recipes.Kubernetes:
		parts = append(parts, kubeConnect(m, r))
	case recipes.Registry:
		parts = append(parts, registryConnect(m, r))
	}
	note := tr("Bound on the host before the guest starts. A guest port outside these is reachable only inside the sandbox.")
	if sandbox.HasAutoPublish(r.Spec) {
		note = tr("Bound on the host before the guest starts, and as the guest listens on a port: at 127.0.0.1 under the same number, while it listens.")
	}
	parts = append(parts, sectionTitle(tr("Published ports"), note))
	if r.State.Status.Active() && (len(r.State.Ports) > 0 || len(r.State.Busy) > 0) {
		for _, p := range r.State.Ports {
			label := p.Host + " → " + p.Target()
			if src := portSourceLabel(p.Source); src != "" {
				label += " · " + src
			}
			var act ggui.Widget = widget.EmptyBox()
			if dh := p.DockerHost(); dh != "" {
				// A Docker engine in the guest: what a docker CLI here needs to reach it.
				line := dockerHostLine(dh)
				act = ui.Button(tr("Copy DOCKER_HOST"), func(u ggui.UI) { m.Copy(u, line, line) }).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Copy, 12))
			} else if url := p.URL(); url != "" {
				act = widget.Row(
					ui.Button(tr("Open"), func(u ggui.UI) { m.Open(u, url) }).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.ExternalLink, 12)),
					iconButton(lucide.Copy, tr("Copy address"), func(u ggui.UI) { m.Copy(u, url, url) }),
				).Gap(4)
			} else {
				act = iconButton(lucide.Copy, tr("Copy address"), func(u ggui.UI) { m.Copy(u, p.Host, p.Host) })
			}
			parts = append(parts, widget.Row(glyph(lucide.Plug, 14).Color(colorGreen), widget.Expanded(ui.Mono(label).Size(12)), act).Gap(10).Align(widget.AlignCenter))
		}
		for _, b := range r.State.Busy {
			parts = append(parts, widget.Row(
				glyph(lucide.TriangleExclamationPoint, 14).Color(colorAmber),
				widget.Expanded(widget.Column(
					ui.Mono(fmt.Sprintf("%s/%s", b.Host, b.Proto)).Size(12),
					ui.Caption(tr("The guest listens on it, but something on this computer has the port. It is published once that lets it go and the guest listens again.")).Size(11),
				).Gap(1)),
			).Gap(10).Align(widget.AlignStart))
		}
	} else if len(r.Spec.Ports) > 0 {
		for _, p := range r.Spec.Ports {
			parts = append(parts, widget.Row(glyph(lucide.Plug, 14).Color(colorGray), ui.Mono(p).Size(12)).Gap(10))
		}
		parts = append(parts, ui.Caption(tr("Start the sandbox to bind these ports; a port written without a host port gets a free one.")))
	} else {
		parts = append(parts, ui.Caption(tr("No ports are published. Edit the sandbox to add some, such as 8080:80.")))
	}
	if r.Spec.Workspace != "" {
		parts = append(parts, sectionTitle(tr("Workspace"), tr("Mounted at /workspace in the guest.")),
			widget.Row(widget.Expanded(ui.Mono(rungv.ExpandHome(r.Spec.Workspace)).Size(12)),
				ui.Button(tr("Reveal"), func(u ggui.UI) { m.Open(u, rungv.ExpandHome(r.Spec.Workspace)) }).Outline().Size(ui.ButtonExtraSmall)).Gap(8).Align(widget.AlignCenter))
	}
	return widget.Padding(widget.Column(parts...).Gap(10).Stretch(), 8, 0)
}

func kubeConnect(m *Model, r Row) ggui.Widget {
	cfg := recipes.Kubeconfig()
	return widget.Column(
		sectionTitle("kubectl", tr("The server writes its kubeconfig to the host when it starts.")),
		linkPanel(m, m.KubeLink, func(LinkView) []ggui.Widget {
			return []ggui.Widget{
				copyable(m, "export KUBECONFIG="+cfg, "KUBECONFIG"),
				copyable(m, "kubectl get nodes", "kubectl get nodes"),
			}
		}),
		widget.Row(
			ui.Button(tr("Reveal kubeconfig"), func(u ggui.UI) { m.Open(u, cfg) }).Outline().Size(ui.ButtonSmall),
			ui.Button(tr("Open Kubernetes page"), func(u ggui.UI) { m.Go(u, PageKubernetes) }).Outline().Size(ui.ButtonSmall),
		).Gap(8),
		ui.Divider(),
	).Gap(10).Stretch()
}

// registryConnect tells how images go through the image registry: pushed
// from the Docker Engine, and pulled by the cluster's pods.
func registryConnect(m *Model, r Row) ggui.Widget {
	host, local := recipes.RegistryHost(), recipes.RegistryLocal()
	catalog := "http://127.0.0.1:" + itoa(recipes.RegistryPort) + "/v2/_catalog"
	return widget.Column(
		sectionTitle(tr("Push from the Docker Engine"), tr("Images built with docker go to the registry as %s, the name the engine's sandbox reaches this computer by. Images → Docker Engine → Push to cluster registry does the same.", host)),
		copyable(m, "docker tag app:dev "+host+"/app:dev", "docker tag"),
		copyable(m, "docker push "+host+"/app:dev", "docker push"),
		sectionTitle(tr("Run it in the cluster"), tr("Pods of the Kubernetes recipe's cluster pull images named %s/… or %s/… from the registry.", host, local)),
		copyable(m, "kubectl create deployment app --image="+host+"/app:dev", tr("example deployment")),
		sectionTitle(tr("From tools on this computer"), tr("Tools that run here, not in a sandbox, reach the registry as %s.", local)),
		widget.Row(
			ui.Button(tr("List images"), func(u ggui.UI) { m.Open(u, catalog) }).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.ExternalLink, 14)).Disabled(r.State.Status != sandbox.Running || r.State.Paused),
		).Gap(8),
		ui.Divider(),
	).Gap(10).Stretch()
}

// configView shows the spec in the words of the rungv command line.
func configView(m *Model, s sandbox.Spec) ggui.Widget {
	line := wrapCommand(s.RunArgs(m.previewPaths()))
	join := func(v []string) string {
		if len(v) == 0 {
			return ""
		}
		return strings.Join(v, "\n")
	}
	var mounts []string
	for _, mt := range s.Mounts {
		switch mt.Type {
		case sandbox.MountTmpfs:
			mounts = append(mounts, fmt.Sprintf("tmpfs %s %s", mt.Target, mt.Size))
		default:
			var opts []string
			if mt.ReadOnly {
				opts = append(opts, "ro")
			}
			if mt.Size != "" {
				opts = append(opts, "size="+mt.Size)
			}
			if mt.Ephemeral {
				opts = append(opts, "ephemeral")
			}
			if mt.NoAtime {
				opts = append(opts, "noatime")
			}
			if mt.Symlinks != "" {
				opts = append(opts, "symlinks="+mt.Symlinks)
			}
			if mt.Perms != "" {
				opts = append(opts, "perms="+mt.Perms)
			}
			if mt.Upper != "" {
				opts = append(opts, "upper="+mt.Upper)
			}
			suffix := ""
			if len(opts) > 0 {
				suffix = " (" + strings.Join(opts, ", ") + ")"
			}
			src := mt.Source
			if src == "" && mt.Ephemeral {
				src = "ephemeral"
			}
			mounts = append(mounts, fmt.Sprintf("%s %s → %s%s", mt.Type, src, mt.Target, suffix))
		}
	}
	switch {
	case s.Workspace != "" && s.WorkspaceOverlay:
		mounts = append(mounts, tr("workspace %s → /workspace (changes kept in memory)", s.Workspace))
	case s.Workspace != "":
		mounts = append(mounts, tr("workspace %s → /workspace", s.Workspace))
	}
	if s.RootfsVolume != "" {
		mounts = append(mounts, tr("root file system → volume %s", s.RootfsVolume))
	}
	net := s.Network
	if net == "" {
		net = "nat"
	}
	if s.IsolateLAN {
		net += tr(", LAN isolated")
	}
	limits := []string{}
	if s.Memory != "" {
		limits = append(limits, tr("memory %s", s.Memory))
	}
	if s.CPUs != "" {
		limits = append(limits, tr("%s CPUs", s.CPUs))
	}
	if s.PidsLimit > 0 {
		limits = append(limits, tr("%d PIDs", s.PidsLimit))
	}
	if s.UsesGPU() {
		gpuText := tr("GPU %s", s.GPU)
		if s.GPUMemoryLimit != "" {
			gpuText += " (" + s.GPUMemoryLimit + ")"
		}
		limits = append(limits, gpuText)
	}
	sec := tr("privileged inside the sandbox")
	if s.Unprivileged {
		sec = tr("unprivileged")
	}
	if s.ReadOnlyRoot {
		sec += ", " + tr("read-only root")
	}
	if s.HostCACerts {
		sec += tr(", trusts host root certificates")
	}
	return ggui.View(m.RungvFeatures, func(f rungv.Features) ggui.Widget {
		snapSummary := tr("off")
		switch {
		case s.UsesGPU():
			snapSummary = tr("unavailable with GPU acceleration")
		case s.Checkpoint:
			snapSummary = tr("enabled (control socket + bundle directory)")
		case f.CheckpointStream:
			snapSummary = tr("on demand (control socket)")
		}
		return widget.Padding(widget.Column(
			ui.CodeBlock(line).Header(tr("Command line")).Language("sh").CopyButton(true).Small(),
			widget.Column(
				kvText(tr("Image"), s.Image),
				kvText(tr("Command"), s.Command),
				kvText(tr("Environment"), join(s.Env)),
				kvText(tr("Environment files"), join(s.EnvFiles)),
				kvText(tr("Mounts"), join(mounts)),
				kvText(tr("Network"), net),
				kvText(tr("Limits"), strings.Join(limits, ", ")),
				kvText(tr("Security"), sec),
				kvText(tr("Snapshots"), snapSummary),
				kvText(tr("Start with app"), startsWithApp(s)),
				kvText(tr("Start again"), restartPolicyLabel(s.Restart)),
				kvText(tr("Ready when log has"), s.ReadyPattern),
			).Gap(8).Stretch(),
		).Gap(14).Stretch(), 8, 0)
	})
}

// startsWithApp says whether a sandbox starts with the app: one set to
// does, and a recipe's engine does when it was left running.
func startsWithApp(s sandbox.Spec) string {
	switch {
	case s.AutoStart:
		return tr("yes")
	case s.Recipe != "":
		return tr("when left running")
	}
	return tr("no")
}

func sandboxSnapshots(m *Model, r Row) ggui.Widget {
	id := r.Spec.ID
	snaps := ggui.Map(m.Snapshots, func(all []sandbox.Snapshot) []sandbox.Snapshot {
		var out []sandbox.Snapshot
		for _, s := range all {
			if s.SandboxID == id {
				out = append(out, s)
			}
		}
		return out
	})
	return ggui.View(m.RungvFeatures, func(f rungv.Features) ggui.Widget {
		if r.Spec.UsesGPU() {
			return widget.Padding(widget.Column(
				ui.Alert(tr("Snapshots are unavailable with GPU acceleration"),
					tr("rungvx does not support checkpoint and restore while GPU acceleration (-gpu) is enabled. Turn GPU acceleration off to take snapshots.")).
					Icon(icons.Info),
				snapshotList(m, snaps, false, ggui.Const(tr("No snapshots yet."))),
			).Gap(12).Stretch(), 8, 0)
		}
		if !r.Spec.Checkpoint && !r.State.CheckpointStream && !f.CheckpointStream {
			return widget.Padding(widget.Column(
				ui.Alert(tr("Snapshots are off for this sandbox"),
					tr("A snapshot needs a control socket and a bundle directory opened before the guest starts. Turn snapshots on, then restart the sandbox.")).
					Icon(icons.Info).
					Action(ui.Button(tr("Turn on"), func(u ggui.UI) {
						spec := r.Spec.Clone()
						spec.Checkpoint = true
						m.OpenEditor(u, spec)
					}).Size(ui.ButtonExtraSmall).Outline()),
				snapshotList(m, snaps, false, ggui.Const("")),
			).Gap(12).Stretch(), 8, 0)
		}
		running := r.State.Status.Active() && r.State.Status != sandbox.Stopping && !r.State.Paused && (r.Spec.Checkpoint || r.State.CheckpointStream)
		return widget.Padding(widget.Column(
			widget.Row(
				ui.Button(tr("Snapshot and stop"), func(u ggui.UI) { m.Checkpoint(u, id, false) }).Disabled(!running).Leading(glyph(lucide.Camera, 14)),
				ui.Button(tr("Snapshot, keep running"), func(u ggui.UI) { m.Checkpoint(u, id, true) }).Outline().Disabled(!running),
			).Gap(8),
			ui.Caption(tr("A snapshot holds the task graph, memory pages, volumes and network namespaces. Restoring needs the same mounts, which this sandbox's settings provide.")),
			snapshotList(m, snaps, false, ggui.Const(tr("No snapshots yet."))),
		).Gap(12).Stretch(), 8, 0)
	})
}

func snapshotList(m *Model, snaps ggui.Readable[[]sandbox.Snapshot], showSandbox bool, emptyText ggui.Readable[string]) ggui.Widget {
	return snapshotListWithSelection(m, snaps, showSandbox, emptyText, nil)
}

func snapshotListWithSelection(m *Model, snaps ggui.Readable[[]sandbox.Snapshot], showSandbox bool, emptyText ggui.Readable[string], sel *ggui.StateValue[map[string]bool]) ggui.Widget {
	render := func(specNames map[string]string) ggui.Widget {
		return widget.EachKeyed(snaps, func(s sandbox.Snapshot) string { return s.Dir }, func(_ ggui.Build, _ string, row ggui.Source[sandbox.Snapshot]) ggui.Widget {
			s := snapshot(row)
			title := s.Time.Format(tr("Jan 2, 15:04:05"))
			desc := formatBytes(s.Size)
			if s.CPUProfile != "" {
				desc += " · " + tr("CPU profile %s", s.CPUProfile)
			}
			if s.Rungvx != "" {
				desc += " · rungvx " + shortVersion(s.Rungvx)
			}
			if showSandbox {
				if name, ok := specNames[s.SandboxID]; ok {
					title = name + " · " + title
				} else {
					title = tr("(deleted sandbox) · ") + title
				}
			}
			var media ggui.Widget = glyph(lucide.Camera, 18).Color(colorBlue)
			if sel != nil {
				dir := s.Dir
				cb := quietTableCheckbox(ui.Checkbox(ggui.Bind(
					func(r ggui.Read) bool { return r.Get(sel)[dir] },
					func(u ggui.UI, on bool) { toggleSelectionKey(u, sel, dir, on) },
				), "").Name(tr("Select %s", title)))
				media = widget.Row(cb, media).Gap(8).Align(widget.AlignCenter)
			}
			return ui.Item(title, desc+" · "+s.Dir).
				Media(media).
				Action(widget.Row(
					ui.Button(tr("Restore"), func(u ggui.UI) { m.Restore(u, s) }).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.RotateCcw, 14)),
					tip(iconButton(lucide.Upload, tr("Export snapshot"), func(u ggui.UI) { exportSnapshot(u, m, s) }), tr("Export to a file, for another computer")),
					tip(iconButton(lucide.FolderOpen, tr("Reveal"), func(u ggui.UI) { m.Open(u, s.Dir) }), tr("Reveal in file manager")),
					tip(iconButton(lucide.Trash, tr("Delete snapshot"), func(u ggui.UI) { m.DeleteSnapshot(u, s) }), tr("Delete snapshot")),
				).Gap(4).Align(widget.AlignCenter)).Outline().Small()
		}).Gap(8).Else(func() ggui.Widget {
			return ui.CaptionOf(emptyText)
		})
	}
	if !showSandbox {
		return render(nil)
	}
	names := ggui.Map(m.Specs, func(specs []sandbox.Spec) map[string]string {
		out := make(map[string]string, len(specs))
		for _, s := range specs {
			out[s.ID] = s.Name
		}
		return out
	}).WithEqual(nil)
	return ggui.View(names, render)
}

// snapshotFiles is what a file dialog shows for snapshot files.
func snapshotFiles() []platform.FileFilter {
	return []platform.FileFilter{{Name: tr("GVX Desktop snapshots"), Extensions: []string{strings.TrimPrefix(sandbox.SnapshotFileExt, ".")}}}
}

// exportSnapshot asks where to write a snapshot's file, and writes it.
func exportSnapshot(u ggui.UI, m *Model, s sandbox.Snapshot) {
	host := ggui.CurrentHost()
	name := m.SnapshotFileName(s)
	ask(u, func() (string, error) {
		return host.Dialogs().SaveFile(platform.FileDialog{Title: tr("Export snapshot"), FileName: name, Filters: snapshotFiles()})
	}, func(u ggui.UI, path string, err error) {
		if err == nil && path != "" {
			m.ExportSnapshot(u, s, path)
		}
	})
}

// importSnapshot asks for a snapshot file, and asks before importing it.
func importSnapshot(u ggui.UI, m *Model) {
	host := ggui.CurrentHost()
	ask(u, func() (string, error) {
		return host.Dialogs().OpenFile(platform.FileDialog{Title: tr("Import snapshot"), Filters: snapshotFiles()})
	}, func(u ggui.UI, path string, err error) {
		if err == nil && path != "" {
			m.AskImportSnapshot(u, path)
		}
	})
}

// sandboxTerminal is a shell in the chosen sandbox, as rungv exec -it runs one.
func sandboxTerminal(m *Model) ggui.Widget {
	return terminalTab(m, m.sandboxShell(), tr("A shell in the sandbox, as rungvx exec -it runs one."))
}

// portSourceLabel words what published a port, "" for one published at
// start, as most are.
func portSourceLabel(source string) string {
	switch source {
	case "auto":
		return tr("auto")
	case "dynamic":
		return tr("added")
	}
	return ""
}

// dockerHostLine is the line that sets DOCKER_HOST to value in the shell
// people use on this computer: PowerShell's on Windows, and elsewhere a
// POSIX shell's, quoted when the value has more than a URL's plain letters.
func dockerHostLine(value string) string {
	if runtime.GOOS == "windows" {
		return "$env:DOCKER_HOST = '" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	if strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/:._-[]@%+,", r))
	}) {
		value = "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
	}
	return "export DOCKER_HOST=" + value
}
