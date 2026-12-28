package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/imagefs"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestDockerImageRows(t *testing.T) {
	now := time.Now().Unix()
	imgs := []dockerapi.Image{
		{ID: "sha256:1111222233334444", RepoTags: []string{"app:dev", "localhost:5000/app:v2"}, Size: 100, Created: now},
		{ID: "sha256:aaaabbbbccccdddd", RepoTags: []string{"<none>:<none>"}, Size: 50, Created: now},
		{ID: "sha256:eeeeffff00001111", RepoTags: nil, RepoDigests: []string{"nginx@sha256:9999"}, Size: 75, Created: now},
	}
	rows := dockerImageRows(imgs)
	if len(rows) != 4 {
		t.Fatalf("got %d rows: %+v", len(rows), rows)
	}
	if rows[0].Repository != "app" || rows[0].Tag != "dev" || rows[0].Ref() != "app:dev" || rows[0].Target() != "app:dev" || !rows[0].Pullable() {
		t.Errorf("row 0: %+v", rows[0])
	}
	if rows[1].Repository != "localhost:5000/app" || rows[1].Tag != "v2" || rows[1].Ref() != "localhost:5000/app:v2" {
		t.Errorf("row 1: %+v", rows[1])
	}
	if rows[2].Repository != "<none>" || rows[2].Tag != "<none>" || !rows[2].Dangling || rows[2].Ref() != "aaaabbbbcccc" || rows[2].Target() != "sha256:aaaabbbbccccdddd" || rows[2].Pullable() {
		t.Errorf("row 2: %+v", rows[2])
	}
	if rows[3].Repository != "nginx" || rows[3].Tag != "<none>" || rows[3].Ref() != "nginx@sha256:9999" || rows[3].Target() != "sha256:eeeeffff00001111" || rows[3].Pullable() {
		t.Errorf("row 3: %+v", rows[3])
	}
	if got := dockerImagesTotalSize(imgs); got != 225 {
		t.Errorf("total size = %d, want 225 (no double counting)", got)
	}
}

func TestUsersOfDockerImages(t *testing.T) {
	rows := dockerImageRows([]dockerapi.Image{
		{ID: "sha256:1111222233334444", RepoTags: []string{"nginx:alpine"}},
		{ID: "sha256:aaaabbbbccccdddd", RepoTags: []string{"myapp:latest"}},
	})
	ctrs := []dockerapi.Container{
		{ID: "c1", Names: []string{"/web"}, Image: "nginx:alpine", ImageID: "sha256:1111222233334444"},
		{ID: "c2", Names: []string{"/worker"}, Image: "myapp"},
	}
	if got := dockerImageUsers(ctrs, rows[0]); !slices.Equal(got, []string{"web"}) {
		t.Errorf("users of nginx: %v", got)
	}
	if got := dockerImageUsers(ctrs, rows[1]); !slices.Equal(got, []string{"worker"}) {
		t.Errorf("users of myapp: %v", got)
	}
}

// The engine's images are listed with no sandbox of dockerd to wait for.
func TestImagesPageListsTheEnginesImages(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1200, 800))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text || strings.Contains(n.Name, text) {
				return true
			}
		}
		return false
	}

	ggui.RunAction(func(u ggui.UI) { m.GoImages(u, ImagesDocker) })
	p.Frame()
	if shows("The Docker Engine is not running") {
		t.Fatalf("a gate for an engine that is the app's own:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerContainers, Listing[dockerapi.Container]{Loaded: true, Items: []dockerapi.Container{
			{ID: "c1", Names: []string{"/web"}, Image: "myapp:dev", ImageID: "sha256:1a2b3c4d5e6f7081"},
		}})
	})
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerImages, Listing[dockerapi.Image]{Loaded: true, Items: []dockerapi.Image{
			{ID: "sha256:1a2b3c4d5e6f7081", RepoTags: []string{"myapp:dev"}, Size: 64 << 20, Created: time.Now().Add(-time.Hour).Unix()},
		}})
	})
	p.Frame()
	if !shows("myapp") || !shows("In use") {
		t.Errorf("expected Docker image row and In use badge:\n%s", p.Semantics())
	}
}

