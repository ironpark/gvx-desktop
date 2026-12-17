package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func unitNames(rows []unit) []string {
	out := make([]string, len(rows))
	for i, u := range rows {
		if u.Kind == unitHead {
			out[i] = "[" + u.Scope + "]"
			continue
		}
		out[i] = u.name()
	}
	return out
}

func TestListUnitsSortingAllColumns(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	sbAlpha := Row{
		Spec:  sandbox.Spec{ID: "sb-a", Name: "alpha", Image: "ubuntu:24.04", Ports: []string{"8080:80"}},
		State: sandbox.State{Status: sandbox.Running, StartedAt: now.Add(-10 * time.Minute)},
	}
	sbBeta := Row{
		Spec:  sandbox.Spec{ID: "sb-b", Name: "beta", Image: "alpine:3.20"},
		State: sandbox.State{Status: sandbox.Failed},
	}
	sbGamma := Row{
		Spec:  sandbox.Spec{ID: "sb-g", Name: "Gamma", Image: "nginx:1.27", Ports: []string{"80:80"}},
		State: sandbox.State{Status: sandbox.Running, Paused: true, StartedAt: now.Add(-2 * time.Hour)},
	}
	nodeK3s := Row{
		Spec:  sandbox.Spec{ID: "k3s-1", Name: "k3s-server", Image: "rancher/k3s", Recipe: recipes.Kubernetes},
		State: sandbox.State{Status: sandbox.Running, StartedAt: now.Add(-30 * time.Minute)},
	}
	ctrWeb := dockerapi.Container{
		ID:     "ctr-1",
		Names:  []string{"/web"},
		Image:  "caddy:2",
		State:  "running",
		Status: "Up 3 hours (healthy)",
		Ports:  []dockerapi.Port{{PublicPort: 443, PrivatePort: 443, Type: "tcp"}},
	}
	ctrWorker := dockerapi.Container{
		ID:     "ctr-2",
		Names:  []string{"/api"},
		Image:  "golang:1.24",
		State:  "exited",
		Status: "Exited (0) 5 minutes ago",
		Labels: map[string]string{"com.docker.compose.project": "shop"},
	}
	podZ := kubeapi.Pod{
		Metadata: kubeapi.Meta{Name: "z-pod", Namespace: "default", Created: now.Add(-5 * time.Minute)},
		Spec:     kubeapi.PodSpec{Node: "k3s-server", Containers: []kubeapi.Container{{Name: "c", Image: "busybox"}}},
		Status:   kubeapi.PodStatus{Phase: "Running"},
	}
	podA := kubeapi.Pod{
		Metadata: kubeapi.Meta{Name: "a-pod", Namespace: "default", Created: now.Add(-45 * time.Minute)},
		Spec:     kubeapi.PodSpec{Node: "k3s-server", Containers: []kubeapi.Container{{Name: "c", Image: "redis:7"}}},
		Status:   kubeapi.PodStatus{Phase: "Running"},
	}

	base := unitsQuery{
		Rows:       []Row{sbGamma, sbAlpha, sbBeta, nodeK3s},
		Containers: []dockerapi.Container{ctrWeb, ctrWorker},
		Pods:       []kubeapi.Pod{podZ, podA},
		PodRows:    true, // as the Overview lists them, under their node
		Scope:      ScopeAll,
		Grouped:    false,
		Now:        now,
		SandboxUsage: map[string]Usage{
			"sb-a":  {CPU: 25.0, HasCPU: true, Memory: 200 << 20},
			"sb-g":  {CPU: 5.0, HasCPU: true, Memory: 50 << 20},
			"k3s-1": {CPU: 12.0, HasCPU: true, Memory: 400 << 20},
		},
		ContainerUsage: map[string]Usage{
			"ctr-1": {CPU: 60.0, HasCPU: true, Memory: 100 << 20},
		},
		PodUsage: map[string]PodUse{
			podZ.Key(): {Total: kubeapi.Usage{MilliCPU: 300, Memory: 30 << 20}},
			podA.Key(): {Total: kubeapi.Usage{MilliCPU: 800, Memory: 80 << 20}},
		},
	}

	t.Run("flat sort by name asc/desc keeps pods under their node and sorted", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortName, Desc: false}
		got, _ := listUnits(q)
		want := []string{"alpha", "api", "beta", "Gamma", "k3s-server", "a-pod", "z-pod", "web"}
		if !slices.Equal(unitNames(got), want) {
			t.Fatalf("name asc = %v, want %v", unitNames(got), want)
		}

		q.Sort = UnitSort{Key: UnitSortName, Desc: true}
		got, _ = listUnits(q)
		wantDesc := []string{"web", "k3s-server", "z-pod", "a-pod", "Gamma", "beta", "api", "alpha"}
		if !slices.Equal(unitNames(got), wantDesc) {
			t.Fatalf("name desc = %v, want %v", unitNames(got), wantDesc)
		}
	})

	t.Run("grouped sort sorts within each source group", func(t *testing.T) {
		q := base
		q.Grouped = true
		q.Sort = UnitSort{Key: UnitSortName, Desc: false}
		got, _ := listUnits(q)
		want := []string{
			"[standalone]", "alpha", "beta", "Gamma",
			"[docker]", "api", "web",
			"[kubernetes]", "k3s-server", "a-pod", "z-pod",
		}
		if !slices.Equal(unitNames(got), want) {
			t.Fatalf("grouped name asc = %v, want %v", unitNames(got), want)
		}
	})

	t.Run("sort by image puts alphabetically ordered images", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortImage, Desc: false}
		got, _ := listUnits(q)
		want := []string{"beta", "web", "api", "Gamma", "k3s-server", "z-pod", "a-pod", "alpha"}
		if !slices.Equal(unitNames(got), want) {
			t.Fatalf("image asc = %v, want %v", unitNames(got), want)
		}
	})

	t.Run("sort by status orders running -> paused -> exited -> failed", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortStatus, Desc: false}
		got, _ := listUnits(q)
		want := []string{"alpha", "k3s-server", "a-pod", "z-pod", "web", "Gamma", "api", "beta"}
		if !slices.Equal(unitNames(got), want) {
			t.Fatalf("status asc = %v, want %v", unitNames(got), want)
		}
	})

	t.Run("sort by ports sorts numerically and keeps missing ports at bottom", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortPorts, Desc: false}
		got, _ := listUnits(q)
		// 80 (Gamma) < 443 (web) < 8080 (alpha), then missing ports (api, beta, k3s-server + pods)
		want := []string{"Gamma", "web", "alpha", "api", "beta", "k3s-server", "a-pod", "z-pod"}
		if !slices.Equal(unitNames(got), want) {
			t.Fatalf("ports asc = %v, want %v", unitNames(got), want)
		}

		q.Sort = UnitSort{Key: UnitSortPorts, Desc: true}
		got, _ = listUnits(q)
		// 8080 (alpha) > 443 (web) > 80 (Gamma), missing STILL at bottom!
		wantDesc := []string{"alpha", "web", "Gamma", "api", "beta", "k3s-server", "a-pod", "z-pod"}
		if !slices.Equal(unitNames(got), wantDesc) {
			t.Fatalf("ports desc = %v, want %v", unitNames(got), wantDesc)
		}
	})

	t.Run("sort by CPU puts missing values at bottom in both directions", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortCPU, Desc: true}
		got, _ := listUnits(q)
		// web (60%) > alpha (25%) > k3s-server (12%, pods: a-pod 800m > z-pod 300m) > Gamma (5%) > missing (api, beta)
		wantDesc := []string{"web", "alpha", "k3s-server", "a-pod", "z-pod", "Gamma", "api", "beta"}
		if !slices.Equal(unitNames(got), wantDesc) {
			t.Fatalf("cpu desc = %v, want %v", unitNames(got), wantDesc)
		}

		q.Sort = UnitSort{Key: UnitSortCPU, Desc: false}
		got, _ = listUnits(q)
		// Gamma (5%) < k3s-server (12%, pods: z-pod 300m < a-pod 800m) < alpha (25%) < web (60%) < missing (api, beta)
		wantAsc := []string{"Gamma", "k3s-server", "z-pod", "a-pod", "alpha", "web", "api", "beta"}
		if !slices.Equal(unitNames(got), wantAsc) {
			t.Fatalf("cpu asc = %v, want %v", unitNames(got), wantAsc)
		}
	})

	t.Run("sort by Memory puts missing values at bottom in both directions", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortMemory, Desc: true}
		got, _ := listUnits(q)
		// k3s-server (400Mi, pods: a-pod 80Mi > z-pod 30Mi) > alpha (200Mi) > web (100Mi) > Gamma (50Mi) > missing (api, beta)
		wantDesc := []string{"k3s-server", "a-pod", "z-pod", "alpha", "web", "Gamma", "api", "beta"}
		if !slices.Equal(unitNames(got), wantDesc) {
			t.Fatalf("mem desc = %v, want %v", unitNames(got), wantDesc)
		}
	})

	t.Run("sort by Uptime parses docker and sandbox durations and keeps stopped at bottom", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortUptime, Desc: true}
		got, _ := listUnits(q)
		// web (3h) > Gamma (2h) > k3s-server (30m, pods: a-pod 45m > z-pod 5m) > alpha (10m) > stopped (api, beta)
		wantDesc := []string{"web", "Gamma", "k3s-server", "a-pod", "z-pod", "alpha", "api", "beta"}
		if !slices.Equal(unitNames(got), wantDesc) {
			t.Fatalf("uptime desc = %v, want %v", unitNames(got), wantDesc)
		}

		q.Sort = UnitSort{Key: UnitSortUptime, Desc: false}
		got, _ = listUnits(q)
		// alpha (10m) < k3s-server (30m, pods: z-pod 5m < a-pod 45m) < Gamma (2h) < web (3h) < stopped (api, beta)
		wantAsc := []string{"alpha", "k3s-server", "z-pod", "a-pod", "Gamma", "web", "api", "beta"}
		if !slices.Equal(unitNames(got), wantAsc) {
			t.Fatalf("uptime asc = %v, want %v", unitNames(got), wantAsc)
		}
	})

	t.Run("sort by Source orders by displayed source label", func(t *testing.T) {
		q := base
		q.Sort = UnitSort{Key: UnitSortSource, Desc: false}
		got, _ := listUnits(q)
		// Docker (web), Docker · shop (api), GVX (alpha, beta, Gamma), Kubernetes · Server node (k3s-server + pods)
		want := []string{"web", "api", "alpha", "beta", "Gamma", "k3s-server", "a-pod", "z-pod"}
		if !slices.Equal(unitNames(got), want) {
			t.Fatalf("source asc = %v, want %v", unitNames(got), want)
		}
	})
}

