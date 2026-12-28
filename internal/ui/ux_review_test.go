package ui

import (
	"strings"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestContainerStatusHealthcheck(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)

	cases := []struct {
		name  string
		c     dockerapi.Container
		color any
		want  string
		pulse bool
	}{
		{"plain running", dockerapi.Container{State: "running", Status: "Up 2 minutes"}, colorGreen, "Running", false},
		{"healthy", dockerapi.Container{State: "running", Status: "Up 2 minutes (healthy)"}, colorGreen, "Healthy", false},
		{"unhealthy", dockerapi.Container{State: "running", Status: "Up 2 minutes (unhealthy)"}, colorRed, "Unhealthy", false},
		{"health starting", dockerapi.Container{State: "running", Status: "Up 3 seconds (health: starting)"}, colorAmber, "Starting", true},
		{"paused", dockerapi.Container{State: "paused", Status: "Up 2 minutes (Paused)"}, colorAmber, "Paused", false},
		{"image downloads", dockerapi.Container{State: "exited", Status: "Exited (0) 2 minutes ago", ImageState: "pulling"}, colorAmber, "Downloading image", true},
		{"image downloads for a restart", dockerapi.Container{State: "restarting", ImageState: "pulling"}, colorAmber, "Downloading image", true},
		{"image gone", dockerapi.Container{State: "exited", Status: "Exited (0) 2 minutes ago", ImageState: "gone"}, colorRed, "Image missing", false},
		{"image moved", dockerapi.Container{State: "exited", ImageState: "moved"}, colorRed, "Image missing", false},
		{"download tried again", dockerapi.Container{State: "restarting", ImageState: "failed"}, colorAmber, "Restarting", true},
	}
	for _, tc := range cases {
		col, text, pulse := containerStatus(tc.c)
		if col != tc.color || text != tc.want || pulse != tc.pulse {
			t.Errorf("%s: got (%v, %q, %v), want (%v, %q, %v)", tc.name, col, text, pulse, tc.color, tc.want, tc.pulse)
		}
	}
}

func TestContainerRowsFilteredPreservesProjectCounts(t *testing.T) {
	list := composeContainers()
	if got := rowsText(containerRowsFiltered(list, "running", "", nil)); got != "[blog 1/1],blog-db-1,[shop 1/2],shop-web-1" {
		t.Errorf("running filter: got %s", got)
	}
	if got := rowsText(containerRowsFiltered(list, "stopped", "", nil)); got != "migrate,[shop 1/2],shop-redis-1" {
		t.Errorf("stopped filter: got %s", got)
	}
}

func TestDraftSpecOmitsHiddenNATFields(t *testing.T) {
	d := Draft{
		Name:             "api",
		Image:            "alpine:3.20",
		Network:          "none",
		NetTX:            "100m",
		NetRX:            "50m",
		NATPolicyFile:    "/tmp/nat.yaml",
		DynamicPortAddrs: "0.0.0.0",
		AutoPublish:      true,
		AutoPublishAddr:  "0.0.0.0",
		ExtraArgs:        "-auto-publish",
	}
	spec, err := d.Spec()
	if err != nil {
		t.Fatalf("Spec() with Network=none failed: %v", err)
	}
	if spec.NetTXBPS != 0 || spec.NetRXBPS != 0 || spec.NATPolicyFile != "" || len(spec.DynamicPortAddrs) != 0 || spec.AutoPublishAddr != "" {
		t.Errorf("hidden NAT fields leaked into spec: %+v", spec)
	}
	if sandbox.HasAutoPublish(spec) {
		t.Errorf("auto-publish leaked into spec when Network=none: %+v", spec.ExtraArgs)
	}

	// With Network=nat and AutoPublish=false, -auto-publish is stripped while NAT fields stay.
	d.Network = "nat"
	d.AutoPublish = false
	d.AutoPublishAddr = ""
	spec, err = d.Spec()
	if err != nil {
		t.Fatalf("Spec() with Network=nat AutoPublish=false failed: %v", err)
	}
	if spec.AutoPublishAddr != "" || sandbox.HasAutoPublish(spec) {
		t.Errorf("AutoPublishAddr/flag leaked when AutoPublish=false: addr=%q extra=%v", spec.AutoPublishAddr, spec.ExtraArgs)
	}
	if spec.NetTXBPS == 0 || spec.NetRXBPS == 0 || spec.NATPolicyFile != "/tmp/nat.yaml" {
		t.Errorf("NAT fields should be preserved when Network=nat: %+v", spec)
	}

	// With Network=nat and AutoPublish=true, both -auto-publish and AutoPublishAddr are set.
	d.AutoPublish = true
	d.AutoPublishAddr = "0.0.0.0"
	spec, err = d.Spec()
	if err != nil {
		t.Fatalf("Spec() with Network=nat AutoPublish=true failed: %v", err)
	}
	if !sandbox.HasAutoPublish(spec) || spec.AutoPublishAddr != "0.0.0.0" {
		t.Errorf("expected -auto-publish and AutoPublishAddr=0.0.0.0, got addr=%q extra=%v", spec.AutoPublishAddr, spec.ExtraArgs)
	}
}

