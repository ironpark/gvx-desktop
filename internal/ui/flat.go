package ui

import (
	"image/color"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/layout"
	"github.com/ironpark/ggui/property"
	"github.com/ironpark/ggui/ui"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"
)

// The pages are flat: what groups them is hairlines and space, and a list
// is rows on the page itself. These are the parts they share.

// The measures the flat pages keep.
const (
	pageSide      = 28.0 // the space at a page's sides
	rowRadius     = 7.0  // the corners of a row's fill
	listGutter    = 30.0 // the room at a row's start, for its arrow or its tick
	listRowHeight = 40.0
	listHeadH     = 36.0 // the column heads
	groupHeadH    = 34.0 // a group's head
	colGap        = 16.0
)

// hairline is the line between two parts of a page.
func hairline() ggui.Widget { return widget.EmptyBox().Height(1).Fill(colorBorder) }

// dimText is a label: a column's head, a fact's name.
func dimText(text string) *widget.TextWidget {
	return widget.Text(text).Size(12).Color(colorDim).NoWrap().Ellipsis()
}

// quietText is what a row says beside its name.
func quietText(text ggui.Readable[string]) *widget.TextWidget {
	return widget.TextOf(text).Size(13).Color(colorGray).NoWrap().Ellipsis()
}

// listCol is a column of a flat list: so wide, or a share of the rest.
type listCol struct {
	width, flex float64
	right       bool
	// drop is the column's turn to leave a list too narrow for all of
	// them: the columns of drop 1 go first, then those of 2, and one of
	// drop 0 stays whatever the width.
	drop int
}

// listFlexFloor is the least a column that shares the rest is to have,
// for each part of its share, before another column takes room beside it:
// a name of some twenty letters in the widest of them.
const listFlexFloor = 80.0

// listKeeps reports whether a list that has dropped the columns up to
// level still shows c.
func (c listCol) listKeeps(level int) bool { return c.drop == 0 || c.drop > level }

// listWideAt is how wide the cells of a list are for the columns it keeps
// at level to show: room for each, the gaps between them, and
// listFlexFloor for the ones that share the rest.
func listWideAt(cols []listCol, level int) float64 {
	at, n := 0.0, 0
	for _, c := range cols {
		if c.listKeeps(level) {
			at += c.width + c.flex*listFlexFloor
			n++
		}
	}
	return at + colGap*float64(max(n-1, 0))
}

// listCells lays cells out in cols, a gap between them, with as many of
// the columns that drop as the width has room for.
func listCells(cols []listCol, cells ...ggui.Widget) ggui.Widget {
	levels := 0
	for _, c := range cols {
		levels = max(levels, c.drop)
	}
	// The rows hold the same cells: what a cell keeps, it keeps as the
	// window crosses a width.
	row := listCellsOf(cols, cells, levels)
	for level := levels - 1; level >= 0; level-- {
		row = widget.Responsive(listWideAt(cols, level), listCellsOf(cols, cells, level), row)
	}
	return row
}

// listCellsOf is the row of cells, without the columns dropped at level.
func listCellsOf(cols []listCol, cells []ggui.Widget, level int) ggui.Widget {
	out := make([]ggui.Widget, 0, len(cols))
	for i, c := range cols {
		if !c.listKeeps(level) {
			continue
		}
		// A column the row has no cell for keeps its room.
		var cell ggui.Widget = widget.EmptyBox()
		if i < len(cells) && cells[i] != nil {
			cell = cells[i]
		}
		var w ggui.Widget = cell
		if c.right {
			w = widget.Row(widget.Spacer(), cell)
		}
		if c.width > 0 {
			out = append(out, widget.Box(w).Width(c.width))
		} else {
			out = append(out, widget.Flex(widget.Row(widget.Expanded(w)), c.flex))
		}
	}
	return widget.Row(out...).Gap(colGap).Align(widget.AlignCenter)
}

// listHeadsAt are a flat list's column heads, over rows whose gutter is so
// wide.
func listHeadsAt(gutter float64, cols []listCol, lead ggui.Widget, titles ...string) ggui.Widget {
	cells := make([]ggui.Widget, len(titles))
	for i, t := range titles {
		cells[i] = dimText(t)
	}
	return listHeadWidgets(gutter, cols, lead, cells...)
}

// listHeadWidgets is listHeadsAt with caller-built header cell widgets.
func listHeadWidgets(gutter float64, cols []listCol, lead ggui.Widget, cells ...ggui.Widget) ggui.Widget {
	if lead == nil {
		lead = ggui.Empty()
	}
	return widget.Column(
		widget.Row(
			widget.Box(widget.Center(lead)).Width(gutter).Height(listHeadH-1),
			widget.Expanded(listCells(cols, cells...)),
		).Align(widget.AlignCenter),
		hairline(),
	).Stretch()
}

// TableSort is a flat table's active column sort (empty Key = default order).
type TableSort struct {
	Key  string
	Desc bool
}

// nextTableSort cycles a column's sort state: default direction -> opposite -> none.
func nextTableSort(cur TableSort, key string, defaultDesc bool) TableSort {
	if key == "" {
		return TableSort{}
	}
	switch {
	case cur.Key != key:
		return TableSort{Key: key, Desc: defaultDesc}
	case cur.Desc == defaultDesc:
		return TableSort{Key: key, Desc: !defaultDesc}
	default:
		return TableSort{}
	}
}

