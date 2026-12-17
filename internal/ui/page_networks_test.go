package ui

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func testNetworks() []dockerapi.Network {
	shop := dockerapi.Network{Name: "shop_default", ID: "bb11", Driver: "bridge", Labels: map[string]string{"com.docker.compose.project": "shop"},
		Containers: map[string]dockerapi.NetworkMember{
			"c2":   {Name: "shop-redis-1", IPv4Address: "10.89.1.3/24"},
			"c1":   {Name: "shop-web-1", IPv4Address: "10.89.1.2/24"},
			"gone": {Name: "", IPv4Address: "10.89.1.9/24"},
		}}
	shop.IPAM.Config = append(shop.IPAM.Config, struct {
		Subnet  string `json:"Subnet"`
		Gateway string `json:"Gateway"`
	}{"10.89.1.0/24", "10.89.1.1"})
	return []dockerapi.Network{
		{Name: "scratch", ID: "ee44", Driver: "bridge"},
		shop,
		{Name: "none", ID: "dd33", Driver: "null"},
		{Name: "bridge", ID: "aa11", Driver: "bridge"},
	}
}

func TestSortFilterAndChooseNetworks(t *testing.T) {
	nets := testNetworks()
	var names []string
	for _, n := range sortNetworks(nets) {
		names = append(names, n.Name)
	}
	// One's own first, by name, and the built-in ones after them.
	if !slices.Equal(names, []string{"scratch", "shop_default", "bridge", "none"}) {
		t.Errorf("sorted %v", names)
	}
	for q, want := range map[string]int{"": 4, "shop": 1, "10.89.1": 1, "NULL": 1, "bb1": 1, "nothing": 0} {
		if got := len(filterNetworks(nets, q)); got != want {
			t.Errorf("filter %q: %d, want %d", q, got, want)
		}
	}
	if chosenNetwork(nets, "shop_default").ID != "bb11" || chosenNetwork(nets, "bb11").Name != "shop_default" {
		t.Error("chosen by name or ID")
	}
	// None is chosen until one is, and one that is gone is not.
	if got := chosenNetwork(nets, "gone").Name + chosenNetwork(nets, "").Name; got != "" {
		t.Errorf("chosen without a match = %s, want none", got)
	}
	if got := len(scopeNetworks(nets, NetworkScopeInUse)); got != 1 {
		t.Errorf("in use: %d", got)
	}
	// Unused are the ones a prune removes: the built-in ones are not.
	if got := scopeNetworks(nets, NetworkScopeUnused); len(got) != 1 || got[0].Name != "scratch" {
		t.Errorf("unused: %v", got)
	}
}

func TestNetworkForm(t *testing.T) {
	nets := testNetworks()
	for _, c := range []struct {
		name, subnet, gateway string
		ok, problem           bool
	}{
		{"", "", "", false, false}, // nothing to make, and nothing wrong yet
		{"backend", "", "", true, false},
		{"backend", "10.89.5.0/24", "10.89.5.1", true, false},
		{"-bad", "", "", false, true},
		{"has space", "", "", false, true},
		{"scratch", "", "", false, true},                      // taken
		{"backend", "10.89.5.0", "", false, true},             // no prefix length
		{"backend", "fd00::/64", "", false, true},             // not IPv4
		{"backend", "10.89.1.128/25", "", false, true},        // overlaps shop_default
		{"backend", "", "10.89.5.1", false, true},             // a gateway with no subnet
		{"backend", "10.89.5.0/24", "10.89.6.1", false, true}, // a gateway outside it
		{"backend", "10.89.5.0/24", "not an address", false, true},
	} {
		ok, problem := networkForm(c.name, c.subnet, c.gateway, nets)
		if ok != c.ok || (problem != "") != c.problem {
			t.Errorf("networkForm(%q, %q, %q) = %v, %q", c.name, c.subnet, c.gateway, ok, problem)
		}
	}
}

