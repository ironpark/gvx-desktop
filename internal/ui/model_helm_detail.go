package ui

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

// The tabs of a release's details.
const (
	HelmTabOverview = iota
	HelmTabInstall
	HelmTabResources
	HelmTabValues
	HelmTabNotes
)

// HelmDetailState is what Helm recorded of the release that is opened, as
// far as it has been read.
type HelmDetailState struct {
	Key    string // the release it is of
	Loaded bool
	Err    string
	Detail kubeapi.HelmDetail
}

// helmLogTail is how many lines of the install job are read, and
// helmInstallHeight how tall the sheet is at least when it opens on an
// install.
const (
	helmLogTail       = 400
	helmInstallHeight = 460.0
)

// The stages of what k3s's helm-controller does with a release: it makes
// a Job for it, whose pod runs helm, again after a wait each time it fails.
const (
	helmDone     = iota // Helm has the release as it was asked for
	helmWaiting         // the Job has no pod yet
	helmStarting        // the pod is on its way up
	helmRunning         // helm runs
	helmRetrying        // helm failed, and runs again after a wait
	helmRemoving        // the release is uninstalled
)

// helmProgress is where a release's install is: its stage, the pod that
// does it, how many times helm has run in it, and what the pod waits for.
type helmProgress struct {
	Stage   int
	Pod     string // the pod's key, "" with none
	Attempt int
	Why     string
}

// helmJobPod is the pod of a release's install Job, the newest of them.
func helmJobPod(rel kubeapi.HelmRelease, pods []kubeapi.Pod) (kubeapi.Pod, bool) {
	var found kubeapi.Pod
	ok := false
	if rel.JobName == "" {
		return found, false
	}
	for _, p := range pods {
		o, owned := p.Workload()
		if !owned || o.Kind != kubeapi.KindJob || o.Name != rel.JobName || p.Namespace() != rel.ChartNamespace {
			continue
		}
		if !ok || p.Metadata.Created.After(found.Metadata.Created) {
			found, ok = p, true
		}
	}
	return found, ok
}

// helmProgressOf reads where a release's install is from the release and
// the cluster's pods.
func helmProgressOf(rel kubeapi.HelmRelease, pods []kubeapi.Pod) helmProgress {
	if rel.Status == "uninstalling" {
		return helmProgress{Stage: helmRemoving}
	}
	pod, ok := helmJobPod(rel, pods)
	if !ok {
		if !rel.ManagedByK3s || rel.Status == "deployed" || rel.Status == "failed" || rel.Status == "superseded" {
			return helmProgress{Stage: helmDone}
		}
		return helmProgress{Stage: helmWaiting}
	}
	pr := helmProgress{Pod: pod.Key(), Attempt: 1}
	if pod.Status.Phase == "Succeeded" {
		pr.Stage = helmDone
		return pr
	}
	if len(pod.Status.Containers) == 0 {
		pr.Stage, pr.Why = helmStarting, pod.Message()
		return pr
	}
	c := pod.Status.Containers[0]
	pr.Attempt = c.Restarts + 1
	failed := c.Restarts > 0 || c.Last.Terminated != nil && c.Last.Terminated.ExitCode != 0
	switch {
	case c.State.Running != nil:
		pr.Stage = helmRunning
	case c.State.Terminated != nil && c.State.Terminated.ExitCode == 0:
		pr.Stage = helmDone
	case failed || c.State.Terminated != nil || pod.Status.Phase == "Failed":
		pr.Stage = helmRetrying
		pr.Attempt = max(c.Restarts, 1)
	default:
		pr.Stage = helmStarting
		if w := c.State.Waiting; w != nil {
			pr.Why = w.Reason
		}
	}
	return pr
}

// helmChanging reports whether a release is on its way somewhere.
func helmChanging(rel kubeapi.HelmRelease, pr helmProgress) bool {
	switch pr.Stage {
	case helmWaiting, helmStarting, helmRunning, helmRemoving:
		return true
	case helmRetrying:
		return false
	}
	return strings.HasPrefix(rel.Status, "pending-") || rel.Status == "installing"
}

