package ui

import (
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestV034DraftRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perms=host is for Unix hosts")
	}
	orig := sandbox.Spec{
		Name: "dev", Image: "node:22-alpine", Unprivileged: true,
		Workspace: "~/project", WorkspaceOverlay: true,
		Umask: "0002", CPUProfile: "portable", Checkpoint: true,
		Ports: []string{"8080:unix:/run/app.sock", "unix:~/gvx/h.sock:unix:/run/app.sock"},
		Mounts: []sandbox.Mount{
			{Type: sandbox.MountBind, Source: "~/src", Target: "/src", Perms: sandbox.PermsHost},
			{Type: sandbox.MountBind, Source: "~/ro", Target: "/ro", ReadOnly: true, Symlinks: sandbox.SymlinksContained, Perms: sandbox.PermsHost},
			{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work"},
			{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work2", Size: "64m"},
			{Type: sandbox.MountOverlay, Source: "basevol", Target: "/data", Upper: "branch"},
		},
	}
	d := DraftFrom(orig)
	if !d.WorkspaceOverlay || d.Umask != "0002" || d.CPUProfile != "portable" {
		t.Fatalf("DraftFrom lost a field: overlay=%v umask=%q profile=%q", d.WorkspaceOverlay, d.Umask, d.CPUProfile)
	}
	if want := "~/src:/src:perms=host\n~/ro:/ro:ro,symlinks=contained,perms=host"; d.Binds != want {
		t.Errorf("Binds =\n%s\nwant\n%s", d.Binds, want)
	}
	if want := "~/base:/work\n~/base:/work2:size=64m\nbasevol:/data:upper=branch"; d.Overlays != want {
		t.Errorf("Overlays =\n%s\nwant\n%s", d.Overlays, want)
	}
	got, err := d.Spec()
	if err != nil {
		t.Fatalf("Spec: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !got.WorkspaceOverlay || got.Umask != "0002" || got.CPUProfile != "portable" {
		t.Errorf("Spec lost a field: overlay=%v umask=%q profile=%q", got.WorkspaceOverlay, got.Umask, got.CPUProfile)
	}
	if !reflect.DeepEqual(got.Mounts, orig.Mounts) {
		t.Errorf("Mounts =\n%+v\nwant\n%+v", got.Mounts, orig.Mounts)
	}
	if !reflect.DeepEqual(got.Ports, orig.Ports) {
		t.Errorf("Ports = %q, want %q", got.Ports, orig.Ports)
	}

	// The host's own CPU features are the default, and leave the spec as it was.
	plain := DraftFrom(sandbox.Spec{Name: "dev", Image: "alpine"})
	if plain.CPUProfile != "host" {
		t.Errorf("CPUProfile of a plain draft = %q, want host", plain.CPUProfile)
	}
	ps, err := plain.Spec()
	if err != nil {
		t.Fatalf("plain Spec: %v", err)
	}
	if ps.CPUProfile != "" || ps.Umask != "" || ps.WorkspaceOverlay {
		t.Errorf("a plain draft set %q %q %v", ps.CPUProfile, ps.Umask, ps.WorkspaceOverlay)
	}
	// Without a workspace there is nothing to keep in memory.
	nows := plain
	nows.WorkspaceOverlay = true
	if s, _ := nows.Spec(); s.WorkspaceOverlay {
		t.Error("WorkspaceOverlay kept without a workspace")
	}
}

func TestParseOverlayMount(t *testing.T) {
	for line, want := range map[string]sandbox.Mount{
		"~/base:/work":                    {Type: sandbox.MountOverlay, Source: "~/base", Target: "/work"},
		`C:\work\repo:/repo:upper=branch`: {Type: sandbox.MountOverlay, Source: `C:\work\repo`, Target: "/repo", Upper: "branch"},
		"basevol:/data:size=1g":           {Type: sandbox.MountOverlay, Source: "basevol", Target: "/data", Size: "1g"},
		"basevol:/data: upper=b , ":       {Type: sandbox.MountOverlay, Source: "basevol", Target: "/data", Upper: "b"},
	} {
		got, err := parseOverlayMount(line)
		if err != nil || got != want {
			t.Errorf("parseOverlayMount(%q) = %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{"base", ":/work", "base:/work:ro", "base:/work:upper=", "base:/work:size=", "base:work"} {
		if _, err := parseOverlayMount(line); err == nil {
			t.Errorf("parseOverlayMount(%q) accepted it", line)
		}
	}
	for _, line := range []string{"~/a:/a:perms=guest", "~/a:/a:perms="} {
		if _, err := parseBindMount(line); err == nil {
			t.Errorf("parseBindMount(%q) accepted it", line)
		}
	}
}

// The editor says what the rungvx in use would refuse at a start, once a
// rungvx has answered, and leaves a draft with an error to its error.
func TestDraftWarningNamesTheRungvxNeeded(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	frames(p)
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.Engine, Engine{Path: "/opt/gvx/rungvx", Checked: true, Info: rungv.Info{AvailableBackends: []string{"hvf"}}})
	})
	d := DraftFrom(sandbox.Spec{Name: "dev", Image: "alpine", Umask: "0002"})
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Draft, d) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.RungvFeatures, rungv.Features{}) })
	if got := snapshot(m.DraftWarning); !strings.Contains(got, "v0.32") {
		t.Errorf("warning on a rungvx without --umask = %q", got)
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.RungvFeatures, rungv.Features{Umask: true}) })
	if got := snapshot(m.DraftWarning); got != "" {
		t.Errorf("warning on a rungvx with --umask = %q", got)
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.RungvFeatures, rungv.Features{}) })
	bad := d
	bad.Umask = "0999"
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Draft, bad) })
	if got := snapshot(m.DraftWarning); got != "" || snapshot(m.DraftError) == "" {
		t.Errorf("a draft with an error: warning %q, error %q", got, snapshot(m.DraftError))
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Draft, d) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Engine, Engine{}) })
	if got := snapshot(m.DraftWarning); got != "" {
		t.Errorf("warning before a rungvx answered = %q", got)
	}
}

// The line that sets DOCKER_HOST is one the shell of this computer takes.
func TestDockerHostLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		if got := dockerHostLine("tcp://127.0.0.1:2375"); got != "$env:DOCKER_HOST = 'tcp://127.0.0.1:2375'" {
			t.Errorf("on Windows: %q", got)
		}
		return
	}
	for value, want := range map[string]string{
		"tcp://127.0.0.1:2375":                     "export DOCKER_HOST=tcp://127.0.0.1:2375",
		"unix:///Users/me/dind.sock":               "export DOCKER_HOST=unix:///Users/me/dind.sock",
		"unix:///Users/me/Application Support/d.s": "export DOCKER_HOST='unix:///Users/me/Application Support/d.s'",
		"unix:///Users/me/it's/d.sock":             `export DOCKER_HOST='unix:///Users/me/it'\''s/d.sock'`,
		"unix:///tmp/$(touch x)/d.sock":            "export DOCKER_HOST='unix:///tmp/$(touch x)/d.sock'",
	} {
		if got := dockerHostLine(value); got != want {
			t.Errorf("dockerHostLine(%q) = %q, want %q", value, got, want)
		}
	}
}