func TestNetworkCandidates(t *testing.T) {
	shop := testNetworks()[1]
	web := dockerapi.Container{ID: "c1", Names: []string{"/shop-web-1"}}
	late := dockerapi.Container{ID: "c9", Names: []string{"/late"}}
	late.NetworkSettings.Networks = map[string]dockerapi.Endpoint{"shop_default": {}}
	ctrs := []dockerapi.Container{{ID: "c7", Names: []string{"/worker"}}, web, late, {ID: "c5", Names: []string{"/api"}}}
	var names []string
	for _, c := range networkCandidates(shop, ctrs) {
		names = append(names, c.Name())
	}
	// Those on it are left out, by the network's word or the container's.
	if !slices.Equal(names, []string{"api", "worker"}) {
		t.Errorf("candidates %v", names)
	}
	if got := networkCandidates(testNetworks()[2], ctrs); got != nil {
		t.Errorf("none takes no container: %v", got)
	}
}

func TestNetworkMembers(t *testing.T) {
	web := dockerapi.Container{ID: "c1", Names: []string{"/shop-web-1"}, State: "running"}
	web.NetworkSettings.Networks = map[string]dockerapi.Endpoint{"shop_default": {DNSNames: []string{"shop-web-1", "web", "c1"}}}
	redis := dockerapi.Container{ID: "c2", Names: []string{"/shop-redis-1"}, State: "exited"}
	redis.NetworkSettings.Networks = map[string]dockerapi.Endpoint{"shop_default": {Aliases: []string{"redis"}}}
	got := networkMembers(testNetworks()[1], []dockerapi.Container{web, redis})
	if len(got) != 3 {
		t.Fatalf("members %+v", got)
	}
	// By name; the one the containers' list does not have yet comes first,
	// with no name and no state.
	if got[0].ID != "gone" || got[0].State != "" || got[0].Address != "10.89.1.9" {
		t.Errorf("unknown member %+v", got[0])
	}
	if got[1].Name != "shop-redis-1" || got[1].State != "exited" || !slices.Equal(got[1].Names, []string{"redis"}) {
		t.Errorf("redis %+v", got[1])
	}
	if got[2].Address != "10.89.1.2" || got[2].State != "running" || !slices.Equal(got[2].Names, []string{"shop-web-1", "web", "c1"}) {
		t.Errorf("web %+v", got[2])
	}
}

func TestNetworkRemovable(t *testing.T) {
	nets := testNetworks()
	if networkRemovable(nets[0]) != "" {
		t.Error("an unused network of one's own can be removed")
	}
	if networkRemovable(nets[1]) == "" || networkRemovable(nets[3]) == "" {
		t.Error("a used or built-in network cannot")
	}
}

