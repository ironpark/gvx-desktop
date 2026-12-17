package ui

import (
	"slices"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func tileIDs(tiles []Tile) []string {
	out := make([]string, len(tiles))
	for i, t := range tiles {
		out[i] = t.ID
	}
	return out
}

func TestOverviewLine(t *testing.T) {
	if got := parseOverview(""); !slices.Equal(got, defaultOverview()) {
		t.Errorf("an empty line: %v", got)
	}
	if got := formatOverview(defaultOverview()); got != "" {
		t.Errorf("the default page is kept as %q", got)
	}
	if got := parseOverview(formatOverview(nil)); len(got) != 0 {
		t.Errorf("a page with no tile came back as %v", got)
	}
	// Unknown tiles and one named twice are left out; a width that is none
	// is the tile's own.
	got := parseOverview("top:l, nope:m,usage:x,top:s,engine")
	want := []Tile{{ID: TileTop, Size: TileFull}, {ID: TileUsage, Size: TileHalf}, {ID: TileEngine, Size: TileHalf}}
	if !slices.Equal(got, want) {
		t.Errorf("parsed %v, want %v", got, want)
	}
	if back := parseOverview(formatOverview(want)); !slices.Equal(back, want) {
		t.Errorf("round trip: %v", back)
	}
	// A row takes tiles until their widths fill it.
	rows := tileRows([]Tile{{ID: TileAttention, Size: TileFull}, {ID: TileUsage, Size: TileHalf}, {ID: TileTop, Size: TileThird}, {ID: TilePorts, Size: TileThird}, {ID: TileResources, Size: TileThird}}, false)
	var shape []int
	for _, r := range rows {
		shape = append(shape, len(r))
	}
	if !slices.Equal(shape, []int{1, 2, 2}) {
		t.Errorf("rows of %v", shape)
	}
}

func TestOverviewCustomize(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()
	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text {
				return true
			}
		}
		return false
	}
	order := func() []string { return tileIDs(snapshot(m.Overview)) }
	saved := func() string {
		s, err := st.Settings()
		if err != nil {
			t.Fatal(err)
		}
		return s.Overview
	}

	// The presets' tile is one to turn on: the page starts without it.
	if !shows("Needs attention") || shows("Quick start") || shows("Done") || shows("Move Usage later") {
		t.Fatalf("the page before it is edited:\n%s", p.Semantics())
	}
	p.Tap("Customize")
	p.Frame()
	if !snapshot(m.OverviewEdit) || !shows("Done") || !shows("Reset to default") || !shows("Move Usage later") || shows("Customize") {
		t.Fatalf("the editor:\n%s", p.Semantics())
	}

	// Cancel puts back what the edit changed.
	p.Tap("Remove Usage from the page")
	p.Tap("Move Sandboxes later")
	p.Frame()
	if got := order(); slices.Contains(got, TileUsage) || slices.Index(got, TileSources) != slices.Index(got, TileTop)+1 {
		t.Errorf("changed to %v", got)
	}
	p.Tap("Cancel")
	p.Frame()
	if got := order(); !slices.Equal(got, tileIDs(defaultOverview())) || snapshot(m.OverviewEdit) || saved() != "" {
		t.Errorf("after Cancel: %v, kept %q", got, saved())
	}

	// A tile taken off comes back where it was; one never on goes last.
	p.Tap("Customize")
	p.Frame()
	p.Tap("Remove Usage from the page")
	p.Frame()
	p.Tap("Usage")
	p.Tap("Engine")
	p.Frame()
	if got := order(); slices.Index(got, TileUsage) != 1 || got[len(got)-1] != TileEngine {
		t.Errorf("turned on again: %v", got)
	}

	// Its width, by the buttons, and its place, by dragging it onto another.
	ggui.RunAction(func(u ggui.UI) { m.SizeTile(u, TileAttention, TileHalf) })
	p.Frame()
	if got := snapshot(m.Overview)[0]; got.Size != TileHalf {
		t.Errorf("sized %c", got.Size)
	}
	from, ok := p.Find("Move Top by CPU earlier")
	to, ok2 := p.Find("Move Needs attention later")
	if !ok || !ok2 {
		t.Fatalf("no tiles to drag:\n%s", p.Semantics())
	}
	// Taken by what it shows, under its title's row, and put down on the
	// left half of the first tile: before it.
	grab := ggui.Pt(from.Center().X-100, from.Center().Y+40)
	put := ggui.Pt(to.Center().X-280, to.Center().Y+24)
	p.Press(grab)
	p.Move(ggui.Pt(grab.X+12, grab.Y+6))
	p.Move(put)
	p.Frame()
	p.Release(put)
	p.Frame()
	if got := order(); got[0] != TileTop || got[1] != TileAttention {
		t.Errorf("dragged to %v", got)
	}

	p.Tap("Done")
	p.Frame()
	if snapshot(m.OverviewEdit) || shows("Done") {
		t.Error("Done left the editor open")
	}
	line := saved()
	if got := parseOverview(line); !slices.Equal(got, snapshot(m.Overview)) || line == "" {
		t.Errorf("kept %q for %v", line, snapshot(m.Overview))
	}

	// Reset is the default page again, kept as no line at all.
	p.Tap("Customize")
	p.Frame()
	p.Tap("Reset to default")
	p.Tap("Done")
	p.Frame()
	if got := order(); !slices.Equal(got, tileIDs(defaultOverview())) || saved() != "" {
		t.Errorf("after Reset: %v, kept %q", got, saved())
	}

	// Leaving the page keeps what was changed, as Done does.
	ggui.RunAction(func(u ggui.UI) { m.EditOverview(u) })
	ggui.RunAction(func(u ggui.UI) { m.ToggleTile(u, TileQuick) })
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageSettings) })
	p.Frame()
	// The presets' tile is off the default page, so the toggle turned it on.
	if snapshot(m.OverviewEdit) || !slices.Contains(parseOverview(saved()), Tile{ID: TileQuick, Size: TileFull}) || saved() == "" {
		t.Errorf("left while editing: edit %v, kept %q", snapshot(m.OverviewEdit), saved())
	}
}

