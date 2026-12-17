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

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// unitListing is what the Sandboxes page lists, with each source's count.
type unitListing struct {
	rows   []unit
	counts map[string]unitCounts
}

// sandboxesPage lists everything that runs in a sandbox of its own in one
// table, whatever started it: the sandboxes made here, the Docker Engine's
// containers, the cluster's nodes, and the engines the app keeps for
// those. What runs in the cluster, its pods, is the Kubernetes page's. The chosen row's details come up in a sheet under the list.
func sandboxesPage(m *Model) ggui.Widget {
	listing := ggui.Derived(func(r ggui.Read) unitListing {
		rows, counts := listUnits(m.unitsQuery(r))
		return unitListing{rows: rows, counts: counts}
	}).WithEqual(nil)
	rows := ggui.Map(listing, func(l unitListing) []unit { return l.rows }).WithEqual(nil)

	// Which rows are ticked, for what is done to several at once: sandboxes
	// and containers, which start, stop and go.
	checked := newBulkSelection()
	// A node of the cluster has its arrow where a row's box is, so it is
	// not one of what Select all takes: its own actions start and stop it.
	tickable := func(u unit) bool { return (u.Kind == unitSandbox || u.Kind == unitContainer) && !u.Node && u.Ext == "" }
	checkedRows := ggui.Combine(rows, checked, func(rows []unit, sel map[string]bool) []unit {
		var out []unit
		for _, u := range rows {
			if tickable(u) && sel[u.key()] {
				out = append(out, u)
			}
		}
		return out
	}).WithEqual(nil)

	summary := ggui.Derived(func(r ggui.Read) string {
		c := sandboxCounts(r, m)
		if c.total == 0 {
			return ""
		}
		return tr("%d of %d running", c.running, c.total)
	})
	list := widget.Column(
		pageTitleBar(tr("Sandboxes"), summary,
			ui.Button(tr("New sandbox"), func(u ggui.UI) { m.NewSandbox(u, "") }).Size(ui.ButtonSmall).Leading(glyph(lucide.Plus, 14)),
		),
		unitsBar(m, listing),
		unitsBulkBar(m, checkedRows, func(u ggui.UI) { clearSelection(u, checked) }),
		unitsNotices(m),
		widget.Expanded(ggui.View(unitsStateOf(m, rows), func(s unitsState) ggui.Widget {
			switch s {
			case unitsNone:
				return widget.Center(ui.EmptyState(tr("No sandboxes"), tr("A sandbox runs one OCI image in its own unprivileged process. Create one, or open Docker or Kubernetes.")).
					Media(glyph(lucide.Box, 32).Color(colorGray)).
					Action(widget.Row(
						ui.Button(tr("New sandbox"), func(u ggui.UI) { m.NewSandbox(u, "") }).Leading(glyph(lucide.Plus, 16)),
						ui.Button("Docker", m.OpenDocker).Outline(),
					).Gap(8)))
			case unitsNoDocker:
				return widget.Center(dockerStarting(m, dockerGate()))
			case unitsNoKubernetes:
				stage := ggui.Map(m.PodsAccess, func(a PodsAccess) int { return int(a) })
				return widget.Center(ggui.View(gateOf(m, recipes.Kubernetes, stage), func(g engineGate) ggui.Widget { return engineNotRunning(m, g, kubeGateFor(KubePods)) }))
			case unitsFiltered:
				return widget.Center(widget.Column(
					ui.Caption(tr("No sandboxes match the current filter.")),
					ui.Button(tr("Clear filter"), func(u ggui.UI) {
						u.Set(m.Query, "")
						u.Set(m.SandboxStatus, "all")
						u.Set(m.Scope, ScopeAll)
					}).Outline().Size(ui.ButtonExtraSmall),
				).Gap(10).Align(widget.AlignCenter))
			}
			return unitsTable(m, rows, checked, tickable)
		})),
	).Stretch()

	// The details rise over the list's end, and a row opened while they are
	// down to their head brings them back up.
	open := ggui.Derived(func(r ggui.Read) bool { return m.openUnit(r) != "" })
	return sheetOverlay(m, list, unitSheet(m), open)
}

// The states of the Sandboxes page's list: nothing runs or is kept at
// all, the filter leaves nothing, or there are rows.
type unitsState int

const (
	unitsListed unitsState = iota
	unitsNone
	unitsFiltered
	unitsNoDocker     // Docker's rows are asked for and its engine does not run
	unitsNoKubernetes // Kubernetes's are and there is no cluster
)

