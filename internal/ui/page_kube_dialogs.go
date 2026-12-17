package ui

import (
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/recipes"
)

// yamlViewDialog displays a Kubernetes resource's clean YAML manifest.
func yamlViewDialog(m *Model) ggui.Widget {
	type viewState struct {
		loading bool
		text    string
		err     string
	}
	st := ggui.Derived(func(r ggui.Read) viewState {
		return viewState{
			loading: r.Get(m.YAMLViewLoading),
			text:    r.Get(m.YAMLViewText),
			err:     r.Get(m.YAMLViewErr),
		}
	})
	body := ggui.View(st, func(s viewState) ggui.Widget {
		switch {
		case s.loading:
			return widget.Box(widget.Row(ui.Spinner().Size(14), ui.Caption(tr("Loading YAML…"))).Gap(8).Align(widget.AlignCenter)).Pad(24, 0)
		case s.err != "":
			return ui.Alert(tr("Could not load YAML"), s.err).Destructive().Icon(icons.Alert)
		}
		return widget.Box(widget.Scroll(
			widget.Box(yamlText(s.text)).Pad(10, 12),
		)).Height(420).Radius(8).Fill(uitheme.Muted).Outline(1, colorBorder)
	})
	return presented(m.YAMLViewOpen, ui.Dialog("", widget.Column(
		ui.HeadingOf(m.YAMLViewTitle).Size(16),
		body,
	).Gap(12).Stretch()).Width(680).Name(tr("Resource YAML")).Footer(
		ui.Button(tr("Copy YAML"), func(u ggui.UI) {
			if txt := u.Peek(m.YAMLViewText); txt != "" {
				m.Copy(u, txt, "YAML")
			}
		}).Outline().Leading(glyph(lucide.Copy, 14)).BindDisabled(ggui.Map(m.YAMLViewText, func(s string) bool { return s == "" })),
		ui.Button(tr("Close"), func(u ggui.UI) { u.Set(m.YAMLViewOpen, false) }),
	))
}

// applyYAMLDialog applies one or more Kubernetes YAML documents via Server-Side Apply.
func applyYAMLDialog(m *Model) ggui.Widget {
	pathSink := ggui.Bind(func(ggui.Read) string { return "" }, func(u ggui.UI, p string) { m.LoadApplyYAMLFile(u, p) })
	errBox := ggui.View(m.ApplyYAMLErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not apply YAML"), err).Destructive().Icon(icons.Alert)
	})
	disabled := ggui.Combine(m.ApplyYAMLText, m.ApplyYAMLBusy, func(text string, busy bool) bool {
		return busy || strings.TrimSpace(text) == ""
	})
	// An object's namespace is one of the cluster's, as its views list them.
	namespaces := func() []string {
		return kubeNamespaces(snapshot(m.Pods).Items, snapshot(m.Workloads).Items, snapshot(m.Services).Items, true)
	}
	return presented(m.ApplyYAMLOpen, ui.Dialog("", widget.Column(
		widget.Row(
			widget.Expanded(widget.Column(
				ui.Heading(tr("Apply YAML")).Size(16),
				ui.Caption(tr("Paste one or more Kubernetes manifests (separated by ---), or load a YAML file.")).Size(12.5),
			).Gap(3).Stretch()),
			ui.Button(tr("Choose file…"), func(u ggui.UI) { browseFile(u, m, pathSink, nil) }).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.FolderOpen, 14)),
		).Gap(12).Align(widget.AlignCenter),
		yamlEditor(m.ApplyYAMLText, 18,
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: example\n  namespace: default\ndata:\n  key: value",
			tr("YAML manifest"), kubeYAMLChoices(namespaces), nil),
		errBox,
	).Gap(12).Stretch()).Width(660).Name(tr("Apply YAML")).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.ApplyYAMLOpen, false) }).Outline(),
		ui.Button(tr("Apply"), m.SubmitApplyYAML).BindDisabled(disabled),
	))
}

