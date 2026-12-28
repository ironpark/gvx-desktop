package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// ContainersAccess is whether the Docker pages can be used: their containers
// are the sandbox engine's, which answers once it has opened.
type ContainersAccess int

// They count as the stages of an engine do (engine_pages.go).
const (
	ContainersOpen     ContainersAccess = engineOpen     // the engine is open
	ContainersStarting ContainersAccess = engineStarting // the engine is opening
)

// Reason says why the pages cannot be used, or nothing when they can.
func (a ContainersAccess) Reason() string {
	if a == ContainersStarting {
		return tr("The Docker Engine is starting")
	}
	return ""
}

// chosenContainer is the container with id, or the first when none has it.
func chosenContainer(list []dockerapi.Container, id string) dockerapi.Container {
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	if len(list) > 0 {
		return list[0]
	}
	return dockerapi.Container{}
}

// filterContainers keeps the containers whose name, image, ID or Compose
// project has q in it, in either case.
func filterContainers(list []dockerapi.Container, q string) []dockerapi.Container {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return list
	}
	var out []dockerapi.Container
	for _, c := range list {
		if strings.Contains(strings.ToLower(c.Name()+" "+c.Image+" "+c.ShortID()+" "+c.Project()), q) {
			out = append(out, c)
		}
	}
	return out
}

// filterContainersByStatus narrows list to all, running, or stopped containers
// matching the Sandboxes page status filter.
func filterContainersByStatus(list []dockerapi.Container, status string) []dockerapi.Container {
	if status != "running" && status != "stopped" {
		return list
	}
	var out []dockerapi.Container
	for _, c := range list {
		running := c.State == "running" || c.State == "restarting" || c.State == "paused"
		if status == "running" && !running {
			continue
		}
		if status == "stopped" && running {
			continue
		}
		out = append(out, c)
	}
	return out
}

// containerRow is a row of the containers' table: a container, or the
// head of a Compose project, which its containers follow unless it is
// folded.
type containerRow struct {
	Project string // the head's project
	Head    bool
	C       dockerapi.Container   // the row's container, for one that is not a head
	Members []dockerapi.Container // the head's: every container of its project
	Folded  bool                  // the head's: its containers are hidden
}

// composeKey is the key of a project's head: no container's ID has a colon.
func composeKey(project string) string { return "compose:" + project }

// key is what the table keys the row by: its container's ID, or its
// project's composeKey.
func (r containerRow) key() string {
	if r.Head {
		return composeKey(r.Project)
	}
	return r.C.ID
}

// name is the row as a screen reader names it.
func (r containerRow) name() string {
	if r.Head {
		return tr("Compose project %s", r.Project)
	}
	return r.C.Name()
}

// containerRows lays the containers q leaves out as the table shows them:
// those of no Compose project first, as the engine lists them, then each
// project in the order of its name, its head followed by those of its
// containers q leaves unless it is folded. A project shows while any of
// its containers is left; its head counts all of them.
func containerRows(list []dockerapi.Container, q string, folded map[string]bool) []containerRow {
	return containerRowsFiltered(list, "all", q, folded)
}

// containerRowsFiltered is containerRows with an additional status filter
// ("all", "running", "stopped"). Compose project heads always retain every
// container of the project from all so counts and bulk actions stay accurate,
// and projects automatically unfold while a search query is active.
func containerRowsFiltered(all []dockerapi.Container, status, q string, folded map[string]bool) []containerRow {
	var out, grouped []containerRow
	members := map[string][]dockerapi.Container{}
	for _, c := range all {
		if p := c.Project(); p != "" {
			members[p] = append(members[p], c)
		}
	}
	searching := strings.TrimSpace(q) != ""
	shown := map[string][]dockerapi.Container{}
	for _, c := range filterContainers(filterContainersByStatus(all, status), q) {
		p := c.Project()
		if p == "" {
			out = append(out, containerRow{C: c})
			continue
		}
		shown[p] = append(shown[p], c)
	}
	for _, p := range slices.Sorted(maps.Keys(shown)) {
		isFolded := folded[p] && !searching
		grouped = append(grouped, containerRow{Project: p, Head: true, Members: members[p], Folded: isFolded})
		if isFolded {
			continue
		}
		for _, c := range shown[p] {
			grouped = append(grouped, containerRow{Project: p, C: c})
		}
	}
	return append(out, grouped...)
}