var sortHeadSize = ui.NewVariant("sort head", func(*uitheme.Theme) ui.ButtonSize {
	return ui.ButtonSize{Height: 24, Pad: ggui.Insets(0, 2), Radius: 5}
})

// sortHead is a clickable flat-list column header that shows its direction
// arrow while active.
func sortHead(title, key string, right bool, active ggui.Readable[TableSort], onTap func(ggui.UI)) ggui.Widget {
	hover := ggui.State(false)
	face := ggui.View(ggui.Combine(active, hover, func(s TableSort, over bool) [3]bool {
		return [3]bool{s.Key == key, s.Desc, over}
	}), func(st [3]bool) ggui.Widget {
		on, desc, over := st[0], st[1], st[2]
		lbl := widget.Text(title).Size(12).NoWrap().Ellipsis()
		switch {
		case on:
			lbl = lbl.Weight(ggui.WeightMedium).Color(uitheme.Fg)
		case over:
			lbl = lbl.Color(uitheme.Fg)
		default:
			lbl = lbl.Color(colorDim)
		}
		if !on {
			return lbl
		}
		arrow := lucide.ArrowUp
		if desc {
			arrow = lucide.ArrowDown
		}
		return widget.Row(lbl, glyph(arrow, 12).Color(uitheme.Fg)).Gap(3).Align(widget.AlignCenter)
	})
	name := tr("Sort by %s", title)
	btn := widget.Pointer(tip(ui.ButtonWith(face, onTap).Ghost().Name(name).Size(sortHeadSize), name)).OnHover(act1(set(hover)))
	if right {
		return btn
	}
	return widget.Row(btn, widget.Spacer()).Align(widget.AlignCenter)
}

// pageTitleRow is the heading row of a content page: its title, an optional
// quiet summary beside it, and any page-level actions aligned on the right.
func pageTitleRow(title string, summary ggui.Readable[string], actions ...ggui.Widget) ggui.Widget {
	left := []ggui.Widget{
		widget.Text(title).Size(18).Weight(ggui.WeightSemibold).NoWrap(),
	}
	if summary != nil {
		left = append(left, ui.CaptionOf(summary).Size(13).NoWrap())
	}
	cells := []ggui.Widget{
		widget.Row(left...).Gap(10).Align(widget.AlignBaseline),
		widget.Spacer(),
	}
	cells = append(cells, actions...)
	return widget.Box(widget.Row(cells...).Gap(8).Align(widget.AlignCenter)).Height(32)
}

// pageTitleBar is pageTitleRow with the flat page's horizontal padding, placed
// at the top of a full-bleed page (above tabBar).
func pageTitleBar(title string, summary ggui.Readable[string], actions ...ggui.Widget) ggui.Widget {
	return widget.Box(pageTitleRow(title, summary, actions...)).Pad(18, pageSide, 4, pageSide)
}

// tabBar is the row under a page's header: its tabs, with what narrows the
// list at the end, over a line.
func tabBar(tabs ggui.Widget, tools ...ggui.Widget) ggui.Widget {
	cells := append([]ggui.Widget{headTabs(tabs), widget.Spacer()}, tools...)
	return widget.Box(widget.Column(
		widget.Box(widget.Row(cells...).Gap(20).Align(widget.AlignCenter)).Height(40),
		hairline(),
	).Stretch()).Pad(4, pageSide, 0, pageSide)
}

// tabHeadWidget is what a tab of a line strip shows: its title, and a
// count where there is one, with a fill behind it under the pointer. The
// strip gives the title its color, and eases it toward the text's as the
// pointer crosses. Build one with tabHead.
type tabHeadWidget struct {
	child ggui.ChildSlot
}

// tabHead is the head of a tab named title that counts count, where there
// is one. The strip it is in goes in headTabs, which leaves it the room
// around a tab's words.
func tabHead(title string, count ggui.Readable[string]) ggui.Widget {
	t := widget.Text(title).Size(13).NoWrap()
	cells := []ggui.Widget{t}
	if count != nil {
		cells = append(cells, widget.TextOf(count).Size(12).Color(colorDim).NoWrap())
	}
	child := widget.Padding(widget.Row(cells...).Gap(6).Align(widget.AlignCenter), 4, 9)
	return ggui.Custom(func(m *ggui.Mount) *tabHeadWidget { return &tabHeadWidget{child: m.Slot(child)} })
}

// headTab is a tab showing content under a tabHead of its label.
func headTab(label string, content ggui.Widget) ui.TabPage {
	return ui.Tab(label, content).Header(tabHead(label, nil))
}

// headTabs is a strip of tabs with tabHeads, which have the room around a
// tab's words themselves.
func headTabs(tabs ggui.Widget) ggui.Widget {
	return uitheme.Override(func(t *uitheme.Tokens) { t.TabPad = ggui.Insets(0) }, tabs)
}

var tabHeadSlot = ggui.NewSlot[*ggui.Motion]("tab head")

// Layout implements ggui.CustomNode.
func (h *tabHeadWidget) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	lc.Present()
	size := lc.Measure(h.child, c)
	lc.Place(h.child, ggui.Point{})
	return size
}

