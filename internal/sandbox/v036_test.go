package sandbox

import (
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// A sandbox that runs as this computer's user says so on run, and on a
// restore whose rungvx takes a user there: a restore keeps the user of the
// first process, and what is started afterwards is root's without it.
func TestHostUserArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("--user=host is for Unix hosts")
	}
	s := Spec{Name: "dev", Image: "alpine", User: UserHost}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !s.UsesHostUser() {
		t.Fatal("UsesHostUser = false")
	}
	if got, want := s.RunArgs(Paths{}), []string{"run", "--name", "dev", "--user", "host", "alpine"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RunArgs = %q, want %q", got, want)
	}
	if got := s.RestoreArgs("/ck", Paths{}); slices.Contains(got, "--user") {
		t.Errorf("RestoreArgs has --user for a rungvx whose restore takes none: %q", got)
	}
	if got, want := s.RestoreArgs("/ck", Paths{RestoreUser: true}), []string{"restore", "-checkpoint-dir", "/ck", "--name", "dev", "--user", "host"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RestoreArgs = %q, want %q", got, want)
	}
	// So does any other user the sandbox is given.
	n := Spec{Name: "dev", Image: "alpine", User: "1000:1000"}
	if got := strings.Join(n.RestoreArgs("/ck", Paths{RestoreUser: true}), " "); !strings.Contains(got, "--user 1000:1000") {
		t.Errorf("RestoreArgs lacks the user: %s", got)
	}
	if n.UsesHostUser() || (Spec{User: "host:host"}).UsesHostUser() {
		t.Error("UsesHostUser = true for a user of the image's")
	}

	if err := CheckFeatures(s, rungv.Features{}); err == nil || !strings.Contains(err.Error(), "v0.35") {
		t.Errorf("CheckFeatures = %v, want the v0.35 error", err)
	}
	if err := CheckFeatures(s, rungv.Features{HostUser: true}); err != nil {
		t.Errorf("CheckFeatures with HostUser = %v", err)
	}
	if err := CheckFeatures(n, rungv.Features{}); err != nil {
		t.Errorf("CheckFeatures of a numbered user = %v", err)
	}
}

func TestOverlayScratchAndPermsArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host paths of this test are Unix paths, and perms=host is for Unix hosts")
	}
	s := Spec{Name: "dev", Image: "alpine", Workspace: "/tmp/ws", WorkspaceOverlay: true, WorkspaceScratch: true, Mounts: []Mount{
		{Type: MountOverlay, Source: "/tmp/base", Target: "/work", Scratch: true},
		{Type: MountOverlay, Source: "/tmp/base", Target: "/work2", Perms: PermsHost},
		{Type: MountOverlay, Source: "/tmp/base", Target: "/work3", Upper: "branch", Perms: PermsHost, Scratch: true},
		{Type: MountOverlay, Source: "basevol", Target: "/data", Scratch: true},
	}}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	want := []string{
		"run", "--name", "dev",
		"--mount", "type=overlay,src=/tmp/ws,dst=/workspace,driver=hostfs,scratch",
		"--mount", "type=overlay,src=/tmp/base,dst=/work,driver=hostfs,scratch",
		"--mount", "type=overlay,src=/tmp/base,dst=/work2,driver=hostfs,perms=host",
		"--mount", "type=overlay,src=/tmp/base,dst=/work3,driver=hostfs,upper=branch,perms=host,scratch",
		"--mount", "type=overlay,src=basevol,dst=/data,scratch",
		"alpine",
	}
	if got := s.RunArgs(Paths{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("RunArgs =\n got  %q\n want %q", got, want)
	}
	if !s.UsesOverlayOptions() {
		t.Error("UsesOverlayOptions = false")
	}
	// What an overlay shows of a folder is not a bind mount's perms=host,
	// which v0.32 has.
	if s.UsesPerms() {
		t.Error("UsesPerms = true for overlays alone")
	}
	old := rungv.Features{HostOverlay: true, HostPerms: true}
	if err := CheckFeatures(s, old); err == nil || !strings.Contains(err.Error(), "v0.35") {
		t.Errorf("CheckFeatures = %v, want the v0.35 error", err)
	}
	old.OverlayOptions = true
	if err := CheckFeatures(s, old); err != nil {
		t.Errorf("CheckFeatures with OverlayOptions = %v", err)
	}
	for name, sp := range map[string]Spec{
		"plain overlay":     {Mounts: []Mount{{Type: MountOverlay, Source: "/tmp/base", Target: "/work"}}},
		"workspace overlay": {Workspace: "/tmp/ws", WorkspaceOverlay: true},
		"bind with perms":   {Mounts: []Mount{{Type: MountBind, Source: "/tmp/src", Target: "/src", Perms: PermsHost}}},
	} {
		if sp.UsesOverlayOptions() {
			t.Errorf("%s: UsesOverlayOptions = true", name)
		}
	}

	for name, sp := range map[string]Spec{
		"scratch on a bind":            {Name: "dev", Image: "alpine", Mounts: []Mount{{Type: MountBind, Source: "/tmp/src", Target: "/src", Scratch: true}}},
		"scratch on a volume":          {Name: "dev", Image: "alpine", Mounts: []Mount{{Type: MountVolume, Source: "vol", Target: "/data", Scratch: true}}},
		"perms over a volume":          {Name: "dev", Image: "alpine", Mounts: []Mount{{Type: MountOverlay, Source: "basevol", Target: "/data", Perms: PermsHost}}},
		"scratch without the overlay":  {Name: "dev", Image: "alpine", Workspace: "/tmp/ws", WorkspaceScratch: true},
		"scratch without a workspace":  {Name: "dev", Image: "alpine", WorkspaceOverlay: true, WorkspaceScratch: true},
		"scratch on a read-only mount": {Name: "dev", Image: "alpine", Mounts: []Mount{{Type: MountOverlay, Source: "/tmp/base", Target: "/work", Scratch: true, ReadOnly: true}}},
	} {
		if err := sp.Validate(); err == nil {
			t.Errorf("%s: Validate = nil", name)
		}
	}
}

