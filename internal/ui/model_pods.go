package ui

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// PodsAccess is whether the Pods page can be used, and if not, why: its
// pods are the k3s cluster's, which answers only while its sandbox runs.
type PodsAccess int

const (
	PodsOpen      PodsAccess = iota // the cluster's sandbox is running
	PodsNoCluster                   // the Kubernetes recipe is not set up
	PodsStarting                    // the cluster's sandbox runs and k3s is not up yet
	PodsStopped                     // the cluster is stopped, stopping, exited or failed
	PodsPaused                      // the cluster's sandbox is paused
)

// podsAccess reads it from the sandboxes.
func podsAccess(rows []Row) PodsAccess {
	return PodsAccess(engineStage(rows, recipes.Kubernetes))
}

// Reason says why the page cannot be used, or nothing when it can.
func (a PodsAccess) Reason() string {
	switch a {
	case PodsNoCluster:
		return tr("Set up Kubernetes to manage its pods")
	case PodsStarting:
		return tr("Kubernetes is starting")
	case PodsStopped:
		return tr("Start Kubernetes to manage its pods")
	case PodsPaused:
		return tr("Resume Kubernetes to manage its pods")
	}
	return ""
}

// podsWarmUp is how long after the cluster's sandbox starts a failure to
// reach its API server is taken for k3s still coming up, not an error.
const podsWarmUp = 3 * time.Minute

// systemNamespace reports whether a namespace is Kubernetes' own, where
// k3s runs coredns, the local-path provisioner and metrics-server.
func systemNamespace(ns string) bool { return strings.HasPrefix(ns, "kube-") }

// sortPods puts the pods of the user's namespaces first, then those of the
// system's, each by namespace and name.
func sortPods(list []kubeapi.Pod) []kubeapi.Pod {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b kubeapi.Pod) int {
		if sa, sb := systemNamespace(a.Namespace()), systemNamespace(b.Namespace()); sa != sb {
			if sa {
				return 1
			}
			return -1
		}
		if c := strings.Compare(a.Namespace(), b.Namespace()); c != 0 {
			return c
		}
		return strings.Compare(a.Name(), b.Name())
	})
	return list
}

// userPods leaves out the system's pods, unless system says to keep them.
func userPods(list []kubeapi.Pod, system bool) []kubeapi.Pod {
	if system {
		return list
	}
	var out []kubeapi.Pod
	for _, p := range list {
		if !systemNamespace(p.Namespace()) {
			out = append(out, p)
		}
	}
	return out
}

// filterPods keeps the pods whose name, namespace, node or status has q in
// it, in either case.
func filterPods(list []kubeapi.Pod, q string) []kubeapi.Pod {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return list
	}
	var out []kubeapi.Pod
	for _, p := range list {
		if strings.Contains(strings.ToLower(p.Name()+" "+p.Namespace()+" "+p.Spec.Node+" "+p.Summarize().Status), q) {
			out = append(out, p)
		}
	}
	return out
}

// chosenPod is the pod with key, or the first when none has it.
func chosenPod(list []kubeapi.Pod, key string) kubeapi.Pod {
	for _, p := range list {
		if p.Key() == key {
			return p
		}
	}
	if len(list) > 0 {
		return list[0]
	}
	return kubeapi.Pod{}
}

// podsEqual compares listings of pods for signals.
func podsEqual(a, b Listing[kubeapi.Pod]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && a.Loading == b.Loading && slices.EqualFunc(a.Items, b.Items, kubeapi.Pod.Equal)
}

// podCounts are the running pods, as kubectl get pods says Running, and
// all of them, and the namespaces they are in.
func podCounts(list []kubeapi.Pod) (running, total, namespaces int) {
	seen := map[string]bool{}
	for _, p := range list {
		if p.Summarize().Status == "Running" {
			running++
		}
		seen[p.Namespace()] = true
	}
	return running, len(list), len(seen)
}

// YAMLState holds a fetched Kubernetes resource YAML manifest.
type YAMLState struct {
	ID     string
	Text   string
	Err    string
	Loaded bool
}

func eventsEqual(a, b Listing[kubeapi.Event]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && a.Loading == b.Loading && slices.EqualFunc(a.Items, b.Items, kubeapi.Event.Equal)
}

