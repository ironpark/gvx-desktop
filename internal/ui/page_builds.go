package ui

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/buildhist"
	"github.com/ironpark/gvx-desktop/internal/engine"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// The Builds page lists what the app's builder built, the newest first.
// The chosen build's details come up in a sheet under the list: where its
// time went, its output step by step, its trace as a waterfall, and the
// file it was built from.

// ---- Words --------------------------------------------------------------

// buildDuration is a length of time as a build tells it: tenths under a
// minute, and whole seconds and minutes over one.
func buildDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "0s"
	case d < time.Second:
		return fmt.Sprintf("%dms", max(1, d.Milliseconds()))
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

func buildStateText(s buildhist.State) string {
	switch s {
	case buildhist.Running:
		return tr("Running")
	case buildhist.Completed:
		return tr("Completed")
	case buildhist.Canceled:
		return tr("Canceled")
	}
	return tr("Failed")
}

func buildStateColor(s buildhist.State) color.Color {
	switch s {
	case buildhist.Running:
		return colorBlue
	case buildhist.Completed:
		return colorGreen
	case buildhist.Failed:
		return colorRed
	}
	return colorGray
}

// buildStateMark is the sign of a build's state: an icon of its own for
// each, so that the color is not all that tells them apart.
func buildStateMark(s buildhist.State, size float64) ggui.Widget {
	switch s {
	case buildhist.Running:
		return ui.Spinner().Size(size).Color(colorBlue)
	case buildhist.Completed:
		return glyph(lucide.CircleCheck, size).Color(colorGreen)
	case buildhist.Canceled:
		return glyph(lucide.CircleSlash, size).Color(colorGray)
	}
	return glyph(lucide.CircleX, size).Color(colorRed)
}

func buildStateLabel(s buildhist.State) ggui.Widget {
	return widget.Row(
		buildStateMark(s, 13),
		widget.Text(buildStateText(s)).Size(12).Color(stateTextColor(buildStateColor(s))).NoWrap(),
	).Gap(6).Align(widget.AlignCenter)
}

func kindText(k buildhist.StepKind) string {
	switch k {
	case buildhist.KindTransfer:
		return tr("Local file transfers")
	case buildhist.KindPull:
		return tr("Image pulls")
	case buildhist.KindExec:
		return tr("Commands")
	case buildhist.KindFile:
		return tr("File operations")
	case buildhist.KindExport:
		return tr("Export")
	}
	return tr("Other")
}

// kindColor is the color of a kind of step in a chart: each kind has its
// own always, and what is none of them is gray.
func kindColor(k buildhist.StepKind) color.Color {
	if int(k) < len(colorSeries) {
		return colorSeries[k]
	}
	return colorDim
}

// serviceColor is the color of the spans a program made: the client's,
// the daemon's, and any other's.
func serviceColor(service string) color.Color {
	switch service {
	case "buildx":
		return colorSeries[0]
	case "buildkitd":
		return colorSeries[1]
	}
	return colorSeries[2]
}

// ---- The page -----------------------------------------------------------

type buildsList int

const (
	buildsRows     buildsList = iota
	buildsNoEngine            // the app runs no builder
	buildsNone                // it built nothing yet
	buildsNoneActive
	buildsFiltered
)

func buildsPage(m *Model) ggui.Widget {
	rows := ggui.Derived(func(rd ggui.Read) []buildhist.Record {
		active, query := rd.Get(m.BuildsActive), rd.Get(m.BuildQuery)
		var out []buildhist.Record
		for _, r := range rd.Get(m.Builds) {
			if (!active || r.State() == buildhist.Running) && buildMatches(r, query) {
				out = append(out, r)
			}
		}
		return out
	}).WithEqual(buildsEqual)
	state := ggui.Derived(func(r ggui.Read) buildsList {
		r.Get(m.SandboxEngineStatus) // the builder comes with the engine
		all := r.Get(m.Builds)
		switch {
		case len(r.Get(rows)) > 0:
			return buildsRows
		case len(all) == 0 && !m.HasBuilder():
			return buildsNoEngine
		case len(all) == 0:
			return buildsNone
		case strings.TrimSpace(r.Get(m.BuildQuery)) != "":
			return buildsFiltered
		}
		return buildsNoneActive
	})
	summary := ggui.Map(m.Builds, func(recs []buildhist.Record) string {
		if len(recs) == 0 {
			return ""
		}
		return trn(len(recs), "%d build", "%d builds")
	})
	type chip struct {
		status string
		live   bool
	}
	st := ggui.Derived(func(r ggui.Read) chip { return chip{r.Get(m.BuilderState).Status, r.Get(m.BuildsLive)} })
	builder := ggui.View(st, func(c chip) ggui.Widget {
		col, text, hint := colorGray, tr("Builder idle"), tr("The builder runs while something builds and stops when it has been idle a while. The list is what was last read of it.")
		switch c.status {
		case engine.BuilderRunning:
			col, text, hint = colorGreen, tr("Builder running"), tr("The list follows the builder as it builds.")
		case engine.BuilderStarting:
			col, text, hint = colorAmber, tr("Builder starting"), tr("The builder is starting.")
		}
		return tip(widget.Row(stateDot(col), widget.Text(text).Size(12).Color(colorGray).NoWrap()).Gap(7).Align(widget.AlignCenter), hint)
	})
	hasBuilder := ggui.Derived(func(r ggui.Read) bool { r.Get(m.SandboxEngineStatus); return m.HasBuilder() && !m.Offline })
	list := widget.Column(
		pageTitleBar(tr("Builds"), summary,
			ggui.If(hasBuilder, func() ggui.Widget {
				return widget.Row(builder, builderWake(m)).Gap(10).Align(widget.AlignCenter)
			}),
		),
		buildsBar(m),
		ggui.View(m.BuildsErr, func(err string) ggui.Widget {
			if err == "" {
				return ggui.Empty()
			}
			return widget.Box(noticeStrip(colorAmber, tr("The build history is not following the builder"), err)).Pad(0, pageSide)
		}),
		widget.Expanded(ggui.View(state, func(s buildsList) ggui.Widget {
			switch s {
			case buildsNoEngine:
				return widget.Center(ui.EmptyState(tr("No builder"), tr("Builds show here when the app's own Docker engine runs them. It is turned on in Settings.")).
					Media(glyph(lucide.Hammer, 32).Color(colorGray)).
					Action(ui.Button(tr("Open Settings"), func(u ggui.UI) { m.GoSettings(u, SettingsDocker) }).Outline()))
			case buildsNone:
				return widget.Center(ui.EmptyState(tr("No builds yet"), tr("Run docker build against this engine. Each build shows here with its steps, its logs and its trace.")).
					Media(glyph(lucide.Hammer, 32).Color(colorGray)).
					Action(builderWake(m)))
			case buildsFiltered:
				return widget.Center(widget.Column(
					ui.Caption(tr("No builds match the filter.")),
					ui.Button(tr("Clear filter"), func(u ggui.UI) { u.Set(m.BuildQuery, "") }).Outline().Size(ui.ButtonExtraSmall),
				).Gap(10).Align(widget.AlignCenter))
			case buildsNoneActive:
				return widget.Center(ui.Caption(tr("No build is running.")))
			}
			return buildsTable(m, rows)
		})),
	).Stretch()
	open := ggui.Map(m.BuildOpen, func(ref string) bool { return ref != "" })
	return sheetOverlay(m, list, buildSheet(m), open)
}

// builderWake starts the builder to read its history, while it is idle
// and is not all that was read already.
func builderWake(m *Model) ggui.Widget {
	type wake struct{ idle, waking, live bool }
	st := ggui.Derived(func(r ggui.Read) wake {
		return wake{r.Get(m.BuilderState).Status == engine.BuilderIdle, r.Get(m.BuilderWaking), r.Get(m.BuildsLive)}
	})
	return ggui.View(st, func(w wake) ggui.Widget {
		switch {
		case w.waking:
			return widget.Row(ui.Spinner().Size(12), ui.Caption(tr("Starting the builder…")).Size(12)).Gap(8).Align(widget.AlignCenter)
		case w.idle && !w.live:
			return ui.Button(tr("Start builder"), m.WakeBuilder).Outline().Size(ui.ButtonSmall)
		}
		return ggui.Empty()
	})
}

