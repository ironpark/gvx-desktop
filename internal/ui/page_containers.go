package ui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/engine"
)

// dockerGate words the Containers page while the engine opens.
func dockerGate() gateWords {
	return gateWords{
		page: PageDocker, icon: lucide.Container,
		openPage: tr("Open Docker page"),
		starting: [2]string{tr("The Docker Engine is starting"), tr("Its containers show here once dockerd is ready.")},
	}
}

// projectStatusLabel is a project's state: green with all its containers
// running, amber with some, gray with none, and red while one has failed.
func projectStatusLabel(members []dockerapi.Container) ggui.Widget {
	running, total := projectCounts(members)
	col := colorGray
	switch {
	case running == total && total > 0:
		col = colorGreen
	case running > 0:
		col = colorAmber
	}
	for _, c := range members {
		if c2, _, _ := containerStatus(c); c2 == colorRed {
			col = colorRed
		}
	}
	return stateLabel(col, tr("%d of %d running", running, total), false, "")
}

// projectUsage sums what a project's running containers use; ok is false
// while none of theirs is known. Its CPU is known when every one's is.
func projectUsage(members []dockerapi.Container, all map[string]Usage) (u Usage, ok bool) {
	u.HasCPU = true
	for _, c := range members {
		cu, found := all[c.ID]
		if !found {
			continue
		}
		ok = true
		u.CPU += cu.CPU
		u.HasCPU = u.HasCPU && cu.HasCPU
		u.Memory += cu.Memory
		if cu.HasNet {
			u.Rx, u.Tx, u.HasNet = u.Rx+cu.Rx, u.Tx+cu.Tx, true
		}
	}
	return u, ok
}

// projectQuickAction stops a project with running/restarting containers, and
// starts (or resumes) one without.
func projectQuickAction(m *Model, row containerRow, busy bool) ggui.Widget {
	active := false
	for _, c := range row.Members {
		if c.State == "running" || c.State == "restarting" {
			active = true
			break
		}
	}
	if active {
		return tip(iconButton(lucide.Square, tr("Stop %s", row.Project), func(u ggui.UI) { m.ProjectAction(u, "stop", row.Project, row.Members) }).Disabled(busy), tr("Stop all"))
	}
	return tip(iconButton(lucide.Play, tr("Start %s", row.Project), func(u ggui.UI) { m.ProjectAction(u, "start", row.Project, row.Members) }).Disabled(busy), tr("Start all"))
}

// projectMenu is what can be done to a project's containers together.
func projectMenu(m *Model, row containerRow) ggui.Widget {
	p, members := row.Project, row.Members
	busy := m.isBusy("proj:" + p)
	return moreMenu(tr("More actions for %s", p),
		ui.MenuItem(tr("Start all"), func(u ggui.UI) { m.ProjectAction(u, "start", p, members) }).Disabled(busy || len(projectTargets("start", members)) == 0),
		ui.MenuItem(tr("Stop all"), func(u ggui.UI) { m.ProjectAction(u, "stop", p, members) }).Disabled(busy || len(projectTargets("stop", members)) == 0),
		ui.MenuItem(tr("Restart all"), func(u ggui.UI) { m.ProjectAction(u, "restart", p, members) }).Disabled(busy),
		ui.MenuItem(tr("Copy project name"), func(u ggui.UI) { m.Copy(u, p, p) }),
		ui.MenuSeparator(),
		ui.MenuItem(tr("Remove all…"), func(u ggui.UI) { m.AskRemoveProject(u, p, members) }).Destructive().Disabled(busy),
	)
}

