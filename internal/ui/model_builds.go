package ui

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/buildhist"
	"github.com/ironpark/gvx-desktop/internal/engine"
)

// The builds the app's builder ran are read from the builder itself: the
// BuildKit daemon keeps a record of each with its steps, its output and its
// trace. It runs only while something builds, so what was read of it is
// kept on disk and shows while it is stopped.

// BuildDetail is what the details sheet shows of the open build.
type BuildDetail struct {
	Ref     string
	Loading bool
	// Idle says the build was not read yet and the builder, which holds
	// it, does not run.
	Idle bool
	Err  string
	// Live says the build runs and Detail is its progress so far.
	Live   bool
	Has    bool
	Detail buildhist.Detail
}

// The tabs of a build's details.
const (
	BuildInfo = iota
	BuildLogs
	BuildTrace
	BuildSource
	BuildPast
)

// buildsState is the Builds page's part of the model.
type buildsState struct {
	// Builds are the builds known of, the newest first; BuildsLive says
	// they follow the builder now, and are not only what was kept of it.
	Builds     *ggui.StateValue[[]buildhist.Record]
	BuildsLive *ggui.StateValue[bool]
	BuildsErr  *ggui.StateValue[string]
	// BuilderWaking says the builder is being started to read its history.
	BuilderWaking *ggui.StateValue[bool]
	ActiveBuilds  *ggui.DerivedValue[int]

	BuildsActive *ggui.StateValue[bool] // the list shows running builds only
	// BuildsGrouped puts the builds one Compose run made under one head,
	// and BuildFolded are the heads whose builds are folded away.
	BuildsGrouped *ggui.StateValue[bool]
	BuildFolded   *ggui.StateValue[map[string]bool]
	BuildQuery    *ggui.StateValue[string]

	// The open build, by its ref, and what its details show.
	BuildOpen   *ggui.StateValue[string]
	BuildDetail *ggui.StateValue[BuildDetail]
	BuildTab    *ggui.StateValue[int]
	BuildPlain  *ggui.StateValue[bool]            // its output as one text
	StepOpen    *ggui.StateValue[map[string]bool] // the steps whose output shows
	BuildSpan   *ggui.StateValue[string]          // the chosen span of its trace
	SpanFolded  *ggui.StateValue[map[string]bool]
	SpanQuery   *ggui.StateValue[string]

	buildCache buildhist.Cache
	// buildDetails are details given to the model, as a demo's: they stand
	// in for the builder's.
	buildDetails map[string]buildhist.Detail
	buildFollow  context.CancelFunc // of what follows the builder; UI thread
	buildWatch   context.CancelFunc // of what reads the open build
	buildLoad    int                // counts loads: a late one is dropped

	buildSave struct {
		sync.Mutex
		busy    bool
		pending *[]buildhist.Record
	}
}

// builderDialer is how the model reaches the builder's daemon. The engine
// has it; a stand-in for the engine need not.
type builderDialer interface {
	DialBuilderRunning(ctx context.Context) (net.Conn, error)
	DialBuilder(ctx context.Context) (net.Conn, error)
}

func buildsEqual(a, b []buildhist.Record) bool { return slices.EqualFunc(a, b, buildhist.Record.Same) }

func (m *Model) initBuilds(dataDir string) {
	m.buildCache = buildhist.Cache{Dir: filepath.Join(dataDir, "builds")}
	m.Builds = ggui.State(m.buildCache.Records()).WithEqual(buildsEqual)
	m.BuildsLive = ggui.State(false)
	m.BuildsErr = ggui.State("")
	m.BuilderWaking = ggui.State(false)
	m.ActiveBuilds = ggui.Map(m.Builds, func(recs []buildhist.Record) int {
		n := 0
		for _, r := range recs {
			if r.State() == buildhist.Running {
				n++
			}
		}
		return n
	})
	m.BuildsActive = ggui.State(false)
	m.BuildsGrouped = ggui.State(true)
	m.BuildFolded = ggui.State(map[string]bool{}).WithEqual(nil)
	m.BuildQuery = ggui.State("")
	m.BuildOpen = ggui.State("")
	m.BuildDetail = ggui.State(BuildDetail{}).WithEqual(nil)
	m.BuildTab = ggui.State(BuildInfo)
	m.BuildPlain = ggui.State(false)
	m.StepOpen = ggui.State(map[string]bool{}).WithEqual(nil)
	m.BuildSpan = ggui.State("")
	m.SpanFolded = ggui.State(map[string]bool{}).WithEqual(nil)
	m.SpanQuery = ggui.State("")
}