// Paint implements ggui.CustomNode.
func (h *tabHeadWidget) Paint(pc *ggui.Paint) {
	dst, r := pc.Canvas(), pc.Rect()
	target := 0.0
	if at, ok := dst.Pointer(); ok && r.Contains(at) {
		target = 1
	}
	if k := dst.Ease(ggui.Anchor{Rect: r}, tabHeadSlot, target, hoverDuration); k > 0 {
		dst.FillRoundRect(r, 6, uitheme.Accent.Alpha(k).Resolve(pc.Env()))
	}
	pc.Child(h.child)
}

// mixColor is a moved toward b by k.
func mixColor(a, b color.Color, k float64) color.Color {
	if k <= 0 {
		return a
	}
	x, y := color.NRGBAModel.Convert(a).(color.NRGBA), color.NRGBAModel.Convert(b).(color.NRGBA)
	m := func(p, q uint8) uint8 { return uint8(float64(p) + (float64(q)-float64(p))*min(k, 1) + 0.5) }
	return color.NRGBA{R: m(x.R, y.R), G: m(x.G, y.G), B: m(x.B, y.B), A: m(x.A, y.A)}
}

// quietSwitch is a small switch with its words after it, quiet.
func quietSwitch(on ggui.Binding[bool], label string) ggui.Widget {
	return uitheme.Override(func(t *uitheme.Tokens) { t.Fg = t.MutedFg }, ui.Switch(on, label).Small())
}

// quietFilter is a field to narrow a list by, with no box around it.
func quietFilter(query ggui.Binding[string], placeholder, name string) ggui.Widget {
	return quietFilterWidth(query, 150, placeholder, name)
}

// quietFilterWidth is quietFilter at an explicit input width.
func quietFilterWidth(query ggui.Binding[string], width float64, placeholder, name string) ggui.Widget {
	return widget.Box(widget.Row(
		glyph(lucide.Search, 14).Color(colorDim),
		widget.Box(widget.Row(widget.Expanded(widget.TextInput(query).Placeholder(placeholder).Name(name).Style(ggui.TextStyle{Size: 13}))).Align(widget.AlignCenter)).Width(width).Height(28),
	).Gap(8).Align(widget.AlignCenter)).Pad(0, 8).Radius(6).Fill(uitheme.Muted)
}

var (
	compactToggleSize = ui.NewVariant("compact toggle", func(*uitheme.Theme) ui.ButtonSize {
		return ui.ButtonSize{Height: 28, Pad: ggui.Insets(0, 9), Radius: 6}
	})
	compactToggleIconSize = ui.NewVariant("compact toggle icon", func(*uitheme.Theme) ui.ButtonSize {
		return ui.ButtonSize{Height: 28, Square: true, Radius: 6, IconSize: 14}
	})
)

// compactToggle is a small pill or icon toggle button that saves toolbar space
// compared to a labeled switch, showing its active state via a secondary fill.
func compactToggle(on ggui.Binding[bool], iconOnly bool, name, tooltip string, face func(active bool) ggui.Widget) ggui.Widget {
	size := compactToggleSize
	if iconOnly {
		size = compactToggleIconSize
	}
	return ggui.View(on, func(active bool) ggui.Widget {
		b := ui.ButtonWith(face(active), func(u ggui.UI) { u.Set(on, !active) }).Name(name).Size(size)
		if active {
			b = b.Secondary()
		} else {
			b = b.Ghost()
		}
		if tooltip != "" {
			return tip(b, tooltip)
		}
		return b
	})
}

// ---- A row --------------------------------------------------------------

var rowFillSlot = ggui.NewSlot[*ggui.Motion]("row fill")

// rowNav moves the keyboard between the rows of one list: the row whose key
// it holds takes the focus as it is next painted.
type rowNav struct{ claim string }

// listRowWidget is a row of a flat list: no line under it, a rounded fill
// under the pointer and where it is the chosen one, with what is done to it
// at its end. Build one with listRow.
//
// It is what the row is to be, which its setters say before it is shown;
// the row a list shows of it is a listRowNode.
type listRowWidget struct {
	ggui.CustomWidget
	// inter is the row's role, its name, the identity it was built with
	// and what the pointer and the keyboard have made of it, which is the
	// row's however often it is mounted.
	inter    ggui.Interactive
	child    ggui.Widget
	lead     ggui.Widget // in the gutter: an arrow, or a tick
	actions  ggui.Widget // at the end
	selected ggui.Readable[bool]
	onTap    func(ggui.UI)
	onStep   func(by int)
	nav      *rowNav
	key      string
	height   float64
	gutter   float64
	flat     bool // a head: its fill runs square to the edges
}

// listRowNode is a listRowWidget where it is shown: its parts in their
// places, and the row's handler there.
type listRowNode struct {
	*ggui.Interactive
	row                  *listRowWidget
	child, lead, actions ggui.ChildSlot
	env                  ggui.Env
	chosen               bool // as of the last layout
	leadSize             ggui.Size
	actSize              ggui.Size
}

// listRow is a row showing child after the gutter, which a tap opens.
func listRow(name string, child ggui.Widget, onTap func(ggui.UI)) *listRowWidget {
	r := &listRowWidget{child: child, onTap: onTap, height: listRowHeight, gutter: listGutter}
	r.inter.Role = ggui.RoleRow
	r.inter.SetName(name)
	r.inter.AutoKey()
	r.CustomWidget = ggui.Custom(r.mount)
	return r
}

