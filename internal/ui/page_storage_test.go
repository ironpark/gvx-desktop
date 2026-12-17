package ui

import (
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestSinceSingularPlural(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		age  time.Duration
		want string
	}{
		{24 * time.Hour, "1 day ago"},
		{48 * time.Hour, "2 days ago"},
		{14 * 24 * time.Hour, "2 weeks ago"},
		{65 * 24 * time.Hour, "2 months ago"},
		{740 * 24 * time.Hour, "2 years ago"},
	}
	for _, tc := range cases {
		if got := since(now.Add(-tc.age), now); got != tc.want {
			t.Errorf("since(-%v) = %q, want %q", tc.age, got, tc.want)
		}
	}
}

func TestParseSizeBytes(t *testing.T) {
	cases := []struct {
		in     string
		wantOK bool
		min    int64
		max    int64
	}{
		{"16.8 MB", true, 16_000_000, 17_000_000},
		{"1.28 GB", true, 1_200_000_000, 1_300_000_000},
		{"27.04 GB", true, 27_000_000_000, 27_100_000_000},
		{"64MB", true, 63_000_000, 65_000_000},
		{"637.4 MB (5%)", true, 637_000_000, 638_000_000},
		{"—", false, 0, 0},
		{"", false, 0, 0},
	}
	for _, tc := range cases {
		got, ok := parseSizeBytes(tc.in)
		if ok != tc.wantOK {
			t.Errorf("parseSizeBytes(%q) ok=%v, want %v", tc.in, ok, tc.wantOK)
			continue
		}
		if ok && (got < tc.min || got > tc.max) {
			t.Errorf("parseSizeBytes(%q) = %d, want in [%d, %d]", tc.in, got, tc.min, tc.max)
		}
	}
}

func TestImagesPageSortAndUnusedFilter(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)

	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	_ = st.SaveSandboxes([]sandbox.Spec{
		{ID: "sb1", Name: "my-app", Image: "nginx:alpine"},
	})

	now := time.Now()
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.DockerImages, Listing[dockerapi.Image]{Loaded: true, Items: []dockerapi.Image{
				{ID: "sha256:aaaa111122223333", RepoTags: []string{"nginx:alpine"}, Size: 50 << 20, Created: now.Add(-25 * time.Hour).Unix()},
				{ID: "sha256:bbbb111122223333", RepoTags: []string{"<none>:<none>"}, Size: 200 << 20, Created: now.Add(-3 * time.Hour).Unix()},
				{ID: "sha256:cccc111122223333", RepoTags: []string{"alpine:3.20"}, Size: 8 << 20, Created: now.Add(-72 * time.Hour).Unix()},
			}})
		})
		ggui.RunAction(func(u ggui.UI) { m.GoImages(u, ImagesGVX) })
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
		t.Fatalf("row %q not found:\n%s", name, p.Semantics())
		return 0
	}
	hasRow := func(name string) bool {
		for _, n := range p.Semantics().All() {
			if n.Role == ggui.RoleRow && n.Name == name {
				return true
			}
		}
		return false
	}

	// Verify "1 day ago" (singular) appears instead of "1 days ago".
	foundOneDay := false
	for _, n := range p.Semantics().All() {
		if n.Name == "1 days ago" {
			t.Fatal("rendered broken plural '1 days ago'")
		}
		if n.Name == "1 day ago" {
			foundOneDay = true
		}
	}
	if !foundOneDay {
		t.Fatalf("expected '1 day ago' in Images table:\n%s", p.Semantics())
	}

	// Sort by Size (default desc: 200Mi dangling > 50Mi nginx > 8Mi alpine).
	p.Tap("Sort by Size")
	p.Frame()
	if !(rowY("bbbb11112222") < rowY("nginx:alpine") && rowY("nginx:alpine") < rowY("alpine:3.20")) {
		t.Fatalf("unexpected Size desc order: dangling=%.0f nginx=%.0f alpine=%.0f",
			rowY("bbbb11112222"), rowY("nginx:alpine"), rowY("alpine:3.20"))
	}

	// Sort by Repository (asc: alpine < nginx < <none> at bottom).
	p.Tap("Sort by Repository")
	p.Frame()
	if !(rowY("alpine:3.20") < rowY("nginx:alpine") && rowY("nginx:alpine") < rowY("bbbb11112222")) {
		t.Fatalf("unexpected Repository asc order: alpine=%.0f nginx=%.0f dangling=%.0f",
			rowY("alpine:3.20"), rowY("nginx:alpine"), rowY("bbbb11112222"))
	}

	// Toggle "Unused only" hides nginx:alpine (used by my-app).
	p.Tap("Unused only")
	p.Frame()
	if hasRow("nginx:alpine") || !hasRow("alpine:3.20") || !hasRow("bbbb11112222") {
		t.Fatalf("Unused only filter unexpected rows: nginx=%v alpine=%v dangling=%v",
			hasRow("nginx:alpine"), hasRow("alpine:3.20"), hasRow("bbbb11112222"))
	}

	// Filtered empty state + Clear filter restores rows.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ImageQuery, "does-not-exist") })
	p.Frame()
	p.Tap("Clear filter")
	p.Frame()
	if !hasRow("nginx:alpine") || !hasRow("alpine:3.20") {
		t.Fatalf("Clear filter did not restore all image rows")
	}
}

