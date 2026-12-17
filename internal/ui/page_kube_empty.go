package ui

import (
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"
)

// kubeEmptyWords are what a view of the cluster says while it lists
// nothing: that there is none of its kind, how one comes to be there, and
// the way to that; and for a list the filter or the System switch emptied,
// that instead.
type kubeEmptyWords struct {
	icon    *icons.Glyph
	title   string             // there is none
	text    string             // how one comes to be
	action  ggui.Widget        // the way to it, or nil
	noMatch string             // none passes the filter
	hidden  func(n int) string // n of the system's are behind the switch
}

// kubeEmptyState is what a view's list comes to: how many it shows, how
// many of the system's the switch keeps from it, and whether a filter
// narrows it.
type kubeEmptyState struct {
	visible, hidden int
	filtered        bool
}

// kubeEmpty stands under a view's list while it is empty, the same in
// every view: in the middle, with what the view is for and what to do
// next. A list a filter emptied offers to clear it, and one the System
// switch emptied to show the system's.
func kubeEmpty(m *Model, st ggui.Readable[kubeEmptyState], clear func(ggui.UI), words func() kubeEmptyWords) ggui.Widget {
	return ggui.View(st, func(s kubeEmptyState) ggui.Widget {
		if s.visible > 0 {
			return ggui.Empty()
		}
		w := words()
		if s.filtered {
			return widget.Box(widget.Center(ui.EmptyState(w.noMatch, "").
				Media(glyph(lucide.SearchX, 28).Color(colorGray)).
				Action(ui.Button(tr("Clear filter"), clear).Outline().Size(ui.ButtonSmall)))).Pad(28, 0, 8, 0)
		}
		text := w.text
		var acts []ggui.Widget
		if s.hidden > 0 && w.hidden != nil {
			text = w.hidden(s.hidden)
			acts = append(acts, ui.Button(tr("Show system"), func(u ggui.UI) { u.Set(m.SystemPods, true) }).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.Eye, 14)))
		}
		if w.action != nil {
			acts = append(acts, w.action)
		}
		e := ui.EmptyState(w.title, text).Media(glyph(w.icon, 28).Color(colorGray))
		if len(acts) > 0 {
			e.Action(widget.Row(acts...).Gap(8).Align(widget.AlignCenter))
		}
		return widget.Box(widget.Center(e)).Pad(28, 0, 8, 0)
	})
}

// applyYAMLAction is the way to something that a manifest makes.
func applyYAMLAction(m *Model) ggui.Widget {
	return ui.Button(tr("Apply YAML…"), m.OpenApplyYAML).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.FilePlus, 14))
}