// helmStatusText is a release's state in a word or two: what Helm says of
// it, or while its install fails that it does and how often it has.
func helmStatusText(rel kubeapi.HelmRelease, pr helmProgress) string {
	switch pr.Stage {
	case helmRetrying:
		return trn(pr.Attempt, "failing · %d try", "failing · %d tries")
	case helmRemoving:
		return tr("uninstalling")
	case helmWaiting, helmStarting, helmRunning:
		if rel.Revision > 0 {
			return tr("upgrading")
		}
		return tr("installing")
	}
	if rel.Status == "" {
		return "—"
	}
	return rel.Status
}

// helmProblem is what went wrong in an install, read from what helm
// wrote: its error, and what it means when that is known here.
type helmProblem struct {
	Error string // helm's own line, "" when it wrote none
	// OldKube says the cluster's Kubernetes is too old for the chart, and
	// Needs the version it needs when the error tells, as "1.32".
	OldKube bool
	Needs   string
	// Says is what the chart itself says of values it will not render
	// with, and Missing the values it names, as "certmanager-issuer.email".
	// A chart says so of a value it requires, and helm of values that do
	// not match the chart's schema.
	Says    string
	Missing []string
}

var (
	helmKubeVersionRE = regexp.MustCompile(`chart requires kubeVersion: (\S+) which is incompatible with Kubernetes`)
	// What a template's required or fail wrote, past where it was called.
	helmTemplateSaysRE = regexp.MustCompile(`execution error at \([^)]*\): (.+)`)
	// A value as a chart's words name it: after .Values, after a word that
	// asks for it, or as --set takes it.
	helmValuesPathRE = regexp.MustCompile(`\.Values\.([A-Za-z][\w-]*(?:\.[A-Za-z][\w-]*)*)`)
	helmAskedPathRE  = regexp.MustCompile("(?i)\\b(?:set|provide|specify|define|configure)\\s+(?:the\\s+)?(?:value\\s+)?(?:(?:for|of)\\s+)?[`'\"]?([A-Za-z][\\w-]*(?:\\.[A-Za-z][\\w-]*)+)")
	helmSetPathRE    = regexp.MustCompile(`--set(?:-string)?[ =]([A-Za-z][\w-]*(?:\.[A-Za-z][\w-]*)*)=`)
	// What helm says of values against a chart's schema, as it did up to
	// 3.17 and as it does since.
	helmSchemaRequiredRE = regexp.MustCompile(`^- (\(root\)|[\w.-]+): ([\w-]+) is required`)
	helmSchemaMissingRE  = regexp.MustCompile(`^- at '([^']*)': missing propert(?:y|ies) (.+)`)
	helmQuotedRE         = regexp.MustCompile(`'([^']+)'`)
)

// helmMissingValues reads the values a chart's own words ask for.
func helmMissingValues(says string) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimPrefix(p, "Values.")
		switch strings.ToLower(p) {
		case "", "e.g", "i.e":
			return
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, re := range []*regexp.Regexp{helmValuesPathRE, helmAskedPathRE, helmSetPathRE} {
		for _, m := range re.FindAllStringSubmatch(says, -1) {
			add(m[1])
		}
	}
	return out
}

// helmSchemaProblem reads what helm wrote of values that do not match a
// chart's schema: its lines, and the values they say are missing.
func helmSchemaProblem(lines []string) (says string, missing []string) {
	var told []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "- ") {
			continue
		}
		told = append(told, strings.TrimPrefix(l, "- "))
		under := func(at, name string) string {
			if at == "" {
				return name
			}
			return at + "." + name
		}
		if m := helmSchemaRequiredRE.FindStringSubmatch(l); m != nil {
			at := m[1]
			if at == "(root)" {
				at = ""
			}
			missing = append(missing, under(at, m[2]))
		} else if m := helmSchemaMissingRE.FindStringSubmatch(l); m != nil {
			at := strings.ReplaceAll(strings.Trim(m[1], "/"), "/", ".")
			for _, q := range helmQuotedRE.FindAllStringSubmatch(m[2], -1) {
				missing = append(missing, under(at, q[1]))
			}
		}
	}
	if len(told) > 4 {
		told = append(told[:4], "…")
	}
	return strings.Join(told, "\n"), missing
}

