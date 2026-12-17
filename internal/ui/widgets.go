package ui

import (
	"image/color"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// Status colors read on both light and dark surfaces, and semantic tokens
// follow the active light/dark theme without rebuilding.
var (
	colorGreen color.Color = color.RGBA{0x22, 0xc5, 0x5e, 0xff}
	colorAmber color.Color = color.RGBA{0xf5, 0x9e, 0x0b, 0xff}
	colorRed   color.Color = color.RGBA{0xef, 0x44, 0x44, 0xff}
	colorGray  color.Color = uitheme.MutedFg
	colorBlue  color.Color = color.RGBA{0x3b, 0x82, 0xf6, 0xff}

	colorBorder       color.Color = uitheme.Border
	colorSurfaceInset color.Color = uitheme.Muted.Alpha(0.45)
	colorLink         color.Color = uitheme.SidebarPrimary
)

func statusColor(s sandbox.Status) color.Color {
	switch s {
	case sandbox.Running:
		return colorGreen
	case sandbox.Starting, sandbox.Stopping:
		return colorAmber
	case sandbox.Failed:
		return colorRed
	case sandbox.Exited:
		return colorBlue
	}
	return colorGray
}

func dot(c color.Color, size float64) *widget.BoxWidget {
	return widget.EmptyBox().Size(size, size).Radius(size / 2).Fill(c)
}

// stateDotSize is the mark of a state beside its words.
const stateDotSize = 7

// stateDot is the mark of a state: filled for what is live or wants
// looking at, a ring for what is done or is not running.
func stateDot(c color.Color) ggui.Widget {
	if c == colorGray || c == colorBlue {
		return widget.EmptyBox().Size(stateDotSize, stateDotSize).Radius(stateDotSize/2).Outline(1.5, colorGray)
	}
	return dot(c, stateDotSize)
}

// stateTextColor is the color of a state's words by its mark's: red and
// amber say so in the words too, a running one is plain, the rest quiet.
func stateTextColor(c color.Color) color.Color {
	switch c {
	case colorRed:
		return rgb(0xf87171)
	case colorAmber:
		return rgb(0xf59e0b)
	case colorGreen:
		return uitheme.Fg
	}
	return colorGray
}

func stateColor(st sandbox.State) color.Color {
	if st.Status.Active() && st.Status != sandbox.Stopping && st.Paused {
		return colorAmber
	}
	return statusColor(st.Status)
}

// statusText is a sandbox's status in words.
func statusText(st sandbox.State) string {
	if st.Status.Active() && st.Status != sandbox.Stopping && st.Paused {
		return tr("Paused")
	}
	switch st.Status {
	case sandbox.Starting:
		return tr("Starting")
	case sandbox.Running:
		return tr("Running")
	case sandbox.Stopping:
		return tr("Stopping")
	case sandbox.Exited:
		return tr("Exited")
	case sandbox.Failed:
		if st.ExitCode != 0 {
			return tr("Failed · exit %d", st.ExitCode)
		}
		return tr("Failed")
	}
	return tr("Stopped")
}

// statusMark is a sandbox's status as a colored dot, which turns while the
// status is changing.
func statusMark(st sandbox.State) ggui.Widget {
	if (st.Status == sandbox.Starting && !st.Paused) || st.Status == sandbox.Stopping {
		return ui.Spinner().Size(12).Color(statusColor(st.Status))
	}
	return stateDot(stateColor(st))
}

// statusLabel is the mark and the words together.
func statusLabel(st sandbox.State) ggui.Widget {
	return widget.Row(statusMark(st), widget.Text(statusText(st)).Size(13).Color(stateTextColor(stateColor(st))).NoWrap().Ellipsis()).Gap(8).Align(widget.AlignCenter)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// glyph is a Lucide icon at size.
func glyph(g *icons.Glyph, size float64) *icons.Widget { return g.Icon().Size(size) }

// iconButton is a ghost button holding only an icon.
func iconButton(g *icons.Glyph, name string, onTap func(ggui.UI)) *ui.ButtonWidget {
	return ui.ButtonWith(glyph(g, 16), onTap).Name(name).Size(ui.ButtonIconSmall).Ghost()
}

// moreMenu is the ellipsis action menu at the trailing edge of a table row or
// detail header. Its popup aligns its trailing edge with the trigger so it
// opens inward instead of colliding with the right edge of the window.
func moreMenu(name string, entries ...ui.MenuEntry) ggui.Widget {
	m := ui.MenuWith(glyph(lucide.Ellipsis, 16), entries...).Name(name)
	m.Popup().Align(widget.PopupEnd)
	// A menu's button is an outline one of the usual size: here it is as
	// quiet and as small as the icon buttons beside it.
	return restyled(func(t *uitheme.Theme) *uitheme.Theme {
		return ui.ButtonDefault.Restyle(ui.ButtonOutline.Restyle(t, ui.ButtonGhost.Base), ui.ButtonIconSmall.Base)
	}, m)
}

// presented shows an overlay, a dialog or a sheet, while open is true. The
// window hosts the overlay above the page, so this takes no room where it is
// put: it is put in the tree for the mount the overlay belongs to, and for
// the language and the theme it inherits there.
func presented(open ggui.Binding[bool], o ggui.Overlay) ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		b.Present(open, o)
		return widget.EmptyBox()
	})
}

