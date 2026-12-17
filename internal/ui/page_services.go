package ui

import (
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// servicesView is the Services view of the cluster: the services of the
// cluster, filtered via the toolbar query and System services switch, with
// the NodePorts that reach this computer and a way to forward a port to any.
func servicesView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func(r ggui.Read) viewState {
		l := r.Get(m.Services)
		switch {
		case !l.Loaded:
			return viewState{stage: 0}
		case l.Err != "":
			return viewState{stage: 1, err: l.Err}
		}
		return viewState{stage: 2}
	})
	return ggui.View(state, func(s viewState) ggui.Widget {
		switch s.stage {
		case 0:
			return widget.Row(ui.Spinner(), ui.Caption(tr("Asking the API server…"))).Gap(8)
		case 1:
			return ui.Alert(tr("Could not list the services"), s.err).Destructive().Icon(icons.Alert)
		}
		return servicesSection(m)
	})
}

func servicesSection(m *Model) ggui.Widget {
	st := ggui.Derived(func(r ggui.Read) kubeEmptyState {
		all := r.Get(m.Services).Items
		ns, q := r.Get(m.KubeNamespace), r.Get(m.ServiceQuery)
		mine := userServices(all, r.Get(m.SystemPods))
		return kubeEmptyState{
			visible:  len(filterServices(namespaceServices(mine, ns), q)),
			hidden:   len(all) - len(mine),
			filtered: strings.TrimSpace(q) != "" || ns != "",
		}
	})
	note := kubeEmpty(m, st, func(u ggui.UI) {
		u.Set(m.ServiceQuery, "")
		u.Set(m.KubeNamespace, "")
	}, func() kubeEmptyWords {
		return kubeEmptyWords{
			icon:    lucide.Waypoints,
			title:   tr("No services yet"),
			text:    tr("Give a workload a Service, and it shows here with the ports that reach this computer."),
			action:  applyYAMLAction(m),
			noMatch: tr("No services match the current filter."),
			hidden: func(n int) string {
				return trn(n, "%d system service hidden by the switch above.", "%d system services hidden by the switch above.")
			},
		}
	})
	return widget.Column(servicesTable(m), note).Stretch()
}

// clusterSpecOf follows the spec of the cluster's sandbox.
func clusterSpecOf(m *Model) ggui.Readable[sandbox.Spec] {
	return ggui.Derived(func(rd ggui.Read) sandbox.Spec {
		rd.Get(m.ActiveCluster)
		r, _ := m.activeClusterRow(rd, rd.Get(m.Rows))
		return r.Spec
	}).WithEqual(sandbox.Spec.Equal)
}

