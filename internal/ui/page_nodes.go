package ui

import (
	"cmp"
	"slices"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// nodesSection lists the cluster's nodes on the Kubernetes page, with Add
// node, and Remove for each agent.
func nodesSection(m *Model) ggui.Widget {
	nodes := ggui.Derived(func(r ggui.Read) []ClusterNode {
		r.Get(m.ActiveCluster)
		return sortNodesBy(clusterNodes(m.activeClusterRows(r, r.Get(m.Rows)), r.Get(m.KubeNodes)), r.Get(m.NodeSort))
	}).WithEqual(func(a, b []ClusterNode) bool { return slices.EqualFunc(a, b, ClusterNode.Equal) })
	type addState struct {
		why    string
		adding bool
	}
	blocked := ggui.Derived(func(r ggui.Read) addState {
		rows, adding := r.Get(m.Rows), r.Get(m.AddingNode)
		r.Get(m.ActiveCluster)
		return addState{why: m.addNodeBlocked(r, rows), adding: adding}
	})
	add := ggui.View(blocked, func(st addState) ggui.Widget {
		if st.adding {
			return ui.ButtonWith(widget.Row(ui.Spinner().Size(12), widget.Text(tr("Adding node…"))).Gap(6).Align(widget.AlignCenter), nil).
				Outline().Size(ui.ButtonSmall).Name(tr("Add node")).Disabled(true)
		}
		b := ui.Button(tr("Add node"), m.AddNode).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.Plus, 13)).Disabled(st.why != "")
		if st.why != "" {
			return tip(b, st.why)
		}
		return b
	})
	count := widget.TextOf(ggui.Map(nodes, func(ns []ClusterNode) string {
		if len(ns) == 0 {
			return ""
		}
		return trn(len(ns), "%d node", "%d nodes")
	})).Size(12).Color(colorDim).NoWrap()
	name := func(n ClusterNode) string { return n.Row.Spec.Name }
	cols := []flatCol[ClusterNode]{
		{title: tr("Name"), sortKey: NodeSortName, col: listCol{flex: 1.2}, cell: func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(n ClusterNode) [3]string {
				return [3]string{n.Row.Spec.Name, n.Addr, n.Version}
			}), func(info [3]string) ggui.Widget {
				lbl := widget.Text(info[0]).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
				var parts []string
				if info[1] != "" {
					parts = append(parts, info[1])
				}
				if info[2] != "" {
					parts = append(parts, info[2])
				}
				if len(parts) == 0 {
					return lbl
				}
				return tip(lbl, info[0]+" · "+cmp.Or(info[1], "—")+" · "+cmp.Or(info[2], "—"))
			})
		}},
		{title: tr("Role"), sortKey: NodeSortRole, col: listCol{width: 52}, cell: func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return quietText(ggui.Map(r, func(n ClusterNode) string {
				if n.Server {
					return tr("server")
				}
				return tr("agent")
			}))
		}},
		{title: tr("Status"), sortKey: NodeSortStatus, col: listCol{width: 96}, cell: func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(n ClusterNode) ClusterNode { return n }).WithEqual(ClusterNode.Equal), nodeStatusLabel)
		}},
		{title: tr("Pods"), col: listCol{width: 56}, cell: func(r ggui.Readable[ClusterNode]) ggui.Widget {
			type count struct {
				node string
				n    int
			}
			return ggui.View(ggui.Combine(r, m.Pods, func(n ClusterNode, l Listing[kubeapi.Pod]) count {
				if !n.Registered || n.NodeName == "" {
					return count{}
				}
				c := count{node: n.NodeName}
				for _, p := range l.Items {
					if p.Spec.Node == n.NodeName {
						c.n++
					}
				}
				return c
			}), func(c count) ggui.Widget {
				switch {
				case c.node == "":
					return widget.Text("—").Size(13).NoWrap()
				case c.n == 0:
					return widget.Text("0").Size(13).NoWrap()
				}
				// Its pods are a tap away.
				return tip(quietLink(itoa(c.n), func(u ggui.UI) { m.ShowNodePods(u, c.node) }), tr("Show the pods on this node"))
			})
		}},
		{title: tr("CPU / Mem"), col: listCol{width: 120}, cell: func(r ggui.Readable[ClusterNode]) ggui.Widget {
			return quietText(ggui.Combine(r, m.NodeUsage, func(n ClusterNode, usage map[string]kubeapi.Usage) string {
				if !n.Registered || n.NodeName == "" {
					return "—"
				}
				u, ok := usage[n.NodeName]
				if !ok {
					return "—"
				}
				v := podUsageOf(u, true)
				return v.CPU + " · " + v.Mem
			}))
		}},
	}
	actions := func(r ggui.Readable[ClusterNode]) ggui.Widget {
		return ggui.View(ggui.Map(r, func(n ClusterNode) ClusterNode { return n }).WithEqual(ClusterNode.Equal), func(n ClusterNode) ggui.Widget {
			id := n.Row.Spec.ID
			acts := []ggui.Widget{
				tip(iconButton(lucide.ScrollText, tr("Logs of %s", n.Row.Spec.Name), func(u ggui.UI) { m.ShowSandbox(u, id, 0) }), tr("Logs")),
			}
			var menuItems []ui.MenuEntry
			if n.Registered && n.NodeName != "" {
				nodeName := n.NodeName
				menuItems = append(menuItems, ui.MenuItem(tr("View YAML"), func(u ggui.UI) { m.OpenResourceYAML(u, "Node", "", nodeName) }))
				if n.Unschedulable {
					menuItems = append(menuItems, ui.MenuItem(tr("Uncordon"), func(u ggui.UI) { m.SetNodeSchedulable(u, nodeName, true) }))
				} else {
					menuItems = append(menuItems, ui.MenuItem(tr("Cordon"), func(u ggui.UI) { m.SetNodeSchedulable(u, nodeName, false) }))
				}
				menuItems = append(menuItems, ui.MenuItem(tr("Drain…"), func(u ggui.UI) { m.AskDrainNode(u, nodeName) }))
			}
			if !n.Server {
				if len(menuItems) > 0 {
					menuItems = append(menuItems, ui.MenuSeparator())
				}
				menuItems = append(menuItems, ui.MenuItem(tr("Remove node"), func(u ggui.UI) { m.AskRemoveNode(u, id) }).Destructive())
			}
			if len(menuItems) > 0 {
				acts = append(acts, moreMenu(tr("More actions for %s", n.Row.Spec.Name), menuItems...))
			}
			return widget.Row(acts...).Gap(2)
		})
	}
	table := ggui.View(ggui.Map(nodes, func(ns []ClusterNode) bool { return len(ns) > 0 }), func(any bool) ggui.Widget {
		if !any {
			return widget.Column(hairline(), widget.Box(dimText(tr("Set up Kubernetes to add nodes.")).Size(13)).Pad(11, 0)).Stretch()
		}
		return sortableFlatTable(nodes, func(n ClusterNode) string { return n.Row.Spec.ID }, name, cols, m.NodeSort, m.ToggleNodeSort, actions,
			func(u ggui.UI, n ClusterNode) { m.ShowSandbox(u, n.Row.Spec.ID, 0) })
	})
	return widget.Column(
		sectionHead(tr("Nodes"), count, add),
		table,
		widget.Box(widget.Text(tr("Each node runs in a sandbox of its own. Agents join the server on a network the app makes between them.")).
			Size(12.5).Color(colorDim)).Pad(10, 0, 0, 0),
	).Stretch()
}

// nodeStatusLabel is what the cluster says of a node, or its sandbox's
// state while it is in none.
func nodeStatusLabel(n ClusterNode) ggui.Widget {
	st := n.Row.State
	switch {
	case !st.Status.Active():
		return statusLabel(st)
	case st.Status == sandbox.Stopping:
		return stateLabel(colorAmber, tr("Stopping"), true, "")
	case st.Paused:
		return stateLabel(colorAmber, tr("Paused"), false, "")
	case n.Ready && n.Unschedulable:
		return stateLabel(colorAmber, tr("Cordoned"), false, tr("Scheduling disabled"))
	case n.Ready:
		return stateLabel(colorGreen, tr("Ready"), false, "")
	case n.Registered:
		return stateLabel(colorAmber, tr("Not ready"), false, "")
	}
	return stateLabel(colorAmber, tr("Joining…"), true, "")
}
