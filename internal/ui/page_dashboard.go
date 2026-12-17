package ui

import (
	"fmt"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// engineAlert explains why the engine cannot run sandboxes, with the fix,
// and says when there is a newer rungv to have.
func engineAlert(m *Model) ggui.Widget {
	return engineAlertFor(m, false)
}

func engineAlertFor(m *Model, onSettings bool) ggui.Widget {
	type state struct {
		e Engine
		u Update
	}
	both := ggui.Combine(m.Engine, m.Update, func(e Engine, u Update) state { return state{e, u} })
	return ggui.View(both, func(s state) ggui.Widget {
		e, u := s.e, s.u
		shown := func(a ggui.Widget) ggui.Widget { return widget.Padding(a, 16, 0, 0, 0) }
		switch {
		case !e.Checked:
			return ggui.Empty()
		case e.Path == "":
			acts := []ggui.Widget{installButton(m, u, tr("Install rungvx"))}
			if !onSettings {
				acts = append(acts, ui.Button(tr("Open Settings"), func(u ggui.UI) { m.GoSettings(u, SettingsRuntime) }).Outline())
			}
			return shown(noticeBanner(lucide.TriangleExclamationPoint, 0xef4444, true,
				tr("rungvx was not found"),
				tr("GVX Desktop drives the rungvx command line. Install the newest release into ~/.gvx/bin here, or put your own on your PATH or choose its location in Settings."),
				acts...,
			))
		case e.Err != "":
			return shown(noticeBanner(lucide.TriangleExclamationPoint, 0xef4444, true,
				tr("The engine did not start"), e.Err,
				ui.Button(tr("Retry"), func(u ggui.UI) { m.DetectEngine(u, nil) }).Outline().Leading(glyph(lucide.RefreshCw, 15)),
			))
		case rungv.NeedsSigning(e.Info):
			return shown(noticeBanner(lucide.TriangleExclamationPoint, 0xef4444, true,
				tr("rungvx needs the hypervisor entitlement"),
				tr("On macOS, rungvx runs guests through Hypervisor.framework and must be signed with com.apple.security.hypervisor. Sign it here, or run: ")+rungv.SignCommand(e.Path),
				ui.Button(tr("Sign rungvx"), m.SignRungv),
			))
		case len(e.Info.AvailableBackends) == 0:
			return shown(noticeBanner(lucide.TriangleExclamationPoint, 0xef4444, true,
				tr("No execution backend"), strings.Join(e.Info.BackendWarnings, " ")))
		case len(e.Info.BackendWarnings) > 0:
			return shown(noticeBanner(lucide.Info, 0xf59e0b, false,
				tr("Engine warnings"), strings.Join(e.Info.BackendWarnings, " ")))
		case u.Available(e):
			acts := []ggui.Widget{installButton(m, u, updateVerb(u, e))}
			if u.Page != "" {
				acts = append(acts, ui.Button(updateNotes(u), func(uc ggui.UI) { m.Open(uc, u.Page) }).Outline().Leading(glyph(lucide.ExternalLink, 15)))
			}
			body := tr("This computer has %s. Sandboxes that are running keep the rungvx they started with.", engineVersion(e))
			if !u.Source && u.Newer(e) {
				for _, gain := range rungvxGains(e.Version.Version) {
					body += " " + gain
				}
			}
			return shown(noticeBanner(lucide.Download, 0x3b82f6, false,
				updateTitle(u, e),
				body,
				acts...,
			))
		}
		return ggui.Empty()
	})
}

// noticeBanner draws an inline status or update banner with an icon badge,
// readable title/description, and full-sized action buttons vertically
// centered beside the text (or wrapped cleanly beneath on narrow windows).
func noticeBanner(icon *icons.Glyph, accent uint32, destructive bool, title, desc string, actions ...ggui.Widget) ggui.Widget {
	badge := widget.Box(glyph(icon, 18).Color(rgb(accent))).Pad(10).Radius(10).Fill(rgbA(accent, 0x22))
	heading := widget.Text(title).Size(14).Weight(ggui.WeightSemibold)
	if destructive {
		heading = heading.Color(colorRed)
	}
	textParts := []ggui.Widget{heading}
	if desc != "" {
		textParts = append(textParts, ui.Caption(desc).Size(13))
	}
	info := widget.Row(
		badge,
		widget.Expanded(widget.Column(textParts...).Gap(3)),
	).Gap(14).Align(widget.AlignCenter)

	var content ggui.Widget = info
	if len(actions) > 0 {
		wide := widget.Row(
			widget.Expanded(info),
			widget.Row(actions...).Gap(8).Align(widget.AlignCenter),
		).Gap(16).Align(widget.AlignCenter)
		narrow := widget.Column(
			info,
			widget.Wrap(actions...).Gap(8),
		).Gap(12).Stretch()
		content = widget.Responsive(760, wide, narrow)
	}
	return widget.Box(content).Pad(14, 16).Radius(10).Fill(rgbA(accent, 0x10)).Outline(1, rgbA(accent, 0x38))
}

// installButton installs the newest rungv, and says how far the download
// is while it does.
func installButton(m *Model, u Update, label string) *ui.ButtonWidget {
	return installReleaseButton(m, u, "", label)
}

// installReleaseButton installs the chosen release tag (or the channel's newest
// when tag is empty), showing download or build progress while running.
func installReleaseButton(m *Model, u Update, tag, label string) *ui.ButtonWidget {
	if u.Installing {
		doing := tr("Downloading… %d%%", u.Percent)
		if u.Source {
			doing = u.Phase
		} else if u.Phase != "" {
			if u.Percent > 0 {
				doing = u.Phase + " " + itoa(u.Percent) + "%"
			} else {
				doing = u.Phase
			}
		}
		return ui.ButtonWith(widget.Row(ui.Spinner().Size(12), widget.Text(doing)).Gap(6).Align(widget.AlignCenter), func(ggui.UI) {}).
			Name(label).Disabled(true)
	}
	return ui.Button(label, func(u ggui.UI) {
		if tag == "" {
			m.InstallRungv(u)
		} else {
			m.InstallRungvRelease(u, tag)
		}
	}).Leading(glyph(lucide.Download, 14))
}

// diskSize is what rungvx's disk usage says a kind of thing takes, or
// nothing while it says none.
func diskSize(rows []rungv.DiskUsage, kind string) string {
	for _, r := range rows {
		if r.Type == kind && r.Size != "" && r.Size != "0B" && r.Size != "0 B" {
			return formatSize(r.Size)
		}
	}
	return ""
}

func diskSummary(rows []rungv.DiskUsage, kind string) string {
	for _, r := range rows {
		if r.Type == kind && r.Size != "" && r.Size != "0B" && r.Size != "0 B" {
			sz := formatSize(r.Size)
			if r.Reclaimable != "" && !strings.HasPrefix(r.Reclaimable, "0B") && !strings.HasPrefix(r.Reclaimable, "0 B") {
				return sz + tr(" · %s reclaimable", formatSize(r.Reclaimable))
			}
			return sz
		}
	}
	return ""
}

// engineSummary is the rungvx binary and what this host offers it, in the
// few lines a tile has room for.
func engineSummary(m *Model) ggui.Widget {
	return ggui.View(m.Engine, func(e Engine) ggui.Widget {
		if !e.Checked {
			return widget.Row(ui.Spinner(), ui.Caption(tr("Looking for rungvx…"))).Gap(8)
		}
		if e.Path == "" {
			return ui.Caption(tr("rungvx not found."))
		}
		// The default backend first, then the others the host offers.
		backends := e.Info.DefaultBackend
		for _, b := range e.Info.AvailableBackends {
			if b != e.Info.DefaultBackend {
				backends += ", " + b
			}
		}
		if backends == "" {
			backends = tr("none")
		}
		return widget.Column(
			kvText(tr("Version"), engineVersion(e)),
			kvText(tr("Host"), e.Info.OS+"/"+e.Info.Architecture+fmt.Sprintf(tr(" · %d CPUs"), e.Info.NumCPU)),
			kvText(tr("Backend"), backends),
			kvText(tr("Host lockdown"), e.Info.HostLockdown),
			kv(tr("Binary"), tip(widget.Text(tailPath(e.Path, 34)).Size(13).NoWrap().Ellipsis(), tildePath(e.Path))),
		).Gap(8).Stretch()
	})
}

// dockerCard is the Docker engine among the presets: the app's own, which
// runs with the app and has nothing to set up.
func dockerCard(m *Model) ggui.Widget {
	highlights := []string{
		tr("API on ~/.gvx/docker.sock (docker context \"gvx\")"),
		tr("Host paths in -v and compose mount directly"),
		tr("Published container ports reach this computer under the same number"),
		tr("Images share gvx's read-only EROFS layer cache"),
	}
	var points []ggui.Widget
	for _, h := range highlights {
		points = append(points, widget.Row(glyph(lucide.Check, 14).Color(colorGreen), ui.Caption(h)).Gap(8).Align(widget.AlignStart))
	}
	type dockerCardState struct {
		engine   Engine
		status   SandboxEngineStatus
		proxyErr string
	}
	dcs := ggui.Derived(func(r ggui.Read) dockerCardState {
		return dockerCardState{
			engine:   r.Get(m.Engine),
			status:   r.Get(m.SandboxEngineStatus),
			proxyErr: r.Get(m.DockerProxyErr),
		}
	})
	action := ggui.View(dcs, func(s dockerCardState) ggui.Widget {
		st := stateLabel(colorGreen, tr("Running"), false, "")
		var extra ggui.Widget
		switch {
		case s.engine.Checked && !s.engine.Ready():
			st = stateLabel(colorRed, tr("Engine unavailable"), false, s.engine.Err)
		case s.status.Opening:
			st = stateLabel(colorAmber, tr("Starting"), true, "")
		case s.status.Err != "":
			st = stateLabel(colorRed, tr("Failed"), false, s.status.Err)
			extra = ui.Button(tr("Retry"), m.RetrySandboxEngine).Outline().Size(ui.ButtonSmall)
		case s.proxyErr != "":
			st = stateLabel(colorAmber, tr("Listener failed"), false, s.proxyErr)
			extra = ui.Button(tr("Retry"), m.RetrySandboxEngine).Outline().Size(ui.ButtonSmall)
		}
		row := []ggui.Widget{st, widget.Spacer()}
		if extra != nil {
			row = append(row, extra)
		}
		row = append(row, ui.Button(tr("Open"), func(u ggui.UI) { m.OpenRecipe(u, recipes.Docker) }).Outline().Size(ui.ButtonSmall))
		return widget.Row(row...).Gap(6).Align(widget.AlignCenter)
	})
	return ui.Card(widget.Column(
		widget.Row(
			widget.Box(glyph(dockerIcon, 20).Color(colorBlue)).Pad(8).Radius(10).Fill(rgbA(0x3b82f6, 0x22)),
			widget.Column(ui.Heading("Docker").Size(15), ui.Mono(tr("Sandbox engine")).Size(11)).Gap(2),
		).Gap(12),
		ui.Caption(tr("Containers run directly as unprivileged gvx sandboxes — no VM, no dockerd daemon, no root.")),
		widget.Column(points...).Gap(6),
		action,
	).Gap(12).Stretch())
}

// recipeCard is a preset: what its sandbox runs, and what sets it up, starts
// it or opens it.
func recipeCard(m *Model, r recipes.Recipe) ggui.Widget {
	open := func(u ggui.UI) { m.OpenRecipe(u, r.Key) }
	summary, highlights := recipeCopy(r)
	var points []ggui.Widget
	for _, h := range highlights {
		points = append(points, widget.Row(glyph(lucide.Check, 14).Color(colorGreen), ui.Caption(h)).Gap(8).Align(widget.AlignStart))
	}
	type recipeCardState struct {
		exists bool
		id     string
		state  sandbox.State
	}
	state := ggui.Map(m.Rows, func(rows []Row) recipeCardState {
		if row, ok := m.RecipeSandbox(rows, r.Key); ok {
			return recipeCardState{exists: true, id: row.Spec.ID, state: row.State}
		}
		return recipeCardState{}
	}).WithEqual(func(a, b recipeCardState) bool {
		return a.exists == b.exists && a.id == b.id && a.state.Status == b.state.Status && a.state.Paused == b.state.Paused
	})
	action := ggui.View(state, func(s recipeCardState) ggui.Widget {
		switch {
		case s.exists && s.state.Status.Active() && s.state.Paused:
			return widget.Row(statusLabel(s.state), widget.Spacer(),
				ui.Button(tr("Resume"), func(u ggui.UI) { m.ResumeSandbox(u, s.id) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Play, 14)),
				ui.Button(tr("Open"), open).Outline().Size(ui.ButtonSmall)).Gap(6).Align(widget.AlignCenter)
		case s.exists && s.state.Status.Active():
			return widget.Row(statusLabel(s.state), widget.Spacer(),
				ui.Button(tr("Open"), open).Outline().Size(ui.ButtonSmall)).Align(widget.AlignCenter)
		case s.exists:
			return widget.Row(ui.Button(tr("Start"), func(u ggui.UI) { m.CreateFromRecipe(u, r.Key); open(u) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Play, 14)),
				ui.Button(tr("Details"), open).Ghost().Size(ui.ButtonSmall)).Gap(8)
		}
		return ui.Button(tr("Set up %s", recipeTitle(r)), func(u ggui.UI) { m.CreateFromRecipe(u, r.Key); open(u) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Play, 14))
	})
	return ui.Card(widget.Column(
		widget.Row(
			widget.Box(glyph(recipeIcon(r.Key), 20).Color(colorBlue)).Pad(8).Radius(10).Fill(rgbA(0x3b82f6, 0x22)),
			widget.Column(ui.Heading(recipeTitle(r)).Size(15), ui.Mono(r.Image).Size(11)).Gap(2),
		).Gap(12),
		ui.Caption(summary),
		widget.Column(points...).Gap(6),
		action,
	).Gap(12).Stretch())
}

// recipeCards are the presets side by side: Docker, which the app serves
// itself, and the recipes.
func recipeCards(m *Model) ggui.Widget {
	// Each arrangement has cards of its own: what is done to a card comes
	// under what it says, as the page scrolls and gives it no height to
	// push it down by.
	build := func() []ggui.Widget {
		cards := []ggui.Widget{dockerCard(m)}
		for _, r := range recipes.All() {
			cards = append(cards, recipeCard(m, r))
		}
		return cards
	}
	var rowCards []ggui.Widget
	for _, c := range build() {
		rowCards = append(rowCards, widget.Expanded(c))
	}
	return widget.Responsive(860, widget.Row(rowCards...).Gap(12).Stretch(),
		widget.Responsive(600, widget.Grid(2, build()...).Gap(12), widget.Column(build()...).Gap(12).Stretch()))
}

// recipeIcon pictures a recipe.
func recipeIcon(key string) *icons.Glyph {
	switch key {
	case recipes.Kubernetes:
		return lucide.ShipWheel
	case recipes.Registry:
		return lucide.Warehouse
	}
	return dockerIcon
}

// dockerIcon is Docker's mark, for the Docker Engine and what is its;
// lucide.Container stands for containers themselves.
var dockerIcon = &icons.Glyph{
	Name:   "docker",
	Source: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1440 1440" fill="currentColor"><path d="M1171.89 342.67c-75.81 0-137.27 61.46-137.27 137.27-.01-75.81-61.47-137.27-137.28-137.27h-173.98v110.51c0 84.77 68.72 153.49 153.49 153.49h86.97v82.26h-84.37c-131.59 0-238.28-106.66-238.28-238.25v-108.01h-323.58c-123.42 0-223.46 100.03-223.46 223.43v307.8c0 123.4 100.04 223.43 223.46 223.43h561.87c123.42 0 223.46-100.03 223.46-223.43v-267.23h89.46c84.77 0 153.49-68.72 153.49-153.49v-110.51z"/></svg>`,
}

// recipeTitle is a recipe's name, in the app's words where it has some.
func recipeTitle(r recipes.Recipe) string {
	if r.Key == recipes.Registry {
		return tr("Image registry")
	}
	return r.Title
}

func recipeCopy(r recipes.Recipe) (summary string, highlights []string) {
	switch r.Key {
	case recipes.Kubernetes:
		return tr("A k3s cluster with a kubeconfig written to ~/.gvx/k3s. Add nodes once it runs."), []string{
			tr("API server on 127.0.0.1:6443"),
			tr("NodePorts 30000–30019 reachable from the host"),
			tr("Optional load balancer on 127.0.0.1:8080 and :8443"),
			tr("Cluster state persists in the k3s volume"),
		}
	case recipes.Registry:
		return tr("A registry on this computer: push images from the Docker Engine, and run them in the cluster."), []string{
			tr("Push to host.docker.internal:5001 from the Docker Engine"),
			tr("Pods pull localhost:5001/NAME:TAG and host.docker.internal:5001/NAME:TAG"),
			tr("Images persist in the gvx-registry volume"),
		}
	}
	return r.Summary, r.Highlights
}

// updateTitle heads the notice that the rungv of e is not its channel's
// newest.
func updateTitle(u Update, e Engine) string {
	switch {
	case u.Source && u.Ahead > 0:
		if u.Subject != "" {
			return tr("%d new commits on %s: %s", u.Ahead, u.BranchName(), u.Subject)
		}
		return tr("%d new commits on %s", u.Ahead, u.BranchName())
	case u.Source:
		if u.Subject != "" {
			return tr("%s is at %s: %s", u.BranchName(), u.Name(), u.Subject)
		}
		return tr("%s is at %s", u.BranchName(), u.Name())
	case u.Newer(e):
		return tr("rungvx %s is available", u.Name())
	}
	return tr("The newest release is rungvx %s", u.Name())
}

// rungvxGains is what this app does only on a rungvx past version, one
// sentence a release: why the update is worth taking. A version that does
// not read as a release's has none.
func rungvxGains(version string) []string {
	var out []string
	if recipes.OldRungvxForK3s(version) {
		out = append(out, tr("v0.31 runs the current Kubernetes releases."))
	}
	if rungv.Before(version, "v0.32.0") {
		out = append(out, tr("v0.32 adds host permissions on bind mounts and copy-on-write mounts over a host folder."))
	}
	if rungv.Before(version, "v0.34.0") {
		out = append(out, tr("v0.34 adds CPU profiles, for snapshots that restore on another computer."))
	}
	return out
}

// updateVerb is what the button that installs it says.
func updateVerb(u Update, e Engine) string {
	switch {
	case u.Source:
		return tr("Build and install")
	case u.Newer(e):
		return tr("Update")
	}
	return tr("Install the release")
}

// updateNotes is what the button that tells more of it says.
func updateNotes(u Update) string {
	if u.Source {
		return tr("Commits")
	}
	return tr("Release notes")
}
