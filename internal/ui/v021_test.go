package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestParseAndFormatBandwidthBPS(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    uint64
		wantFmt string
	}{
		{"", 0, ""},
		{"   ", 0, ""},
		{"0", 0, ""},
		{"0m", 0, ""},
		{"500k", 500_000, "500k"},
		{"100m", 100_000_000, "100m"},
		{"100Mbps", 100_000_000, "100m"},
		{"100 Mbit/s", 100_000_000, "100m"},
		{"1g", 1_000_000_000, "1g"},
		{"1.5g", 1_500_000_000, "1.5g"},
		{"2.5m", 2_500_000, "2.5m"},
		{"12345", 12_345, "12345"},
		{"1t", 1_000_000_000_000, "1000g"},
	} {
		got, err := parseBandwidthBPS(tc.in)
		if err != nil {
			t.Errorf("parseBandwidthBPS(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseBandwidthBPS(%q) = %d, want %d", tc.in, got, tc.want)
		}
		formatted := formatBandwidthBPS(got)
		if formatted != tc.wantFmt {
			t.Errorf("formatBandwidthBPS(%d) = %q, want %q", got, formatted, tc.wantFmt)
		}
		reparsed, err := parseBandwidthBPS(formatted)
		if err != nil || reparsed != got {
			t.Errorf("round-trip %q -> %q -> (%d, %v), want %d", tc.in, formatted, reparsed, err, got)
		}
	}

	for _, bad := range []string{"-10m", "abc", "10x", "1.2.3m", ".", "99999999999999999999g"} {
		if got, err := parseBandwidthBPS(bad); err == nil {
			t.Errorf("parseBandwidthBPS(%q) = %d, want error", bad, got)
		}
	}
}

func TestDraftRoundTripV021(t *testing.T) {
	spec := sandbox.Spec{
		ID:               "v21",
		Name:             "app",
		Image:            "nginx:alpine",
		Ports:            []string{"127.0.0.1:8080:80"},
		UnixForwards:     []string{"/var/run/app.sock=~/.gvx/app.sock,uid=1000,mode=0600"},
		NetTXBPS:         100_000_000,
		NetRXBPS:         1_500_000_000,
		NATPolicyFile:    "~/nat-policy.yaml",
		DynamicPortAddrs: []string{"127.0.0.1"},
		AutoPublishAddr:  "127.0.0.1",
	}
	d := DraftFrom(spec)
	if d.NetTX != "100m" || d.NetRX != "1.5g" || d.NATPolicyFile != "~/nat-policy.yaml" || d.UnixForwards != spec.UnixForwards[0] {
		t.Fatalf("DraftFrom unexpected fields: %+v", d)
	}
	got, err := d.Spec()
	if err != nil {
		t.Fatalf("Draft.Spec() error: %v", err)
	}
	if !got.Equal(spec) {
		t.Errorf("round-trip mismatch\n got  %+v\n want %+v", got, spec)
	}

	dBad := d
	dBad.NetTX = "bogus"
	if _, err := dBad.Spec(); err == nil {
		t.Error("expected error for invalid NetTX")
	}
	dBad = d
	dBad.NetRX = "-5m"
	if _, err := dBad.Spec(); err == nil {
		t.Error("expected error for invalid NetRX")
	}
}

func TestWrapCommandV021BoolFlags(t *testing.T) {
	got := wrapCommand([]string{
		"run",
		"--dynamic-ports",
		"--allow-bind-attach",
		"-keep-blobs",
		"--keep-blobs",
		"nginx:alpine",
	})
	for _, want := range []string{
		"\n  --dynamic-ports \\",
		"\n  --allow-bind-attach \\",
		"\n  -keep-blobs \\",
		"\n  --keep-blobs \\",
		"\n  nginx:alpine",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("wrapCommand missing %q in:\n%s", want, got)
		}
	}
}

