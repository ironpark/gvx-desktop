package ui

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
)

// The states of the Networks page, past the engine's: dockerd did not
// answer, it has yet to, it lists nothing the filter keeps, or it has
// listed its networks.
const (
	networksFailed = iota + 1
	networksLoading
	networksFiltered
	networksListed
)

var networkScopes = []string{NetworkScopeAll, NetworkScopeInUse, NetworkScopeUnused}

// The columns of the networks' list: name, driver, subnet, the containers
// on it, when it was made, and the room of what is done to it.
var networkCols = []listCol{
	{flex: 2.2}, {width: 84}, {flex: 1.0}, {flex: 1.5}, {width: 112}, {width: 100},
}

// networksPage lists the engine's networks as the other resources' pages
// list theirs: the page's title with what is done to all of them, the
// scopes and the filter, and the list, with the details of the network
// that is opened in the sheet under it.
func networksPage(m *Model) ggui.Widget {
	all := ggui.Map(m.DockerNetworks, func(l Listing[dockerapi.Network]) []dockerapi.Network { return sortNetworks(l.Items) }).WithEqual(nil)
	visible := ggui.Derived(func(r ggui.Read) []dockerapi.Network {
		return filterNetworks(scopeNetworks(r.Get(all), r.Get(m.NetworkScope)), r.Get(m.NetworkQuery))
	}).WithEqual(nil)

	tabs := make([]ui.TabPage, len(networkScopes))
	for i, scope := range networkScopes {
		count := ggui.Map(all, func(list []dockerapi.Network) string { return itoa(len(scopeNetworks(list, scope))) })
		tabs[i] = ui.Tab(networkScopeTitle(scope), nil).Header(tabHead(networkScopeTitle(scope), count))
	}
	scopeBind := ggui.Bind(
		func(r ggui.Read) int { return max(slices.Index(networkScopes, r.Get(m.NetworkScope)), 0) },
		func(u ggui.UI, i int) { u.Set(m.NetworkScope, networkScopes[i]) },
	)
	closed := ggui.Not(m.ContainersOpen)
	bar := widget.Column(
		pageTitleBar(tr("Networks"), nil, storageActionGroup(
			ggui.View(m.NetworkMap, func(on bool) ggui.Widget {
				// The same list, drawn: what reaches what.
				label, icon := tr("Map"), lucide.Waypoints
				if on {
					label, icon = tr("List"), lucide.List
				}
				return ui.Button(label, func(u ggui.UI) { u.Set(m.NetworkMap, !on) }).Outline().Size(ui.ButtonSmall).Leading(glyph(icon, 14))
			}),
			tip(iconButton(lucide.RefreshCw, tr("Refresh networks"), func(u ggui.UI) {
				m.LoadDockerNetworks(u)
				m.LoadDocker(u)
			}).BindDisabled(closed), tr("Refresh")),
			ui.Button(tr("Prune"), m.AskPruneNetworks).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.Eraser, 14)).BindDisabled(ggui.Derived(func(r ggui.Read) bool {
				return !r.Get(m.ContainersOpen) || r.Get(m.BusyOps)["net:prune"]
			})),
			ui.Button(tr("Create network"), m.OpenNetworkDialog).Size(ui.ButtonSmall).Leading(glyph(lucide.Plus, 14)).BindDisabled(closed),
		)),
		// The tabs and the filter are the list's: the map draws what runs,
		// whatever the list was narrowed to.
		ggui.If(ggui.Not(m.NetworkMap), func() ggui.Widget {
			return tabBar(
				ui.Tabs(scopeBind, tabs...).Line().Name(tr("Network status")),
				quietFilter(m.NetworkQuery, tr("Filter"), tr("Filter by name, subnet or project")),
			)
		}),
	).Stretch()

	netKey := func(n dockerapi.Network) string { return n.ID }
	netLabel := func(n dockerapi.Network) string { return n.Name }
	netCanSelect := func(n dockerapi.Network) (bool, string) {
		if why := networkRemovable(n); why != "" {
			return false, why
		}
		return true, ""
	}
	checked := newBulkSelection()
	checkedItems := ggui.Combine(visible, checked, func(items []dockerapi.Network, sel map[string]bool) []dockerapi.Network {
		return selectedItems(items, sel, netKey, netCanSelect)
	}).WithEqual(nil)
	checkedCount := ggui.Map(checkedItems, func(items []dockerapi.Network) int { return len(items) })
	clearChecked := func(u ggui.UI) { clearSelection(u, checked) }
	ticks := selectCheckboxColumn(visible, checked, netKey, netLabel, netCanSelect)
	bulkBar := ggui.If(ggui.Map(checkedCount, func(n int) bool { return n > 0 }), func() ggui.Widget {
		remove := ui.Button(tr("Remove…"), func(u ggui.UI) {
			m.AskRemoveNetworks(u, u.Peek(checkedItems), clearChecked)
		}).Destructive().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Trash, 13)).BindDisabled(ggui.Map(m.BusyOps, func(b map[string]bool) bool {
			return b["net:bulk"]
		}))
		return widget.Box(bulkActionStrip(checkedCount, clearChecked, remove)).Pad(8, pageSide, 0, pageSide)
	})

	heads := listHeadWidgets(listGutter, networkCols, ticks.Header,
		dimText(tr("Name")), dimText(tr("Driver")), dimText(tr("Subnet")), dimText(tr("Containers")), dimText(tr("Created")), dimText(""))
	nav := &rowNav{}
	step := func(key string) func(int) {
		return func(by int) {
			rows := snapshot(visible)
			at := slices.IndexFunc(rows, func(n dockerapi.Network) bool { return n.ID == key })
			if i := at + by; at >= 0 && i >= 0 && i < len(rows) {
				nav.claim = rows[i].ID
			}
		}
	}
	list := widget.EachKeyed(visible, netKey, func(_ ggui.Build, _ string, it ggui.Source[dockerapi.Network]) ggui.Widget {
		key := snapshot(it).ID
		return listRow(snapshot(it).Name, networkCells(m, it), func(u ggui.UI) { m.SelectNetwork(u, key) }).
			Named(ggui.Map(it, netLabel)).
			Selected(ggui.Map(m.Network, func(n dockerapi.Network) bool { return n.ID == key })).
			Lead(ticks.Cell(it)).
			Actions(networkRowActions(m, it)).
			Nav(nav, key, step(key))
	}).Stretch()

	type netViewState struct {
		state int
		err   string
	}
	state := ggui.Derived(func(r ggui.Read) netViewState {
		l := r.Get(m.DockerNetworks)
		switch {
		case r.Get(m.ContainersAccess) != ContainersOpen:
			return netViewState{}
		case l.Err != "":
			return netViewState{state: networksFailed, err: l.Err}
		case !l.Loaded:
			return netViewState{state: networksLoading}
		case len(r.Get(visible)) == 0:
			return netViewState{state: networksFiltered}
		}
		return netViewState{state: networksListed}
	})
	body := ggui.View(state, func(s netViewState) ggui.Widget {
		switch s.state {
		case 0:
			return widget.Box(dockerStarting(m, networksGate())).Pad(16, pageSide)
		case networksFailed:
			return widget.Box(ui.Alert(tr("Could not list networks"), s.err).Destructive().Icon(icons.Alert)).Pad(16, pageSide)
		case networksLoading:
			return widget.Center(widget.Row(ui.Spinner(), ui.Caption(tr("Loading networks…"))).Gap(8))
		case networksFiltered:
			return widget.Center(widget.Column(
				ui.Caption(tr("No networks match the current filter.")),
				ui.Button(tr("Clear filter"), func(u ggui.UI) {
					u.Set(m.NetworkQuery, "")
					u.Set(m.NetworkScope, NetworkScopeAll)
				}).Outline().Size(ui.ButtonExtraSmall),
			).Gap(10).Align(widget.AlignCenter))
		}
		// What a network is for, under the list: with the built-in ones
		// alone, the way to the first of one's own.
		hint := ggui.View(ggui.Map(all, func(list []dockerapi.Network) bool {
			return slices.ContainsFunc(list, func(n dockerapi.Network) bool { return !n.Builtin() })
		}), func(own bool) ggui.Widget {
			text := tr("Containers on a network of their own reach each other by name. Compose makes one for each project.")
			if !own {
				text = tr("These are the engine's own. Containers reach each other by name on a network that was made: Compose makes one for each project, or create one here.")
			}
			return widget.Box(widget.Text(text).Size(12.5).Color(colorDim)).Pad(14, listGutter, 0, listGutter)
		})
		return widget.Column(
			widget.Box(heads).Pad(0, pageSide),
			widget.Expanded(widget.Scroll(widget.Box(widget.Column(list, hint).Stretch()).Pad(2, pageSide, 16, pageSide))),
		).Stretch()
	})
	// The map stands in for the list, and shows without the engine too:
	// sandboxes have ports of this computer with Docker closed.
	content := ggui.View(m.NetworkMap, func(on bool) ggui.Widget {
		if !on {
			return widget.Column(bulkBar, widget.Expanded(body)).Stretch()
		}
		note := widget.Text(tr("This computer's ports and names lead to what runs, and containers to the networks they are on. Choose one to open it.")).Size(12.5).Color(colorDim)
		return widget.Scroll(widget.Box(widget.Column(
			connectionMapView(m, mapOptions{Scope: ScopeAll}, 520, true),
			note,
		).Gap(10).Stretch()).Pad(12, pageSide, 16, pageSide))
	})

	page := widget.Column(bar, widget.Expanded(content)).Stretch()
	open := ggui.Map(m.Network, func(n dockerapi.Network) bool { return n.ID != "" })
	return sheetOverlay(m, page, networkSheet(m), open)
}

