package ui

import (
	"image/color"
	"slices"
	"sort"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"
	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// tileGap is the space between the Overview page's tiles.
const tileGap = 16

// tileHeadHeight is the height of the row a tile's title is in, the same
// with the editor's controls in it and without.
const tileHeadHeight = 30

// tileLines is how many lines a tile that lists things shows at most.
const tileLines = 6

// tileDrop is where a tile being dragged would land: beside tile ID,
// before it or after.
type tileDrop struct {
	ID     string
	Before bool
}

// dashboardPage is the Overview page: the tiles the user chose, in their
// order and widths. Customize turns it into its own editor: tiles are
// turned on and off above them, dragged or stepped to another place, and
// made wider or narrower, and nothing is kept until Done.
func dashboardPage(m *Model) ggui.Widget {
	drop := ggui.State(tileDrop{})
	dragged := ggui.State("")
	type layout struct {
		tiles []Tile
		edit  bool
	}
	shown := ggui.Combine(m.Overview, m.OverviewEdit, func(t []Tile, edit bool) layout { return layout{t, edit} }).WithEqual(nil)
	tiles := ggui.View(shown, func(l layout) ggui.Widget {
		if len(l.tiles) == 0 {
			text := tr("Choose Customize to put some on it.")
			if l.edit {
				text = tr("Turn one on above.")
			}
			return widget.Box(widget.Center(widget.Column(
				widget.Text(tr("No tiles on the page")).Size(13).Color(colorDim),
				widget.Text(text).Size(13).Color(colorDim),
			).Gap(4).Align(widget.AlignCenter))).Pad(72, 0)
		}
		tile := func(t Tile) ggui.Widget {
			return overviewTile(m, t, l.edit, slices.Index(l.tiles, t), len(l.tiles), drop, dragged)
		}
		grid := func(narrow bool) ggui.Widget {
			var rows []ggui.Widget
			for _, row := range tileRows(l.tiles, narrow) {
				var cells []ggui.Widget
				used := 0
				for _, t := range row {
					span := tileSpan(t.Size)
					if narrow {
						span = 6
					}
					used += span
					cells = append(cells, widget.Flex(tile(t), float64(span)))
				}
				if len(row) == 1 && used == 6 {
					// A tile with a row to itself is as tall as it is.
					rows = append(rows, tile(row[0]))
					continue
				}
				if used < 6 {
					cells = append(cells, widget.Flex(widget.Box(), float64(6-used)))
				}
				rows = append(rows, widget.Row(cells...).Gap(tileGap).Align(widget.AlignStretch))
			}
			return widget.Column(rows...).Gap(tileGap).Stretch()
		}
		return widget.Responsive(820, grid(false), grid(true))
	})
	summary := ggui.Derived(func() string {
		if m.OverviewEdit.Get() {
			return tr("Editing layout · drag a tile to move it")
		}
		if c := sandboxCounts(m); c.total > 0 {
			return tr("%d of %d running", c.running, c.total)
		}
		return ""
	})
	actions := ggui.View(m.OverviewEdit, func(edit bool) ggui.Widget {
		if edit {
			return widget.Row(
				ui.Button(tr("Reset to default"), m.ResetOverview).Ghost().Size(ui.ButtonSmall),
				ui.Button(tr("Cancel"), m.CancelOverview).Outline().Size(ui.ButtonSmall),
				ui.Button(tr("Done"), m.DoneOverview).Size(ui.ButtonSmall),
			).Gap(8).Align(widget.AlignCenter)
		}
		return ui.Button(tr("Customize"), m.EditOverview).Outline().Size(ui.ButtonSmall)
	})
	// What is said over the tiles, an alert or the editor's switches, keeps
	// its own space above it, so the tiles sit right under the page title.
	body := widget.Column(
		pageTitleRow(tr("Overview"), summary, actions),
		engineAlert(m), appUpdateAlert(m),
		ggui.If(m.OverviewEdit, func() ggui.Widget { return widget.Box(tileChips(m)).Pad(16, 0, 0, 0) }),
		widget.Box(tiles).Pad(16, 0, 0, 0),
	).Stretch()
	// The page has the panel's whole width, as the lists' pages have.
	return widget.Scroll(widget.Padding(body, 18, pageSide, 24, pageSide))
}

// tileRows breaks tiles into the page's rows: a row takes tiles until
// their widths fill it. On a narrow page each has a row of its own.
func tileRows(tiles []Tile, narrow bool) [][]Tile {
	var rows [][]Tile
	var row []Tile
	used := 0
	for _, t := range tiles {
		span := tileSpan(t.Size)
		if narrow {
			span = 6
		}
		if used+span > 6 && len(row) > 0 {
			rows, row, used = append(rows, row), nil, 0
		}
		row, used = append(row, t), used+span
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return rows
}

// tileTitle is what a tile is called.
func tileTitle(id string) string {
	switch id {
	case TileAttention:
		return tr("Needs attention")
	case TileUsage:
		return tr("Usage")
	case TileSources:
		return tr("Sandboxes")
	case TileTop:
		return tr("Top by CPU")
	case TilePorts:
		return tr("Published ports")
	case TileResources:
		return tr("Resources")
	case TileNetwork:
		return tr("Network")
	case TileGraph:
		return tr("Chart")
	case TileMap:
		return tr("Connections")
	case TileEngine:
		return tr("Engine")
	case TileQuick:
		return tr("Quick start")
	}
	return id
}

// tileTitleOf is what a tile on the page is called, which says what it
// was set to show.
func tileTitleOf(t Tile) string {
	switch t.ID {
	case TileTop:
		switch t.Option("by") {
		case MetricMemory:
			return tr("Top by memory")
		case MetricNetwork:
			return tr("Top by network")
		}
	case TileGraph:
		title := metricTitle(t.Option("metric"))
		if of := t.Option("of"); of != ScopeAll {
			title += " · " + scopeTitle(of)
		}
		return title
	case TileMap:
		if of := t.Option("of"); of != ScopeAll {
			return tr("Connections") + " · " + scopeTitle(of)
		}
	}
	return tileTitle(t.ID)
}

// tileOptionsMenu is the menu that sets what a tile shows: each option of
// its kind, with the value it has ticked. A kind without options has none.
func tileOptionsMenu(m *Model, t Tile, title string) ggui.Widget {
	options := tileOptions(t.ID)
	if len(options) == 0 {
		return nil
	}
	key := t.Key()
	var entries []ggui.Widget
	for i, o := range options {
		if i > 0 {
			entries = append(entries, ui.MenuSeparator())
		}
		entries = append(entries, ui.MenuLabel(o.Title()))
		for _, c := range o.Choices {
			option, value := o.Key, c.Value
			entries = append(entries, ui.MenuCheckbox(c.Label(), ggui.Bind(
				func() bool { return t.Option(option) == value },
				func(bool) { m.SetTileOption(key, option, value) },
			)))
		}
	}
	menu := ui.MenuWith(glyph(lucide.SlidersHorizontal, 14).Color(colorGray), entries...).Name(tr("Options of %s", title))
	menu.Popup().Align(widget.PopupEnd)
	return tip(uitheme.Override(func(th *uitheme.Theme) {
		*th = *ui.ButtonDefault.Restyle(ui.ButtonOutline.Restyle(th, ui.ButtonGhost.Base), ui.ButtonIconSmall.Base)
	}, menu), tr("Options"))
}

// tileSizeName is what a width is named by, and how much of its mark is
// filled: a third, a half or all of it.
func tileSizeName(size rune) (name string, share float64) {
	switch size {
	case TileThird:
		return tr("One third of the page"), .34
	case TileHalf:
		return tr("Half of the page"), .5
	}
	return tr("All of the page"), 1
}

// The looks of the editor's small controls: a width's button, 24 by 20, and
// the one of the width the tile has.
var (
	tileWidthSize = ui.NewVariant("tile width", func(*uitheme.Theme) ui.ButtonSize {
		return ui.ButtonSize{Height: 20, Pad: ggui.Insets(0, 5), Radius: 5}
	})
	tileWidthOn = ui.NewVariant("tile width on", func(t *uitheme.Theme) ui.ButtonStyle {
		return ui.ButtonStyle{Fill: colorStrong, Hover: colorStrong, Label: t.Fg, HoverLabel: t.Fg}
	})
	tileChipSize = ui.NewVariant("tile chip", func(*uitheme.Theme) ui.ButtonSize {
		return ui.ButtonSize{Height: 28, Radius: 14}
	})
	tileToolSize = ui.NewVariant("tile tool", func(*uitheme.Theme) ui.ButtonSize {
		return ui.ButtonSize{Height: 24, Square: true, Radius: 6, IconSize: 14}
	})
)

// tileChips are the editor's switches, one a tile: a pill, whole while the
// tile is on the page and dashed while it is off.
func tileChips(m *Model) ggui.Widget {
	chips := make([]ggui.Widget, 0, len(overviewTiles)+1)
	chips = append(chips, widget.Box(dimText(tr("Tiles"))).Pad(6, 4, 6, 0))
	for _, t := range overviewTiles {
		id := t.ID
		on := ggui.Derived(func() bool {
			// A kind the page holds several of is always there to add.
			return !tileMulti(id) && slices.ContainsFunc(m.Overview.Get(), func(t Tile) bool { return t.ID == id })
		})
		chips = append(chips, ggui.View(on, func(on bool) ggui.Widget {
			icon, col := lucide.Plus, colorGray
			var text color.Color = colorGray
			if on {
				icon, col, text = lucide.Check, colorBlue, uitheme.Fg
			}
			face := widget.Row(glyph(icon, 13).Color(col), widget.Text(tileTitle(id)).Size(13).Color(text).NoWrap()).
				Gap(6).Align(widget.AlignCenter)
			return tileChip(face, on, tileTitle(id), func() { m.ToggleTile(id) })
		}))
	}
	return widget.Wrap(chips...).Gap(8)
}

// tileChip is one of the editor's pills.
func tileChip(face ggui.Widget, on bool, name string, toggle func()) ggui.Widget {
	hover := ggui.State(false)
	body := widget.Box(face).Pad(5, 11, 5, 8)
	var pill ggui.Widget
	if on {
		pill = widget.AnimatedBox(body).Radius(14).Fill(uitheme.Muted).
			BindBorderColor(ggui.Map(hover, func(over bool) color.Color {
				if over {
					return colorGray
				}
				return colorStrong
			})).Duration(hoverDuration)
		pill = widget.Box(pill).Radius(14).Border(1, colorStrong)
	} else {
		pill = dashedBorder(body, 14, colorStrong)
	}
	return widget.Pointer(ui.ButtonWith(pill, toggle).Ghost().Name(name).Size(tileChipSize)).OnHover(hover.Set)
}

// tileBody is what a tile shows: a line beside its title, where there is
// one to see all of what it lists, and its content. A tile that is being
// edited is live false: its content answers no click.
type tileBody struct {
	sub     ggui.Widget
	open    func()
	content ggui.Widget
}

func tileBodyOf(m *Model, t Tile, live bool) tileBody {
	switch t.ID {
	case TileAttention:
		return attentionTile(m, live)
	case TileUsage:
		return usageTile(m)
	case TileSources:
		return sourcesTile(m, live)
	case TileTop:
		return topTile(m, t, live)
	case TilePorts:
		return portsTile(m, t, live)
	case TileNetwork:
		return networkTile(m, t, live)
	case TileGraph:
		return graphTile(m, t)
	case TileMap:
		opts := mapOptions{Scope: t.Option("of"), Builtin: t.Option("builtin") == "show"}
		return tileBody{
			sub:     dimText(tr("how what runs is reached")),
			content: widget.Box(connectionMapView(m, opts, 300, live)).Pad(4, 0, 6, 0),
		}
	case TileResources:
		return resourcesTile(m, live)
	case TileEngine:
		return tileBody{sub: dimText("rungvx"), content: widget.Box(engineSummary(m)).Pad(4, 0, 6, 0)}
	}
	if !live {
		return tileBody{content: tileNote(tr("Presets for the workloads gvx documents. Each runs as one sandbox."))}
	}
	return tileBody{sub: dimText(tr("Presets")), content: widget.Box(recipeCards(m)).Pad(6, 0, 8, 0)}
}

// tilePad is the space inside a tile's frame.
var tilePad = ggui.Insets(12, 16, 10, 16)

// overviewTile is a tile on the page: its frame, its title's row, and its
// content. While the page is edited the frame is dashed, the row holds the
// tile's controls, the content is dimmed, and the tile is dragged onto
// another to go beside it.
func overviewTile(m *Model, t Tile, edit bool, at, n int, drop *ggui.StateValue[tileDrop], dragged *ggui.StateValue[string]) ggui.Widget {
	id, title := t.Key(), tileTitleOf(t)
	body := tileBodyOf(m, t, !edit)
	heading := widget.Text(title).Size(13).Weight(ggui.WeightSemibold).NoWrap()

	if !edit {
		head := []ggui.Widget{heading}
		if body.sub != nil {
			head = append(head, body.sub)
		}
		head = append(head, widget.Spacer())
		if body.open != nil {
			head = append(head, quietLink(tr("Open"), body.open).Name(tr("View all of %s", title)))
		}
		// What it shows is changed where it is read, and kept at once.
		if menu := tileOptionsMenu(m, t, title); menu != nil {
			head = append(head, menu)
		}
		return widget.Box(widget.Column(
			widget.Box(widget.Row(head...).Gap(8).Align(widget.AlignCenter)).Height(tileHeadHeight),
			body.content,
		).Stretch()).Padding(tilePad).Radius(10).Border(1, colorBorder)
	}

	// How wide: a third, a half or all of the page, each a bar filled so far.
	widths := make([]ggui.Widget, len(tileSizes))
	for i, size := range tileSizes {
		name, share := tileSizeName(size)
		col := colorGray
		if size == t.Size {
			col = uitheme.Fg
		}
		bar := widget.Box(widget.Row(widget.Box().Width(11*share).Height(5).Radius(1).Fill(col))).
			Size(14, 8).Pad(1.5).Radius(2.5).Border(1, col)
		b := ui.ButtonWith(bar, func() { m.SizeTile(id, size) }).Name(name + " — " + title).Size(tileWidthSize)
		if size == t.Size {
			b = b.Variant(tileWidthOn)
		} else {
			b = b.Ghost()
		}
		widths[i] = tip(b, name)
	}
	// The steps earlier and later show under the pointer: a tile is dragged
	// first, and stepped where dragging is not at hand.
	over := ggui.State(false)
	tool := func(g *icons.Glyph, name, hint string, fn func()) *ui.ButtonWidget {
		return ui.ButtonWith(glyph(g, 14).Color(colorGray), fn).Name(name).Size(tileToolSize).Ghost()
	}
	steps := widget.Opacity(widget.Row(
		tip(tool(lucide.ChevronLeft, tr("Move %s earlier", title), tr("Move earlier"), func() { m.MoveTile(id, at-1) }).Disabled(at == 0), tr("Move earlier")),
		tip(tool(lucide.ChevronRight, tr("Move %s later", title), tr("Move later"), func() { m.MoveTile(id, at+1) }).Disabled(at == n-1), tr("Move later")),
	), 0).BindOpacity(ggui.Map(over, func(over bool) float64 {
		if over {
			return 1
		}
		return 0
	}))
	controlCells := []ggui.Widget{steps}
	if menu := tileOptionsMenu(m, t, title); menu != nil {
		controlCells = append(controlCells, menu)
	}
	controlCells = append(controlCells,
		widget.Box(widget.Row(widths...)).Pad(2).Radius(7).Fill(uitheme.Muted),
		tip(tool(lucide.X, tr("Remove %s from the page", title), tr("Remove"), func() { m.RemoveTile(id) }), tr("Remove")),
	)
	controls := widget.Row(controlCells...).Gap(4).Align(widget.AlignCenter)
	frame := widget.Pointer(dashedBorder(widget.Box(widget.Column(
		widget.Box(widget.Row(
			glyph(lucide.GripVertical, 14).Color(colorDim),
			widget.Expanded(heading.Ellipsis()),
			controls,
		).Gap(6).Align(widget.AlignCenter)).Height(tileHeadHeight),
		widget.Opacity(body.content, 0.5),
	).Stretch()).Padding(tilePad), 10, colorStrong)).OnHover(over.Set).Cursor(ggui.CursorShapeMove)

	// Where the tile being dragged would land shows as a line in the gap at
	// this one's side: its left for before it, its right for after.
	side := ggui.Map(drop, func(d tileDrop) int {
		switch {
		case d.ID != id:
			return 0
		case d.Before:
			return -1
		}
		return 1
	})
	mark := func(at int) ggui.Widget {
		fill := ggui.Map(side, func(s int) color.Color {
			if s == at {
				return rgb(0x60a5fa)
			}
			return color.RGBA{}
		})
		return widget.AnimatedBox(widget.Box()).Radius(1.5).BindFill(fill).Duration(hoverDuration)
	}
	before := func(d widget.Dropped[string]) bool { return d.Pos.X < d.Size.W/2 }
	zone := widget.DropZone(
		&dropSidesWidget{child: frame, before: mark(-1), after: mark(1)},
		func(d widget.Dropped[string]) {
			drop.Set(tileDrop{})
			m.DropTile(d.Value, id, before(d))
		},
	).Accept(func(v string) bool { return v != id }).
		OnOver(func(d widget.Dropped[string]) { drop.Set(tileDrop{ID: id, Before: before(d)}) }).
		OnHover(func(over bool) {
			if !over && ggui.Peek(drop).ID == id {
				drop.Set(tileDrop{})
			}
		})
	// The tile that is dragged fades where it was.
	faded := widget.Opacity(zone, 1).BindOpacity(ggui.Map(dragged, func(d string) float64 {
		if d == id {
			return .35
		}
		return 1
	}))
	return widget.DragSource(faded, id).
		OnDragStart(func() { dragged.Set(id) }).
		OnDragEnd(func(bool) { drop.Set(tileDrop{}); dragged.Set("") })
}

// dropSidesWidget draws, in the gaps at its child's left and right, the
// marks that say a dragged tile would land there. They take no room: the
// tile is where it is without them.
type dropSidesWidget struct {
	child, before, after ggui.Widget
}

// dropMarkWidth is how thick the mark at a tile's side is.
const dropMarkWidth = 3

// Layout implements ggui.Widget.
func (w *dropSidesWidget) Layout(c ggui.Constraints, env ggui.Env) ggui.Size {
	size := w.child.Layout(c, env)
	mark := ggui.Tight(ggui.Sz(dropMarkWidth, size.H))
	w.before.Layout(mark, env)
	w.after.Layout(mark, env)
	return size
}

// Paint implements ggui.Widget.
func (w *dropSidesWidget) Paint(dst *ggui.Canvas, r ggui.Rect) {
	dst.Paint(w.child, r)
	size := ggui.Sz(dropMarkWidth, r.Size.H)
	out := (tileGap + dropMarkWidth) / 2.0
	dst.Paint(w.before, ggui.Rct(ggui.Pt(r.Origin.X-out, r.Origin.Y), size))
	dst.Paint(w.after, ggui.Rct(ggui.Pt(r.Origin.X+r.Size.W+out-dropMarkWidth, r.Origin.Y), size))
}

// ---- What the tiles show --------------------------------------------------

// tileNote is a tile's content when it has nothing to list.
func tileNote(text string) ggui.Widget {
	return widget.Box(widget.Text(text).Size(13).Color(colorDim)).Pad(6, 0, 8, 0)
}

// tileRow is a line of a tile under the hairline that parts it from the
// one before: 32 tall, and going somewhere when onTap is not nil.
func tileRow(row ggui.Widget, onTap func()) ggui.Widget {
	line := widget.Box().Height(1).Fill(uitheme.Muted)
	if onTap == nil {
		return widget.Column(line, widget.Box(widget.Row(widget.Expanded(row)).Align(widget.AlignCenter)).Height(31)).Stretch()
	}
	hover := ggui.State(false)
	fill := ggui.Map(hover, func(over bool) color.Color {
		if over {
			return uitheme.Muted.Alpha(.6)
		}
		return color.RGBA{}
	})
	return widget.Column(line, widget.Tap(
		widget.AnimatedBox(widget.Row(widget.Expanded(row)).Align(widget.AlignCenter)).Height(31).BindFill(fill).Duration(hoverDuration), onTap).
		OnHover(hover.Set).Cursor(ggui.CursorShapePointer)).Stretch()
}

// tileLine is one line of a tile: a mark, a name, what there is to say of
// it, and a value at the right. It goes somewhere when onTap is not nil.
func tileLine(mark ggui.Widget, name, note, value string, onTap func()) ggui.Widget {
	var cells []ggui.Widget
	if mark != nil {
		cells = append(cells, mark)
	}
	cells = append(cells, widget.Text(name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis())
	if note == "" {
		// Nothing between them: the value has the room the name leaves.
		cells = append(cells, widget.Expanded(widget.Text(value).Size(13).Color(colorGray).NoWrap().Ellipsis().Align(1)))
	} else {
		// The note and the value each take what they need, the value at the
		// end, and both give way, cut short, when the line has not the room:
		// a long list of ports neither crowds the note out nor runs past
		// the tile.
		cells = append(cells, widget.Shrinkable(widget.Text(note).Size(13).Color(colorGray).NoWrap().Ellipsis()), widget.Spacer())
		if value != "" {
			cells = append(cells, widget.Shrinkable(widget.Text(value).Size(13).Color(colorGray).NoWrap().Ellipsis()))
		}
	}
	return tileRow(widget.Row(cells...).Gap(10).Align(widget.AlignCenter), onTap)
}

// tileStat is a figure a tile leads with: what it counts, the figure, and
// what it is out of.
func tileStat(label string, value, of ggui.Readable[string]) ggui.Widget {
	return widget.Column(
		dimText(label),
		widget.Row(
			widget.TextOf(value).Size(20).Weight(ggui.WeightMedium).NoWrap(),
			widget.TextOf(of).Size(12).Color(colorDim).NoWrap(),
		).Gap(6).Align(widget.AlignBaseline),
	).Gap(2)
}

// tileStats are a tile's figures in a line, over its rows.
func tileStats(stats ...ggui.Widget) ggui.Widget {
	return widget.Box(widget.Row(stats...).Gap(36)).Pad(6, 0, 12, 0)
}

// tileMark is the dot of a line, in a state's color.
func tileMark(c color.Color) ggui.Widget { return stateDot(c) }

// everyUnit lists all that the Sandboxes page can: every source's rows,
// unfolded and unfiltered, without the heads.
func everyUnit(m *Model) []unit {
	q := unitsQuery{
		Rows:  m.Rows.Get(),
		Exts:  m.ExtRows.Get(),
		Scope: ScopeAll,
	}
	if m.ContainersOpen.Get() {
		q.Containers = m.DockerContainers.Get().Items
	}
	if m.PodsOpen.Get() {
		q.Pods, q.PodRows = sortPods(m.Pods.Get().Items), true
	}
	units, _ := listUnits(q)
	return units
}

// unitColor is the color of a row's state, and its state in a few words.
func unitColor(u unit) (color.Color, string) {
	switch u.Kind {
	case unitContainer:
		c, text, _ := containerStatus(u.C)
		return c, text
	case unitPod:
		s := u.P.Summarize()
		return healthColor(s.Health()), s.Status
	}
	return stateColor(u.Row.State), statusText(u.Row.State)
}

// unitFailed reports whether a row is one to look at: a sandbox that
// failed, a container that exited with an error, a pod that is failing.
func unitFailed(u unit) bool {
	switch u.Kind {
	case unitContainer:
		c, _, _ := containerStatus(u.C)
		return c == colorRed
	case unitPod:
		return u.P.Summarize().Health() == kubeapi.Failing
	}
	return u.Row.State.Status == sandbox.Failed
}

// tileItem is a line of a tile that lists the Sandboxes page's rows.
type tileItem struct {
	key               string
	col               color.Color
	name, note, value string
}

// itemLines are the lines of items, each opening its row in the Sandboxes
// page's sheet, or what the tile says with none.
func itemLines(m *Model, items ggui.Readable[[]tileItem], live bool, none string) ggui.Widget {
	return ggui.View(items, func(items []tileItem) ggui.Widget {
		if len(items) == 0 {
			return tileNote(none)
		}
		lines := make([]ggui.Widget, 0, len(items))
		for _, it := range items {
			var open func()
			if live {
				open = func() { m.OpenUnit(it.key) }
			}
			lines = append(lines, tileLine(tileMark(it.col), it.name, it.note, it.value, open))
		}
		return widget.Column(lines...).Gap(0).Stretch()
	})
}

func attentionTile(m *Model, live bool) tileBody {
	all := ggui.Derived(func() []tileItem {
		var out []tileItem
		for _, u := range everyUnit(m) {
			if u.Kind == unitHead || !unitFailed(u) {
				continue
			}
			_, state := unitColor(u)
			out = append(out, tileItem{key: u.key(), col: colorRed, name: u.name(), note: state, value: u.source()})
		}
		return out
	}).WithEqual(nil)
	shown := ggui.Map(all, func(items []tileItem) []tileItem { return items[:min(len(items), tileLines)] }).WithEqual(nil)
	count := widget.TextOf(ggui.Map(all, func(items []tileItem) string {
		if len(items) == 0 {
			return ""
		}
		return trn(len(items), "%d item", "%d items")
	})).Size(12).Color(colorDim).NoWrap()
	return tileBody{
		sub:     count,
		open:    func() { m.ShowScope(ScopeAll) },
		content: itemLines(m, shown, live, tr("Nothing failed. What does shows here.")),
	}
}

// sourceUse is what a source's rows use together.
type sourceUse struct {
	scope string
	u     Usage
	ok    bool
}

func usageTile(m *Model) tileBody {
	uses := ggui.Derived(func() []sourceUse {
		by := map[string]*sourceUse{}
		add := func(scope string, u Usage) {
			s := by[scope]
			if s == nil {
				s = &sourceUse{scope: scope, ok: true}
				s.u.HasCPU = true
				by[scope] = s
			}
			s.u.CPU += u.CPU
			s.u.HasCPU = s.u.HasCPU && u.HasCPU
			s.u.Memory += u.Memory
			if u.HasNet {
				s.u.Rx, s.u.Tx, s.u.HasNet = s.u.Rx+u.Rx, s.u.Tx+u.Tx, true
			}
		}
		usage := m.SandboxUsage.Get()
		for _, r := range m.Rows.Get() {
			if u, ok := usage[r.Spec.ID]; ok && r.State.Status.Active() {
				add(sandboxScope(r.Spec), u)
			}
		}
		for _, u := range m.ContainerUsage.Get() {
			add(ScopeDocker, u)
		}
		var out []sourceUse
		for _, scope := range scopes {
			if s := by[scope]; s != nil {
				out = append(out, *s)
			}
		}
		return out
	}).WithEqual(nil)
	total := ggui.Derived(func() usageView {
		var sum Usage
		sum.HasCPU = true
		ok := false
		add := func(all map[string]Usage) {
			for _, u := range all {
				ok = true
				sum.CPU += u.CPU
				sum.HasCPU = sum.HasCPU && u.HasCPU
				sum.Memory += u.Memory
				if u.HasNet {
					sum.Rx, sum.Tx, sum.HasNet = sum.Rx+u.Rx, sum.Tx+u.Tx, true
				}
			}
		}
		add(m.SandboxUsage.Get())
		// The Docker Engine's sandbox counts its containers already; those
		// that are sandboxes themselves are counted here.
		add(m.ContainerUsage.Get())
		return usageOf(sum, ok)
	})
	rows := ggui.View(uses, func(uses []sourceUse) ggui.Widget {
		if len(uses) == 0 {
			return tileNote(tr("Nothing is running."))
		}
		lines := make([]ggui.Widget, 0, len(uses))
		for _, s := range uses {
			v := usageOf(s.u, s.ok)
			value := v.CPU + " · " + v.Mem
			if s.u.HasNet {
				value += " · " + v.NetShort
			}
			lines = append(lines, tileLine(nil, scopeTitle(s.scope), "", value, nil))
		}
		return widget.Column(lines...).Gap(0).Stretch()
	})
	none := ggui.Const("")
	return tileBody{
		sub: dimText(tr("by source")),
		content: widget.Column(
			tileStats(
				tileStat(tr("CPU"), ggui.Map(total, func(v usageView) string { return v.CPU }), none),
				tileStat(tr("Memory"), ggui.Map(total, func(v usageView) string { return v.Mem }), none),
				tileStat(tr("Network"), ggui.Map(total, func(v usageView) string { return v.NetShort }), none),
			),
			rows,
		).Stretch(),
	}
}

func sourcesTile(m *Model, live bool) tileBody {
	type count struct {
		scope string
		n     unitCounts
	}
	counts := ggui.Derived(func() []count {
		q := m.unitsQuery()
		q.Scope, q.Query, q.Status, q.Projects = ScopeAll, "", "", false
		_, by := listUnits(q)
		var out []count
		for _, scope := range scopes {
			if n, ok := by[scope]; ok && scope != ScopeAll && n.Total > 0 {
				out = append(out, count{scope, n})
			}
		}
		return out
	}).WithEqual(nil)
	total := ggui.Derived(func() sandboxCount { return sandboxCounts(m) })
	pods := ggui.Derived(func() [2]int {
		if !m.PodsOpen.Get() {
			return [2]int{}
		}
		running, all, _ := podCounts(m.Pods.Get().Items)
		return [2]int{running, all}
	})
	rows := ggui.View(counts, func(counts []count) ggui.Widget {
		if len(counts) == 0 {
			return tileNote(tr("No sandboxes yet. New sandbox makes one from an image."))
		}
		lines := make([]ggui.Widget, 0, len(counts))
		for _, c := range counts {
			col := colorGray
			if c.n.Running > 0 {
				col = colorGreen
			}
			var open func()
			if live {
				open = func() { m.ShowScope(c.scope) }
			}
			lines = append(lines, tileLine(tileMark(col), scopeTitle(c.scope), "", tr("%d of %d", c.n.Running, c.n.Total), open))
		}
		return widget.Column(lines...).Gap(0).Stretch()
	})
	stats := ggui.View(ggui.Map(pods, func(p [2]int) bool { return p[1] > 0 }), func(withPods bool) ggui.Widget {
		cells := []ggui.Widget{tileStat(tr("Running"),
			ggui.Map(total, func(c sandboxCount) string { return itoa(c.running) }),
			ggui.Map(total, func(c sandboxCount) string { return tr("of %s", itoa(c.total)) }))}
		if withPods {
			cells = append(cells, tileStat(tr("Pods"),
				ggui.Map(pods, func(p [2]int) string { return itoa(p[0]) }),
				ggui.Map(pods, func(p [2]int) string { return tr("of %s", itoa(p[1])) })))
		}
		return tileStats(cells...)
	})
	return tileBody{
		open:    func() { m.ShowScope(ScopeAll) },
		content: widget.Column(stats, rows).Stretch(),
	}
}

// unitUse is what a row of the Sandboxes page uses, where it is sampled:
// a sandbox's, an extension's, or a container's.
func unitUse(u unit, sandboxes, containers map[string]Usage) (Usage, bool) {
	switch u.Kind {
	case unitSandbox:
		use, ok := sandboxes[u.Row.Spec.ID]
		return use, ok && u.Row.State.Status.Active()
	case unitContainer:
		use, ok := containers[u.C.ID]
		return use, ok
	}
	return Usage{}, false
}

// rankedItems are the rows that use the most of something, most first:
// rank is how much a row uses of it, with ok false for one it is not known
// of, and text how that is written.
func rankedItems(m *Model, rank func(Usage) (float64, bool), text func(Usage) string) ggui.Readable[[]tileItem] {
	return ggui.Derived(func() []tileItem {
		sandboxes, containers := m.SandboxUsage.Get(), m.ContainerUsage.Get()
		type used struct {
			it tileItem
			by float64
		}
		var all []used
		for _, u := range everyUnit(m) {
			use, ok := unitUse(u, sandboxes, containers)
			if !ok {
				continue
			}
			by, known := rank(use)
			if !known {
				continue
			}
			col, _ := unitColor(u)
			all = append(all, used{tileItem{key: u.key(), col: col, name: u.name(), value: text(use)}, by})
		}
		sort.SliceStable(all, func(i, j int) bool { return all[i].by > all[j].by })
		out := make([]tileItem, 0, tileLines)
		for _, u := range all[:min(len(all), tileLines-1)] {
			out = append(out, u.it)
		}
		return out
	}).WithEqual(nil)
}

func topTile(m *Model, t Tile, live bool) tileBody {
	rank := func(u Usage) (float64, bool) { return u.CPU, u.HasCPU }
	text := func(u Usage) string { return cpuText(u.CPU) }
	switch t.Option("by") {
	case MetricMemory:
		rank = func(u Usage) (float64, bool) { return float64(u.Memory), true }
		text = func(u Usage) string { return humanBytes(u.Memory) }
	case MetricNetwork:
		rank = func(u Usage) (float64, bool) { return u.Rx + u.Tx, u.HasNet }
		text = func(u Usage) string { return "↓" + rateShort(u.Rx) + " ↑" + rateShort(u.Tx) }
	}
	return tileBody{
		open:    func() { m.ShowScope(ScopeAll) },
		content: itemLines(m, rankedItems(m, rank, text), live, tr("Nothing is running.")),
	}
}

// networkTile is what is received and sent now, by all that runs, and the
// rows that receive and send the most: now, or since they started.
func networkTile(m *Model, t Tile, live bool) tileBody {
	rank := func(u Usage) (float64, bool) { return u.Rx + u.Tx, u.HasNet }
	text := func(u Usage) string { return "↓" + rateShort(u.Rx) + " ↑" + rateShort(u.Tx) }
	sub := tr("now")
	if t.Option("by") == "total" {
		rank = func(u Usage) (float64, bool) { return float64(u.RxTotal + u.TxTotal), u.Counted }
		text = func(u Usage) string {
			return "↓" + humanBytes(int64(u.RxTotal)) + " ↑" + humanBytes(int64(u.TxTotal))
		}
		sub = tr("since start")
	}
	total := ggui.Derived(func() Usage {
		var sum Usage
		for _, all := range []map[string]Usage{m.SandboxUsage.Get(), m.ContainerUsage.Get()} {
			for _, u := range all {
				if u.HasNet {
					sum.Rx, sum.Tx, sum.HasNet = sum.Rx+u.Rx, sum.Tx+u.Tx, true
				}
			}
		}
		return sum
	})
	rate := func(pick func(Usage) float64) ggui.Readable[string] {
		return ggui.Map(total, func(u Usage) string {
			if !u.HasNet {
				return "—"
			}
			return rateText(pick(u))
		})
	}
	none := ggui.Const("")
	return tileBody{
		sub: dimText(sub),
		open: func() {
			m.UnitSort.Set(UnitSort{Key: UnitSortNetwork, Desc: true})
			m.ShowScope(ScopeAll)
		},
		content: widget.Column(
			tileStats(
				tileStat(tr("Received"), rate(func(u Usage) float64 { return u.Rx }), none),
				tileStat(tr("Sent"), rate(func(u Usage) float64 { return u.Tx }), none),
			),
			itemLines(m, rankedItems(m, rank, text), live, tr("Nothing is running.")),
		).Stretch(),
	}
}

// graphTile is a chart of what is used over the last minutes: a metric,
// of everything or of one source, drawn as the tile was set.
func graphTile(m *Model, t Tile) tileBody {
	metric, of := t.Option("metric"), t.Option("of")
	key := HistoryAll
	if of != ScopeAll {
		key = historyScope + of
	}
	span := 5 * time.Minute
	switch t.Option("span") {
	case "1m":
		span = time.Minute
	case "10m":
		span = 10 * time.Minute
	}
	now := ggui.Map(usageNow(m, key), func(p UsagePoint) string {
		if p.At.IsZero() {
			return ""
		}
		switch metric {
		case MetricMemory:
			return humanBytes(p.Memory)
		case MetricNetwork:
			return netText(p.Rx, p.Tx)
		}
		return cpuText(p.CPU)
	})
	return tileBody{
		sub:     widget.TextOf(now).Size(12).Color(colorDim).NoWrap(),
		content: widget.Box(usageChart(m, key, metric, t.Option("style"), span, 132)).Pad(4, 0, 6, 0),
	}
}

func portsTile(m *Model, t Tile, live bool) tileBody {
	conflicts := t.Option("conflicts") == "show"
	items := ggui.Derived(func() []tileItem {
		var out []tileItem
		// First what could not be published: a port something else has.
		if conflicts {
			waiting := map[string]bool{}
			for _, r := range m.Rows.Get() {
				for _, b := range r.State.Busy {
					if len(out) == tileLines {
						break
					}
					waiting[r.Spec.ID+" "+b.Host] = true
					out = append(out, tileItem{key: unitSandboxPrefix + r.Spec.ID, col: colorAmber, name: r.Spec.Name,
						note: tr("port in use"), value: b.Host})
				}
			}
			for _, c := range m.PortConflicts.Get() {
				if len(out) == tileLines || time.Since(c.At) > 10*time.Minute {
					break
				}
				if waiting[c.Sandbox+" "+c.Port] {
					continue
				}
				out = append(out, tileItem{key: unitSandboxPrefix + c.Sandbox, col: colorAmber, name: c.Name,
					note: tr("port was in use at %s", c.At.Format("15:04")), value: c.Port})
			}
		}
		for _, u := range everyUnit(m) {
			if len(out) == tileLines {
				break
			}
			ports := ""
			switch u.Kind {
			case unitSandbox:
				if len(u.Row.Spec.Ports) > 0 || len(u.Row.State.Ports) > 0 {
					ports = portsSummary(u.Row)
				}
			case unitContainer:
				if slices.ContainsFunc(containerPorts(u.C), func(p dockerapi.Port) bool { return p.PublicPort != 0 }) {
					ports = containerPortsSummary(u.C)
				}
			}
			if ports == "" || ports == "—" {
				continue
			}
			col, _ := unitColor(u)
			// Whose port it is: a sandbox's, a Compose project's, an
			// extension's.
			out = append(out, tileItem{key: u.key(), col: col, name: u.name(), note: u.source(), value: ports})
			if len(out) == tileLines {
				break
			}
		}
		for _, f := range m.Forwards.Get() {
			if len(out) == tileLines {
				break
			}
			col := colorGreen
			if f.Err != "" {
				col = colorAmber
			}
			out = append(out, tileItem{
				key:   "",
				col:   col,
				name:  f.TargetText(),
				note:  "Kubernetes · " + f.Target.Namespace,
				value: f.Address(),
			})
		}
		return out
	}).WithEqual(nil)
	return tileBody{content: itemLines(m, items, live, tr("Nothing is published on this computer."))}
}

func resourcesTile(m *Model, live bool) tileBody {
	line := func(icon *icons.Glyph, name string, count, more ggui.Readable[string], open func()) ggui.Widget {
		if !live {
			open = nil
		}
		return tileRow(widget.Row(
			glyph(icon, 14).Color(colorGray),
			widget.Text(name).Size(13).Weight(ggui.WeightMedium).NoWrap(),
			widget.Spacer(),
			widget.TextOf(more).Size(13).Color(colorGray).NoWrap(),
			widget.Box(widget.TextOf(count).Size(13).NoWrap().Align(1)).Width(28),
		).Gap(10).Align(widget.AlignCenter), open)
	}
	sizeOf := func(kind string) ggui.Readable[string] {
		return ggui.Map(m.Disk, func(d []rungv.DiskUsage) string { return diskSize(d, kind) })
	}
	networks := ggui.Derived(func() string {
		if l := m.DockerNetworks.Get(); m.ContainersOpen.Get() && l.Loaded && l.Err == "" {
			return itoa(len(l.Items))
		}
		return "—"
	})
	snapshots := ggui.Map(m.Snapshots, func(s []sandbox.Snapshot) string {
		var sum int64
		for _, x := range s {
			sum += x.Size
		}
		if sum == 0 {
			return ""
		}
		return formatBytes(sum)
	})
	return tileBody{content: widget.Column(
		line(lucide.Layers, tr("Images"), ggui.Map(m.Images, func(l Listing[rungv.Image]) string { return itoa(len(l.Items)) }), sizeOf("Images"), func() { m.Go(PageImages) }),
		line(lucide.HardDrive, tr("Volumes"), ggui.Map(m.Volumes, func(l Listing[rungv.Volume]) string { return itoa(len(l.Items)) }), sizeOf("Local Volumes"), func() { m.Go(PageVolumes) }),
		line(lucide.Network, tr("Networks"), networks, ggui.Const(""), func() { m.Go(PageNetworks) }),
		line(lucide.Camera, tr("Snapshots"), ggui.Map(m.Snapshots, func(s []sandbox.Snapshot) string { return itoa(len(s)) }), snapshots, func() { m.Go(PageSnapshots) }),
	).Gap(0).Stretch()}
}