// kubeNamespacePicker renders a compact namespace dropdown for Kubernetes views.
func kubeNamespacePicker(m *Model) ggui.Widget {
	opts := ggui.Derived(func(r ggui.Read) []string {
		all := kubeNamespaces(
			r.Get(m.Pods).Items,
			r.Get(m.Workloads).Items,
			r.Get(m.Services).Items,
			r.Get(m.SystemPods),
		)
		return append([]string{""}, all...)
	}).WithEqual(slicesEqualStr)
	return ggui.View(opts, func(list []string) ggui.Widget {
		if len(list) <= 1 {
			return ggui.Empty()
		}
		return ui.Select(m.KubeNamespace).Options(list).Format(func(ns string) string {
			if ns == "" {
				return tr("All namespaces")
			}
			return ns
		}).Small().MinWidth(148).Name(tr("Namespace"))
	})
}

func slicesEqualStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// kubeClusterPicker renders a cluster switcher dropdown when more than one
// Kubernetes cluster exists.
func kubeClusterPicker(m *Model) ggui.Widget {
	clusters := ggui.Map(m.Specs, recipes.Clusters).WithEqual(slicesEqualStr)
	return ggui.View(clusters, func(list []string) ggui.Widget {
		if len(list) <= 1 {
			return ggui.Empty()
		}
		sel := ggui.Bind(func(r ggui.Read) string {
			cur := r.Get(m.ActiveCluster)
			if cur == "" {
				return list[0]
			}
			return cur
		}, m.SelectCluster)
		return ui.Select(sel).Options(list).Small().MinWidth(132).Name(tr("Cluster"))
	})
}

// k3sVersionPicker renders a reactive dropdown of rancher/k3s image tags fetched
// from Docker Hub (merged with locally cached rancher/k3s images), plus a
// refresh button/spinner.
func k3sVersionPicker(m *Model, sel ggui.Binding[string], minWidth float64) ggui.Widget {
	type pickerState struct {
		versions []recipes.K3sVersion
		loading  bool
		err      string
		// old: the rungvx in use is too old to run the release picked.
		old bool
	}
	// One fact of the engine, so that the picker is not built again each
	// time the engine is looked at.
	oldRungvx := ggui.Map(m.Engine, func(e Engine) bool { return recipes.OldRungvxForK3s(e.Version.Version) })
	state := ggui.Derived(func(r ggui.Read) pickerState {
		cur := r.Get(sel)
		var local []string
		for _, img := range r.Get(m.Images).Items {
			repo := strings.TrimPrefix(img.Repository, "docker.io/")
			if repo == recipes.K3sImageRepo && img.Tag != "" && img.Tag != "<none>" {
				local = append(local, recipes.K3sImageRepo+":"+img.Tag)
			}
		}
		return pickerState{
			versions: recipes.MergeK3sVersions(r.Get(m.K3sVersions), local, cur),
			loading:  r.Get(m.K3sVersionsLoading),
			err:      r.Get(m.K3sVersionsErr),
			old:      r.Get(oldRungvx) && recipes.K3sNeedsRungvx(cur),
		}
	}).WithEqual(nil)

	return ggui.View(state, func(st pickerState) ggui.Widget {
		opts := make([]string, 0, len(st.versions))
		labels := make(map[string]string, len(st.versions))
		for _, v := range st.versions {
			opts = append(opts, v.Image)
			labels[v.Image] = v.Label
		}
		dropdown := ui.Select(sel).Options(opts).Format(func(img string) string {
			if lbl, ok := labels[img]; ok {
				return lbl
			}
			return recipes.K3sTagOf(img)
		}).Name(tr("Kubernetes version"))
		if minWidth > 0 {
			dropdown = dropdown.MinWidth(minWidth)
		}
		var trailing ggui.Widget
		if st.loading {
			trailing = widget.Box(ui.Spinner().Size(14)).Pad(0, 6)
		} else {
			tipText := tr("Refresh Kubernetes versions")
			if st.err != "" {
				tipText = tipText + " — " + st.err
			}
			trailing = tip(iconButton(lucide.RefreshCw, tr("Refresh Kubernetes versions"), func(u ggui.UI) { m.LoadK3sVersions(u, true) }), tipText)
		}
		row := widget.Row(dropdown, trailing).Gap(6).Align(widget.AlignCenter)
		if !st.old {
			return row
		}
		return widget.Column(row,
			ui.Caption(tr("This release needs rungvx v0.31 or later: on the one in use its pods do not start. Update rungvx in Settings first.")).Size(11.5).Color(colorAmber),
		).Gap(4)
	})
}

