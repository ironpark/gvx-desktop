package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/inspect"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
	"github.com/ironpark/gvx-desktop/internal/uiblock"
)

func TestNetworkRates(t *testing.T) {
	var st rungv.Stats
	st.Network = append(st.Network, struct {
		Interface string `json:"interface"`
		RxBytes   uint64 `json:"rx_bytes"`
		TxBytes   uint64 `json:"tx_bytes"`
		RxPackets uint64 `json:"rx_packets"`
		TxPackets uint64 `json:"tx_packets"`
	}{Interface: "lo", RxBytes: 900, TxBytes: 900}, struct {
		Interface string `json:"interface"`
		RxBytes   uint64 `json:"rx_bytes"`
		TxBytes   uint64 `json:"tx_bytes"`
		RxPackets uint64 `json:"rx_packets"`
		TxPackets uint64 `json:"tx_packets"`
	}{Interface: "eth0", RxBytes: 3000, TxBytes: 1000})
	rx, tx, ok := guestNetBytes(st)
	if !ok || rx != 3000 || tx != 1000 {
		t.Fatalf("guest bytes = %d, %d, %v: the loopback is not counted", rx, tx, ok)
	}
	if _, _, ok := guestNetBytes(rungv.Stats{}); ok {
		t.Fatal("a guest with no interface was counted")
	}
	r, s, ok := netRate(1000, 500, 3000, 1000, 2*time.Second)
	if !ok || r != 1000 || s != 250 {
		t.Fatalf("rate = %v, %v, %v", r, s, ok)
	}
	// A count that went back is of another run.
	if _, _, ok := netRate(3000, 0, 10, 0, time.Second); ok {
		t.Fatal("a count that went back gave a rate")
	}
	if _, _, ok := netRate(0, 0, 10, 10, 0); ok {
		t.Fatal("no time between two counts gave a rate")
	}
	for in, want := range map[float64]string{0: "0", 812: "812", 1536: "1.5K", 34 * 1024 * 1024: "34M"} {
		if got := rateShort(in); got != want {
			t.Errorf("rateShort(%v) = %q, want %q", in, got, want)
		}
	}
	SetLanguage(LangEnglish)
	v := usageOf(Usage{Memory: 1024, HasNet: true, Rx: 2048, Tx: 0}, true)
	if v.NetShort != "↓2.0K ↑0" || !strings.Contains(v.Line, "2.0 KiB/s") {
		t.Fatalf("usage with a network: %+v", v)
	}
	if v := usageOf(Usage{Memory: 1024}, true); v.Net != "—" || v.NetShort != "—" {
		t.Fatalf("usage without one: %+v", v)
	}
	var ds dockerapi.Stats
	if _, _, ok := ds.NetworkBytes(); ok {
		t.Fatal("a container with no network was counted")
	}
	ds.Networks = map[string]dockerapi.NetworkStats{"eth0": {RxBytes: 5, TxBytes: 7}, "eth1": {RxBytes: 1, TxBytes: 1}}
	if rx, tx, ok := ds.NetworkBytes(); !ok || rx != 6 || tx != 8 {
		t.Fatalf("container bytes = %d, %d, %v", rx, tx, ok)
	}
}