func unitsStateOf(m *Model, rows ggui.Readable[[]unit]) ggui.Readable[unitsState] {
	return ggui.Derived(func(r ggui.Read) unitsState {
		if len(r.Get(rows)) > 0 {
			return unitsListed
		}
		switch scope := r.Get(m.Scope); {
		case scope == ScopeDocker && !r.Get(m.ContainersOpen):
			return unitsNoDocker
		case scope == ScopeKubernetes && !r.Get(m.PodsOpen):
			return unitsNoKubernetes
		}
		if len(r.Get(m.Specs)) == 0 && (!r.Get(m.ContainersOpen) || len(r.Get(m.DockerContainers).Items) == 0) {
			return unitsNone
		}
		return unitsFiltered
	})
}

// unitsNotices say, over the table, what keeps a source's rows from it
// while its engine runs: the sandbox engine has yet to answer, or did not.
func unitsNotices(m *Model) ggui.Widget {
	type notice struct {
		busy        bool
		title, text string
	}
	row := func(n notice) ggui.Widget {
		if n.title == "" {
			return ggui.Empty()
		}
		var mark ggui.Widget = widget.Box(dot(colorRed, 6)).Pad(3)
		if n.busy {
			mark = ui.Spinner().Size(12).Color(colorAmber)
		}
		return widget.Column(widget.Box(widget.Row(
			mark,
			widget.Text(n.title).Size(12).Weight(ggui.WeightMedium).NoWrap(),
			widget.Expanded(ui.Caption(n.text).Size(12).NoWrap().Ellipsis()),
		).Gap(8).Align(widget.AlignCenter)).Pad(7, 20), ui.Divider()).Stretch()
	}
	docker := ggui.Derived(func(r ggui.Read) notice {
		if s := r.Get(m.Scope); (s != ScopeAll && s != ScopeDocker) || !r.Get(m.ContainersOpen) {
			return notice{}
		}
		l := r.Get(m.DockerContainers)
		switch {
		case l.Err != "":
			return notice{title: tr("Could not reach the sandbox engine"), text: l.Err}
		case !l.Loaded:
			return notice{busy: true, title: tr("Loading containers…")}
		}
		return notice{}
	})
	return widget.Column(ggui.View(docker, row)).Stretch()
}

// unitsBar is the row over the table: the sources to list by, each with
// how many it has, and what narrows the list.
func unitsBar(m *Model, listing ggui.Readable[unitListing]) ggui.Widget {
	options := append([]string{ScopeAll}, scopes...)
	countOf := func(scope string) ggui.Readable[string] {
		return ggui.Map(listing, func(l unitListing) string {
			if scope != ScopeAll {
				return itoa(l.counts[scope].Total)
			}
			n := 0
			for _, c := range l.counts {
				n += c.Total
			}
			return itoa(n)
		})
	}
	tabs := make([]ui.TabPage, len(options))
	for i, scope := range options {
		tabs[i] = ui.Tab(scopeTitle(scope), nil).Header(tabHead(scopeTitle(scope), countOf(scope)))
	}
	scope := ggui.Bind(func(r ggui.Read) int { return max(slices.Index(options, r.Get(m.Scope)), 0) },
		func(u ggui.UI, i int) { u.Set(m.Scope, options[i]) })

	running := ggui.Bind(func(r ggui.Read) bool { return r.Get(m.SandboxStatus) == "running" }, func(u ggui.UI, on bool) {
		if on {
			u.Set(m.SandboxStatus, "running")
		} else {
			u.Set(m.SandboxStatus, "all")
		}
	})
	runningToggle := compactToggle(running, false, tr("Running only"), tr("Running only"), func(active bool) ggui.Widget {
		c := colorDim
		lbl := widget.Text(tr("Running")).Size(12).Color(colorGray).NoWrap()
		if active {
			c = colorGreen
			lbl = widget.Text(tr("Running")).Size(12).Weight(ggui.WeightMedium).Color(uitheme.Fg).NoWrap()
		}
		return widget.Row(dot(c, 6), lbl).Gap(6).Align(widget.AlignCenter)
	})
	groupToggle := compactToggle(m.GroupSources, true, tr("Group by source"), tr("Group by source"), func(active bool) ggui.Widget {
		c := colorGray
		if active {
			c = uitheme.Fg
		}
		return glyph(lucide.ListTree, 14).Color(c)
	})
	controls := widget.Row(
		quietFilterWidth(m.Query, 220, tr("Filter"), tr("Filter by name or image")),
		widget.Row(runningToggle, groupToggle).Gap(4).Align(widget.AlignCenter),
	).Gap(10).Align(widget.AlignCenter)
	return tabBar(
		ui.Tabs(scope, tabs...).Line().Name(tr("Source")),
		controls,
	)
}