// SelectPod shows a pod in the details under the table.
func (m *Model) SelectPod(u ggui.UI, key string) {
	if u.Peek(m.SelectedPod) == key {
		return
	}
	m.stopPodLogStream()
	u.Set(m.SelectedPod, key)
	u.Set(m.PodContainer, "")
	u.Set(m.PodLogPrevious, false)
	u.Set(m.PodLogFollow, false)
	u.Set(m.PodEvents, Listing[kubeapi.Event]{})
	u.Set(m.PodYAML, YAMLState{})
}

// ShowPodLogs opens the Pods view on a pod's logs.
func (m *Model) ShowPodLogs(u ggui.UI, p kubeapi.Pod) {
	u.Set(m.PodDetail, 0)
	m.OpenPod(u, p.Key())
}

// podLogContainer is the container of p whose logs show: the one chosen,
// or the first.
func podLogContainer(p kubeapi.Pod, chosen string) string {
	names := p.ContainerNames()
	if slices.Contains(names, chosen) {
		return chosen
	}
	if len(names) > 0 {
		return names[0]
	}
	return ""
}

// podLogsID is what PodLogs are of: a container of a pod.
func podLogsID(p kubeapi.Pod, container string) string {
	if p.Name() == "" || container == "" {
		return ""
	}
	return p.Key() + "/" + container
}

// podLogTail is how many of its last lines a container's logs show.
const podLogTail = containerLogTail

// podLogLines makes the kubelet's lines into the log viewer's, numbered
// by their time as a container's are.
func podLogLines(lines []kubeapi.LogLine) []sandbox.LogLine {
	return timedLines(len(lines), func(i int) (time.Time, string, bool) { return lines[i].Time, lines[i].Text, false })
}

// LoadPods lists the pods of the k3s cluster, and with them its workloads
// and services while a page shows them (see wantsDetails), in one go.
// Asked for while a listing runs, it lists them again after it. Until the
// cluster's API server has answered once, in its first minutes, a failure
// is the cluster still starting: the page waits rather than tells of an
// error.
func (m *Model) LoadPods(u ggui.UI) {
	if m.Offline {
		return // the pods shown are made up
	}
	row, ok := compute2(func(r ggui.Read) (Row, bool) { return m.activeClusterRow(r, u.Peek(m.Rows)) })
	if !ok || row.State.Status != sandbox.Running || row.State.Paused {
		m.clearCluster(u)
		u.Set(m.PodsWaiting, false)
		if !ok || row.State.Status != sandbox.Running {
			m.podsAnswered = false
		}
		return
	}
	if m.podsLoading {
		m.podsAgain = true
		return
	}
	m.podsLoading = true
	started := row.State.StartedAt
	file := m.activeKubeconfig()
	workloads, services := m.wantsDetails(u)
	curPage := u.Peek(m.Page)
	ingresses := curPage == PageIngresses || curPage == PageKubernetes
	resources := curPage == PageKubeResources
	helm := curPage == PageHelm || curPage == PageKubernetes
	metrics := m.wantsPodUsage(u)
	nodes := curPage == PageKubernetes
	var got clusterList
	var gotNodes []kubeapi.Node
	var nodesErr error
	noConfig := false
	m.async(func(ctx context.Context) error {
		if _, err := os.Stat(file); err != nil {
			noConfig = true
			return nil
		}
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		got = listCluster(ctx, c, workloads, services, ingresses, resources, helm, metrics, nodes)
		if nodes {
			gotNodes, nodesErr = c.Nodes(ctx)
		}
		return got.podsErr
	}, func(u ggui.UI, err error) {
		m.podsLoading = false
		if m.podsAgain {
			m.podsAgain = false
			m.LoadPods(u)
			return
		}
		if row, ok := compute2(func(r ggui.Read) (Row, bool) { return m.activeClusterRow(r, u.Peek(m.Rows)) }); !ok || row.State.Status != sandbox.Running || row.State.Paused {
			return // the cluster stopped or paused meanwhile, and its list was emptied
		}
		u.Set(m.KubeconfigReady, !noConfig)
		warming := !m.podsAnswered && (started.IsZero() || time.Since(started) < podsWarmUp)
		if noConfig || err != nil && warming {
			u.Set(m.PodsWaiting, true)
			m.clearCluster(u)
			return
		}
		u.Set(m.PodsWaiting, false)
		l := Listing[kubeapi.Pod]{Items: sortPods(got.pods), Loaded: true}
		if err != nil {
			l.Err = err.Error()
		} else {
			m.podsAnswered = true
			m.setDetails(u, got, workloads, services, ingresses, resources, helm, metrics, nodes)
			if nodes && nodesErr == nil {
				u.Set(m.KubeNodes, gotNodes)
			}
		}
		u.Set(m.Pods, l)
		if err == nil {
			m.checkForwards(u, got.pods, got.services, services && got.svErr == nil)
		}
	})
}