func TestUsageHistory(t *testing.T) {
	scope := func(id string) string {
		if id == "sys" {
			return ScopeSystem
		}
		return ScopeStandalone
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var h UsageHistory
	for i := range usageHistoryLen + 5 {
		h = usageHistoryNext(h, t0.Add(time.Duration(i)*usageInterval),
			map[string]Usage{
				"a":   {CPU: 10, HasCPU: true, Memory: 100, Rx: 5, Tx: 1, HasNet: true},
				"sys": {CPU: 1, HasCPU: true, Memory: 10},
			},
			map[string]Usage{"c": {CPU: 2, HasCPU: true, Memory: 7, Rx: 3, Tx: 3, HasNet: true}}, scope)
	}
	all := h[HistoryAll]
	if len(all) != usageHistoryLen {
		t.Fatalf("the series holds %d points, want the last %d", len(all), usageHistoryLen)
	}
	last := all[len(all)-1]
	if last.CPU != 13 || last.Memory != 117 || last.Rx != 8 || last.Tx != 4 {
		t.Fatalf("the total is %+v", last)
	}
	if p := h[historyScope+ScopeDocker]; len(p) == 0 || p[len(p)-1].Rx != 3 {
		t.Fatalf("Docker's series: %+v", p)
	}
	if p := h[historyScope+ScopeSystem]; len(p) == 0 || p[len(p)-1].Memory != 10 {
		t.Fatalf("System's series: %+v", p)
	}
	if len(h[historySandbox+"a"]) != usageHistoryLen || len(h[historyContainer+"c"]) != usageHistoryLen {
		t.Fatalf("each row has its series: %d, %d", len(h[historySandbox+"a"]), len(h[historyContainer+"c"]))
	}

	// What stopped has no series, and a long while without a sample starts
	// the history again.
	at := last.At.Add(usageInterval)
	h = usageHistoryNext(h, at, map[string]Usage{"a": {Memory: 1}}, nil, scope)
	if _, ok := h[historyContainer+"c"]; ok || len(h[historySandbox+"a"]) != usageHistoryLen {
		t.Fatalf("a row that stopped keeps its series: %v", ok)
	}
	h = usageHistoryNext(h, at.Add(time.Minute), map[string]Usage{"a": {Memory: 1}}, nil, scope)
	if len(h[HistoryAll]) != 1 {
		t.Fatalf("after a minute without samples the series holds %d points, want 1", len(h[HistoryAll]))
	}
	if h = usageHistoryNext(h, at.Add(time.Minute+usageInterval), nil, nil, scope); h != nil {
		t.Fatalf("with nothing running the history is %v", h)
	}

	// A chart of bytes is in the unit its most takes, over the span asked.
	pts := []UsagePoint{{At: t0, Rx: 10}, {At: t0.Add(2 * time.Minute), Rx: 4 * 1024 * 1024, Tx: 1024 * 1024}, {At: t0.Add(3 * time.Minute), Rx: 1}}
	s := usageSeries(pts, MetricNetwork, 90*time.Second)
	if s.Unit != "MiB/s" || len(s.Data) != 2 || s.Data[0].Values["rx"] != 4 || s.Data[0].Values["tx"] != 1 || len(s.Config) != 2 {
		t.Fatalf("the network chart: %+v", s)
	}
	if s := usageSeries(pts, MetricCPU, 0); s.Unit != "%" || len(s.Data) != 3 || len(s.Config) != 1 {
		t.Fatalf("the CPU chart: %+v", s)
	}
}

func TestTileOptions(t *testing.T) {
	// A tile keeps what it was set to, and only that.
	top := Tile{ID: TileTop, Size: TileThird}
	if top.Option("by") != MetricCPU || top.Key() != TileTop {
		t.Fatalf("a tile as it is at first: %q, %q", top.Option("by"), top.Key())
	}
	net := top.WithOption("by", MetricNetwork)
	if net.Opts != "by=network" || net.Option("by") != MetricNetwork {
		t.Fatalf("set to the network: %+v", net)
	}
	if back := net.WithOption("by", MetricCPU); back.Opts != "" {
		t.Fatalf("set back to what it was at first, it keeps %q", back.Opts)
	}
	if odd := top.WithOption("by", "nonsense").WithOption("nope", "x"); odd.Opts != "" {
		t.Fatalf("a value an option cannot have was kept: %q", odd.Opts)
	}

	// The page holds several charts, each set to show something else.
	line := "graph:m:metric=network&style=line,graph#1:s:of=docker&span=10m,top:s:by=memory,graph#1:l,usage#2:m,graph#x:m,ports:s:conflicts=hide&junk=1"
	got := parseOverview(line)
	want := []Tile{
		{ID: TileGraph, Size: TileHalf, Opts: "metric=network&style=line"},
		{ID: TileGraph, Size: TileThird, N: 1, Opts: "of=docker&span=10m"},
		{ID: TileTop, Size: TileThird, Opts: "by=memory"},
		{ID: TilePorts, Size: TileThird, Opts: "conflicts=hide"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parsed %+v\nwant   %+v", got, want)
	}
	if back := parseOverview(formatOverview(want)); !slices.Equal(back, want) {
		t.Fatalf("round trip: %+v", back)
	}
	if got[1].Key() != "graph#1" || got[1].Option("metric") != MetricCPU || got[1].Option("span") != "10m" || got[0].Option("style") != ChartLine {
		t.Fatalf("what the charts show: %+v", got[:2])
	}
	SetLanguage(LangEnglish)
	if a, b := tileTitleOf(got[0]), tileTitleOf(got[1]); a != "Network" || b != "CPU · Docker" {
		t.Fatalf("the charts are called %q and %q", a, b)
	}
	if got := tileTitleOf(want[2]); got != "Top by memory" {
		t.Fatalf("the ranking is called %q", got)
	}
	for _, kind := range overviewTiles {
		for _, o := range tileOptions(kind.ID) {
			if o.Title() == "" || len(o.Choices) < 2 {
				t.Errorf("%s: option %s has nothing to choose between", kind.ID, o.Key)
			}
			for _, c := range o.Choices {
				if c.Label() == "" {
					t.Errorf("%s: option %s has a choice with no name", kind.ID, o.Key)
				}
			}
		}
	}
}

func TestOverviewTilesWithOptions(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 1400))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()
	saved := func() string {
		s, err := st.Settings()
		if err != nil {
			t.Fatal(err)
		}
		return s.Overview
	}
	named := func(name string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == name {
				return true
			}
		}
		return false
	}

	// The default page has the chart and the network's tile, and each tile
	// with something to set has its menu.
	if !named("Options of Chart") && !named("Options of CPU") {
		t.Fatalf("the chart's tile has no options:\n%s", p.Semantics())
	}
	if !named("Options of Network") || !named("Options of Top by CPU") || !named("Options of Published ports") {
		t.Fatalf("a tile with options has no menu:\n%s", p.Semantics())
	}

	// Set outside the editor, an option is kept at once.
	ggui.RunAction(func(u ggui.UI) { m.SetTileOption(u, TileTop, "by", MetricNetwork) })
	p.Frame()
	if !strings.Contains(saved(), "top:s:by=network") || !named("Options of Top by network") {
		t.Fatalf("kept %q after the ranking was set to the network", saved())
	}

	// Another chart is added, set to something else, and taken off again.
	ggui.RunAction(func(u ggui.UI) { m.AddTile(u, TileGraph) })
	ggui.RunAction(func(u ggui.UI) { m.AddTile(u, TileGraph) })
	keys := func() []string {
		var out []string
		for _, tl := range snapshot(m.Overview) {
			if tl.ID == TileGraph {
				out = append(out, tl.Key())
			}
		}
		return out
	}
	if got := keys(); !slices.Equal(got, []string{"graph", "graph#1", "graph#2"}) {
		t.Fatalf("the charts on the page: %v", got)
	}
	ggui.RunAction(func(u ggui.UI) { m.SetTileOption(u, "graph#1", "metric", MetricNetwork) })
	ggui.RunAction(func(u ggui.UI) { m.SetTileOption(u, "graph#1", "of", ScopeDocker) })
	ggui.RunAction(func(u ggui.UI) { m.SetTileOption(u, "graph#2", "metric", MetricMemory) })
	ggui.RunAction(func(u ggui.UI) { m.ToggleTile(u, TileMap) })
	p.Frame()
	if !named("Options of Network · Docker") || !named("Options of Memory") || !named("Options of Connections") {
		t.Fatalf("the tiles set to something else:\n%s", p.Semantics())
	}
	if line := saved(); !strings.Contains(line, "graph#1:m:metric=network&of=docker") || !strings.Contains(line, "graph#2:m:metric=memory") || !strings.Contains(line, "map:l") {
		t.Fatalf("kept %q", line)
	}
	ggui.RunAction(func(u ggui.UI) { m.RemoveTile(u, "graph#1") })
	ggui.RunAction(func(u ggui.UI) { m.AddTile(u, TileGraph) })
	if got := keys(); !slices.Equal(got, []string{"graph", "graph#2", "graph#1"}) {
		t.Fatalf("a chart added after one was taken off: %v", got)
	}
	if again := parseOverview(saved()); !slices.Equal(again, snapshot(m.Overview)) {
		t.Fatalf("the page read back from %q is %+v", saved(), again)
	}

	// With samples, the chart draws; the editor shows each tile's menu too.
	t0 := time.Now().Add(-time.Minute)
	var h UsageHistory
	for i := range 10 {
		h = usageHistoryNext(h, t0.Add(time.Duration(i)*usageInterval),
			map[string]Usage{"a": {CPU: float64(i), HasCPU: true, Memory: 1 << 20, Rx: 2048, Tx: 512, HasNet: true}}, nil,
			func(string) string { return ScopeStandalone })
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.UsageHistory, h) })
	p.Frame()
	if named("Collecting samples…") && !named("CPU · %") {
		t.Fatalf("the chart does not draw its samples:\n%s", p.Semantics())
	}
	p.Tap("Customize")
	p.Frame()
	if !named("Options of Memory") || !named("Remove Memory from the page") {
		t.Fatalf("the editor's controls of a chart:\n%s", p.Semantics())
	}
	p.Tap("Remove Memory from the page")
	p.Tap("Done")
	p.Frame()
	if strings.Contains(saved(), "graph#2") {
		t.Fatalf("a chart taken off in the editor is kept: %q", saved())
	}
}

