package ui

import (
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/uiblock"
)

// The connection map draws how what runs is reached: this computer, the
// names the local proxy answers to, what runs with the ports it has here,
// and the engine's networks with the containers on them.
const (
	mapHost      = "host"
	mapSandbox   = unitSandboxPrefix
	mapContainer = unitContainerPrefix
	mapNetwork   = "net:"
	mapRoute     = "route:"
	// mapMost is how many nodes the map draws at most.
	mapMost = 100
)

// netMap is the connection map: its nodes and the lines between them.
type netMap struct {
	Nodes []*uiblock.GraphNode
	Edges []*uiblock.GraphEdge
	// More is how many nodes were left out of a map with too many.
	More int
}

// sig tells one map from another, so that it is drawn again only when it
// changed.
func (n netMap) sig() string {
	var b strings.Builder
	for _, x := range n.Nodes {
		fmt.Fprintf(&b, "%s|%s|%s|%s;", x.ID, x.Label, x.Subtitle, x.Tone)
	}
	for _, e := range n.Edges {
		fmt.Fprintf(&b, "%s>%s|%s|%t;", e.From, e.To, e.Label, e.Dashed)
	}
	return b.String()
}

// mapOptions are what the map leaves out.
type mapOptions struct {
	// Scope is the one source drawn, or ScopeAll.
	Scope string
	// Builtin draws the engine's own networks too, which every container
	// that names no other is on.
	Builtin bool
}

// hostPort is the port of a host address a sandbox published: 8080 of
// 127.0.0.1:8080, 0 of a socket's path.
func hostPort(addr string) int {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(port)
	return n
}

// portsLabel writes a few ports in a line's room.
func portsLabel(ports []string) string {
	const most = 3
	if len(ports) > most {
		return strings.Join(ports[:most], ", ") + fmt.Sprintf(" +%d", len(ports)-most)
	}
	return strings.Join(ports, ", ")
}

// connectionMap is the map of what runs now.
func connectionMap(rows, exts []Row, ctrs []dockerapi.Container, nets []dockerapi.Network, routes []localproxy.Route, opts mapOptions) netMap {
	var out netMap
	seen := map[string]bool{}
	node := func(n *uiblock.GraphNode) bool {
		if seen[n.ID] {
			return true
		}
		if len(out.Nodes) >= mapMost {
			out.More++
			return false
		}
		seen[n.ID] = true
		out.Nodes = append(out.Nodes, n)
		return true
	}
	edge := func(e *uiblock.GraphEdge) {
		if seen[e.From] && seen[e.To] {
			out.Edges = append(out.Edges, e)
		}
	}
	wants := func(scope string) bool { return opts.Scope == "" || opts.Scope == ScopeAll || opts.Scope == scope }
	node(&uiblock.GraphNode{ID: mapHost, Label: tr("This computer"), Group: "host", Weight: 2})

	// byPort is what has a port of this computer, for the proxy's names.
	byPort := map[int]string{}
	sandbox := func(r Row, scope, group string) {
		if !r.State.Status.Active() || !wants(scope) {
			return
		}
		id := mapSandbox + r.Spec.ID
		if !node(&uiblock.GraphNode{ID: id, Label: r.Spec.Name, Group: group, Subtitle: r.Spec.Image, Tone: "success"}) {
			return
		}
		var ports []string
		for _, p := range r.State.Ports {
			if hp := hostPort(p.Host); hp != 0 {
				byPort[hp] = id
				ports = append(ports, strconv.Itoa(hp))
			}
		}
		if len(ports) > 0 {
			edge(&uiblock.GraphEdge{From: mapHost, To: id, Label: portsLabel(ports)})
		}
		for range r.State.Busy {
			edge(&uiblock.GraphEdge{From: mapHost, To: id, Label: tr("port in use"), Tone: "warning", Dashed: true})
			break
		}
	}
	for _, r := range rows {
		sandbox(r, sandboxScope(r.Spec), "sandbox")
	}
	for _, r := range exts {
		sandbox(r, ScopeSystem, "extension")
	}

	if wants(ScopeDocker) {
		running := map[string]bool{}
		for _, c := range ctrs {
			if c.State != "running" && c.State != "paused" {
				continue
			}
			id := mapContainer + c.ID
			sub := c.Image
			if p := c.Project(); p != "" {
				sub = "Compose · " + p
			}
			if !node(&uiblock.GraphNode{ID: id, Label: c.Name(), Group: "container", Subtitle: sub, Tone: "success"}) {
				continue
			}
			running[c.ID] = true
			var ports []string
			for _, p := range containerPorts(c) {
				if p.PublicPort != 0 {
					byPort[p.PublicPort] = id
					ports = append(ports, strconv.Itoa(p.PublicPort))
				}
			}
			if len(ports) > 0 {
				sort.Strings(ports)
				edge(&uiblock.GraphEdge{From: mapHost, To: id, Label: portsLabel(slices.Compact(ports))})
			}
		}
		for _, n := range sortNetworks(nets) {
			if n.Builtin() && !opts.Builtin {
				continue
			}
			var members []string
			for _, c := range ctrs {
				if !running[c.ID] {
					continue
				}
				for name, ep := range c.NetworkSettings.Networks {
					if ep.NetworkID == n.ID || name == n.Name {
						members = append(members, c.ID)
						break
					}
				}
			}
			// A network nothing that runs is on tells nothing of how it is
			// reached.
			if len(members) == 0 {
				continue
			}
			subnet, _ := n.Subnet()
			id := mapNetwork + n.ID
			if !node(&uiblock.GraphNode{ID: id, Label: n.Name, Group: "network", Subtitle: subnet, Tone: "muted"}) {
				continue
			}
			for _, c := range members {
				edge(&uiblock.GraphEdge{From: mapContainer + c, To: id, Dashed: true})
			}
		}
	}

	// The names the local proxy answers to, each to what has the port it
	// passes to.
	for _, r := range routes {
		to, ok := byPort[hostPort(r.Target)]
		if !ok {
			continue
		}
		id := mapRoute + r.Host
		if node(&uiblock.GraphNode{ID: id, Label: r.Host, Group: "domain", Subtitle: "HTTPS", Tone: "accent"}) {
			edge(&uiblock.GraphEdge{From: id, To: to, Label: strconv.Itoa(hostPort(r.Target))})
		}
	}
	return out
}

