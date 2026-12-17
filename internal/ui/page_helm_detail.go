package ui

import (
	"image/color"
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

// helmResourcesShown is how many of a release's objects are listed: a
// chart of charts makes hundreds.
const helmResourcesShown = 400

// helmStatusColor is the color of a release's state.
func helmStatusColor(rel kubeapi.HelmRelease, pr helmProgress) color.Color {
	switch pr.Stage {
	case helmRetrying:
		return colorRed
	case helmWaiting, helmStarting, helmRunning, helmRemoving:
		return colorAmber
	}
	switch rel.Status {
	case "deployed":
		return colorGreen
	case "failed":
		return colorRed
	case "installing", "uninstalling", "pending-install", "pending-upgrade", "pending-rollback":
		return colorAmber
	}
	return colorGray
}

// helmStatusLabel is a release's state as its row and its details show it.
func helmStatusLabel(rel kubeapi.HelmRelease, pr helmProgress) ggui.Widget {
	return stateLabel(helmStatusColor(rel, pr), helmStatusText(rel, pr), helmChanging(rel, pr), "")
}

// helmDetail is the details of the release that is opened, in the sheet
// over the releases: what Helm has of it, what its install does and wrote,
// the objects it made, the values it was given and the chart's notes.
func helmDetail(m *Model) ggui.Widget {
	key := ggui.Derived(func(r ggui.Read) string {
		if !m.helmOpen(r) {
			return ""
		}
		return r.Get(m.HelmOpen)
	})
	return entering(key, func(k string) ggui.Widget {
		if k == "" {
			return ggui.Empty()
		}
		rel := ggui.Derived(func(rd ggui.Read) kubeapi.HelmRelease {
			r, _ := chosenHelm(rd.Get(m.HelmReleases).Items, k)
			return r
		}).WithEqual(kubeapi.HelmRelease.Equal)
		progress := ggui.Derived(func(r ggui.Read) helmProgress { return helmProgressOf(r.Get(rel), r.Get(m.Pods).Items) })
		type head struct {
			rel kubeapi.HelmRelease
			pr  helmProgress
		}
		header := ggui.View(ggui.Combine(rel, progress, func(r kubeapi.HelmRelease, p helmProgress) head { return head{r, p} }).WithEqual(nil),
			func(h head) ggui.Widget { return helmHeader(m, h.rel, h.pr) })
		detail := ggui.Map(m.HelmDetail, func(s HelmDetailState) HelmDetailState {
			if s.Key != k {
				return HelmDetailState{Key: k}
			}
			return s
		}).WithEqual(nil)
		tabs := ui.Tabs(m.HelmTab,
			headTab(tr("Overview"), sheetScroll(helmOverview(m, rel, progress, detail))),
			headTab(tr("Install"), helmInstallView(m, rel, progress)),
			headTab(tr("Resources"), sheetScroll(helmResources(m, detail))),
			headTab(tr("Values"), helmValues(m, rel, detail)),
			headTab(tr("Notes"), helmNotes(detail)),
		).Line().Name(tr("Release details"))
		return sheetFrameWith(m, m.CloseHelmRelease, header, tabs)
	})
}

func helmHeader(m *Model, rel kubeapi.HelmRelease, pr helmProgress) ggui.Widget {
	meta := ui.CaptionOf(ggui.Map(m.Now, func(now time.Time) string {
		parts := []string{rel.Namespace}
		if rel.Chart != "" {
			chart := rel.Chart
			if rel.Version != "" {
				chart += " " + rel.Version
			}
			parts = append(parts, chart)
		}
		if rel.Revision > 0 {
			parts = append(parts, tr("revision %d", rel.Revision))
		}
		if !rel.Created.IsZero() {
			parts = append(parts, tr("created %s", since(rel.Created, now)))
		}
		return strings.Join(parts, " · ")
	})).Size(13).NoWrap().Ellipsis()
	var actions []ggui.Widget
	items := []ui.MenuEntry{}
	if rel.ManagedByK3s {
		actions = append(actions,
			ui.Button(tr("Configure…"), func(u ggui.UI) { m.OpenHelmUpgrade(u, rel) }).Outline().Leading(glyph(lucide.SlidersHorizontal, 14)),
			ui.Button(tr("Uninstall"), func(u ggui.UI) { m.AskUninstallHelm(u, rel) }).Outline().Leading(glyph(lucide.Trash, 14)).Disabled(rel.Status == "uninstalling"),
		)
		items = append(items, ui.MenuItem(tr("View YAML"), func(u ggui.UI) { m.OpenResourceYAML(u, "HelmChart", rel.ChartNamespace, rel.Name) }))
	}
	if rel.JobName != "" {
		items = append(items, ui.MenuItem(tr("View install job pods"), func(u ggui.UI) { m.ShowHelmInstallPods(u, rel) }))
	}
	items = append(items, ui.MenuItem(tr("Copy name"), func(u ggui.UI) { m.Copy(u, rel.Name, rel.Name) }))
	actions = append(actions, moreMenu(tr("More actions for %s", rel.Name), items...))
	return sheetHead(rel.Name, helmStatusLabel(rel, pr), meta, actions...)
}

// helmOverview is what there is to know of a release at a glance: where
// it stands, the chart it is of and what the chart made.
func helmOverview(m *Model, rel ggui.Readable[kubeapi.HelmRelease], progress ggui.Readable[helmProgress], detail ggui.Readable[HelmDetailState]) ggui.Widget {
	type shown struct {
		rel kubeapi.HelmRelease
		pr  helmProgress
		st  HelmDetailState
	}
	all := ggui.Derived(func(r ggui.Read) shown { return shown{r.Get(rel), r.Get(progress), r.Get(detail)} }).WithEqual(nil)
	return ggui.View(all, func(s shown) ggui.Widget {
		r, d := s.rel, s.st.Detail
		text := func(v string) string {
			if v == "" {
				return "—"
			}
			return v
		}
		when := func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.Local().Format("2006-01-02 15:04:05")
		}
		status := []ggui.Widget{helmStatusLabel(r, s.pr)}
		if d.Description != "" {
			status = append(status, widget.Flexible(widget.Text(d.Description).Size(13).Color(colorGray).NoWrap().Ellipsis()))
		}
		parts := []ggui.Widget{kv(tr("Status"), widget.Row(status...).Gap(12).Align(widget.AlignCenter))}
		switch {
		case s.st.Err != "":
			parts = append(parts, ui.Alert(tr("Could not read the release"), s.st.Err).Destructive().Icon(icons.Alert))
		case !s.st.Loaded:
			parts = append(parts, widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Reading the release…")).Size(13)).Gap(8).Align(widget.AlignCenter))
		case !d.Found:
			// Helm writes its record as an install ends: until then there
			// is what was asked for, and what the install does.
			why := tr("Helm has no record of this release yet: its first install has not ended. What the install does is under Install.")
			if !r.ManagedByK3s {
				why = tr("Helm's record of this release could not be found.")
			}
			parts = append(parts, kv("", widget.Row(
				widget.Flexible(widget.Text(why).Size(13).Color(colorGray)),
				ui.Button(tr("Show the install"), func(u ggui.UI) { u.Set(m.HelmTab, HelmTabInstall) }).Outline().Size(ui.ButtonExtraSmall),
			).Gap(12).Align(widget.AlignCenter)))
		}
		chart, version := text(d.Chart), d.ChartVersion
		if !d.Found {
			chart, version = text(r.Chart), r.Version
		}
		if version != "" {
			chart += " " + version
		}
		parts = append(parts, kv(tr("Chart"), ui.Mono(chart).Size(12).Selectable()))
		if d.AppVersion != "" {
			parts = append(parts, kvText(tr("App version"), d.AppVersion))
		}
		if d.ChartDescription != "" {
			parts = append(parts, kv(tr("About"), widget.Text(d.ChartDescription).Size(13).Color(colorGray)))
		}
		if r.Repo != "" {
			parts = append(parts, kv(tr("Repository"), ui.Mono(r.Repo).Size(12).Selectable()))
		}
		parts = append(parts, kvText(tr("Namespace"), r.Namespace))
		if d.Found {
			rev := itoa(d.Revision)
			if n := len(d.History); n > 1 {
				rev = tr("%d, of %d kept", d.Revision, n)
			}
			parts = append(parts,
				kvText(tr("Revision"), rev),
				kvText(tr("First installed"), when(d.FirstDeployed)),
				kvText(tr("Last changed"), when(d.LastDeployed)),
			)
		}
		if d.KubeVersion != "" {
			parts = append(parts, kvText(tr("Needs Kubernetes"), d.KubeVersion))
		}
		if len(d.Dependencies) > 0 {
			var deps []ggui.Widget
			for _, dep := range d.Dependencies {
				deps = append(deps, ui.Badge(strings.TrimSpace(dep.Name+" "+dep.Version)).Outline())
			}
			parts = append(parts, kv(tr("Charts in it"), widget.Wrap(deps...).Gap(6)))
		}
		if len(d.Resources) > 0 {
			parts = append(parts, kv(tr("Made"), widget.Row(
				widget.Flexible(widget.Text(helmResourceCounts(d.Resources)).Size(13)),
				ui.Button(tr("Show all"), func(u ggui.UI) { u.Set(m.HelmTab, HelmTabResources) }).Ghost().Size(ui.ButtonExtraSmall),
			).Gap(12).Align(widget.AlignCenter)))
		}
		managed := tr("k3s's helm-controller, from a HelmChart resource")
		if !r.ManagedByK3s {
			managed = tr("The helm CLI or another tool: it is shown here, and changed there")
		}
		parts = append(parts, kvText(tr("Managed by"), managed))
		if d.Home != "" {
			home := d.Home
			parts = append(parts, kv(tr("Home page"), widget.Row(
				ui.Button(home, func(u ggui.UI) { m.Open(u, home) }).Link().Size(ui.ButtonSmall),
			)))
		}
		return widget.Padding(widget.Column(parts...).Gap(10).Stretch(), 8, 0)
	})
}

// helmResourceCounts says how many objects of each kind a release made,
// the most first: "3 Deployment · 2 Service".
func helmResourceCounts(list []kubeapi.HelmResource) string {
	counts := map[string]int{}
	var kinds []string
	for _, r := range list {
		if counts[r.Kind] == 0 {
			kinds = append(kinds, r.Kind)
		}
		counts[r.Kind]++
	}
	// The kinds come sorted by name; the most of a kind go first.
	for i := 1; i < len(kinds); i++ {
		for j := i; j > 0 && counts[kinds[j]] > counts[kinds[j-1]]; j-- {
			kinds[j], kinds[j-1] = kinds[j-1], kinds[j]
		}
	}
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		parts = append(parts, itoa(counts[k])+" "+k)
	}
	return strings.Join(parts, " · ")
}