// helmProblemOf reads the last failure in the lines an install wrote.
func helmProblemOf(lines []string) helmProblem {
	var p helmProblem
	last := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "Error: ") {
			last = i
		}
	}
	if last < 0 {
		return p
	}
	p.Error = strings.TrimPrefix(strings.TrimSpace(lines[last]), "Error: ")
	// What follows the error says more of it, to the run's end.
	rest := strings.Join(lines[last:], "\n")
	switch {
	case strings.Contains(rest, "undeclared reference to 'format'"):
		// The CEL format library that CRD validation rules name is in
		// Kubernetes from 1.32 on.
		p.OldKube, p.Needs = true, "1.32"
	case strings.Contains(rest, "x-kubernetes-validations") && strings.Contains(rest, "undeclared reference to"):
		p.OldKube = true
	case helmKubeVersionRE.MatchString(rest):
		p.OldKube = true
		p.Needs = strings.TrimLeft(helmKubeVersionRE.FindStringSubmatch(rest)[1], "<>=~^ ")
	case strings.Contains(p.Error, "values don't meet the specifications of the schema"):
		p.Says, p.Missing = helmSchemaProblem(lines[last+1:])
	case helmTemplateSaysRE.MatchString(p.Error):
		p.Says = strings.TrimSpace(helmTemplateSaysRE.FindStringSubmatch(p.Error)[1])
		p.Missing = helmMissingValues(p.Says)
	}
	return p
}

// chosenHelm is the release that is opened, as it is listed now.
func chosenHelm(list []kubeapi.HelmRelease, key string) (kubeapi.HelmRelease, bool) {
	for _, r := range list {
		if key != "" && r.Key() == key {
			return r, true
		}
	}
	return kubeapi.HelmRelease{}, false
}

// helmOpen reports whether a release's details show.
func (m *Model) helmOpen(r ggui.Read) bool {
	if r.Get(m.Page) != PageHelm {
		return false
	}
	_, ok := chosenHelm(r.Get(m.HelmReleases).Items, r.Get(m.HelmOpen))
	return ok
}

// OpenHelmRelease opens a release's details: on what its install does
// while it is on its way or fails, and on what Helm has of it otherwise.
func (m *Model) OpenHelmRelease(u ggui.UI, rel kubeapi.HelmRelease) {
	key := rel.Key()
	if u.Peek(m.HelmOpen) != key {
		u.Set(m.HelmDetail, HelmDetailState{Key: key})
		u.Set(m.HelmLog, ContainerLogs{})
		tab := HelmTabOverview
		if pr := helmProgressOf(rel, u.Peek(m.Pods).Items); pr.Stage != helmDone {
			tab = HelmTabInstall
		}
		u.Set(m.HelmTab, tab)
	}
	u.Set(m.HelmOpen, key)
	m.raiseSheet(u)
	// An install has its steps, what went wrong and what helm wrote to
	// show: the sheet rises to have room for the lines.
	if u.Peek(m.HelmTab) == HelmTabInstall && u.Peek(m.SheetHeight) < helmInstallHeight {
		u.Set(m.SheetHeight, helmInstallHeight)
	}
	m.Go(u, PageHelm)
	m.LoadHelmDetail(u)
	m.LoadHelmLog(u)
}

// CloseHelmRelease puts a release's details away.
func (m *Model) CloseHelmRelease(u ggui.UI) { u.Set(m.HelmOpen, "") }

// LoadHelmDetail reads what Helm recorded of the release that is opened.
func (m *Model) LoadHelmDetail(u ggui.UI) {
	if m.Offline {
		return
	}
	rel, ok := chosenHelm(u.Peek(m.HelmReleases).Items, u.Peek(m.HelmOpen))
	if !ok {
		return
	}
	if m.helmDetailLoading {
		m.helmDetailAgain = true
		return
	}
	m.helmDetailLoading = true
	key := rel.Key()
	file := m.activeKubeconfig()
	var d kubeapi.HelmDetail
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		d, err = c.HelmReleaseDetail(ctx, rel.Namespace, rel.Name)
		return err
	}, func(u ggui.UI, err error) {
		m.helmDetailLoading = false
		if m.helmDetailAgain {
			m.helmDetailAgain = false
			m.LoadHelmDetail(u)
			return
		}
		if u.Peek(m.HelmOpen) != key {
			return
		}
		st := HelmDetailState{Key: key, Loaded: true, Detail: d}
		if err != nil {
			st.Err = err.Error()
		}
		u.Set(m.HelmDetail, st)
	})
}

