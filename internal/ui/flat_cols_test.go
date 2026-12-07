package ui

import "testing"

// The Sandboxes list gives up its columns one at a time as the window
// narrows, and at no width its name: at the window's first size all but
// the network show, and at its least one the name still has its floor.
func TestUnitColumnsLeaveInTurn(t *testing.T) {
	cellsAt := func(window float64) float64 { return window - sidebarWidth - 2*pageSide - listGutter }
	levels := 0
	for _, c := range unitCols {
		levels = max(levels, c.drop)
	}
	for level := 1; level <= levels; level++ {
		if listWideAt(unitCols, level) >= listWideAt(unitCols, level-1) {
			t.Errorf("dropping the columns of turn %d frees no room", level)
		}
	}
	if !unitCols[0].listKeeps(levels) || unitCols[0].flex == 0 {
		t.Error("the name leaves the list, or does not share the rest")
	}
	shown := func(window float64) int {
		for level := 0; level <= levels; level++ {
			if cellsAt(window) >= listWideAt(unitCols, level) {
				return level
			}
		}
		return levels + 1
	}
	if got := shown(1280); got != 1 {
		t.Errorf("at the window's first width the list is at turn %d, want 1: all but the network", got)
	}
	if got := shown(880); got != levels {
		t.Errorf("at the window's least width the list is at turn %d, want %d: it has no room for what is left", got, levels)
	}
	if got := shown(1440); got != 0 {
		t.Errorf("a wide window shows the list at turn %d, want every column", got)
	}
}