func networkScopeTitle(scope string) string {
	switch scope {
	case NetworkScopeInUse:
		return tr("In use")
	case NetworkScopeUnused:
		return tr("Unused")
	}
	return tr("All")
}

// networksGate words the Networks page while the engine opens.
func networksGate() gateWords {
	g := dockerGate()
	g.icon = lucide.Network
	g.starting[1] = tr("Its networks show here once dockerd is ready.")
	return g
}

// networkCells are a network's row: its name with what it is, its driver
// and subnet, who is on it, and when it was made.
func networkCells(m *Model, r ggui.Readable[dockerapi.Network]) ggui.Widget {
	type nameView struct {
		name, project    string
		builtin, private bool
	}
	name := ggui.View(ggui.Map(r, func(n dockerapi.Network) nameView {
		return nameView{n.Name, n.Project(), n.Builtin(), n.Internal}
	}), func(v nameView) ggui.Widget {
		text := widget.Text(v.name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		icon := glyph(lucide.Network, 15).Color(colorGray)
		if v.builtin {
			text, icon = text.Color(colorGray), icon.Color(colorDim)
		}
		cells := []ggui.Widget{icon, widget.Flexible(ui.OverflowTooltip(text))}
		switch {
		case v.builtin:
			cells = append(cells, ui.Badge(tr("Built in")).Outline())
		case v.project != "":
			cells = append(cells, tip(ui.Badge(v.project).Secondary(), tr("Made by the Compose project %s", v.project)))
		}
		if v.private {
			cells = append(cells, tip(ui.Badge(tr("Internal")).Outline(), tr("Containers on it have no way out to the internet.")))
		}
		return widget.Row(cells...).Gap(8).Align(widget.AlignCenter)
	})

	type membersView struct {
		n, running int
		names      string
		none       bool // host and none, which hold no container apart
	}
	members := ggui.View(ggui.Derived(func(rd ggui.Read) membersView {
		n := rd.Get(r)
		mem := networkMembers(n, rd.Get(m.DockerContainers).Items)
		v := membersView{n: len(mem), none: n.Name == "host" || n.Name == "none"}
		var names []string
		for _, x := range mem {
			if x.State == "running" {
				v.running++
			}
			if x.Name != "" {
				names = append(names, x.Name)
			}
		}
		v.names = strings.Join(names, ", ")
		return v
	}), func(v membersView) ggui.Widget {
		switch {
		case v.n == 0 && v.none:
			return widget.Text("—").Size(13).Color(colorDim)
		case v.n == 0:
			return ui.Caption(tr("unused")).Size(12).Color(colorDim)
		}
		mark := dot(colorDim, 6)
		if v.running > 0 {
			mark = dot(colorGreen, 7)
		}
		cells := []ggui.Widget{mark, widget.Text(itoa(v.n)).Size(13).Weight(ggui.WeightMedium).NoWrap()}
		if v.names == "" {
			return widget.Row(cells...).Gap(6).Align(widget.AlignCenter)
		}
		cells = append(cells, widget.Flexible(ui.Caption("· "+v.names).Size(12).NoWrap().Ellipsis()))
		return tip(widget.Row(cells...).Gap(6).Align(widget.AlignCenter),
			v.names+"\n"+trn(v.n, "%d container", "%d containers")+" · "+tr("%d running", v.running))
	})

	created := ggui.View(ggui.Combine(r, m.Now, func(n dockerapi.Network, now time.Time) [2]string {
		at := n.CreatedAt()
		if n.Builtin() || at.IsZero() {
			return [2]string{"—", ""}
		}
		return [2]string{since(at, now), at.Local().Format("2006-01-02 15:04")}
	}), func(pair [2]string) ggui.Widget {
		text := widget.Text(pair[0]).Size(13).Color(colorGray).NoWrap().Ellipsis()
		if pair[1] != "" {
			return tip(text, pair[1])
		}
		return text
	})

	return listCells(networkCols,
		name,
		quietText(ggui.Map(r, func(n dockerapi.Network) string { return n.Driver })),
		ui.MonoOf(ggui.Map(r, func(n dockerapi.Network) string {
			if sub, _ := n.Subnet(); sub != "" {
				return sub
			}
			return "—"
		})).Size(12).Color(colorGray).NoWrap().Ellipsis(),
		members,
		created,
	)
}

// networkRowActions are what is done to a network from its row.
func networkRowActions(m *Model, r ggui.Readable[dockerapi.Network]) ggui.Widget {
	type act struct {
		n    dockerapi.Network
		busy bool
	}
	return ggui.View(ggui.Combine(r, m.BusyOps, func(n dockerapi.Network, b map[string]bool) act {
		return act{n: n, busy: b["net:"+n.ID]}
	}).WithEqual(func(a, b act) bool { return a.busy == b.busy && a.n.Equal(b.n) }), func(st act) ggui.Widget {
		return widget.Row(networkRemoveButton(m, st.n, st.busy), networkMenu(m, st.n, st.busy)).Gap(2)
	})
}

// networkRemovable says why n cannot be removed, or "" when it can.
func networkRemovable(n dockerapi.Network) string {
	switch {
	case n.Builtin():
		return tr("A built-in network cannot be removed.")
	case len(n.Containers) > 0:
		return tr("Containers are on it. Remove them or take them off it first.")
	}
	return ""
}

func networkRemoveButton(m *Model, n dockerapi.Network, busy bool) ggui.Widget {
	why := networkRemovable(n)
	b := iconButton(lucide.Trash, tr("Remove %s", n.Name), func(u ggui.UI) { m.AskRemoveNetwork(u, n) }).Disabled(why != "" || busy)
	if why != "" {
		return tip(b, why)
	}
	return tip(b, tr("Remove"))
}

// networkMenu is what can be done with a network.
func networkMenu(m *Model, n dockerapi.Network, busy bool) ggui.Widget {
	return moreMenu(tr("More actions for %s", n.Name),
		ui.MenuItem(tr("Copy name"), func(u ggui.UI) { m.Copy(u, n.Name, n.Name) }),
		ui.MenuItem(tr("Copy ID"), func(u ggui.UI) { m.Copy(u, n.ID, n.ShortID()) }),
		ui.MenuItem(tr("Copy docker run command"), func(u ggui.UI) {
			m.Copy(u, "docker run --rm -it --network "+n.Name+" alpine sh", "docker run")
		}).Disabled(n.Name == "none"),
		ui.MenuItem(tr("Copy docker network inspect command"), func(u ggui.UI) {
			m.Copy(u, "docker network inspect "+n.Name, "docker network inspect")
		}),
		ui.MenuSeparator(),
		ui.MenuItem(tr("Remove…"), func(u ggui.UI) { m.AskRemoveNetwork(u, n) }).Destructive().Disabled(networkRemovable(n) != "" || busy),
	)
}

// networkSheet is the open network's details: who is on it, with the way
// to put a container on it and to take one off, and what it is.
func networkSheet(m *Model) ggui.Widget {
	// While the sheet goes down it keeps the network it showed.
	last := ""
	shown := ggui.Derived(func(r ggui.Read) string {
		if id := r.Get(m.Network).ID; id != "" {
			last = id
		}
		return last
	})
	return entering(shown, func(id string) ggui.Widget {
		if id == "" {
			return ggui.Empty()
		}
		type view struct {
			n       dockerapi.Network
			members []NetworkMember
			others  []dockerapi.Container
			busy    bool
		}
		var kept dockerapi.Network
		v := ggui.Derived(func(r ggui.Read) view {
			ctrs := r.Get(m.DockerContainers).Items
			for _, n := range r.Get(m.DockerNetworks).Items {
				if n.ID == id {
					kept = n
					break
				}
			}
			return view{kept, networkMembers(kept, ctrs), networkCandidates(kept, ctrs), r.Get(m.BusyOps)["net:"+id]}
		}).WithEqual(func(a, b view) bool {
			return a.n.Equal(b.n) && a.busy == b.busy && slicesEqualMembers(a.members, b.members) &&
				slices.EqualFunc(a.others, b.others, func(x, y dockerapi.Container) bool {
					return x.ID == y.ID && x.Name() == y.Name() && x.State == y.State
				})
		})
		header := ggui.View(v, func(v view) ggui.Widget { return networkHead(m, v.n, v.members, v.others, v.busy) })
		count := ggui.Map(v, func(v view) string {
			if len(v.members) == 0 {
				return ""
			}
			return itoa(len(v.members))
		})
		tabs := ui.Tabs(m.NetworkTab,
			ui.Tab(tr("Containers"), sheetScroll(ggui.View(v, func(v view) ggui.Widget {
				return networkMembersTab(m, v.n, v.members, v.others, v.busy)
			}))).Header(tabHead(tr("Containers"), count)),
			headTab(tr("Details"), sheetScroll(ggui.View(v, func(v view) ggui.Widget { return networkInfo(m, v.n) }))),
		).Line().Name(tr("Network details"))
		return sheetFrameWith(m, m.CloseNetwork, header, tabs)
	})
}

func slicesEqualMembers(a, b []NetworkMember) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Name != b[i].Name || a[i].Address != b[i].Address || a[i].State != b[i].State ||
			strings.Join(a[i].Names, ",") != strings.Join(b[i].Names, ",") {
			return false
		}
	}
	return true
}