func TestSetSourceAndSettingsUI(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1200, 900))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	ggui.RunAction(func(u ggui.UI) { m.GoSettings(u, SettingsRuntime) })
	p.Frame()
	if _, ok := p.Find("Source repository"); ok {
		t.Fatalf("source fields shown while on release channel")
	}

	ggui.RunAction(func(u ggui.UI) { m.SetChannel(u, ChannelSource) })
	p.Frame()
	if _, ok := p.Find("Source repository"); !ok {
		t.Fatalf("source repository field not shown on source channel:\n%s", p.Semantics())
	}
	if _, ok := p.Find("Source branch"); !ok {
		t.Fatalf("source branch field not shown on source channel:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { m.SetSource(u, "ironpark/gvx", "feat/test") })
	p.Frame()
	saved, err := st.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.SourceRepo != "ironpark/gvx" || saved.SourceBranch != "feat/test" {
		t.Errorf("saved settings: repo=%q branch=%q", saved.SourceRepo, saved.SourceBranch)
	}
	if u := snapshot(m.Update); u.Branch != "feat/test" || u.Repo != "ironpark/gvx" {
		t.Errorf("update state: %+v", u)
	}
	if _, ok := p.Find("Reset"); !ok {
		t.Errorf("expected Reset button when custom repo/branch is set")
	}

	// Resetting to defaults stores empty strings.
	ggui.RunAction(func(u ggui.UI) { m.SetSource(u, "https://github.com/gfire-sigs/gvx", "main") })
	p.Frame()
	saved, _ = st.Settings()
	if saved.SourceRepo != "" || saved.SourceBranch != "" {
		t.Errorf("expected defaults normalized to empty, got repo=%q branch=%q", saved.SourceRepo, saved.SourceBranch)
	}
}

func TestImageExplorerDialog(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1200, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text || strings.Contains(n.Name, text) {
				return true
			}
		}
		return false
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExploreTitle, "nginx:alpine") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExploreSource, "GVX") })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExploreTab, ExploreFiles) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExplorePath, "/etc/nginx") })
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.ExploreLayers, []imagefs.Layer{
			{Index: 1, Digest: "sha256:111122223333", Size: 8 << 20, Command: "ADD alpine.tar.gz /", HasFiles: true},
			{Index: 2, Digest: "sha256:444455556666", Size: 14 << 20, Command: "RUN apk add nginx", HasFiles: true},
		})
	})
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.ExploreEntries, []imagefs.Entry{
			{Name: "conf.d", Path: "/etc/nginx/conf.d", Kind: imagefs.KindDir, Mode: 0o040755, Layer: 2},
			{Name: "nginx.conf", Path: "/etc/nginx/nginx.conf", Kind: imagefs.KindFile, Mode: 0o100644, Size: 642, Layer: 2},
		})
	})
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.ExplorePreview, FilePreview{
			HasEntry: true,
			Entry:    imagefs.Entry{Name: "nginx.conf", Path: "/etc/nginx/nginx.conf", Kind: imagefs.KindFile, Mode: 0o100644, Size: 642, Layer: 2},
			Body:     "worker_processes auto;\n",
			Language: "conf",
		})
	})
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExploreOpen, true) })
	p.Frame()

	if !shows("nginx:alpine") || !shows("nginx.conf") || !shows("conf.d") {
		t.Fatalf("explorer files tab did not render expected entries:\n%s", p.Semantics())
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExploreTab, ExploreLayers) })
	p.Frame()
	if !shows("RUN apk add nginx") || !shows("Browse") {
		t.Fatalf("explorer layers tab did not render expected layer:\n%s", p.Semantics())
	}
}

func TestRowActionMenuOpensInwardWithoutSquishing(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1000, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.Images, Listing[rungv.Image]{Loaded: true, Items: []rungv.Image{
			{Repository: "nginx", Tag: "alpine", ID: "4a3c0f9e2b11", Size: "21.4MB"},
		}})
	})
	ggui.RunAction(func(u ggui.UI) { m.GoImages(u, ImagesGVX) })
	p.Frame()

	if _, ok := p.Semantics().Find(ggui.RoleMenu, "More actions for nginx:alpine"); !ok {
		t.Fatalf("no action menu button:\n%s", p.Semantics())
	}
	p.Tap("More actions for nginx:alpine")
	p.Frame()

	item, ok := p.Semantics().Find(ggui.RoleMenuItem, "Pull again")
	if !ok {
		t.Fatalf("menu did not open:\n%s", p.Semantics())
	}
	if item.Rect.Size.W < 180 {
		t.Errorf("menu item squished to width %.1f (rect %+v)", item.Rect.Size.W, item.Rect)
	}
	if item.Rect.Origin.X+item.Rect.Size.W > 1000 {
		t.Errorf("menu item overflows right window edge: %+v", item.Rect)
	}
}