func TestHideOverviewSetting(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	hasNav := func(label string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == label && (n.Role == ggui.RoleTab || n.Role == ggui.RoleButton) {
				return true
			}
		}
		return false
	}

	if got := snapshot(m.Page); got != PageDashboard {
		t.Fatalf("initial page = %q, want %q", got, PageDashboard)
	}
	if !hasNav("Overview") {
		t.Fatalf("expected Overview in sidebar before hiding:\n%s", p.Semantics())
	}

	// Hiding Overview while on PageDashboard redirects immediately to PageSandboxes.
	ggui.RunAction(func(u ggui.UI) { m.EditOverview(u) })
	ggui.RunAction(func(u ggui.UI) { m.UpdateSettings(u, func(s *store.Settings) { s.HideOverview = true }) })
	p.Frame()
	if got := snapshot(m.Page); got != PageSandboxes {
		t.Fatalf("page after HideOverview = %q, want %q", got, PageSandboxes)
	}
	if snapshot(m.OverviewEdit) {
		t.Fatal("OverviewEdit remained true after hiding Overview")
	}
	if hasNav("Overview") {
		t.Fatalf("Overview still visible in sidebar after hiding:\n%s", p.Semantics())
	}

	// Navigating to PageDashboard while hidden redirects to PageSandboxes.
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageDashboard) })
	p.Frame()
	if got := snapshot(m.Page); got != PageSandboxes {
		t.Fatalf("Go(PageDashboard) while hidden = %q, want %q", got, PageSandboxes)
	}

	// A freshly created Model with saved HideOverview=true starts on PageSandboxes.
	var m2 *Model
	p2 := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m2)) }, ggui.Sz(1280, 900))
	p2.Setup(func() {
		m2 = NewModel(st, dir)
		m2.Offline = true
		m2.Attach(p2)
	})
	p2.Frame()
	if got := snapshot(m2.Page); got != PageSandboxes {
		p2.Close()
		t.Fatalf("restarted model page = %q, want %q", got, PageSandboxes)
	}
	p2.Close()

	// Re-enabling via Settings switch restores Overview in sidebar and allows navigation.
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageSettings) })
	p.Frame()
	p.Tap("Show Overview")
	p.Frame()
	saved, err := st.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.HideOverview {
		t.Fatal("expected HideOverview=false after tapping Show Overview switch")
	}
	if !hasNav("Overview") {
		t.Fatalf("Overview missing from sidebar after re-enabling:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageDashboard) })
	p.Frame()
	if got := snapshot(m.Page); got != PageDashboard {
		t.Fatalf("Go(PageDashboard) after re-enabling = %q, want %q", got, PageDashboard)
	}
}