// mount is the row as it is shown.
func (r *listRowWidget) mount(m *ggui.Mount) *listRowNode {
	n := &listRowNode{Interactive: &r.inter, row: r, child: m.Slot(r.child)}
	if r.lead != nil {
		n.lead = m.Slot(r.lead)
	}
	if r.actions != nil {
		n.actions = m.Slot(r.actions)
	}
	return n
}

// BindName has the row's name follow name.
func (r *listRowWidget) Named(name ggui.Readable[string]) *listRowWidget {
	r.inter.BindName(name)
	return r
}

// Height makes the row h tall.
func (r *listRowWidget) Height(h float64) *listRowWidget { r.height = h; return r }

// Gutter makes the room at the row's start w wide.
func (r *listRowWidget) Gutter(w float64) *listRowWidget { r.gutter = w; return r }

// Head makes the row a group's head: its fill is square.
func (r *listRowWidget) Head() *listRowWidget { r.flat = true; return r }

// Lead puts w in the row's gutter: an arrow, or a tick.
func (r *listRowWidget) Lead(w ggui.Widget) *listRowWidget { r.lead = w; return r }

// Actions puts w at the row's end.
func (r *listRowWidget) Actions(w ggui.Widget) *listRowWidget { r.actions = w; return r }

// Selected has the row be the chosen one while on says so.
func (r *listRowWidget) Selected(on ggui.Readable[bool]) *listRowWidget {
	property.Require(on, "Selected")
	r.selected = on
	return r
}

// Nav has the arrow keys move between the rows nav holds: step is told
// which way, and the row with key takes the focus when nav claims it.
func (r *listRowWidget) Nav(nav *rowNav, key string, step func(by int)) *listRowWidget {
	r.nav, r.key, r.onStep = nav, key, step
	return r
}

// Layout implements ggui.CustomNode.
func (n *listRowNode) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	lc.Present()
	r := n.row
	n.env = lc.Env()
	n.Sync()
	// Read here for Paint: a row says whether it is chosen to more than its
	// own pixels, which a repaint of the row alone would not reach.
	n.chosen = r.selected != nil && lc.Get(r.selected)
	size := ggui.Sz(c.MaxW, r.height)
	if r.lead != nil {
		n.leadSize = lc.Measure(n.lead, ggui.Loose(ggui.Sz(r.gutter, r.height)))
	}
	if r.actions != nil {
		n.actSize = lc.Measure(n.actions, ggui.Loose(ggui.Sz(size.W, r.height)))
	}
	lc.Measure(n.child, ggui.Tight(ggui.Sz(max(0, size.W-r.gutter), r.height)))
	return size
}

// Describe implements ggui.Describer.
func (n *listRowNode) Describe() ggui.SemanticsNode {
	return ggui.SemanticsNode{Role: n.Role, Name: n.SemanticName(), Selected: n.chosen,
		Actions: ggui.ActionPress | ggui.ActionFocus}
}

// Act implements ggui.Actor.
func (n *listRowNode) Act(a ggui.SemanticsAction) bool {
	if a.Kind != ggui.ActionPress && a.Kind != ggui.ActionSelect || n.row.onTap == nil {
		return false
	}
	n.tap()
	return true
}

// Paint implements ggui.CustomNode.
func (n *listRowNode) Paint(pc *ggui.Paint) {
	rc := pc.Rect()
	pc.Canvas().DescribeNode(rc, n, func(dst *ggui.Canvas) { n.paint(pc, dst, rc) })
}

func (n *listRowNode) paint(pc *ggui.Paint, dst *ggui.Canvas, rc ggui.Rect) {
	r := n.row
	cursor := ggui.CursorShapePointer
	if r.onTap == nil {
		cursor = ggui.CursorShapeDefault
	}
	n.Hit(dst, rc, n, cursor)
	if r.nav != nil && r.key != "" && r.nav.claim == r.key {
		r.nav.claim = ""
		dst.RequestFocus(n)
	}
	target := 0.0
	switch {
	case n.chosen:
		target = 1
	case n.Hovered:
		target = .55
	}
	if amount := dst.Ease(n.Anchor(rc), rowFillSlot, target, hoverDuration); amount > 0 {
		if r.flat {
			dst.FillRect(rc, uitheme.Accent.Alpha(amount).Resolve(pc.Env()))
		} else {
			dst.FillRoundRect(rc, rowRadius, uitheme.Accent.Alpha(amount).Resolve(pc.Env()))
		}
	}
	if r.lead != nil {
		pc.ChildAt(n.lead, ggui.Pt((r.gutter-n.leadSize.W)/2, (rc.Size.H-n.leadSize.H)/2))
	}
	pc.ChildAt(n.child, ggui.Pt(r.gutter, 0))
	if r.actions != nil {
		pc.ChildAt(n.actions, ggui.Pt(rc.Size.W-n.actSize.W-6, (rc.Size.H-n.actSize.H)/2))
	}
	n.FocusRing(dst, ggui.Rct(rc.Origin.Add(ggui.Pt(2, 2)), ggui.Sz(rc.Size.W-4, rc.Size.H-4)), rowRadius-2, uitheme.Ring.Resolve(pc.Env()))
}

// tap opens the row. The pointer and the keyboard come with no ggui.UI:
// what the tap does is an action of the row's own.
func (n *listRowNode) tap() { ggui.InvokeAction(n.env, n.row.onTap) }

// onTap is tap where the row has something to open, and nil otherwise.
func (n *listRowNode) onTap() func() {
	if n.row.onTap == nil {
		return nil
	}
	return n.tap
}

