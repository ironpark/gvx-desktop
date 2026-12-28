package ui

import "github.com/ironpark/ggui"

// paletteEntry opens the command palette, searches it for name, and returns
// the entry of that very name. The palette draws the rows in sight alone, so
// an entry is looked for by a search: one missing from the first rows may
// only be further down.
func paletteEntry(p *ggui.Probe, m *Model, name string) (ggui.SemNode, bool) {
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.PaletteQuery, name)
		u.Set(m.PaletteOpen, true)
	})
	p.Frame()
	for _, n := range p.Semantics().Nodes(ggui.RoleMenuItem) {
		if n.Name == name {
			return n, true
		}
	}
	return ggui.SemNode{}, false
}