// helmStep is one step of an install, and how far it is.
type helmStep struct {
	label string
	state int // 0 to come, 1 on, 2 done, 3 failed
}

// helmSteps are the steps k3s's helm-controller takes for a release, as
// far as pr says they are.
func helmSteps(rel kubeapi.HelmRelease, pr helmProgress) []helmStep {
	verb := tr("helm install runs")
	if rel.Revision > 0 {
		verb = tr("helm upgrade runs")
	}
	steps := []helmStep{
		{tr("HelmChart applied"), 2},
		{tr("Install job started"), 0},
		{verb, 0},
		{tr("Deployed"), 0},
	}
	switch pr.Stage {
	case helmWaiting:
		steps[1].state = 1
	case helmStarting:
		steps[1].state, steps[2].state = 2, 1
	case helmRunning:
		steps[1].state, steps[2].state = 2, 1
	case helmRetrying:
		steps[1].state, steps[2].state = 2, 3
	case helmDone:
		steps[1].state, steps[2].state, steps[3].state = 2, 2, 2
		if rel.Status == "failed" {
			steps[3] = helmStep{tr("Failed"), 3}
		}
	}
	return steps
}

// helmStepText says in a line what the install does now.
func helmStepText(rel kubeapi.HelmRelease, pr helmProgress) string {
	switch pr.Stage {
	case helmWaiting:
		return tr("k3s's helm-controller has the HelmChart and makes a Job for it. Its pod has not shown yet.")
	case helmStarting:
		if pr.Why != "" {
			return tr("The install job's pod is starting: %s.", pr.Why)
		}
		return tr("The install job's pod is starting.")
	case helmRunning:
		if pr.Attempt > 1 {
			return tr("helm runs again, try %d: it failed before. What it writes is below.", pr.Attempt)
		}
		return tr("helm runs in the install job's pod: it fetches the chart and applies what it makes. What it writes is below.")
	case helmRetrying:
		return trn(pr.Attempt,
			"helm failed %d time and waits to run again: k3s tries until it works or the release is uninstalled. Why it failed is below.",
			"helm failed %d times and waits to run again: k3s tries until it works or the release is uninstalled. Why it failed is below.")
	case helmRemoving:
		return tr("k3s uninstalls the release: a job runs helm uninstall, then the HelmChart goes.")
	}
	if rel.Status == "failed" {
		return tr("helm ended with the release failed. What it wrote, while its pod is kept, is below.")
	}
	return tr("The install ended. What it wrote, while its pod is kept, is below.")
}