// OpenMapNode opens what a node of the connection map is: a sandbox, an
// extension, a container or a network.
func (m *Model) OpenMapNode(u ggui.UI, id string) {
	switch {
	case strings.HasPrefix(id, mapNetwork):
		m.ShowNetwork(u, strings.TrimPrefix(id, mapNetwork))
	case strings.HasPrefix(id, mapContainer):
		m.OpenUnit(u, id)
	case strings.HasPrefix(id, mapSandbox):
		sb := strings.TrimPrefix(id, mapSandbox)
		for _, r := range u.Peek(m.ExtRows) {
			if r.Spec.ID == sb {
				m.OpenExtensionUnit(u, r.Spec.Labels[extensionLabel])
				return
			}
		}
		m.OpenUnit(u, id)
	}
}

// connectionMapView is the connection map, so high, drawn again when what
// it shows changes. A node is opened by choosing it where live is set.
func connectionMapView(m *Model, opts mapOptions, height float64, live bool) ggui.Widget {
	form := newBlockForm()
	data := ggui.Derived(func(r ggui.Read) netMap {
		var ctrs []dockerapi.Container
		var nets []dockerapi.Network
		if r.Get(m.ContainersOpen) {
			ctrs, nets = r.Get(m.DockerContainers).Items, r.Get(m.DockerNetworks).Items
		}
		return connectionMap(r.Get(m.Rows), r.Get(m.ExtRows), ctrs, nets, r.Get(m.LocalRoutes), opts)
	}).WithEqual(func(a, b netMap) bool { return a.sig() == b.sig() && a.More == b.More })
	return ggui.View(data, func(d netMap) ggui.Widget {
		if len(d.Nodes) <= 1 {
			return widget.Box(widget.Center(widget.Text(tr("Nothing is running.")).Size(13).Color(colorDim))).Height(height)
		}
		graph := &uiblock.Node{
			ID:         "/map",
			Kind:       uiblock.KindGraph,
			Text:       tr("Connections"),
			GraphNodes: d.Nodes,
			GraphEdges: d.Edges,
			MaxHeight:  height,
			Change:     live,
		}
		form.redraw()
		w := renderUIBlockTree("gvx", "connections", graph, graph, form, func(u ggui.UI, ev uiblock.Event) {
			if ev.Kind == uiblock.EventChange {
				m.OpenMapNode(u, ev.Value)
			}
		})
		if d.More == 0 {
			return w
		}
		return widget.Column(w, widget.Text(trn(d.More, "%d more is not drawn.", "%d more are not drawn.")).Size(12).Color(colorDim)).Gap(6).Stretch()
	})
}
