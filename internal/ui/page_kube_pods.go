package ui

import (
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

// podsView is the Pods view of the cluster: its pods as kubectl get pods
// lists them, filtered as its workloads are, with the details of the one
// that is opened in the sheet under them.
func podsView(m *Model) ggui.Widget {
	visible := ggui.Derived(m.visiblePods).WithEqual(nil)
	st := ggui.Derived(func(r ggui.Read) kubeEmptyState {
		all := r.Get(m.Pods).Items
		return kubeEmptyState{
			visible:  len(r.Get(visible)),
			hidden:   len(all) - len(userPods(all, r.Get(m.SystemPods))),
			filtered: strings.TrimSpace(r.Get(m.PodQuery)) != "" || r.Get(m.KubeNamespace) != "" || r.Get(m.PodNode) != "" || r.Get(m.PodOwner) != (WorkloadRef{}),
		}
	})
	note := kubeEmpty(m, st, func(u ggui.UI) {
		u.Set(m.PodQuery, "")
		u.Set(m.KubeNamespace, "")
		u.Set(m.PodNode, "")
		u.Set(m.PodOwner, WorkloadRef{})
	}, func() kubeEmptyWords {
		return kubeEmptyWords{
			icon:    lucide.Hexagon,
			title:   tr("No pods yet"),
			text:    tr("Apply a workload, or install a chart, and its pods show here."),
			action:  applyYAMLAction(m),
			noMatch: tr("No pods match the current filter."),
			hidden: func(n int) string {
				return trn(n, "%d system pod hidden by the switch above.", "%d system pods hidden by the switch above.")
			},
		}
	})
	return widget.Column(podsTable(m, visible), note).Stretch()
}

// podsTable lists pods a row each. A tap opens the pod's details, and the
// row of the pod they show is marked.
func podsTable(m *Model, rows ggui.Readable[[]kubeapi.Pod]) ggui.Widget {
	type P = kubeapi.Pod
	summary := func(r ggui.Readable[P]) ggui.Readable[kubeapi.Summary] { return ggui.Map(r, P.Summarize) }
	usage := func(r ggui.Readable[P]) ggui.Readable[usageView] {
		return ggui.Combine(r, m.PodUsage, func(p P, all map[string]PodUse) usageView {
			u, ok := all[p.Key()]
			return podUsageOf(u.Total, ok)
		})
	}
	figure := func(text ggui.Readable[string]) ggui.Widget {
		return ggui.View(text, func(s string) ggui.Widget {
			t := widget.Text(s).Size(13).NoWrap()
			if s == "—" || s == "" || s == "0" {
				return t.Color(colorDim)
			}
			return t
		})
	}
	cols := []flatCol[P]{
		{title: tr("Name"), col: listCol{flex: 2}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return ggui.View(ggui.Map(r, P.Name), func(name string) ggui.Widget {
				return ui.OverflowTooltip(widget.Text(name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis())
			})
		}},
		{title: tr("Namespace"), col: listCol{flex: 0.7}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Map(r, P.Namespace))
		}},
		{title: tr("Status"), col: listCol{flex: 1.5}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(p P) P { return p }).WithEqual(P.Equal), podStatusLabel)
		}},
		{title: tr("Ready"), col: listCol{width: 48}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return widget.TextOf(ggui.Map(summary(r), kubeapi.Summary.ReadyText)).Size(13).NoWrap()
		}},
		{title: tr("Restarts"), col: listCol{width: 60}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return figure(ggui.Map(summary(r), func(s kubeapi.Summary) string { return itoa(s.Restarts) }))
		}},
		{title: tr("Age"), col: listCol{width: 72}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(p P, now time.Time) string {
				if p.Metadata.Created.IsZero() {
					return "—"
				}
				return since(p.Metadata.Created, now)
			}))
		}},
		{title: tr("Node"), col: listCol{flex: 0.7}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return quietText(ggui.Map(r, func(p P) string {
				if p.Spec.Node == "" {
					return "—"
				}
				return p.Spec.Node
			}))
		}},
		{title: tr("CPU"), col: listCol{width: 52, right: true}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return figure(ggui.Map(usage(r), func(v usageView) string { return v.CPU }))
		}},
		{title: tr("Memory"), col: listCol{width: 76, right: true}, cell: func(r ggui.Readable[P]) ggui.Widget {
			return figure(ggui.Map(usage(r), func(v usageView) string { return v.Mem }))
		}},
	}
	lc := make([]listCol, 0, len(cols)+1)
	heads := make([]ggui.Widget, 0, len(cols)+1)
	for _, c := range cols {
		lc = append(lc, c.col)
		heads = append(heads, dimText(c.title))
	}
	lc = append(lc, listCol{width: 68})
	heads = append(heads, dimText(""))
	// The pod the sheet shows, "" while it is down.
	open := ggui.Derived(func(r ggui.Read) string {
		if !m.podOpen(r) {
			return ""
		}
		return r.Get(m.Pod).Key()
	})
	list := widget.EachKeyed(rows, P.Key, func(_ ggui.Build, _ string, it ggui.Source[P]) ggui.Widget {
		key := snapshot(it).Key()
		cells := make([]ggui.Widget, len(cols))
		for i, c := range cols {
			cells[i] = c.cell(it)
		}
		return listRow(snapshot(it).Name(), listCells(lc, cells...), func(u ggui.UI) { m.OpenPod(u, key) }).
			Named(ggui.Map(it, P.Name)).
			Gutter(flatGutter).
			Selected(ggui.Map(open, func(k string) bool { return k == key })).
			Actions(ggui.View(ggui.Map(it, func(p P) P { return p }).WithEqual(P.Equal), func(p P) ggui.Widget {
				return widget.Row(
					tip(iconButton(lucide.ScrollText, tr("Logs of %s", p.Name()), func(u ggui.UI) { m.ShowPodLogs(u, p) }), tr("Logs")),
					podMenu(m, p),
				).Gap(2)
			}))
	}).Stretch()
	return widget.Column(listHeadWidgets(flatGutter, lc, nil, heads...), widget.Box(list).Pad(2, 0, 0, 0)).Stretch()
}

// podsScope says what narrows the Pods view besides its filter: the
// workload or the node whose pods alone show, each with a way back to all.
func podsScope(m *Model) ggui.Widget {
	chip := func(label string, clear func(ggui.UI)) ggui.Widget {
		return tip(ui.Button(label, clear).Outline().Size(ui.ButtonExtraSmall).
			Leading(glyph(lucide.X, 12)).Name(tr("Show all pods")), tr("Show all pods"))
	}
	owner := ggui.View(m.PodOwner, func(ref WorkloadRef) ggui.Widget {
		if ref == (WorkloadRef{}) {
			return ggui.Empty()
		}
		return chip(ref.Kind+" "+ref.Name, func(u ggui.UI) { u.Set(m.PodOwner, WorkloadRef{}) })
	})
	node := ggui.View(m.PodNode, func(name string) ggui.Widget {
		if name == "" {
			return ggui.Empty()
		}
		return chip(tr("Node")+" "+name, func(u ggui.UI) { u.Set(m.PodNode, "") })
	})
	return widget.Row(owner, node).Gap(6).Align(widget.AlignCenter)
}