// builder is the way to the builder's daemon, where there is one.
func (m *Model) builder() (builderDialer, bool) {
	if m.Offline || m.sandboxEngine == nil {
		return nil, false
	}
	d, ok := m.sandboxEngine.(builderDialer)
	return d, ok
}

// HasBuilder reports whether the app runs a builder whose builds it can
// show: it does with its own engine.
func (m *Model) HasBuilder() bool {
	if len(m.buildDetails) > 0 {
		return true
	}
	_, ok := m.builder()
	return ok
}

// SetBuilds gives the model builds and their details to show in place of
// the builder's, for a demo or a test.
func (m *Model) SetBuilds(u ggui.UI, recs []buildhist.Record, details map[string]buildhist.Detail) {
	buildhist.SortRecords(recs)
	m.buildDetails = details
	u.Set(m.Builds, recs)
}

// buildRecord is the build with the ref, if it is known of.
func (m *Model) buildRecord(ref string) (buildhist.Record, bool) {
	for _, r := range snapshot(m.Builds) {
		if r.Ref == ref {
			return r, true
		}
	}
	return buildhist.Record{}, false
}

// followBuilds starts following the builder's history while the builder
// runs. It is called on the UI thread whenever the builder's state is
// read, and does nothing where it follows already.
func (m *Model) followBuilds(u ggui.UI) {
	d, ok := m.builder()
	if !ok || m.buildFollow != nil || u.Peek(m.BuilderState).Status != engine.BuilderRunning {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.buildFollow = cancel
	client := buildhist.NewClient(d.DialBuilderRunning)
	go func() {
		defer client.Close()
		recs, err := client.History(ctx)
		if err == nil {
			m.post(func(u ggui.UI) {
				m.setBuilds(u, recs)
				u.Set(m.BuildsLive, true)
				u.Set(m.BuildsErr, "")
				// What the sheet waited for the builder to show.
				if d := u.Peek(m.BuildDetail); d.Idle || d.Err != "" {
					m.loadBuild(u, d.Ref)
				}
			})
			go m.keepBuildDetails(ctx, client, recs)
			err = client.Listen(ctx, func(ev buildhist.Event) {
				m.post(func(u ggui.UI) { m.buildEvent(u, ev) })
				if ev.Type == buildhist.EventComplete {
					go m.keepBuildDetails(ctx, client, []buildhist.Record{ev.Record})
				}
			})
		}
		m.post(func(u ggui.UI) {
			cancel()
			m.buildFollow = nil
			u.Set(m.BuildsLive, false)
			if u.Peek(m.BuilderState).Status != engine.BuilderRunning || ctx.Err() != nil {
				// The builder stopped, which ends what follows it.
				u.Set(m.BuildsErr, "")
				return
			}
			if err != nil {
				u.Set(m.BuildsErr, err.Error())
			}
			// It runs and the stream ended: follow it again, in a while.
			time.AfterFunc(3*time.Second, func() { m.post(m.followBuilds) })
		})
	}()
}

// stopFollowingBuilds ends what follows the builder.
func (m *Model) stopFollowingBuilds() {
	if m.buildFollow != nil {
		m.buildFollow()
	}
	m.stopBuildWatch()
}

// keepBuildDetails reads and keeps the details of the builds that ended
// and have none kept, so that they show when the builder has stopped.
func (m *Model) keepBuildDetails(ctx context.Context, client *buildhist.Client, recs []buildhist.Record) {
	for _, r := range recs {
		if ctx.Err() != nil {
			return
		}
		if r.State() == buildhist.Running {
			continue
		}
		if _, ok := m.buildCache.Detail(r); ok {
			continue
		}
		one, cancel := context.WithTimeout(ctx, time.Minute)
		d, err := client.Detail(one, r)
		cancel()
		if err == nil {
			_ = m.buildCache.SaveDetail(d)
		}
	}
}

// setBuilds takes the builder's list of its builds as the one to show and
// to keep.
func (m *Model) setBuilds(u ggui.UI, recs []buildhist.Record) {
	buildhist.SortRecords(recs)
	u.Set(m.Builds, recs)
	m.saveBuilds(recs)
	if ref := u.Peek(m.BuildOpen); ref != "" {
		if _, ok := m.buildRecord(ref); !ok {
			m.CloseBuild(u)
		}
	}
}

// saveBuilds keeps the list on disk, off the UI thread: the last list
// given is the one kept.
func (m *Model) saveBuilds(recs []buildhist.Record) {
	s := &m.buildSave
	s.Lock()
	s.pending = &recs
	busy := s.busy
	s.busy = true
	s.Unlock()
	if busy {
		return
	}
	go func() {
		for {
			s.Lock()
			next := s.pending
			s.pending = nil
			if next == nil {
				s.busy = false
				s.Unlock()
				return
			}
			s.Unlock()
			_ = m.buildCache.SaveRecords(*next)
		}
	}()
}

// buildEvent takes in what the builder says of one build: that it
// started, ended, or left the history.
func (m *Model) buildEvent(u ggui.UI, ev buildhist.Event) {
	recs := slices.Clone(u.Peek(m.Builds))
	at := slices.IndexFunc(recs, func(r buildhist.Record) bool { return r.Ref == ev.Record.Ref })
	if ev.Type == buildhist.EventDeleted {
		if at < 0 {
			return
		}
		m.setBuilds(u, slices.Delete(recs, at, at+1))
		return
	}
	if at >= 0 {
		if recs[at].Same(ev.Record) {
			return
		}
		recs[at] = ev.Record
	} else {
		recs = append(recs, ev.Record)
	}
	m.setBuilds(u, recs)
	// The open build ended: its progress gives way to all there is of it.
	if ev.Type == buildhist.EventComplete && ev.Record.Ref == u.Peek(m.BuildOpen) {
		m.loadBuild(u, ev.Record.Ref)
	}
}

// OpenBuild shows a build's details under the list.
func (m *Model) OpenBuild(u ggui.UI, ref string) {
	if ref == "" {
		return
	}
	if u.Peek(m.BuildOpen) != ref {
		u.Set(m.BuildSpan, "")
		u.Set(m.SpanFolded, map[string]bool{})
		u.Set(m.SpanQuery, "")
		u.Set(m.StepOpen, map[string]bool{})
		u.Set(m.BuildOpen, ref)
		m.loadBuild(u, ref)
	}
	m.raiseSheet(u)
}

// CloseBuild takes the open build's details down.
func (m *Model) CloseBuild(u ggui.UI) {
	m.stopBuildWatch()
	u.Set(m.BuildOpen, "")
}

func (m *Model) stopBuildWatch() {
	m.buildLoad++
	if m.buildWatch != nil {
		m.buildWatch()
		m.buildWatch = nil
	}
}

// showBuildDetail sets what the sheet shows, and opens what a reader of
// it wants first: the output of the step that failed.
func (m *Model) showBuildDetail(u ggui.UI, d BuildDetail) {
	if d.Has && !d.Live {
		open := map[string]bool{}
		for _, s := range d.Detail.Progress.Steps {
			if s.Error != "" {
				open[s.Digest] = true
			}
		}
		if len(open) > 0 && len(u.Peek(m.StepOpen)) == 0 {
			u.Set(m.StepOpen, open)
		}
	}
	u.Set(m.BuildDetail, d)
}

// loadBuild reads the details of a build: what is kept of it, or else
// what the builder has, where it runs.
func (m *Model) loadBuild(u ggui.UI, ref string) {
	m.stopBuildWatch()
	load := m.buildLoad
	rec, ok := m.buildRecord(ref)
	if !ok {
		u.Set(m.BuildDetail, BuildDetail{Ref: ref, Err: tr("This build is no longer in the history.")})
		return
	}
	if d, ok := m.buildDetails[ref]; ok {
		m.showBuildDetail(u, BuildDetail{Ref: ref, Has: true, Detail: d, Live: rec.State() == buildhist.Running})
		return
	}
	dialer, ok := m.builder()
	if !ok {
		u.Set(m.BuildDetail, BuildDetail{Ref: ref, Idle: true})
		return
	}
	if rec.State() == buildhist.Running {
		m.watchBuild(u, dialer, rec)
		return
	}
	if cur := u.Peek(m.BuildDetail); cur.Ref != ref || !cur.Has {
		u.Set(m.BuildDetail, BuildDetail{Ref: ref, Loading: true})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.buildWatch = cancel
	go func() {
		defer cancel()
		d, kept := m.buildCache.Detail(rec)
		var err error
		if !kept {
			client := buildhist.NewClient(dialer.DialBuilderRunning)
			defer client.Close()
			if d, err = client.Detail(ctx, rec); err == nil {
				_ = m.buildCache.SaveDetail(d)
			}
		}
		m.post(func(u ggui.UI) {
			if m.buildLoad != load {
				return
			}
			switch {
			case errors.Is(err, engine.ErrBuilderIdle):
				u.Set(m.BuildDetail, BuildDetail{Ref: ref, Idle: true})
			case err != nil:
				u.Set(m.BuildDetail, BuildDetail{Ref: ref, Err: err.Error()})
			default:
				m.showBuildDetail(u, BuildDetail{Ref: ref, Has: true, Detail: d})
			}
		})
	}()
}

// watchBuild shows the progress of a build that runs, as it comes.
func (m *Model) watchBuild(u ggui.UI, dialer builderDialer, rec buildhist.Record) {
	load := m.buildLoad
	ref := rec.Ref
	if cur := u.Peek(m.BuildDetail); cur.Ref != ref || !cur.Has {
		u.Set(m.BuildDetail, BuildDetail{Ref: ref, Loading: true, Live: true})
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.buildWatch = cancel
	go func() {
		defer cancel()
		client := buildhist.NewClient(dialer.DialBuilderRunning)
		defer client.Close()
		var folder buildhist.Folder
		var last time.Time
		show := func() {
			d := buildhist.Detail{Ref: ref, Generation: rec.Generation, Progress: folder.Progress()}
			m.post(func(u ggui.UI) {
				if m.buildLoad == load {
					u.Set(m.BuildDetail, BuildDetail{Ref: ref, Has: true, Live: true, Detail: d})
				}
			})
		}
		err := client.Status(ctx, ref, func(s buildhist.Status) {
			folder.Add(s)
			// A build says a great deal: what shows follows it a few
			// times a second.
			if now := time.Now(); now.Sub(last) > 250*time.Millisecond {
				last = now
				show()
			}
		})
		show()
		m.post(func(u ggui.UI) {
			if m.buildLoad != load {
				return
			}
			// The build ended, or the builder went. What ended is read
			// whole when the builder says so; if it has said so, now.
			if cur, ok := m.buildRecord(ref); ok && cur.State() != buildhist.Running {
				m.loadBuild(u, ref)
			} else if err != nil && ctx.Err() == nil && !errors.Is(err, engine.ErrBuilderIdle) {
				u.Set(m.BuildsErr, err.Error())
			}
		})
	}()
}

// WakeBuilder starts the builder so that its history can be read. It
// stops by itself when it has been idle a while.
func (m *Model) WakeBuilder(u ggui.UI) {
	dialer, ok := m.builder()
	if !ok || u.Peek(m.BuilderWaking) {
		return
	}
	u.Set(m.BuilderWaking, true)
	m.async(func(ctx context.Context) error {
		conn, err := dialer.DialBuilder(ctx)
		if err != nil {
			return err
		}
		return conn.Close()
	}, func(u ggui.UI, err error) {
		u.Set(m.BuilderWaking, false)
		if err != nil {
			m.toastError(u, tr("Could not start the builder"), err)
			return
		}
		m.refreshBuilderState(u)
	})
}

// DeleteBuild asks, and then takes a build out of the builder's history.
func (m *Model) DeleteBuild(u ggui.UI, ref string) {
	rec, ok := m.buildRecord(ref)
	dialer, can := m.builder()
	if !ok || !can {
		return
	}
	m.Confirm(u, tr("Delete this build?"),
		tr("“%s” leaves the build history with its logs and its trace. The image it built stays.", rec.Name()),
		tr("Delete"), func(ggui.UI) {
			m.async(func(ctx context.Context) error {
				// The builder holds the history: it is started for this
				// where it does not run.
				client := buildhist.NewClient(dialer.DialBuilder)
				defer client.Close()
				ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				defer cancel()
				return client.Delete(ctx, ref)
			}, func(u ggui.UI, err error) {
				if err != nil {
					m.toastError(u, tr("Could not delete the build"), err)
					return
				}
				m.buildEvent(u, buildhist.Event{Type: buildhist.EventDeleted, Record: buildhist.Record{Ref: ref}})
				go m.buildCache.RemoveDetail(ref)
				m.refreshBuilderState(u)
			})
		})
}

// DeleteBuilds asks, and then takes the builds of one Compose run out of
// the builder's history.
func (m *Model) DeleteBuilds(u ggui.UI, project string, refs []string) {
	dialer, can := m.builder()
	if !can || len(refs) == 0 {
		return
	}
	m.Confirm(u, tr("Delete these builds?"),
		trn(len(refs), "%d build of “%s” leaves the build history with its logs and its trace. The image it built stays.",
			"%d builds of “%s” leave the build history with their logs and their traces. The images they built stay.", project),
		tr("Delete"), func(ggui.UI) {
			var gone []string
			m.async(func(ctx context.Context) error {
				client := buildhist.NewClient(dialer.DialBuilder)
				defer client.Close()
				ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				defer cancel()
				for _, ref := range refs {
					if err := client.Delete(ctx, ref); err != nil {
						return err
					}
					gone = append(gone, ref)
				}
				return nil
			}, func(u ggui.UI, err error) {
				for _, ref := range gone {
					m.buildEvent(u, buildhist.Event{Type: buildhist.EventDeleted, Record: buildhist.Record{Ref: ref}})
					go m.buildCache.RemoveDetail(ref)
				}
				if err != nil {
					m.toastError(u, tr("Could not delete the builds"), err)
				}
				m.refreshBuilderState(u)
			})
		})
}

// ToggleBuildGroup folds the builds of a Compose run away under their
// head, or back.
func (m *Model) ToggleBuildGroup(u ggui.UI, key string) {
	folded := map[string]bool{}
	for k, v := range u.Peek(m.BuildFolded) {
		if v {
			folded[k] = true
		}
	}
	if folded[key] {
		delete(folded, key)
	} else {
		folded[key] = true
	}
	u.Set(m.BuildFolded, folded)
}

// ToggleStep shows or hides the output of a step of the open build.
func (m *Model) ToggleStep(u ggui.UI, digest string) {
	open := map[string]bool{}
	for k, v := range u.Peek(m.StepOpen) {
		if v {
			open[k] = true
		}
	}
	if open[digest] {
		delete(open, digest)
	} else {
		open[digest] = true
	}
	u.Set(m.StepOpen, open)
}

// ToggleSpan folds or unfolds what is under a span of the open trace.
func (m *Model) ToggleSpan(u ggui.UI, id string) {
	folded := map[string]bool{}
	for k, v := range u.Peek(m.SpanFolded) {
		if v {
			folded[k] = true
		}
	}
	if folded[id] {
		delete(folded, id)
	} else {
		folded[id] = true
	}
	u.Set(m.SpanFolded, folded)
}

// buildMatches reports whether a build is one the filter asks for.
func buildMatches(r buildhist.Record, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	src, rev := r.VCS()
	project, service := r.Compose()
	for _, s := range []string{r.Name(), r.Target(), r.Dockerfile(), src, rev, r.Ref, project, service, strings.Join(r.Tags(), " "), strings.Join(r.Platforms(), " ")} {
		if strings.Contains(strings.ToLower(s), query) {
			return true
		}
	}
	return false
}