// HandlePointer implements ggui.PointerHandler.
func (n *listRowNode) HandlePointer(ev ggui.PointerEvent) bool { return n.Pointer(ev, n.onTap()) }

// ConsumesKey implements ggui.KeyConsumer: the arrows move between rows.
func (n *listRowNode) ConsumesKey(ev ggui.KeyEvent) bool {
	return ggui.Activates(ev) || (n.row.onStep != nil && ev.Kind == ggui.KeyPress && (ev.Key == ggui.KeyArrowUp || ev.Key == ggui.KeyArrowDown))
}

// HandleKey implements ggui.KeyHandler.
func (n *listRowNode) HandleKey(ev ggui.KeyEvent) {
	n.Keyboard(ev, n.onTap())
	if n.row.onStep == nil || ev.Kind != ggui.KeyPress {
		return
	}
	switch ev.Key {
	case ggui.KeyArrowUp:
		n.row.onStep(-1)
	case ggui.KeyArrowDown:
		n.row.onStep(1)
	}
}

// ---- A table ------------------------------------------------------------

// flatCol is a column of a flatTable: its head, how wide it is, and what a
// row shows in it. sortKey enables clickable column sorting in sortableFlatTable.
type flatCol[T any] struct {
	title   string
	col     listCol
	cell    func(ggui.Readable[T]) ggui.Widget
	sortKey string
}

// flatGutter is the room at the start of a flatTable's rows, which have
// nothing in it.
const flatGutter = 10.0

// flatTable is a list of rows in columns, on the page itself: the heads
// over a line, then a row each with no line between them. What is done to
// a row is at its end, and a tap on it does onTap, where there is one.
func flatTable[T any](rows ggui.Readable[[]T], key, name func(T) string, cols []flatCol[T], actions func(ggui.Readable[T]) ggui.Widget, onTap func(ggui.UI, T)) ggui.Widget {
	return sortableFlatTable(rows, key, name, cols, nil, nil, actions, onTap)
}

// sortableFlatTable is flatTable with clickable sortHead column headers for
// columns whose sortKey is non-empty.
func sortableFlatTable[T any](
	rows ggui.Readable[[]T],
	key, name func(T) string,
	cols []flatCol[T],
	sortState ggui.Readable[TableSort],
	onSort func(ggui.UI, string),
	actions func(ggui.Readable[T]) ggui.Widget,
	onTap func(ggui.UI, T),
) ggui.Widget {
	lc := make([]listCol, 0, len(cols)+1)
	headCells := make([]ggui.Widget, 0, len(cols)+1)
	for _, c := range cols {
		lc = append(lc, c.col)
		if c.sortKey != "" && sortState != nil && onSort != nil {
			sk := c.sortKey
			headCells = append(headCells, sortHead(c.title, sk, c.col.right, sortState, func(u ggui.UI) { onSort(u, sk) }))
		} else {
			headCells = append(headCells, dimText(c.title))
		}
	}
	if actions != nil {
		lc = append(lc, listCol{width: 68})
		headCells = append(headCells, dimText(""))
	}
	list := widget.EachKeyed(rows, key, func(_ ggui.Build, _ string, it ggui.Source[T]) ggui.Widget {
		cells := make([]ggui.Widget, len(cols))
		for i, c := range cols {
			cells[i] = c.cell(it)
		}
		var tap func(ggui.UI)
		if onTap != nil {
			tap = func(u ggui.UI) { onTap(u, u.Peek(it)) }
		}
		row := listRow(name(snapshot(it)), listCells(lc, cells...), tap).Named(ggui.Map(it, name)).Gutter(flatGutter)
		if actions != nil {
			row.Actions(actions(it))
		}
		return row
	}).Stretch()
	return widget.Column(listHeadWidgets(flatGutter, lc, nil, headCells...), widget.Box(list).Pad(2, 0, 0, 0)).Stretch()
}

// ---- A page -------------------------------------------------------------

// flatPage is a flat page that scrolls: its parts one under another, with
// the page's space at its sides.
func flatPage(parts ...ggui.Widget) ggui.Widget {
	body := widget.Column(parts...).Stretch()
	return widget.Scroll(widget.Padding(body, 0, pageSide, 24, pageSide))
}

// twoColumns sets a page's parts in two columns, what it is about at the
// left and what there is to know of it at the right, and one under the
// other where the page is narrow. Each is made anew for either.
func twoColumns(main, aside func() []ggui.Widget) ggui.Widget {
	col := func(parts []ggui.Widget) ggui.Widget { return widget.Column(parts...).Gap(32).Stretch() }
	return widget.Box(widget.Responsive(900,
		widget.Row(widget.Flex(col(main()), 3), widget.Flex(col(aside()), 2)).Gap(48).Align(widget.AlignStart),
		widget.Column(col(main()), col(aside())).Gap(32).Stretch(),
	)).Pad(22, 0, 0, 0)
}

// noticeStrip is a line across the top of a flat page that says something
// is so and what to do about it.
func noticeStrip(col color.Color, title, text string, actions ...ggui.Widget) ggui.Widget {
	cells := []ggui.Widget{
		dot(col, stateDotSize),
		widget.Text(title).Size(13).Weight(ggui.WeightSemibold).NoWrap(),
		widget.Expanded(ui.OverflowTooltip(widget.Text(text).Size(13).Color(colorGray).NoWrap().Ellipsis())),
	}
	cells = append(cells, actions...)
	return widget.Column(
		widget.Box(widget.Row(cells...).Gap(10).Align(widget.AlignCenter)).Height(47),
		hairline(),
	).Stretch()
}