func TestEditorV021LiveActionAndSaveDraft(t *testing.T) {
	SetLanguage(LangEnglish)
	base := sandbox.Spec{
		ID:     "w1",
		Name:   "web",
		Image:  "nginx:alpine",
		Memory: "512m",
		CPUs:   "1",
		Ports:  []string{"127.0.0.1:8080:80"},
		Mounts: []sandbox.Mount{{Type: sandbox.MountBind, Source: "/tmp/old", Target: "/old"}},
	}
	v21State := sandbox.State{
		Status:       sandbox.Running,
		Control:      true,
		DynamicPorts: true,
		BindAttach:   true,
		NetQoS:       true,
		NATPolicy:    true,
	}

	// v0.21 caption mentions live bandwidth, NAT policy, loopback ports and mounts.
	act := editorActionOf(v21State, base, true, base)
	if got := editorCaption(act); !strings.Contains(got, "without a restart") || !strings.Contains(got, "NAT policy") {
		t.Errorf("v0.21 editorCaption = %q", got)
	}
	if got := editorPrimaryLabel(act); got != "Save" {
		t.Errorf("v0.21 zero diff label = %q, want Save", got)
	}

	// Live edits for ports, bind mounts, bandwidth, and NAT policy all produce "Save and apply".
	edited := base.Clone()
	edited.Ports = []string{"127.0.0.1:8080:80", "127.0.0.1:8443:443"}
	edited.Mounts = []sandbox.Mount{{Type: sandbox.MountBind, Source: "/tmp/new", Target: "/new"}}
	edited.NetTXBPS = 100_000_000
	edited.NetRXBPS = 500_000_000
	edited.NATPolicyFile = "~/nat-policy.yaml"
	act = editorActionOf(v21State, base, true, edited)
	if got := editorPrimaryLabel(act); got != "Save and apply" {
		t.Errorf("v0.21 live diff label = %q, want Save and apply", got)
	}

	// End-to-end SaveDraft with applyLiveFn hook.
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	if err := st.SaveSandboxes([]sandbox.Spec{base}); err != nil {
		t.Fatal(err)
	}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 1200))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
		ggui.RunAction(func(u ggui.UI) { u.Set(m.States, map[string]sandbox.State{base.ID: v21State}) })
	})
	defer p.Close()
	p.Frame()

	var mu sync.Mutex
	var diffs []sandbox.LiveDiff
	m.applyLiveFn = func(_ context.Context, id string, diff sandbox.LiveDiff) error {
		mu.Lock()
		defer mu.Unlock()
		diffs = append(diffs, diff)
		return nil
	}

	ggui.RunAction(func(u ggui.UI) { m.EditSandbox(u, base.ID) })
	p.Frame()

	shows := func(substr string) bool {
		for _, n := range p.Semantics().All() {
			if strings.Contains(n.Name, substr) {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"Unix socket forwards", "Upload limit (TX)", "Download limit (RX)", "NAT firewall policy"} {
		if !shows(want) {
			t.Errorf("editor NAT view missing %q", want)
		}
	}

	// Switching network to "none" hides NAT-only bandwidth & policy controls.
	ggui.RunAction(func(u ggui.UI) { u.Update(m.Draft, func(d Draft) Draft { d.Network = "none"; return d }) })
	p.Frame()
	if shows("Upload limit (TX)") || shows("NAT firewall policy") {
		t.Errorf("editor with network=none should hide NAT bandwidth/policy fields")
	}

	// Switch back to NAT and apply v0.21 live changes.
	ggui.RunAction(func(u ggui.UI) {
		u.Update(m.Draft, func(d Draft) Draft {
			d.Network = "nat"
			d.Ports = "127.0.0.1:8080:80\n127.0.0.1:8443:443"
			d.Binds = "/tmp/new:/new"
			d.NetTX = "100m"
			d.NetRX = "500m"
			d.NATPolicyFile = "~/nat-policy.yaml"
			return d
		})
	})
	p.Frame()
	if !shows("Save and apply") {
		t.Errorf("expected Save and apply button for v0.21 live diff")
	}

	if !call(func(u ggui.UI) bool { return m.SaveDraft(u, true) }) {
		t.Fatal("SaveDraft(true) failed")
	}
	settle(t, p, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(diffs) == 1
	}, "v0.21 SaveDraft applyLiveFn")

	mu.Lock()
	d := diffs[0]
	mu.Unlock()
	if !slices.Equal(d.AddPorts, []string{"127.0.0.1:8443:443"}) || len(d.RemovePorts) != 0 {
		t.Errorf("ports diff = (+%v -%v)", d.AddPorts, d.RemovePorts)
	}
	if len(d.AddMounts) != 1 || d.AddMounts[0].Target != "/new" || !slices.Equal(d.RemoveMounts, []string{"/old"}) {
		t.Errorf("mounts diff = (+%+v -%v)", d.AddMounts, d.RemoveMounts)
	}
	if d.Update.NetTXBPS == nil || *d.Update.NetTXBPS != 100_000_000 || d.Update.NetRXBPS == nil || *d.Update.NetRXBPS != 500_000_000 {
		t.Errorf("bandwidth diff = (tx=%v rx=%v)", d.Update.NetTXBPS, d.Update.NetRXBPS)
	}
	if d.NATPolicyFile != "~/nat-policy.yaml" {
		t.Errorf("NATPolicyFile diff = %q", d.NATPolicyFile)
	}
}