// containerHealth extracts Docker's healthcheck state from c.Status when present.
func containerHealth(status string) string {
	switch {
	case strings.Contains(status, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(status, "(health: starting)"):
		return "starting"
	case strings.Contains(status, "(healthy)"):
		return "healthy"
	}
	return ""
}

// containerStatus is a container's state as a color, words, and whether it
// is on its way to another.
func containerStatus(c dockerapi.Container) (col color.Color, text string, changing bool) {
	if c.State != "running" && c.State != "paused" && c.State != "removing" {
		switch c.ImageState {
		case engine.ImagePulling:
			return colorAmber, tr("Downloading image"), true
		case engine.ImageGone, engine.ImageMoved:
			return colorRed, tr("Image missing"), false
		}
	}
	switch c.State {
	case "running":
		switch containerHealth(c.Status) {
		case "unhealthy":
			return colorRed, tr("Unhealthy"), false
		case "starting":
			return colorAmber, tr("Starting"), true
		case "healthy":
			return colorGreen, tr("Healthy"), false
		}
		return colorGreen, tr("Running"), false
	case "restarting":
		return colorAmber, tr("Restarting"), true
	case "removing":
		return colorAmber, tr("Removing"), true
	case "paused":
		return colorAmber, tr("Paused"), false
	case "created":
		return colorGray, tr("Not started"), false
	case "dead":
		return colorRed, tr("Dead"), false
	case "exited":
		if code, ok := c.ExitCode(); ok && code != 0 {
			return colorRed, tr("Failed · exit %d", code), false
		}
		return colorBlue, tr("Exited"), false
	}
	return colorGray, c.State, false
}

// containerStatusLabel is a container's state as the sandboxes' is shown,
// with the engine's own words for it in a tip.
func containerStatusLabel(c dockerapi.Container) ggui.Widget {
	col, text, changing := containerStatus(c)
	return stateLabel(col, text, changing, c.Status)
}

// containerPorts are a container's ports, each once: docker lists a port
// published on IPv4 and IPv6 twice.
func containerPorts(c dockerapi.Container) []dockerapi.Port {
	var out []dockerapi.Port
	seen := map[dockerapi.Port]bool{}
	for _, p := range c.Ports {
		p.IP = ""
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// containerPortsSummary is the published ports, host first, as the
// sandboxes' table writes them.
func containerPortsSummary(c dockerapi.Container) string {
	var parts []string
	ports := containerPorts(c)
	for i, p := range ports {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("+%d", len(ports)-3))
			break
		}
		if p.PublicPort != 0 {
			parts = append(parts, fmt.Sprintf("%d→%d", p.PublicPort, p.PrivatePort))
		} else {
			parts = append(parts, fmt.Sprintf("%d/%s", p.PrivatePort, p.Type))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, ", ")
}

// containerPauseAction returns "pause", "unpause", or "" for container c:
// nothing while its sandbox has no control socket to pause it through.
func containerPauseAction(c dockerapi.Container, canControl bool) string {
	if !canControl {
		return ""
	}
	switch c.State {
	case "running":
		return "pause"
	case "paused":
		return "unpause"
	}
	return ""
}

// containerQuickAction starts a stopped container, resumes a paused one, and
// stops a running one.
func containerQuickAction(m *Model, c dockerapi.Container, busy bool) ggui.Widget {
	if c.State == "paused" {
		if compute(func(r ggui.Read) bool { return m.canControlContainer(r, c.ID) }) {
			return tip(iconButton(lucide.Play, tr("Resume"), func(u ggui.UI) { m.DockerAction(u, "unpause", c) }).Disabled(busy), tr("Resume"))
		}
		return tip(iconButton(lucide.Square, tr("Stop %s", c.Name()), func(u ggui.UI) { m.DockerAction(u, "stop", c) }).Disabled(busy), tr("Stop"))
	}
	if c.State == "running" || c.State == "restarting" {
		return tip(iconButton(lucide.Square, tr("Stop %s", c.Name()), func(u ggui.UI) { m.DockerAction(u, "stop", c) }).Disabled(busy), tr("Stop"))
	}
	return tip(iconButton(lucide.Play, tr("Start %s", c.Name()), func(u ggui.UI) { m.DockerAction(u, "start", c) }).Disabled(busy), tr("Start"))
}

// containerMenu is the rest of what can be done to a container.
func containerMenu(m *Model, c dockerapi.Container) ggui.Widget {
	name := c.Name()
	busy := m.isBusy("ctr:" + c.ID)
	entries := []ui.MenuEntry{
		ui.MenuItem(tr("Logs"), func(u ggui.UI) { m.ShowContainerLogs(u, c.ID) }),
	}
	switch containerPauseAction(c, compute(func(r ggui.Read) bool { return m.canControlContainer(r, c.ID) })) {
	case "pause":
		entries = append(entries, ui.MenuItem(tr("Pause"), func(u ggui.UI) { m.DockerAction(u, "pause", c) }).Disabled(busy))
	case "unpause":
		entries = append(entries, ui.MenuItem(tr("Resume"), func(u ggui.UI) { m.DockerAction(u, "unpause", c) }).Disabled(busy))
	}
	if c.State == "running" {
		entries = append(entries, ui.MenuItem(tr("Restart"), func(u ggui.UI) { m.DockerAction(u, "restart", c) }).Disabled(busy))
	}
	entries = append(entries,
		ui.MenuItem(tr("Copy ID"), func(u ggui.UI) { m.Copy(u, c.ID, c.ShortID()) }),
		ui.MenuItem(tr("Copy docker logs command"), func(u ggui.UI) { m.Copy(u, "docker logs -f "+name, "docker logs") }),
	)
	if m.peekEngineFeatures().Control {
		entries = append(entries, ui.MenuItem(tr("Copy docker exec command"), func(u ggui.UI) { m.Copy(u, "docker exec -it "+name+" sh", "docker exec") }))
	}
	entries = append(entries,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Remove…"), func(u ggui.UI) { m.AskRemoveContainer(u, c) }).Destructive().Disabled(busy),
	)
	return moreMenu(tr("More actions for %s", name), entries...)
}

// ---- Detail -------------------------------------------------------------

// containerDetail is the chosen container: its state and actions, and tabs
// with its logs and how to reach it. Hidden when active filters match nothing.
func containerDetail(m *Model) ggui.Widget {
	id := ggui.Map(m.Container, func(c dockerapi.Container) string { return c.ID })
	return entering(id, func(shownID string) ggui.Widget {
		if shownID == "" {
			return ggui.Empty()
		}
		type hdrState struct {
			c    dockerapi.Container
			ctrl bool
			busy bool
			rt   runtimeBadgeView
		}
		hdr := ggui.Derived(func(r ggui.Read) hdrState {
			c := r.Get(m.Container)
			ctrl := m.engineFeatures(r).Control
			rt := containerRuntimeBadgeView(c, r.Get(m.EngineContainerRuntimes))
			return hdrState{c: c, ctrl: ctrl, busy: r.Get(m.BusyOps)["ctr:"+c.ID], rt: rt}
		})
		header := ggui.View(hdr, func(h hdrState) ggui.Widget { return containerHeader(m, h.c, h.busy, h.rt) })
		type connState struct {
			c    dockerapi.Container
			lan  bool
			ctrl bool
		}
		conn := ggui.Derived(func(r ggui.Read) connState {
			return connState{
				c:    r.Get(m.Container),
				lan:  r.Get(m.Settings).DockerExposeLAN,
				ctrl: m.engineFeatures(r).Control,
			}
		})
		tabs := ui.Tabs(m.ContainerDetail,
			headTab(tr("Logs"), containerLogsView(m)),
			headTab(tr("Connect"), sheetScroll(ggui.View(conn, func(v connState) ggui.Widget {
				return containerConnect(m, v.c, v.lan, v.ctrl)
			}))),
			headTab(tr("Terminal"), containerTerminal(m)),
		).Line().Name(tr("Container details"))
		missing := ggui.Map(m.Container, func(c dockerapi.Container) imageNotice { return imageNotice{c.ImageState, c.Image, c.Project() != ""} })
		return sheetFrame(m, header, tabs, ggui.View(missing, imageNotice.view))
	})
}

// imageNotice is what to tell of a container whose image is gone.
type imageNotice struct {
	state, image string
	compose      bool
}

func (n imageNotice) text() (title, body string) {
	switch n.state {
	case engine.ImageGone:
		title = tr("The image of this container is gone")
		if n.compose {
			return title, tr("%s is no longer on this computer, and no registry has it. In the project's folder, run docker compose up -d --build to build it again.", n.image)
		}
		return title, tr("%s is no longer on this computer, and no registry has it. Build or load it again, then start the container.", n.image)
	case engine.ImageMoved:
		return tr("The image of this container is gone"),
			tr("%s names a newer image now, which was not put in its place. Recreate the container to use the newer one.", n.image)
	case engine.ImagePullFailed:
		return tr("The image could not be downloaded"),
			tr("%s is no longer on this computer. Check the network, then start the container again.", n.image)
	}
	return "", ""
}

func (n imageNotice) view() ggui.Widget {
	title, body := n.text()
	if title == "" {
		return ggui.Empty()
	}
	return widget.Padding(ui.Alert(title, body).Icon(icons.Alert), 0, 0, 10, 0)
}

type runtimeBadgeView struct {
	microVM bool
	amd64   bool
}

func containerRuntimeBadgeView(c dockerapi.Container, runtimes map[string]engine.ContainerRuntimeInfo) runtimeBadgeView {
	var v runtimeBadgeView
	if info, ok := runtimes[c.ID]; ok {
		v.microVM = info.Runtime == engine.RuntimeMicroVM
		v.amd64 = info.Platform == "linux/amd64" || info.Platform == "amd64"
	}
	if !v.microVM && c.Labels["gvx.runtime"] == engine.RuntimeMicroVM {
		v.microVM = true
	}
	return v
}

// containerRuntimeBadges says how the engine runs a container where that
// is not the usual way. short is for a row of a list, whose name has the
// room the badge leaves it: the micro-VM is "VM" there, and its tip says
// the rest.
func containerRuntimeBadges(v runtimeBadgeView, short bool) ggui.Widget {
	if !v.microVM && !v.amd64 {
		return ggui.Empty()
	}
	var badges []ggui.Widget
	if v.microVM {
		var badge ggui.Widget = ui.Badge("micro-VM").Outline()
		if short {
			// Read out in full, whatever the row has room to show.
			badge = widget.Semantics(ui.Badge("VM").Outline(), ggui.RoleText, "micro-VM")
		}
		badges = append(badges, tip(badge, tr("Runs in an isolated Linux micro-VM.")))
	}
	if v.amd64 {
		badges = append(badges, tip(ui.Badge("amd64").Outline(), tr("Runs linux/amd64 with Rosetta in a micro-VM.")))
	}
	return widget.Row(badges...).Gap(4).Align(widget.AlignCenter)
}

func containerHeader(m *Model, c dockerapi.Container, busy bool, rt runtimeBadgeView) ggui.Widget {
	var actions []ggui.Widget
	switch {
	case c.State == "paused":
		if compute(func(r ggui.Read) bool { return m.canControlContainer(r, c.ID) }) {
			actions = append(actions, ui.Button(tr("Resume"), func(u ggui.UI) { m.DockerAction(u, "unpause", c) }).Leading(glyph(lucide.Play, 14)).Disabled(busy))
		}
		actions = append(actions, ui.Button(tr("Stop"), func(u ggui.UI) { m.DockerAction(u, "stop", c) }).Outline().Leading(glyph(lucide.Square, 14)).Disabled(busy))
	case c.State == "running" || c.State == "restarting":
		if containerPauseAction(c, compute(func(r ggui.Read) bool { return m.canControlContainer(r, c.ID) })) == "pause" {
			actions = append(actions, ui.Button(tr("Pause"), func(u ggui.UI) { m.DockerAction(u, "pause", c) }).Outline().Leading(glyph(lucide.Pause, 14)).Disabled(busy))
		}
		actions = append(actions,
			ui.Button(tr("Stop"), func(u ggui.UI) { m.DockerAction(u, "stop", c) }).Outline().Leading(glyph(lucide.Square, 14)).Disabled(busy),
			ui.Button(tr("Restart"), func(u ggui.UI) { m.DockerAction(u, "restart", c) }).Outline().Leading(glyph(lucide.RotateCcw, 14)).Disabled(busy),
		)
	default:
		actions = append(actions, ui.Button(tr("Start"), func(u ggui.UI) { m.DockerAction(u, "start", c) }).Leading(glyph(lucide.Play, 14)).Disabled(busy))
	}
	actions = append(actions, containerMenu(m, c))
	meta := ui.CaptionOf(ggui.Map(m.Now, func(now time.Time) string {
		parts := []string{c.Image, c.ShortID()}
		if c.Status != "" {
			parts = append(parts, c.Status)
		} else if c.Created != 0 {
			parts = append(parts, tr("created %s", since(time.Unix(c.Created, 0), now)))
		}
		if p := c.Project(); p != "" {
			parts = append(parts, "compose: "+p)
		}
		return strings.Join(parts, " · ")
	})).Size(13).NoWrap().Ellipsis()
	usage := usageLine(ggui.Map(m.ContainerUsage, func(all map[string]Usage) usageView {
		u, ok := all[c.ID]
		return usageOf(u, ok)
	}))
	stateParts := []ggui.Widget{containerStatusLabel(c)}
	if rt.microVM || rt.amd64 {
		stateParts = append(stateParts, containerRuntimeBadges(rt, false))
	}
	stateParts = append(stateParts, usage)
	state := widget.Row(stateParts...).Gap(12).Align(widget.AlignCenter)
	return sheetHead(c.Name(), state, meta, actions...)
}

// containerLogsView shows the last lines the chosen container wrote, read
// again as often as the containers are.
func containerLogsView(m *Model) ggui.Widget {
	return engineLogsView(m, m.ContainerLogs,
		tr("The last %d lines, as docker logs shows them.", containerLogTail), tr("The container has written nothing yet."),
		tip(iconButton(lucide.RefreshCw, tr("Refresh logs"), m.LoadContainerLogs), tr("Refresh")))
}

// containerTerminal is a shell in the chosen container, as docker exec -it
// runs one.
func containerTerminal(m *Model) ggui.Widget {
	return terminalTab(m, m.containerShell(), tr("A shell in the container, as docker exec -it runs one."),
		tip(iconButton(lucide.Copy, tr("Copy docker exec command"), func(u ggui.UI) {
			if name := u.Peek(m.Container).Name(); name != "" {
				m.Copy(u, "docker exec -it "+name+" sh", "docker exec")
			}
		}), tr("Copy")))
}

// containerBinds lists a container's bind mounts.
func containerBinds(c dockerapi.Container) []ggui.Widget {
	binds := c.Binds()
	if len(binds) == 0 {
		return nil
	}
	parts := []ggui.Widget{sectionTitle(tr("Bind mounts"), tr("Host paths mounted directly into the container's sandbox."))}
	for _, b := range binds {
		label := b.Source + " → " + b.Destination
		if !b.RW {
			label += " (ro)"
		}
		parts = append(parts, widget.Row(
			glyph(lucide.Folder, 14).Color(colorGray),
			widget.Expanded(ui.Mono(label).Size(12).NoWrap().Ellipsis()),
		).Gap(10).Align(widget.AlignCenter))
	}
	return parts
}

// containerOtherMounts lists volume and tmpfs mounts on a container.
func containerOtherMounts(c dockerapi.Container) []ggui.Widget {
	var vols, tmpfs []dockerapi.Mount
	for _, mt := range c.Mounts {
		switch mt.Type {
		case "volume":
			vols = append(vols, mt)
		case "tmpfs":
			tmpfs = append(tmpfs, mt)
		}
	}
	if len(vols) == 0 && len(tmpfs) == 0 {
		return nil
	}
	parts := []ggui.Widget{sectionTitle(tr("Volumes & tmpfs"), tr("Named volumes and memory-backed mounts attached to this container."))}
	for _, mt := range vols {
		src := mt.Source
		if src == "" {
			src = tr("volume")
		}
		label := src + " → " + mt.Destination
		if !mt.RW {
			label += " (ro)"
		}
		parts = append(parts, widget.Row(
			glyph(lucide.HardDrive, 14).Color(colorGray),
			widget.Expanded(ui.Mono(label).Size(12).NoWrap().Ellipsis()),
		).Gap(10).Align(widget.AlignCenter))
	}
	for _, mt := range tmpfs {
		label := "tmpfs → " + mt.Destination
		if !mt.RW {
			label += " (ro)"
		}
		parts = append(parts, widget.Row(
			glyph(lucide.MemoryStick, 14).Color(colorGray),
			widget.Expanded(ui.Mono(label).Size(12).NoWrap().Ellipsis()),
		).Gap(10).Align(widget.AlignCenter))
	}
	return parts
}

// containerConnect tells how to reach what the container serves, and the
// commands that reach the container itself.
func containerConnect(m *Model, c dockerapi.Container, exposeLAN, canExec bool) ggui.Widget {
	parts := []ggui.Widget{sectionTitle(tr("Published ports"), publishedPortsNote(exposeLAN))}
	ports := containerPorts(c)
	inside := false
	for _, p := range ports {
		if p.PublicPort == 0 {
			inside = true
			continue
		}
		host := fmt.Sprintf("127.0.0.1:%d", p.PublicPort)
		label := fmt.Sprintf("%s → %d/%s", host, p.PrivatePort, p.Type)
		open := c.State == "running"
		mark := glyph(lucide.Plug, 14).Color(colorGray)
		text := ui.Mono(label).Size(12)
		var act ggui.Widget = tip(iconButton(lucide.Copy, tr("Copy address"), func(u ggui.UI) { m.Copy(u, host, host) }), tr("Copy address"))
		if p.Type == "tcp" {
			url := "http://" + host
			if open {
				mark = glyph(lucide.Plug, 14).Color(colorGreen)
			}
			act = widget.Row(
				ui.Button(tr("Open"), func(u ggui.UI) { m.Open(u, url) }).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.ExternalLink, 12)).Disabled(!open),
				tip(iconButton(lucide.Copy, tr("Copy address"), func(u ggui.UI) { m.Copy(u, url, url) }), tr("Copy address")),
			).Gap(4)
		}
		parts = append(parts, widget.Row(mark, widget.Expanded(text), act).Gap(10).Align(widget.AlignCenter))
	}
	if inside {
		for _, p := range ports {
			if p.PublicPort == 0 {
				parts = append(parts, widget.Row(glyph(lucide.Plug, 14).Color(colorGray), ui.Mono(fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)).Size(12)).Gap(10))
			}
		}
		parts = append(parts, ui.Caption(tr("A port without a host port is reachable only from other containers.")))
	}
	if len(ports) == 0 {
		parts = append(parts, ui.Caption(tr("No ports are published. Publish one with docker run -p 9000:80.")))
	}
	parts = append(parts, containerNetworks(m, c)...)
	parts = append(parts, containerBinds(c)...)
	parts = append(parts, containerOtherMounts(c)...)
	name := c.Name()
	parts = append(parts,
		sectionTitle(tr("Commands"), tr("For a terminal where docker uses the gvx context.")),
		copyable(m, "docker logs -f "+name, "docker logs"),
	)
	if canExec {
		parts = append(parts, copyable(m, "docker exec -it "+name+" sh", "docker exec"))
	}
	parts = append(parts, copyable(m, "docker inspect "+name, "docker inspect"))
	return widget.Padding(widget.Column(parts...).Gap(10).Stretch(), 8, 0)
}