func (m *Model) stopPodLogStream() {
	if m.podLogCancel != nil {
		m.podLogCancel()
		m.podLogCancel = nil
	}
}

// LoadPodLogs reads (or streams when PodLogFollow is enabled) the logs of
// the chosen container of the chosen pod.
func (m *Model) LoadPodLogs(u ggui.UI) {
	if m.Offline {
		return // the lines shown are made up
	}
	pod, ctr := u.Peek(m.Pod), u.Peek(m.PodLogContainer)
	prev := u.Peek(m.PodLogPrevious)
	follow := u.Peek(m.PodLogFollow) && !prev
	id := podLogsID(pod, ctr)
	if id == "" || u.Peek(m.PodsAccess) != PodsOpen {
		m.stopPodLogStream()
		u.Set(m.PodLogs, ContainerLogs{})
		return
	}
	modeID := id
	if prev {
		modeID += ":prev"
	}
	if follow {
		m.startPodLogStream(u, pod, ctr, modeID)
		return
	}
	m.stopPodLogStream()
	if m.podLogsLoading {
		m.podLogsAgain = true
		return
	}
	m.podLogsLoading = true
	if u.Peek(m.PodLogs).ID != modeID {
		u.Set(m.PodLogs, ContainerLogs{ID: modeID})
	}
	file := m.activeKubeconfig()
	var lines []kubeapi.LogLine
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		lines, err = c.LogsWithOptions(ctx, pod.Namespace(), pod.Name(), ctr, kubeapi.LogOptions{
			Tail:     podLogTail,
			Previous: prev,
		})
		return err
	}, func(u ggui.UI, err error) {
		m.podLogsLoading = false
		if m.podLogsAgain {
			m.podLogsAgain = false
			m.LoadPodLogs(u)
			return
		}
		curID := podLogsID(u.Peek(m.Pod), u.Peek(m.PodLogContainer))
		if u.Peek(m.PodLogPrevious) {
			curID += ":prev"
		}
		if curID != modeID || u.Peek(m.PodLogFollow) {
			return
		}
		l := ContainerLogs{ID: modeID, Lines: podLogLines(lines), Loaded: true}
		if err != nil {
			l.Err = err.Error()
		}
		u.Set(m.PodLogs, l)
	})
}

func (m *Model) startPodLogStream(u ggui.UI, pod kubeapi.Pod, ctr, modeID string) {
	m.stopPodLogStream()
	ctx, cancel := context.WithCancel(context.Background())
	m.podLogCancel = cancel
	u.Set(m.PodLogs, ContainerLogs{ID: modeID, Loaded: true})
	file := m.activeKubeconfig()
	go func() {
		c, err := kubeapi.Open(file)
		if err != nil {
			if ctx.Err() == nil {
				m.post(func(u ggui.UI) {
					if m.podLogCancel != nil {
						u.Set(m.PodLogs, ContainerLogs{ID: modeID, Loaded: true, Err: err.Error()})
					}
				})
			}
			return
		}
		defer c.Close()
		var buf []kubeapi.LogLine
		lastFlush := time.Now()
		flush := func(final bool) {
			if len(buf) == 0 && !final {
				return
			}
			batch := slices.Clone(buf)
			buf = buf[:0]
			lastFlush = time.Now()
			m.post(func(u ggui.UI) {
				if ctx.Err() != nil {
					return
				}
				cur := u.Peek(m.PodLogs)
				if cur.ID != modeID {
					return
				}
				next := append(slices.Clone(cur.Lines), podLogLines(batch)...)
				if len(next) > 2000 {
					next = next[len(next)-2000:]
				}
				u.Set(m.PodLogs, ContainerLogs{ID: modeID, Lines: next, Loaded: true})
			})
		}
		err = c.StreamLogs(ctx, pod.Namespace(), pod.Name(), ctr, kubeapi.LogOptions{
			Tail:   podLogTail,
			Follow: true,
		}, func(l kubeapi.LogLine) {
			buf = append(buf, l)
			if len(buf) >= 24 || time.Since(lastFlush) >= 120*time.Millisecond {
				flush(false)
			}
		})
		flush(true)
		if err != nil && ctx.Err() == nil {
			m.post(func(u ggui.UI) {
				cur := u.Peek(m.PodLogs)
				if cur.ID == modeID {
					cur.Err = err.Error()
					u.Set(m.PodLogs, cur)
				}
			})
		}
	}()
}

