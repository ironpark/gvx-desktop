package ui

import (
	"context"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/buildhist"
	"github.com/ironpark/gvx-desktop/internal/buildhist/buildhisttest"
	"github.com/ironpark/gvx-desktop/internal/engine"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func buildsModel(t *testing.T, dir string) (*Model, *ggui.Probe) {
	t.Helper()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Attach(p)
	})
	t.Cleanup(p.Close)
	p.Frame()
	return m, p
}

func frames(p *ggui.Probe) {
	for range 4 {
		p.Frame()
	}
}

func shows(p *ggui.Probe, text string) bool {
	for _, n := range p.Semantics().All() {
		if n.Name == text {
			return true
		}
	}
	return false
}

func hasRow(p *ggui.Probe, name string) bool {
	for _, n := range p.Semantics().Nodes(ggui.RoleRow) {
		if n.Name == name {
			return true
		}
	}
	return false
}

// Builds made up for the page: one that completed, with its steps, its
// trace and its file; one that failed; and one that runs.
func pageBuilds(now time.Time) ([]buildhist.Record, map[string]buildhist.Detail) {
	rec := func(ref, tag string, ago, took time.Duration) buildhist.Record {
		r := buildhist.Record{Ref: ref, CreatedAt: now.Add(-ago), TotalSteps: 3, CachedSteps: 1, CompletedSteps: 3,
			FrontendAttrs: map[string]string{"target": "app"},
			Exporters:     []buildhist.Exporter{{Type: "docker", Attrs: map[string]string{"name": tag}}}}
		if took > 0 {
			r.CompletedAt = r.CreatedAt.Add(took)
		}
		return r
	}
	api := rec("api", "shop/api:latest", 10*time.Minute, 20*time.Second)
	worker := rec("worker", "shop/worker:dev", time.Hour, 5*time.Second)
	worker.ErrorCode, worker.Error = 2, "exit code: 1"
	web := rec("web", "shop/web:dev", 30*time.Second, 0)
	older := rec("api-older", "shop/api:latest", 5*time.Hour, 40*time.Second)

	start := api.CreatedAt
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	steps := []buildhist.Step{
		{Digest: "d1", Name: "[internal] load build context", Kind: buildhist.KindTransfer, Started: at(0), Completed: at(1000), Elapsed: time.Second},
		{Digest: "d2", Name: "[app 1/2] FROM alpine:3", Kind: buildhist.KindPull, Cached: true, Started: at(1000), Completed: at(1001), Elapsed: time.Millisecond},
		{Digest: "d3", Name: "[app 2/2] RUN make", Kind: buildhist.KindExec, Started: at(1000), Completed: at(19000), Elapsed: 18 * time.Second, Log: []byte("compiling\nlinking\n")},
	}
	spans := []buildhist.Span{
		{ID: "s1", Name: "build", Service: "buildx", Start: at(0), End: at(20000)},
		{ID: "s2", Parent: "s1", Name: "Solve", Service: "buildkitd", Start: at(100), End: at(19500), Attrs: []buildhist.KV{{Key: "rpc.method", Value: "Solve"}}},
		{ID: "s3", Parent: "s2", Name: "ExecOp", Service: "buildkitd", Start: at(1000), End: at(19000), Failed: true, Status: "exit 1"},
	}
	file := "FROM alpine:3 AS app\nRUN make\n"
	details := map[string]buildhist.Detail{
		"api": {Ref: "api", Progress: buildhist.Progress{Steps: steps}, Spans: spans,
			Provenance: &buildhist.Provenance{Dockerfile: "Dockerfile", Source: file, Lines: map[string][]int{"d2": {1}, "d3": {2}},
				Dependencies: []buildhist.Dependency{{URI: "pkg:docker/alpine@3?platform=linux%2Farm64", Digest: "sha256:0123456789abcdef"}}}},
		"worker": {Ref: "worker", Progress: buildhist.Progress{Steps: []buildhist.Step{
			{Digest: "w1", Name: "[1/1] RUN npm ci", Kind: buildhist.KindExec, Started: worker.CreatedAt, Completed: worker.CompletedAt, Elapsed: 5 * time.Second, Error: "exit code: 1", Log: []byte("npm error EUSAGE\n")}}},
			Failure: &buildhist.Failure{Message: `process "npm ci" did not complete successfully: exit code: 1`, File: "Dockerfile", Source: "FROM node\nRUN npm ci\n", Lines: []int{2}, Step: "w1"}},
		"web": {Ref: "web", Progress: buildhist.Progress{Steps: []buildhist.Step{
			{Digest: "v1", Name: "[1/1] RUN npm run build", Kind: buildhist.KindExec, Started: web.CreatedAt}}}},
	}
	return []buildhist.Record{api, worker, web, older}, details
}