// containerNetworks lists the networks a container is on, with its
// address on each and the names other containers reach it by there.
func containerNetworks(m *Model, c dockerapi.Container) []ggui.Widget {
	nets := c.Networks()
	if len(nets) == 0 {
		return nil
	}
	parts := []ggui.Widget{sectionTitle(tr("Networks"), tr("Other containers on a network reach this one at its address there, or by name."))}
	for _, n := range nets {
		var names []string
		for _, nm := range n.DNSNames {
			if nm != c.Name() && nm != c.ShortID() {
				names = append(names, nm)
			}
		}
		if len(names) == 0 {
			names = slices.DeleteFunc(slices.Clone(n.Aliases), func(a string) bool { return a == c.Name() })
		}
		caption := tr("Reached as %s", strings.Join(append([]string{c.Name()}, names...), ", "))
		switch n.Name {
		case "bridge", "host":
			caption = tr("A network of its own; other containers cannot reach it here.")
		case "none":
			caption = ""
		}
		label := []ggui.Widget{widget.Text(n.Name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()}
		if caption != "" {
			label = append(label, ui.Caption(caption).Size(11).NoWrap().Ellipsis())
		}
		row := []ggui.Widget{glyph(lucide.Network, 14).Color(colorGray), widget.Expanded(widget.Column(label...).Gap(1))}
		addr := n.IPAddress
		if n.Name == "bridge" || n.Name == "host" {
			addr = ""
		}
		if addr != "" {
			row = append(row, ui.Mono(addr).Size(12).NoWrap(), tip(iconButton(lucide.Copy, tr("Copy address"), func(u ggui.UI) { m.Copy(u, addr, addr) }), tr("Copy address")))
		}
		name := n.Name
		row = append(row, tip(iconButton(lucide.ArrowRight, tr("Show %s", name), func(u ggui.UI) { m.ShowNetwork(u, name) }), tr("Show network")))
		parts = append(parts, widget.Row(row...).Gap(10).Align(widget.AlignCenter))
	}
	return parts
}

// publishedPortsNote tells where a container's published port is reached.
func publishedPortsNote(exposeLAN bool) string {
	if exposeLAN {
		return tr("Published container ports reach this computer on 127.0.0.1 and your local network (0.0.0.0).")
	}
	return tr("Published container ports reach this computer on 127.0.0.1.")
}