// unitsBulkBar is what is done to the ticked rows together, while any is.
func unitsBulkBar(m *Model, checked ggui.Readable[[]unit], clear func(ggui.UI)) ggui.Widget {
	type picked struct {
		sandboxes  []string
		containers []dockerapi.Container
		canStart   bool
		canStop    bool
	}
	pick := ggui.Map(checked, func(rows []unit) picked {
		var p picked
		for _, u := range rows {
			if u.Kind == unitSandbox {
				p.sandboxes = append(p.sandboxes, u.Row.Spec.ID)
			} else {
				p.containers = append(p.containers, u.C)
			}
			if u.running() {
				p.canStop = true
			} else {
				p.canStart = true
			}
		}
		return p
	}).WithEqual(nil)
	count := ggui.Map(checked, func(rows []unit) int { return len(rows) })
	busy := ggui.Map(m.BusyOps, func(b map[string]bool) bool { return b["ctr:bulk"] })
	// Each kind is done with its own, and the ticks go once both are.
	both := func(u ggui.UI, sandboxes func(u ggui.UI, ids []string, done func(ggui.UI)), containers func(u ggui.UI, items []dockerapi.Container, done func(ggui.UI))) {
		p := u.Peek(pick)
		if len(p.sandboxes) > 0 {
			sandboxes(u, p.sandboxes, clear)
		}
		if len(p.containers) > 0 {
			containers(u, p.containers, clear)
		}
	}
	return ggui.If(ggui.Map(count, func(n int) bool { return n > 0 }), func() ggui.Widget {
		return widget.Box(bulkActionStrip(count, clear,
			ui.Button(tr("Start"), func(u ggui.UI) {
				both(u, m.BulkStartSandboxes, func(u ggui.UI, items []dockerapi.Container, done func(ggui.UI)) {
					m.BulkContainerAction(u, "start", items, done)
				})
			}).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Play, 13)).
				BindDisabled(ggui.Combine(pick, busy, func(p picked, busy bool) bool { return !p.canStart || busy })),
			ui.Button(tr("Stop"), func(u ggui.UI) {
				both(u, m.BulkStopSandboxes, func(u ggui.UI, items []dockerapi.Container, done func(ggui.UI)) {
					m.BulkContainerAction(u, "stop", items, done)
				})
			}).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Square, 13)).
				BindDisabled(ggui.Combine(pick, busy, func(p picked, busy bool) bool { return !p.canStop || busy })),
			ggui.If(ggui.Map(pick, func(p picked) bool { return len(p.sandboxes) > 0 }), func() ggui.Widget {
				return ui.Button(tr("Delete…"), func(u ggui.UI) { m.AskDeleteSandboxes(u, u.Peek(pick).sandboxes, clear) }).
					Destructive().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Trash, 13))
			}),
			ggui.If(ggui.Map(pick, func(p picked) bool { return len(p.containers) > 0 }), func() ggui.Widget {
				return ui.Button(tr("Remove…"), func(u ggui.UI) { m.AskRemoveContainers(u, u.Peek(pick).containers, clear) }).
					Destructive().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Trash, 13)).BindDisabled(busy)
			}),
		)).Pad(0, 12, 8, 16)
	})
}

// unitCols are the columns of the Sandboxes page's list: the name, the
// source, the image, the status, the ports, CPU, memory, the network and
// how long it has run, with room at the end for what is done to the row.
// The ones of a set width are as wide as what they hold, so that the name
// and the image, which share the rest, are not the ones cut short. As the
// window narrows the columns leave one at a time, the name last: the
// network, how long it has run, the ports, the image, then the source,
// which leaves the name, the status, CPU and memory at the least width.
var unitCols = []listCol{
	{flex: 1.65}, {width: 112, drop: 5}, {flex: 1, drop: 4}, {width: 124}, {width: 120, drop: 3},
	{width: 56, right: true}, {width: 76, right: true}, {width: 108, right: true, drop: 1}, {width: 64, drop: 2}, {width: 68},
}