// partText is what a part says of itself, under its head.
func partText(text string) ggui.Widget {
	return widget.Box(widget.Text(text).Size(13).Color(colorGray)).Pad(2, 0, 10, 0)
}

// smallButton is an outline button of a row's height.
func smallButton(text string, onTap func(ggui.UI)) *ui.ButtonWidget {
	return ui.Button(text, onTap).Outline().Size(ui.ButtonSmall)
}

// ---- The sheet ----------------------------------------------------------

// How tall the details sheet stands over its list.
const (
	SheetHalf = iota // part of the page, as tall as it was last dragged: the list shows over it
	SheetFull        // all of the page but a sliver
	SheetPeek        // its head alone
)

// The sheet's measures: its heights, the grip it is dragged by, and how it
// moves between them.
const (
	sheetPeekH    = 52.0
	sheetHalfH    = 340.0 // where it stands until it is dragged
	sheetMidMin   = 168.0 // the least it stands at over its head: its tabs and a few lines
	sheetSnap     = 40.0  // how near the page's top a drag ends to stand it full
	sheetSliver   = 10.0  // what shows of the list over a full sheet
	sheetGripH    = 12.0
	sheetRadius   = 12.0
	sheetDuration = 240 * time.Millisecond
	sheetListMin  = 160.0 // the list is laid out no shorter, under a tall sheet
)

var sheetEase = ggui.CubicBezier(0.2, 0.8, 0.2, 1)

// sheetOverlayWidget lays a sheet over the bottom of a list: it slides up
// as it opens, and is dragged by the grip along its top to its head alone,
// to the whole page, or to any height between, where it stays. Build one
// with sheetOverlay.
type sheetOverlayWidget struct {
	list, sheet ggui.ChildSlot
	open        ggui.Readable[bool]
	size        *ggui.StateValue[int]     // how tall every page's sheet stands
	height      *ggui.StateValue[float64] // where it stands at SheetHalf
	env         ggui.Env
	motion      ggui.Motion
	grip        sheetGrip
	block       sheetBlock

	full, target, shown, laid float64
	listH                     float64
}

// sheetOverlay lays sheet over list while open says so, as tall as the
// model says every page's sheet stands, which a drag of its grip changes.
func sheetOverlay(m *Model, list, sheet ggui.Widget, open ggui.Readable[bool]) ggui.Widget {
	property.Require(open, "open")
	w := &sheetOverlayWidget{open: open, size: m.SheetSize, height: m.SheetHeight}
	w.motion.Easing(sheetEase)
	w.grip.w = w
	w.grip.Role = ggui.RoleButton
	w.grip.SetName(tr("Resize the details"))
	// One overlay however often it is mounted, so a sheet shown again
	// stands where it stood: only the places of its parts are the mount's.
	node := ggui.Custom(func(mt *ggui.Mount) *sheetOverlayWidget {
		w.list, w.sheet = mt.Slot(list), mt.Slot(sheet)
		return w
	})
	// All of it is kept to its own room: a sheet on its way up starts under
	// the page's foot.
	return widget.ClipRoundRect(node, 0)
}

// heightOf is how tall the sheet stands at a size.
func (w *sheetOverlayWidget) heightOf(lc *ggui.Layout, size int) float64 {
	switch size {
	case SheetPeek:
		return min(sheetPeekH, w.full)
	case SheetFull:
		return w.full
	}
	return min(max(lc.Get(w.height), sheetMidMin), w.full)
}

// Layout implements ggui.CustomNode.
func (w *sheetOverlayWidget) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	lc.Present()
	w.env = lc.Env()
	size := ggui.Sz(c.MaxW, c.MaxH)
	w.full = max(0, size.H-sheetSliver)
	target, d := 0.0, sheetDuration
	if lc.Get(w.open) {
		target = w.heightOf(lc, lc.Get(w.size))
	}
	if w.grip.dragging {
		target, d = min(max(w.grip.height, sheetPeekH), w.full), 0
	}
	w.target = target
	w.shown = w.motion.LayoutTo(w.env, target, d)
	if target > 0 {
		w.laid = target
	}
	// The list ends where the sheet will stand, so its last rows scroll
	// clear of it; under a tall sheet it keeps a height it can lay out in.
	w.listH = min(size.H, max(size.H-target, sheetListMin))
	lc.Measure(w.list, ggui.Tight(ggui.Sz(size.W, w.listH)))
	lc.Place(w.list, ggui.Point{})
	if w.laid > 0 {
		lc.Measure(w.sheet, ggui.Tight(ggui.Sz(size.W, max(0, w.laid-sheetGripH))))
	}
	return size
}

