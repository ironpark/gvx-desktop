package ui

import (
	"reflect"
	"runtime"
	"testing"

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