func TestConnectionMap(t *testing.T) {
	SetLanguage(LangEnglish)
	rows := []Row{
		{Spec: sandbox.Spec{ID: "s1", Name: "web", Image: "nginx"}, State: sandbox.State{Status: sandbox.Running,
			Ports: []sandbox.PublishedPort{{Host: "127.0.0.1:8080", Guest: 80, Proto: "tcp"}},
			Busy:  []sandbox.PublishedPort{{Host: "127.0.0.1:9000", Guest: 9000, Proto: "tcp"}}}},
		{Spec: sandbox.Spec{ID: "s2", Name: "stopped"}},
	}
	exts := []Row{{Spec: sandbox.Spec{ID: "ext-demo", Name: "Demo Ext", Labels: map[string]string{extensionLabel: "demo"}}, State: sandbox.State{Status: sandbox.Running}}}
	var api, db, off dockerapi.Container
	api.ID, api.Names, api.State = "c1", []string{"/api"}, "running"
	api.Ports = []dockerapi.Port{{PublicPort: 3000, PrivatePort: 3000, Type: "tcp"}}
	api.NetworkSettings.Networks = map[string]dockerapi.Endpoint{"app": {NetworkID: "n1"}, "bridge": {NetworkID: "n0"}}
	db.ID, db.Names, db.State = "c2", []string{"/db"}, "running"
	db.NetworkSettings.Networks = map[string]dockerapi.Endpoint{"app": {NetworkID: "n1"}}
	off.ID, off.Names, off.State = "c3", []string{"/off"}, "exited"
	nets := []dockerapi.Network{{ID: "n0", Name: "bridge"}, {ID: "n1", Name: "app"}, {ID: "n2", Name: "empty"}}
	routes := []localproxy.Route{{Host: "api.localhost", Target: "127.0.0.1:3000"}, {Host: "gone.localhost", Target: "127.0.0.1:1"}}

	got := connectionMap(rows, exts, []dockerapi.Container{api, db, off}, nets, routes, mapOptions{Scope: ScopeAll})
	var ids []string
	for _, n := range got.Nodes {
		ids = append(ids, n.ID)
	}
	want := []string{mapHost, "sb:s1", "sb:ext-demo", "ctr:c1", "ctr:c2", "net:n1", "route:api.localhost"}
	if !slices.Equal(ids, want) {
		t.Fatalf("nodes %v\nwant  %v", ids, want)
	}
	has := func(from, to, label string) bool {
		return slices.ContainsFunc(got.Edges, func(e *uiblock.GraphEdge) bool {
			return e.From == from && e.To == to && (label == "" || e.Label == label)
		})
	}
	if !has(mapHost, "sb:s1", "8080") || !has(mapHost, "ctr:c1", "3000") || !has("ctr:c1", "net:n1", "") || !has("ctr:c2", "net:n1", "") ||
		!has("route:api.localhost", "ctr:c1", "3000") || !has(mapHost, "sb:s1", "port in use") {
		t.Fatalf("lines: %+v", got.Edges)
	}
	if has(mapHost, "ctr:c2", "") || len(got.Edges) != 6 {
		t.Fatalf("a line that leads nowhere: %d lines", len(got.Edges))
	}

	// The engine's own networks are drawn when asked for, and one source
	// alone when the map is set to it.
	with := connectionMap(rows, exts, []dockerapi.Container{api, db, off}, nets, routes, mapOptions{Scope: ScopeAll, Builtin: true})
	if !slices.ContainsFunc(with.Nodes, func(n *uiblock.GraphNode) bool { return n.ID == "net:n0" }) {
		t.Fatal("the engine's own network is not drawn when asked for")
	}
	only := connectionMap(rows, exts, []dockerapi.Container{api, db, off}, nets, routes, mapOptions{Scope: ScopeStandalone})
	if len(only.Nodes) != 2 || only.Nodes[1].ID != "sb:s1" {
		t.Fatalf("set to the user's own sandboxes, the map draws %d nodes", len(only.Nodes))
	}
	if a, b := got.sig(), with.sig(); a == b || a != connectionMap(rows, exts, []dockerapi.Container{api, db, off}, nets, routes, mapOptions{Scope: ScopeAll}).sig() {
		t.Fatal("the map's signature does not tell two maps apart, or tells the same one apart from itself")
	}
}

