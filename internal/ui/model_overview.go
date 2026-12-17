package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// The Overview page is made of tiles the user chooses, orders and sizes.
// What it holds is kept in the settings, as a line:
// "attention:l,usage:m,graph#1:m:metric=network".
const (
	TileAttention = "attention" // what failed
	TileUsage     = "usage"     // CPU, memory and network, by source
	TileSources   = "sources"   // how many run, by source
	TileTop       = "top"       // what uses the most
	TilePorts     = "ports"     // what is published on this computer
	TileResources = "resources" // images, volumes, networks, snapshots
	TileNetwork   = "network"   // what sends and receives the most
	TileGraph     = "graph"     // a chart of what is used, over the last minutes
	TileMap       = "map"       // how what runs is reached
	TileEngine    = "engine"    // rungvx and the host
	TileQuick     = "quick"     // the presets
)

// A tile is a third, a half or all of the page wide.
const (
	TileThird = 's'
	TileHalf  = 'm'
	TileFull  = 'l'
)

// tileSizes are the widths a tile can have, narrowest first.
var tileSizes = []rune{TileThird, TileHalf, TileFull}

// Tile is one tile of the Overview page, how wide it is, and what it was
// set to show.
type Tile struct {
	ID   string
	Size rune
	// N tells the tiles of a kind the page holds several of apart: the
	// first is 0.
	N int
	// Opts is what the tile was set to show, as "key=value&key=value" in
	// the order of its kind's options, each left out while it is as the
	// kind has it at first.
	Opts string
}

// Key names the tile among those on the page: its kind, and which of the
// kind where it is not the first.
func (t Tile) Key() string {
	if t.N == 0 {
		return t.ID
	}
	return t.ID + "#" + strconv.Itoa(t.N)
}

// tileChoice is one of the values an option of a tile can have.
type tileChoice struct {
	Value string
	Label func() string
}

// tileOption is something a tile can be set to show, and what it can be
// set to: the first is what it shows until it is changed.
type tileOption struct {
	Key     string
	Title   func() string
	Choices []tileChoice
}

// tileOptions are the options the tiles of a kind have.
func tileOptions(id string) []tileOption {
	metrics := tileOption{Key: "metric", Title: func() string { return tr("Shows") }, Choices: []tileChoice{
		{MetricCPU, func() string { return tr("CPU") }},
		{MetricMemory, func() string { return tr("Memory") }},
		{MetricNetwork, func() string { return tr("Network") }},
	}}
	switch id {
	case TileTop:
		by := metrics
		by.Key, by.Title = "by", func() string { return tr("Ranked by") }
		return []tileOption{by}
	case TileNetwork:
		return []tileOption{{Key: "by", Title: func() string { return tr("Ranked by") }, Choices: []tileChoice{
			{"rate", func() string { return tr("Rate now") }},
			{"total", func() string { return tr("Total since start") }},
		}}}
	case TilePorts:
		return []tileOption{{Key: "conflicts", Title: func() string { return tr("Port conflicts") }, Choices: []tileChoice{
			{"show", func() string { return tr("Shown") }},
			{"hide", func() string { return tr("Hidden") }},
		}}}
	case TileMap, TileGraph:
		of := tileOption{Key: "of", Title: func() string { return tr("Of") }, Choices: []tileChoice{
			{ScopeAll, func() string { return tr("Everything") }},
		}}
		for _, scope := range scopes {
			of.Choices = append(of.Choices, tileChoice{scope, func() string { return scopeTitle(scope) }})
		}
		if id == TileMap {
			return []tileOption{of, {Key: "builtin", Title: func() string { return tr("The engine's own networks") }, Choices: []tileChoice{
				{"hide", func() string { return tr("Hidden") }},
				{"show", func() string { return tr("Shown") }},
			}}}
		}
		return []tileOption{
			metrics,
			of,
			{Key: "span", Title: func() string { return tr("Over") }, Choices: []tileChoice{
				{"5m", func() string { return tr("%d minutes", 5) }},
				{"1m", func() string { return tr("1 minute") }},
				{"10m", func() string { return tr("%d minutes", 10) }},
			}},
			{Key: "style", Title: func() string { return tr("Drawn as") }, Choices: []tileChoice{
				{ChartArea, func() string { return tr("Area") }},
				{ChartLine, func() string { return tr("Line") }},
				{ChartBar, func() string { return tr("Bars") }},
			}},
		}
	}
	return nil
}