// helmInstallView is what a release's install does: its steps, what went
// wrong when something did, and what helm wrote.
func helmInstallView(m *Model, rel ggui.Readable[kubeapi.HelmRelease], progress ggui.Readable[helmProgress]) ggui.Widget {
	type run struct {
		rel kubeapi.HelmRelease
		pr  helmProgress
	}
	now := ggui.Combine(rel, progress, func(r kubeapi.HelmRelease, p helmProgress) run { return run{r, p} }).WithEqual(nil)
	steps := ggui.View(now, func(s run) ggui.Widget {
		var cells []ggui.Widget
		for i, st := range helmSteps(s.rel, s.pr) {
			if i > 0 {
				cells = append(cells, glyph(lucide.ChevronRight, 12).Color(colorDim))
			}
			var mark ggui.Widget
			col := colorGray
			switch st.state {
			case 1:
				mark, col = ui.Spinner().Size(12).Color(colorAmber), uitheme.Fg
			case 2:
				mark = glyph(lucide.Check, 13).Color(colorGreen)
			case 3:
				mark, col = glyph(lucide.X, 13).Color(colorRed), colorRed
			default:
				mark, col = dot(colorDim, 6), colorDim
			}
			cells = append(cells, widget.Row(mark, widget.Text(st.label).Size(12.5).Color(col).NoWrap()).Gap(6).Align(widget.AlignCenter))
		}
		return tip(widget.Row(cells...).Gap(8).Align(widget.AlignCenter), helmStepText(s.rel, s.pr))
	})
	// What the install does, in a line: while something is wrong, what is
	// wrong says more, and has the line's room.
	doing := func() ggui.Widget {
		return ggui.View(now, func(s run) ggui.Widget {
			return widget.Text(helmStepText(s.rel, s.pr)).Size(12.5).Color(colorDim)
		})
	}
	problem := ggui.Derived(func(r ggui.Read) helmProblem {
		// What an install that worked wrote before it did is no problem.
		if pr := r.Get(progress); pr.Stage == helmDone && r.Get(rel).Status == "deployed" {
			return helmProblem{}
		}
		logs := r.Get(m.HelmLog)
		lines := make([]string, len(logs.Lines))
		for i, l := range logs.Lines {
			lines[i] = l.Text
		}
		return helmProblemOf(lines)
	})
	kube := ggui.Map(m.KubeNodes, func(nodes []kubeapi.Node) string {
		if len(nodes) == 0 {
			return ""
		}
		return nodes[0].Status.NodeInfo.KubeletVersion
	})
	alert := ggui.View(ggui.Combine(problem, kube, func(p helmProblem, v string) [2]any { return [2]any{p, v} }).WithEqual(nil), func(v [2]any) ggui.Widget {
		p, version := v[0].(helmProblem), v[1].(string)
		switch {
		case p.Error == "":
			return doing()
		case p.OldKube:
			return helmOldKubeAlert(m, p, version)
		case p.Says != "":
			return helmValuesAlert(m, snapshot(rel), p)
		}
		msg := p.Error
		if len(msg) > 320 {
			msg = msg[:320] + "…"
		}
		return ui.Alert(tr("helm failed"), msg).Destructive().Icon(icons.Alert)
	})
	logs := engineLogsView(m, m.HelmLog,
		tr("The last %d lines of the install job, as kubectl logs shows them.", helmLogTail), tr("The install job has written nothing yet."),
		tip(iconButton(lucide.Hexagon, tr("Show the install job's pods"), func(u ggui.UI) { m.ShowHelmInstallPods(u, u.Peek(rel)) }), tr("The job's pods")),
		tip(iconButton(lucide.RefreshCw, tr("Refresh the install's lines"), m.LoadHelmLog), tr("Refresh")))
	return widget.Box(widget.Column(steps, alert, widget.Expanded(logs)).Gap(8).Stretch()).Pad(10, 0, 8, 0)
}

