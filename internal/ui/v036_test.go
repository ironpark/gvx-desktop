package ui

import (
	"reflect"
	"runtime"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestV036DraftRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("--user=host and perms=host are for Unix hosts")
	}
	orig := sandbox.Spec{
		Name: "dev", Image: "node:22-alpine", Unprivileged: true, User: sandbox.UserHost, Backend: "kvm",
		Workspace: "~/project", WorkspaceOverlay: true, WorkspaceScratch: true, WorkspacePerms: sandbox.PermsHost,
		Mounts: []sandbox.Mount{
			{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work", Scratch: true},
			{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work2", Size: "64m", Perms: sandbox.PermsHost},
			{Type: sandbox.MountOverlay, Source: "basevol", Target: "/data", Upper: "branch", Scratch: true},
			{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work3", Upper: "b2", Scratch: true, Perms: sandbox.PermsHost},
		},
	}
	d := DraftFrom(orig)
	// The switch says it, and the field is left for a user of the image's.
	if !d.HostUser || d.User != "" || !d.WorkspaceScratch || !d.WorkspaceHostPerms || d.Backend != "kvm" {
		t.Fatalf("DraftFrom: host user %v, user %q, workspace scratch %v, perms %v, backend %q", d.HostUser, d.User, d.WorkspaceScratch, d.WorkspaceHostPerms, d.Backend)
	}
	if want := "~/base:/work:scratch\n~/base:/work2:size=64m,perms=host\nbasevol:/data:upper=branch,scratch\n~/base:/work3:upper=b2,scratch,perms=host"; d.Overlays != want {
		t.Errorf("Overlays =\n%s\nwant\n%s", d.Overlays, want)
	}
	got, err := d.Spec()
	if err != nil {
		t.Fatalf("Spec: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got.User != sandbox.UserHost || !got.WorkspaceScratch || got.WorkspacePerms != sandbox.PermsHost || got.Backend != "kvm" {
		t.Errorf("Spec: user %q, workspace scratch %v, perms %q, backend %q", got.User, got.WorkspaceScratch, got.WorkspacePerms, got.Backend)
	}
	if !reflect.DeepEqual(got.Mounts, orig.Mounts) {
		t.Errorf("Mounts =\n%+v\nwant\n%+v", got.Mounts, orig.Mounts)
	}

	// The switch stands in for whatever user is written beside it.
	d.User = "node"
	if s, _ := d.Spec(); s.User != sandbox.UserHost {
		t.Errorf("User = %q with the switch on, want host", s.User)
	}
	d.HostUser = false
	if s, _ := d.Spec(); s.User != "node" {
		t.Errorf("User = %q with the switch off, want node", s.User)
	}
	// A workspace that is written to in place has no copy to open to all.
	d.WorkspaceOverlay = false
	if s, _ := d.Spec(); s.WorkspaceScratch || s.WorkspacePerms != sandbox.PermsHost {
		t.Errorf("without the overlay: WorkspaceScratch %v, WorkspacePerms %q", s.WorkspaceScratch, s.WorkspacePerms)
	}
	// Without a workspace there are no modes to keep.
	d.Workspace = ""
	if s, _ := d.Spec(); s.WorkspacePerms != "" {
		t.Errorf("WorkspacePerms = %q without a workspace", s.WorkspacePerms)
	}
}

func TestOverlayMountFormOptions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perms=host is for Unix hosts")
	}
	for _, mt := range []sandbox.Mount{
		{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work", Scratch: true, Perms: sandbox.PermsHost},
		{Type: sandbox.MountOverlay, Source: "basevol", Target: "/data", Upper: "branch", Scratch: true},
		{Type: sandbox.MountOverlay, Source: "/srv/base", Target: "/work", Size: "1g", Perms: sandbox.PermsHost},
	} {
		f := mountFormOf(mt)
		if got := f.Mount(); got != mt {
			t.Errorf("form of %+v reads back as %+v", mt, got)
		}
		if p := f.Problem(); p != "" {
			t.Errorf("form of %+v: %s", mt, p)
		}
	}
	// A volume has no modes of this computer's to show: the switch, left
	// on from a folder, writes nothing over one.
	f := mountFormOf(sandbox.Mount{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work", Perms: sandbox.PermsHost})
	f.Source = "basevol"
	if got := f.Mount(); got.Perms != "" {
		t.Errorf("Perms = %q over a volume, want none", got.Perms)
	}
	// Neither does another kind of mount keep an overlay's scratch.
	f = mountFormOf(sandbox.Mount{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work", Scratch: true})
	f.Type = sandbox.MountBind
	if got := f.Mount(); got.Scratch {
		t.Error("a bind mount kept scratch")
	}

	SetLanguage(LangEnglish)
	if got, want := mountSummary(sandbox.Mount{Type: sandbox.MountOverlay, Source: "~/base", Target: "/work", Scratch: true, Perms: sandbox.PermsHost}),
		"host permissions · changes kept in memory · any user can write"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

func TestBackendChoices(t *testing.T) {
	for _, c := range []struct {
		available []string
		current   string
		goos      string
		want      []string
	}{
		{[]string{"hvf"}, "auto", "darwin", []string{"auto", "hvf"}},
		{[]string{"systrap", "kvm"}, "auto", "linux", []string{"auto", "systrap", "kvm"}},
		// A computer without /dev/kvm is not offered it.
		{[]string{"systrap"}, "", "linux", []string{"auto", "systrap"}},
		// What the sandbox is set to stays to be seen, and changed.
		{[]string{"systrap"}, "kvm", "linux", []string{"auto", "systrap", "kvm"}},
		{[]string{"hvf"}, "whpx", "darwin", []string{"auto", "hvf", "whpx"}},
		// Before the engine has answered.
		{nil, "auto", "linux", []string{"auto", "systrap", "kvm"}},
		{nil, "auto", "darwin", []string{"auto", "hvf"}},
		{nil, "auto", "windows", []string{"auto", "whpx", "systrap"}},
	} {
		if got := backendChoices(c.available, c.current, c.goos); !reflect.DeepEqual(got, c.want) {
			t.Errorf("backendChoices(%q, %q, %s) = %q, want %q", c.available, c.current, c.goos, got, c.want)
		}
	}
}
