package ui

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// The sources the Sandboxes page lists what runs by: the sandboxes made
// here, the Docker Engine's containers, the cluster's nodes and their
// pods, and what the app itself keeps running for those.
const (
	ScopeAll        = "all"
	ScopeStandalone = "standalone"
	ScopeDocker     = "docker"
	ScopeKubernetes = "kubernetes"
	ScopeSystem     = "system"
)

// scopes are the sources in the order the page lists them.
var scopes = []string{ScopeStandalone, ScopeDocker, ScopeKubernetes, ScopeSystem}

// scopeTitle names a source.
func scopeTitle(scope string) string {
	switch scope {
	case ScopeStandalone:
		return "GVX"
	case ScopeDocker:
		return "Docker"
	case ScopeKubernetes:
		return "Kubernetes"
	case ScopeSystem:
		return tr("System")
	}
	return tr("All")
}

// unitKind is what a row of the Sandboxes page is.
type unitKind int

const (
	unitSandbox   unitKind = iota // a sandbox of the app's own
	unitContainer                 // a container of the Docker Engine
	unitPod                       // a pod of the cluster
	unitHead                      // the head of a source's rows
	unitProject                   // a Compose project, which its containers follow
)

// unit is a row of the Sandboxes page: something that runs, whatever
// started it, or the head of a source that the source's rows follow
// unless it is folded.
type unit struct {
	Kind  unitKind
	Scope string
	Row   Row                 // a sandbox's
	C     dockerapi.Container // a container's
	P     kubeapi.Pod         // a pod's
	// Depth is 1 for a pod under its node's sandbox.
	Depth int
	// Node says a sandbox is a node of the cluster, Pods how many of the
	// cluster's pods are on it, and NodeName what the cluster calls it,
	// which its pods say: "" for a node with none.
	Node     bool
	Pods     int
	NodeName string
	// Folded hides a head's rows.
	Folded bool
	// A head's: how many of its source's rows run, of how many.
	Running, Total int
	// Grouped says the rows are under their sources' heads, which the
	// Source column then leaves out.
	Grouped bool
	// A Compose project's: its name, and every container of it, whatever
	// the filter leaves of them. A container under its project's row says
	// so with InProject, and is set in under it.
	Project   string
	Members   []dockerapi.Container
	InProject bool
	// Ext says a sandbox is the one an extension runs in, and names the
	// extension: the app keeps it running, and it is opened as the
	// extension, not as a sandbox to change.
	Ext string
}

// The keys of the rows: no sandbox's ID, container's ID or pod's key has
// the other kinds' prefix.
const (
	unitSandboxPrefix   = "sb:"
	unitContainerPrefix = "ctr:"
	unitPodPrefix       = "pod:"
	unitHeadPrefix      = "source:"
	unitProjectPrefix   = "compose:"
	unitExtPrefix       = "extension:"
)

// key is what the table keys the row by.
func (u unit) key() string {
	switch u.Kind {
	case unitContainer:
		return unitContainerPrefix + u.C.ID
	case unitPod:
		return unitPodPrefix + u.P.Key()
	case unitHead:
		return unitHeadPrefix + u.Scope
	case unitProject:
		return unitProjectPrefix + u.Project
	}
	if u.Ext != "" {
		return unitExtPrefix + u.Ext
	}
	return unitSandboxPrefix + u.Row.Spec.ID
}

// name is the row as a screen reader names it.
func (u unit) name() string {
	switch u.Kind {
	case unitContainer:
		return u.C.Name()
	case unitPod:
		return u.P.Name()
	case unitHead:
		return scopeTitle(u.Scope)
	case unitProject:
		return u.Project
	}
	return u.Row.Spec.Name
}

// image is the image the row runs: a pod's first container's.
func (u unit) image() string {
	switch u.Kind {
	case unitContainer:
		return u.C.Image
	case unitPod:
		if len(u.P.Spec.Containers) == 0 {
			return ""
		}
		img := u.P.Spec.Containers[0].Image
		if n := len(u.P.Spec.Containers) - 1; n > 0 {
			img += " +" + itoa(n)
		}
		return img
	case unitHead, unitProject:
		return ""
	}
	return u.Row.Spec.Image
}