// helmValuesAlert says a chart will not render with the release's values,
// in the chart's own words, and opens the values with what it names in
// them to fill in.
func helmValuesAlert(m *Model, rel kubeapi.HelmRelease, p helmProblem) ggui.Widget {
	says := p.Says
	if len(says) > 320 {
		says = says[:320] + "…"
	}
	title := tr("The chart does not take these values")
	then := tr("Change the release's values, and helm runs again with them.")
	if len(p.Missing) > 0 {
		title = tr("The chart needs a value: %s", strings.Join(p.Missing, ", "))
		then = tr("Set it in the release's values, and helm runs again with them.")
	}
	if rel.Revision == 0 {
		then = tr("Nothing is installed yet.") + " " + then
	}
	alert := ui.Alert(title, says+"\n"+then).Destructive().Icon(icons.Alert)
	if !rel.ManagedByK3s {
		return alert
	}
	return widget.Row(
		widget.Expanded(alert),
		ui.Button(tr("Edit values…"), func(u ggui.UI) { m.FixHelmValues(u, rel, p.Missing) }).Size(ui.ButtonSmall).Leading(glyph(lucide.SlidersHorizontal, 14)),
	).Gap(10).Align(widget.AlignCenter)
}

// helmOldKubeAlert says a chart needs a newer Kubernetes than the cluster
// runs, and where that is changed.
func helmOldKubeAlert(m *Model, p helmProblem, version string) ggui.Widget {
	var text string
	switch {
	case version != "" && p.Needs != "":
		text = tr("The cluster runs Kubernetes %s, and the chart needs %s or newer: its resource definitions use validation rules an older API server does not know.", version, p.Needs)
	case version != "":
		text = tr("The cluster runs Kubernetes %s, and the chart needs a newer one: its resource definitions use validation rules this API server does not know.", version)
	case p.Needs != "":
		text = tr("The chart needs Kubernetes %s or newer: its resource definitions use validation rules an older API server does not know.", p.Needs)
	default:
		text = tr("The chart needs a newer Kubernetes than the cluster runs: its resource definitions use validation rules this API server does not know.")
	}
	text += " " + tr("Change the cluster's Kubernetes version, then install the chart again.")
	return widget.Row(
		widget.Expanded(ui.Alert(tr("This chart needs a newer Kubernetes"), text).Destructive().Icon(icons.Alert)),
		ui.Button(tr("Change version…"), m.OpenClusterVersion).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.ShipWheel, 14)),
	).Gap(10).Align(widget.AlignCenter)
}