// buildsBar is the line over the list: all the builds or the running
// ones, what the builder does, and the filter.
func buildsBar(m *Model) ggui.Widget {
	count := func(active bool) ggui.Readable[string] {
		if active {
			return ggui.Map(m.ActiveBuilds, itoa)
		}
		return ggui.Map(m.Builds, func(recs []buildhist.Record) string { return itoa(len(recs)) })
	}
	tab := ggui.Bind(func(r ggui.Read) int {
		if r.Get(m.BuildsActive) {
			return 1
		}
		return 0
	}, func(u ggui.UI, i int) { u.Set(m.BuildsActive, i == 1) })
	tabs := ui.Tabs(tab,
		ui.Tab(tr("History"), nil).Header(tabHead(tr("History"), count(false))),
		ui.Tab(tr("Active"), nil).Header(tabHead(tr("Active"), count(true))),
	).Line().Name(tr("Builds"))

	return tabBar(tabs,
		quietFilterWidth(m.BuildQuery, 220, tr("Filter"), tr("Filter builds")),
		compactToggle(m.BuildsGrouped, true, tr("Group Compose builds"), tr("Group Compose builds"), func(active bool) ggui.Widget {
			c := colorGray
			if active {
				c = uitheme.Fg
			}
			return glyph(lucide.ListTree, 14).Color(c)
		}),
	)
}

var buildCols = []listCol{
	{flex: 1},                // name
	{width: 104},             // status
	{width: 78, right: true}, // duration
	{width: 136},             // cached steps
	{width: 104},             // platform
	{width: 104},             // created
	{width: 34},              // what is done to it
}

// buildGutter is the room at the start of the list's rows, for the arrow
// of a Compose run's head.
const buildGutter = 26.0

// composeWindow is how far apart the builds of one Compose run start, at
// most: Compose starts all of its services' builds together.
const composeWindow = 3 * time.Second

// buildLine is a row of the list: a build, or the head of the builds one
// Compose run made, which are then set in under it.
type buildLine struct {
	Key    string
	Rec    buildhist.Record   // the build of a row
	Run    []buildhist.Record // the builds of a head, by service
	Folded bool
	Child  bool
}

func (l buildLine) head() bool { return len(l.Run) > 0 }

func buildLinesEqual(a, b []buildLine) bool {
	return slices.EqualFunc(a, b, func(a, b buildLine) bool {
		return a.Key == b.Key && a.Folded == b.Folded && a.Child == b.Child && a.Rec.Same(b.Rec) && buildsEqual(a.Run, b.Run)
	})
}

// groupBuilds lays the builds out as the list's rows. Grouped, the builds
// of one run of Compose, which are of one project and start together, go
// under a head that folds them away; a run of one build is a row as any.
func groupBuilds(recs []buildhist.Record, grouped bool, folded map[string]bool) []buildLine {
	out := make([]buildLine, 0, len(recs))
	if !grouped {
		for _, r := range recs {
			out = append(out, buildLine{Key: r.Ref, Rec: r})
		}
		return out
	}
	type run struct {
		first time.Time
		recs  []buildhist.Record
	}
	var runs []*run
	of := make([]int, len(recs))
	last := map[string]int{} // the run a project's builds are being added to
	for i, r := range recs {
		of[i] = -1
		project, _ := r.Compose()
		if project == "" {
			continue
		}
		if at, ok := last[project]; ok && runs[at].first.Sub(r.CreatedAt).Abs() <= composeWindow {
			runs[at].recs = append(runs[at].recs, r)
			of[i] = at
			continue
		}
		runs = append(runs, &run{first: r.CreatedAt, recs: []buildhist.Record{r}})
		last[project] = len(runs) - 1
		of[i] = len(runs) - 1
	}
	shown := make([]bool, len(runs))
	for i, r := range recs {
		at := of[i]
		if at < 0 || len(runs[at].recs) < 2 {
			out = append(out, buildLine{Key: r.Ref, Rec: r})
			continue
		}
		if shown[at] {
			continue
		}
		shown[at] = true
		members := slices.Clone(runs[at].recs)
		slices.SortStableFunc(members, func(a, b buildhist.Record) int {
			_, sa := a.Compose()
			_, sb := b.Compose()
			return strings.Compare(sa, sb)
		})
		// The head is named by the build of the run with the least ref, so
		// that it keeps its name, and stays folded, as the run's builds come.
		least := members[0].Ref
		for _, m := range members {
			least = min(least, m.Ref)
		}
		project, _ := r.Compose()
		key := "compose:" + project + ":" + least
		out = append(out, buildLine{Key: key, Run: members, Folded: folded[key]})
		if !folded[key] {
			for _, m := range members {
				out = append(out, buildLine{Key: m.Ref, Rec: m, Child: true})
			}
		}
	}
	return out
}

// runState is the state of a Compose run: it runs while any of its builds
// does, and has failed if any of them has.
func runState(recs []buildhist.Record) buildhist.State {
	state := buildhist.Completed
	for _, r := range recs {
		switch s := r.State(); {
		case s == buildhist.Running:
			return buildhist.Running
		case s == buildhist.Failed:
			state = buildhist.Failed
		case s == buildhist.Canceled && state == buildhist.Completed:
			state = buildhist.Canceled
		}
	}
	return state
}

// runRecord is the builds of a Compose run told as one: from the first
// of them to start to the last to end, with the steps of all.
func runRecord(recs []buildhist.Record) buildhist.Record {
	var all buildhist.Record
	running := false
	for i, r := range recs {
		if i == 0 || r.CreatedAt.Before(all.CreatedAt) {
			all.CreatedAt = r.CreatedAt
		}
		if r.CompletedAt.IsZero() {
			running = true
		} else if r.CompletedAt.After(all.CompletedAt) {
			all.CompletedAt = r.CompletedAt
		}
		all.TotalSteps += r.TotalSteps
		all.CachedSteps += r.CachedSteps
		all.Warnings += r.Warnings
	}
	if running {
		all.CompletedAt = time.Time{}
	}
	return all
}

func buildsTable(m *Model, rows ggui.Readable[[]buildhist.Record]) ggui.Widget {
	lines := ggui.Derived(func(r ggui.Read) []buildLine {
		return groupBuilds(r.Get(rows), r.Get(m.BuildsGrouped), r.Get(m.BuildFolded))
	}).WithEqual(buildLinesEqual)
	list := widget.EachKeyed(lines, func(l buildLine) string { return l.Key }, func(_ ggui.Build, _ string, it ggui.Source[buildLine]) ggui.Widget {
		one := func(a, b buildLine) bool { return buildLinesEqual([]buildLine{a}, []buildLine{b}) }
		return ggui.View(ggui.Map(it, func(l buildLine) buildLine { return l }).WithEqual(one), func(l buildLine) ggui.Widget {
			if l.head() {
				return buildRunRow(m, l)
			}
			return buildRow(m, l)
		})
	}).Stretch()
	heads := listHeadsAt(buildGutter, buildCols, nil, tr("Name"), tr("Status"), tr("Duration"), tr("Cached steps"), tr("Platform"), tr("Created"), "")
	return widget.Column(
		widget.Box(heads).Pad(0, pageSide),
		widget.Expanded(widget.Scroll(widget.Padding(list, 2, pageSide, 24, pageSide))),
	).Stretch()
}

// warningsMark counts a build's warnings, where it has any.
func warningsMark(n int) ggui.Widget {
	return tip(widget.Row(glyph(lucide.TriangleExclamationPoint, 12).Color(colorAmber), dimText(itoa(n))).Gap(3).Align(widget.AlignCenter),
		trn(n, "%d warning", "%d warnings"))
}