func servicesTable(m *Model) ggui.Widget {
	visible := ggui.Derived(func(r ggui.Read) []kubeapi.Service {
		items := userServices(r.Get(m.Services).Items, r.Get(m.SystemPods))
		items = namespaceServices(items, r.Get(m.KubeNamespace))
		items = filterServices(items, r.Get(m.ServiceQuery))
		return sortServicesBy(items, r.Get(m.ServiceSort))
	}).WithEqual(nil)
	spec := clusterSpecOf(m)
	type S = kubeapi.Service
	cols := []flatCol[S]{
		{title: tr("Name"), sortKey: ServiceSortName, col: listCol{flex: 1.2}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, S.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), sortKey: ServiceSortNamespace, col: listCol{width: 104}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Map(r, S.Namespace))
		}},
		{title: tr("Type"), sortKey: ServiceSortType, col: listCol{width: 96}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(s S) string { return s.Spec.Type })).Size(13).NoWrap().Ellipsis()
		}},
		{title: tr("Cluster IP"), sortKey: ServiceSortClusterIP, col: listCol{width: 104}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(s S) string {
				if ip := s.Spec.ClusterIP; ip != "" && ip != "None" {
					return ip
				}
				return tr("headless")
			}), func(ip string) ggui.Widget { return ui.Mono(ip).Size(12).Color(colorGray).NoWrap().Ellipsis() })
		}},
		{title: tr("Ports"), col: listCol{flex: 1}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(s S) string {
				var parts []string
				for _, p := range s.Spec.Ports {
					parts = append(parts, portText(p))
				}
				return strings.Join(parts, ", ")
			}), func(s string) ggui.Widget {
				if s == "" {
					return dimText("—").Size(13)
				}
				return ui.OverflowTooltip(ui.Mono(s).Size(12).Color(colorGray).NoWrap().Ellipsis())
			})
		}},
		{title: tr("On this computer"), col: listCol{width: 196}, cell: func(r ggui.Readable[S]) ggui.Widget {
			type reachInfo struct {
				ports []NodePortReach
				proxy string
			}
			info := ggui.Derived(func(rd ggui.Read) reachInfo {
				svc := rd.Get(r)
				lp := rd.Get(m.LocalProxy)
				proxyURL := ""
				if lp.Running {
					key := svc.Namespace() + "/" + svc.Name()
					for _, rt := range lp.Routes {
						if rt.Kind == "k8s" && rt.Name == key {
							proxyURL = localproxy.FormatURL("https", rt.Host, lp.HTTPSPort)
							break
						}
					}
				}
				return reachInfo{ports: nodePortReach(svc, rd.Get(spec)), proxy: proxyURL}
			}).WithEqual(nil)
			return ggui.View(info, func(ri reachInfo) ggui.Widget {
				if len(ri.ports) > 0 {
					return nodePortCell(m, ri.ports)
				}
				if ri.proxy != "" {
					label := widget.Row(
						ui.Mono(strings.TrimPrefix(ri.proxy, "https://")).Size(12).Color(colorLink).NoWrap().Ellipsis(),
						glyph(lucide.ExternalLink, 12).Color(colorLink),
					).Gap(4).Align(widget.AlignCenter)
					return tip(ui.ButtonWith(label, func(u ggui.UI) { m.Open(u, ri.proxy) }).Ghost().Size(ui.ButtonExtraSmall).Pad(2, 4).
						Name(tr("Open %s", ri.proxy)), tr("Open %s", ri.proxy))
				}
				return dimText("—").Size(13)
			})
		}},
		{title: tr("Selector"), col: listCol{flex: 1}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Map(r, func(s S) string {
				if sel := s.SelectorText(); sel != "" {
					return sel
				}
				return "—"
			}))
		}},
		{title: tr("Age"), sortKey: ServiceSortAge, col: listCol{width: 92}, cell: func(r ggui.Readable[S]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(s S, now time.Time) string {
				if s.Metadata.Created.IsZero() {
					return "—"
				}
				return since(s.Metadata.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[S]) ggui.Widget {
		return ggui.View(r, func(s S) ggui.Widget {
			why := forwardable(s)
			forward := iconButton(lucide.ArrowLeftRight, tr("Forward a port to %s", s.Name()), func(u ggui.UI) { m.AskForwardService(u, s) }).Disabled(why != "")
			if why == "" {
				why = tr("Forward a port…")
			}
			return widget.Row(tip(forward, why), serviceMenu(m, s, snapshot(spec))).Gap(2)
		})
	}
	return sortableFlatTable(visible, S.Key, S.Name, cols, m.ServiceSort, m.ToggleServiceSort, actions, nil)
}

// nodePortCell tells of the ports a service takes on the node: the first,
// as a link that opens it when this computer reaches it, or why it does
// not, and how many more there are.
func nodePortCell(m *Model, list []NodePortReach) ggui.Widget {
	if len(list) == 0 {
		return dimText("—").Size(13)
	}
	r := list[0]
	var first ggui.Widget
	if r.Address != "" {
		url := r.URL()
		label := widget.Row(
			ui.Mono(r.Address).Size(12).Color(colorLink).NoWrap(),
			glyph(lucide.ExternalLink, 12).Color(colorLink),
		).Gap(4).Align(widget.AlignCenter)
		first = tip(ui.ButtonWith(label, func(u ggui.UI) { m.Open(u, url) }).Ghost().Size(ui.ButtonExtraSmall).Pad(2, 4).
			Name(tr("Open %s", url)), tr("Open %s", url))
	} else {
		first = tip(widget.Row(
			glyph(lucide.TriangleExclamationPoint, 13).Color(colorAmber),
			ui.Caption(tr("%d · not reachable", r.Port)).Size(12).NoWrap().Ellipsis(),
		).Gap(6).Align(widget.AlignCenter), r.Why)
	}
	if len(list) == 1 {
		return first
	}
	return widget.Row(first, ui.Caption("+"+itoa(len(list)-1)).Size(12)).Gap(6).Align(widget.AlignCenter)
}

// serviceMenu is what can be done with a service.
func serviceMenu(m *Model, s kubeapi.Service, spec sandbox.Spec) ggui.Widget {
	link := snapshot(m.KubeLink.View)
	items := []ui.MenuEntry{
		ui.MenuItem(tr("Forward a port…"), func(u ggui.UI) { m.AskForwardService(u, s) }).Disabled(forwardable(s) != ""),
		ui.MenuItem(tr("View YAML"), func(u ggui.UI) { m.OpenResourceYAML(u, "Service", s.Namespace(), s.Name()) }),
	}
	for _, r := range nodePortReach(s, spec) {
		if r.Address == "" {
			continue
		}
		url, addr := r.URL(), r.Address
		items = append(items,
			ui.MenuItem(tr("Open %s", url), func(u ggui.UI) { m.Open(u, url) }),
			ui.MenuItem(tr("Copy address %s", addr), func(u ggui.UI) { m.Copy(u, addr, addr) }),
		)
	}
	items = append(items,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Copy name"), func(u ggui.UI) { m.Copy(u, s.Name(), s.Name()) }),
		ui.MenuItem(tr("Copy kubectl describe command"), func(u ggui.UI) {
			m.Copy(u, kubectlCommand(link, "describe", "service", "-n", s.Namespace(), s.Name()), "kubectl describe")
		}),
	)
	if len(s.Spec.Ports) > 0 && forwardable(s) == "" {
		p := s.Spec.Ports[0].Port
		f := PortForward{Target: kubeapi.Target{Namespace: s.Namespace(), Service: s.Name(), Port: p}, Local: defaultLocal(p)}
		items = append(items, ui.MenuItem(tr("Copy kubectl port-forward command"), func(u ggui.UI) { m.Copy(u, kubectlForward(link, f), "kubectl port-forward") }))
	}
	return moreMenu(tr("More actions for %s", s.Name()), items...)
}