// The Networks page opens only while the engine does, as Containers does,
// and shows the chosen network with its containers.
func TestNetworksPage(t *testing.T) {
	dir := t.TempDir()
	set := store.DefaultSettings()
	set.Language = LangEnglish
	st := store.Store{Dir: dir}
	st.SaveSettings(set)
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1200, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	t.Cleanup(p.Close)
	p.Frame()

	web := dockerapi.Container{ID: "c1", Names: []string{"/shop-web-1"}, State: "running"}
	web.NetworkSettings.Networks = map[string]dockerapi.Endpoint{"shop_default": {IPAddress: "10.89.1.2", DNSNames: []string{"shop-web-1", "web"}}}
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerContainers, Listing[dockerapi.Container]{Loaded: true, Items: []dockerapi.Container{web}})
	})
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Items: testNetworks()})
	})
	ggui.RunAction(func(u ggui.UI) { m.ShowNetwork(u, "shop_default") })
	for range 3 {
		p.Frame()
	}
	if snapshot(m.Page) != PageNetworks {
		t.Fatalf("page %s", snapshot(m.Page))
	}
	for _, want := range []string{"Networks", "shop_default", "10.89.1.0/24", "10.89.1.2", "also web",
		"Containers on it reach each other by name: their container name, Compose service and aliases."} {
		if !semShows(p, want) {
			t.Errorf("no %q on the page:\n%s", want, p.Semantics())
		}
	}
	// Its other tab says what it is.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkTab, 1) })
	p.Frame()
	for _, want := range []string{"Compose project", "10.89.1.1", "docker network inspect shop_default"} {
		if !semShows(p, want) {
			t.Errorf("no %q in the details:\n%s", want, p.Semantics())
		}
	}
	// The details go as they are closed, and with the network.
	ggui.RunAction(func(u ggui.UI) { m.CloseNetwork(u) })
	p.Frame()
	if semShows(p, "docker network inspect shop_default") || !semShows(p, "shop_default") {
		t.Errorf("closed, the details should be down and the list stay:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { m.SelectNetwork(u, "scratch") })
	p.Frame()
	if snapshot(m.Network).Name != "scratch" {
		t.Fatalf("chosen %q", snapshot(m.Network).Name)
	}
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Items: testNetworks()[1:]})
	})
	p.Frame()
	if snapshot(m.Network).ID != "" {
		t.Errorf("a network that is gone should take its details with it")
	}
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Items: testNetworks()})
	})

	// The scopes count and narrow the list.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkScope, NetworkScopeInUse) })
	p.Frame()
	if _, ok := p.Semantics().Find(ggui.RoleRow, "scratch"); ok {
		t.Errorf("In use should leave scratch out:\n%s", p.Semantics())
	}
	if _, ok := p.Semantics().Find(ggui.RoleRow, "shop_default"); !ok {
		t.Errorf("In use should list shop_default:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkQuery, "nothing-like-this") })
	p.Frame()
	if !semShows(p, "No networks match the current filter.") {
		t.Fatalf("no word of the empty filter:\n%s", p.Semantics())
	}
	p.Tap("Clear filter")
	p.Frame()
	if snapshot(m.NetworkQuery) != "" || snapshot(m.NetworkScope) != NetworkScopeAll {
		t.Errorf("Clear filter left %q, %q", snapshot(m.NetworkQuery), snapshot(m.NetworkScope))
	}

	// The container's Connect tab lists the network, and leads back to it.
	ggui.RunAction(func(u ggui.UI) { m.SelectContainer(u, "c1") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ContainerDetail, 1) })
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageContainers) })
	for range 3 {
		p.Frame()
	}
	for _, want := range []string{"Reached as shop-web-1, web", "10.89.1.2"} {
		if !semShows(p, want) {
			t.Errorf("no %q in the Connect tab:\n%s", want, p.Semantics())
		}
	}
}

// semShows reports whether the window shows text, as a node's name.
func semShows(p *ggui.Probe, text string) bool {
	for _, n := range p.Semantics().All() {
		if n.Name == text {
			return true
		}
	}
	return false
}