func TestParseNATPolicy(t *testing.T) {
	if v, err := parseNATPolicy([]byte(" null\n")); err != nil || !v.None || !v.Loaded {
		t.Fatalf("no policy: %+v, %v", v, err)
	}
	v, err := parseNATPolicy([]byte(`{"egress":{"default":"deny","rules":[{"action":"allow","cidr":"10.0.2.2/32","protocol":"tcp","ports":"18900"}]},"ingress":{"default":"deny"}}`))
	if err != nil || v.None || v.Egress.Default != "deny" || len(v.Egress.Rules) != 1 || v.Egress.Rules[0].Ports != "18900" || v.Ingress.Default != "deny" {
		t.Fatalf("a policy: %+v, %v", v, err)
	}
	if v, err := parseNATPolicy([]byte("{")); err == nil || v.Err == "" {
		t.Fatalf("a policy that is no JSON: %+v, %v", v, err)
	}
	if got := bitRateText(10_000_000); got != "10 Mbit/s" {
		t.Fatalf("bitRateText = %q", got)
	}
	SetLanguage(LangEnglish)
	if got := limitShare(125_000, 10_000_000); got != "10% of 10 Mbit/s" {
		t.Fatalf("limitShare = %q", got)
	}
}

// The map draws what runs in the page, and the menu of a tile sets what it
// shows from the page itself.
func TestOverviewDrawsTheMapAndSetsOptionsFromTheMenu(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 1600))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()
	web := sandbox.Spec{ID: "s1", Name: "web-demo", Image: "nginx"}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Specs, []sandbox.Spec{web}) })
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.States, map[string]sandbox.State{web.ID: {Status: sandbox.Running,
			Ports: []sandbox.PublishedPort{{Host: "127.0.0.1:8080", Guest: 80, Proto: "tcp"}}}})
	})
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.LocalRoutes, []localproxy.Route{{Host: "web.localhost", Target: "127.0.0.1:8080"}})
	})
	ggui.RunAction(func(u ggui.UI) { m.ToggleTile(u, TileMap) })
	var labels []string
	p.OnInspect(func(f *inspect.Frame) {
		f.DescribeAll()
		labels = labels[:0]
		for _, n := range f.Nodes {
			labels = append(labels, n.Label)
		}
	})
	p.Frame()
	all := strings.Join(labels, "\n") + "\n" + p.Semantics().String()
	for _, want := range []string{"Connections", "web-demo", "web.localhost", "This computer"} {
		if !strings.Contains(all, want) {
			t.Fatalf("the map does not draw %q", want)
		}
	}
	if strings.Contains(all, "UI render error") {
		t.Fatalf("the map failed to draw:\n%s", all)
	}

	// The ranking's menu: choosing Memory sets it, and keeps it.
	p.Tap("Options of Top by CPU")
	p.Frame()
	p.Tap("Memory")
	p.Frame()
	if got := snapshot(m.Overview)[tileAt(snapshot(m.Overview), TileTop)].Option("by"); got != MetricMemory {
		t.Fatalf("after choosing Memory in the menu the ranking is by %q", got)
	}
	s, err := st.Settings()
	if err != nil || !strings.Contains(s.Overview, "top:s:by=memory") {
		t.Fatalf("kept %q, %v", s.Overview, err)
	}
}