// running reports whether the row runs, paused or not.
func (u unit) running() bool {
	switch u.Kind {
	case unitContainer:
		return u.C.State == "running" || u.C.State == "paused"
	case unitPod:
		return u.P.Status.Phase == "Running"
	case unitHead:
		return u.Running > 0
	case unitProject:
		running, _ := projectCounts(u.Members)
		return running > 0
	}
	return u.Row.State.Status.Active()
}

// source says where the row comes from. Under its source's head that is
// what within the source: a Compose project, a node's role, a pod's
// namespace. In the flat list it leads with the source.
func (u unit) source() string {
	var what string
	switch u.Kind {
	case unitHead:
		return ""
	case unitProject:
		if u.Grouped {
			return "Compose"
		}
		return "Docker · Compose"
	case unitContainer:
		p := u.C.Project()
		switch {
		case u.InProject:
			// Under its project's row, what it is of the project.
			if svc := u.C.Service(); svc != "" {
				return svc
			}
			return "Compose"
		case u.Grouped && p != "":
			return "Compose · " + p
		case u.Grouped:
			return "docker run"
		case p != "":
			return "Docker · " + p
		}
		return "Docker"
	case unitPod:
		if u.Grouped && u.Scope == ScopeKubernetes {
			return tr("Pod") + " · " + u.P.Namespace()
		}
		return "Kubernetes · " + u.P.Namespace()
	default:
		switch u.Row.Spec.Recipe {
		case recipes.Kubernetes:
			what = tr("Server node")
		case recipes.KubernetesAgent:
			what = tr("Agent node")
		case recipes.Registry:
			what = tr("Image registry")
		}
		if u.Ext != "" {
			what = tr("Extension")
		}
	}
	if u.Grouped {
		if what == "" {
			return tr("Sandbox")
		}
		return what
	}
	if what == "" {
		return scopeTitle(u.Scope)
	}
	return scopeTitle(u.Scope) + " · " + what
}

// sandboxScope is the source a sandbox is listed under: the cluster's
// nodes under Kubernetes, the engines the app runs for the other sources
// under System, and every other on its own.
func sandboxScope(spec sandbox.Spec) string {
	switch spec.Recipe {
	case recipes.Kubernetes, recipes.KubernetesAgent:
		return ScopeKubernetes
	case recipes.Registry:
		return ScopeSystem
	}
	return ScopeStandalone
}

// Column sort keys for the Sandboxes table.
const (
	UnitSortNone    = ""
	UnitSortName    = "name"
	UnitSortSource  = "source"
	UnitSortImage   = "image"
	UnitSortStatus  = "status"
	UnitSortPorts   = "ports"
	UnitSortCPU     = "cpu"
	UnitSortMemory  = "memory"
	UnitSortNetwork = "network"
	UnitSortUptime  = "uptime"
)

// UnitSort is the Sandboxes table's active column sort (empty Key = default order).
type UnitSort = TableSort

func unitSortDefaultDesc(key string) bool {
	switch key {
	case UnitSortCPU, UnitSortMemory, UnitSortNetwork, UnitSortUptime:
		return true
	}
	return false
}

// ToggleUnitSort cycles the Sandboxes table sort for a column:
// default direction (ascending for text/status/ports, descending for
// CPU/memory/uptime) -> opposite direction -> unsorted default order.
func (m *Model) ToggleUnitSort(u ggui.UI, key string) {
	u.Set(m.UnitSort, nextTableSort(u.Peek(m.UnitSort), key, unitSortDefaultDesc(key)))
}

