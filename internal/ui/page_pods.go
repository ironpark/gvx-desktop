package ui

import (
	"cmp"
	"image/color"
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

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// The states of the Pods page, past the cluster's sandbox's: k3s is still
// coming up, the API server did not answer, it has yet to, or it answered.
const (
	podsWaiting = iota + 1
	podsFailed
	podsLoading
	podsAnswered
)

// podsPage, workloadsPage and servicesPage are the app's views of the k3s
// cluster, a page each: its pods, as the Containers page lists the Docker
// Engine's containers, with the details of the chosen one under them; the
// workloads that keep them; and the services that lead to them, with the
// port forwards that run above each. They tell what to do while the
// cluster is not running.

// kubeViewPage is the page of the cluster's view v, which view makes.
func kubeViewBody(m *Model, v int, view func(*Model) ggui.Widget) ggui.Widget {
	type pageState struct {
		stage int
		err   string
	}
	state := ggui.Derived(func(r ggui.Read) pageState {
		l := r.Get(m.Pods)
		switch {
		case r.Get(m.PodsAccess) != PodsOpen:
			return pageState{stage: 0}
		case r.Get(m.PodsWaiting):
			return pageState{stage: podsWaiting}
		case l.Err != "":
			return pageState{stage: podsFailed, err: l.Err}
		case !l.Loaded:
			return pageState{stage: podsLoading}
		}
		return pageState{stage: podsAnswered}
	})
	body := ggui.View(state, func(s pageState) ggui.Widget {
		switch s.stage {
		case 0:
			stage := ggui.Map(m.PodsAccess, func(a PodsAccess) int { return int(a) })
			return ggui.View(gateOf(m, recipes.Kubernetes, stage), func(g engineGate) ggui.Widget { return engineNotRunning(m, g, kubeGateFor(v)) })
		case podsWaiting:
			return ui.EmptyState(tr("The cluster is starting…"), kubeWaitingText(v)).
				Media(ui.Spinner().Size(28).Color(colorAmber)).
				Action(ui.Button(tr("Open Kubernetes"), func(u ggui.UI) { m.Go(u, PageKubernetes) }).Outline()).Outline()
		case podsFailed:
			return ui.Alert(tr("Could not reach the API server"), s.err).Destructive().Icon(icons.Alert)
		case podsLoading:
			return widget.Row(ui.Spinner(), ui.Caption(tr("Asking the API server…"))).Gap(8)
		}
		return kubeView(m, view(m))
	})
	// What the view lists, in a line under it.
	foot := widget.Box(widget.TextOf(ggui.Derived(func(r ggui.Read) string { return kubeViewSummary(r, m, v) })).Size(12.5).Color(colorDim)).Pad(14, 0, 0, 0)
	return widget.Box(widget.Column(body, foot).Stretch()).Pad(12, 0, 0, 0)
}

func kubeWaitingText(v int) string {
	switch v {
	case KubeWorkloads:
		return tr("Its workloads show here once the API server answers. k3s takes up to two minutes to come up.")
	case KubeServices:
		return tr("Its services show here once the API server answers. k3s takes up to two minutes to come up.")
	}
	return tr("Its pods show here once the API server answers. k3s takes up to two minutes to come up.")
}

// kubeViewSummary is the line under the page's title on a view: what it
// counts, once the cluster has answered.
func kubeViewSummary(r ggui.Read, m *Model, v int) string {
	answered := r.Get(m.PodsOpen) && r.Get(m.Pods).Loaded && r.Get(m.Pods).Err == ""
	switch v {
	case KubeWorkloads:
		l := r.Get(m.Workloads)
		if !answered || !l.Loaded || l.Err != "" {
			return tr("Deployments, StatefulSets, DaemonSets and Jobs make the cluster's pods and keep them running.")
		}
		return trn(len(l.Items), "%d workload in all. Deployments, StatefulSets, DaemonSets and Jobs make the cluster's pods and keep them running.",
			"%d workloads in all. Deployments, StatefulSets, DaemonSets and Jobs make the cluster's pods and keep them running.")
	case KubeIngresses:
		spec := m.clusterSpec(r)
		if !recipes.TraefikOf(spec) {
			return tr("Ingresses route HTTP and HTTPS traffic to services in the cluster. Enable Traefik in Settings → Kubernetes to handle Ingress resources.")
		}
		httpPort, httpsPort := recipes.WebPorts(spec)
		if httpPort == 0 && httpsPort == 0 {
			return tr("Ingresses route HTTP and HTTPS traffic to services in the cluster. Traefik answers them on the node's ports 80 and 443, which the Kubernetes sandbox does not publish: add them to its ports, or forward a port.")
		}
		return tr("Ingresses route HTTP and HTTPS traffic to services in the cluster. Traefik answers them at 127.0.0.1:%d and, with TLS, :%d. A host ending in .localhost opens in a browser as it is; any other needs a line in /etc/hosts that names 127.0.0.1.", httpPort, httpsPort)
	case KubeResources:
		return tr("ConfigMaps, Secrets and PersistentVolumeClaims hold configuration, credentials and persistent storage for pods.")
	case KubeHelm:
		return tr("Installs via k3s's built-in helm-controller (supports HTTPS repositories and oci:// charts).")
	case KubeServices:
		spec := m.clusterSpec(r)
		ranges := recipes.NodePortRanges(spec)
		var lb []string
		for _, p := range recipes.LoadBalancerPorts(spec) {
			lb = append(lb, itoa(p))
		}
		switch {
		case len(ranges) == 0 && len(lb) == 0:
			return tr("Services give pods one address in the cluster. No NodePorts reach this computer; forward a port instead.")
		case len(lb) == 0:
			return tr("Services give pods one address in the cluster. NodePorts %s reach this computer; forward a port for any other.", strings.Join(ranges, ", "))
		case len(ranges) == 0:
			return tr("Services give pods one address in the cluster. Load balancer ports %s reach this computer; forward a port for any other.", strings.Join(lb, ", "))
		}
		return tr("Services give pods one address in the cluster. NodePorts %s and load balancer ports %s reach this computer; forward a port for any other.",
			strings.Join(ranges, ", "), strings.Join(lb, ", "))
	}
	if l := r.Get(m.Pods); answered {
		running, total, namespaces := podCounts(l.Items)
		return tr("%d running · %d total in %d namespaces. Pods run on the cluster's nodes, each in a sandbox of its own.", running, total, namespaces)
	}
	return tr("Pods run on the cluster's nodes, each in a sandbox of its own.")
}

// clusterSpec is the spec of the cluster's sandbox, whose ports say which
// NodePorts reach this computer.
func (m *Model) clusterSpec(rd ggui.Read) sandbox.Spec {
	rd.Get(m.ActiveCluster)
	r, _ := m.activeClusterRow(rd, rd.Get(m.Rows))
	return r.Spec
}

// kubeView is a view of the cluster under the port forwards that run.
func kubeView(m *Model, view ggui.Widget) ggui.Widget {
	return widget.Column(forwardsCard(m), view).Stretch()
}

func kubeGateFor(v int) gateWords {
	g := gateWords{
		recipe: recipes.Kubernetes, page: PageKubernetes, icon: lucide.Hexagon,
		openPage: tr("Open Kubernetes page"),
		notSetUp: [2]string{tr("Kubernetes is not set up"),
			tr("Set it up to run a single-node k3s cluster on this machine. Its pods show here while it runs.")},
		starting: [2]string{tr("Kubernetes is starting"), tr("Its pods show here once k3s is up, which takes up to two minutes.")},
		stopped:  [2]string{tr("Kubernetes is not running"), tr("Start it to see and manage its pods here.")},
		paused:   [2]string{tr("Kubernetes is paused"), tr("Resume it to see and manage its pods here.")},
		start:    tr("Start Kubernetes"),
		resume:   tr("Resume Kubernetes"),
	}
	switch v {
	case KubeWorkloads:
		g.icon = lucide.Boxes
		g.notSetUp[1] = tr("Set it up to run a single-node k3s cluster on this machine. Its workloads show here while it runs.")
		g.starting[1] = tr("Its workloads show here once k3s is up, which takes up to two minutes.")
		g.stopped[1] = tr("Start it to see and manage its workloads here.")
		g.paused[1] = tr("Resume it to see and manage its workloads here.")
	case KubeServices:
		g.icon = lucide.Waypoints
		g.notSetUp[1] = tr("Set it up to run a single-node k3s cluster on this machine. Its services show here while it runs.")
		g.starting[1] = tr("Its services show here once k3s is up, which takes up to two minutes.")
		g.stopped[1] = tr("Start it to see and manage its services here.")
		g.paused[1] = tr("Resume it to see and manage its services here.")
	}
	return g
}

// podsSection wraps podsTable with a calm 1-line inline caption when no rows
// are visible (keeping the table and System pods switch intact).
// healthColor is the color of a pod's health.
func healthColor(h kubeapi.Health) color.Color {
	switch h {
	case kubeapi.Healthy:
		return colorGreen
	case kubeapi.Changing:
		return colorAmber
	case kubeapi.Done:
		return colorBlue
	case kubeapi.Failing:
		return colorRed
	}
	return colorGray
}

// podStatusLabel is a pod's status in kubectl get pods' words, colored by
// what it means, with what the pod says of it in a tip.
func podStatusLabel(p kubeapi.Pod) ggui.Widget {
	s := p.Summarize()
	h := s.Health()
	changing := h == kubeapi.Changing && s.Status != "Running" && s.Status != "NotReady"
	return stateLabel(healthColor(h), s.Status, changing, p.Message())
}

// podMenu is what can be done to a pod.
func podMenu(m *Model, p kubeapi.Pod) ggui.Widget {
	link := snapshot(m.KubeLink.View)
	ctr := podLogContainer(p, snapshot(m.PodContainer))
	return moreMenu(tr("More actions for %s", p.Name()),
		ui.MenuItem(tr("Logs"), func(u ggui.UI) { m.ShowPodLogs(u, p) }),
		ui.MenuItem(tr("View YAML"), func(u ggui.UI) { m.OpenResourceYAML(u, "Pod", p.Namespace(), p.Name()) }),
		ui.MenuItem(tr("Copy name"), func(u ggui.UI) { m.Copy(u, p.Name(), p.Name()) }),
		ui.MenuItem(tr("Copy kubectl logs command"), func(u ggui.UI) { m.Copy(u, kubectlLogs(link, p, ctr), "kubectl logs") }),
		ui.MenuItem(tr("Copy kubectl exec command"), func(u ggui.UI) { m.Copy(u, kubectlExec(link, p, ctr), "kubectl exec") }),
		ui.MenuItem(tr("Copy kubectl describe command"), func(u ggui.UI) { m.Copy(u, kubectlDescribe(link, p), "kubectl describe") }),
		ui.MenuSeparator(),
		ui.MenuItem(tr("Forward a port…"), func(u ggui.UI) { m.AskForwardPod(u, p) }).Disabled(!podForwardable(p)),
		ui.MenuSeparator(),
		ui.MenuItem(tr("Delete…"), func(u ggui.UI) { m.AskDeletePod(u, p) }).Destructive().Disabled(p.Metadata.Deleted != nil),
	)
}

// ---- Detail -------------------------------------------------------------

// podDetail is the chosen pod: its state and actions, and tabs with its
// logs and what it is made of. Nothing shows while no pod matches the filter.
func podDetail(m *Model) ggui.Widget {
	key := ggui.Map(m.Pod, func(p kubeapi.Pod) string {
		if p.Name() == "" {
			return ""
		}
		return p.Key()
	})
	return entering(key, func(k string) ggui.Widget {
		if k == "" {
			return ggui.Empty()
		}
		header := ggui.View(m.Pod, func(p kubeapi.Pod) ggui.Widget { return podHeader(m, p) })
		tabs := ui.Tabs(m.PodDetail,
			headTab(tr("Logs"), podLogsView(m)),
			headTab(tr("Events"), podEventsView(m)),
			headTab(tr("Info"), sheetScroll(ggui.View(m.Pod, func(p kubeapi.Pod) ggui.Widget { return podInfo(m, p) }))),
			headTab("YAML", podYAMLView(m)),
			headTab(tr("Terminal"), podTerminal(m)),
		).Line().Name(tr("Pod details"))
		return sheetFrameWith(m, m.ClosePod, header, tabs)
	})
}

// workloadText names what keeps a pod, as kubectl names objects.
func workloadText(p kubeapi.Pod) string {
	if w, ok := p.Workload(); ok {
		return w.Kind + " " + w.Name
	}
	return ""
}

func podHeader(m *Model, p kubeapi.Pod) ggui.Widget {
	meta := ui.CaptionOf(ggui.Map(m.Now, func(now time.Time) string {
		parts := []string{p.Namespace()}
		if w := workloadText(p); w != "" {
			parts = append(parts, w)
		}
		if ip := p.Status.PodIP; ip != "" {
			parts = append(parts, ip)
		}
		if !p.Metadata.Created.IsZero() {
			parts = append(parts, tr("created %s", since(p.Metadata.Created, now)))
		}
		return strings.Join(parts, " · ")
	})).Size(13).NoWrap().Ellipsis()
	usage := usageLine(ggui.Map(m.PodUsage, func(all map[string]PodUse) usageView {
		u, ok := all[p.Key()]
		return podUsageOf(u.Total, ok)
	}))
	state := widget.Row(podStatusLabel(p), usage).Gap(16).Align(widget.AlignCenter)
	return sheetHead(p.Name(), state, meta,
		ui.Button(tr("Forward a port…"), func(u ggui.UI) { m.AskForwardPod(u, p) }).Outline().Leading(glyph(lucide.ArrowLeftRight, 14)).Disabled(!podForwardable(p)),
		ui.Button(tr("Delete"), func(u ggui.UI) { m.AskDeletePod(u, p) }).Outline().Leading(glyph(lucide.Trash, 14)).Disabled(p.Metadata.Deleted != nil),
		podMenu(m, p),
	)
}

// podLogsView shows the last lines the chosen container of the chosen pod
// wrote, with Previous (for crashed containers) and live Follow toggles.
func podLogsView(m *Model) ggui.Widget {
	hasPrev := ggui.Combine(m.Pod, m.PodLogContainer, func(p kubeapi.Pod, ctr string) bool {
		if st, ok := p.ContainerStatus(ctr); ok {
			return st.Restarts > 0 || st.Last.Terminated != nil
		}
		return false
	})
	prevBind := ggui.Bind(func(r ggui.Read) bool { return r.Get(m.PodLogPrevious) }, func(u ggui.UI, on bool) {
		if on {
			u.Set(m.PodLogFollow, false)
		}
		u.Set(m.PodLogPrevious, on)
	})
	followBind := ggui.Bind(func(r ggui.Read) bool { return r.Get(m.PodLogFollow) }, func(u ggui.UI, on bool) {
		if on {
			u.Set(m.PodLogPrevious, false)
		}
		u.Set(m.PodLogFollow, on)
	})
	prevBtn := ggui.View(hasPrev, func(avail bool) ggui.Widget {
		if !avail {
			return ggui.Empty()
		}
		return compactToggle(prevBind, false, tr("Previous"), tr("Show logs from the previous terminated container"), func(active bool) ggui.Widget {
			c := colorGray
			if active {
				c = uitheme.Fg
			}
			return widget.Row(glyph(lucide.RotateCcw, 13).Color(c), widget.Text(tr("Previous")).Size(12).Color(c).NoWrap()).Gap(5).Align(widget.AlignCenter)
		})
	})
	followBtn := compactToggle(followBind, false, tr("Follow"), tr("Stream new log lines live"), func(active bool) ggui.Widget {
		dotCol := colorDim
		txtCol := colorGray
		if active {
			dotCol = colorGreen
			txtCol = uitheme.Fg
		}
		return widget.Row(dot(dotCol, 6), widget.Text(tr("Follow")).Size(12).Color(txtCol).NoWrap()).Gap(6).Align(widget.AlignCenter)
	})
	return engineLogsView(m, m.PodLogs,
		tr("The last %d lines, as kubectl logs shows them.", podLogTail), tr("The container has written nothing yet."),
		podContainerPicker(m, get(m.PodLogContainer), false),
		prevBtn,
		followBtn,
		tip(iconButton(lucide.RefreshCw, tr("Refresh logs"), m.LoadPodLogs), tr("Refresh")))
}

// podEventsView shows Kubernetes Events for the currently selected pod.
func podEventsView(m *Model) ggui.Widget {
	toolbar := widget.Row(
		ui.Caption(tr("Kubernetes events for this pod, newest first.")).Size(12),
		widget.Spacer(),
		tip(iconButton(lucide.RefreshCw, tr("Refresh events"), m.LoadPodEvents), tr("Refresh")),
	).Gap(8).Align(widget.AlignCenter)

	body := ggui.View(m.PodEvents, func(l Listing[kubeapi.Event]) ggui.Widget {
		if !l.Loaded {
			return widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Loading events…")).Size(13)).Gap(8).Align(widget.AlignCenter)
		}
		if l.Err != "" {
			return ui.Alert(tr("Could not load events"), l.Err).Destructive().Icon(icons.Alert)
		}
		if len(l.Items) == 0 {
			return widget.Box(ui.Caption(tr("No events recorded for this pod.")).Size(13)).Pad(12, 0)
		}
		rows := make([]ggui.Widget, 0, len(l.Items))
		for _, ev := range l.Items {
			evCopy := ev
			badgeCol := colorGray
			if ev.IsWarning() {
				badgeCol = colorAmber
			}
			age := ggui.Map(m.Now, func(now time.Time) string {
				if evCopy.Time().IsZero() {
					return "—"
				}
				return since(evCopy.Time(), now)
			})
			reason := widget.Row(
				dot(badgeCol, 6),
				widget.Text(ev.Reason).Size(12.5).Weight(ggui.WeightSemibold).NoWrap(),
			).Gap(6).Align(widget.AlignCenter)
			meta := widget.Row(
				ui.Caption(ev.Type).Size(12).Color(badgeCol).NoWrap(),
				widget.TextOf(age).Size(12).Color(colorDim).NoWrap(),
			).Gap(8).Align(widget.AlignCenter)
			if ev.Count > 1 {
				meta = widget.Row(
					ui.Caption(ev.Type).Size(12).Color(badgeCol).NoWrap(),
					ui.Caption("×"+itoa(ev.Count)).Size(12).Color(colorDim).NoWrap(),
					widget.TextOf(age).Size(12).Color(colorDim).NoWrap(),
				).Gap(8).Align(widget.AlignCenter)
			}
			rows = append(rows, widget.Column(
				hairline(),
				widget.Box(widget.Column(
					widget.Row(reason, widget.Spacer(), meta).Gap(10).Align(widget.AlignCenter),
					widget.Text(ev.Message).Size(12.5).Color(colorGray).Selectable(),
				).Gap(3).Stretch()).Pad(8, 2),
			).Stretch())
		}
		return widget.Scroll(widget.Column(rows...).Stretch())
	})
	return widget.Box(widget.Column(toolbar, widget.Expanded(body)).Gap(8).Stretch()).Pad(10, 0, 8, 0)
}

// podYAMLView displays the selected pod's manifest in clean YAML.
func podYAMLView(m *Model) ggui.Widget {
	toolbar := widget.Row(
		ui.Caption(tr("Live Kubernetes manifest (managedFields omitted).")).Size(12),
		widget.Spacer(),
		ui.Button(tr("Copy YAML"), func(u ggui.UI) {
			if txt := u.Peek(m.PodYAML).Text; txt != "" {
				m.Copy(u, txt, "YAML")
			}
		}).Outline().Size(ui.ButtonExtraSmall).Leading(glyph(lucide.Copy, 13)).BindDisabled(ggui.Map(m.PodYAML, func(s YAMLState) bool { return s.Text == "" })),
		tip(iconButton(lucide.RefreshCw, tr("Refresh YAML"), m.LoadPodYAML), tr("Refresh")),
	).Gap(8).Align(widget.AlignCenter)

	body := ggui.View(m.PodYAML, func(st YAMLState) ggui.Widget {
		if !st.Loaded {
			return widget.Row(ui.Spinner().Size(13), ui.Caption(tr("Loading YAML…")).Size(13)).Gap(8).Align(widget.AlignCenter)
		}
		if st.Err != "" {
			return ui.Alert(tr("Could not load YAML"), st.Err).Destructive().Icon(icons.Alert)
		}
		return widget.Box(widget.Scroll(
			widget.Box(yamlText(st.Text)).Pad(8, 10),
		)).Radius(8).Fill(uitheme.Muted).Outline(1, colorBorder)
	})
	return widget.Box(widget.Column(toolbar, widget.Expanded(body)).Gap(8).Stretch()).Pad(10, 0, 8, 0)
}

// podContainerPicker chooses a container of the chosen pod, when it has
// more than one, showing chosen as the one chosen; running leaves out
// those that do not run.
func podContainerPicker(m *Model, chosen func(ggui.Read) string, running bool) ggui.Widget {
	names := ggui.Map(m.Pod, func(p kubeapi.Pod) []string {
		if !running {
			return p.ContainerNames()
		}
		return slices.DeleteFunc(p.ContainerNames(), func(n string) bool { return !podContainerRunning(p, n) })
	}).WithEqual(slices.Equal[[]string])
	return ggui.View(names, func(list []string) ggui.Widget {
		if len(list) < 2 {
			return ggui.Empty()
		}
		p := snapshot(m.Pod)
		pick := ggui.Bind(chosen, set(m.PodContainer))
		return ui.Select(pick).Options(list).Format(func(n string) string {
			if p.IsInit(n) {
				return tr("%s (init)", n)
			}
			return n
		}).Small().MinWidth(140).Name(tr("Container"))
	})
}

// podTerminal is a shell in a running container of the chosen pod, as
// kubectl exec -it runs one, with a choice of its running containers.
func podTerminal(m *Model) ggui.Widget {
	shellCtr := ggui.Combine(m.Pod, m.PodContainer, podShellContainer)
	copyCmd := func(u ggui.UI) {
		cmd := kubectlExec(u.Peek(m.KubeLink.View), u.Peek(m.Pod), u.Peek(shellCtr))
		m.Copy(u, cmd, "kubectl exec")
	}
	return terminalTab(m, m.podShell(), tr("A shell in the container, as kubectl exec -it runs one."),
		podContainerPicker(m, get(shellCtr), true),
		tip(iconButton(lucide.Copy, tr("Copy kubectl exec command"), copyCmd), tr("Copy")))
}

// podInfo tells what the pod is made of and where it runs, and the
// commands that reach it.
func podInfo(m *Model, p kubeapi.Pod) ggui.Widget {
	parts := []ggui.Widget{sectionTitle(tr("Containers"), "")}
	for _, c := range append(slices.Clone(p.Spec.Containers), p.Spec.InitContainers...) {
		parts = append(parts, podContainerRow(m, p, c))
	}
	text := func(s string) string {
		if s == "" {
			return "—"
		}
		return s
	}
	created := "—"
	if !p.Metadata.Created.IsZero() {
		created = p.Metadata.Created.Local().Format("2006-01-02 15:04:05")
	}
	parts = append(parts,
		sectionTitle(tr("Pod"), ""),
		kvText(tr("Namespace"), p.Namespace()),
		kvText(tr("Node"), text(p.Spec.Node)),
		kvText(tr("Pod IP"), text(p.Status.PodIP)),
		kvText(tr("Ports"), text(podPortsText(p))),
		kvText(tr("Created"), created),
		kvText(tr("Owner"), text(workloadText(p))),
	)
	if msg := p.Message(); msg != "" {
		parts = append(parts, kv(tr("Message"), widget.Text(msg).Size(13).Selectable()))
	}
	if len(p.Metadata.Labels) > 0 {
		var labels []ggui.Widget
		for _, k := range slices.Sorted(maps.Keys(p.Metadata.Labels)) {
			labels = append(labels, ui.Badge(k+"="+p.Metadata.Labels[k]).Outline())
		}
		parts = append(parts, kv(tr("Labels"), widget.Wrap(labels...).Gap(6)))
	}
	parts = append(parts, ggui.View(m.KubeLink.View, func(v LinkView) ggui.Widget {
		help := tr("For any terminal: each names the cluster's context or kubeconfig.")
		if v.C.InUse {
			help = tr("For a terminal where kubectl uses the gvx-k3s context.")
		}
		ctr := podLogContainer(p, "")
		return widget.Column(
			sectionTitle(tr("Commands"), help),
			copyable(m, kubectlLogs(v, p, ctr), "kubectl logs"),
			copyable(m, kubectlExec(v, p, ctr), "kubectl exec"),
			copyable(m, kubectlDescribe(v, p), "kubectl describe"),
		).Gap(10).Stretch()
	}))
	return widget.Padding(widget.Column(parts...).Gap(10).Stretch(), 8, 0)
}

// podPortsText lists the ports a pod's containers declare: 80/TCP (http).
func podPortsText(p kubeapi.Pod) string {
	var out []string
	for _, cp := range p.Ports() {
		s := itoa(cp.Port) + "/" + cmp.Or(cp.Protocol, "TCP")
		if cp.Name != "" {
			s += " (" + cp.Name + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// podContainerStateText localizes a Kubernetes container's status text.
func podContainerStateText(c kubeapi.ContainerStatus) string {
	switch s := c.State; {
	case s.Running != nil:
		return tr("Running")
	case s.Waiting != nil:
		if s.Waiting.Reason != "" {
			return tr("Waiting: %s", s.Waiting.Reason)
		}
		return tr("Waiting")
	case s.Terminated != nil:
		r := s.Terminated.Reason
		if r == "" {
			r = tr("Terminated")
		}
		return tr("%s (exit %d)", r, s.Terminated.ExitCode)
	}
	return tr("Unknown")
}

// podContainerRow is a container of a pod: its state, name, image,
// restarts, and what it uses as metrics-server last sampled it.
func podContainerRow(m *Model, p kubeapi.Pod, c kubeapi.Container) ggui.Widget {
	st, ok := p.ContainerStatusOf(c.Name)
	col, state := colorGray, tr("Not created yet")
	if ok {
		state = podContainerStateText(st)
		switch {
		case st.State.Running != nil && st.Ready:
			col = colorGreen
		case st.State.Running != nil, st.State.Waiting != nil && !strings.Contains(st.State.Waiting.Reason, "BackOff") && !strings.HasPrefix(st.State.Waiting.Reason, "Err"):
			col = colorAmber
		case st.State.Terminated != nil && st.State.Terminated.ExitCode == 0:
			col = colorBlue
		default:
			col = colorRed
		}
	}
	name := c.Name
	if p.IsInit(c.Name) {
		name = tr("%s (init)", c.Name)
	}
	restarts := ""
	if ok {
		restarts = tr("Restarts: %d", st.Restarts)
	}
	return widget.Row(
		widget.Box(dot(col, 8)).Pad(2),
		widget.Expanded(widget.Column(
			widget.Text(name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis(),
			ui.Mono(c.Image).Size(11).NoWrap().Ellipsis(),
		).Gap(2)),
		widget.Box(ui.Caption(state).Size(12).NoWrap().Ellipsis()).Width(200),
		widget.Box(ui.Caption(restarts).Size(12).NoWrap()).Width(90),
		widget.Box(usageCell(ggui.Map(m.PodUsage, func(all map[string]PodUse) usageView {
			u, ok := all[p.Key()].Containers[c.Name]
			return podUsageOf(u, ok)
		}))).Width(usageWidth),
	).Gap(10).Align(widget.AlignCenter)
}

// podsFact counts the cluster's pods, workloads, services and the port
// forwards that run, in a line of the cluster's facts, and leads to the
// Pods view, which lists the pods.
func podsFact(m *Model) ggui.Widget {
	line := ggui.Derived(func(r ggui.Read) [3]string {
		a, l := r.Get(m.PodsAccess), r.Get(m.Pods)
		switch {
		case a != PodsOpen:
			return [3]string{a.Reason()}
		case r.Get(m.PodsWaiting):
			return [3]string{tr("The cluster is starting…"), tr("Its pods show here once the API server answers. k3s takes up to two minutes to come up.")}
		case l.Err != "":
			return [3]string{tr("Could not reach the API server"), l.Err}
		case !l.Loaded:
			return [3]string{tr("Asking the API server…")}
		}
		running, total, _ := podCounts(l.Items)
		var mine []string
		for _, p := range userPods(l.Items, false) {
			mine = append(mine, p.Name())
		}
		return [3]string{tr("%d running · %d total", running, total), clusterCounts(r.Get(m.Workloads), r.Get(m.Services), r.Get(m.Forwards)), strings.Join(mine, ", ")}
	})
	return ggui.View(line, func(t [3]string) ggui.Widget {
		cells := []ggui.Widget{
			widget.Box(dimText(tr("Pods")).Size(13)).Width(132),
			widget.Text(t[0]).Size(13).NoWrap(),
			widget.Expanded(tip(widget.Text(t[1]).Size(13).Color(colorGray).NoWrap().Ellipsis(), strings.TrimSpace(t[1]+"\n"+t[2]))),
			quietLink(tr("Show pods"), m.ShowPods).BindDisabled(ggui.Not(m.PodsOpen)),
		}
		return widget.Column(hairline(), widget.Box(widget.Row(cells...).Gap(12).Align(widget.AlignCenter)).Height(35)).Stretch()
	})
}

// clusterCounts counts in a line the workloads and services, as far as
// they were read, and the port forwards that run, with where they listen.
func clusterCounts(wl Listing[kubeapi.Workload], sv Listing[kubeapi.Service], fw []PortForward) string {
	var parts []string
	if wl.Loaded && wl.Err == "" {
		parts = append(parts, trn(len(wl.Items), "%d workload", "%d workloads"))
	}
	if sv.Loaded && sv.Err == "" {
		parts = append(parts, trn(len(sv.Items), "%d service", "%d services"))
	}
	if len(fw) > 0 {
		var at []string
		for _, f := range fw {
			at = append(at, f.Address()+" → "+f.TargetText())
		}
		parts = append(parts, trn(len(fw), "%d port forward", "%d port forwards")+": "+strings.Join(at, ", "))
	}
	return strings.Join(parts, " · ")
}