// helmResources lists the objects a release's manifest makes.
func helmResources(m *Model, detail ggui.Readable[HelmDetailState]) ggui.Widget {
	return ggui.View(detail, func(s HelmDetailState) ggui.Widget {
		switch {
		case !s.Loaded:
			return widget.Box(widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Reading the release…")).Size(13)).Gap(8).Align(widget.AlignCenter)).Pad(8, 0)
		case len(s.Detail.Resources) == 0:
			text := tr("The release's manifest names no objects.")
			if !s.Detail.Found {
				text = tr("What a release makes is known once Helm has installed it.")
			}
			return widget.Box(ui.Caption(text).Size(13)).Pad(8, 0)
		}
		list := s.Detail.Resources
		more := 0
		if len(list) > helmResourcesShown {
			more = len(list) - helmResourcesShown
			list = list[:helmResourcesShown]
		}
		cols := []listCol{{flex: 1}, {flex: 2}, {flex: 1}}
		rows := []ggui.Widget{
			widget.Box(widget.Text(helmResourceCounts(s.Detail.Resources)).Size(12.5).Color(colorDim)).Pad(8, 0, 6, 0),
			widget.Box(widget.Row(widget.Expanded(listCells(cols, dimText(tr("Kind")), dimText(tr("Name")), dimText(tr("Namespace"))))).Align(widget.AlignCenter)).Height(28),
		}
		for _, r := range list {
			ns := r.Namespace
			if ns == "" {
				ns = "—"
			}
			rows = append(rows, lineRow(widget.Expanded(listCells(cols,
				widget.Text(r.Kind).Size(13).NoWrap().Ellipsis(),
				ui.OverflowTooltip(ui.Mono(r.Name).Size(12).NoWrap().Ellipsis()),
				widget.Text(ns).Size(13).Color(colorGray).NoWrap().Ellipsis(),
			))))
		}
		if more > 0 {
			rows = append(rows, widget.Box(ui.Caption(trn(more, "And %d more.", "And %d more.")).Size(12.5)).Pad(8, 0))
		}
		return widget.Column(rows...).Stretch()
	})
}

// helmValues shows the values a release was given over its chart's own:
// what Helm applied, or before it has what the HelmChart asks for.
func helmValues(m *Model, rel ggui.Readable[kubeapi.HelmRelease], detail ggui.Readable[HelmDetailState]) ggui.Widget {
	type shown struct {
		text    string
		applied bool
		managed bool
	}
	values := ggui.Derived(func(rd ggui.Read) shown {
		r, d := rd.Get(rel), rd.Get(detail).Detail
		if strings.TrimSpace(d.Values) != "" {
			return shown{d.Values, true, r.ManagedByK3s}
		}
		return shown{strings.TrimSpace(r.ValuesContent), false, r.ManagedByK3s}
	})
	return ggui.View(values, func(s shown) ggui.Widget {
		caption := tr("The values Helm applied over the chart's own.")
		if !s.applied {
			caption = tr("The values the HelmChart asks for over the chart's own.")
		}
		var actions []ggui.Widget
		if s.text != "" {
			text := s.text
			actions = append(actions, ui.Button(tr("Copy"), func(u ggui.UI) { m.Copy(u, text, tr("Values")) }).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Copy, 13)))
		}
		if s.managed {
			actions = append(actions, ui.Button(tr("Change…"), func(u ggui.UI) { m.OpenHelmUpgrade(u, u.Peek(rel)) }).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.SlidersHorizontal, 13)))
		}
		if s.text == "" {
			caption = tr("No values are set: the chart runs with its own.")
		}
		toolbar := widget.Row(append([]ggui.Widget{ui.Caption(caption).Size(12), widget.Spacer()}, actions...)...).Gap(8).Align(widget.AlignCenter)
		if s.text == "" {
			return widget.Box(toolbar).Pad(10, 0, 8, 0)
		}
		body := widget.Box(widget.Scroll(widget.Box(yamlText(s.text)).Pad(8, 10))).Radius(8).Fill(uitheme.Muted).Outline(1, colorBorder)
		return widget.Box(widget.Column(toolbar, widget.Expanded(body)).Gap(8).Stretch()).Pad(10, 0, 8, 0)
	})
}

// helmNotes shows what the chart says to its user once it is installed.
func helmNotes(detail ggui.Readable[HelmDetailState]) ggui.Widget {
	return ggui.View(ggui.Map(detail, func(s HelmDetailState) [2]string {
		state := "loaded"
		if !s.Loaded {
			state = ""
		}
		return [2]string{state, s.Detail.Notes}
	}), func(v [2]string) ggui.Widget {
		switch {
		case v[0] == "":
			return widget.Box(widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Reading the release…")).Size(13)).Gap(8).Align(widget.AlignCenter)).Pad(10, 0)
		case v[1] == "":
			return widget.Box(ui.Caption(tr("The chart wrote no notes, or is not installed yet.")).Size(13)).Pad(10, 0)
		}
		return widget.Box(widget.Box(widget.Scroll(
			widget.Box(ui.Mono(v[1]).Size(12).Selectable()).Pad(8, 10),
		)).Radius(8).Fill(uitheme.Muted).Outline(1, colorBorder)).Pad(10, 0, 8, 0)
	})
}