// The Builds page lists the builds, and the chosen one's sheet tells
// where its time went, its output by step, its trace and its file.
func TestTheBuildsPageShowsABuildAndItsTrace(t *testing.T) {
	m, p := buildsModel(t, t.TempDir())
	m.Offline = true
	ggui.RunAction(func(u ggui.UI) {
		recs, details := pageBuilds(u.Peek(m.Now))
		m.SetBuilds(u, recs, details)
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageBuilds) })
	frames(p)
	if !hasRow(p, "shop/api:latest") || !hasRow(p, "shop/worker:dev") || !hasRow(p, "shop/web:dev") || !shows(p, "Completed") || !shows(p, "Failed") || !shows(p, "1 / 3") {
		t.Fatalf("the list:\n%s", p.Semantics())
	}
	if got := snapshot(m.ActiveBuilds); got != 1 {
		t.Errorf("%d builds run, want 1", got)
	}
	// A build that runs has no Delete; one that ended has.
	if shows(p, "Delete shop/web:dev") || !shows(p, "Delete shop/worker:dev") {
		t.Errorf("the rows' actions:\n%s", p.Semantics())
	}

	// The filter and the Active tab narrow the list.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildQuery, "worker") })
	frames(p)
	if hasRow(p, "shop/api:latest") || !hasRow(p, "shop/worker:dev") {
		t.Errorf("filtered by name:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildQuery, "") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildsActive, true) })
	frames(p)
	if hasRow(p, "shop/api:latest") || !hasRow(p, "shop/web:dev") {
		t.Errorf("the running builds:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildsActive, false) })
	frames(p)

	// A row opens the build's details on its timing.
	f, ok := p.FindRole(ggui.RoleRow, "shop/worker:dev")
	if !ok {
		t.Fatalf("no row:\n%s", p.Semantics())
	}
	p.Click(f.Center())
	frames(p)
	if got := snapshot(m.BuildOpen); got != "worker" {
		t.Fatalf("opened %q", got)
	}
	if !shows(p, "The build failed") || !shows(p, `process "npm ci" did not complete successfully: exit code: 1`) || !shows(p, "Timing") {
		t.Fatalf("a failed build's info:\n%s", p.Semantics())
	}
	// Its failed step's output shows without asking.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildLogs) })
	frames(p)
	if !hasRow(p, "[1/1] RUN npm ci") || !shows(p, "npm error EUSAGE") || !shows(p, "ERROR: exit code: 1") {
		t.Fatalf("a failed build's logs:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildSource) })
	frames(p)
	if !shows(p, "RUN npm ci") || !shows(p, "2 lines") {
		t.Fatalf("a failed build's file:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { m.OpenBuild(u, "api") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildInfo) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.SheetSize, SheetFull) })
	frames(p)
	for _, text := range []string{"Real time", "19.0s", "Accumulated time", "1 / 3", "Commands", "alpine:3", "Dockerfile"} {
		if !shows(p, text) {
			t.Errorf("the info lacks %q", text)
		}
	}
	if t.Failed() {
		t.Fatalf("info:\n%s", p.Semantics())
	}

	// Logs: a step's output shows when its row is opened, and the plain
	// view is all of it as a terminal prints it.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildLogs) })
	frames(p)
	if !hasRow(p, "[app 2/2] RUN make") || shows(p, "compiling") || !shows(p, "Cached") {
		t.Fatalf("logs:\n%s", p.Semantics())
	}
	f, _ = p.FindRole(ggui.RoleRow, "[app 2/2] RUN make")
	p.Click(f.Center())
	frames(p)
	if !shows(p, "compiling") || !shows(p, "linking") {
		t.Fatalf("a step's output:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildPlain, true) })
	frames(p)
	if !shows(p, "#3 [app 2/2] RUN make") || !shows(p, "#3 DONE 18.0s") || !shows(p, "#2 CACHED") {
		t.Fatalf("the plain logs:\n%s", p.Semantics())
	}

	// Trace: a row a span, set under its parent; folding hides what is
	// under one, the filter finds spans, and a row's span shows beside.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildTrace) })
	frames(p)
	if !hasRow(p, "build") || !hasRow(p, "Solve") || !hasRow(p, "ExecOp") || !shows(p, "3 spans  ·  20.0s") || !shows(p, "buildkitd") {
		t.Fatalf("trace:\n%s", p.Semantics())
	}
	p.Tap("Fold what is under Solve")
	frames(p)
	if hasRow(p, "ExecOp") || !hasRow(p, "Solve") || !shows(p, "Unfold what is under Solve") {
		t.Fatalf("folded:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.SpanQuery, "exec") })
	frames(p)
	if hasRow(p, "build") || !hasRow(p, "ExecOp") || !shows(p, "1 of 3  ·  20.0s") {
		t.Fatalf("filtered spans:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.SpanQuery, "") })
	frames(p)
	f, _ = p.FindRole(ggui.RoleRow, "Solve")
	p.Click(f.Center())
	frames(p)
	if snapshot(m.BuildSpan) != "s2" || !shows(p, "rpc.method") || !shows(p, "Attributes") || !shows(p, "+100ms") {
		t.Fatalf("the chosen span:\n%s", p.Semantics())
	}

	// Source: the file, with what each line's step took.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildSource) })
	frames(p)
	if !shows(p, "FROM alpine:3 AS app") || !shows(p, "RUN make") || !shows(p, "18.0s") {
		t.Fatalf("source:\n%s", p.Semantics())
	}

	// History: the other builds of the same image, and a way to them.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildPast) })
	frames(p)
	if !shows(p, "2 builds of shop/api:latest in the history") || !shows(p, "40.0s") {
		t.Fatalf("past builds:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { m.CloseBuild(u) })
	frames(p)
	if snapshot(m.BuildOpen) != "" {
		t.Error("the sheet stayed open")
	}
}

// buildsEngine is an engine whose builder is a stand-in daemon: it runs
// once something asks for it, as the app's does.
type buildsEngine struct {
	*fakeSandboxEngine
	dial    func(ctx context.Context) (net.Conn, error)
	running atomic.Bool
	wakes   atomic.Int32
}

func (e *buildsEngine) BuilderState() engine.BuilderState {
	if e.running.Load() {
		return engine.BuilderState{Status: engine.BuilderRunning}
	}
	return engine.BuilderState{Status: engine.BuilderIdle}
}

func (e *buildsEngine) DialBuilderRunning(ctx context.Context) (net.Conn, error) {
	if !e.running.Load() {
		return nil, engine.ErrBuilderIdle
	}
	return e.dial(ctx)
}

func (e *buildsEngine) DialBuilder(ctx context.Context) (net.Conn, error) {
	e.wakes.Add(1)
	e.running.Store(true)
	return e.dial(ctx)
}

func buildRefs(m *Model) []string {
	var out []string
	for _, r := range snapshot(m.Builds) {
		out = append(out, r.Ref)
	}
	return out
}

// The model follows the builder's history while the builder runs, shows a
// running build's progress as it comes, and keeps what it read so that it
// shows when the builder has stopped.
func TestBuildsFollowTheBuilderAndOutliveIt(t *testing.T) {
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	d := buildhisttest.New(
		buildhisttest.Event(buildhisttest.Complete, buildhisttest.Record("old", "shop:1", t0, 3*time.Second, 0, "")),
		buildhisttest.Event(buildhisttest.Complete, buildhisttest.Record("bad", "shop:2", t0.Add(time.Minute), 2*time.Second, 2, "exit code: 2")),
	)
	d.Status = buildhisttest.Msg(nil).
		Sub(1, buildhisttest.Vertex(t0, "sha256:a", "[1/1] RUN make", false, 0, 2000, "")).
		Sub(3, buildhisttest.Msg(nil).Str(1, "sha256:a").Sub(4, buildhisttest.Msg("made\n")))
	d.Blobs["sha256:trace"] = []byte(`{"Name":"build","SpanContext":{"SpanID":"aa"},"StartTime":"2026-03-01T10:00:00Z","EndTime":"2026-03-01T10:00:03Z"}`)
	d.Blobs["sha256:fail"] = buildhisttest.Msg(nil).Num(1, 2).Str(2, "the step failed")
	live := make(chan buildhisttest.Msg, 4)
	d.Live = map[string]chan buildhisttest.Msg{"now": live}

	dir := t.TempDir()
	m, p := buildsModel(t, dir)
	eng := &buildsEngine{fakeSandboxEngine: &fakeSandboxEngine{}, dial: buildhisttest.Serve(t, d)}
	m.sandboxEngine = eng
	t.Cleanup(m.stopFollowingBuilds)

	// Idle, the builder is left alone: nothing is listed.
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageBuilds) })
	frames(p)
	if len(snapshot(m.Builds)) != 0 || snapshot(m.BuildsLive) || eng.wakes.Load() != 0 {
		t.Fatalf("an idle builder: %v, live %v, woken %d times", buildRefs(m), snapshot(m.BuildsLive), eng.wakes.Load())
	}
	if !shows(p, "No builds yet") || !shows(p, "Start builder") {
		t.Fatalf("the empty page:\n%s", p.Semantics())
	}

	// Started, its history is listed, the newest first, and followed.
	p.Tap("Start builder")
	until(t, p, "the history", func() bool { return len(snapshot(m.Builds)) == 2 && snapshot(m.BuildsLive) })
	if got := buildRefs(m); !slices.Equal(got, []string{"bad", "old"}) || eng.wakes.Load() != 1 {
		t.Fatalf("listed %v, woken %d times", got, eng.wakes.Load())
	}
	// What ended is read and kept without being opened.
	old, _ := m.buildRecord("old")
	bad, _ := m.buildRecord("bad")
	until(t, p, "the kept details", func() bool {
		_, a := m.buildCache.Detail(old)
		_, b := m.buildCache.Detail(bad)
		return a && b && len(m.buildCache.Records()) == 2
	})

	// A build starts: it is listed, and its progress shows as it comes.
	d.Tell(buildhisttest.Event(buildhisttest.Started, buildhisttest.Record("now", "shop:3", time.Now().Truncate(time.Second), 0, 0, "")))
	until(t, p, "the new build", func() bool { return snapshot(m.ActiveBuilds) == 1 })
	ggui.RunAction(func(u ggui.UI) { m.OpenBuild(u, "now") })
	live <- buildhisttest.Msg(nil).Sub(1, buildhisttest.Vertex(time.Now(), "sha256:n", "[1/2] RUN step one", false, 0, -1, ""))
	until(t, p, "its progress", func() bool {
		det := snapshot(m.BuildDetail)
		return det.Ref == "now" && det.Live && det.Has && len(det.Detail.Progress.Steps) == 1
	})
	ggui.RunAction(func(u ggui.UI) { u.Set(m.BuildTab, BuildLogs) })
	frames(p)
	if !hasRow(p, "[1/2] RUN step one") {
		t.Fatalf("a running build's logs:\n%s", p.Semantics())
	}
	// It ends: what shows is all there is of it, with its trace.
	delete(d.Live, "now")
	d.Tell(buildhisttest.Event(buildhisttest.Complete, buildhisttest.Record("now", "shop:3", time.Now().Add(-4*time.Second).Truncate(time.Second), 4*time.Second, 0, "")))
	close(live)
	until(t, p, "the build's end", func() bool {
		det := snapshot(m.BuildDetail)
		return det.Ref == "now" && det.Has && !det.Live && len(det.Detail.Spans) == 1 && snapshot(m.ActiveBuilds) == 0
	})
	frames(p)
	if !hasRow(p, "[1/1] RUN make") {
		t.Fatalf("the ended build's logs:\n%s", p.Semantics())
	}

	// Deleting asks first, and then tells the builder.
	ggui.RunAction(func(u ggui.UI) { m.DeleteBuild(u, "old") })
	frames(p)
	if !snapshot(m.ConfirmOpen) || !strings.Contains(snapshot(m.ConfirmText), "shop:1") {
		t.Fatalf("no question: %q", snapshot(m.ConfirmText))
	}
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	until(t, p, "the delete", func() bool {
		return slices.Equal(d.Deleted(), []string{"old"}) && !slices.Contains(buildRefs(m), "old")
	})

	// The builder stops. What was read of it still shows, here and in the
	// app when it starts again.
	until(t, p, "the kept list", func() bool {
		now, _ := m.buildRecord("now")
		_, kept := m.buildCache.Detail(now)
		return kept && len(m.buildCache.Records()) == 2
	})
	eng.running.Store(false)
	m.stopFollowingBuilds()
	until(t, p, "the follower's end", func() bool { return !snapshot(m.BuildsLive) })

	m2, p2 := buildsModel(t, dir)
	idle := &buildsEngine{fakeSandboxEngine: &fakeSandboxEngine{}, dial: eng.dial}
	m2.sandboxEngine = idle
	if got := buildRefs(m2); !slices.Equal(got, []string{"now", "bad"}) {
		t.Fatalf("kept %v", got)
	}
	ggui.RunAction(func(u ggui.UI) { m2.Go(u, PageBuilds) })
	ggui.RunAction(func(u ggui.UI) { m2.OpenBuild(u, "bad") })
	until(t, p2, "the kept detail", func() bool { return snapshot(m2.BuildDetail).Has })
	det := snapshot(m2.BuildDetail)
	if det.Detail.Failure == nil || det.Detail.Failure.Message != "the step failed" || len(det.Detail.Progress.Steps) != 1 || idle.wakes.Load() != 0 {
		t.Fatalf("the kept detail: %+v, woken %d times", det.Detail, idle.wakes.Load())
	}
	frames(p2)
	if !shows(p2, "The build failed") || !shows(p2, "the step failed") {
		t.Fatalf("a kept build's info:\n%s", p2.Semantics())
	}

	// The builds of a run are deleted together, after one question; the
	// builder is started for it.
	ggui.RunAction(func(u ggui.UI) { m2.DeleteBuilds(u, "shop", []string{"bad", "now"}) })
	if !snapshot(m2.ConfirmOpen) || !strings.Contains(snapshot(m2.ConfirmText), "2 builds of “shop”") {
		t.Fatalf("no question: %q", snapshot(m2.ConfirmText))
	}
	ggui.RunAction(func(u ggui.UI) { m2.RunConfirmed(u) })
	t.Cleanup(m2.stopFollowingBuilds)
	until(t, p2, "the run's delete", func() bool {
		return slices.Equal(d.Deleted(), []string{"old", "bad", "now"}) && len(snapshot(m2.Builds)) == 0
	})
	if idle.wakes.Load() != 1 || snapshot(m2.BuildOpen) != "" {
		t.Errorf("woken %d times, open %q", idle.wakes.Load(), snapshot(m2.BuildOpen))
	}
}

// A build whose details were never read says that the builder holds
// them, and offers to start it.
func TestABuildNotReadWaitsForTheBuilder(t *testing.T) {
	d := buildhisttest.New()
	d.Status = buildhisttest.Msg(nil).Sub(1, buildhisttest.Vertex(time.Now(), "sha256:a", "[1/1] RUN make", false, 0, 900, ""))
	dir := t.TempDir()
	rec := buildhist.Record{Ref: "kept", CreatedAt: time.Now().Add(-time.Hour), CompletedAt: time.Now().Add(-time.Hour + time.Minute),
		Exporters: []buildhist.Exporter{{Type: "docker", Attrs: map[string]string{"name": "shop:9"}}}}
	if err := (buildhist.Cache{Dir: dir + "/builds"}).SaveRecords([]buildhist.Record{rec}); err != nil {
		t.Fatal(err)
	}
	m, p := buildsModel(t, dir)
	eng := &buildsEngine{fakeSandboxEngine: &fakeSandboxEngine{}, dial: buildhisttest.Serve(t, d)}
	m.sandboxEngine = eng
	t.Cleanup(m.stopFollowingBuilds)
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageBuilds) })
	ggui.RunAction(func(u ggui.UI) { m.OpenBuild(u, "kept") })
	until(t, p, "the idle state", func() bool { return snapshot(m.BuildDetail).Idle })
	frames(p)
	if !shows(p, "The builder is idle") || eng.wakes.Load() != 0 {
		t.Fatalf("an unread build:\n%s", p.Semantics())
	}
	// Started, the builder no longer lists the build: the app says so
	// rather than show a build that is gone.
	ggui.RunAction(func(u ggui.UI) { m.WakeBuilder(u) })
	until(t, p, "the builder's answer", func() bool { return snapshot(m.BuildsLive) && snapshot(m.BuildOpen) == "" })
	if len(snapshot(m.Builds)) != 0 {
		t.Errorf("listed %v", buildRefs(m))
	}
}

func composeBuild(ref, project, service string, start time.Time, took time.Duration) buildhist.Record {
	r := buildhist.Record{Ref: ref, CreatedAt: start, TotalSteps: 4, CachedSteps: 1,
		FrontendAttrs: map[string]string{},
		Exporters:     []buildhist.Exporter{{Type: "docker", Attrs: map[string]string{"name": project + "-" + service}}}}
	if project != "" {
		r.FrontendAttrs["label:com.docker.compose.project"] = project
		r.FrontendAttrs["label:com.docker.compose.service"] = service
	}
	if took > 0 {
		r.CompletedAt = start.Add(took)
	}
	return r
}

func lineKeys(lines []buildLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		switch {
		case l.head():
			out[i] = "[" + l.Key + "]"
		case l.Child:
			out[i] = "  " + l.Key
		default:
			out[i] = l.Key
		}
	}
	return out
}

// The builds one run of Compose made go under one head: those of one
// project that started together. Another run of the project is another
// head, and a run of one build is a row as any.
func TestComposeRunsAreGrouped(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	recs := []buildhist.Record{
		composeBuild("b2", "shop", "web", t0.Add(time.Hour+4*time.Millisecond), 30*time.Second),
		composeBuild("x1", "", "", t0.Add(time.Hour+2*time.Millisecond), time.Second), // between them, and none of theirs
		composeBuild("b1", "shop", "api", t0.Add(time.Hour), 0),
		composeBuild("o1", "other", "db", t0.Add(time.Hour-time.Second), time.Second),
		composeBuild("a2", "shop", "web", t0.Add(3*time.Millisecond), 20*time.Second),
		composeBuild("a1", "shop", "api", t0, 50*time.Second),
		composeBuild("a0", "shop", "worker", t0.Add(-time.Minute), time.Second),
	}
	recs[5].ErrorCode, recs[5].Error = 2, "exit code: 1"
	lines := groupBuilds(recs, true, nil)
	want := []string{"[compose:shop:b1]", "  b1", "  b2", "x1", "o1", "[compose:shop:a1]", "  a1", "  a2", "a0"}
	if got := lineKeys(lines); !slices.Equal(got, want) {
		t.Fatalf("grouped:\n%q\nwant\n%q", got, want)
	}
	// A run tells of its builds together: it runs while one does, has
	// failed if one has, and took from the first's start to the last's end.
	if runState(lines[0].Run) != buildhist.Running || runState(lines[5].Run) != buildhist.Failed {
		t.Errorf("states %v and %v", runState(lines[0].Run), runState(lines[5].Run))
	}
	all := runRecord(lines[5].Run)
	if !all.CreatedAt.Equal(t0) || all.Duration(t0) != 50*time.Second || all.TotalSteps != 8 || all.CachedSteps != 2 {
		t.Errorf("the run as one: %+v", all)
	}
	if !runRecord(lines[0].Run).CompletedAt.IsZero() {
		t.Error("a run with a build still running has ended")
	}
	folded := groupBuilds(recs, true, map[string]bool{"compose:shop:a1": true})
	if got := lineKeys(folded); !slices.Equal(got, []string{"[compose:shop:b1]", "  b1", "  b2", "x1", "o1", "[compose:shop:a1]", "a0"}) || !folded[5].Folded {
		t.Errorf("folded: %q", got)
	}
	if got := lineKeys(groupBuilds(recs, false, nil)); !slices.Equal(got, []string{"b2", "x1", "b1", "o1", "a2", "a1", "a0"}) {
		t.Errorf("flat: %q", got)
	}
}

// The page shows a Compose run's head, which folds its builds away and
// deletes them together; the toggle lists every build by itself.
func TestTheBuildsPageGroupsComposeRuns(t *testing.T) {
	m, p := buildsModel(t, t.TempDir())
	m.Offline = true
	now := snapshot(m.Now)
	ggui.RunAction(func(u ggui.UI) {
		m.SetBuilds(u, []buildhist.Record{
			composeBuild("a1", "shop", "api", now.Add(-time.Hour), 50*time.Second),
			composeBuild("a2", "shop", "web", now.Add(-time.Hour+2*time.Millisecond), 20*time.Second),
			composeBuild("x1", "", "tool", now.Add(-2*time.Hour), time.Second),
		}, nil)
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageBuilds) })
	frames(p)
	if !hasRow(p, "Compose · shop") || !hasRow(p, "shop-api") || !hasRow(p, "shop-web") || !shows(p, "Compose · 2 services") || !shows(p, "2 / 8") || !shows(p, "web") {
		t.Fatalf("the grouped list:\n%s", p.Semantics())
	}
	// The head folds its builds away, by its row and by its arrow, and
	// opens no sheet.
	f, _ := p.FindRole(ggui.RoleRow, "Compose · shop")
	p.Click(f.Center())
	frames(p)
	if hasRow(p, "shop-api") || !hasRow(p, "-tool") || snapshot(m.BuildOpen) != "" || !shows(p, "Unfold Compose · shop") {
		t.Fatalf("folded:\n%s", p.Semantics())
	}
	p.Tap("Unfold Compose · shop")
	frames(p)
	if !hasRow(p, "shop-api") || !shows(p, "Fold Compose · shop") {
		t.Fatalf("unfolded:\n%s", p.Semantics())
	}
	// A build under the head opens as any.
	f, _ = p.FindRole(ggui.RoleRow, "shop-web")
	p.Click(f.Center())
	frames(p)
	if snapshot(m.BuildOpen) != "a2" {
		t.Errorf("opened %q", snapshot(m.BuildOpen))
	}
	ggui.RunAction(func(u ggui.UI) { m.CloseBuild(u) })
	if !shows(p, "Delete the builds of shop") {
		t.Errorf("no way to delete the run:\n%s", p.Semantics())
	}
	// Ungrouped, each build is a row that says its project.
	p.Tap("Group Compose builds")
	frames(p)
	if hasRow(p, "Compose · shop") || !hasRow(p, "shop-api") || !shows(p, "Compose · shop") {
		t.Fatalf("flat:\n%s", p.Semantics())
	}
}