// Paint implements ggui.CustomNode. The Canvas it is handed is clipped to
// its room already, by what sheetOverlay wraps it in.
func (w *sheetOverlayWidget) Paint(pc *ggui.Paint) {
	in, r, env := pc.Canvas(), pc.Rect(), pc.Env()
	pc.Child(w.list)
	if w.shown < 1 || w.laid <= 0 {
		return
	}
	at := ggui.Rct(ggui.Pt(r.Origin.X, r.Origin.Y+r.Size.H-w.shown), ggui.Sz(r.Size.W, w.shown))
	in.Shadow(at, sheetRadius, ggui.ShadowStyle{Offset: ggui.Pt(0, -10), Blur: 36, Color: rgbA(0x000000, 0x70)})
	surface := in.Clip(at)
	// A rounded rectangle running past the sides and the bottom, so that
	// only its top corners and its top line show.
	over := ggui.Rct(ggui.Pt(at.Origin.X-1, at.Origin.Y), ggui.Sz(at.Size.W+2, at.Size.H+sheetRadius+1))
	surface.FillRoundRect(over, sheetRadius, ggui.ResolveColor(colorSheet, env))
	surface.StrokeRoundRect(over, sheetRadius, 1, ggui.ResolveColor(colorLine, env))
	surface.HitPointer(at, &w.block)

	grip := ggui.Rct(at.Origin, ggui.Sz(at.Size.W, sheetGripH))
	w.grip.Hit(surface, grip, &w.grip, ggui.CursorShapeNSResize)
	pill := ggui.Rct(ggui.Pt(grip.Origin.X+(grip.Size.W-32)/2, grip.Origin.Y+5), ggui.Sz(32, 3))
	mark := uitheme.MutedFg.Alpha(.45)
	if w.grip.Hovered || w.grip.dragging {
		mark = uitheme.MutedFg.Alpha(.9)
	}
	surface.FillRoundRect(pill, 1.5, mark.Resolve(env))
	// Under the grip, as tall as it was laid out: what of it is past the
	// page's foot, while the sheet is on its way, is clipped with the rest.
	pc.ChildAt(w.sheet, ggui.Pt(0, r.Size.H-w.shown+sheetGripH))
}

// sheetBlock keeps the pointer over the sheet from what is under it.
type sheetBlock struct{}

// HandlePointer implements ggui.PointerHandler.
func (*sheetBlock) HandlePointer(ggui.PointerEvent) bool { return true }

// sheetGrip is the strip along the sheet's top: a click stands the sheet
// tall, or back at half, and a drag sizes it.
type sheetGrip struct {
	ggui.Interactive
	w        *sheetOverlayWidget
	dragging bool
	moved    bool
	fromY    float64
	fromH    float64
	height   float64
}

// toggle stands the sheet tall, or back at half.
func (g *sheetGrip) toggle(u ggui.UI) {
	if u.Peek(g.w.size) == SheetFull {
		u.Set(g.w.size, SheetHalf)
	} else {
		u.Set(g.w.size, SheetFull)
	}
}

// tap is toggle for the pointer and the keyboard, which come with no
// ggui.UI: an action of the grip's own.
func (g *sheetGrip) tap() { ggui.InvokeAction(g.w.env, g.toggle) }

// HandlePointer implements ggui.PointerHandler.
func (g *sheetGrip) HandlePointer(ev ggui.PointerEvent) bool {
	switch ev.Kind {
	case ggui.PointerDown:
		if ev.Button == ggui.MouseButtonLeft {
			g.fromY, g.fromH, g.moved = ev.Pos.Y, g.w.shown, false
		}
	case ggui.PointerDrag:
		by := g.fromY - ev.Pos.Y
		if !g.dragging && by < 3 && by > -3 {
			break
		}
		g.dragging, g.moved = true, true
		g.height = g.fromH + by
		ggui.Invalidate(g.w.env)
	case ggui.PointerUp:
		if g.dragging {
			g.dragging = false
			ggui.InvokeAction(g.w.env, func(u ggui.UI) {
				// Where it was let go is where it stands: near the page's
				// foot its head alone, near its top all of it, and anywhere
				// between as tall as it was left.
				to := SheetHalf
				switch h := min(max(g.height, sheetPeekH), g.w.full); {
				case h < (sheetPeekH+sheetMidMin)/2:
					to = SheetPeek
				case h > g.w.full-sheetSnap:
					to = SheetFull
				default:
					u.Set(g.w.height, max(h, sheetMidMin))
				}
				ggui.Invalidate(g.w.env)
				u.Set(g.w.size, to)
			})
		}
	case ggui.PointerTap:
		if g.moved {
			g.moved = false
			return true
		}
	}
	return g.Pointer(ev, g.tap)
}

// HandleKey implements ggui.KeyHandler.
func (g *sheetGrip) HandleKey(ev ggui.KeyEvent) { g.Keyboard(ev, g.tap) }

// ---- Sections -----------------------------------------------------------

// sectionHead is the head of a part of a flat page: its title, what there
// is to say beside it, and what is done to the part at the end.
func sectionHead(title string, beside ggui.Widget, actions ...ggui.Widget) ggui.Widget {
	cells := []ggui.Widget{widget.Text(title).Size(13).Weight(ggui.WeightSemibold).NoWrap()}
	if beside != nil {
		cells = append(cells, beside)
	}
	cells = append(cells, widget.Spacer())
	cells = append(cells, actions...)
	return widget.Box(widget.Row(cells...).Gap(10).Align(widget.AlignCenter)).Height(32)
}

// factRow is one fact of a part: its name, its value, and a note after.
func factRow(name string, value ggui.Widget, note string) ggui.Widget {
	cells := []ggui.Widget{widget.Box(dimText(name).Size(13)).Width(132), widget.Flexible(value)}
	if note != "" {
		cells = append(cells, widget.Flexible(widget.Text(note).Size(13).Color(colorGray).NoWrap().Ellipsis()))
	}
	return widget.Column(
		hairline(),
		widget.Box(widget.Row(cells...).Gap(12).Align(widget.AlignCenter)).Height(35),
	).Stretch()
}