// buildRow is the row of one build. Under the head of a Compose run it is
// set in, and says which of the project's services it built.
func buildRow(m *Model, l buildLine) ggui.Widget {
	r := l.Rec
	ref, name := r.Ref, r.Name()
	sub := r.Target()
	if sub == "" && r.Dockerfile() != "Dockerfile" && !strings.HasSuffix(name, r.Dockerfile()) {
		sub = r.Dockerfile()
	}
	if project, service := r.Compose(); project != "" {
		switch {
		case l.Child:
			sub = service
		case sub == "":
			sub = "Compose · " + project
		}
	}
	var nameCell []ggui.Widget
	if l.Child {
		nameCell = append(nameCell, widget.EmptyBox().Width(14))
	}
	nameCell = append(nameCell, buildStateMark(r.State(), 14), widget.Shrinkable(widget.Text(name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()))
	if sub != "" {
		nameCell = append(nameCell, widget.Shrinkable(dimText(sub)))
	}
	if r.Warnings > 0 {
		nameCell = append(nameCell, warningsMark(r.Warnings))
	}
	took := ggui.Map(m.Now, func(now time.Time) string { return buildDuration(r.Duration(now)) })
	created := ggui.Map(m.Now, func(now time.Time) string { return since(r.CreatedAt, now) })
	cells := listCells(buildCols,
		widget.Row(nameCell...).Gap(9).Align(widget.AlignCenter),
		widget.Text(buildStateText(r.State())).Size(13).Color(stateTextColor(buildStateColor(r.State()))).NoWrap(),
		ui.MonoOf(took).Size(12).NoWrap(),
		cachedCell(r),
		quietText(ggui.Const(strings.Join(r.Platforms(), ", "))),
		quietText(created),
	)
	row := listRow(name, cells, func(u ggui.UI) { m.OpenBuild(u, ref) }).Gutter(buildGutter).
		Selected(ggui.Map(m.BuildOpen, func(open string) bool { return open == ref }))
	// A build that runs is the builder's to end.
	if r.State() != buildhist.Running {
		row.Actions(tip(iconButton(lucide.Trash, tr("Delete %s", name), func(u ggui.UI) { m.DeleteBuild(u, ref) }), tr("Delete")))
	}
	return row
}

// buildRunRow is the head of the builds one Compose run made: the
// project, how many services it built, and what they came to together.
func buildRunRow(m *Model, l buildLine) ggui.Widget {
	project, _ := l.Run[0].Compose()
	state, all := runState(l.Run), runRecord(l.Run)
	title := "Compose · " + project
	nameCell := []ggui.Widget{
		buildStateMark(state, 14),
		widget.Shrinkable(widget.Text(project).Size(13).Weight(ggui.WeightSemibold).NoWrap().Ellipsis()),
		widget.Shrinkable(dimText("Compose · " + trn(len(l.Run), "%d service", "%d services"))),
	}
	if all.Warnings > 0 {
		nameCell = append(nameCell, warningsMark(all.Warnings))
	}
	var platforms []string
	for _, r := range l.Run {
		for _, p := range r.Platforms() {
			if !slices.Contains(platforms, p) {
				platforms = append(platforms, p)
			}
		}
	}
	took := ggui.Map(m.Now, func(now time.Time) string { return buildDuration(all.Duration(now)) })
	created := ggui.Map(m.Now, func(now time.Time) string { return since(all.CreatedAt, now) })
	cells := listCells(buildCols,
		widget.Row(nameCell...).Gap(9).Align(widget.AlignCenter),
		widget.Text(buildStateText(state)).Size(13).Color(stateTextColor(buildStateColor(state))).NoWrap(),
		ui.MonoOf(took).Size(12).NoWrap(),
		cachedCell(all),
		quietText(ggui.Const(strings.Join(platforms, ", "))),
		quietText(created),
	)
	toggle := func(u ggui.UI) { m.ToggleBuildGroup(u, l.Key) }
	arrow, arrowName := lucide.ChevronDown, tr("Fold %s", title)
	if l.Folded {
		arrow, arrowName = lucide.ChevronRight, tr("Unfold %s", title)
	}
	row := listRow(title, cells, toggle).Gutter(buildGutter).
		Lead(ui.ButtonWith(glyph(arrow, 13).Color(colorGray), toggle).Name(arrowName).Size(ui.ButtonIconExtraSmall).Ghost())
	if state != buildhist.Running {
		refs := make([]string, len(l.Run))
		for i, r := range l.Run {
			refs[i] = r.Ref
		}
		row.Actions(tip(iconButton(lucide.Trash, tr("Delete the builds of %s", project), func(u ggui.UI) { m.DeleteBuilds(u, project, refs) }), tr("Delete")))
	}
	return row
}

// cachedCell tells how many of a build's steps came from the cache: a
// thin bar of the share, and the count.
func cachedCell(r buildhist.Record) ggui.Widget {
	if r.TotalSteps <= 0 {
		return dimText("—")
	}
	share := float64(r.CachedSteps) / float64(r.TotalSteps)
	return widget.Row(
		widget.Box(ui.Progress(ggui.Const(share)).Height(3)).Width(44),
		widget.Text(fmt.Sprintf("%d / %d", r.CachedSteps, r.TotalSteps)).Size(12).Color(colorGray).NoWrap(),
	).Gap(8).Align(widget.AlignCenter)
}

// ---- The sheet ----------------------------------------------------------

func buildSheet(m *Model) ggui.Widget {
	// While the sheet goes down it keeps the build it showed.
	last := ""
	shown := ggui.Derived(func(r ggui.Read) string {
		if ref := r.Get(m.BuildOpen); ref != "" {
			last = ref
		}
		return last
	})
	return entering(shown, func(ref string) ggui.Widget {
		if ref == "" {
			return ggui.Empty()
		}
		rec := ggui.Derived(func(rd ggui.Read) buildhist.Record {
			for _, r := range rd.Get(m.Builds) {
				if r.Ref == ref {
					return r
				}
			}
			return buildhist.Record{Ref: ref}
		}).WithEqual(buildhist.Record.Same)
		detail := ggui.Map(m.BuildDetail, func(d BuildDetail) buildhist.Detail { return d.Detail }).WithEqual(nil)
		spans := ggui.Map(detail, func(d buildhist.Detail) string {
			if len(d.Spans) == 0 {
				return ""
			}
			return itoa(len(d.Spans))
		})
		header := ggui.View(rec, func(r buildhist.Record) ggui.Widget { return buildHead(m, r) })
		tabs := ui.Tabs(m.BuildTab,
			headTab(tr("Info"), buildGate(m, func() ggui.Widget { return sheetScroll(buildInfo(m, rec, detail)) })),
			headTab(tr("Logs"), buildGate(m, func() ggui.Widget { return buildLogs(m, detail) })),
			ui.Tab(tr("Trace"), buildGate(m, func() ggui.Widget { return buildTrace(m, rec, detail) })).Header(tabHead(tr("Trace"), spans)),
			headTab(tr("Source"), buildGate(m, func() ggui.Widget { return buildSource(m, rec, detail) })),
			headTab(tr("History"), sheetScroll(buildPast(m, rec))),
		).Line().Name(tr("Build details"))
		return sheetFrameWith(m, m.CloseBuild, header, tabs)
	})
}

func buildHead(m *Model, r buildhist.Record) ggui.Widget {
	meta := ggui.Map(m.Now, func(now time.Time) string {
		parts := []string{}
		if t := r.Target(); t != "" {
			parts = append(parts, t)
		}
		parts = append(parts, r.Platforms()...)
		if !r.CreatedAt.IsZero() {
			parts = append(parts, buildDuration(r.Duration(now)), since(r.CreatedAt, now))
		}
		return strings.Join(parts, "  ·  ")
	})
	// The name keeps its width, and what is said of the build gives way.
	cells := []ggui.Widget{
		widget.Box(widget.Text(r.Name()).Size(14).Weight(ggui.WeightSemibold).NoWrap().Ellipsis()).MaxWidth(420),
		buildStateLabel(r.State()),
		widget.Expanded(ui.CaptionOf(meta).Size(12).NoWrap().Ellipsis()),
	}
	if r.State() != buildhist.Running {
		cells = append(cells, ui.Button(tr("Delete"), func(u ggui.UI) { m.DeleteBuild(u, r.Ref) }).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.Trash, 13)))
	}
	return widget.Row(cells...).Gap(12).Align(widget.AlignCenter)
}

// buildGate shows a tab of the build's details once there are details,
// and says why there are none until then.
func buildGate(m *Model, ready func() ggui.Widget) ggui.Widget {
	type gate struct {
		mode int
		err  string
	}
	st := ggui.Map(m.BuildDetail, func(d BuildDetail) gate {
		switch {
		case d.Has:
			return gate{mode: 0}
		case d.Err != "":
			return gate{2, d.Err}
		case d.Idle:
			return gate{mode: 3}
		}
		return gate{mode: 1}
	})
	return ggui.View(st, func(g gate) ggui.Widget {
		switch g.mode {
		case 0:
			return ready()
		case 2:
			return widget.Center(ui.EmptyState(tr("Could not read the build"), g.err).
				Action(ui.Button(tr("Try again"), func(u ggui.UI) { m.loadBuild(u, u.Peek(m.BuildOpen)) }).Outline()))
		case 3:
			if !m.HasBuilder() {
				return widget.Center(ui.EmptyState(tr("No details kept"), tr("This build's details were not read while its builder ran, and the builder is not part of the app now.")))
			}
			return widget.Center(ui.EmptyState(tr("The builder is idle"), tr("The builder keeps this build's details, and it is not running. Start it to read them; it stops again by itself.")).
				Media(glyph(lucide.Hammer, 28).Color(colorGray)).
				Action(builderWake(m)))
		}
		return widget.Center(widget.Row(ui.Spinner().Size(14), ui.Caption(tr("Reading the build…"))).Gap(8).Align(widget.AlignCenter))
	})
}