// unitsTable is the list of what runs: one row each, whatever it is, in
// the same columns, with a source's rows under its head where the list is
// grouped and a node's pods under its sandbox.
func unitsTable(m *Model, rows ggui.Readable[[]unit], checked *ggui.StateValue[map[string]bool], tickable func(unit) bool) ggui.Widget {
	// A row keeps its key, and so its kind: a cell is built for the kind
	// its row has as it is made.
	sandboxOf := func(r ggui.Readable[unit]) ggui.Readable[Row] {
		return ggui.Map(r, func(u unit) Row { return u.Row }).WithEqual(Row.Equal)
	}
	containerOf := func(r ggui.Readable[unit]) ggui.Readable[dockerapi.Container] {
		return ggui.Map(r, func(u unit) dockerapi.Container { return u.C }).WithEqual(dockerapi.Container.Equal)
	}
	podOf := func(r ggui.Readable[unit]) ggui.Readable[kubeapi.Pod] {
		return ggui.Map(r, func(u unit) kubeapi.Pod { return u.P }).WithEqual(kubeapi.Pod.Equal)
	}
	usage := func(kind unitKind, r ggui.Readable[unit]) ggui.Readable[usageView] {
		switch kind {
		case unitContainer:
			return ggui.Combine(containerOf(r), m.ContainerUsage, func(c dockerapi.Container, all map[string]Usage) usageView {
				u, ok := all[c.ID]
				return usageOf(u, ok)
			})
		case unitPod:
			return ggui.Combine(podOf(r), m.PodUsage, func(p kubeapi.Pod, all map[string]PodUse) usageView {
				u, ok := all[p.Key()]
				return podUsageOf(u.Total, ok)
			})
		}
		return ggui.Combine(sandboxOf(r), m.SandboxUsage, func(r Row, all map[string]Usage) usageView {
			u, ok := all[r.Spec.ID]
			return usageOf(u, ok && r.State.Status.Active())
		})
	}
	// A figure, quiet where there is none.
	number := func(text ggui.Readable[string]) ggui.Widget {
		return ggui.View(text, func(s string) ggui.Widget {
			t := widget.Text(s).Size(13).NoWrap()
			if s == "—" || s == "" {
				return t.Color(colorDim)
			}
			return t
		})
	}
	status := func(kind unitKind, r ggui.Readable[unit]) ggui.Widget {
		switch kind {
		case unitContainer:
			return ggui.View(containerOf(r), containerStatusLabel)
		case unitPod:
			return ggui.View(podOf(r), podStatusLabel)
		}
		return ggui.View(ggui.Map(sandboxOf(r), func(r Row) sandbox.State { return r.State }), statusLabel)
	}
	ports := func(kind unitKind, r ggui.Readable[unit]) ggui.Readable[string] {
		switch kind {
		case unitContainer:
			return ggui.Map(containerOf(r), containerPortsSummary)
		case unitPod:
			return ggui.Map(podOf(r), func(p kubeapi.Pod) string {
				if t := podPortsText(p); t != "" {
					return t
				}
				return "—"
			})
		}
		return ggui.Map(sandboxOf(r), portsSummary)
	}
	// How long it has run, which only what runs has.
	uptimeOf := func(kind unitKind, r ggui.Readable[unit]) ggui.Readable[string] {
		switch kind {
		case unitContainer:
			return ggui.Map(containerOf(r), func(c dockerapi.Container) string { return dockerUptime(c) })
		case unitPod:
			return ggui.Combine(podOf(r), m.Now, func(p kubeapi.Pod, now time.Time) string {
				if p.Metadata.Created.IsZero() || p.Summarize().Status != "Running" {
					return "—"
				}
				return uptime(p.Metadata.Created, now)
			})
		}
		return ggui.Combine(sandboxOf(r), m.Now, func(r Row, now time.Time) string {
			if r.State.Status.Active() {
				return uptime(r.State.StartedAt, now)
			}
			return "—"
		})
	}

	visible := ggui.Map(rows, func(rows []unit) []unit {
		var out []unit
		for _, u := range rows {
			if tickable(u) {
				out = append(out, u)
			}
		}
		return out
	}).WithEqual(nil)
	ticks := selectCheckboxColumn(visible, checked, unit.key, unit.name, nil)

	// The arrow keys move between the rows, past the heads.
	nav := &rowNav{}
	step := func(key string) func(int) {
		return func(by int) {
			all := snapshot(rows)
			at := slices.IndexFunc(all, func(u unit) bool { return u.key() == key })
			for i := at + by; at >= 0 && i >= 0 && i < len(all); i += by {
				if all[i].Kind != unitHead {
					nav.claim = all[i].key()
					return
				}
			}
		}
	}

	head := func(title, key string, right bool) ggui.Widget {
		return sortHead(title, key, right, m.UnitSort, func(u ggui.UI) { m.ToggleUnitSort(u, key) })
	}
	heads := listHeadWidgets(listGutter, unitCols, ticks.Header,
		head(tr("Name"), UnitSortName, false),
		head(tr("Source"), UnitSortSource, false),
		head(tr("Image"), UnitSortImage, false),
		head(tr("Status"), UnitSortStatus, false),
		head(tr("Ports"), UnitSortPorts, false),
		head(tr("CPU"), UnitSortCPU, true),
		head(tr("Memory"), UnitSortMemory, true),
		head(tr("Network"), UnitSortNetwork, true),
		head(tr("Uptime"), UnitSortUptime, false),
		dimText(""),
	)

	list := widget.EachKeyed(rows, unit.key, func(_ ggui.Build, _ string, it ggui.Source[unit]) ggui.Widget {
		r, u := it, snapshot(it)
		key := u.key()
		if u.Kind == unitHead {
			first := ggui.Map(rows, func(rows []unit) bool { return len(rows) > 0 && rows[0].key() == key })
			return unitHeadRow(m, r, first)
		}
		if u.Kind == unitProject {
			return unitProjectRow(m, r).Nav(nav, key, step(key))
		}
		cells := listCells(unitCols,
			unitName(m, r),
			quietText(ggui.Map(r, unit.source)),
			quietText(ggui.Map(r, unit.image)),
			status(u.Kind, r),
			quietText(ports(u.Kind, r)),
			number(ggui.Map(usage(u.Kind, r), func(v usageView) string { return v.CPU })),
			number(ggui.Map(usage(u.Kind, r), func(v usageView) string { return v.Mem })),
			number(ggui.Map(usage(u.Kind, r), func(v usageView) string { return v.NetShort })),
			quietText(uptimeOf(u.Kind, r)),
		)
		row := listRow(u.name(), cells, func(u ggui.UI) { m.OpenUnit(u, key) }).
			Named(ggui.Map(r, unit.name)).
			Selected(ggui.Derived(func(r ggui.Read) bool { return m.openUnit(r) == key })).
			Actions(unitActions(m, u.Kind, r)).
			Nav(nav, key, step(key))
		if tickable(u) {
			row.Lead(ticks.Cell(r))
		}
		return row
	}).Stretch()

	return widget.Column(
		widget.Box(heads).Pad(0, pageSide),
		widget.Expanded(widget.Scroll(widget.Box(list).Pad(2, pageSide, 16, pageSide))),
	).Stretch()
}

