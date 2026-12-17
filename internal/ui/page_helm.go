package ui

import (
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

// helmView lists installed Helm releases (k3s HelmChart CRDs + Helm v3 secrets)
// with Artifact Hub browsing and one-click install/upgrade/uninstall.
func helmView(m *Model) ggui.Widget {
	type viewState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func(r ggui.Read) viewState {
		l := r.Get(m.HelmReleases)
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
			return ui.Alert(tr("Could not list Helm releases"), s.err).Destructive().Icon(icons.Alert)
		}
		return helmSection(m)
	})
}

func helmSection(m *Model) ggui.Widget {
	visible := ggui.Derived(func(rd ggui.Read) []kubeapi.HelmRelease {
		sys := rd.Get(m.SystemPods)
		ns := rd.Get(m.KubeNamespace)
		q := strings.ToLower(strings.TrimSpace(rd.Get(m.HelmQuery)))
		var out []kubeapi.HelmRelease
		for _, r := range rd.Get(m.HelmReleases).Items {
			if !sys && systemNamespace(r.Namespace) {
				continue
			}
			if ns != "" && r.Namespace != ns {
				continue
			}
			if q != "" {
				hay := r.Name + " " + r.Namespace + " " + r.Chart + " " + r.Status
				if !strings.Contains(strings.ToLower(hay), q) {
					continue
				}
			}
			out = append(out, r)
		}
		return out
	}).WithEqual(nil)

	type R = kubeapi.HelmRelease
	cols := []flatCol[R]{
		{title: tr("Release"), col: listCol{flex: 1.2}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return widget.TextOf(ggui.Map(r, func(x R) string { return x.Name })).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
		}},
		{title: tr("Namespace"), col: listCol{width: 112}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Map(r, func(x R) string { return x.Namespace }))
		}},
		{title: tr("Chart"), col: listCol{flex: 1.3}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return ggui.View(ggui.Map(r, func(x R) [2]string { return [2]string{x.Chart, x.Repo} }), func(v [2]string) ggui.Widget {
				txt := v[0]
				if txt == "" {
					return dimText("—").Size(13)
				}
				tipText := txt
				if v[1] != "" {
					tipText = v[1] + " / " + txt
				}
				return tip(ui.Mono(txt).Size(12).Color(colorGray).NoWrap().Ellipsis(), tipText)
			})
		}},
		{title: tr("Version"), col: listCol{width: 84}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Map(r, func(x R) string {
				if x.Version == "" {
					return "—"
				}
				return x.Version
			}))
		}},
		{title: tr("Status"), col: listCol{width: 132}, cell: func(r ggui.Readable[R]) ggui.Widget {
			// What its install does is read from the install job's pod: a
			// release whose install keeps failing says so, and is not
			// "installing" for ever.
			type state struct {
				rel R
				pr  helmProgress
			}
			return ggui.View(ggui.Combine(r, m.Pods, func(x R, pods Listing[kubeapi.Pod]) state {
				return state{x, helmProgressOf(x, pods.Items)}
			}).WithEqual(func(a, b state) bool {
				return a.pr == b.pr && a.rel.Status == b.rel.Status && a.rel.Revision == b.rel.Revision
			}),
				func(s state) ggui.Widget { return helmStatusLabel(s.rel, s.pr) })
		}},
		{title: tr("Rev"), col: listCol{width: 56}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Map(r, func(x R) string {
				if x.Revision <= 0 {
					return "—"
				}
				return itoa(x.Revision)
			}))
		}},
		{title: tr("Age"), col: listCol{width: 86}, cell: func(r ggui.Readable[R]) ggui.Widget {
			return quietText(ggui.Combine(r, m.Now, func(x R, now time.Time) string {
				if x.Created.IsZero() {
					return "—"
				}
				return since(x.Created, now)
			}))
		}},
	}
	actions := func(r ggui.Readable[R]) ggui.Widget {
		return ggui.View(r, func(rel R) ggui.Widget {
			var acts []ggui.Widget
			var items []ui.MenuEntry
			if rel.JobName != "" && (rel.Status == "installing" || rel.Status == "failed") {
				acts = append(acts, tip(iconButton(lucide.ScrollText, tr("What the install of %s does", rel.Name), func(u ggui.UI) {
					m.OpenHelmRelease(u, rel)
					u.Set(m.HelmTab, HelmTabInstall)
				}), tr("What the install does")))
			} else if rel.ManagedByK3s {
				acts = append(acts, tip(iconButton(lucide.SlidersHorizontal, tr("Configure %s", rel.Name), func(u ggui.UI) { m.OpenHelmUpgrade(u, rel) }), tr("Configure / Upgrade")))
			}
			items = append(items, ui.MenuItem(tr("Details"), func(u ggui.UI) { m.OpenHelmRelease(u, rel) }))
			if rel.ManagedByK3s {
				items = append(items,
					ui.MenuItem(tr("Configure / Upgrade…"), func(u ggui.UI) { m.OpenHelmUpgrade(u, rel) }),
					ui.MenuItem(tr("View YAML"), func(u ggui.UI) { m.OpenResourceYAML(u, "HelmChart", rel.ChartNamespace, rel.Name) }),
				)
			}
			if rel.JobName != "" {
				items = append(items, ui.MenuItem(tr("View install job pods"), func(u ggui.UI) { m.ShowHelmInstallPods(u, rel) }))
			}
			items = append(items, ui.MenuItem(tr("Copy name"), func(u ggui.UI) { m.Copy(u, rel.Name, rel.Name) }))
			if rel.ManagedByK3s {
				items = append(items,
					ui.MenuSeparator(),
					ui.MenuItem(tr("Uninstall…"), func(u ggui.UI) { m.AskUninstallHelm(u, rel) }).Destructive(),
				)
			}
			acts = append(acts, moreMenu(tr("More actions for %s", rel.Name), items...))
			return widget.Row(acts...).Gap(2)
		})
	}

	st := ggui.Derived(func(rd ggui.Read) kubeEmptyState {
		hidden := 0
		if !rd.Get(m.SystemPods) {
			for _, r := range rd.Get(m.HelmReleases).Items {
				if systemNamespace(r.Namespace) {
					hidden++
				}
			}
		}
		return kubeEmptyState{
			visible:  len(rd.Get(visible)),
			hidden:   hidden,
			filtered: strings.TrimSpace(rd.Get(m.HelmQuery)) != "" || rd.Get(m.KubeNamespace) != "",
		}
	})
	note := kubeEmpty(m, st, func(u ggui.UI) {
		u.Set(m.HelmQuery, "")
		u.Set(m.KubeNamespace, "")
	}, func() kubeEmptyWords {
		return kubeEmptyWords{
			icon:    lucide.Package,
			title:   tr("No Helm releases yet"),
			text:    tr("Search Artifact Hub to install Helm charts directly through k3s's built-in helm-controller."),
			action:  ui.Button(tr("Browse Artifact Hub…"), m.OpenHelmInstall).Outline().Size(ui.ButtonSmall).Leading(glyph(lucide.Search, 14)),
			noMatch: tr("No Helm releases match the current filter."),
			hidden: func(n int) string {
				return trn(n, "%d system release hidden by the switch above.", "%d system releases hidden by the switch above.")
			},
		}
	})

	return widget.Column(
		// A release opens its details: changing it is a step from there.
		flatTable(visible, R.Key, func(x R) string { return x.Name }, cols, actions, m.OpenHelmRelease),
		note,
	).Stretch()
}