// ---- Info ---------------------------------------------------------------

func buildInfo(m *Model, rec ggui.Readable[buildhist.Record], detail ggui.Readable[buildhist.Detail]) ggui.Widget {
	type info struct {
		rec    buildhist.Record
		detail buildhist.Detail
	}
	both := ggui.Combine(rec, detail, func(r buildhist.Record, d buildhist.Detail) info { return info{r, d} }).WithEqual(nil)
	return ggui.View(both, func(in info) ggui.Widget {
		r, d := in.rec, in.detail
		parts := []ggui.Widget{}
		if r.State() == buildhist.Failed || r.State() == buildhist.Canceled {
			parts = append(parts, buildFailure(m, r, d))
		}
		parts = append(parts, buildTiming(m, r, d))
		parts = append(parts, twoColumns(
			func() []ggui.Widget { return []ggui.Widget{buildSourceFacts(m, r, d), buildInputs(r, d)} },
			func() []ggui.Widget { return []ggui.Widget{buildResult(m, r), buildDependencies(d)} },
		))
		if len(d.Progress.Warnings) > 0 {
			rows := []ggui.Widget{sectionHead(tr("Warnings"), dimText(itoa(len(d.Progress.Warnings))))}
			for _, w := range d.Progress.Warnings {
				rows = append(rows, noteRow(w.Short, strings.TrimSpace(strings.Join(append(slices.Clone(w.Detail), w.URL), "\n"))))
			}
			parts = append(parts, widget.Box(widget.Column(rows...).Stretch()).Pad(22, 0, 0, 0))
		}
		for _, n := range d.Notes {
			parts = append(parts, widget.Box(ui.Caption(tr("Not read: %s", n)).Size(12)).Pad(10, 0, 0, 0))
		}
		return widget.Column(parts...).Stretch()
	})
}

// buildFailure says why the build failed, in the builder's words, with
// the ways to where it shows.
func buildFailure(m *Model, r buildhist.Record, d buildhist.Detail) ggui.Widget {
	message := r.Error
	if d.Failure != nil && d.Failure.Message != "" {
		message = d.Failure.Message
	}
	title, col := tr("The build failed"), colorRed
	if r.State() == buildhist.Canceled {
		title, col = tr("The build was canceled"), colorGray
	}
	links := []ggui.Widget{quietLink(tr("Show the logs"), func(u ggui.UI) { u.Set(m.BuildTab, BuildLogs) })}
	if d.Failure != nil && d.Failure.Source != "" {
		links = append(links, quietLink(tr("Show in the Dockerfile"), func(u ggui.UI) { u.Set(m.BuildTab, BuildSource) }))
	}
	box := widget.Box(widget.Column(
		widget.Row(glyph(lucide.CircleX, 14).Color(col), widget.Text(title).Size(13).Weight(ggui.WeightSemibold), widget.Spacer(), widget.Row(links...).Gap(8)).
			Gap(8).Align(widget.AlignCenter),
		ui.Mono(message).Size(12).Selectable(),
	).Gap(8).Stretch()).Pad(12, 14).Radius(8).Outline(1, colorBorder).Fill(colorSurfaceInset)
	return widget.Box(box).Pad(4, 0, 14, 0)
}

func statCell(label, value, note string) ggui.Widget {
	cells := []ggui.Widget{
		dimText(label),
		widget.Text(value).Size(19).Weight(ggui.WeightSemibold).NoWrap(),
	}
	if note != "" {
		cells = append(cells, widget.Text(note).Size(12).Color(colorGray).NoWrap().Ellipsis())
	}
	return widget.Column(cells...).Gap(3)
}

// buildTiming tells where the build's time went: how long it took, how
// long its steps took together, how much came from the cache, and a bar of
// the steps' time by what they did.
func buildTiming(m *Model, r buildhist.Record, d buildhist.Detail) ggui.Widget {
	var now time.Time
	if r.State() == buildhist.Running {
		now = snapshot(m.Now)
	}
	t := d.Progress.Timing(now)
	cached := "—"
	share := ""
	if t.Steps > 0 {
		cached = fmt.Sprintf("%d / %d", t.Cached, t.Steps)
		share = fmt.Sprintf("%d%%", int(math.Round(100*float64(t.Cached)/float64(t.Steps))))
	}
	parallel := "—"
	if p := t.Parallel(); p > 0 {
		parallel = fmt.Sprintf("%.1f×", p)
	}
	stats := widget.Row(
		widget.Expanded(statCell(tr("Real time"), buildDuration(t.Real), tr("from the first step to the last"))),
		widget.Expanded(statCell(tr("Accumulated time"), buildDuration(t.Accumulated), tr("of all steps together"))),
		widget.Expanded(statCell(tr("Cached steps"), cached, share)),
		widget.Expanded(statCell(tr("Parallelism"), parallel, tr("steps running at once"))),
	).Gap(24).Align(widget.AlignStart)

	parts := []ggui.Widget{sectionHead(tr("Timing"), nil), widget.Box(stats).Pad(4, 0, 14, 0)}
	if t.Accumulated > 0 {
		var segs, legend []ggui.Widget
		for _, k := range buildhist.Kinds {
			took := t.ByKind[k]
			if took <= 0 {
				continue
			}
			pct := 100 * float64(took) / float64(t.Accumulated)
			hint := fmt.Sprintf("%s · %s · %.0f%%", kindText(k), buildDuration(took), pct)
			// A sliver stays wide enough to see and to point at.
			weight := max(float64(took), float64(t.Accumulated)*0.006)
			segs = append(segs, widget.Flex(tip(widget.EmptyBox().Height(10).Radius(3).Fill(kindColor(k)), hint), weight))
			legend = append(legend, widget.Row(
				widget.EmptyBox().Size(8, 8).Radius(2).Fill(kindColor(k)),
				widget.Text(kindText(k)).Size(12).NoWrap(),
				ui.Mono(buildDuration(took)).Size(12).Color(colorGray).NoWrap(),
				widget.Text(fmt.Sprintf("%.0f%%", pct)).Size(12).Color(colorDim).NoWrap(),
			).Gap(7).Align(widget.AlignCenter))
		}
		parts = append(parts,
			widget.Row(segs...).Gap(2),
			widget.Box(widget.Wrap(legend...).Gap(22).RunGap(8)).Pad(10, 0, 0, 0),
		)
	}
	return widget.Column(parts...).Stretch()
}

func buildSourceFacts(m *Model, r buildhist.Record, d buildhist.Detail) ggui.Widget {
	rows := []ggui.Widget{sectionHead(tr("Source"), nil)}
	fact := func(name, value string, mono bool) {
		if value != "" {
			rows = append(rows, factRow(name, factText(value, mono), ""))
		}
	}
	fact("Dockerfile", r.Dockerfile(), true)
	fact(tr("Target"), r.Target(), true)
	src, rev := r.VCS()
	fact(tr("Repository"), src, true)
	if rev != "" {
		rows = append(rows, factRow(tr("Revision"), copyLine(m, rev, tr("revision")), ""))
	}
	fact(tr("Platform"), strings.Join(r.Platforms(), ", "), true)
	if p := d.Provenance; p != nil {
		fact(tr("Frontend"), p.Frontend, true)
		fact(tr("Builder platform"), p.Platform, true)
	}
	return widget.Column(rows...).Stretch()
}

func buildResult(m *Model, r buildhist.Record) ggui.Widget {
	rows := []ggui.Widget{sectionHead(tr("Result"), nil)}
	rows = append(rows, factRow(tr("Status"), buildStateLabel(r.State()), ""))
	if !r.CreatedAt.IsZero() {
		rows = append(rows, factRow(tr("Started"), factText(r.CreatedAt.Local().Format("2006-01-02 15:04:05"), false), ""))
	}
	if !r.CompletedAt.IsZero() {
		rows = append(rows, factRow(tr("Duration"), factText(buildDuration(r.Duration(r.CompletedAt)), false), ""))
	}
	for i, tag := range r.Tags() {
		name := ""
		if i == 0 {
			name = tr("Image")
		}
		rows = append(rows, factRow(name, copyLine(m, tag, tr("image name")), ""))
	}
	if dg := r.ImageDigest(); dg != "" {
		rows = append(rows, factRow(tr("Digest"), copyLine(m, dg, tr("digest")), ""))
	}
	rows = append(rows, factRow(tr("Build ID"), copyLine(m, r.Ref, tr("build ID")), ""))
	return widget.Column(rows...).Stretch()
}