// tileMulti reports whether the page can hold several tiles of a kind,
// each set to show something else.
func tileMulti(id string) bool { return id == TileGraph }

// tileOptValues reads an Opts line into its values by key.
func tileOptValues(opts string) map[string]string {
	out := map[string]string{}
	for _, kv := range strings.Split(opts, "&") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// normalTileOpts is opts as a tile of the kind keeps them: the options the
// kind has, set to values they can have, in the kind's order, without those
// that are as they are at first.
func normalTileOpts(id, opts string) string {
	if opts == "" {
		return ""
	}
	set := tileOptValues(opts)
	var parts []string
	for _, o := range tileOptions(id) {
		v, ok := set[o.Key]
		if !ok || v == o.Choices[0].Value || !slices.ContainsFunc(o.Choices, func(c tileChoice) bool { return c.Value == v }) {
			continue
		}
		parts = append(parts, o.Key+"="+v)
	}
	return strings.Join(parts, "&")
}

// Option is what the tile is set to for an option of its kind: the value
// it was given, or the one the kind has at first.
func (t Tile) Option(key string) string {
	for _, o := range tileOptions(t.ID) {
		if o.Key != key {
			continue
		}
		if v, ok := tileOptValues(t.Opts)[key]; ok && slices.ContainsFunc(o.Choices, func(c tileChoice) bool { return c.Value == v }) {
			return v
		}
		return o.Choices[0].Value
	}
	return ""
}

// WithOption is the tile set to value for an option.
func (t Tile) WithOption(key, value string) Tile {
	set := tileOptValues(t.Opts)
	set[key] = value
	parts := make([]string, 0, len(set))
	for k, v := range set {
		parts = append(parts, k+"="+v)
	}
	t.Opts = normalTileOpts(t.ID, strings.Join(parts, "&"))
	return t
}

// overviewTiles are all the kinds of tile there are, in the order the page
// offers them, each with the width it has until the user gives it another.
var overviewTiles = []Tile{
	{ID: TileAttention, Size: TileFull},
	{ID: TileUsage, Size: TileHalf},
	{ID: TileSources, Size: TileHalf},
	{ID: TileTop, Size: TileThird},
	{ID: TilePorts, Size: TileThird},
	{ID: TileResources, Size: TileThird},
	{ID: TileGraph, Size: TileHalf},
	{ID: TileNetwork, Size: TileHalf},
	{ID: TileMap, Size: TileFull},
	{ID: TileEngine, Size: TileHalf},
	{ID: TileQuick, Size: TileFull},
}

// defaultOverview is the page before the user changes it: what runs and
// what it uses. The engine's tile, which the status bar and Settings tell
// too, and the presets', which New sandbox offers, are there to turn on.
func defaultOverview() []Tile {
	var out []Tile
	for _, t := range overviewTiles {
		// The map is a large one to turn on.
		if t.ID != TileEngine && t.ID != TileQuick && t.ID != TileMap {
			out = append(out, t)
		}
	}
	return out
}

// tileSpan is how many sixths of the page a tile of a size takes.
func tileSpan(size rune) int {
	switch size {
	case TileThird:
		return 2
	case TileHalf:
		return 3
	}
	return 6
}

// tileAt is where on the page the tile of a key is, -1 for none.
func tileAt(tiles []Tile, key string) int {
	return slices.IndexFunc(tiles, func(t Tile) bool { return t.Key() == key })
}

// overviewNone is what the settings keep for a page with no tile on it,
// which an empty line would not tell from one never changed.
const overviewNone = "none"

// overviewMost is how many tiles the page holds at most.
const overviewMost = 24

// parseOverview reads the settings' line. Tiles it does not know, and one
// named twice, are left out; an empty line is the default page.
func parseOverview(line string) []Tile {
	line = strings.TrimSpace(line)
	switch line {
	case "":
		return defaultOverview()
	case overviewNone:
		return nil
	}
	var out []Tile
	for _, part := range strings.Split(line, ",") {
		fields := strings.SplitN(strings.TrimSpace(part), ":", 3)
		id, which, _ := strings.Cut(fields[0], "#")
		at := slices.IndexFunc(overviewTiles, func(t Tile) bool { return t.ID == id })
		if at < 0 || len(out) == overviewMost {
			continue
		}
		t := overviewTiles[at]
		if which != "" {
			n, err := strconv.Atoi(which)
			if err != nil || n < 1 || n >= overviewMost || !tileMulti(id) {
				continue
			}
			t.N = n
		}
		if tileAt(out, t.Key()) >= 0 {
			continue
		}
		if len(fields) > 1 {
			if r := []rune(fields[1]); len(r) == 1 && slices.Contains(tileSizes, r[0]) {
				t.Size = r[0]
			}
		}
		if len(fields) > 2 {
			t.Opts = normalTileOpts(id, fields[2])
		}
		out = append(out, t)
	}
	return out
}

// formatOverview is the line parseOverview reads tiles back from: empty
// for the default page, which then follows what later versions make of it.
func formatOverview(tiles []Tile) string {
	if slices.Equal(tiles, defaultOverview()) {
		return ""
	}
	if len(tiles) == 0 {
		return overviewNone
	}
	parts := make([]string, len(tiles))
	for i, t := range tiles {
		parts[i] = t.Key() + ":" + string(t.Size)
		if t.Opts != "" {
			parts[i] += ":" + t.Opts
		}
	}
	return strings.Join(parts, ",")
}

// EditOverview starts changing the Overview page's tiles. What it held is
// kept until Done, for Cancel to put back.
func (m *Model) EditOverview(u ggui.UI) {
	if u.Peek(m.OverviewEdit) {
		return
	}
	m.overviewBefore = slices.Clone(u.Peek(m.Overview))
	m.overviewAt = map[string]int{}
	u.Set(m.OverviewEdit, true)
}

// DoneOverview keeps the page as it was changed.
func (m *Model) DoneOverview(u ggui.UI) {
	if !u.Peek(m.OverviewEdit) {
		return
	}
	u.Set(m.OverviewEdit, false)
	line := formatOverview(u.Peek(m.Overview))
	if u.Peek(m.Settings).Overview != line {
		m.UpdateSettings(u, func(s *store.Settings) { s.Overview = line })
	}
}

// CancelOverview puts the page back as it was when EditOverview began.
func (m *Model) CancelOverview(u ggui.UI) {
	if !u.Peek(m.OverviewEdit) {
		return
	}
	u.Set(m.Overview, m.overviewBefore)
	u.Set(m.OverviewEdit, false)
}

// ResetOverview makes the page the default one. It stays being edited, so
// Cancel still undoes it.
func (m *Model) ResetOverview(u ggui.UI) { u.Set(m.Overview, defaultOverview()) }

// ToggleTile takes the tile of a kind off the page, or puts it back where it
// was taken from while this edit lasts, and at the end otherwise. Of a kind
// the page holds several of, it adds one more.
func (m *Model) ToggleTile(u ggui.UI, id string) {
	if tileMulti(id) {
		m.AddTile(u, id)
		return
	}
	tiles := slices.Clone(u.Peek(m.Overview))
	if tileAt(tiles, id) >= 0 {
		m.RemoveTile(u, id)
		return
	}
	at := slices.IndexFunc(overviewTiles, func(t Tile) bool { return t.ID == id })
	if at < 0 || len(tiles) >= overviewMost {
		return
	}
	t := overviewTiles[at]
	if before := tileAt(m.overviewBefore, id); before >= 0 {
		t.Size, t.Opts = m.overviewBefore[before].Size, m.overviewBefore[before].Opts
	}
	to, ok := m.overviewAt[id]
	if !ok || to > len(tiles) {
		to = len(tiles)
	}
	m.setOverview(u, slices.Insert(tiles, to, t))
}

// AddTile puts one more tile of a kind the page holds several of at its
// end, as the kind is at first: it is then set to show something else.
func (m *Model) AddTile(u ggui.UI, id string) {
	at := slices.IndexFunc(overviewTiles, func(t Tile) bool { return t.ID == id })
	tiles := slices.Clone(u.Peek(m.Overview))
	if at < 0 || !tileMulti(id) || len(tiles) >= overviewMost {
		return
	}
	t := overviewTiles[at]
	for tileAt(tiles, t.Key()) >= 0 {
		t.N++
	}
	m.setOverview(u, append(tiles, t))
}

// RemoveTile takes the tile of a key off the page.
func (m *Model) RemoveTile(u ggui.UI, key string) {
	tiles := slices.Clone(u.Peek(m.Overview))
	at := tileAt(tiles, key)
	if at < 0 {
		return
	}
	if m.overviewAt != nil {
		m.overviewAt[key] = at
	}
	m.setOverview(u, slices.Delete(tiles, at, at+1))
}

// setOverview makes the page tiles. While it is not being edited there is
// no Done to keep it, so it is kept at once.
func (m *Model) setOverview(u ggui.UI, tiles []Tile) {
	u.Set(m.Overview, tiles)
	if u.Peek(m.OverviewEdit) {
		return
	}
	line := formatOverview(tiles)
	if u.Peek(m.Settings).Overview != line {
		m.UpdateSettings(u, func(s *store.Settings) { s.Overview = line })
	}
}

// SetTileOption sets what the tile of a key shows for an option of its
// kind.
func (m *Model) SetTileOption(u ggui.UI, key, option, value string) {
	tiles := slices.Clone(u.Peek(m.Overview))
	at := tileAt(tiles, key)
	if at < 0 {
		return
	}
	next := tiles[at].WithOption(option, value)
	if next == tiles[at] {
		return
	}
	tiles[at] = next
	m.setOverview(u, tiles)
}

// MoveTile puts a tile at index to of the page, counted as the page is
// without it: 0 is first.
func (m *Model) MoveTile(u ggui.UI, key string, to int) {
	tiles := slices.Clone(u.Peek(m.Overview))
	from := tileAt(tiles, key)
	if from < 0 {
		return
	}
	t := tiles[from]
	tiles = slices.Delete(tiles, from, from+1)
	tiles = slices.Insert(tiles, max(0, min(to, len(tiles))), t)
	u.Set(m.Overview, tiles)
}

// DropTile puts the tile of a key beside the tile at: before it, or after.
func (m *Model) DropTile(u ggui.UI, key, at string, before bool) {
	if key == at {
		return
	}
	var rest []Tile
	for _, t := range u.Peek(m.Overview) {
		if t.Key() != key {
			rest = append(rest, t)
		}
	}
	to := tileAt(rest, at)
	if to < 0 {
		return
	}
	if !before {
		to++
	}
	m.MoveTile(u, key, to)
}

// SizeTile makes a tile a third, a half or all of the page wide.
func (m *Model) SizeTile(u ggui.UI, key string, size rune) {
	if !slices.Contains(tileSizes, size) {
		return
	}
	tiles := slices.Clone(u.Peek(m.Overview))
	at := tileAt(tiles, key)
	if at < 0 || tiles[at].Size == size {
		return
	}
	tiles[at].Size = size
	u.Set(m.Overview, tiles)
}