// restyled is child under the theme it inherits as fn changes it: for what
// theme.Override, which changes tokens alone, cannot say, as the look of a
// button's variant.
func restyled(fn func(t *uitheme.Theme) *uitheme.Theme, child ggui.Widget) ggui.Widget {
	var from, made *uitheme.Theme
	return ggui.WithEnv(func(env ggui.Env) ggui.Env {
		if cur := uitheme.Of(env); from == nil || !cur.Equal(from) {
			from = uitheme.From(env)
			made = fn(uitheme.From(env))
		}
		return made.Apply(env)
	}, child)
}

// tip wraps a widget in a tooltip.
func tip(w ggui.Widget, text string) ggui.Widget { return ui.Tooltip(w, text) }

// pageHeader is the top of a scrolling content page: its title, a quiet
// subtitle underneath, and any page-level actions aligned at the right.
func pageHeader(title string, subtitle ggui.Widget, actions ...ggui.Widget) ggui.Widget {
	head := widget.Column(
		widget.Text(title).Size(18).Weight(ggui.WeightSemibold).NoWrap(),
		subtitle,
	).Gap(4).Stretch()
	if len(actions) == 0 {
		return head
	}
	acts := widget.Row(actions...).Gap(8).Align(widget.AlignCenter)
	return widget.Responsive(720,
		widget.Row(widget.Expanded(head), acts).Gap(16).Align(widget.AlignCenter),
		widget.Column(head, acts).Gap(12).Stretch(),
	)
}

// entering builds a subtree for key's value. When the value changes, what
// is there fades away fast, and only then does the next come up into
// place: two screens are never drawn over one another.
func entering[K comparable](key ggui.Readable[K], build func(K) ggui.Widget) ggui.Widget {
	return widget.Switcher(key, build).Sequential().
		Fade().Slide(0, 8).
		Durations(leaveDuration, pageDuration).
		Easing(ggui.EaseStandardDecelerate)
}

// headed puts what may or may not be there under a page's header, so that
// nothing leaves no gap behind.
func headed(header ggui.Widget, under ...ggui.Widget) ggui.Widget {
	return widget.Column(append([]ggui.Widget{header}, under...)...).Stretch()
}

// page lays out a scrolling page with the space a page has at its sides.
func page(children ...ggui.Widget) ggui.Widget { return pageScroll(18, children...) }

// pageScroll is the scrolling column of a page, top under what is over it.
// It is as wide as the flat pages are: the page, less its sides.
func pageScroll(top float64, children ...ggui.Widget) ggui.Widget {
	body := widget.Column(children...).Gap(16).Stretch()
	return widget.Scroll(widget.Padding(body, top, pageSide, 24, pageSide))
}

// partedPage is a page in parts: its head and the tabs that choose a part
// stay where they are, and the part scrolls under them.
func partedPage(head, tabs, part ggui.Widget) ggui.Widget {
	strip := widget.Column(
		widget.Box(widget.Row(headTabs(tabs), widget.Spacer()).Align(widget.AlignCenter)).Height(40),
		hairline(),
	).Stretch()
	return widget.Column(
		widget.Padding(widget.Column(head, strip).Gap(10).Stretch(), 18, pageSide, 0, pageSide),
		widget.Expanded(part),
	).Stretch()
}

// kv is a label and its value in a details list.
func kv(label string, value ggui.Widget) ggui.Widget {
	return widget.Row(
		widget.Box(ui.Caption(label)).Width(150),
		widget.Expanded(value),
	).Gap(12).Align(widget.AlignStart)
}

func kvText(label, value string) ggui.Widget {
	if value == "" {
		value = "—"
	}
	return kv(label, widget.Text(value).Size(13).Selectable())
}

// copyable is monospace text with a copy button.
func copyable(m *Model, text, what string) ggui.Widget {
	return widget.Row(
		widget.Expanded(ui.Mono(text).Size(12).Selectable()),
		iconButton(lucide.Copy, tr("Copy %s", what), func(u ggui.UI) { m.Copy(u, text, what) }),
	).Gap(8).Align(widget.AlignCenter)
}

// tableCard is a card around a table, clipped to its corners: a row's
// highlight is square, and the last row's would cover them.
func tableCard(table ggui.Widget) ggui.Widget {
	return ui.Card(table).Pad(1).Clip()
}