// copyLine is a value in a line, cut where the line ends, with a button
// that copies all of it.
func copyLine(m *Model, text, what string) ggui.Widget {
	// To the end of the room it is given, where the button is kept: a fact's
	// value is otherwise as wide as what it holds.
	return widget.FillX(widget.Row(
		widget.Expanded(ui.OverflowTooltip(ui.Mono(text).Size(12).NoWrap().Ellipsis())),
		iconButton(lucide.Copy, tr("Copy %s", what), func(u ggui.UI) { m.Copy(u, text, what) }),
	).Gap(8).Align(widget.AlignCenter))
}

// buildInputs are what the build was given: its arguments, its labels,
// and the secrets it could read, by their names alone.
func buildInputs(r buildhist.Record, d buildhist.Detail) ggui.Widget {
	var parts []ggui.Widget
	list := func(title string, kvs []buildhist.KV) {
		if len(kvs) == 0 {
			return
		}
		rows := []ggui.Widget{sectionHead(title, dimText(itoa(len(kvs))))}
		for _, kv := range kvs {
			rows = append(rows, factRow(kv.Key, ui.Mono(kv.Value).Size(12).NoWrap().Ellipsis().Selectable(), ""))
		}
		parts = append(parts, widget.Column(rows...).Stretch())
	}
	list(tr("Build arguments"), r.BuildArgs())
	list(tr("Labels"), r.Labels())
	if p := d.Provenance; p != nil && len(p.Secrets)+len(p.SSH) > 0 {
		rows := []ggui.Widget{sectionHead(tr("Secrets"), dimText(itoa(len(p.Secrets)+len(p.SSH))))}
		for _, id := range p.Secrets {
			rows = append(rows, factRow(tr("Secret"), factText(id, true), tr("its value is not recorded")))
		}
		for _, id := range p.SSH {
			rows = append(rows, factRow("SSH", factText(id, true), ""))
		}
		parts = append(parts, widget.Column(rows...).Stretch())
	}
	if len(parts) == 0 {
		return ggui.Empty()
	}
	return widget.Column(parts...).Gap(24).Stretch()
}

func buildDependencies(d buildhist.Detail) ggui.Widget {
	if d.Provenance == nil || len(d.Provenance.Dependencies) == 0 {
		return ggui.Empty()
	}
	deps := d.Provenance.Dependencies
	rows := []ggui.Widget{sectionHead(tr("Dependencies"), dimText(itoa(len(deps))))}
	for _, dep := range deps {
		digest := dep.Digest
		if _, hex, ok := strings.Cut(digest, ":"); ok && len(hex) > 12 {
			digest = hex[:12]
		}
		rows = append(rows, lineRow(
			widget.Expanded(tip(ui.Mono(dep.Name()).Size(12).NoWrap().Ellipsis(), dep.URI)),
			dimText(dep.Platform()),
			tip(ui.Mono(digest).Size(12).Color(colorGray).NoWrap(), dep.Digest),
		))
	}
	return widget.Column(rows...).Stretch()
}

// ---- Logs ---------------------------------------------------------------

// stepLine is a step of the open build as its row shows it.
type stepLine struct {
	N        int
	Step     buildhist.Step
	From, To float64 // where it ran in the build's time, as shares of it
	Open     bool
}

func buildLogs(m *Model, detail ggui.Readable[buildhist.Detail]) ggui.Widget {
	plain := ggui.Bind(func(r ggui.Read) string {
		if r.Get(m.BuildPlain) {
			return "plain"
		}
		return "steps"
	}, func(u ggui.UI, v string) { u.Set(m.BuildPlain, v == "plain") })
	view := ui.ToggleGroup(plain).Options([]string{"steps", "plain"}).Format(func(v string) string {
		if v == "plain" {
			return tr("Plain text")
		}
		return tr("Steps")
	}).Size(ui.ButtonExtraSmall).Name(tr("Log view"))

	lines := ggui.Map(detail, func(d buildhist.Detail) []sandbox.LogLine {
		var out []sandbox.LogLine
		for line := range strings.Lines(d.Progress.Plain()) {
			text := strings.TrimRight(line, "\n")
			l := sandbox.LogLine{Seq: int64(len(out)), Text: text}
			if _, rest, ok := strings.Cut(text, " "); ok && (strings.HasPrefix(rest, "ERROR: ") || strings.HasPrefix(text, "WARNING: ")) {
				l.Stream = sandbox.Stderr
			}
			out = append(out, l)
		}
		return out
	}).WithEqual(nil)

	return ggui.View(m.BuildPlain, func(isPlain bool) ggui.Widget {
		if isPlain {
			return widget.Box(logViewer(m, lines, tr("This build wrote no output."), view)).Pad(8, 0, 12, 0)
		}
		return buildSteps(m, detail, view)
	})
}

func buildSteps(m *Model, detail ggui.Readable[buildhist.Detail], view ggui.Widget) ggui.Widget {
	rows := ggui.Derived(func(r ggui.Read) []stepLine {
		d, open := r.Get(detail), r.Get(m.StepOpen)
		steps := d.Progress.Steps
		var first, last time.Time
		for _, s := range steps {
			end := s.Completed
			if end.IsZero() {
				end = s.Started.Add(s.Elapsed)
			}
			if first.IsZero() || s.Started.Before(first) {
				first = s.Started
			}
			if end.After(last) {
				last = end
			}
		}
		span := max(float64(last.Sub(first)), 1)
		out := make([]stepLine, len(steps))
		for i, s := range steps {
			end := s.Completed
			if end.IsZero() {
				end = last
			}
			out[i] = stepLine{N: i + 1, Step: s, Open: open[s.Digest],
				From: float64(s.Started.Sub(first)) / span, To: float64(end.Sub(first)) / span}
		}
		return out
	}).WithEqual(nil)

	summary := ui.CaptionOf(ggui.Map(detail, func(d buildhist.Detail) string {
		t := d.Progress.Timing(time.Time{})
		return trn(t.Steps, "%d step", "%d steps") + "  ·  " + tr("%d cached", t.Cached)
	})).Size(12).NoWrap()
	setAll := func(u ggui.UI, open bool) {
		next := map[string]bool{}
		if open {
			for _, s := range u.Peek(detail).Progress.Steps {
				next[s.Digest] = true
			}
		}
		u.Set(m.StepOpen, next)
	}
	toolbar := widget.Row(
		summary,
		widget.Spacer(),
		tip(iconButton(lucide.ChevronsUpDown, tr("Show every step's output"), func(u ggui.UI) { setAll(u, true) }), tr("Expand all")),
		tip(iconButton(lucide.ChevronsDownUp, tr("Hide every step's output"), func(u ggui.UI) { setAll(u, false) }), tr("Collapse all")),
		tip(iconButton(lucide.Copy, tr("Copy the logs"), func(u ggui.UI) {
			m.Copy(u, u.Peek(detail).Progress.Plain(), tr("The build's logs are on the clipboard."))
		}), tr("Copy")),
		view,
	).Gap(6).Align(widget.AlignCenter)

	list := widget.EachKeyed(rows, func(l stepLine) string { return l.Step.Digest }, func(_ ggui.Build, _ string, it ggui.Source[stepLine]) ggui.Widget {
		head := ggui.View(ggui.Map(it, func(l stepLine) stepLine {
			l.Step.Log, l.Step.Items = nil, nil
			return l
		}).WithEqual(func(a, b stepLine) bool {
			return a.N == b.N && a.Open == b.Open && a.From == b.From && a.To == b.To && a.Step.Name == b.Step.Name &&
				a.Step.Cached == b.Step.Cached && a.Step.Error == b.Step.Error && a.Step.Elapsed == b.Step.Elapsed && a.Step.Completed.Equal(b.Step.Completed)
		}), func(l stepLine) ggui.Widget { return stepRow(m, l) })
		open := ggui.Map(it, func(l stepLine) bool { return l.Open })
		out := ggui.If(open, func() ggui.Widget {
			lines := ggui.Map(it, stepOutput).WithEqual(slices.Equal[[]string])
			// Every line the step wrote: only those in view are built,
			// and a selection runs across them.
			body := ggui.View(ggui.Map(lines, func(l []string) bool { return len(l) == 0 }), func(none bool) ggui.Widget {
				if none {
					return ui.Caption(tr("This step wrote no output.")).Size(12)
				}
				return widget.Lines(lines, func(s string) []widget.TextSpan { return []widget.TextSpan{widget.Span(s)} }).
					StyleKey(uitheme.MonoKey, uitheme.Default().Mono).Style(ggui.TextStyle{Size: 12}).Wrap(true)
			})
			return widget.Box(widget.Box(body).Pad(8, 12).Radius(6).Fill(colorSurfaceInset)).Pad(2, 0, 8, stepGutter+stepCols[0].width+colGap)
		})
		return widget.Column(head, out).Stretch()
	}).Stretch()
	return widget.Column(
		widget.Box(toolbar).Pad(8, 0, 6, 0),
		hairline(),
		widget.Expanded(widget.Scroll(widget.Padding(list, 4, scrollRoom, 20, 0))),
	).Stretch()
}