// projectCounts counts a project's running containers and all of them.
func projectCounts(members []dockerapi.Container) (running, total int) {
	for _, c := range members {
		if c.State == "running" {
			running++
		}
	}
	return running, len(members)
}

// projectTargets are the containers of a project an action on it acts on:
// start those that are not running (including paused, which are unpaused),
// stop those that are running or paused, and restart or remove all of them,
// as docker compose does.
func projectTargets(action string, members []dockerapi.Container) []dockerapi.Container {
	var out []dockerapi.Container
	for _, c := range members {
		running := c.State == "running" || c.State == "restarting"
		switch {
		case action == "start" && !running && c.State != "removing",
			action == "stop" && (running || c.State == "paused"),
			action == "restart", action == "remove":
			out = append(out, c)
		}
	}
	return out
}

// ProjectAction runs start, stop, restart or remove on the containers of
// a Compose project, all at once, and says which failed.
func (m *Model) ProjectAction(u ggui.UI, action, project string, members []dockerapi.Container) {
	targets := projectTargets(action, members)
	busyKey := "proj:" + project
	if len(targets) == 0 || m.Offline || m.isBusy(busyKey) {
		return
	}
	m.setBusy(u, busyKey, true)
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	m.async(func(ctx context.Context) error {
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		var mu sync.Mutex
		var wg sync.WaitGroup
		var errs []error
		for _, t := range targets {
			wg.Go(func() {
				act := action
				if act == "start" && t.State == "paused" {
					act = "unpause"
				}
				if err := dockerDo(ctx, c, act, t.ID); err != nil && imageDownloads(ctx, c, t.ID) {
					return
				} else if err != nil {
					mu.Lock()
					errs = append(errs, fmt.Errorf("%s: %w", t.Name(), err))
					mu.Unlock()
				} else if act == "unpause" {
					m.drainContainerSweeps(ctx, c, t.ID)
				}
			})
		}
		wg.Wait()
		return errors.Join(errs...)
	}, func(u ggui.UI, err error) {
		m.setBusy(u, busyKey, false)
		if err != nil {
			m.toastError(u, projectActionErrorTitle(action, project), err)
		}
		m.LoadDocker(u)
		if u.Peek(m.Page) == PageContainers && u.Peek(m.Container).Project() == project {
			m.LoadContainerLogs(u)
		}
	})
}

func projectActionErrorTitle(action, project string) string {
	switch action {
	case "start":
		return tr("Could not start project %s", project)
	case "stop":
		return tr("Could not stop project %s", project)
	case "restart":
		return tr("Could not restart project %s", project)
	case "remove":
		return tr("Could not remove project %s", project)
	}
	return tr("Could not update project %s", project)
}

// AskRemoveProject confirms and removes the containers of a Compose
// project.
func (m *Model) AskRemoveProject(u ggui.UI, project string, members []dockerapi.Container) {
	m.Confirm(u, tr("Remove project %s?", project),
		trn(len(members), "Its %d container is stopped and removed from the engine. Its volumes, networks and images stay.",
			"Its %d containers are stopped and removed from the engine. Its volumes, networks and images stay."),
		tr("Remove containers"), func(u ggui.UI) { m.ProjectAction(u, "remove", project, members) })
}

// SelectContainer shows a container in the details under the table.
func (m *Model) SelectContainer(u ggui.UI, id string) {
	if u.Peek(m.SelectedContainer) == id {
		return
	}
	u.Set(m.SelectedContainer, id)
}

// ShowContainer opens the Containers page on a container and detail tab,
// clearing active filters so the target container is visible.
func (m *Model) ShowContainer(u ggui.UI, id string, tab int) {
	u.Set(m.Scope, ScopeAll)
	u.Set(m.Query, "")
	u.Set(m.SandboxStatus, "all")
	m.SelectContainer(u, id)
	u.Set(m.ContainerDetail, tab)
	m.Go(u, PageContainers)
}