// The Sandboxes table shows what a row receives and sends where there is
// room for it, and a sandbox's sheet has its network: traffic, limits and
// the firewall.
func TestSandboxNetworkColumnAndTab(t *testing.T) {
	for _, wide := range []bool{true, false} {
		size := ggui.Sz(1500, 900)
		if !wide {
			size = ggui.Sz(1000, 900)
		}
		m, p := extUINewProbe(t, t.TempDir(), nil, size, nil)
		web := sandbox.Spec{ID: "s1", Name: "web-demo", Image: "nginx", NetRXBPS: 10_000_000, NetTXBPS: 10_000_000}
		ggui.RunAction(func(u ggui.UI) { u.Set(m.Specs, []sandbox.Spec{web}) })
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.States, map[string]sandbox.State{web.ID: {Status: sandbox.Running, PID: 7, Control: true}})
		})
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.SandboxUsage, map[string]Usage{web.ID: {Memory: 1 << 20, HasNet: true, Counted: true, Rx: 2048, Tx: 0, RxTotal: 5 << 20, TxTotal: 1 << 20}})
		})
		ggui.RunAction(func(u ggui.UI) { m.Go(u, PageSandboxes) })
		var labels []string
		p.OnInspect(func(f *inspect.Frame) {
			f.DescribeAll()
			labels = labels[:0]
			for _, n := range f.Nodes {
				labels = append(labels, n.Label)
			}
		})
		p.Frame()
		all := strings.Join(labels, "\n")
		if got := strings.Contains(all, "↓2.0K ↑0"); got != wide {
			t.Fatalf("at %v wide the Network column shows: %v", size.W, got)
		}
		if !wide {
			p.Close()
			continue
		}

		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.NATPolicies, map[string]NATPolicyView{web.ID: {Loaded: true, PID: 7,
				Egress:  NATDirection{Default: "deny", Rules: []NATRule{{Action: "allow", CIDR: "10.0.2.2/32", Protocol: "tcp", Ports: "18900"}}},
				Ingress: NATDirection{Default: "deny"}}})
		})
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.PortConflicts, []PortConflict{{At: time.Now(), Sandbox: web.ID, Name: web.Name, Port: "127.0.0.1:9000"}})
		})
		ggui.RunAction(func(u ggui.UI) { m.OpenUnit(u, unitSandboxPrefix+web.ID) })
		ggui.RunAction(func(u ggui.UI) { u.Set(m.Detail, 5) })
		p.Frame()
		all = strings.Join(labels, "\n") + "\n" + p.Semantics().String()
		for _, want := range []string{"Traffic", "Since it started", "5.0 MiB", "Limit", "10 Mbit/s", "Firewall", "Outbound", "10.0.2.2/32", "18900", "Port conflicts", "127.0.0.1:9000"} {
			if !strings.Contains(all, want) {
				t.Fatalf("the Network tab does not show %q:\n%s", want, p.Semantics())
			}
		}
		p.Close()
	}
}