// scrollRoom is the room a list in the sheet leaves its scroll bar.
const scrollRoom = 14.0

const stepGutter = 26.0

var stepCols = []listCol{
	{width: 30},              // its number
	{flex: 1},                // its name
	{width: 62},              // how it ended
	{width: 200},             // when it ran
	{width: 62, right: true}, // how long it took
}

func stepRow(m *Model, l stepLine) ggui.Widget {
	s := l.Step
	var mark ggui.Widget
	took := buildDuration(s.Elapsed)
	switch {
	case s.Error != "":
		mark = widget.Row(glyph(lucide.CircleX, 12).Color(colorRed), widget.Text(tr("Error")).Size(11).Color(stateTextColor(colorRed)).NoWrap()).Gap(4).Align(widget.AlignCenter)
	case s.Cached:
		mark = widget.Text(tr("Cached")).Size(11).Color(colorDim).NoWrap()
	case s.Completed.IsZero() && s.Elapsed == 0:
		mark = ui.Spinner().Size(11).Color(colorBlue)
		took = ""
	default:
		mark = glyph(lucide.Check, 12).Color(colorGreen)
	}
	arrow := lucide.ChevronRight
	if l.Open {
		arrow = lucide.ChevronDown
	}
	cells := listCells(stepCols,
		ui.Mono(fmt.Sprintf("#%d", l.N)).Size(11).Color(colorDim).NoWrap(),
		ui.OverflowTooltip(ui.Mono(s.Name).Size(12).NoWrap().Ellipsis()),
		mark,
		tip(timeBar(l.From, l.To, kindColor(s.Kind)), kindText(s.Kind)+" · "+buildDuration(s.Elapsed)),
		ui.Mono(took).Size(12).Color(colorGray).NoWrap(),
	)
	return listRow(s.Name, cells, func(u ggui.UI) { m.ToggleStep(u, s.Digest) }).Height(30).Gutter(stepGutter).
		Lead(glyph(arrow, 13).Color(colorGray))
}

// stepOutput is the lines that show under a step's row: what it moved,
// what it printed, and what it failed with.
func stepOutput(l stepLine) []string {
	s := l.Step
	var out []string
	for _, it := range s.Items {
		line := it.ID
		switch {
		case it.Total > 0:
			line += fmt.Sprintf("  %s / %s", byteCount(it.Current), byteCount(it.Total))
		case it.Current > 0:
			line += fmt.Sprintf("  %s", byteCount(it.Current))
		}
		out = append(out, line)
	}
	if log := strings.TrimRight(string(s.Log), "\n"); log != "" {
		for line := range strings.SplitSeq(log, "\n") {
			// What a terminal would draw over is the last of it.
			line = strings.TrimRight(line, "\r")
			if at := strings.LastIndexByte(line, '\r'); at >= 0 {
				line = line[at+1:]
			}
			out = append(out, line)
		}
	}
	if s.Error != "" {
		out = append(out, strings.Split("ERROR: "+strings.TrimSpace(s.Error), "\n")...)
	}
	// No empty lines before the first word or after the last.
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return out
}

func byteCount(n int64) string {
	const unit = 1000.0
	v := float64(n)
	for _, u := range []string{"B", "kB", "MB", "GB"} {
		if v < unit {
			if u == "B" {
				return fmt.Sprintf("%d B", n)
			}
			return fmt.Sprintf("%.1f %s", v, u)
		}
		v /= unit
	}
	return fmt.Sprintf("%.1f TB", v)
}

// timeBarWidget is a bar on a line of time: from one share of the line's
// width to another, over faint marks at its quarters. Build one with
// timeBar.
type timeBarWidget struct {
	ggui.CustomWidget
	from, to float64
	col      color.Color
	height   float64
}

// timeBar is a bar from the share from to the share to of the width it is
// given.
func timeBar(from, to float64, col color.Color) *timeBarWidget {
	b := &timeBarWidget{from: from, to: to, col: col, height: 18}
	b.CustomWidget = ggui.Leaf(b.layout, b.paint)
	return b
}

// layout is the bar's size: as wide as it may be, and as tall as it is set.
func (b *timeBarWidget) layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	lc.Present()
	w := c.MaxW
	if math.IsInf(w, 1) {
		w = max(c.MinW, 120)
	}
	return c.Constrain(ggui.Sz(w, b.height))
}

// paint draws the marks and the bar over them.
func (b *timeBarWidget) paint(pc *ggui.Paint) {
	dst, r, env := pc.Canvas(), pc.Rect(), pc.Env()
	const thick, least = 8.0, 3.0
	x0, w := r.Origin.X, r.Size.W
	for _, q := range []float64{0.25, 0.5, 0.75} {
		dst.FillRect(ggui.Rct(ggui.Pt(math.Round(x0+q*w), r.Origin.Y), ggui.Sz(1, r.Size.H)), ggui.ResolveColor(colorBorder, env))
	}
	from, to := min(max(b.from, 0), 1), min(max(b.to, 0), 1)
	bw := max((to-from)*w, least)
	bx := min(x0+from*w, x0+w-bw)
	dst.FillRoundRect(ggui.Rct(ggui.Pt(bx, r.Origin.Y+(r.Size.H-thick)/2), ggui.Sz(bw, thick)), 3, ggui.ResolveColor(b.col, env))
}

// ---- Trace --------------------------------------------------------------

// spanLine is a span of the open build's trace as its row shows it.
type spanLine struct {
	Node     buildhist.SpanNode
	Folded   bool
	From, To float64
}

type traceRows struct {
	Rows       []spanLine
	Start, End time.Time
	Total      int
	Services   []string
}

func traceOf(spans []buildhist.Span, folded map[string]bool, query string) traceRows {
	tree := buildhist.TraceTree(spans)
	start, end := buildhist.TraceBounds(spans)
	out := traceRows{Start: start, End: end, Total: len(spans)}
	span := max(float64(end.Sub(start)), 1)
	query = strings.ToLower(strings.TrimSpace(query))
	for i := 0; i < len(tree); i++ {
		n := tree[i]
		if n.Span.Service != "" && !slices.Contains(out.Services, n.Span.Service) {
			out.Services = append(out.Services, n.Span.Service)
		}
		line := spanLine{Node: n, Folded: folded[n.Span.ID] && n.Children > 0,
			From: float64(n.Span.Start.Sub(start)) / span, To: float64(n.Span.End.Sub(start)) / span}
		if query != "" {
			// A filter lists the spans it finds, wherever they are.
			if spanMatches(n.Span, query) {
				line.Folded = false
				out.Rows = append(out.Rows, line)
			}
			continue
		}
		out.Rows = append(out.Rows, line)
		if line.Folded {
			for _, under := range tree[i+1 : i+1+n.Children] {
				if s := under.Span.Service; s != "" && !slices.Contains(out.Services, s) {
					out.Services = append(out.Services, s)
				}
			}
			i += n.Children
		}
	}
	slices.Sort(out.Services)
	return out
}

func spanMatches(s buildhist.Span, query string) bool {
	if strings.Contains(strings.ToLower(s.Name), query) || strings.Contains(strings.ToLower(s.Service), query) {
		return true
	}
	for _, kv := range s.Attrs {
		if strings.Contains(strings.ToLower(kv.Key), query) || strings.Contains(strings.ToLower(kv.Value), query) {
			return true
		}
	}
	return false
}

const (
	spanRowH   = 26.0
	spanIndent = 14.0
	spanGutter = 4.0
	// The shares of a row its name and its bar take.
	spanNameShare, spanBarShare = 1.0, 1.0
)