// unitsQuery is what the Sandboxes page lists and how.
type unitsQuery struct {
	Rows []Row
	// Exts are the sandboxes extensions run in, which are the app's to
	// keep running: they are listed under System.
	Exts       []Row
	Containers []dockerapi.Container
	Pods       []kubeapi.Pod
	Scope      string          // the one source listed, or ScopeAll
	Query      string          // what a row's name, image or source has to hold
	Status     string          // "running" or "stopped" to list those alone
	Grouped    bool            // head each source's rows
	Folded     map[string]bool // the sources whose rows are hidden
	// Projects gives each Compose project a row of its own, which its
	// containers follow unless it is folded: Folded holds it by the
	// project's key.
	Projects bool
	// PodRows lists the pods, each under its node. Without it they are
	// counted for their nodes alone, as on the Sandboxes page, whose pods
	// are the Kubernetes page's.
	PodRows        bool
	Sort           UnitSort
	SandboxUsage   map[string]Usage
	ContainerUsage map[string]Usage
	PodUsage       map[string]PodUse
	Now            time.Time
}

// matches reports whether the row is one q's filter leaves.
func (q unitsQuery) matches(u unit) bool {
	switch q.Status {
	case "running":
		if !u.running() {
			return false
		}
	case "stopped":
		if u.running() {
			return false
		}
	}
	words := strings.ToLower(strings.TrimSpace(q.Query))
	if words == "" {
		return true
	}
	hay := u.name() + " " + u.image()
	switch u.Kind {
	case unitContainer:
		hay += " " + u.C.Project() + " " + u.C.State
	case unitPod:
		hay += " " + u.P.Namespace() + " " + u.P.Summarize().Status
	}
	return strings.Contains(strings.ToLower(hay), words)
}

// unitCounts counts a source's rows that are not pods: what runs as a
// sandbox of its own, or as a container.
type unitCounts struct{ Running, Total int }

// podNode is the sandbox of the node a pod is on: the agent of its node's
// name, or the server.
func podNode(p kubeapi.Pod, server string, agents map[string]string) string {
	if id, ok := agents[p.Spec.Node]; ok {
		return id
	}
	return server
}

// unitEntry is a row with the rows it holds: a node's pods, a Compose
// project's containers.
type unitEntry struct {
	root unit
	pods []unit
}