// ShowContainerLogs opens the Containers page on a container's logs.
func (m *Model) ShowContainerLogs(u ggui.UI, id string) {
	m.ShowContainer(u, id, 0)
}

// ContainerLogs are the last lines a container wrote.
type ContainerLogs struct {
	ID     string // the container they are of
	Lines  []sandbox.LogLine
	Err    string
	Loaded bool
}

// Equal makes ContainerLogs comparable for signals: lines are numbered by
// their time, so the same ends hold the same lines.
func (l ContainerLogs) Equal(o ContainerLogs) bool {
	if l.ID != o.ID || l.Err != o.Err || l.Loaded != o.Loaded || len(l.Lines) != len(o.Lines) {
		return false
	}
	n := len(l.Lines)
	return n == 0 || l.Lines[0].Seq == o.Lines[0].Seq && l.Lines[n-1].Seq == o.Lines[n-1].Seq
}

// containerLogTail is how many of its last lines a container's logs show.
const containerLogTail = 500

// containerLogLines makes the engine's lines into the log viewer's.
func containerLogLines(lines []dockerapi.LogLine) []sandbox.LogLine {
	return timedLines(len(lines), func(i int) (time.Time, string, bool) { return lines[i].Time, lines[i].Text, lines[i].Stderr })
}

// timedLines makes n lines an engine read, each its time, text and
// whether it came from stderr, into the log viewer's. Each is numbered by
// its time, in nanoseconds, and one past the line before it when that is
// no later: a line keeps its number as the lines before it fall out of
// the tail.
func timedLines(n int, line func(i int) (time.Time, string, bool)) []sandbox.LogLine {
	out := make([]sandbox.LogLine, n)
	var last int64
	for i := range n {
		at, text, stderr := line(i)
		seq := at.UnixNano()
		if at.IsZero() || seq <= last {
			seq = last + 1
		}
		last = seq
		stream := sandbox.Stdout
		if stderr {
			stream = sandbox.Stderr
		}
		out[i] = sandbox.LogLine{Seq: seq, Time: at.Local(), Stream: stream, Text: text}
	}
	return out
}

// LoadContainerLogs reads the last lines of the chosen container. Asked for
// while a reading runs, it reads them again after it.
func (m *Model) LoadContainerLogs(u ggui.UI) {
	if m.Offline {
		return // the lines shown are made up
	}
	ctr := u.Peek(m.Container)
	if ctr.ID == "" || u.Peek(m.ContainersAccess) != ContainersOpen {
		u.Set(m.ContainerLogs, ContainerLogs{})
		return
	}
	if m.logsLoading {
		m.logsAgain = true
		return
	}
	m.logsLoading = true
	if u.Peek(m.ContainerLogs).ID != ctr.ID {
		u.Set(m.ContainerLogs, ContainerLogs{ID: ctr.ID})
	}
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	var lines []dockerapi.LogLine
	m.async(func(ctx context.Context) error {
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		lines, err = c.Logs(ctx, ctr.ID, containerLogTail)
		return err
	}, func(u ggui.UI, err error) {
		m.logsLoading = false
		if m.logsAgain {
			m.logsAgain = false
			m.LoadContainerLogs(u)
			return
		}
		if u.Peek(m.Container).ID != ctr.ID {
			return
		}
		l := ContainerLogs{ID: ctr.ID, Lines: containerLogLines(lines), Loaded: true}
		if err != nil {
			l.Err = err.Error()
		}
		u.Set(m.ContainerLogs, l)
	})
}

// followsContainerLogs reports whether the chosen container's logs are on
// screen, and are to be read as often as the containers are.
func (m *Model) followsContainerLogs(r ggui.Read) bool {
	return r.Get(m.Page) == PageContainers && r.Get(m.ContainerDetail) == 0 && r.Get(m.Container).ID != ""
}