// LoadHelmLog reads what the opened release's install job wrote: the run
// that is on, or while helm waits to run again the one that failed.
func (m *Model) LoadHelmLog(u ggui.UI) {
	if m.Offline {
		return
	}
	rel, ok := chosenHelm(u.Peek(m.HelmReleases).Items, u.Peek(m.HelmOpen))
	if !ok {
		return
	}
	pod, ok := helmJobPod(rel, u.Peek(m.Pods).Items)
	if !ok || len(pod.Spec.Containers) == 0 {
		// Nothing wrote anything yet, or the job's pod is gone: what was
		// read of it stays.
		if cur := u.Peek(m.HelmLog); cur.ID == "" {
			u.Set(m.HelmLog, ContainerLogs{ID: rel.Key(), Loaded: true})
		}
		return
	}
	if m.helmLogLoading {
		return
	}
	m.helmLogLoading = true
	ctr := pod.Spec.Containers[0].Name
	// A container that waits to start again has written nothing in this
	// run: the last one says why it waits.
	previous := false
	if st, ok := pod.ContainerStatus(ctr); ok {
		previous = st.State.Running == nil && st.State.Terminated == nil && st.Restarts > 0
	}
	key := rel.Key()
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
		lines, err = c.LogsWithOptions(ctx, pod.Namespace(), pod.Name(), ctr, kubeapi.LogOptions{Tail: helmLogTail, Previous: previous})
		if err != nil && previous {
			// The run before is not kept: what there is of this one.
			lines, err = c.LogsWithOptions(ctx, pod.Namespace(), pod.Name(), ctr, kubeapi.LogOptions{Tail: helmLogTail})
		}
		return err
	}, func(u ggui.UI, err error) {
		m.helmLogLoading = false
		if u.Peek(m.HelmOpen) != key {
			return
		}
		cur := u.Peek(m.HelmLog)
		if err != nil {
			// A pod that is starting has no log to read: the lines of the
			// run before stay until it has.
			if !cur.Loaded {
				u.Set(m.HelmLog, ContainerLogs{ID: key, Loaded: true})
			}
			return
		}
		if len(lines) == 0 && len(cur.Lines) > 0 {
			return
		}
		u.Set(m.HelmLog, ContainerLogs{ID: key, Lines: podLogLines(lines), Loaded: true})
	})
}

// followHelm keeps the opened release's details as the cluster has them:
// its record when Helm writes a new one, and while its install is on what
// the install writes.
func (m *Model) followHelm() {
	if m.Offline {
		return
	}
	type seen struct {
		key, status string
		rev         int
	}
	record := ggui.Derived(func(r ggui.Read) seen {
		if !m.helmOpen(r) {
			return seen{}
		}
		rel, _ := chosenHelm(r.Get(m.HelmReleases).Items, r.Get(m.HelmOpen))
		return seen{rel.Key(), rel.Status, rel.Revision}
	})
	m.watch(record, func(u ggui.UI, s seen) ggui.Cleanup {
		if s.key != "" {
			m.LoadHelmDetail(u)
		}
		return nil
	})
	// The pods are listed again and again while the page shows: each
	// listing is a time to read the install's lines again.
	type run struct {
		key string
		pr  helmProgress
	}
	install := ggui.Derived(func(r ggui.Read) run {
		if !m.helmOpen(r) || r.Get(m.HelmTab) != HelmTabInstall {
			return run{}
		}
		rel, _ := chosenHelm(r.Get(m.HelmReleases).Items, r.Get(m.HelmOpen))
		return run{rel.Key(), helmProgressOf(rel, r.Get(m.Pods).Items)}
	})
	m.watch(install, func(u ggui.UI, r run) ggui.Cleanup {
		if r.key != "" {
			m.LoadHelmLog(u)
		}
		return nil
	})
	m.helmInstallShown = func(u ggui.UI) bool {
		r := u.Peek(install)
		return r.key != "" && r.pr.Stage != helmDone
	}
}

// tickHelm reads the lines of an install that is on again: the pods' poll
// calls it, as often as it lists them.
func (m *Model) tickHelm(u ggui.UI) {
	if m.helmInstallShown != nil && m.helmInstallShown(u) {
		m.LoadHelmLog(u)
	}
}