// listUnits lays out what q lists as the table shows it, and counts each
// source's rows, whatever the filter leaves of them. The sources come in
// the order of scopes; a source's containers are those of no Compose
// project first, then each project's; a node's pods follow its sandbox.
// The pods of the cluster's own namespaces are under System. When q.Sort.Key
// is set, rows are sorted by that column (within each source group when
// grouped, or globally when flat) while keeping each node's pods attached
// and sorted beneath their node.
func listUnits(q unitsQuery) ([]unit, map[string]unitCounts) {
	counts := map[string]unitCounts{}
	count := func(u unit) {
		c := counts[u.Scope]
		c.Total++
		if u.running() {
			c.Running++
		}
		counts[u.Scope] = c
	}
	by := map[string][]unitEntry{}
	searching := strings.TrimSpace(q.Query) != ""

	// The cluster's nodes, and the pods each holds.
	server := ""
	agents := map[string]string{}
	for _, r := range q.Rows {
		switch r.Spec.Recipe {
		case recipes.Kubernetes:
			server = r.Spec.ID
		case recipes.KubernetesAgent:
			name := r.Spec.Hostname
			if name == "" {
				name = r.Spec.Name
			}
			agents[name] = r.Spec.ID
		}
	}
	nodePods := map[string][]unit{}
	var systemPods []unitEntry
	for _, p := range q.Pods {
		u := unit{Kind: unitPod, Scope: ScopeKubernetes, P: p, Depth: 1, Grouped: q.Grouped}
		if systemNamespace(p.Namespace()) {
			u.Scope, u.Depth = ScopeSystem, 0
			if q.PodRows && q.matches(u) {
				systemPods = append(systemPods, unitEntry{root: u})
			}
			continue
		}
		node := podNode(p, server, agents)
		// A node counts all the pods on it; listed, they are the ones the
		// filter leaves.
		if node == "" || q.PodRows && !q.matches(u) {
			continue
		}
		nodePods[node] = append(nodePods[node], u)
	}

	for _, r := range q.Rows {
		u := unit{Kind: unitSandbox, Scope: sandboxScope(r.Spec), Row: r, Grouped: q.Grouped}
		count(u)
		if u.Scope != ScopeKubernetes {
			if q.matches(u) {
				by[u.Scope] = append(by[u.Scope], unitEntry{root: u})
			}
			continue
		}
		pods := nodePods[r.Spec.ID]
		u.Node, u.Pods = true, len(pods)
		if len(pods) > 0 {
			u.NodeName = pods[0].P.Spec.Node
		}
		// A node shows for itself, or where its pods are listed for those
		// the filter leaves.
		if !q.matches(u) && (!q.PodRows || len(pods) == 0 || !searching) {
			continue
		}
		entry := unitEntry{root: u}
		if q.PodRows {
			if q.Sort.Key != UnitSortNone && len(pods) > 1 {
				pods = slices.Clone(pods)
				sortUnits(pods, q)
			}
			entry.pods = pods
		}
		by[u.Scope] = append(by[u.Scope], entry)
	}

	// What extensions run in, which the app keeps running as it does the
	// engines.
	for _, r := range q.Exts {
		u := unit{Kind: unitSandbox, Scope: ScopeSystem, Row: r, Ext: r.Spec.Labels[extensionLabel], Grouped: q.Grouped}
		count(u)
		if q.matches(u) {
			by[ScopeSystem] = append(by[ScopeSystem], unitEntry{root: u})
		}
	}

	projects := map[string][]unitEntry{}
	members := map[string][]dockerapi.Container{}
	for _, c := range q.Containers {
		u := unit{Kind: unitContainer, Scope: ScopeDocker, C: c, Grouped: q.Grouped}
		count(u)
		p := c.Project()
		if p != "" {
			members[p] = append(members[p], c)
		}
		if !q.matches(u) {
			continue
		}
		if p != "" {
			projects[p] = append(projects[p], unitEntry{root: u})
			continue
		}
		by[ScopeDocker] = append(by[ScopeDocker], unitEntry{root: u})
	}
	for _, p := range slices.Sorted(maps.Keys(projects)) {
		if !q.Projects {
			by[ScopeDocker] = append(by[ScopeDocker], projects[p]...)
			continue
		}
		// The project's row shows while the filter leaves any of its
		// containers, and counts them all.
		head := unit{Kind: unitProject, Scope: ScopeDocker, Project: p, Members: members[p], Grouped: q.Grouped}
		head.Running, head.Total = projectCounts(members[p])
		head.Folded = q.Folded[head.key()] && !searching
		entry := unitEntry{root: head}
		if !head.Folded {
			for _, e := range projects[p] {
				e.root.Depth, e.root.InProject = 1, true
				entry.pods = append(entry.pods, e.root)
			}
			if q.Sort.Key != UnitSortNone && len(entry.pods) > 1 {
				sortUnits(entry.pods, q)
			}
		}
		by[ScopeDocker] = append(by[ScopeDocker], entry)
	}
	by[ScopeSystem] = append(by[ScopeSystem], systemPods...)

	flatten := func(dst []unit, entries []unitEntry) []unit {
		for _, e := range entries {
			dst = append(dst, e.root)
			dst = append(dst, e.pods...)
		}
		return dst
	}

	if !q.Grouped || q.Scope != ScopeAll {
		var entries []unitEntry
		for _, scope := range scopes {
			if q.Scope != ScopeAll && q.Scope != scope {
				continue
			}
			entries = append(entries, by[scope]...)
		}
		if q.Sort.Key != UnitSortNone && len(entries) > 1 {
			sortUnitEntries(entries, q)
		}
		return flatten(nil, entries), counts
	}

	var out []unit
	for _, scope := range scopes {
		entries := by[scope]
		if len(entries) == 0 {
			continue
		}
		c := counts[scope]
		head := unit{Kind: unitHead, Scope: scope, Running: c.Running, Total: c.Total, Folded: q.Folded[scope] && !searching, Grouped: true}
		out = append(out, head)
		if !head.Folded {
			if q.Sort.Key != UnitSortNone && len(entries) > 1 {
				sortUnitEntries(entries, q)
			}
			out = flatten(out, entries)
		}
	}
	return out, counts
}