// buildTrace is the build's trace as a waterfall: each span a row, set in
// under the span it was part of, with a bar where it ran in the build's
// time. The chosen span's attributes and events show beside the rows.
func buildTrace(m *Model, rec ggui.Readable[buildhist.Record], detail ggui.Readable[buildhist.Detail]) ggui.Widget {
	has := ggui.Derived(func(r ggui.Read) int {
		switch {
		case len(r.Get(detail).Spans) > 0:
			return 0
		case r.Get(rec).State() == buildhist.Running:
			return 1
		}
		return 2
	})
	return ggui.View(has, func(mode int) ggui.Widget {
		switch mode {
		case 1:
			return widget.Center(ui.EmptyState(tr("The trace comes with the end"), tr("The builder writes a build's trace when the build ends. Its steps show in Logs as they run.")))
		case 2:
			return widget.Center(ui.EmptyState(tr("No trace"), tr("This build recorded no trace: the client that ran it sent none.")))
		}
		return traceView(m, detail)
	})
}

func traceView(m *Model, detail ggui.Readable[buildhist.Detail]) ggui.Widget {
	trace := ggui.Derived(func(r ggui.Read) traceRows {
		return traceOf(r.Get(detail).Spans, r.Get(m.SpanFolded), r.Get(m.SpanQuery))
	}).WithEqual(nil)
	rows := ggui.Map(trace, func(t traceRows) []spanLine { return t.Rows }).WithEqual(nil)

	summary := ui.CaptionOf(ggui.Map(trace, func(t traceRows) string {
		text := trn(t.Total, "%d span", "%d spans") + "  ·  " + buildDuration(t.End.Sub(t.Start))
		if len(t.Rows) != t.Total {
			text = tr("%d of %d", len(t.Rows), t.Total) + "  ·  " + buildDuration(t.End.Sub(t.Start))
		}
		return text
	})).Size(12).NoWrap()
	legend := ggui.View(ggui.Map(trace, func(t traceRows) string { return strings.Join(t.Services, "\n") }), func(joined string) ggui.Widget {
		var cells []ggui.Widget
		for s := range strings.SplitSeq(joined, "\n") {
			if s != "" {
				cells = append(cells, widget.Row(widget.EmptyBox().Size(8, 8).Radius(2).Fill(serviceColor(s)), widget.Text(s).Size(12).Color(colorGray).NoWrap()).Gap(6).Align(widget.AlignCenter))
			}
		}
		return widget.Row(cells...).Gap(14).Align(widget.AlignCenter)
	})
	foldAll := func(u ggui.UI, fold bool) {
		next := map[string]bool{}
		if fold {
			for _, n := range buildhist.TraceTree(u.Peek(detail).Spans) {
				if n.Children > 0 && n.Depth > 0 {
					next[n.Span.ID] = true
				}
			}
		}
		u.Set(m.SpanFolded, next)
	}
	toolbar := widget.Row(
		quietFilterWidth(m.SpanQuery, 220, tr("Filter spans"), tr("Filter spans by name or attribute")),
		summary,
		widget.Spacer(),
		legend,
		tip(iconButton(lucide.ChevronsUpDown, tr("Unfold every span"), func(u ggui.UI) { foldAll(u, false) }), tr("Expand all")),
		tip(iconButton(lucide.ChevronsDownUp, tr("Fold every span"), func(u ggui.UI) { foldAll(u, true) }), tr("Collapse all")),
	).Gap(10).Align(widget.AlignCenter)

	// The marks of the bars' line of time: its start and its quarters.
	ruler := ggui.View(ggui.Map(trace, func(t traceRows) time.Duration { return t.End.Sub(t.Start) }), func(total time.Duration) ggui.Widget {
		cells := make([]ggui.Widget, 4)
		for i := range cells {
			cells[i] = widget.Expanded(ui.Mono(buildDuration(total * time.Duration(i) / 4)).Size(11).Color(colorDim).NoWrap())
		}
		return widget.Row(cells...)
	})
	heads := widget.Box(widget.Row(
		widget.Flex(dimText(tr("Span")), spanNameShare),
		widget.Flex(ruler, spanBarShare),
	).Gap(colGap).Align(widget.AlignCenter)).Pad(0, scrollRoom, 0, spanGutter).Height(26)

	list := widget.VirtualList(rows, func(l spanLine) string { return l.Node.Span.ID }, func(_ ggui.Build, _ string, it ggui.Source[spanLine]) ggui.Widget {
		return ggui.View(ggui.Map(it, func(l spanLine) spanLine { return l }).WithEqual(func(a, b spanLine) bool {
			return a.Folded == b.Folded && a.From == b.From && a.To == b.To && a.Node.Depth == b.Node.Depth && a.Node.Children == b.Node.Children
		}), func(l spanLine) ggui.Widget { return spanRow(m, l) })
	}).ItemExtent(spanRowH).Stretch()

	chosen := ggui.Derived(func(r ggui.Read) *buildhist.Span {
		id := r.Get(m.BuildSpan)
		if id == "" {
			return nil
		}
		for _, s := range r.Get(detail).Spans {
			if s.ID == id {
				return &s
			}
		}
		return nil
	}).WithEqual(nil)
	pane := ggui.View(chosen, func(s *buildhist.Span) ggui.Widget {
		if s == nil {
			return ggui.Empty()
		}
		start, _ := buildhist.TraceBounds(snapshot(detail).Spans)
		return widget.Row(
			widget.EmptyBox().Width(1).Fill(colorBorder),
			widget.Box(spanPane(m, *s, start)).Width(340),
		)
	})
	return widget.Column(
		widget.Box(toolbar).Pad(8, 0, 6, 0),
		hairline(),
		widget.Expanded(widget.Row(
			widget.Expanded(widget.Column(
				heads,
				hairline(),
				widget.Expanded(widget.Scroll(widget.Padding(list, 2, scrollRoom, 20, 0))),
			).Stretch()),
			pane,
		).Align(widget.AlignStretch)),
	).Stretch()
}

func spanRow(m *Model, l spanLine) ggui.Widget {
	s := l.Node.Span
	var arrow ggui.Widget = widget.EmptyBox().Width(20)
	if l.Node.Children > 0 {
		g := lucide.ChevronDown
		name := tr("Fold what is under %s", s.Name)
		if l.Folded {
			g, name = lucide.ChevronRight, tr("Unfold what is under %s", s.Name)
		}
		arrow = widget.Box(ui.ButtonWith(glyph(g, 12).Color(colorGray), func(u ggui.UI) { m.ToggleSpan(u, s.ID) }).Name(name).Size(ui.ButtonIconExtraSmall).Ghost()).Width(20)
	}
	nameCells := []ggui.Widget{
		widget.EmptyBox().Width(float64(l.Node.Depth) * spanIndent),
		arrow,
		widget.EmptyBox().Size(7, 7).Radius(2).Fill(serviceColor(s.Service)),
		widget.Expanded(ui.OverflowTooltip(widget.Text(s.Name).Size(12).NoWrap().Ellipsis())),
	}
	if s.Failed {
		nameCells = append(nameCells, tip(glyph(lucide.CircleX, 12).Color(colorRed), tr("This span failed")))
	}
	if l.Folded {
		nameCells = append(nameCells, dimText("+"+itoa(l.Node.Children)).Size(11))
	}
	nameCells = append(nameCells, ui.Mono(buildDuration(s.Duration())).Size(11).Color(colorGray).NoWrap())
	bar := timeBar(l.From, l.To, serviceColor(s.Service))
	bar.height = spanRowH
	cells := widget.Row(
		widget.Flex(widget.Row(nameCells...).Gap(6).Align(widget.AlignCenter), spanNameShare),
		widget.Flex(bar, spanBarShare),
	).Gap(colGap).Align(widget.AlignCenter)
	return listRow(s.Name, cells, func(u ggui.UI) {
		if u.Peek(m.BuildSpan) == s.ID {
			u.Set(m.BuildSpan, "")
		} else {
			u.Set(m.BuildSpan, s.ID)
		}
	}).Height(spanRowH).Gutter(spanGutter).Selected(ggui.Map(m.BuildSpan, func(id string) bool { return id == s.ID }))
}