// factText is a fact's value in words; mono sets it as what is typed.
func factText(text string, mono bool) ggui.Widget {
	if mono {
		return ui.Mono(text).Size(12).NoWrap().Ellipsis()
	}
	return widget.Text(text).Size(13).NoWrap().Ellipsis()
}

// lineRow is a row of a part between hairlines: cells in a line, 40 tall.
func lineRow(cells ...ggui.Widget) ggui.Widget {
	return widget.Column(
		hairline(),
		widget.Box(widget.Row(cells...).Gap(12).Align(widget.AlignCenter)).Height(listRowHeight-1),
	).Stretch()
}

// noteRow is a thing worth knowing, told in full: what it is about, and
// what to know.
func noteRow(title, text string) ggui.Widget {
	return widget.Column(
		hairline(),
		widget.Box(widget.Column(
			widget.Text(title).Size(13),
			widget.Text(text).Size(12.5).Color(colorDim),
		).Gap(2).Stretch()).Pad(9, 0),
	).Stretch()
}

// note is a thing worth knowing: what it is about, and what to know. One
// that asks something of its reader is told in full, not folded.
type note struct {
	title, text string
	full        bool
}

// notesSection is what is worth knowing of a page, folded: a line for what
// each note is about, which opens on what there is to know. open holds the
// ones that are open, by their titles.
func notesSection(open ggui.Binding[[]string], notes ...note) ggui.Widget {
	parts := []ggui.Widget{sectionHead(tr("Good to know"), nil)}
	var items []ui.AccordionEntry
	for _, n := range notes {
		if n.full {
			parts = append(parts, noteRow(n.title, n.text))
			continue
		}
		items = append(items, ui.AccordionItem(n.title, n.title,
			widget.Box(widget.Text(n.text).Size(12.5).Color(colorDim)).Pad(0, 24, 10, 0),
		).Header(widget.Text(n.title).Size(13)))
	}
	parts = append(parts, hairline(),
		uitheme.Override(func(t *uitheme.Tokens) { t.Space = layout.Px(6) }, ui.Accordion(open, items...).Multiple().Name(tr("Good to know"))))
	return widget.Column(parts...).Stretch()
}

// linkQuiet is the look of a link that is no louder than the words around
// it until the pointer is over it.
var linkQuiet = ui.NewVariant("quiet link", func(t *uitheme.Theme) ui.ButtonStyle {
	return ui.ButtonStyle{Label: t.MutedFg, HoverLabel: t.Fg, Underline: true}
})

// quietLink is a link in quiet words: a part's way to all of what it shows.
func quietLink(text string, onTap func(ggui.UI)) *ui.ButtonWidget {
	return ui.Button(text, onTap).Variant(linkQuiet).Size(ui.ButtonExtraSmall)
}

// ---- A dashed frame -----------------------------------------------------

// dashedWidget draws a dashed line around its child, with round corners:
// the frame of what is being arranged, or of what is not there yet.
type dashedWidget struct {
	child  ggui.ChildSlot
	radius float64
	col    color.Color
}

// dashedBorder frames child in a dashed line of col.
func dashedBorder(child ggui.Widget, radius float64, col color.Color) ggui.Widget {
	return ggui.Custom(func(m *ggui.Mount) *dashedWidget {
		return &dashedWidget{child: m.Slot(child), radius: radius, col: col}
	})
}

// Layout implements ggui.CustomNode.
func (d *dashedWidget) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	lc.Present()
	size := lc.Measure(d.child, c)
	lc.Place(d.child, ggui.Point{})
	return size
}

// Paint implements ggui.CustomNode.
func (d *dashedWidget) Paint(pc *ggui.Paint) {
	dst, r := pc.Canvas(), pc.Rect()
	col := ggui.ResolveColor(d.col, pc.Env())
	const on, off, thick = 4.0, 3.0, 1.0
	rad := min(d.radius, r.Size.W/2, r.Size.H/2)
	x0, y0, x1, y1 := r.Origin.X, r.Origin.Y, r.Origin.X+r.Size.W, r.Origin.Y+r.Size.H
	// The corners are whole arcs, and the sides between them dashes.
	for _, at := range []ggui.Point{{X: x0, Y: y0}, {X: x1 - rad, Y: y0}, {X: x0, Y: y1 - rad}, {X: x1 - rad, Y: y1 - rad}} {
		dst.Clip(ggui.Rct(at, ggui.Sz(rad, rad))).StrokeRoundRect(r, rad, thick, col)
	}
	for x := x0 + rad + off/2; x+on <= x1-rad; x += on + off {
		dst.FillRect(ggui.Rct(ggui.Pt(x, y0), ggui.Sz(on, thick)), col)
		dst.FillRect(ggui.Rct(ggui.Pt(x, y1-thick), ggui.Sz(on, thick)), col)
	}
	for y := y0 + rad + off/2; y+on <= y1-rad; y += on + off {
		dst.FillRect(ggui.Rct(ggui.Pt(x0, y), ggui.Sz(thick, on)), col)
		dst.FillRect(ggui.Rct(ggui.Pt(x1-thick, y), ggui.Sz(thick, on)), col)
	}
	pc.Child(d.child)
}