// LoadPodEvents reads Kubernetes Events for the currently selected pod.
func (m *Model) LoadPodEvents(u ggui.UI) {
	if m.Offline {
		return
	}
	pod := u.Peek(m.Pod)
	if pod.Name() == "" || u.Peek(m.PodsAccess) != PodsOpen {
		u.Set(m.PodEvents, Listing[kubeapi.Event]{})
		return
	}
	if m.podEventsLoading {
		m.podEventsAgain = true
		return
	}
	m.podEventsLoading = true
	file := m.activeKubeconfig()
	var items []kubeapi.Event
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		items, err = c.ObjectEvents(ctx, pod.Namespace(), pod.Metadata.UID)
		return err
	}, func(u ggui.UI, err error) {
		m.podEventsLoading = false
		if m.podEventsAgain {
			m.podEventsAgain = false
			m.LoadPodEvents(u)
			return
		}
		if u.Peek(m.Pod).Key() != pod.Key() {
			return
		}
		l := Listing[kubeapi.Event]{Items: items, Loaded: true}
		if err != nil {
			l.Err = err.Error()
		}
		u.Set(m.PodEvents, l)
	})
}

// LoadPodYAML reads the clean YAML manifest for the currently selected pod.
func (m *Model) LoadPodYAML(u ggui.UI) {
	if m.Offline {
		return
	}
	pod := u.Peek(m.Pod)
	key := pod.Key()
	if pod.Name() == "" || u.Peek(m.PodsAccess) != PodsOpen {
		u.Set(m.PodYAML, YAMLState{})
		return
	}
	if m.podYAMLLoading {
		m.podYAMLAgain = true
		return
	}
	m.podYAMLLoading = true
	if u.Peek(m.PodYAML).ID != key {
		u.Set(m.PodYAML, YAMLState{ID: key})
	}
	file := m.activeKubeconfig()
	var text string
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		text, err = c.ObjectYAML(ctx, "Pod", pod.Namespace(), pod.Name())
		return err
	}, func(u ggui.UI, err error) {
		m.podYAMLLoading = false
		if m.podYAMLAgain {
			m.podYAMLAgain = false
			m.LoadPodYAML(u)
			return
		}
		if u.Peek(m.Pod).Key() != key {
			return
		}
		st := YAMLState{ID: key, Text: text, Loaded: true}
		if err != nil {
			st.Err = err.Error()
		}
		u.Set(m.PodYAML, st)
	})
}

// followsPodLogs reports whether the chosen pod's logs are on screen, and
// are to be read as often as the pods are.
func (m *Model) followsPodLogs(r ggui.Read) bool { return r.Get(m.PodDetail) == 0 && m.podOpen(r) }

func (m *Model) followsPodEvents(r ggui.Read) bool { return r.Get(m.PodDetail) == 1 && m.podOpen(r) }

func (m *Model) followsPodYAML(r ggui.Read) bool { return r.Get(m.PodDetail) == 3 && m.podOpen(r) }