func TestLabsAndSettingsV021Notes(t *testing.T) {
	SetLanguage(LangEnglish)
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 2200))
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

	// Docker page: v0.20 vs v0.21 capabilities note.
	const v21SandboxNote = "Supports docker run, exec, cp, pause, top, update, stats (with BLOCK I/O), diff, export, commit, build (BuildKit and Compose), push, offline save, networks, and host Unix socket bind mounts (including /var/run/docker.sock)."
	ggui.RunAction(func(u ggui.UI) { u.Set(m.RungvFeatures, rungv.Features{Control: true}) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.NotesOpen, []string{"Capabilities"}) })
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageDocker) })
	p.Frame()
	if shows(v21SandboxNote) {
		t.Error("v0.20 features should not show v0.21 sandbox engine capabilities note")
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.RungvFeatures, rungv.Features{Control: true, KeepBlobs: true}) })
	p.Frame()
	if !shows(v21SandboxNote) {
		t.Errorf("v0.21 features missing Docker sandbox engine capabilities note:\n%s", p.Semantics())
	}

	// Settings page (#231/#232): Docker settings expose LAN port publishing
	// and SSH agent forwarding switches, and nothing of folders shared with
	// an engine's sandbox.
	ggui.RunAction(func(u ggui.UI) { m.GoSettings(u, SettingsDocker) })
	p.Frame()
	if !shows("Publish container ports on local network (0.0.0.0)") {
		t.Errorf("Settings missing LAN port publishing switch")
	}
	if !shows("Forward host SSH agent") {
		t.Errorf("Settings missing host SSH agent switch")
	}
	for _, gone := range []string{"The engine sees a change when it is restarted.", "Changes apply live to a running engine without restarting.", "BLOCK I/O reads 0B"} {
		if shows(gone) {
			t.Errorf("Settings still shows %q", gone)
		}
	}
}

