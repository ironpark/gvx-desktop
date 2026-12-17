package ui

import (
	"image/color"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/layout"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"
)

// panelVar is the theme's color of the panel a page is set into.
var panelVar = uitheme.Var("panel")

// The window is one surface, the chrome, that the header and the sidebar
// share, with the page a panel set into it a shade apart. A theme that is
// not the app's, as the one a test lays a tree out under, has no panel
// color: the page's background stands in.
var (
	colorChrome color.Color = uitheme.Sidebar
	colorPanel  color.Color = panelVar.Or(uitheme.Bg)
)

// The app's own colors beside the theme's: text a step quieter than the
// muted one, for labels and column heads; the surface of what rises over a
// page, as the details sheet; and the fill of the row or the item that is
// chosen.
var (
	dimVar    = uitheme.Var("dim")
	sheetVar  = uitheme.Var("sheet")
	strongVar = uitheme.Var("strong")

	colorDim   color.Color = dimVar.Or(uitheme.MutedFg)
	colorSheet color.Color = sheetVar.Or(uitheme.Popover)
	// colorStrong is a line meant to be seen: a dashed frame, a grip.
	colorStrong color.Color = strongVar.Or(uitheme.InputBorder)
	// colorLine is the line around a control, a step stronger than the
	// hairline between rows.
	colorLine color.Color = uitheme.InputBorder
)

// The colors of what a chart tells apart, in the order they are given
// out: blue, orange, aqua, yellow, magenta. Each theme has its own steps of
// them, picked for its surface.
var (
	seriesVars  = [...]uitheme.Color{uitheme.Var("series-1"), uitheme.Var("series-2"), uitheme.Var("series-3"), uitheme.Var("series-4"), uitheme.Var("series-5")}
	seriesDark  = [...]uint32{0x338ced, 0xe76624, 0x00a888, 0xd28e05, 0xe24d8b}
	seriesLight = [...]uint32{0x257de0, 0xf47230, 0x00b894, 0xf2a600, 0xee7fac}

	colorSeries = [...]color.Color{
		seriesVars[0].Or(colorBlue), seriesVars[1].Or(colorAmber), seriesVars[2].Or(colorGreen),
		seriesVars[3].Or(colorAmber), seriesVars[4].Or(colorRed),
	}
)

// Themes are the app's dark and light themes: Zinc with a blue accent, set
// compact, 13px text on hairlines, with the chrome's and the panel's
// colors. Cards are the panel's color: what groups a page is its lines and
// its space, not raised surfaces.
func Themes() (dark, light *uitheme.Theme) {
	preset := uitheme.Preset{Base: uitheme.BaseZinc, Accent: uitheme.AccentBlue}
	compact := func(t *uitheme.Tokens) {
		t.Text.Size, t.Text.LineHeight = 13, 18.0/13
		t.Heading.Size, t.Heading.LineHeight = 14, 20.0/14
		t.ButtonPad, t.FieldPad = ggui.Insets(5, 12), ggui.Insets(5, 10)
		t.Radius = layout.Px(7)
		t.Primary, t.PrimaryFg = rgb(0x2563eb), rgb(0xffffff)
		t.PrimaryHover = rgb(0x1d4ed8)
		t.SidebarPrimary = rgb(0x3b82f6)
	}
	dark = preset.Dark().Derive(func(t *uitheme.Tokens) {
		compact(t)
		t.Sidebar = rgb(0x09090b)
		t.Bg, t.Card, t.Popover = rgb(0x0e0e11), rgb(0x0e0e11), rgb(0x121214)
		t.Border, t.SidebarBorder, t.InputBorder = rgb(0x1f1f23), rgb(0x1f1f23), rgb(0x2a2a2f)
		t.Muted, t.Accent, t.SidebarAccent = rgb(0x18181b), rgb(0x18181b), rgb(0x18181b)
		t.Secondary = rgb(0x1f1f23)
		t.MutedFg = rgb(0xa1a1aa)
	})
	dark = dark.SetColor(panelVar, rgb(0x0e0e11)).
		SetColor(dimVar, rgb(0x8e8e98)).
		SetColor(sheetVar, rgb(0x121214)).
		SetColor(strongVar, rgb(0x3f3f46))
	light = preset.Light().Derive(func(t *uitheme.Tokens) {
		compact(t)
		t.Sidebar = rgb(0xf4f4f5)
		t.Bg, t.Card, t.Popover = rgb(0xffffff), rgb(0xffffff), rgb(0xffffff)
		t.Border, t.SidebarBorder, t.InputBorder = rgb(0xe9e9ec), rgb(0xe9e9ec), rgb(0xd4d4d8)
		t.Muted, t.Accent, t.SidebarAccent = rgb(0xf4f4f5), rgb(0xf1f1f3), rgb(0xe8e8eb)
		t.MutedFg = rgb(0x63636b)
	})
	light = light.SetColor(panelVar, rgb(0xffffff)).
		SetColor(dimVar, rgb(0x7c7c85)).
		SetColor(sheetVar, rgb(0xffffff)).
		SetColor(strongVar, rgb(0xc4c4cc))
	for i, series := range seriesVars {
		dark = dark.SetColor(series, rgb(seriesDark[i]))
		light = light.SetColor(series, rgb(seriesLight[i]))
	}
	for k, syn := range synVars {
		if k != int(yamlPlain) {
			dark = dark.SetColor(syn, rgb(synDark[k]))
			light = light.SetColor(syn, rgb(synLight[k]))
		}
	}
	return dark, light
}

// panelRadius rounds the corners of the page's panel, and panelGap is the
// chrome that shows past its far edges, as wide as the sidebar's own space
// at the window's edge.
const (
	panelRadius = 10
	panelGap    = 8
)

// insetPanelWidget is the page's panel: a rounded surface with a line
// around it, set into the chrome. The header is over it and the sidebar
// beside it; a strip of the chrome runs along its other two edges, so the
// chrome frames it all the way around.
type insetPanelWidget struct {
	child ggui.ChildSlot
}

// insetPanel sets child into the chrome as the page's panel.
func insetPanel(child ggui.Widget) ggui.Widget {
	return ggui.Custom(func(m *ggui.Mount) *insetPanelWidget {
		// What the page paints to its edges keeps inside the corners.
		return &insetPanelWidget{child: m.Slot(widget.ClipRoundRect(child, panelRadius))}
	})
}

// Layout implements ggui.CustomNode.
func (p *insetPanelWidget) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	lc.Present()
	size := ggui.Sz(c.MaxW, c.MaxH)
	lc.Measure(p.child, ggui.Tight(p.inner(size)))
	lc.Place(p.child, ggui.Point{})
	return size
}

// inner is the panel's size in a room of size.
func (p *insetPanelWidget) inner(size ggui.Size) ggui.Size {
	return ggui.Sz(max(0, size.W-panelGap), max(0, size.H-panelGap))
}

// Paint implements ggui.CustomNode.
func (p *insetPanelWidget) Paint(pc *ggui.Paint) {
	dst, r := pc.Canvas(), pc.Rect()
	in := ggui.Rct(r.Origin, p.inner(r.Size))
	// A color of the theme is the theme's here only once it is asked of
	// the panel's own environment: drawn as it is, it is the default's.
	env := pc.Env()
	dst.FillRoundRect(in, panelRadius, ggui.ResolveColor(colorPanel, env))
	pc.Child(p.child)
	dst.StrokeRoundRect(in, panelRadius, 1, ggui.ResolveColor(colorBorder, env))
}