// spanPane is what there is to know of the chosen span.
func spanPane(m *Model, s buildhist.Span, traceStart time.Time) ggui.Widget {
	kind := ""
	switch s.Kind {
	case 2:
		kind = tr("server")
	case 3:
		kind = tr("client")
	}
	rows := []ggui.Widget{
		widget.Row(
			widget.Expanded(widget.Text(s.Name).Size(13).Weight(ggui.WeightSemibold)),
			tip(iconButton(lucide.X, tr("Close the span"), func(u ggui.UI) { u.Set(m.BuildSpan, "") }), tr("Close")),
		).Gap(8).Align(widget.AlignStart),
		widget.EmptyBox().Height(4),
	}
	fact := func(name, value string) {
		if value != "" {
			rows = append(rows, spanFact(name, value))
		}
	}
	fact(tr("Service"), strings.TrimSpace(s.Service+" "+kind))
	fact(tr("Duration"), buildDuration(s.Duration()))
	fact(tr("Starts at"), "+"+buildDuration(s.Start.Sub(traceStart)))
	if s.Failed {
		status := s.Status
		if status == "" {
			status = tr("Failed")
		}
		rows = append(rows, hairline(), widget.Box(widget.Row(glyph(lucide.CircleX, 12).Color(colorRed), widget.Expanded(ui.Mono(status).Size(12).Selectable())).Gap(8).Align(widget.AlignStart)).Pad(8, 0))
	}
	if len(s.Attrs) > 0 {
		rows = append(rows, widget.Box(sectionHead(tr("Attributes"), dimText(itoa(len(s.Attrs))))).Pad(10, 0, 0, 0))
		for _, kv := range s.Attrs {
			rows = append(rows, spanFact(kv.Key, kv.Value))
		}
	}
	if len(s.Events) > 0 {
		rows = append(rows, widget.Box(sectionHead(tr("Events"), dimText(itoa(len(s.Events))))).Pad(10, 0, 0, 0))
		for _, e := range s.Events {
			text := e.Name
			for _, kv := range e.Attrs {
				text += "\n" + kv.Key + " = " + kv.Value
			}
			rows = append(rows, spanFact("+"+buildDuration(e.Time.Sub(s.Start)), text))
		}
	}
	return widget.Scroll(widget.Padding(widget.Column(rows...).Stretch(), 10, 4, 20, 16))
}

// spanFact is a line of the span's pane: a name over a hairline, and its
// value, which wraps.
func spanFact(name, value string) ggui.Widget {
	return widget.Column(
		hairline(),
		widget.Box(widget.Row(
			widget.Box(dimText(name)).Width(112),
			widget.Expanded(ui.Mono(value).Size(12).Selectable()),
		).Gap(10).Align(widget.AlignStart)).Pad(7, 0),
	).Stretch()
}

// ---- Source -------------------------------------------------------------

// maxSourceLines is how much of a file the Source tab shows.
const maxSourceLines = 3000

// buildSource is the file the build was made from, with what each line's
// step took at its end, and the lines a failure is at marked.
func buildSource(m *Model, rec ggui.Readable[buildhist.Record], detail ggui.Readable[buildhist.Detail]) ggui.Widget {
	return ggui.View(detail, func(d buildhist.Detail) ggui.Widget {
		name, text := "", ""
		var failed []int
		if p := d.Provenance; p != nil {
			name, text = p.Dockerfile, p.Source
		}
		if f := d.Failure; f != nil && f.Source != "" {
			name, text, failed = f.File, f.Source, f.Lines
		}
		if text == "" {
			if snapshot(rec).State() == buildhist.Running {
				return widget.Center(ui.EmptyState(tr("The source comes with the end"), tr("The builder records the file a build was made from when the build ends.")))
			}
			return widget.Center(ui.EmptyState(tr("No source recorded"), tr("The builder keeps the Dockerfile with a build's provenance or its failure, and this build has neither.")))
		}
		if name == "" {
			name = "Dockerfile"
		}
		// What the step made from a line took, at the first of its lines.
		type cost struct {
			took   time.Duration
			cached bool
			failed bool
			has    bool
		}
		costs := map[int]cost{}
		if p := d.Provenance; p != nil {
			for _, s := range d.Progress.Steps {
				if lines := p.Lines[s.Digest]; len(lines) > 0 {
					c := costs[lines[0]]
					costs[lines[0]] = cost{took: c.took + s.Elapsed, cached: s.Cached && (!c.has || c.cached), failed: c.failed || s.Error != "", has: true}
				}
			}
		}
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		clipped := len(lines) > maxSourceLines
		if clipped {
			lines = lines[:maxSourceLines]
		}
		rows := make([]ggui.Widget, 0, len(lines)+1)
		for i, line := range lines {
			n := i + 1
			bad := slices.Contains(failed, n)
			cells := []ggui.Widget{
				widget.Box(widget.Row(widget.Spacer(), ui.Mono(itoa(n)).Size(11).Color(colorDim).NoWrap())).Width(34),
				widget.Expanded(ui.Mono(strings.ReplaceAll(strings.TrimRight(line, "\r"), "\t", "    ")).Size(12).NoWrap().Ellipsis().Selectable()),
			}
			if c, ok := costs[n]; ok {
				note := buildDuration(c.took)
				if c.cached {
					note = tr("Cached")
				}
				cells = append(cells, ui.Mono(note).Size(11).Color(colorGray).NoWrap())
			}
			if bad {
				cells = append(cells, glyph(lucide.CircleX, 12).Color(colorRed))
			}
			row := widget.Box(widget.Row(cells...).Gap(12).Align(widget.AlignCenter)).Height(20).Pad(0, 8, 0, 0)
			if bad {
				row = row.Fill(mixColor(colorSurfaceInset, colorRed, 0.16)).Radius(3)
			}
			rows = append(rows, row)
		}
		if clipped {
			rows = append(rows, widget.Box(ui.Caption(tr("The file goes on past what shows here.")).Size(12)).Pad(8, 0, 0, 46))
		}
		head := widget.Row(
			ui.Mono(name).Size(12).NoWrap(),
			dimText(trn(len(lines), "%d line", "%d lines")),
			widget.Spacer(),
			tip(iconButton(lucide.Copy, tr("Copy the file"), func(u ggui.UI) { m.Copy(u, text, tr("The Dockerfile is on the clipboard.")) }), tr("Copy")),
		).Gap(10).Align(widget.AlignCenter)
		return widget.Column(
			widget.Box(head).Pad(8, 0, 6, 0),
			hairline(),
			widget.Expanded(widget.Scroll(widget.Padding(widget.Column(rows...).Stretch(), 8, scrollRoom, 20, 0))),
		).Stretch()
	})
}

// ---- History ------------------------------------------------------------

// buildPast lists the other builds of what the open build built, with how
// long each took beside the others.
func buildPast(m *Model, rec ggui.Readable[buildhist.Record]) ggui.Widget {
	type past struct {
		name string
		recs []buildhist.Record
	}
	same := ggui.Derived(func(rd ggui.Read) past {
		name := rd.Get(rec).Name()
		out := past{name: name}
		for _, r := range rd.Get(m.Builds) {
			if r.Name() == name {
				out.recs = append(out.recs, r)
			}
		}
		return out
	}).WithEqual(func(a, b past) bool { return a.name == b.name && buildsEqual(a.recs, b.recs) })
	cols := []listCol{{width: 150}, {width: 110}, {flex: 1}, {width: 78, right: true}, {width: 120}}
	return ggui.View(same, func(p past) ggui.Widget {
		longest := time.Duration(1)
		now := snapshot(m.Now)
		for _, r := range p.recs {
			longest = max(longest, r.Duration(now))
		}
		rows := []ggui.Widget{
			widget.Box(ui.Caption(trn(len(p.recs), "%d build of %s in the history", "%d builds of %s in the history", p.name)).Size(12)).Pad(4, 0, 4, 0),
			listHeadsAt(flatGutter, cols, nil, tr("Started"), tr("Status"), tr("Duration"), "", tr("Cached steps")),
		}
		for _, r := range p.recs {
			took := r.Duration(now)
			bar := timeBar(0, float64(took)/float64(longest), buildStateColor(r.State()))
			cells := listCells(cols,
				widget.Text(r.CreatedAt.Local().Format("2006-01-02 15:04")).Size(12).NoWrap(),
				buildStateLabel(r.State()),
				tip(bar, buildStateText(r.State())+" · "+buildDuration(took)),
				ui.Mono(buildDuration(took)).Size(12).NoWrap(),
				cachedCell(r),
			)
			ref := r.Ref
			rows = append(rows, listRow(r.Name()+" "+r.CreatedAt.Local().Format("15:04:05"), cells, func(u ggui.UI) { m.OpenBuild(u, ref) }).Height(32).Gutter(flatGutter).
				Selected(ggui.Map(m.BuildOpen, func(open string) bool { return open == ref })))
		}
		return widget.Column(rows...).Stretch()
	})
}