func TestSandboxesTableHeaderSortClick(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	_ = st.SaveSandboxes([]sandbox.Spec{
		{ID: "s1", Name: "zebra", Image: "alpine:3.20"},
		{ID: "s2", Name: "alpha", Image: "ubuntu:24.04"},
		{ID: "s3", Name: "middle", Image: "debian:12"},
	})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.States, map[string]sandbox.State{
				"s1": {Status: sandbox.Running},
				"s2": {Status: sandbox.Running},
				"s3": {Status: sandbox.Running},
			})
		})
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.SandboxUsage, map[string]Usage{
				"s1": {CPU: 10, HasCPU: true, Memory: 100 << 20},
				"s2": {CPU: 50, HasCPU: true, Memory: 20 << 20},
				"s3": {CPU: 90, HasCPU: true, Memory: 50 << 20},
			})
		})
		ggui.RunAction(func(u ggui.UI) { m.Go(u, PageSandboxes) })
	})
	defer p.Close()
	p.Frame()

	rowY := func(name string) float64 {
		t.Helper()
		for _, n := range p.Semantics().All() {
			if n.Role == ggui.RoleRow && n.Name == name {
				return n.Rect.Origin.Y
			}
		}
		t.Fatalf("row %q not found in semantics:\n%s", name, p.Semantics())
		return 0
	}

	// Default order matches saved spec order: zebra, alpha, middle.
	if !(rowY("zebra") < rowY("alpha") && rowY("alpha") < rowY("middle")) {
		t.Fatalf("unexpected default order: zebra=%.0f alpha=%.0f middle=%.0f", rowY("zebra"), rowY("alpha"), rowY("middle"))
	}

	// 1st click on Name -> ascending (alpha, middle, zebra).
	p.Tap("Sort by Name")
	p.Frame()
	if s := snapshot(m.UnitSort); s != (UnitSort{Key: UnitSortName, Desc: false}) {
		t.Fatalf("sort after 1st Name click = %+v", s)
	}
	if !(rowY("alpha") < rowY("middle") && rowY("middle") < rowY("zebra")) {
		t.Fatalf("unexpected Name asc order: alpha=%.0f middle=%.0f zebra=%.0f", rowY("alpha"), rowY("middle"), rowY("zebra"))
	}

	// 2nd click on Name -> descending (zebra, middle, alpha).
	p.Tap("Sort by Name")
	p.Frame()
	if s := snapshot(m.UnitSort); s != (UnitSort{Key: UnitSortName, Desc: true}) {
		t.Fatalf("sort after 2nd Name click = %+v", s)
	}
	if !(rowY("zebra") < rowY("middle") && rowY("middle") < rowY("alpha")) {
		t.Fatalf("unexpected Name desc order: zebra=%.0f middle=%.0f alpha=%.0f", rowY("zebra"), rowY("middle"), rowY("alpha"))
	}

	// 3rd click on Name -> cleared back to default (zebra, alpha, middle).
	p.Tap("Sort by Name")
	p.Frame()
	if s := snapshot(m.UnitSort); s != (UnitSort{}) {
		t.Fatalf("sort after 3rd Name click = %+v, want empty", s)
	}
	if !(rowY("zebra") < rowY("alpha") && rowY("alpha") < rowY("middle")) {
		t.Fatalf("unexpected reset order: zebra=%.0f alpha=%.0f middle=%.0f", rowY("zebra"), rowY("alpha"), rowY("middle"))
	}

	// 1st click on CPU -> descending (middle 90% > alpha 50% > zebra 10%).
	p.Tap("Sort by CPU")
	p.Frame()
	if s := snapshot(m.UnitSort); s != (UnitSort{Key: UnitSortCPU, Desc: true}) {
		t.Fatalf("sort after 1st CPU click = %+v", s)
	}
	if !(rowY("middle") < rowY("alpha") && rowY("alpha") < rowY("zebra")) {
		t.Fatalf("unexpected CPU desc order: middle=%.0f alpha=%.0f zebra=%.0f", rowY("middle"), rowY("alpha"), rowY("zebra"))
	}

	// 2nd click on CPU -> ascending (zebra 10% < alpha 50% < middle 90%).
	p.Tap("Sort by CPU")
	p.Frame()
	if s := snapshot(m.UnitSort); s != (UnitSort{Key: UnitSortCPU, Desc: false}) {
		t.Fatalf("sort after 2nd CPU click = %+v", s)
	}
	if !(rowY("zebra") < rowY("alpha") && rowY("alpha") < rowY("middle")) {
		t.Fatalf("unexpected CPU asc order: zebra=%.0f alpha=%.0f middle=%.0f", rowY("zebra"), rowY("alpha"), rowY("middle"))
	}

	// Compact toolbar toggles work and Filter sits to the left of Running only & Group by source.
	if _, err := dockerIcon.Parse(); err != nil {
		t.Fatalf("dockerIcon.Parse(): %v", err)
	}
	if rgba, err := rasterizeGVXLogo(64); err != nil {
		t.Fatalf("rasterizeGVXLogo(64): %v", err)
	} else if c := rgba.RGBAAt(32, 32); c.A == 0 {
		t.Fatalf("rasterizeGVXLogo(64) center pixel is transparent: %+v", c)
	}
	filterNode, okF := p.Semantics().Find(ggui.RoleTextField, "Filter by name or image")
	runNode, okR := p.Semantics().Find(ggui.RoleButton, "Running only")
	grpNode, okG := p.Semantics().Find(ggui.RoleButton, "Group by source")
	if !okF || !okR || !okG {
		t.Fatalf("missing toolbar controls: filter=%v run=%v group=%v", okF, okR, okG)
	}
	if !(filterNode.Rect.Origin.X < runNode.Rect.Origin.X && runNode.Rect.Origin.X < grpNode.Rect.Origin.X) {
		t.Fatalf("unexpected toolbar order: filter.X=%.0f run.X=%.0f group.X=%.0f",
			filterNode.Rect.Origin.X, runNode.Rect.Origin.X, grpNode.Rect.Origin.X)
	}
	p.Tap("Running only")
	p.Frame()
	if snapshot(m.SandboxStatus) != "running" {
		t.Fatalf("SandboxStatus after tapping Running only = %q, want running", snapshot(m.SandboxStatus))
	}
	p.Tap("Group by source")
	p.Frame()
	if snapshot(m.GroupSources) {
		t.Fatal("GroupSources remained true after tapping Group by source")
	}
}
