package ui

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// The user-facing Docker endpoint comes from settings only; changing it saves
// the setting and leaves the engine sandbox's private backend publish untouched.
func TestSetDockerAPIUpdatesSettingOnly(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	if got, want := m.DockerHost(), recipes.DefaultDockerAPI().Host(); got != want {
		t.Fatalf("with no engine and no setting: %q, want %q", got, want)
	}
	ggui.RunAction(func(u ggui.UI) { m.SetDockerAPI(u, recipes.DockerAPI{TCP: true, Port: 23750}) })
	p.Frame()
	if got := m.DockerHost(); got != "tcp://127.0.0.1:23750" {
		t.Errorf("the setting alone: %q", got)
	}

	// Moving the endpoint back is the setting's alone too.
	ggui.RunAction(func(u ggui.UI) { m.SetDockerAPI(u, recipes.DockerAPI{Port: 23750}) })
	p.Frame()
	if set, _ := st.Settings(); set.DockerEndpoint != DockerSocketEndpoint {
		t.Errorf("saved endpoint %q", set.DockerEndpoint)
	}
	if api := compute(func(r ggui.Read) recipes.DockerAPI { return m.DockerAPI(r) }); api.TCP {
		t.Errorf("the model still says %+v", api)
	}
}

func TestDockerProxyBindErrorSurfacesInModel(t *testing.T) {
	// Occupy a loopback port so binding to it fails.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busyPort := ln.Addr().(*net.TCPAddr).Port

	dir := t.TempDir()
	st := store.Store{Dir: dir}
	set := store.DefaultSettings()
	set.DockerEndpoint = DockerTCPEndpoint
	set.DockerPort = busyPort
	_ = st.SaveSettings(set)

	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Attach(p)
		ggui.RunAction(func(u ggui.UI) { m.startDockerProxy(u) })
	})
	defer p.Close()
	p.Frame()

	if got := snapshot(m.DockerProxyErr); got == "" {
		t.Fatal("expected DockerProxyErr to be set for busy port")
	}

	// Re-binding to a free port clears the error immediately.
	freeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := freeLn.Addr().(*net.TCPAddr).Port
	_ = freeLn.Close()

	ggui.RunAction(func(u ggui.UI) { m.SetDockerAPI(u, recipes.DockerAPI{TCP: true, Port: freePort}) })
	p.Frame()
	if got := snapshot(m.DockerProxyErr); got != "" {
		t.Fatalf("expected DockerProxyErr cleared after moving to free port, got %q", got)
	}
	if addr := m.dockerProxy.Addr(); addr == nil || !strings.HasSuffix(addr.String(), ":"+itoa(freePort)) {
		t.Fatalf("proxy not listening on free port %d: %v", freePort, addr)
	}
}

// A docker path in the settings is used as given, and one that names
// nothing is not quietly replaced by a docker found elsewhere.
func TestDockerCLIFollowsTheSetting(t *testing.T) {
	dir := t.TempDir()
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(store.Store{Dir: dir}, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	mine := filepath.Join(dir, "my-docker")
	os.WriteFile(mine, []byte("#!/bin/sh\n"), 0o755)
	ggui.RunAction(func(u ggui.UI) { m.UpdateSettings(u, func(s *store.Settings) { s.DockerPath = mine }) })
	if got, ok := m.DockerCLI(); !ok || got != mine {
		t.Errorf("a named docker: %q, %v", got, ok)
	}
	ggui.RunAction(func(u ggui.UI) {
		m.UpdateSettings(u, func(s *store.Settings) { s.DockerPath = filepath.Join(dir, "gone") })
	})
	if got, ok := m.DockerCLI(); ok {
		t.Errorf("a path that names nothing found %q", got)
	}
}