// networkHead is the head of a network's details: its name, how many are
// on it, what it is in a line, and what is done to it.
func networkHead(m *Model, n dockerapi.Network, members []NetworkMember, others []dockerapi.Container, busy bool) ggui.Widget {
	meta := []string{n.Driver}
	if sub, gw := n.Subnet(); sub != "" {
		meta = append(meta, sub)
		if gw != "" {
			meta = append(meta, tr("gateway %s", gw))
		}
	}
	if n.Internal {
		meta = append(meta, tr("internal"))
	}
	if p := n.Project(); p != "" {
		meta = append(meta, "compose: "+p)
	}
	state := stateLabel(colorGray, tr("No containers"), false, "")
	if len(members) > 0 {
		running := 0
		for _, mem := range members {
			if mem.State == "running" {
				running++
			}
		}
		col := colorGray
		if running > 0 {
			col = colorGreen
		}
		state = stateLabel(col, trn(len(members), "%d container", "%d containers"), false, tr("%d running", running))
	}
	actions := []ggui.Widget{networkConnectMenu(m, n, others, busy)}
	if networkRemovable(n) == "" {
		actions = append(actions, ui.Button(tr("Remove"), func(u ggui.UI) { m.AskRemoveNetwork(u, n) }).Outline().Leading(glyph(lucide.Trash, 14)).Disabled(busy))
	}
	actions = append(actions, networkMenu(m, n, busy))
	// The name and what it is share the room before the actions, which
	// stay at the end however short the two are.
	cells := []ggui.Widget{widget.Expanded(widget.Row(
		widget.Flexible(ui.OverflowTooltip(widget.Text(n.Name).Size(14).Weight(ggui.WeightSemibold).NoWrap().Ellipsis())),
		state,
		widget.Flexible(ui.OverflowTooltip(widget.Text(strings.Join(meta, " · ")).Size(12).Color(colorGray).NoWrap().Ellipsis())),
	).Gap(12).Align(widget.AlignCenter))}
	for _, a := range actions {
		if b, ok := a.(*ui.ButtonWidget); ok {
			a = b.Size(ui.ButtonSmall)
		}
		cells = append(cells, a)
	}
	return widget.Row(cells...).Gap(8).Align(widget.AlignCenter)
}