// helmInstallDialog is the two dialogs a HelmChart resource is made and
// changed in. Installing takes two steps: finding a chart on Artifact Hub,
// then what it is installed as and with which values. Changing a release
// there is has the second alone.
func helmInstallDialog(m *Model) ggui.Widget {
	closeIt := func(u ggui.UI) { u.Set(m.HelmInstallOpen, false) }
	// One state opens either, by whether a release is being changed.
	openAs := func(editing bool) ggui.Binding[bool] {
		return ggui.Bind(func(r ggui.Read) bool { return r.Get(m.HelmInstallOpen) && r.Get(m.HelmEditingExisting) == editing },
			func(u ggui.UI, on bool) {
				if !on && u.Peek(m.HelmEditingExisting) == editing {
					closeIt(u)
				}
			})
	}
	disabled := ggui.Derived(func(r ggui.Read) bool {
		return r.Get(m.HelmInstallBusy) ||
			strings.TrimSpace(r.Get(m.HelmReleaseName)) == "" ||
			strings.TrimSpace(r.Get(m.HelmChartName)) == ""
	})
	nothingPicked := ggui.Map(m.HelmChartName, func(name string) bool { return strings.TrimSpace(name) == "" })
	head := func(title string, under ...ggui.Widget) ggui.Widget {
		cells := []ggui.Widget{
			ui.Heading(title).Size(16),
			ui.Caption(tr("Installs via k3s's built-in helm-controller (supports HTTPS repositories and oci:// charts).")).Size(12.5),
		}
		return widget.Column(append(cells, under...)...).Gap(2).Stretch()
	}
	steps := func(at int) ggui.Widget {
		return widget.Box(wizardSteps(at, tr("Choose a chart"), tr("Settings and install"))).Pad(8, 0, 0, 0)
	}
	install := presented(openAs(false), ui.Dialog("", ggui.View(m.HelmInstallStep, func(step int) ggui.Widget {
		if step == HelmStepChart {
			return widget.Column(head(tr("Install Helm chart"), steps(0)), helmChartSearch(m)).Gap(14).Stretch()
		}
		return widget.Column(head(tr("Install Helm chart"), steps(1)), helmReleaseForm(m, false)).Gap(14).Stretch()
	})).Width(760).Name(tr("Install Helm chart")).Footer(ggui.View(m.HelmInstallStep, func(step int) ggui.Widget {
		if step == HelmStepChart {
			return widget.Row(
				// A chart Artifact Hub does not list is named by hand.
				ui.Button(tr("Name a chart myself"), func(u ggui.UI) {
					u.Set(m.HelmSelected, artifacthub.PackageDetail{})
					m.HelmSettingsStep(u)
				}).Ghost(),
				widget.Spacer(),
				ui.Button(tr("Cancel"), closeIt).Outline(),
				ui.Button(tr("Next"), m.HelmSettingsStep).BindDisabled(nothingPicked),
			).Gap(8).Align(widget.AlignCenter)
		}
		return widget.Row(
			ui.Button(tr("Back"), m.HelmChartStep).Ghost().Leading(glyph(lucide.ArrowLeft, 14)),
			widget.Spacer(),
			ui.Button(tr("Cancel"), closeIt).Outline(),
			ui.Button(tr("Install"), m.SubmitHelmInstall).BindDisabled(disabled),
		).Gap(8).Align(widget.AlignCenter)
	})))
	configure := presented(openAs(true), ui.Dialog("", widget.Column(
		head(tr("Configure Helm release")),
		helmReleaseForm(m, true),
	).Gap(14).Stretch()).Width(640).Name(tr("Configure Helm release")).Footer(
		ui.Button(tr("Cancel"), closeIt).Outline(),
		ui.Button(tr("Upgrade"), m.SubmitHelmInstall).BindDisabled(disabled),
	))
	return widget.Column(install, configure)
}