func TestDockerExposeLANAndSSHAgentSettingsAndWiring(t *testing.T) {
	SetLanguage(LangEnglish)
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)
	dockerSpec := dindSandbox()
	_ = st.SaveSandboxes([]sandbox.Spec{dockerSpec})

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1200, 800))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	// Defaults are opt-in (false).
	if snapshot(m.DockerExposeLAN) || m.dockerExposeLAN.Load() {
		t.Fatal("DockerExposeLAN should default to false")
	}
	if snapshot(m.DockerSSHAgent) || m.dockerSSHAgent.Load() || m.sandboxSSHAuthSock() != "" {
		t.Fatal("DockerSSHAgent should default to false")
	}

	// A sandbox of the user's own that runs dockerd is no engine of the
	// app's: the settings are the in-app engine's and leave it as it is.
	unchanged := func(when string) {
		t.Helper()
		saved, err := st.Sandboxes()
		if err != nil || len(saved) != 1 || !saved[0].Equal(dockerSpec) {
			t.Errorf("%s: the sandbox was changed: %+v (%v)", when, saved, err)
		}
	}

	// Enable LAN publishing -> persists and reaches the engine's callback.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.States, map[string]sandbox.State{dockerSpec.ID: {Status: sandbox.Running}}) })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { m.SetDockerExposeLAN(u, true) })
	p.Frame()
	if !snapshot(m.DockerExposeLAN) || !m.dockerExposeLAN.Load() {
		t.Fatal("DockerExposeLAN was not enabled")
	}
	savedSet, err := st.Settings()
	if err != nil || !savedSet.DockerExposeLAN {
		t.Fatalf("persisted Settings.DockerExposeLAN = %v (err=%v)", savedSet.DockerExposeLAN, err)
	}
	unchanged("LAN publishing on")

	ggui.RunAction(func(u ggui.UI) { m.SetDockerExposeLAN(u, false) })
	p.Frame()
	if snapshot(m.DockerExposeLAN) || m.dockerExposeLAN.Load() {
		t.Fatal("DockerExposeLAN was not disabled")
	}

	// SSH agent forwarding with SSH_AUTH_SOCK empty -> persists setting, warns, forwards nothing.
	t.Setenv("SSH_AUTH_SOCK", "")
	ggui.RunAction(func(u ggui.UI) { m.SetDockerSSHAgent(u, true) })
	p.Frame()
	if !snapshot(m.DockerSSHAgent) || !m.dockerSSHAgent.Load() {
		t.Fatal("DockerSSHAgent was not enabled")
	}
	if m.sandboxSSHAuthSock() != "" {
		t.Errorf("sandboxSSHAuthSock with empty env = %q, want empty", m.sandboxSSHAuthSock())
	}
	foundWarn := false
	for _, n := range p.Semantics().All() {
		if strings.Contains(n.Name, "SSH_AUTH_SOCK is not set") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Errorf("expected SSH_AUTH_SOCK warning toast")
	}

	// Set SSH_AUTH_SOCK and enable -> exposed via engine.Config's SSHAuthSock callback.
	sock1 := "/tmp/agent-1.sock"
	t.Setenv("SSH_AUTH_SOCK", sock1)
	ggui.RunAction(func(u ggui.UI) { m.SetDockerSSHAgent(u, true) })
	p.Frame()
	if got := m.sandboxSSHAuthSock(); got != sock1 {
		t.Errorf("sandboxSSHAuthSock() = %q, want %q", got, sock1)
	}

	// A host reboot rotating SSH_AUTH_SOCK is seen at the next container start.
	sock2 := "/tmp/agent-2.sock"
	t.Setenv("SSH_AUTH_SOCK", sock2)
	if got := m.sandboxSSHAuthSock(); got != sock2 {
		t.Errorf("sandboxSSHAuthSock() after rotation = %q, want %q", got, sock2)
	}

	// Turn SSH agent off -> the engine callback returns "".
	ggui.RunAction(func(u ggui.UI) { m.SetDockerSSHAgent(u, false) })
	p.Frame()
	if got := m.sandboxSSHAuthSock(); got != "" {
		t.Errorf("sandboxSSHAuthSock() when off = %q, want empty", got)
	}
	unchanged("SSH agent on and off")

	// The Docker Engine recipe makes no sandbox any more.
	ggui.RunAction(func(u ggui.UI) { m.SetDockerExposeLAN(u, true) })
	ggui.RunAction(func(u ggui.UI) { m.SetDockerSSHAgent(u, true) })
	ggui.RunAction(func(u ggui.UI) { m.CreateFromRecipe(u, recipes.Docker) })
	p.Frame()
	unchanged("CreateFromRecipe(Docker)")

	// Verify JSON persistence keys and NewModel hydration from disk.
	rawJSON, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), `"docker_expose_lan": true`) || !strings.Contains(string(rawJSON), `"docker_ssh_agent": true`) {
		t.Errorf("settings.json missing expected snake_case keys:\n%s", rawJSON)
	}
	var m2 *Model
	p2 := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m2)) }, ggui.Sz(900, 700))
	p2.Setup(func() {
		m2 = NewModel(st, dir)
		m2.Offline = true
		m2.Attach(p2)
	})
	p2.Frame()
	if !snapshot(m2.DockerExposeLAN) || !m2.dockerExposeLAN.Load() {
		t.Error("reloaded Model did not hydrate DockerExposeLAN")
	}
	if !snapshot(m2.DockerSSHAgent) || !m2.dockerSSHAgent.Load() || m2.sandboxSSHAuthSock() != sock2 {
		t.Errorf("reloaded Model did not hydrate DockerSSHAgent: sock=%q", m2.sandboxSSHAuthSock())
	}
	p2.Close()

	// Race test: concurrent engine.Config callback reads while toggling settings.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = m.dockerExposeLAN.Load()
					_ = m.sandboxSSHAuthSock()
				}
			}
		})
	}
	for i := range 20 {
		on := i%2 == 0
		ggui.RunAction(func(u ggui.UI) { m.SetDockerExposeLAN(u, on) })
		ggui.RunAction(func(u ggui.UI) { m.SetDockerSSHAgent(u, on) })
	}
	close(stop)
	wg.Wait()
}