func sortUnits(rows []unit, q unitsQuery) {
	slices.SortStableFunc(rows, func(a, b unit) int { return compareUnits(a, b, q) })
}

func sortUnitEntries(entries []unitEntry, q unitsQuery) {
	slices.SortStableFunc(entries, func(a, b unitEntry) int { return compareUnits(a.root, b.root, q) })
}

func cmpOptional[T cmp.Ordered](av T, aOK bool, bv T, bOK bool, desc bool) int {
	if !aOK && !bOK {
		return 0
	}
	if !aOK {
		return 1
	}
	if !bOK {
		return -1
	}
	c := cmp.Compare(av, bv)
	if desc {
		return -c
	}
	return c
}

func cmpDirection(c int, desc bool) int {
	if desc {
		return -c
	}
	return c
}

func compareUnits(a, b unit, q unitsQuery) int {
	desc := q.Sort.Desc
	var c int
	switch q.Sort.Key {
	case UnitSortName:
		c = cmpDirection(strings.Compare(strings.ToLower(a.name()), strings.ToLower(b.name())), desc)
		if c == 0 {
			c = cmpDirection(strings.Compare(a.name(), b.name()), desc)
		}
	case UnitSortSource:
		c = cmpDirection(strings.Compare(strings.ToLower(a.source()), strings.ToLower(b.source())), desc)
	case UnitSortImage:
		ai, bi := strings.ToLower(a.image()), strings.ToLower(b.image())
		c = cmpOptional(ai, ai != "", bi, bi != "", desc)
	case UnitSortStatus:
		ar, at := unitStatusSortKey(a)
		br, bt := unitStatusSortKey(b)
		c = cmpDirection(cmp.Compare(ar, br), desc)
		if c == 0 {
			c = cmpDirection(strings.Compare(at, bt), desc)
		}
	case UnitSortPorts:
		ap, at, aOK := unitPortSortKey(a)
		bp, bt, bOK := unitPortSortKey(b)
		c = cmpOptional(ap, aOK, bp, bOK, desc)
		if c == 0 && aOK && bOK {
			c = cmpDirection(strings.Compare(at, bt), desc)
		}
	case UnitSortCPU:
		ac, aOK := unitCPUValue(a, q)
		bc, bOK := unitCPUValue(b, q)
		c = cmpOptional(ac, aOK, bc, bOK, desc)
	case UnitSortMemory:
		am, aOK := unitMemoryValue(a, q)
		bm, bOK := unitMemoryValue(b, q)
		c = cmpOptional(am, aOK, bm, bOK, desc)
	case UnitSortNetwork:
		an, aOK := unitNetworkValue(a, q)
		bn, bOK := unitNetworkValue(b, q)
		c = cmpOptional(an, aOK, bn, bOK, desc)
	case UnitSortUptime:
		au, aOK := unitUptimeDuration(a, q)
		bu, bOK := unitUptimeDuration(b, q)
		c = cmpOptional(au, aOK, bu, bOK, desc)
	}
	if c != 0 {
		return c
	}
	if c = strings.Compare(strings.ToLower(a.name()), strings.ToLower(b.name())); c != 0 {
		return c
	}
	return strings.Compare(a.key(), b.key())
}