// wizardSteps names the steps of a dialog that has several, in a line:
// the ones that are done checked, and the one that is on told apart.
func wizardSteps(at int, labels ...string) ggui.Widget {
	var cells []ggui.Widget
	for i, label := range labels {
		if i > 0 {
			cells = append(cells, glyph(lucide.ChevronRight, 12).Color(colorDim))
		}
		var mark ggui.Widget = widget.Text(itoa(i + 1)).Size(11).Weight(ggui.WeightSemibold).Color(colorDim)
		col, weight := colorDim, ggui.WeightRegular
		switch {
		case i < at:
			mark, col = glyph(lucide.Check, 12).Color(colorGreen), colorGray
		case i == at:
			mark = widget.Text(itoa(i + 1)).Size(11).Weight(ggui.WeightSemibold).Color(colorBlue)
			col, weight = uitheme.Fg, ggui.WeightMedium
		}
		cells = append(cells, widget.Row(
			widget.Box(widget.Center(mark)).Size(18, 18).Radius(9).Fill(uitheme.Muted),
			widget.Text(label).Size(12.5).Weight(weight).Color(col).NoWrap(),
		).Gap(6).Align(widget.AlignCenter))
	}
	return widget.Row(cells...).Gap(8).Align(widget.AlignCenter)
}