// dockerUptime is how long a container has run, from what the engine says
// of it: "Up 2 hours (healthy)" is 2h. One that does not run has none.
func dockerUptime(c dockerapi.Container) string {
	rest, ok := strings.CutPrefix(c.Status, "Up ")
	if !ok || c.State != "running" {
		return "—"
	}
	if at := strings.Index(rest, " ("); at >= 0 {
		rest = rest[:at]
	}
	switch rest {
	case "Less than a second":
		return "1s"
	case "About a minute":
		return "1m"
	case "About an hour":
		return "1h"
	}
	n, unit, ok := strings.Cut(rest, " ")
	if !ok {
		return rest
	}
	switch strings.TrimSuffix(unit, "s") {
	case "second":
		return n + "s"
	case "minute":
		return n + "m"
	case "hour":
		return n + "h"
	case "day":
		return n + "d"
	case "week":
		return n + "w"
	case "month":
		return n + "mo"
	case "year":
		return n + "y"
	}
	return rest
}

// foldArrow is the arrow that folds what is under a row away: down while
// it shows, right while it is folded.
func foldArrow(folded ggui.Readable[bool], name func(folded bool) string, toggle func(ggui.UI)) ggui.Widget {
	return ggui.View(folded, func(folded bool) ggui.Widget {
		g := lucide.ChevronDown
		if folded {
			g = lucide.ChevronRight
		}
		return ui.ButtonWith(glyph(g, 13).Color(colorGray), toggle).Name(name(folded)).Size(ui.ButtonIconExtraSmall).Ghost()
	})
}

func scopeIcon(scope string, size float64) ggui.Widget {
	switch scope {
	case ScopeStandalone:
		return gvxLogo(size)
	case ScopeDocker:
		return glyph(dockerIcon, size).Color(colorGray)
	case ScopeKubernetes:
		return glyph(lucide.ShipWheel, size).Color(colorGray)
	case ScopeSystem:
		return glyph(lucide.Cpu, size).Color(colorGray)
	default:
		return glyph(lucide.Box, size).Color(colorGray)
	}
}