// filterBar is a table's toolbar holding the field that filters it: what
// is typed in query chooses the rows, and count says how many are showing.
func filterBar(query ggui.Binding[string], placeholder string, count ggui.Readable[string]) ggui.Widget {
	clear := ggui.If(ggui.Map(query, func(q string) bool { return q != "" }), func() ggui.Widget {
		return iconButton(lucide.X, tr("Clear the filter"), func(u ggui.UI) { u.Set(query, "") })
	})
	// The toolbar already pads it by a cell's 8 and keeps the line under it
	// clear: 4 more at the sides and 28 tall make the bar as wide-set and as
	// tall as a row that holds buttons.
	return widget.Box(widget.Row(
		glyph(lucide.Search, 15).Color(colorGray),
		widget.Expanded(widget.TextInput(query).Placeholder(placeholder).Name(placeholder)),
		clear,
		ui.CaptionOf(count).Size(12).NoWrap(),
	).Gap(10).Align(widget.AlignCenter)).Pad(0, 4).Height(tableRow - 2*8)
}

// tableRow is the height of a row that holds buttons, which the default
// row of one line of text would squeeze.
const tableRow = 44

// showing words how many of total rows a filter leaves.
func showing(shown, total int) string {
	if shown == total {
		return tr("%d items", total)
	}
	return tr("%d of %d", shown, total)
}

// buildStamp is the ten digits gvx ends a version with, the day and hour
// it was cut from: v0.16.10022026110900 is v0.16.1002 of 2026-11-09.
var buildStamp = regexp.MustCompile(`^(v?\d+\.\d+\.\d+?)\d{10}$`)

// shortVersion is a version of gvx without its build stamp, for the places
// that have no room for it.
func shortVersion(v string) string {
	if m := buildStamp.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	return v
}

// tildePath writes a path under the user's home directory from ~.
func tildePath(p string) string {
	if home, err := rungv.HomeDir(); err == nil && home != "" && strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

// since says how long ago t was, in the largest unit that fits.
func since(t, now time.Time) string {
	days := int(now.Sub(t).Hours() / 24)
	switch {
	case days < 1:
		return ago(t, now)
	case days < 14:
		return trn(days, "%d day ago", "%d days ago")
	case days < 60:
		return trn(days/7, "%d week ago", "%d weeks ago")
	case days < 730:
		return trn(days/30, "%d month ago", "%d months ago")
	}
	return trn(days/365, "%d year ago", "%d years ago")
}

// sectionTitle heads a group inside a card.
func sectionTitle(title, help string) ggui.Widget {
	if help == "" {
		return ui.Heading(title).Size(15)
	}
	return widget.Column(ui.Heading(title).Size(15), ui.Caption(help)).Gap(2)
}

// tailPath shortens a long path to its end, which names the file: the
// directories it drops from the front are told by an ellipsis.
func tailPath(p string, most int) string {
	p = tildePath(p)
	if len([]rune(p)) <= most {
		return p
	}
	parts := strings.Split(filepath.ToSlash(p), "/")
	out := parts[len(parts)-1]
	for i := len(parts) - 2; i >= 0; i-- {
		if next := parts[i] + "/" + out; len([]rune(next))+2 <= most {
			out = next
		} else {
			break
		}
	}
	return "…/" + out
}

// hoverRow is a row of a list that goes somewhere when tapped: its
// surface warms to the accent while the pointer is over it.
func hoverRow(content ggui.Widget, onTap func(ggui.UI)) ggui.Widget {
	hover := ggui.State(false)
	fill := ggui.Map(hover, func(over bool) color.Color {
		if over {
			return uitheme.Var("accent")
		}
		return color.RGBA{}
	})
	return widget.Tap(widget.AnimatedBox(content).Pad(6, 10).Radius(8).BindFill(fill).Duration(hoverDuration), onTap).
		OnHover(act1(set(hover))).Cursor(ggui.CursorShapePointer)
}

// usageCell is what a row of a table uses: its CPU by a thin bar that a
// CPU's worth fills, and its memory under them; a dash while neither is
// known.
func usageCell(v ggui.Readable[usageView]) ggui.Widget {
	known := ggui.Map(v, func(u usageView) bool { return u.Known })
	return ggui.View(known, func(known bool) ggui.Widget {
		if !known {
			return ui.Caption("—").Size(12)
		}
		return widget.Column(
			widget.Row(
				widget.Box(widget.TextOf(ggui.Map(v, func(u usageView) string { return u.CPU })).Size(12).NoWrap()).Width(42),
				widget.Box(ui.Progress(ggui.Map(v, func(u usageView) float64 { return u.Share })).Height(3)).Width(30),
			).Gap(6).Align(widget.AlignCenter),
			ui.CaptionOf(ggui.Map(v, func(u usageView) string { return u.Mem })).Size(11).NoWrap(),
		).Gap(1)
	})
}

// usageLine is what the chosen row uses, in a line by its state at the
// head of its details; nothing while it is not known.
func usageLine(v ggui.Readable[usageView]) ggui.Widget {
	return ggui.View(ggui.Map(v, func(u usageView) string { return u.Line }), func(line string) ggui.Widget {
		if line == "" {
			return ggui.Empty()
		}
		return ui.Caption(line).Size(12).NoWrap()
	})
}

// usageWidth is the width of the column usageCell fills.
const usageWidth = 108