// clusterVersionDialog changes the Kubernetes version of the cluster the
// page shows: the version to go to, what going there does to the cluster,
// and whether it starts clean.
func clusterVersionDialog(m *Model) ggui.Widget {
	plan := ggui.Derived(m.clusterVersionPlan)
	sel := ggui.Bind(get(m.ClusterVersionImage), m.PickClusterVersion)
	head := ggui.View(plan, func(p ClusterVersionPlan) ggui.Widget {
		runs := tr("Cluster %s is on %s.", p.Cluster, recipes.K3sTagOf(p.From))
		if p.Running {
			runs = tr("Cluster %s runs %s.", p.Cluster, recipes.K3sTagOf(p.From))
		}
		return widget.Column(
			ui.Heading(tr("Change Kubernetes version")).Size(16),
			ui.Caption(runs).Size(12.5),
		).Gap(3).Stretch()
	})
	// What the change does, and for a step Kubernetes does not take the
	// step it does.
	note := ggui.View(ggui.Combine(plan, m.K3sVersions, func(p ClusterVersionPlan, vs []recipes.K3sVersion) struct {
		p    ClusterVersionPlan
		next string
	} {
		return struct {
			p    ClusterVersionPlan
			next string
		}{p, nextMinorImage(vs, p.From, recipes.OldRungvxForK3s(snapshot(m.Engine).Version.Version))}
	}).WithEqual(nil), func(s struct {
		p    ClusterVersionPlan
		next string
	}) ggui.Widget {
		to := recipes.K3sTagOf(s.p.To)
		switch s.p.Change {
		case recipes.K3sSame:
			return ui.Alert(tr("The cluster is on this version"), tr("Pick another one, or start the cluster clean on this one.")).Icon(icons.Info)
		case recipes.K3sPatch, recipes.K3sMinor:
			return ui.Alert(tr("Upgrades in place"),
				tr("The nodes restart on %s, and what is in the cluster stays: its workloads, its volumes and its settings.", to)).Icon(icons.Info)
		case recipes.K3sSkip:
			a := ui.Alert(tr("This skips a minor version"),
				tr("Kubernetes upgrades one minor version at a time: %s to %s is more than that. It often works for a development cluster, but is not supported: take the next minor version first, or start clean.",
					recipes.K3sMinorOf(s.p.From), recipes.K3sMinorOf(s.p.To))).Icon(icons.Alert)
			if next := s.next; next != "" {
				a = a.Action(ui.Button(tr("Use %s", recipes.K3sTagOf(next)), func(u ggui.UI) { m.PickClusterVersion(u, next) }).Outline().Size(ui.ButtonExtraSmall))
			}
			return a
		case recipes.K3sDowngrade:
			return ui.Alert(tr("This is an older version"),
				tr("Kubernetes does not read the data of a newer version: the cluster may not come up on %s with what it keeps. Start it clean.", to)).Destructive().Icon(icons.Alert)
		}
		return ui.Alert(tr("Not a release this app knows"), tr("Nothing is known of how %s stands to the version the cluster is on.", to)).Icon(icons.Info)
	})
	clean := widget.Row(
		ui.Switch(m.ClusterVersionReset, "").Name(tr("Start clean")),
		widget.Expanded(widget.Column(
			widget.Text(tr("Start clean")).Size(13),
			ui.Caption(tr("Deletes what the cluster keeps, its workloads and volumes, as Reset does. Its nodes, ports and settings stay.")).Size(12),
		).Gap(2).Stretch()),
	).Gap(12).Align(widget.AlignCenter)
	apply := ggui.View(ggui.Combine(plan, m.ClusterVersionReset, func(p ClusterVersionPlan, reset bool) [3]bool {
		return [3]bool{p.Change == recipes.K3sSame && !reset, reset, p.Running}
	}), func(s [3]bool) ggui.Widget {
		label := tr("Change version")
		switch {
		case s[1]:
			label = tr("Change and start clean")
		case s[2]:
			label = tr("Change and restart")
		}
		b := ui.Button(label, m.SubmitClusterVersion).Disabled(s[0])
		if s[1] {
			b = b.Destructive()
		}
		return b
	})
	return presented(m.ClusterVersionOpen, ui.Dialog("", widget.Column(
		head,
		ui.Field(tr("Kubernetes version"), k3sVersionPicker(m, sel, 260)),
		note,
		clean,
	).Gap(14).Stretch()).Width(520).Name(tr("Change Kubernetes version")).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.ClusterVersionOpen, false) }).Outline(),
		apply,
	))
}