// networkConnectMenu puts one of the containers that are not on n on it.
// There is none to show for host and none, which take no container so.
func networkConnectMenu(m *Model, n dockerapi.Network, others []dockerapi.Container, busy bool) ggui.Widget {
	if n.Name == "host" || n.Name == "none" {
		return ggui.Empty()
	}
	face := widget.Row(glyph(lucide.Plus, 14), widget.Text(tr("Connect container")).Size(12).Weight(ggui.WeightMedium).NoWrap()).Gap(6).Align(widget.AlignCenter)
	var entries []ui.MenuEntry
	for _, c := range others {
		label := c.Name()
		if c.State != "running" {
			label += "  ·  " + c.State
		}
		entries = append(entries, ui.MenuItem(label, func(u ggui.UI) { m.ConnectNetwork(u, n, c) }))
	}
	menu := ui.MenuWith(face, entries...).Name(tr("Connect a container to %s", n.Name)).Disabled(len(others) == 0 || busy)
	menu.Popup().Align(widget.PopupEnd)
	w := restyled(func(t *uitheme.Theme) *uitheme.Theme { return ui.ButtonDefault.Restyle(t, ui.ButtonSmall.Base) }, menu)
	if len(others) == 0 {
		return tip(w, tr("Every container is on it already, or there is none."))
	}
	return w
}