func TestDraftAutoPublishAndDynamicPortAddrs(t *testing.T) {
	SetLanguage(LangEnglish)
	base := sandbox.Spec{
		ID:               "p1",
		Name:             "web",
		Image:            "nginx:alpine",
		ExtraArgs:        "-auto-publish",
		AutoPublishAddr:  "0.0.0.0",
		DynamicPortAddrs: []string{"0.0.0.0", "192.168.1.10", "::1"},
	}

	// Full round-trip via DraftFrom -> Spec.
	d := DraftFrom(base)
	if d.AutoPublishAddr != "0.0.0.0" {
		t.Fatalf("DraftFrom AutoPublishAddr = %q", d.AutoPublishAddr)
	}
	if d.DynamicPortAddrs != "0.0.0.0\n192.168.1.10\n::1" {
		t.Fatalf("DraftFrom DynamicPortAddrs = %q", d.DynamicPortAddrs)
	}
	got, err := d.Spec()
	if err != nil {
		t.Fatalf("Draft.Spec() error: %v", err)
	}
	if !got.Equal(base) {
		t.Errorf("round-trip mismatch\n got  %+v\n want %+v", got, base)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("Spec.Validate() error: %v", err)
	}

	// Comma- and newline-separated input with whitespace and comment lines parses cleanly.
	dMixed := d
	dMixed.DynamicPortAddrs = " 0.0.0.0, 192.168.1.10 \n # comment\n ::1 , "
	gotMixed, err := dMixed.Spec()
	if err != nil {
		t.Fatalf("comma/newline DynamicPortAddrs error: %v", err)
	}
	if !slices.Equal(gotMixed.DynamicPortAddrs, []string{"0.0.0.0", "192.168.1.10", "::1"}) {
		t.Errorf("parsed DynamicPortAddrs = %v", gotMixed.DynamicPortAddrs)
	}

	// Empty values are allowed.
	dEmpty := d
	dEmpty.AutoPublishAddr = "   "
	dEmpty.DynamicPortAddrs = "\n , \n"
	gotEmpty, err := dEmpty.Spec()
	if err != nil {
		t.Fatalf("empty addrs error: %v", err)
	}
	if gotEmpty.AutoPublishAddr != "" || len(gotEmpty.DynamicPortAddrs) != 0 {
		t.Errorf("empty addrs = (%q, %v)", gotEmpty.AutoPublishAddr, gotEmpty.DynamicPortAddrs)
	}

	// Invalid IP literals produce clear validation errors.
	for _, bad := range []string{"not-an-ip", "0.0.0.0:80", "fe80::1%en0", "localhost"} {
		dBadAuto := d
		dBadAuto.AutoPublishAddr = bad
		if _, err := dBadAuto.Spec(); err == nil {
			t.Errorf("AutoPublishAddr=%q expected error", bad)
		}
		dBadDyn := d
		dBadDyn.DynamicPortAddrs = "0.0.0.0, " + bad
		if _, err := dBadDyn.Spec(); err == nil {
			t.Errorf("DynamicPortAddrs with %q expected error", bad)
		}
	}

	// Editor sheet renders both fields in NAT mode and hides them in network=none.
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	_ = st.SaveSandboxes([]sandbox.Spec{base})
	set := store.DefaultSettings()
	set.Language = LangEnglish
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return ggui.Provide(ggui.ReducedMotionKey, true, Build(m)) }, ggui.Sz(1280, 1400))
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
	ggui.RunAction(func(u ggui.UI) { m.EditSandbox(u, base.ID) })
	p.Frame()
	if !shows("Auto-publish bind address") || !shows("Allowed live port addresses") {
		t.Errorf("editor NAT view missing Auto-publish / DynamicPortAddrs fields")
	}
	ggui.RunAction(func(u ggui.UI) { u.Update(m.Draft, func(x Draft) Draft { x.Network = "none"; return x }) })
	p.Frame()
	if shows("Auto-publish bind address") || shows("Allowed live port addresses") {
		t.Errorf("editor network=none should hide Auto-publish / DynamicPortAddrs fields")
	}
}