// followPods keeps the cluster's pods current while it runs, for the Pods
// and Kubernetes pages and the menus, as followDocker does the engine's
// containers. Call it from Start.
func (m *Model) followPods() {
	if m.Offline {
		return
	}
	every := ggui.Derived(func(r ggui.Read) time.Duration {
		return m.recipePageInterval(r, recipes.Kubernetes, PageSandboxes, PageContainers, PagePods, PageWorkloads, PageServices, PageIngresses, PageKubeResources, PageHelm, PageKubernetes)
	})
	logs := ggui.Derived(m.followsPodLogs)
	events := ggui.Derived(m.followsPodEvents)
	yamlTab := ggui.Derived(m.followsPodYAML)
	m.poll(every, m.LoadPods, func(u ggui.UI) {
		m.LoadPods(u)
		if u.Peek(logs) && !u.Peek(m.PodLogFollow) {
			m.LoadPodLogs(u)
		}
		if u.Peek(events) {
			m.LoadPodEvents(u)
		}
		m.tickHelm(u)
	})
	id := ggui.Combine(m.Pod, m.PodLogContainer, podLogsID)
	shown := ggui.Derived(func(r ggui.Read) string {
		if !r.Get(logs) {
			return ""
		}
		s := r.Get(id)
		if s == "" {
			return ""
		}
		if r.Get(m.PodLogPrevious) {
			s += ":prev"
		}
		if r.Get(m.PodLogFollow) {
			s += ":follow"
		}
		return s
	})
	m.watch(shown, func(u ggui.UI, s string) ggui.Cleanup {
		if s == "" {
			m.stopPodLogStream()
			return nil
		}
		m.LoadPodLogs(u)
		return nil
	})
	m.watch(id, func(u ggui.UI, s string) ggui.Cleanup {
		if s == "" {
			m.stopPodLogStream()
			u.Set(m.PodLogs, ContainerLogs{})
		}
		return nil
	})
	evShown := ggui.Derived(func(r ggui.Read) string {
		if !r.Get(events) {
			return ""
		}
		return r.Get(m.Pod).Key()
	})
	m.watch(evShown, func(u ggui.UI, k string) ggui.Cleanup {
		if k != "" {
			m.LoadPodEvents(u)
		}
		return nil
	})
	yamlShown := ggui.Derived(func(r ggui.Read) string {
		if !r.Get(yamlTab) {
			return ""
		}
		return r.Get(m.Pod).Key()
	})
	m.watch(yamlShown, func(u ggui.UI, k string) ggui.Cleanup {
		if k != "" {
			m.LoadPodYAML(u)
		}
		return nil
	})
}

// DeletePod deletes a pod, and lists the pods again.
func (m *Model) DeletePod(_ ggui.UI, p kubeapi.Pod) {
	file := m.activeKubeconfig()
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.DeletePod(ctx, p.Namespace(), p.Name())
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not delete %s", p.Name()), err)
		}
		m.LoadPods(u)
	})
}

// AskDeletePod confirms and deletes a pod, saying whether something
// starts another in its place.
func (m *Model) AskDeletePod(u ggui.UI, p kubeapi.Pod) {
	m.Confirm(u, tr("Delete pod %s?", p.Name()), podDeleteText(p), tr("Delete pod"), func(u ggui.UI) { m.DeletePod(u, p) })
}

// podDeleteText tells what deleting a pod leads to: a pod a workload
// keeps comes back, under a new name unless a StatefulSet's; one of a Job
// only while the Job has yet to finish; one of its own is gone.
func podDeleteText(p kubeapi.Pod) string {
	w, ok := p.Workload()
	switch {
	case !ok:
		return tr("Nothing owns it, so nothing starts it again.")
	case w.Kind == "Job":
		return tr("Its Job %s starts another only if it has not finished.", w.Name)
	}
	return tr("Its %s %s starts a new one in its place.", w.Kind, w.Name)
}

// kubectlCommand is a kubectl command line that reaches the cluster from
// a terminal: as it is when kubectl uses the gvx-k3s context, naming the
// context when kubectl has it and uses another, and the cluster's own
// kubeconfig when it has none.
func kubectlCommand(v LinkView, args ...string) string {
	cmd := []string{"kubectl"}
	switch {
	case v.C.InUse:
	case v.C.Exists:
		cmd = append(cmd, "--context", KubeContextName)
	default:
		cmd = append(cmd, "--kubeconfig", rungv.Quote(recipes.Kubeconfig()))
	}
	return strings.Join(append(cmd, args...), " ")
}

// The commands the Pods page copies, for a container of a pod.
func kubectlLogs(v LinkView, p kubeapi.Pod, ctr string) string {
	return kubectlCommand(v, "logs", "-f", "-n", p.Namespace(), p.Name(), "-c", ctr)
}

func kubectlExec(v LinkView, p kubeapi.Pod, ctr string) string {
	return kubectlCommand(v, "exec", "-it", "-n", p.Namespace(), p.Name(), "-c", ctr, "--", "sh")
}

func kubectlDescribe(v LinkView, p kubeapi.Pod) string {
	return kubectlCommand(v, "describe", "pod", "-n", p.Namespace(), p.Name())
}
