package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/appupdate"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestAskRestartToUpdateCountsEngineContainers(t *testing.T) {
	m, _ := appUpdateModel(t)
	m.Offline = false
	fake := &fakeSandboxEngine{running: 2}
	m.sandboxEngine = fake
	m.dockerProxy.SetLocal(fake.Handler())
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.AppUpdate, AppUpdate{Tag: "v0.6.0", Install: appupdate.Install{Method: appupdate.Bundle}, Ready: true})
	})

	ggui.RunAction(func(u ggui.UI) { m.AskRestartToUpdate(u) })
	if !snapshot(m.ConfirmOpen) {
		t.Fatal("expected confirmation dialog")
	}
	if snapshot(m.ConfirmSafe) {
		t.Error("expected destructive confirmation when sandbox-engine containers are running")
	}
	if !strings.Contains(snapshot(m.ConfirmText), "2 sandboxes are running") {
		t.Errorf("confirm text = %q, want mention of 2 running sandboxes", snapshot(m.ConfirmText))
	}
}

func TestDraftLiveDuplicateAndSaveAndRestartButton(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	web := sandbox.Spec{ID: "sb-web", Name: "web", Image: "nginx:alpine"}
	db := sandbox.Spec{ID: "sb-db", Name: "db", Image: "postgres:17-alpine"}
	_ = st.SaveSandboxes([]sandbox.Spec{web, db})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	// Creating a new sandbox with an existing name flags DraftError live.
	ggui.RunAction(func(u ggui.UI) { m.OpenEditor(u, sandbox.Spec{Name: "web", Image: "alpine:3.20"}) })
	p.Frame()
	if got := snapshot(m.DraftError); !strings.Contains(got, "another sandbox is called web") {
		t.Fatalf("DraftError = %q, want duplicate name error", got)
	}
	if btn, ok := p.Semantics().Find(ggui.RoleButton, "Save and start"); !ok || !btn.Disabled {
		t.Errorf("new sandbox editor missing disabled Save and start button:\n%s", p.Semantics())
	}

	// Editing a running sandbox offers "Save and restart".
	ggui.RunAction(func(u ggui.UI) { u.Set(m.States, map[string]sandbox.State{web.ID: {Status: sandbox.Running}}) })
	ggui.RunAction(func(u ggui.UI) { m.EditSandbox(u, web.ID) })
	p.Frame()
	if got := snapshot(m.DraftError); got != "" {
		t.Fatalf("editing own name produced DraftError = %q", got)
	}
	if _, ok := p.Find("Save and restart"); !ok {
		t.Errorf("running sandbox editor missing Save and restart button:\n%s", p.Semantics())
	}
}

func TestSandboxesStatusFilterAndVolumesFilter(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	web := sandbox.Spec{ID: "sb-1", Name: "web", Image: "nginx:alpine"}
	db := sandbox.Spec{
		ID: "sb-2", Name: "postgres", Image: "postgres:17-alpine",
		Mounts: []sandbox.Mount{{Type: sandbox.MountVolume, Source: "pgdata", Target: "/var/lib/postgresql/data"}},
	}
	_ = st.SaveSandboxes([]sandbox.Spec{web, db})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	shows := func(substr string) bool {
		for _, n := range p.Semantics().All() {
			if strings.Contains(n.Name, substr) {
				return true
			}
		}
		return false
	}

	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.States, map[string]sandbox.State{
			web.ID: {Status: sandbox.Running},
			db.ID:  {Status: sandbox.Stopped},
		})
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageSandboxes) })
	p.Frame()
	if !shows("web") || !shows("postgres") {
		t.Fatalf("expected both sandboxes under All:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.SandboxStatus, "running") })
	p.Frame()
	if !shows("web") || shows("postgres") {
		t.Errorf("Running filter did not hide stopped sandbox:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.SandboxStatus, "stopped") })
	p.Frame()
	if shows("web") || !shows("postgres") {
		t.Errorf("Stopped filter did not isolate stopped sandbox:\n%s", p.Semantics())
	}

	// Volumes page shows sandbox user alongside In use and filters by sandbox name.
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.Volumes, Listing[rungv.Volume]{Loaded: true, Items: []rungv.Volume{
			{Name: "pgdata", Driver: "ext4lite", Size: "64MB", InUse: true, Mountpoint: "/tmp/pgdata.ext4"},
			{Name: "scratch", Driver: "hostfs", Size: "1MB", InUse: false},
		}})
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageVolumes) })
	p.Frame()
	if !shows("In use") || !shows("postgres") || !shows("scratch") {
		t.Fatalf("volumes table missing expected rows or user:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.VolumeQuery, "postgres") })
	p.Frame()
	if !shows("pgdata") || shows("scratch") {
		t.Errorf("volume filter by sandbox name failed:\n%s", p.Semantics())
	}
}

func TestSettingsFieldsSyncWithModelUpdates(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 2000))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	ggui.RunAction(func(u ggui.UI) { m.GoSettings(u, SettingsRuntime) })
	p.Frame()

	// Updating RungvPath externally (as InstallRungv does) syncs the TextField.
	ggui.RunAction(func(u ggui.UI) { m.UpdateSettings(u, func(s *store.Settings) { s.RungvPath = "/custom/bin/rungvx" }) })
	p.Frame()
	found := false
	for _, n := range p.Semantics().All() {
		if n.Name == "rungvx path" && n.Value == "/custom/bin/rungvx" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("rungvx path field did not sync after UpdateSettings:\n%s", p.Semantics())
	}
}

