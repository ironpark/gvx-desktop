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
)

// workloadsView is the Workloads view of the cluster: the Deployments,
// StatefulSets, DaemonSets and Jobs that make the cluster's pods, filtered
// via the toolbar query and System workloads switch.
func workloadsView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func(r ggui.Read) viewState {
		l := r.Get(m.Workloads)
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
			return ui.Alert(tr("Could not list the workloads"), s.err).Destructive().Icon(icons.Alert)
		}
		return workloadsSection(m)
	})
}

func workloadsSection(m *Model) ggui.Widget {
	st := ggui.Derived(func(r ggui.Read) kubeEmptyState {
		all := r.Get(m.Workloads).Items
		ns, q := r.Get(m.KubeNamespace), r.Get(m.WorkloadQuery)
		mine := userWorkloads(all, r.Get(m.SystemPods))
		return kubeEmptyState{
			visible:  len(filterWorkloads(namespaceWorkloads(mine, ns), q)),
			hidden:   len(all) - len(mine),
			filtered: strings.TrimSpace(q) != "" || ns != "",
		}
	})
	note := kubeEmpty(m, st, func(u ggui.UI) {
		u.Set(m.WorkloadQuery, "")
		u.Set(m.KubeNamespace, "")
	}, func() kubeEmptyWords {
		return kubeEmptyWords{
			icon:    lucide.Boxes,
			title:   tr("No workloads yet"),
			text:    tr("Apply a manifest or install a chart, and its Deployments, StatefulSets, DaemonSets and Jobs show here."),
			action:  applyYAMLAction(m),
			noMatch: tr("No workloads match the current filter."),
			hidden: func(n int) string {
				return trn(n, "%d system workload hidden by the switch above.", "%d system workloads hidden by the switch above.")
			},
		}
	})
	return widget.Column(workloadsTable(m), note).Stretch()
}

func workloadsTable(m *Model) ggui.Widget {
	visible := ggui.Derived(func(r ggui.Read) []kubeapi.Workload {
		items := userWorkloads(r.Get(m.Workloads).Items, r.Get(m.SystemPods))
		items = namespaceWorkloads(items, r.Get(m.KubeNamespace))
		items = filterWorkloads(items, r.Get(m.WorkloadQuery))
		return sortWorkloadsBy(items, r.Get(m.WorkloadSort))
	}).WithEqual(nil)
	pods := ggui.Map(m.Pods, func(l Listing[kubeapi.Pod]) []kubeapi.Pod { return l.Items }).WithEqual(nil)
	type W = kubeapi.Workload
	cols := []flatCol[W]{
		{title: tr("Kind"), sortKey: WorkloadSortKind, col: listCol{width: 132}, cell: func(r ggui.Readable[W]) ggui.Widget {
			type state struct {
				kind string
				h    kubeapi.Health
				why  string
			}
			return ggui.View(ggui.Combine(r, pods, func(w W, p []kubeapi.Pod) state {
				h, why := workloadHealth(w, p)
				return state{w.Kind, h, why}
			}), func(s state) ggui.Widget {
				return stateLabel(healthColor(s.h), s.kind, s.h == kubeapi.Changing, s.why)
			})
		}},
		{title: tr("Name"), sortKey: WorkloadSortName, col: listCol{flex: 1.4}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, W.Name)).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), sortKey: WorkloadSortNamespace, col: listCol{width: 116}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return quietText(ggui.Map(r, W.Namespace))
		}},
		{title: tr("Ready"), sortKey: WorkloadSortReady, col: listCol{width: 68}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, W.ReadyText)).Size(13).NoWrap()
		}},
		{title: tr("Up to date"), col: listCol{width: 76}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(w W) string {
				if w.Kind == kubeapi.KindJob || w.Kind == kubeapi.KindCronJob {
					return "—"
				}
				return itoa(w.UpToDate)
			})).Size(13).NoWrap()
		}},
		{title: tr("Age"), sortKey: WorkloadSortAge, col: listCol{width: 96}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(w W, now time.Time) string {
				if w.Metadata.Created.IsZero() {
					return "—"
				}
				return since(w.Metadata.Created, now)
			}))
		}},
		{title: tr("Images"), col: listCol{flex: 1}, cell: func(r ggui.Readable[W]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(w W) string { return strings.Join(w.Images, ", ") }), func(s string) ggui.Widget {
				return ui.OverflowTooltip(widget.Text(s).Size(13).Color(colorGray).NoWrap().Ellipsis())
			})
		}},
	}
	actions := func(r ggui.Readable[W]) ggui.Widget {
		return ggui.View(r, func(w W) ggui.Widget {
			if w.Triggerable() {
				return widget.Row(
					tip(iconButton(lucide.Play, tr("Run %s now", w.Name()), func(u ggui.UI) { m.TriggerCronJob(u, w) }), tr("Run now")),
					workloadMenu(m, w),
				).Gap(2)
			}
			return widget.Row(
				tip(iconButton(lucide.Hexagon, tr("Pods of %s", w.Name()), func(u ggui.UI) { m.ShowWorkloadPods(u, w) }), tr("Show pods")),
				workloadMenu(m, w),
			).Gap(2)
		})
	}
	return sortableFlatTable(visible, W.Key, W.Name, cols, m.WorkloadSort, m.ToggleWorkloadSort, actions, func(u ggui.UI, w W) { m.ShowWorkloadPods(u, w) })
}