// rungvx refuses a memory limit under 6m, and since v0.36 a part of a
// byte, which it took for no limit at all before.
func TestMemoryLimitMinimum(t *testing.T) {
	for mem, ok := range map[string]bool{
		"": true, "0": true, "0.0": true, "0m": true, "6m": true, "6144k": true, "6291456": true, "512m": true, "1.5g": true, "2G": true,
		"0.5b": false, "0.5": false, "5m": false, "5.9m": false, "6143k": false, "1": false, "0.001g": false,
	} {
		err := Spec{Name: "dev", Image: "alpine", Memory: mem}.Validate()
		if ok && err != nil {
			t.Errorf("Memory %q: Validate = %v", mem, err)
		}
		if !ok && (err == nil || !strings.Contains(err.Error(), "6m")) {
			t.Errorf("Memory %q: Validate = %v, want the minimum's error", mem, err)
		}
	}
}

// The workspace keeps this computer's modes as a bind mount does, and
// where its changes stay in memory, as an overlay does.
func TestWorkspacePermsArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perms=host is for Unix hosts")
	}
	bind := Spec{Name: "dev", Image: "alpine", User: UserHost, Workspace: "/tmp/ws", WorkspacePerms: PermsHost}
	if err := bind.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got, want := bind.RunArgs(Paths{}), []string{"run", "--name", "dev", "--user", "host",
		"--mount", "type=bind,src=/tmp/ws,dst=/workspace,perms=host", "alpine"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RunArgs =\n got  %q\n want %q", got, want)
	}
	// A bind mount's perms=host is v0.32's.
	if !bind.UsesPerms() || !bind.UsesHostPerms() || bind.UsesOverlayOptions() {
		t.Errorf("a bound workspace: UsesPerms %v, UsesHostPerms %v, UsesOverlayOptions %v", bind.UsesPerms(), bind.UsesHostPerms(), bind.UsesOverlayOptions())
	}
	if err := CheckFeatures(bind, rungv.Features{HostUser: true}); err == nil || !strings.Contains(err.Error(), "v0.32") {
		t.Errorf("CheckFeatures = %v, want the v0.32 error", err)
	}

	ro := bind
	ro.WorkspaceRO, ro.WorkspaceSymlinks = true, SymlinksContained
	if got := strings.Join(ro.RunArgs(Paths{}), " "); !strings.Contains(got, "type=bind,src=/tmp/ws,dst=/workspace,readonly,symlinks=contained,perms=host") {
		t.Errorf("RunArgs of a read-only workspace: %s", got)
	}

	// An overlay's is v0.35's.
	over := Spec{Name: "dev", Image: "alpine", Workspace: "/tmp/ws", WorkspaceOverlay: true, WorkspacePerms: PermsHost}
	if err := over.Validate(); err != nil {
		t.Fatalf("Validate of an overlay: %v", err)
	}
	if got := strings.Join(over.RunArgs(Paths{}), " "); !strings.Contains(got, "type=overlay,src=/tmp/ws,dst=/workspace,driver=hostfs,perms=host") {
		t.Errorf("RunArgs of an overlay: %s", got)
	}
	if over.UsesPerms() || !over.UsesOverlayOptions() {
		t.Errorf("a workspace kept in memory: UsesPerms %v, UsesOverlayOptions %v", over.UsesPerms(), over.UsesOverlayOptions())
	}

	for name, sp := range map[string]Spec{
		"no workspace":  {Name: "dev", Image: "alpine", WorkspacePerms: PermsHost},
		"unknown mode":  {Name: "dev", Image: "alpine", Workspace: "/tmp/ws", WorkspacePerms: "guest"},
		"virtual links": {Name: "dev", Image: "alpine", Workspace: "/tmp/ws", WorkspacePerms: PermsHost, WorkspaceSymlinks: SymlinksVirtual},
		"a comma":       {Name: "dev", Image: "alpine", Workspace: "/tmp/w,s", WorkspacePerms: PermsHost},
	} {
		if err := sp.Validate(); err == nil {
			t.Errorf("%s: Validate = nil", name)
		}
	}
}