// newClusterDialog creates a new k3s cluster (optionally populated from a Kind YAML file).
func newClusterDialog(m *Model) ggui.Widget {
	kindPath := ggui.Bind(func(ggui.Read) string { return "" }, func(u ggui.UI, p string) { m.ImportKindYAMLFile(u, p) })
	warnings := ggui.View(m.NewClusterWarnings, func(ws []string) ggui.Widget {
		if len(ws) == 0 {
			return ggui.Empty()
		}
		return ui.Alert(tr("Kind import notes"), strings.Join(ws, "\n")).Icon(icons.Info)
	})
	errBox := ggui.View(m.NewClusterErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not create cluster"), err).Destructive().Icon(icons.Alert)
	})
	disabled := ggui.Map(m.NewClusterName, func(s string) bool { return recipes.SanitizeClusterName(s) == "" })
	// What a new cluster is reached at, said before it is made: its
	// kubectl context, and that it starts beside the others.
	reach := ui.CaptionOf(ggui.Map(m.NewClusterName, func(s string) string {
		name := recipes.SanitizeClusterName(s)
		if name == "" {
			return tr("Lowercase letters, digits and dashes.")
		}
		return tr("kubectl reaches it as the context %s. It starts beside the clusters there are, on ports of its own.", recipes.ClusterContextName(name))
	})).Size(12)
	// More ports and folders are for the few clusters that need them, and
	// show once asked for, or when a kind.yaml brought some.
	more := ggui.State(false)
	extra := ggui.View(ggui.Derived(func(r ggui.Read) bool {
		return r.Get(more) || strings.TrimSpace(r.Get(m.NewClusterPorts)) != "" || strings.TrimSpace(r.Get(m.NewClusterMounts)) != ""
	}), func(open bool) ggui.Widget {
		if !open {
			return widget.Row(ui.Button(tr("More ports and folders…"), func(u ggui.UI) { u.Set(more, true) }).Ghost().Size(ui.ButtonSmall).Leading(glyph(lucide.ChevronRight, 14)))
		}
		return widget.Column(
			ui.Field(tr("Extra port mappings"), ui.TextField(m.NewClusterPorts).Multiline().Lines(2).
				Placeholder("127.0.0.1:8081:80\n127.0.0.1:8444:443").Name(tr("Extra port mappings"))),
			ui.Field(tr("Extra bind mounts"), ui.TextField(m.NewClusterMounts).Multiline().Lines(2).
				Placeholder("/path/on/host:/workspace:ro").Name(tr("Extra bind mounts"))),
		).Gap(12).Stretch()
	})
	return presented(m.NewClusterOpen, ui.Dialog("", widget.Column(
		widget.Row(
			widget.Expanded(widget.Column(
				ui.Heading(tr("New Kubernetes cluster")).Size(16),
				ui.Caption(tr("Runs an isolated k3s cluster with its own API port, volume and kubeconfig context.")).Size(12.5),
			).Gap(3).Stretch()),
			ui.Button(tr("Import kind.yaml…"), func(u ggui.UI) { browseFile(u, m, kindPath, nil) }).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.FolderOpen, 14)),
		).Gap(12).Align(widget.AlignCenter),
		widget.Column(
			ui.Field(tr("Cluster name"), ui.TextField(m.NewClusterName).Placeholder("staging").Name(tr("Cluster name"))),
			reach,
		).Gap(5).Stretch(),
		ui.Field(tr("Kubernetes version"), k3sVersionPicker(m, m.NewClusterImage, 260)),
		widget.Row(
			ui.Switch(m.NewClusterServiceLB, tr("Service load balancer")).Small(),
			ui.Switch(m.NewClusterTraefik, tr("Traefik ingress")).Small(),
		).Gap(20).Align(widget.AlignCenter),
		extra,
		warnings,
		errBox,
	).Gap(12).Stretch()).Width(560).Name(tr("New Kubernetes cluster")).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.NewClusterOpen, false) }).Outline(),
		ui.Button(tr("Create cluster"), m.SubmitNewCluster).BindDisabled(disabled),
	))
}