// A network is made from the form, a container is put on it and taken off
// it, each by the engine's own call.
func TestNetworkCreateConnectDisconnect(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	m, p := bulkTestModel(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/networks/") {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			calls = append(calls, r.URL.Path+" "+string(body))
			mu.Unlock()
			if r.URL.Path == "/networks/create" {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"Id":"ff55","Warning":""}`))
			}
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	called := func(n int) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(calls) >= n
		}
	}
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		return calls[len(calls)-1]
	}
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Items: testNetworks()})
	})

	// A form with something wrong makes nothing.
	ggui.RunAction(func(u ggui.UI) { m.OpenNetworkDialog(u) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkName, "scratch") })
	ggui.RunAction(func(u ggui.UI) { m.CreateNetwork(u) })
	p.Frame()
	if called(1)() || !snapshot(m.NetworkOpen) {
		t.Fatalf("a taken name was sent: %v", calls)
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkName, "backend") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkSubnet, "10.89.5.0/24") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NetworkInternal, true) })
	ggui.RunAction(func(u ggui.UI) { m.CreateNetwork(u) })
	waitUntil(t, p, "the network made", called(1))
	if got := last(); got != `/networks/create {"Name":"backend","Driver":"bridge","Internal":true,"IPAM":{"Config":[{"Subnet":"10.89.5.0/24"}]}}` {
		t.Errorf("create sent %s", got)
	}
	waitUntil(t, p, "the dialog closed", func() bool { return !snapshot(m.NetworkOpen) })
	if got := snapshot(m.SelectedNetwork); got != "backend" {
		t.Errorf("the new network should be the open one, got %q", got)
	}

	shop := testNetworks()[1]
	ggui.RunAction(func(u ggui.UI) { m.ConnectNetwork(u, shop, dockerapi.Container{ID: "c7", Names: []string{"/worker"}}) })
	waitUntil(t, p, "the container connected", called(2))
	if got := last(); got != `/networks/bb11/connect {"Container":"c7"}` {
		t.Errorf("connect sent %s", got)
	}

	// One call to a network at a time: the next waits for this one's end.
	waitUntil(t, p, "the connect done", func() bool { return !snapshot(m.BusyOps)["net:bb11"] })

	// Taking one off asks first.
	ggui.RunAction(func(u ggui.UI) { m.AskDisconnectNetwork(u, shop, NetworkMember{ID: "c1", Name: "shop-web-1"}) })
	if !snapshot(m.ConfirmOpen) || snapshot(m.ConfirmTitle) != "Disconnect shop-web-1 from shop_default?" {
		t.Fatalf("confirm = open:%v title:%q", snapshot(m.ConfirmOpen), snapshot(m.ConfirmTitle))
	}
	if called(3)() {
		t.Fatal("disconnected before the answer")
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	waitUntil(t, p, "the container disconnected", called(3))
	if got := last(); got != `/networks/bb11/disconnect {"Container":"c1"}` {
		t.Errorf("disconnect sent %s", got)
	}
}

// The details sheet stands where its grip is dragged to: at any height
// between its head and the page, at its head alone near the page's foot,
// and over all of the page near its top.
func TestTheSheetStandsWhereItIsDragged(t *testing.T) {
	m, p := bulkTestModel(t, nil, nil)
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Items: testNetworks()})
	})
	ggui.RunAction(func(u ggui.UI) { m.ShowNetwork(u, "scratch") })
	frames(p)
	drag := func(up float64) {
		t.Helper()
		g, ok := p.Semantics().Find(ggui.RoleButton, "Resize the details")
		if !ok {
			t.Fatalf("no grip:\n%s", p.Semantics())
		}
		at := ggui.Pt(g.Rect.Origin.X+g.Rect.Size.W/2, g.Rect.Origin.Y+g.Rect.Size.H/2)
		p.Press(at)
		p.DragOver(ggui.Pt(at.X, at.Y-up/2))
		p.DragOver(ggui.Pt(at.X, at.Y-up))
		p.Release(ggui.Pt(at.X, at.Y-up))
		frames(p)
	}
	near := func(got, want float64) bool { return got > want-4 && got < want+4 }
	if got := snapshot(m.SheetHeight); got != sheetHalfH || snapshot(m.SheetSize) != SheetHalf {
		t.Fatalf("the sheet opens at %v, size %d", got, snapshot(m.SheetSize))
	}
	// Anywhere between, it stays as tall as it was left.
	drag(120)
	if got := snapshot(m.SheetHeight); !near(got, sheetHalfH+120) || snapshot(m.SheetSize) != SheetHalf {
		t.Errorf("dragged 120 up: height %v, size %d", got, snapshot(m.SheetSize))
	}
	drag(-200)
	if got := snapshot(m.SheetHeight); !near(got, sheetHalfH-80) || snapshot(m.SheetSize) != SheetHalf {
		t.Errorf("dragged 200 down: height %v, size %d", got, snapshot(m.SheetSize))
	}
	// Short of what it shows anything at, it is no shorter.
	drag(-120)
	if got := snapshot(m.SheetHeight); got != sheetMidMin || snapshot(m.SheetSize) != SheetHalf {
		t.Errorf("dragged short: height %v, size %d", got, snapshot(m.SheetSize))
	}
	// Near the page's top it takes the page, and keeps the height to come
	// back to.
	drag(2000)
	if snapshot(m.SheetSize) != SheetFull || snapshot(m.SheetHeight) != sheetMidMin {
		t.Errorf("dragged to the top: height %v, size %d", snapshot(m.SheetHeight), snapshot(m.SheetSize))
	}
	// Near its foot, its head alone; a row opened then stands it up again.
	drag(-2000)
	if snapshot(m.SheetSize) != SheetPeek {
		t.Errorf("dragged to the foot: size %d", snapshot(m.SheetSize))
	}
	ggui.RunAction(func(u ggui.UI) { m.SelectNetwork(u, "shop_default") })
	if snapshot(m.SheetSize) != SheetHalf {
		t.Errorf("a row opened should stand the sheet up, size %d", snapshot(m.SheetSize))
	}
}