func unitIcon(u unit) *icons.Glyph {
	switch u.Kind {
	case unitContainer:
		return lucide.Container
	case unitPod:
		return lucide.Hexagon
	}
	if u.Node {
		return lucide.Server
	}
	if u.Ext != "" {
		return lucide.Puzzle
	}
	if u.Row.Spec.Recipe == recipes.Registry {
		return lucide.Warehouse
	}
	return lucide.Box
}

// unitHeadRow is a source's head: its name and how many it has, with the
// arrow that folds its rows away. A line parts it from the source before.
func unitHeadRow(m *Model, r ggui.Readable[unit], first ggui.Readable[bool]) ggui.Widget {
	scope := snapshot(r).Scope
	folded := ggui.Map(r, func(u unit) bool { return u.Folded })
	arrow := foldArrow(folded, func(folded bool) string {
		if folded {
			return tr("Unfold %s", scopeTitle(scope))
		}
		return tr("Fold %s", scopeTitle(scope))
	}, func(u ggui.UI) { m.ToggleSource(u, scope) })
	count := ggui.View(ggui.Map(r, func(u unit) [2]int { return [2]int{u.Running, u.Total} }), func(n [2]int) ggui.Widget {
		return tip(dimText(itoa(n[1])), tr("%d of %d running", n[0], n[1]))
	})
	row := listRow(scopeTitle(scope), widget.Row(
		scopeIcon(scope, 15),
		widget.Text(scopeTitle(scope)).Size(13).Weight(ggui.WeightSemibold).NoWrap(),
		count,
	).Gap(8).Align(widget.AlignCenter), func(u ggui.UI) { m.ToggleSource(u, scope) }).
		Height(groupHeadH).Lead(arrow)
	line := ggui.View(first, func(first bool) ggui.Widget {
		if first {
			return widget.EmptyBox().Height(4)
		}
		return widget.Box(hairline()).Pad(6, 0, 4, 0)
	})
	return widget.Column(line, row).Stretch()
}

// unitProjectRow is a Compose project among the rows: its name and what
// its containers come to together, with the arrow that folds them away
// under it and what is done to them all at its end.
func unitProjectRow(m *Model, r ggui.Readable[unit]) *listRowWidget {
	u := snapshot(r)
	project, key := u.Project, u.key()
	members := ggui.Map(r, func(u unit) []dockerapi.Container { return u.Members }).
		WithEqual(func(a, b []dockerapi.Container) bool { return slices.EqualFunc(a, b, dockerapi.Container.Equal) })
	arrow := foldArrow(ggui.Map(r, func(u unit) bool { return u.Folded }), func(folded bool) string {
		if folded {
			return tr("Unfold %s", project)
		}
		return tr("Fold %s", project)
	}, func(uc ggui.UI) { m.ToggleSource(uc, key) })
	usage := ggui.Combine(members, m.ContainerUsage, func(list []dockerapi.Container, all map[string]Usage) usageView {
		return usageOf(projectUsage(list, all))
	})
	number := func(text ggui.Readable[string]) ggui.Widget {
		return ggui.View(text, func(s string) ggui.Widget {
			t := widget.Text(s).Size(13).NoWrap()
			if s == "—" || s == "" {
				return t.Color(colorDim)
			}
			return t
		})
	}
	cells := listCells(unitCols,
		widget.Row(
			glyph(lucide.Boxes, 14).Color(colorGray),
			widget.EmptyBox().Width(7),
			widget.Flexible(ui.OverflowTooltip(widget.Text(project).Size(13).Weight(ggui.WeightSemibold).NoWrap().Ellipsis())),
		).Align(widget.AlignCenter),
		quietText(ggui.Map(r, unit.source)),
		// It runs no image of its own; how many it holds its status says.
		nil,
		ggui.View(members, projectStatusLabel),
		dimText("—").Size(13),
		number(ggui.Map(usage, func(v usageView) string { return v.CPU })),
		number(ggui.Map(usage, func(v usageView) string { return v.Mem })),
		number(ggui.Map(usage, func(v usageView) string { return v.NetShort })),
		dimText("—").Size(13),
	)
	type state struct {
		members []dockerapi.Container
		busy    bool
	}
	actions := ggui.View(ggui.Derived(func(r ggui.Read) state {
		return state{r.Get(members), r.Get(m.BusyOps)["proj:"+project]}
	}).WithEqual(func(a, b state) bool {
		return a.busy == b.busy && slices.EqualFunc(a.members, b.members, dockerapi.Container.Equal)
	}), func(s state) ggui.Widget {
		row := containerRow{Project: project, Head: true, Members: s.members}
		return widget.Row(projectQuickAction(m, row, s.busy), projectMenu(m, row)).Gap(2)
	})
	return listRow(tr("Compose project %s", project), cells, func(uc ggui.UI) { m.ToggleSource(uc, key) }).
		Lead(arrow).
		Actions(actions)
}