// networkMembersTab lists the containers on n under how they reach each
// other there.
func networkMembersTab(m *Model, n dockerapi.Network, members []NetworkMember, others []dockerapi.Container, busy bool) ggui.Widget {
	parts := []ggui.Widget{widget.Box(widget.Text(networkReach(n)).Size(12.5).Color(colorGray)).Pad(4, 0, 6, 0)}
	if len(members) == 0 {
		text := tr("No container is on this network. Connect one here, or start one with docker run --network %s.", n.Name)
		if n.Name == "host" || n.Name == "none" {
			text = tr("No container is on this network.")
		}
		return widget.Column(append(parts, hairline(), widget.Box(widget.Text(text).Size(13).Color(colorDim)).Pad(12, 0))...).Stretch()
	}
	for _, mem := range members {
		parts = append(parts, lineRow(networkMemberCells(m, n, mem, busy)...))
	}
	parts = append(parts, hairline())
	return widget.Column(parts...).Stretch()
}

// networkInfo is what a network is, with the commands that use it.
func networkInfo(m *Model, n dockerapi.Network) ggui.Widget {
	sub, gw := n.Subnet()
	created := ""
	if at := n.CreatedAt(); !at.IsZero() && !n.Builtin() {
		created = at.Local().Format("2006-01-02 15:04:05")
	}
	out := tr("Yes")
	switch {
	case n.Name == "none" || n.Driver == "null":
		out = tr("No")
	case n.Internal:
		out = tr("No: the network is internal")
	}
	parts := []ggui.Widget{
		kvText(tr("Name"), n.Name),
		kv("ID", widget.Row(
			widget.Flexible(ui.Mono(n.ID).Size(12).NoWrap().Ellipsis()),
			tip(iconButton(lucide.Copy, tr("Copy ID"), func(u ggui.UI) { m.Copy(u, n.ID, n.ShortID()) }), tr("Copy ID")),
		).Gap(6).Align(widget.AlignCenter)),
		kvText(tr("Driver"), n.Driver),
		kvText(tr("Subnet"), sub),
		kvText(tr("Gateway"), gw),
		kvText(tr("Internet access"), out),
	}
	if p := n.Project(); p != "" {
		parts = append(parts, kvText(tr("Compose project"), p))
	}
	parts = append(parts, kvText(tr("Created"), created))
	if len(n.Labels) > 0 {
		var labels []ggui.Widget
		for _, k := range slices.Sorted(maps.Keys(n.Labels)) {
			labels = append(labels, ui.Badge(k+"="+n.Labels[k]).Outline())
		}
		parts = append(parts, kv(tr("Labels"), widget.Wrap(labels...).Gap(6)))
	}
	parts = append(parts, widget.Box(sectionTitle(tr("Commands"), tr("For a terminal where docker uses the gvx context."))).Pad(10, 0, 0, 0))
	if n.Name != "none" {
		parts = append(parts, copyable(m, "docker run --rm -it --network "+n.Name+" alpine sh", "docker run"))
	}
	if n.Name != "none" && n.Name != "host" {
		parts = append(parts, copyable(m, "docker network connect "+n.Name+" <container>", "docker network connect"))
	}
	parts = append(parts, copyable(m, "docker network inspect "+n.Name, "docker network inspect"))
	return widget.Column(parts...).Gap(10).Stretch()
}