func TestCommandPaletteHasRecipesAndSandboxes(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	_ = st.SaveSandboxes([]sandbox.Spec{{ID: "sb-1", Name: "my-api", Image: "nginx:alpine"}})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	ggui.RunAction(func(u ggui.UI) { u.Set(m.PaletteOpen, true) })
	p.Frame()
	names := map[string]bool{}
	for _, n := range p.Semantics().Nodes(ggui.RoleMenuItem) {
		names[n.Name] = true
	}
	for _, want := range []string{"Docker", "Open Docker", "Kubernetes", "Overview", "my-api"} {
		if !names[want] {
			t.Errorf("command palette missing %q (have: %v)", want, names)
		}
	}
}

// The sidebar lists what runs under Sandboxes alone: Docker and Kubernetes
// are sources with a page each and no lists under them, and the engine's
// networks are a resource, which opens while the engine runs.
func TestSidebarSourcesHaveNoSubmenus(t *testing.T) {
	SetLanguage(LangEnglish)
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	dind := dindSandbox()
	k3s := recipes.KubernetesNode()
	_ = st.SaveSandboxes([]sandbox.Spec{dind, k3s})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	type tab struct {
		name     string
		disabled bool
	}
	tabs := func() []tab {
		var out []tab
		for _, n := range p.Semantics().Nodes(ggui.RoleTab) {
			out = append(out, tab{n.Name, n.Disabled})
		}
		return out
	}
	names := func(list []tab) []string {
		var out []string
		for _, t := range list {
			out = append(out, t.name)
		}
		return out
	}
	find := func(list []tab, name string) (tab, bool) {
		i := slices.IndexFunc(list, func(t tab) bool { return t.name == name })
		if i < 0 {
			return tab{}, false
		}
		return list[i], true
	}
	check := func(when string, networks bool) {
		t.Helper()
		list := tabs()
		have := names(list)
		order := []string{"Overview", "Sandboxes", "Images", "Volumes", "Snapshots", "Builds", "Networks", "Docker", "Kubernetes"}
		at := -1
		for _, want := range order {
			i := slices.Index(have, want)
			if i < 0 {
				t.Fatalf("%s: sidebar missing %q (have: %v)", when, want, have)
			}
			if i < at {
				t.Errorf("%s: %q out of order (have: %v)", when, want, have)
			}
			at = i
		}
		for _, unwanted := range []string{"Containers", "Pods", "Workloads", "Services"} {
			if slices.Contains(have, unwanted) {
				t.Errorf("%s: sidebar unexpectedly shows %q (have: %v)", when, unwanted, have)
			}
		}
		if n, _ := find(list, "Networks"); n.disabled == networks {
			t.Errorf("%s: Networks disabled = %v, want %v", when, n.disabled, !networks)
		}
	}
	// The Docker engine is the app's own, so its networks are open with no
	// sandbox running; the cluster's start changes nothing of the sidebar.
	check("sandboxes stopped", true)

	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.States, map[string]sandbox.State{
			dind.ID: {Status: sandbox.Running},
			k3s.ID:  {Status: sandbox.Running},
		})
	})
	p.Frame()
	check("sandboxes running", true)

	ggui.RunAction(func(u ggui.UI) { u.Set(m.SandboxEngineStatus, SandboxEngineStatus{Opening: true}) })
	p.Frame()
	check("the engine opening", false)

	// A container's details are the Sandboxes page's, and the cluster's
	// pods, workloads and services Kubernetes's: the sidebar says so.
	for page, item := range map[string]string{PageContainers: PageSandboxes, PagePods: PageKubernetes, PageWorkloads: PageKubernetes, PageServices: PageKubernetes, PageNetworks: PageNetworks} {
		if got := sidebarPage(page); got != item {
			t.Errorf("sidebarPage(%q) = %q, want %q", page, got, item)
		}
	}
}