// unitName is the first cell of a row: its name, set in under what holds
// it, and what there is to mark about it.
func unitName(m *Model, r ggui.Readable[unit]) ggui.Widget {
	u := snapshot(r)
	name := widget.TextOf(ggui.Map(r, unit.name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
	ic := colorGray
	if u.Kind == unitPod {
		ic = colorDim
	}
	cells := []ggui.Widget{
		widget.EmptyBox().Width(float64(u.Depth) * 18),
		glyph(unitIcon(u), 14).Color(ic),
		widget.EmptyBox().Width(7),
		widget.Flexible(name),
	}
	switch {
	case u.Kind == unitContainer:
		// How the engine runs it, where that is not the usual way.
		ctr := ggui.Map(r, func(u unit) dockerapi.Container { return u.C }).WithEqual(dockerapi.Container.Equal)
		runtime := ggui.Derived(func(r ggui.Read) runtimeBadgeView {
			return containerRuntimeBadgeView(r.Get(ctr), r.Get(m.EngineContainerRuntimes))
		})
		cells = append(cells, widget.EmptyBox().Width(6), ggui.View(runtime, func(v runtimeBadgeView) ggui.Widget { return containerRuntimeBadges(v, true) }))
	case u.Node:
		// How many pods are on it, which leads to them: they are the
		// Kubernetes page's.
		type pods struct {
			n    int
			node string
		}
		cells = append(cells, widget.EmptyBox().Width(8), ggui.View(ggui.Map(r, func(u unit) pods { return pods{u.Pods, u.NodeName} }), func(p pods) ggui.Widget {
			if p.n == 0 {
				return ggui.Empty()
			}
			// A word, not a button: the cell has room for no more.
			return tip(widget.Tap(widget.Text(trn(p.n, "%d pod", "%d pods")).Size(12).Color(colorDim).NoWrap(), func(u ggui.UI) { m.ShowNodePods(u, p.node) }).
				Cursor(ggui.CursorShapePointer), tr("Show the pods on this node"))
		}))
	}
	// What does not fit ends at the cell's edge, not over the next column.
	return widget.Box(widget.Row(cells...).Align(widget.AlignCenter)).Clip()
}

// unitActions is the end of a row: the one thing most often done to it,
// and the rest in a menu.
func unitActions(m *Model, kind unitKind, r ggui.Readable[unit]) ggui.Widget {
	switch kind {
	case unitContainer:
		type state struct {
			c    dockerapi.Container
			busy bool
		}
		st := ggui.Combine(r, m.BusyOps, func(u unit, busy map[string]bool) state { return state{u.C, busy["ctr:"+u.C.ID]} })
		return ggui.View(st.WithEqual(func(a, b state) bool { return a.busy == b.busy && a.c.Equal(b.c) }), func(s state) ggui.Widget {
			return widget.Row(containerQuickAction(m, s.c, s.busy), containerMenu(m, s.c)).Gap(2)
		})
	case unitPod:
		return ggui.View(ggui.Map(r, func(u unit) kubeapi.Pod { return u.P }).WithEqual(kubeapi.Pod.Equal), func(p kubeapi.Pod) ggui.Widget {
			return widget.Row(podMenu(m, p))
		})
	}
	if id := snapshot(r).Ext; id != "" {
		// An extension's sandbox is not the user's to stop or change here:
		// what is done to it is done to the extension.
		return widget.Row(tip(iconButton(lucide.Settings, tr("Manage extensions"), func(u ggui.UI) { m.Go(u, PageExtensions) }), tr("Manage extensions")))
	}
	return ggui.View(ggui.Map(r, func(u unit) Row { return u.Row }).WithEqual(Row.Equal), func(r Row) ggui.Widget {
		return widget.Row(sandboxQuickAction(m, r), rowMenu(m, r)).Gap(2)
	})
}

// sandboxQuickAction starts a stopped sandbox, resumes a paused one, and
// stops a running one.
func sandboxQuickAction(m *Model, r Row) ggui.Widget {
	id, name := r.Spec.ID, r.Spec.Name
	switch {
	case r.State.Status.Active() && r.State.Paused:
		return tip(iconButton(lucide.Play, tr("Resume %s", name), func(u ggui.UI) { m.ResumeSandbox(u, id) }), tr("Resume"))
	case r.State.Status.Active():
		return tip(iconButton(lucide.Square, tr("Stop %s", name), func(u ggui.UI) { m.StopSandbox(u, id) }).
			Disabled(r.State.Status == sandbox.Stopping), tr("Stop"))
	}
	return tip(iconButton(lucide.Play, tr("Start %s", name), func(u ggui.UI) { m.StartSandbox(u, id) }), tr("Start"))
}

// ---- Sheet --------------------------------------------------------------

// unitSheet is the chosen row's details, over the list's end: a sandbox's
// or a container's, as the page says. While the sheet goes down it
// keeps the kind it showed.
func unitSheet(m *Model) ggui.Widget {
	last := PageSandboxes
	kind := ggui.Derived(func(r ggui.Read) string {
		if !r.Get(m.SheetOpen) {
			return last
		}
		last = PageSandboxes
		if r.Get(m.Page) == PageContainers {
			last = PageContainers
		}
		return last
	})
	return ggui.View(kind, func(p string) ggui.Widget {
		if p == PageContainers {
			return containerDetail(m)
		}
		return sandboxDetail(m)
	})
}

// sheetHeadHeight is the height of the sheet's head: all that shows of it
// when it is down to its head.
const sheetHeadHeight = sheetPeekH - sheetGripH

// sheetFrame lays a row's details out in the sheet: its head in a line
// with the sheet's own controls at the end, what there is to say under it,
// and its tabs in the rest.
func sheetFrame(m *Model, header, tabs ggui.Widget, under ...ggui.Widget) ggui.Widget {
	return sheetFrameWith(m, m.CloseSheet, header, tabs, under...)
}

// sheetFrameWith is sheetFrame for a sheet that closes its own way.
func sheetFrameWith(m *Model, closeSheet func(ggui.UI), header, tabs ggui.Widget, under ...ggui.Widget) ggui.Widget {
	size := ggui.View(ggui.Map(m.SheetSize, func(s int) bool { return s == SheetFull }), func(full bool) ggui.Widget {
		if full {
			return tip(iconButton(lucide.ChevronDown, tr("Make the details smaller"), func(u ggui.UI) { u.Set(m.SheetSize, SheetHalf) }), tr("Smaller"))
		}
		return tip(iconButton(lucide.ChevronUp, tr("Make the details taller"), func(u ggui.UI) { u.Set(m.SheetSize, SheetFull) }), tr("Full height"))
	})
	controls := widget.Row(
		size,
		tip(iconButton(lucide.X, tr("Close the details"), closeSheet), tr("Close")),
	).Gap(2)
	parts := []ggui.Widget{
		widget.Box(widget.Row(widget.Expanded(header), controls).Gap(8).Align(widget.AlignCenter)).
			Pad(0, 14, 0, pageSide).Height(sheetHeadHeight),
	}
	for _, w := range under {
		parts = append(parts, widget.Box(w).Pad(0, pageSide))
	}
	parts = append(parts, widget.Expanded(widget.Box(headTabs(tabs)).Pad(0, pageSide, 0, pageSide)))
	return widget.Column(parts...).Stretch()
}

// sheetHead is the head of a row's details: its name and its state, what
// there is to say of it in a line, and what is done to it.
func sheetHead(title string, state, meta ggui.Widget, actions ...ggui.Widget) ggui.Widget {
	cells := []ggui.Widget{
		widget.Flexible(widget.Text(title).Size(14).Weight(ggui.WeightSemibold).NoWrap().Ellipsis()),
		state,
		widget.Expanded(meta),
	}
	for _, a := range actions {
		if b, ok := a.(*ui.ButtonWidget); ok {
			a = b.Size(ui.ButtonSmall)
		}
		cells = append(cells, a)
	}
	return widget.Row(cells...).Gap(12).Align(widget.AlignCenter)
}

// sheetScroll lets a tab of the sheet that is taller than the sheet
// scroll in it.
func sheetScroll(content ggui.Widget) ggui.Widget {
	return widget.Scroll(widget.Padding(content, 6, 4, 20, 0))
}