// workloadMenu is what can be done to a workload.
func workloadMenu(m *Model, w kubeapi.Workload) ggui.Widget {
	link := snapshot(m.KubeLink.View)
	deleting := w.Metadata.Deleted != nil
	items := []ui.MenuEntry{
		ui.MenuItem(tr("Show pods"), func(u ggui.UI) { m.ShowWorkloadPods(u, w) }),
		ui.MenuItem(tr("View YAML"), func(u ggui.UI) { m.OpenResourceYAML(u, w.Kind, w.Namespace(), w.Name()) }),
	}
	if w.Triggerable() {
		items = append(items, ui.MenuItem(tr("Run now"), func(u ggui.UI) { m.TriggerCronJob(u, w) }).Disabled(deleting))
	}
	if w.Scalable() {
		items = append(items, ui.MenuItem(tr("Scale…"), func(u ggui.UI) { m.AskScale(u, w) }).Disabled(deleting))
	}
	if w.Restartable() {
		items = append(items, ui.MenuItem(tr("Restart…"), func(u ggui.UI) { m.AskRestart(u, w) }).Disabled(deleting))
	}
	items = append(items,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Copy name"), func(u ggui.UI) { m.Copy(u, w.Name(), w.Name()) }),
		ui.MenuItem(tr("Copy kubectl describe command"), func(u ggui.UI) { m.Copy(u, kubectlWorkload(link, w, "describe"), "kubectl describe") }),
	)
	if w.Triggerable() {
		items = append(items, ui.MenuItem(tr("Run now"), func(u ggui.UI) { m.TriggerCronJob(u, w) }).Disabled(deleting))
	}
	if w.Scalable() {
		cmd := kubectlWorkload(link, w, "scale", "--replicas="+itoa(w.Desired))
		items = append(items, ui.MenuItem(tr("Copy kubectl scale command"), func(u ggui.UI) { m.Copy(u, cmd, "kubectl scale") }))
	}
	if w.Restartable() {
		cmd := kubectlCommand(link, "rollout", "restart", strings.ToLower(w.Kind)+"/"+w.Name(), "-n", w.Namespace())
		items = append(items, ui.MenuItem(tr("Copy kubectl rollout restart command"), func(u ggui.UI) { m.Copy(u, cmd, "kubectl rollout restart") }))
	}
	items = append(items,
		ui.MenuSeparator(),
		ui.MenuItem(tr("Delete…"), func(u ggui.UI) { m.AskDeleteWorkload(u, w) }).Destructive().Disabled(deleting),
	)
	return moreMenu(tr("More actions for %s", w.Name()), items...)
}

// scaleDialog sets how many pods a Deployment or StatefulSet runs.
func scaleDialog(m *Model) ggui.Widget {
	title := ui.HeadingOf(ggui.Map(m.ScaleTarget, func(w kubeapi.Workload) string { return tr("Scale %s", w.Name()) })).Size(17)
	text := ui.CaptionOf(ggui.Map(m.ScaleTarget, func(w kubeapi.Workload) string {
		return tr("%s %s · wanted now: %d · ready: %d", w.Kind, w.Name(), w.Desired, w.Ready)
	}))
	scale := func(u ggui.UI) {
		w, n := u.Peek(m.ScaleTarget), int(u.Peek(m.ScaleReplicas))
		u.Set(m.ScaleOpen, false)
		if n == w.Desired {
			return
		}
		m.ScaleWorkload(w, n)
	}
	note := ggui.View(ggui.Combine(m.ScaleTarget, m.ScaleReplicas, func(w kubeapi.Workload, n float64) string {
		switch {
		case n == 0:
			return tr("At 0, all its pods stop; it stays, to be scaled up again.")
		case w.Kind == kubeapi.KindStatefulSet:
			return tr("A StatefulSet adds and removes its pods one at a time, the last first.")
		}
		return ""
	}), func(s string) ggui.Widget {
		if s == "" {
			return ggui.Empty()
		}
		return widget.Padding(ui.Caption(s).Size(12), 14, 0, 0, 0)
	})
	return presented(m.ScaleOpen, ui.Dialog("", widget.Column(
		widget.Padding(widget.Column(title, text).Gap(4), 0, 32, 0, 0),
		widget.Column(
			ui.Field(tr("Replicas"), ui.NumberInput(m.ScaleReplicas).Range(0, 100).Step(1).Precision(0).Name(tr("Replicas"))),
			note,
		).Stretch(),
	).Gap(14).Stretch()).
		Name(tr("Scale")).Width(420).
		Footer(
			ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.ScaleOpen, false) }).Outline(),
			ui.Button(tr("Scale"), scale),
		))
}