func unitStatusSortKey(u unit) (int, string) {
	switch u.Kind {
	case unitProject:
		// As its containers stand together: all up, some, or none.
		switch running, total := projectCounts(u.Members); {
		case running == total && total > 0:
			return 0, "running"
		case running > 0:
			return 1, "partly running"
		}
		return 4, "stopped"
	case unitContainer:
		st := strings.ToLower(u.C.State)
		switch st {
		case "running":
			return 0, st
		case "restarting":
			return 1, st
		case "paused":
			return 2, st
		case "removing":
			return 3, st
		case "dead":
			return 5, st
		default:
			return 4, st
		}
	case unitPod:
		sum := u.P.Summarize()
		st := strings.ToLower(sum.Status)
		switch sum.Health() {
		case kubeapi.Healthy:
			return 0, st
		case kubeapi.Changing:
			if sum.Status == "Terminating" {
				return 3, st
			}
			return 1, st
		case kubeapi.Failing:
			return 5, st
		default:
			return 4, st
		}
	}
	if u.Row.State.Paused && u.Row.State.Status == sandbox.Running {
		return 2, "paused"
	}
	switch u.Row.State.Status {
	case sandbox.Running:
		return 0, "running"
	case sandbox.Starting:
		return 1, "starting"
	case sandbox.Stopping:
		return 3, "stopping"
	case sandbox.Failed:
		return 5, "failed"
	default:
		return 4, strings.ToLower(u.Row.State.Status.String())
	}
}

func unitPortSortKey(u unit) (int, string, bool) {
	switch u.Kind {
	case unitProject:
		return 0, "", false
	case unitContainer:
		ports := containerPorts(u.C)
		if len(ports) == 0 {
			return 0, "", false
		}
		best := 0
		for _, p := range ports {
			n := p.PublicPort
			if n == 0 {
				n = p.PrivatePort
			}
			if n > 0 && (best == 0 || n < best) {
				best = n
			}
		}
		return best, containerPortsSummary(u.C), true
	case unitPod:
		ports := u.P.Ports()
		if len(ports) == 0 {
			return 0, "", false
		}
		best := 0
		for _, p := range ports {
			if p.Port > 0 && (best == 0 || p.Port < best) {
				best = p.Port
			}
		}
		return best, podPortsText(u.P), true
	}
	summary := portsSummary(u.Row)
	if summary == "" || summary == "—" {
		return 0, "", false
	}
	best := 0
	if len(u.Row.State.Ports) > 0 && u.Row.State.Status.Active() {
		for _, p := range u.Row.State.Ports {
			n := parsePortNumber(p.Host)
			if n == 0 {
				n = p.Guest
			}
			if n > 0 && (best == 0 || n < best) {
				best = n
			}
		}
	} else {
		for _, spec := range u.Row.Spec.Ports {
			if n := parsePortNumber(spec); n > 0 && (best == 0 || n < best) {
				best = n
			}
		}
	}
	return best, summary, true
}

func parsePortNumber(s string) int {
	// Handles "8080", "8080:80", "127.0.0.1:8080:80", "127.0.0.1:8080", "/tmp/a.sock:80".
	parts := strings.Split(s, ":")
	if len(parts) >= 3 {
		if n, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-2])); err == nil && n > 0 {
			return n
		}
	}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if slash := strings.IndexByte(p, '/'); slash >= 0 {
			p = p[:slash]
		}
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func unitCPUValue(u unit, q unitsQuery) (float64, bool) {
	switch u.Kind {
	case unitProject:
		v, ok := projectUsage(u.Members, q.ContainerUsage)
		return v.CPU, ok && v.HasCPU
	case unitContainer:
		v, ok := q.ContainerUsage[u.C.ID]
		return v.CPU, ok && v.HasCPU
	case unitPod:
		v, ok := q.PodUsage[u.P.Key()]
		return v.Total.MilliCPU / 10.0, ok
	}
	v, ok := q.SandboxUsage[u.Row.Spec.ID]
	return v.CPU, ok && u.Row.State.Status.Active() && v.HasCPU
}

func unitMemoryValue(u unit, q unitsQuery) (int64, bool) {
	switch u.Kind {
	case unitProject:
		v, ok := projectUsage(u.Members, q.ContainerUsage)
		return v.Memory, ok
	case unitContainer:
		v, ok := q.ContainerUsage[u.C.ID]
		return v.Memory, ok
	case unitPod:
		v, ok := q.PodUsage[u.P.Key()]
		return v.Total.Memory, ok
	}
	v, ok := q.SandboxUsage[u.Row.Spec.ID]
	return v.Memory, ok && u.Row.State.Status.Active()
}