// helmChartSearch finds a chart on Artifact Hub: the words to look for,
// and what answers them in a list as tall as the form beside it. Picking
// one fills the form.
func helmChartSearch(m *Model) ggui.Widget {
	verified := ggui.Bind(get(m.HelmVerifiedOnly), func(u ggui.UI, v bool) {
		u.Set(m.HelmVerifiedOnly, v)
		m.SearchArtifactHub(u)
	})
	field := widget.Row(
		widget.Expanded(ui.TextField(m.HelmSearchQuery).
			Placeholder(tr("Search Artifact Hub (e.g. redis, postgres, cert-manager)…")).
			OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { m.SearchArtifactHub(u) }) }).
			Name(tr("Search Artifact Hub"))),
		tip(ui.ButtonWith(glyph(lucide.Search, 15), m.SearchArtifactHub).Outline().Size(ui.ButtonIcon).
			Name(tr("Search")).BindDisabled(m.HelmSearching), tr("Search")),
	).Gap(6).Align(widget.AlignCenter)

	type searchState struct {
		busy     bool
		err      string
		pkgs     []artifacthub.Package
		selected string
	}
	ss := ggui.Derived(func(r ggui.Read) searchState {
		return searchState{
			busy:     r.Get(m.HelmSearching),
			err:      r.Get(m.HelmSearchErr),
			pkgs:     r.Get(m.HelmSearchResults),
			selected: r.Get(m.HelmSelected).Slug(),
		}
	}).WithEqual(nil)
	count := ui.CaptionOf(ggui.Map(ss, func(st searchState) string {
		if st.busy || st.err != "" || len(st.pkgs) == 0 {
			return ""
		}
		return trn(len(st.pkgs), "%d chart", "%d charts")
	})).Size(12)
	middle := func(w ggui.Widget) ggui.Widget { return widget.Center(widget.Box(w).Pad(16)) }
	results := ggui.View(ss, func(st searchState) ggui.Widget {
		switch {
		case st.busy:
			return middle(widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Searching Artifact Hub…"))).Gap(8).Align(widget.AlignCenter))
		case st.err != "":
			return widget.Box(ui.Alert(tr("Artifact Hub search failed"), st.err).Destructive().Icon(icons.Alert)).Pad(8)
		case len(st.pkgs) == 0:
			return middle(ui.Caption(tr("No Helm charts found.")).Size(12.5))
		}
		rows := make([]ggui.Widget, 0, len(st.pkgs))
		for _, pkg := range st.pkgs {
			rows = append(rows, helmChartRow(m, pkg, pkg.Slug() == st.selected))
		}
		return widget.Scroll(widget.Box(widget.Column(rows...).Gap(2).Stretch()).Pad(4))
	})
	return widget.Column(
		field,
		widget.Row(ui.Switch(verified, tr("Verified publishers only")).Small(), widget.Spacer(), count).Align(widget.AlignCenter),
		widget.Box(results).Height(380).Radius(8).Fill(uitheme.Muted).Outline(1, colorBorder),
	).Gap(10).Stretch()
}

// helmChartRow is one chart Artifact Hub found: its name and version, who
// publishes it, and what it says of itself in two lines.
func helmChartRow(m *Model, pkg artifacthub.Package, picked bool) ggui.Widget {
	by := []ggui.Widget{widget.Flexible(ui.Caption(pkg.Publisher()).Size(12).NoWrap().Ellipsis())}
	if pkg.Verified() {
		by = append(by, tip(glyph(lucide.BadgeCheck, 13).Color(colorBlue), tr("Verified")))
	}
	if pkg.Stars > 0 {
		by = append(by, widget.Row(glyph(lucide.Star, 11).Color(colorAmber), dimText(itoa(pkg.Stars)).Size(12)).Gap(3).Align(widget.AlignCenter))
	}
	lines := []ggui.Widget{
		widget.Row(
			widget.Expanded(widget.Text(pkg.Name).Size(13).Weight(ggui.WeightSemibold).NoWrap().Ellipsis()),
			ui.Mono(pkg.Version).Size(11.5).Color(colorDim).NoWrap(),
		).Gap(8).Align(widget.AlignCenter),
		widget.Row(by...).Gap(6).Align(widget.AlignCenter),
	}
	if d := strings.TrimSpace(pkg.Description); d != "" {
		lines = append(lines, widget.Box(widget.Text(d).Size(12).Color(colorGray).MaxLines(2).Ellipsis()).Pad(2, 0, 0, 0))
	}
	box := widget.Box(widget.Column(lines...).Gap(2).Stretch()).Pad(8, 10).Radius(6)
	if picked {
		box = box.Fill(uitheme.Accent).Outline(1, colorBlue)
	}
	return ui.ButtonWith(box, func(u ggui.UI) { m.PickArtifactHubPackage(u, pkg) }).Ghost().Name(pkg.Slug())
}