func TestIsValidVolumeName(t *testing.T) {
	valid := []string{"pgdata", "my_vol-1.0", "0data", "A_B"}
	for _, s := range valid {
		if !isValidVolumeName(s) {
			t.Errorf("isValidVolumeName(%q) = false, want true", s)
		}
	}
	invalid := []string{"", "   ", "-leading", ".hidden", "has space", "a/b", `a\b`, "a:b", "bad@name"}
	for _, s := range invalid {
		if isValidVolumeName(s) {
			t.Errorf("isValidVolumeName(%q) = true, want false", s)
		}
	}
}

func TestStopAllForUpdateDoesNotSetQuitting(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(1000, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	called := false
	ggui.RunAction(func(u ggui.UI) { m.StopAllForUpdate(u, func() { called = true }) })
	settle(t, p, func() bool { return called }, "StopAllForUpdate callback")
	if m.quitting {
		t.Fatal("StopAllForUpdate must not set m.quitting = true")
	}
}

func TestCloseEditorConfirmsOnlyWhenDirty(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(1000, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	// Clean editor closes immediately.
	ggui.RunAction(func(u ggui.UI) { m.NewSandbox(u, "nginx:alpine") })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { m.CloseEditor(u) })
	if snapshot(m.EditorOpen) {
		t.Fatal("clean editor did not close immediately")
	}
	if snapshot(m.ConfirmOpen) {
		t.Fatal("clean editor should not open confirm dialog")
	}

	// Dirty editor asks for confirmation.
	ggui.RunAction(func(u ggui.UI) { m.NewSandbox(u, "nginx:alpine") })
	ggui.RunAction(func(u ggui.UI) { u.Update(m.Draft, func(d Draft) Draft { d.Memory = "1g"; return d }) })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { m.CloseEditor(u) })
	if !snapshot(m.ConfirmOpen) || !snapshot(m.EditorOpen) {
		t.Fatalf("dirty editor should open confirm dialog and stay open: confirm=%v editor=%v", snapshot(m.ConfirmOpen), snapshot(m.EditorOpen))
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	if snapshot(m.EditorOpen) {
		t.Fatal("confirming discard should close editor")
	}
}

func TestQuitHeadingAndSummary(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	SetLanguage(LangEnglish)

	if h := quitHeading(2, 0); h != "Stop running sandboxes?" {
		t.Errorf("sandboxes only heading: %q", h)
	}
	if h := quitHeading(0, 3); h != "Stop running containers?" {
		t.Errorf("containers only heading: %q", h)
	}
	if h := quitHeading(1, 2); h != "Stop running sandboxes and containers?" {
		t.Errorf("both heading: %q", h)
	}
	if s := quitSummary(0, 2); !strings.Contains(s, "2 containers are running") {
		t.Errorf("containers only summary: %q", s)
	}
	if s := quitSummary(1, 2); !strings.Contains(s, "1 sandbox and 2 containers") {
		t.Errorf("both summary: %q", s)
	}
}