// unitNetworkValue is the bytes a second a row receives and sends, which a
// pod is not sampled for.
func unitNetworkValue(u unit, q unitsQuery) (float64, bool) {
	var v Usage
	var ok bool
	switch u.Kind {
	case unitProject:
		v, ok = projectUsage(u.Members, q.ContainerUsage)
	case unitContainer:
		v, ok = q.ContainerUsage[u.C.ID]
	case unitPod:
		return 0, false
	default:
		v, ok = q.SandboxUsage[u.Row.Spec.ID]
		ok = ok && u.Row.State.Status.Active()
	}
	return v.Rx + v.Tx, ok && v.HasNet
}

func unitUptimeDuration(u unit, q unitsQuery) (time.Duration, bool) {
	now := q.Now
	if now.IsZero() {
		now = time.Now()
	}
	switch u.Kind {
	case unitProject:
		// As long as the one of its containers that has run longest.
		var most time.Duration
		ok := false
		for _, c := range u.Members {
			if d, up := dockerUptimeDuration(c); up {
				most, ok = max(most, d), true
			}
		}
		return most, ok
	case unitContainer:
		return dockerUptimeDuration(u.C)
	case unitPod:
		if u.P.Metadata.Created.IsZero() || u.P.Summarize().Status != "Running" {
			return 0, false
		}
		return max(0, now.Sub(u.P.Metadata.Created)), true
	}
	if !u.Row.State.Status.Active() || u.Row.State.StartedAt.IsZero() {
		return 0, false
	}
	return max(0, now.Sub(u.Row.State.StartedAt)), true
}

func dockerUptimeDuration(c dockerapi.Container) (time.Duration, bool) {
	rest, ok := strings.CutPrefix(c.Status, "Up ")
	if !ok || c.State != "running" {
		return 0, false
	}
	if at := strings.Index(rest, " ("); at >= 0 {
		rest = rest[:at]
	}
	switch rest {
	case "Less than a second":
		return time.Second, true
	case "About a minute":
		return time.Minute, true
	case "About an hour":
		return time.Hour, true
	}
	nStr, unitStr, ok := strings.Cut(rest, " ")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(nStr)
	if err != nil || n < 0 {
		return 0, false
	}
	switch strings.TrimSuffix(unitStr, "s") {
	case "second":
		return time.Duration(n) * time.Second, true
	case "minute":
		return time.Duration(n) * time.Minute, true
	case "hour":
		return time.Duration(n) * time.Hour, true
	case "day":
		return time.Duration(n) * 24 * time.Hour, true
	case "week":
		return time.Duration(n) * 7 * 24 * time.Hour, true
	case "month":
		return time.Duration(n) * 30 * 24 * time.Hour, true
	case "year":
		return time.Duration(n) * 365 * 24 * time.Hour, true
	}
	return 0, false
}

// unitsQuery is what the Sandboxes page lists now: every sandbox, the
// engine's containers while it runs, and the cluster's pods while it
// does, those of one workload alone where one is set.
func (m *Model) unitsQuery(r ggui.Read) unitsQuery {
	sort := r.Get(m.UnitSort)
	q := unitsQuery{
		Rows:    r.Get(m.Rows),
		Exts:    r.Get(m.ExtRows),
		Scope:   r.Get(m.Scope),
		Query:   r.Get(m.Query),
		Status:  r.Get(m.SandboxStatus),
		Grouped: r.Get(m.GroupSources),
		Folded:  r.Get(m.SourceFolded),
		Sort:    sort,
		// A project's containers are under its row.
		Projects: true,
	}
	if r.Get(m.ContainersOpen) {
		q.Containers = r.Get(m.DockerContainers).Items
	}
	if r.Get(m.PodsOpen) {
		// For what each node counts: the pods are the Kubernetes page's.
		q.Pods = r.Get(m.Pods).Items
	}
	switch sort.Key {
	case UnitSortCPU, UnitSortMemory, UnitSortNetwork:
		q.SandboxUsage = r.Get(m.SandboxUsage)
		q.ContainerUsage = r.Get(m.ContainerUsage)
		q.PodUsage = r.Get(m.PodUsage)
	case UnitSortUptime:
		q.Now = r.Get(m.Now)
	}
	return q
}