// helmReleaseForm is what a chart is installed as: the chart, where it is
// from and at which version, the release's name and namespace, and the
// values that override the chart's own. A release there is keeps its name.
func helmReleaseForm(m *Model, editing bool) ggui.Widget {
	// The keys the values may set are those of the chart's own values:
	// read once for each chart that is picked.
	var (
		keysOf string
		keys   *yamlNode
	)
	chartKeys := func() *yamlNode {
		d := snapshot(m.HelmSelected).DefaultValues
		if strings.TrimSpace(d) == "" {
			return nil
		}
		if keys == nil || d != keysOf {
			keys, keysOf = yamlKeyTree(d), d
		}
		return keys
	}
	type chosen struct {
		detail  artifacthub.PackageDetail
		loading bool
	}
	picked := ggui.View(ggui.Combine(m.HelmSelected, m.HelmDetailLoading, func(d artifacthub.PackageDetail, loading bool) chosen {
		return chosen{d, loading}
	}), func(v chosen) ggui.Widget {
		if v.detail.Name == "" {
			if editing {
				return ggui.Empty()
			}
			return widget.Box(widget.Row(
				glyph(lucide.Package, 14).Color(colorDim),
				widget.Expanded(ui.Caption(tr("Name a chart from any repository: its name with the repository's URL, or an oci:// address.")).Size(12.5)),
			).Gap(8).Align(widget.AlignCenter)).Pad(9, 12).Radius(8).Fill(uitheme.Muted)
		}
		var acts []ggui.Widget
		if v.loading {
			acts = append(acts, widget.Row(ui.Spinner().Size(12), ui.Caption(tr("Loading chart details…")).Size(12)).Gap(6).Align(widget.AlignCenter))
		}
		if strings.TrimSpace(v.detail.DefaultValues) != "" {
			acts = append(acts, ui.Button(tr("Load default values"), m.LoadDefaultHelmValues).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.FileText, 12)))
		}
		pageURL := v.detail.PageURL()
		acts = append(acts, ui.Button("Artifact Hub", func(u ggui.UI) { m.Open(u, pageURL) }).Ghost().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.ExternalLink, 12)))
		return widget.Box(widget.Row(
			glyph(lucide.Package, 15).Color(colorGray),
			widget.Expanded(ui.OverflowTooltip(widget.Text(v.detail.Slug()).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis())),
			widget.Row(acts...).Gap(6).Align(widget.AlignCenter),
		).Gap(8).Align(widget.AlignCenter)).Pad(6, 8, 6, 12).Radius(8).Fill(uitheme.Muted)
	})
	errBox := ggui.View(m.HelmInstallErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not install chart"), err).Destructive().Icon(icons.Alert)
	})
	// What was put in the values for the user to fill in, over them.
	added := ggui.View(m.HelmValuesNote, func(text string) ggui.Widget {
		if text == "" {
			return ggui.Empty()
		}
		return widget.Box(widget.Row(
			glyph(lucide.PenLine, 14).Color(colorBlue),
			widget.Expanded(widget.Text(text).Size(12.5)),
		).Gap(8).Align(widget.AlignStart)).Pad(9, 12).Radius(8).Fill(uitheme.Accent)
	})
	// The chart is rendered here with the values before it is installed:
	// what helm would fail with shows in place of installing.
	var hint ggui.Widget = ggui.Empty()
	if !editing {
		hint = ui.Caption(tr("Install renders the chart with these values first: what the chart still needs shows here, before anything is installed.")).Size(12)
	}
	kube := ggui.Map(m.KubeNodes, func(nodes []kubeapi.Node) string {
		if len(nodes) == 0 {
			return ""
		}
		return nodes[0].Status.NodeInfo.KubeletVersion
	})
	type checked struct {
		busy    bool
		refused string
		kube    string
	}
	check := ggui.View(ggui.Derived(func(r ggui.Read) checked {
		return checked{r.Get(m.HelmInstallBusy), r.Get(m.HelmCheckErr), r.Get(kube)}
	}), func(c checked) ggui.Widget {
		if c.busy {
			return widget.Row(ui.Spinner().Size(12), ui.Caption(tr("Rendering the chart with these values…")).Size(12)).Gap(8).Align(widget.AlignCenter)
		}
		if c.refused == "" {
			return hint
		}
		p := helmProblemOfCheck(c.refused)
		anyway := ui.Button(tr("Continue anyway"), m.SubmitHelmInstallUnchecked).Ghost().Size(ui.ButtonSmall)
		var alert ggui.Widget
		acts := []ggui.Widget{}
		switch {
		case p.OldKube:
			return widget.Column(helmOldKubeAlert(m, p, c.kube), widget.Row(widget.Spacer(), anyway)).Gap(6).Stretch()
		case p.Says != "":
			says := p.Says
			if len(says) > 320 {
				says = says[:320] + "…"
			}
			title := tr("The chart does not take these values")
			if len(p.Missing) > 0 {
				title = tr("The chart needs a value: %s", strings.Join(p.Missing, ", "))
				acts = append(acts, ui.Button(tr("Add to values"), func(u ggui.UI) { m.AddHelmValues(u, p.Missing) }).Size(ui.ButtonSmall).Leading(glyph(lucide.Plus, 14)))
			}
			alert = ui.Alert(title, says+"\n"+tr("Nothing was installed.")).Destructive().Icon(icons.Alert)
		default:
			msg := c.refused
			if len(msg) > 320 {
				msg = msg[:320] + "…"
			}
			alert = ui.Alert(tr("helm would fail with these values"), msg+"\n"+tr("Nothing was installed.")).Destructive().Icon(icons.Alert)
		}
		acts = append(acts, anyway)
		return widget.Column(alert, widget.Row(append([]ggui.Widget{widget.Spacer()}, acts...)...).Gap(8).Align(widget.AlignCenter)).Gap(6).Stretch()
	})
	lines := 10
	if !editing {
		lines = 12
	}
	return widget.Column(
		picked,
		widget.Row(
			widget.Expanded(ui.Field(tr("Release name"), ui.TextField(m.HelmReleaseName).Placeholder("redis").Name(tr("Release name")).Disabled(editing))),
			widget.Expanded(ui.Field(tr("Namespace"), ui.TextField(m.HelmTargetNS).Placeholder("default").Name(tr("Namespace")))),
		).Gap(10).Align(widget.AlignStart),
		widget.Row(
			widget.Flex(ui.Field(tr("Chart"), ui.TextField(m.HelmChartName).Placeholder("redis · oci://…").Name(tr("Chart"))), 4),
			widget.Flex(ui.Field(tr("Repository URL"), ui.TextField(m.HelmChartRepo).Placeholder("https://…").Name(tr("Repository URL"))), 4),
			widget.Box(ui.Field(tr("Version"), ui.TextField(m.HelmChartVersion).Placeholder(tr("latest")).Name(tr("Version")))).Width(104),
		).Gap(10).Align(widget.AlignStart),
		added,
		ui.Field(tr("Values (YAML)"), yamlEditor(m.HelmValues, lines,
			"# "+tr("Optional: what to override of the chart's own values")+"\nreplicaCount: 1", tr("Values (YAML)"),
			treeYAMLChoices(chartKeys), ggui.Map(m.HelmSelected, func(d artifacthub.PackageDetail) bool {
				return strings.TrimSpace(d.DefaultValues) != ""
			}))),
		check,
		errBox,
	).Gap(12).Stretch()
}