func TestVolumesPageSortAndScopeTabs(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)

	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	_ = st.SaveSandboxes([]sandbox.Spec{
		{ID: "sb-k3s", Name: "k3s", Image: "rancher/k3s", Mounts: []sandbox.Mount{{Type: sandbox.MountVolume, Source: "k3s", Target: "/var/lib/rancher"}}},
	})

	now := time.Now()
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
		ggui.RunAction(func(u ggui.UI) { u.Set(m.EngineVolumeUsers, map[string][]string{"gvx-buildkit": {"gvx-desktop"}}) })
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.Volumes, Listing[rungv.Volume]{Loaded: true, Items: []rungv.Volume{
				{Name: "act-cache", Driver: "ext4lite", Size: "16.8 MB", InUse: false, CreatedAt: now.Add(-5 * 24 * time.Hour).Format(time.RFC3339)},
				{Name: "k3s", Driver: "ext4lite", Size: "302 MB", InUse: false, CreatedAt: now.Add(-2 * 24 * time.Hour).Format(time.RFC3339)},
				{Name: "gvx-buildkit", Driver: "ext4lite", Size: "27.04 GB", InUse: true, CreatedAt: now.Add(-25 * time.Hour).Format(time.RFC3339)},
			}})
		})
		ggui.RunAction(func(u ggui.UI) { m.Go(u, PageVolumes) })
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
		t.Fatalf("row %q not found:\n%s", name, p.Semantics())
		return 0
	}
	hasRow := func(name string) bool {
		for _, n := range p.Semantics().All() {
			if n.Role == ggui.RoleRow && n.Name == name {
				return true
			}
		}
		return false
	}

	// Sort by Size (default desc: 27.04 GB > 302 MB > 16.8 MB).
	p.Tap("Sort by Size")
	p.Frame()
	if !(rowY("gvx-buildkit") < rowY("k3s") && rowY("k3s") < rowY("act-cache")) {
		t.Fatalf("unexpected Size desc order: buildkit=%.0f k3s=%.0f act=%.0f",
			rowY("gvx-buildkit"), rowY("k3s"), rowY("act-cache"))
	}

	// Sort by Status (default asc: active In use -> stopped-sandbox referenced -> unused).
	p.Tap("Sort by Status")
	p.Frame()
	if !(rowY("gvx-buildkit") < rowY("k3s") && rowY("k3s") < rowY("act-cache")) {
		t.Fatalf("unexpected Status asc order: buildkit=%.0f k3s=%.0f act=%.0f",
			rowY("gvx-buildkit"), rowY("k3s"), rowY("act-cache"))
	}

	// Filter to Unused tab -> only act-cache remains.
	p.Tap("Unused")
	p.Frame()
	if !hasRow("act-cache") || hasRow("gvx-buildkit") || hasRow("k3s") {
		t.Fatalf("Unused tab unexpected rows: act=%v buildkit=%v k3s=%v",
			hasRow("act-cache"), hasRow("gvx-buildkit"), hasRow("k3s"))
	}

	// Filter to In use tab -> gvx-buildkit and k3s remain.
	p.Tap("In use")
	p.Frame()
	if hasRow("act-cache") || !hasRow("gvx-buildkit") || !hasRow("k3s") {
		t.Fatalf("In use tab unexpected rows: act=%v buildkit=%v k3s=%v",
			hasRow("act-cache"), hasRow("gvx-buildkit"), hasRow("k3s"))
	}
}