// ToggleSource folds a source's rows away under its head, or back.
func (m *Model) ToggleSource(u ggui.UI, scope string) {
	setKeys(u, m.SourceFolded, !u.Peek(m.SourceFolded)[scope], scope)
}

// sandboxesPages are the pages the Sandboxes page stands for: itself, and
// while its sheet shows a container, the page that was on. What reads a
// page's containers reads them for both, as the one list shows them
// together.
func sandboxesPages(page string) bool {
	return page == PageSandboxes || page == PageContainers
}

// OpenUnit shows a row of the Sandboxes page in the sheet under the list.
// The page says what kind the sheet shows: a sandbox on the Sandboxes
// page, a container on Containers, which keeps what reads the chosen
// one's logs and usage as it was; Go opens the sheet for a container,
// which is no page of its own. A pod, which the Overview lists with
// them, opens among the Kubernetes page's.
func (m *Model) OpenUnit(u ggui.UI, key string) {
	switch {
	case strings.HasPrefix(key, unitHeadPrefix):
		m.ToggleSource(u, strings.TrimPrefix(key, unitHeadPrefix))
	case strings.HasPrefix(key, unitProjectPrefix):
		// A project folds under its row, as a source under its head.
		m.ToggleSource(u, key)
	case strings.HasPrefix(key, unitContainerPrefix):
		m.SelectContainer(u, strings.TrimPrefix(key, unitContainerPrefix))
		m.Go(u, PageContainers)
	case strings.HasPrefix(key, unitPodPrefix):
		m.OpenPod(u, strings.TrimPrefix(key, unitPodPrefix))
	case strings.HasPrefix(key, unitExtPrefix):
		m.OpenExtensionUnit(u, strings.TrimPrefix(key, unitExtPrefix))
	case strings.HasPrefix(key, unitSandboxPrefix):
		m.Select(u, strings.TrimPrefix(key, unitSandboxPrefix))
		u.Set(m.SheetOpen, true)
		m.raiseSheet(u)
		m.Go(u, PageSandboxes)
	}
}

// raiseSheet stands the sheet up from its head, where it was left there: a
// row is opened to be read.
func (m *Model) raiseSheet(u ggui.UI) {
	if u.Peek(m.SheetSize) == SheetPeek {
		u.Set(m.SheetSize, SheetHalf)
	}
}

// CloseSheet puts the sheet away and leaves the list.
func (m *Model) CloseSheet(u ggui.UI) {
	u.Set(m.SheetOpen, false)
	if u.Peek(m.Page) == PageContainers {
		u.Set(m.Page, PageSandboxes)
	}
}

// openUnit is the key of the row the sheet shows, "" while it is closed
// or what it showed is gone.
func (m *Model) openUnit(r ggui.Read) string {
	if !r.Get(m.SheetOpen) {
		return ""
	}
	switch r.Get(m.Page) {
	case PageContainers:
		if c := r.Get(m.Container); c.ID != "" {
			return unitContainerPrefix + c.ID
		}
	case PageSandboxes:
		id := r.Get(m.Selected)
		for _, s := range r.Get(m.Specs) {
			if s.ID == id {
				return unitSandboxPrefix + id
			}
		}
	}
	return ""
}

// ShowScope opens the Sandboxes page on one source's rows, all of them.
func (m *Model) ShowScope(u ggui.UI, scope string) {
	u.Set(m.Scope, scope)
	u.Set(m.Query, "")
	u.Set(m.SandboxStatus, "all")
	m.CloseSheet(u)
	m.Go(u, PageSandboxes)
}