// networkReach says how the containers on n reach each other.
func networkReach(n dockerapi.Network) string {
	switch {
	case n.Name == "host":
		return tr("Host networking is not available in the sandbox engine: containers asking for it get a network of their own.")
	case n.Name == "none" || n.Driver == "null":
		return tr("Containers on it have no network at all.")
	case n.Builtin():
		return tr("Containers only on the default bridge each have a network of their own and cannot reach each other. Put them on a network of their own to have them reach each other by name.")
	case n.Internal:
		return tr("Containers on it reach each other by name (container name, Compose service and aliases), and have no way out to the internet.")
	}
	return tr("Containers on it reach each other by name: their container name, Compose service and aliases.")
}

// networkMemberCells are a container on a network: its state, its name
// and the names others reach it by, its address, and the ways to the
// container and off the network.
func networkMemberCells(m *Model, n dockerapi.Network, mem NetworkMember, busy bool) []ggui.Widget {
	col := colorGray
	switch mem.State {
	case "running":
		col = colorGreen
	case "paused", "restarting":
		col = colorAmber
	case "dead":
		col = colorRed
	}
	addr := mem.Address
	if n.Builtin() {
		addr = "" // the sandbox's own NAT, the same in every container
	}
	displayName := mem.Name
	if displayName == "" && mem.ID != "" {
		displayName = mem.ID[:min(12, len(mem.ID))]
	}
	var names []string
	for _, nm := range mem.Names {
		if nm != displayName && !(len(nm) == 12 && strings.HasPrefix(mem.ID, nm)) {
			names = append(names, nm)
		}
	}
	state := mem.State
	if state == "" {
		state = tr("starting")
	}
	label := []ggui.Widget{widget.Flexible(ui.OverflowTooltip(widget.Text(displayName).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()))}
	if len(names) > 0 {
		label = append(label, widget.Flexible(ui.OverflowTooltip(ui.Caption(tr("also %s", strings.Join(names, ", "))).Size(12).NoWrap().Ellipsis())))
	}
	row := []ggui.Widget{
		tip(widget.Box(stateDot(col)).Pad(2), state),
		widget.Expanded(widget.Row(label...).Gap(10).Align(widget.AlignCenter)),
	}
	if addr != "" {
		row = append(row,
			ui.Mono(addr).Size(12).Color(colorGray).NoWrap(),
			tip(iconButton(lucide.Copy, tr("Copy address"), func(u ggui.UI) { m.Copy(u, addr, addr) }), tr("Copy address")),
		)
	}
	if mem.State != "" {
		id := mem.ID
		row = append(row, tip(iconButton(lucide.ArrowRight, tr("Show %s", displayName), func(u ggui.UI) {
			m.ShowContainer(u, id, 1)
		}), tr("Show container")))
	}
	if n.Name != "host" && n.Name != "none" {
		row = append(row, tip(iconButton(lucide.Unplug, tr("Disconnect %s", displayName), func(u ggui.UI) {
			m.AskDisconnectNetwork(u, n, mem)
		}).Disabled(busy), tr("Disconnect")))
	}
	return row
}