func TestFormatSizeAndBytes(t *testing.T) {
	sizeCases := []struct{ in, want string }{
		{"", ""},
		{"0B", "0 B"},
		{"512B", "512 B"},
		{"12.34KB", "12.3 KB"},
		{"12KB", "12 KB"},
		{"9.155MB", "9.2 MB"},
		{"419.4MB", "419.4 MB"},
		{"322MB", "322 MB"},
		{"1.711GB", "1.71 GB"},
		{"2.114GB", "2.11 GB"},
		{"1.82GB", "1.82 GB"},
		{"2.30GB", "2.3 GB"},
		{"2.00GB", "2 GB"},
		{"113.45MB (32%)", "113.5 MB (32%)"},
		{"—", "—"},
	}
	for _, c := range sizeCases {
		if got := formatSize(c.in); got != c.want {
			t.Errorf("formatSize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	byteCases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{642, "642 B"},
		{1500, "1.5 KB"},
		{64_000_000, "64 MB"},
		{1_711_276_032, "1.71 GB"},
		{2_000_000_000, "2 GB"},
	}
	for _, c := range byteCases {
		if got := formatBytes(c.in); got != c.want {
			t.Errorf("formatBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestImagesPageUnified(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)

	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	sb := sandbox.Spec{ID: "sb1", Name: "my-pg", Image: "postgres:17-alpine"}
	_ = st.SaveSandboxes([]sandbox.Spec{sb})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1200, 840))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	tabNames := func() []string {
		var out []string
		for _, n := range p.Semantics().Nodes(ggui.RoleTab) {
			out = append(out, n.Name)
		}
		return out
	}
	shows := func(substr string) bool {
		for _, n := range p.Semantics().All() {
			if strings.Contains(n.Name, substr) {
				return true
			}
		}
		return false
	}

	// 1. One list of images beside the registry: Cached Images + Local Registry.
	ggui.RunAction(func(u ggui.UI) { m.GoImages(u, ImagesGVX) })
	p.Frame()
	if got := tabNames(); !slices.Contains(got, "Cached Images") || !slices.Contains(got, "Local Registry") || slices.Contains(got, "GVX Sandboxes") {
		t.Fatalf("tabs = %v, want Cached Images + Local Registry (no GVX Sandboxes)", got)
	}

	// 2. Fallback to m.Images works when m.DockerImages is not loaded yet.
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.Images, Listing[rungv.Image]{Loaded: true, Items: []rungv.Image{
			{Repository: "alpine", Tag: "3.20", ID: "abcdef123456", Size: "8MB"},
		}})
	})
	p.Frame()
	if !shows("alpine") {
		t.Fatalf("expected fallback m.Images row on unified Cached Images tab:\n%s", p.Semantics())
	}

	// 3. Once m.DockerImages loads, unified tab uses rich rows with both sandbox and Docker/k3s actions.
	pgID := "sha256:aaaa111122223333"
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerImages, Listing[dockerapi.Image]{Loaded: true, Items: []dockerapi.Image{
			{ID: pgID, RepoTags: []string{"postgres:17-alpine"}, Size: 100 << 20, Created: time.Now().Add(-time.Hour).Unix()},
		}})
	})
	ggui.RunAction(func(u ggui.UI) { m.GoImages(u, ImagesDocker) })
	p.Frame()
	if !shows("postgres") || !shows("In use") {
		t.Fatalf("expected unified row with In use badge:\n%s", p.Semantics())
	}
	p.Tap("More actions for postgres:17-alpine")
	p.Frame()
	for _, item := range []string{"Browse files", "Run…", "Inspect", "Pull again", "Load into cluster", "Push to local registry", "Copy docker run command", "Remove…"} {
		if _, ok := p.Semantics().Find(ggui.RoleMenuItem, item); !ok {
			t.Errorf("unified Cached Images menu missing %q:\n%s", item, p.Semantics())
		}
	}

	// 4. AskRemoveCachedImage confirms sandbox-used image, but refuses when a running container uses it.
	pgRow := DockerImageRow{ID: pgID, ShortID: "aaaa11112222", Repository: "postgres", Tag: "17-alpine", Size: 100 << 20}
	ggui.RunAction(func(u ggui.UI) { m.AskRemoveCachedImage(u, pgRow) })
	p.Frame()
	if !snapshot(m.ConfirmOpen) || !strings.Contains(snapshot(m.ConfirmText), "my-pg") {
		t.Fatalf("AskRemoveCachedImage confirm = open:%v text:%q", snapshot(m.ConfirmOpen), snapshot(m.ConfirmText))
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.DockerContainers, Listing[dockerapi.Container]{Loaded: true, Items: []dockerapi.Container{
			{ID: "c1", Names: []string{"/db"}, Image: "postgres:17-alpine", ImageID: pgID, State: "running"},
		}})
	})
	ggui.RunAction(func(u ggui.UI) { m.AskRemoveCachedImage(u, pgRow) })
	p.Frame()
	if snapshot(m.ConfirmOpen) {
		t.Fatal("AskRemoveCachedImage opened confirm dialog while a running container uses the image")
	}

	// 5. OpenRegistry still selects Local Registry tab cleanly.
	ggui.RunAction(func(u ggui.UI) { m.OpenRegistry(u) })
	p.Frame()
	if snapshot(m.ImageView) != ImagesRegistry || !shows("No images in the local registry") {
		t.Fatalf("OpenRegistry failed (view=%d):\n%s", snapshot(m.ImageView), p.Semantics())
	}

	// 6. The command palette has one Images entry, not a "Docker images" beside it.
	if _, ok := paletteEntry(p, m, "Images"); !ok {
		t.Errorf("command palette missing Images:\n%s", p.Semantics())
	}
	if _, ok := paletteEntry(p, m, "Docker images"); ok {
		t.Errorf("command palette unexpectedly offered duplicate Docker images")
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PaletteOpen, false) })
	p.Frame()
}
