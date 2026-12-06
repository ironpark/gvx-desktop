package sandbox

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

func TestOverlayMountArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host paths of this test are Unix paths")
	}
	s := Spec{Name: "dev", Image: "alpine", Mounts: []Mount{
		{Type: MountOverlay, Source: "/tmp/base", Target: "/work"},
		{Type: MountOverlay, Source: "/tmp/base", Target: "/work2", Size: "64m"},
		{Type: MountOverlay, Source: "/tmp/base", Target: "/work3", Upper: "branch"},
		{Type: MountOverlay, Source: "basevol", Target: "/data", Upper: "branch2"},
		{Type: MountOverlay, Source: "basevol", Target: "/data2"},
	}}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	want := []string{
		"run", "--name", "dev",
		"--mount", "type=overlay,src=/tmp/base,dst=/work,driver=hostfs",
		"--mount", "type=overlay,src=/tmp/base,dst=/work2,driver=hostfs,tmpfs-size=64m",
		"--mount", "type=overlay,src=/tmp/base,dst=/work3,driver=hostfs,upper=branch",
		"--mount", "type=overlay,src=basevol,dst=/data,upper=branch2",
		"--mount", "type=overlay,src=basevol,dst=/data2",
		"alpine",
	}
	if got := s.RunArgs(Paths{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("RunArgs =\n got  %q\n want %q", got, want)
	}
	// The volumes of an overlay are its volume base and its upper.
	if got, want := s.Volumes(), []string{"branch", "basevol", "branch2", "basevol"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Volumes = %q, want %q", got, want)
	}
	// Only a host folder under an overlay needs v0.32.
	if !s.UsesHostOverlay() || s.UsesHostPerms() {
		t.Errorf("an overlay over a host folder: UsesHostOverlay %v, UsesHostPerms %v", s.UsesHostOverlay(), s.UsesHostPerms())
	}
	if err := CheckFeatures(s, rungv.Features{}); err == nil || !strings.Contains(err.Error(), "v0.32") {
		t.Errorf("CheckFeatures = %v, want the v0.32 error", err)
	}
	vol := Spec{Name: "dev", Image: "alpine", Mounts: []Mount{{Type: MountOverlay, Source: "basevol", Target: "/data"}}}
	if vol.UsesHostOverlay() {
		t.Error("UsesHostOverlay = true for an overlay over a volume")
	}

	for name, m := range map[string]Mount{
		"no base":           {Type: MountOverlay, Target: "/work"},
		"read-only":         {Type: MountOverlay, Source: "/tmp/base", Target: "/work", ReadOnly: true},
		"upper is base":     {Type: MountOverlay, Source: "basevol", Target: "/work", Upper: "basevol"},
		"upper is a path":   {Type: MountOverlay, Source: "/tmp/base", Target: "/work", Upper: "/tmp/upper"},
		"size and upper":    {Type: MountOverlay, Source: "/tmp/base", Target: "/work", Upper: "branch", Size: "1g"},
		"comma":             {Type: MountOverlay, Source: "/tmp/a,b", Target: "/work"},
		"upper on a bind":   {Type: MountBind, Source: "/tmp/base", Target: "/work", Upper: "branch"},
		"perms on volume":   {Type: MountVolume, Source: "data", Target: "/data", Perms: PermsHost},
		"perms unknown":     {Type: MountBind, Source: "/tmp/base", Target: "/work", Perms: "guest"},
		"overlay no target": {Type: MountOverlay, Source: "/tmp/base"},
	} {
		if err := (Spec{Name: "dev", Image: "alpine", Mounts: []Mount{m}}).Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, m)
		}
	}
}

func TestHostPermsUmaskAndCPUProfileArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perms=host is for Unix hosts")
	}
	s := Spec{
		Name: "dev", Image: "alpine", Umask: "0002", CPUProfile: "portable",
		Workspace: "/tmp/proj", WorkspaceOverlay: true,
		Mounts: []Mount{
			{Type: MountBind, Source: "/tmp/a", Target: "/a", Perms: PermsHost},
			{Type: MountBind, Source: "/tmp/b", Target: "/b", ReadOnly: true, Symlinks: SymlinksContained, Perms: PermsHost},
		},
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	run := strings.Join(s.RunArgs(Paths{}), " ")
	for _, want := range []string{
		"--cpu-profile portable",
		"--umask 0002",
		"--mount type=overlay,src=/tmp/proj,dst=/workspace,driver=hostfs",
		"--mount type=bind,src=/tmp/a,dst=/a,perms=host",
		"--mount type=bind,src=/tmp/b,dst=/b,readonly,symlinks=contained,perms=host",
	} {
		if !strings.Contains(run, want) {
			t.Errorf("RunArgs lacks %q:\n%s", want, run)
		}
	}
	if strings.Contains(run, "-workspace") {
		t.Errorf("RunArgs mounts the workspace twice:\n%s", run)
	}
	// restore has no --cpu-profile: the guest keeps what its bundle has.
	restore := strings.Join(s.RestoreArgs("/ck", Paths{}), " ")
	if strings.Contains(restore, "--cpu-profile") {
		t.Errorf("RestoreArgs has --cpu-profile:\n%s", restore)
	}
	if !strings.Contains(restore, "--umask 0002") {
		t.Errorf("RestoreArgs lacks --umask:\n%s", restore)
	}

	// The host's own CPU features are the default, and need no flag.
	host := Spec{Name: "dev", Image: "alpine", CPUProfile: "host"}
	if got := strings.Join(host.RunArgs(Paths{}), " "); strings.Contains(got, "--cpu-profile") {
		t.Errorf("RunArgs names the default profile: %s", got)
	}
	if err := CheckFeatures(host, rungv.Features{}); err != nil {
		t.Errorf("CheckFeatures for the default profile = %v", err)
	}

	all := rungv.Features{HostPerms: true, HostOverlay: true, Umask: true, CPUProfile: true, BindSymlinks: true}
	if err := CheckFeatures(s, all); err != nil {
		t.Fatalf("CheckFeatures with every feature = %v", err)
	}
	for want, f := range map[string]rungv.Features{
		"perms=host":    {HostOverlay: true, Umask: true, CPUProfile: true, BindSymlinks: true},
		"host folder":   {HostPerms: true, Umask: true, CPUProfile: true, BindSymlinks: true},
		"--umask":       {HostPerms: true, HostOverlay: true, CPUProfile: true, BindSymlinks: true},
		"--cpu-profile": {HostPerms: true, HostOverlay: true, Umask: true, BindSymlinks: true},
	} {
		if err := CheckFeatures(s, f); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckFeatures without %s = %v", want, err)
		}
	}

	for name, bad := range map[string]Spec{
		"umask":             {Name: "dev", Image: "alpine", Umask: "0888"},
		"umask word":        {Name: "dev", Image: "alpine", Umask: "guest"},
		"profile":           {Name: "dev", Image: "alpine", CPUProfile: "x86-64-v9"},
		"overlay read-only": {Name: "dev", Image: "alpine", Workspace: "/tmp/proj", WorkspaceOverlay: true, WorkspaceRO: true},
		"overlay symlinks":  {Name: "dev", Image: "alpine", Workspace: "/tmp/proj", WorkspaceOverlay: true, WorkspaceSymlinks: SymlinksContained},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, bad)
		}
	}
	if err := (Spec{Name: "dev", Image: "alpine", Umask: "host"}).Validate(); err != nil {
		t.Errorf("umask host: %v", err)
	}
}

func TestUnixGuestPorts(t *testing.T) {
	for _, p := range []string{
		"8080:unix:/run/app.sock",
		"127.0.0.1:8080:unix:/run/app.sock",
		"0:unix:/run/app.sock",
		"unix:/tmp/h.sock:unix:/run/app.sock",
		"unix:~/gvx/h.sock:unix:/run/app.sock",
	} {
		if err := ValidatePort(p); err != nil {
			t.Errorf("ValidatePort(%q) = %v", p, err)
		}
	}
	for _, p := range []string{
		"8080:unix:app.sock",
		"8080:unix:/",
		"8080:unix:",
		"unix::unix:/run/app.sock",
		"99999:unix:/run/app.sock",
		"web:unix:/run/app.sock",
		"8080:unix:/run/a,b.sock",
	} {
		if err := ValidatePort(p); err == nil {
			t.Errorf("ValidatePort(%q) accepted it", p)
		}
	}

	s := Spec{Name: "dev", Image: "alpine", Ports: []string{"8080:80", "unix:/tmp/gvxd/a.sock:8000", "9000:unix:/run/app.sock", "unix:/tmp/gvxd/h.sock:unix:/run/app.sock"}}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !s.UsesUnixGuestPorts() {
		t.Error("UsesUnixGuestPorts = false")
	}
	if (Spec{Ports: []string{"8080:80", "unix:/tmp/a.sock:8000"}}).UsesUnixGuestPorts() {
		t.Error("UsesUnixGuestPorts = true for ports to guest ports")
	}
	if got, want := s.UnixSockets(), []string{"/tmp/gvxd/a.sock", "/tmp/gvxd/h.sock"}; !reflect.DeepEqual(got, want) {
		t.Errorf("UnixSockets = %q, want %q", got, want)
	}
	if err := CheckFeatures(s, rungv.Features{}); err == nil || !strings.Contains(err.Error(), "v0.30") {
		t.Errorf("CheckFeatures = %v, want the v0.30 error", err)
	}
	if err := CheckFeatures(s, rungv.Features{UnixGuestPorts: true}); err != nil {
		t.Errorf("CheckFeatures with UnixGuestPorts = %v", err)
	}
	// A port to a guest socket is bound at start: not one to add to a
	// running sandbox.
	if portSpecAllowedLive("9000:unix:/run/app.sock", nil) {
		t.Error("portSpecAllowedLive accepts a port to a guest socket")
	}
}

func TestPortLinesToGuestSockets(t *testing.T) {
	var st State
	for _, l := range []string{
		"rungvx: publishing 127.0.0.1:29001 -> unix:/tmp/a.sock",
		"rungvx: publishing unix:/host/h.sock -> unix:/tmp/a.sock",
		"rungvx: publishing unix:/host/t.sock -> 8000/tcp",
		"rungvx: publishing 127.0.0.1:29002 -> 8000/tcp",
		"rungvx: publishing unix:/host/my app/s.sock -> unix:/tmp/b.sock",
	} {
		if _, ok := st.portLine(l); !ok {
			t.Fatalf("portLine(%q) is not a port line", l)
		}
	}
	got := map[string]PublishedPort{}
	for _, p := range st.Ports {
		got[p.Host] = p
	}
	if len(got) != 5 {
		t.Fatalf("ports = %+v, want 5", st.Ports)
	}
	if p := got["/host/my app/s.sock"]; p.GuestSocket != "/tmp/b.sock" {
		t.Errorf("port from a host socket with a space in its path = %+v", p)
	}
	if p := got["127.0.0.1:29001"]; p.GuestSocket != "/tmp/a.sock" || p.Proto != "unix" || p.Target() != "unix:/tmp/a.sock" || p.URL() != "" {
		t.Errorf("port to a guest socket = %+v", p)
	}
	if p := got["/host/h.sock"]; p.GuestSocket != "/tmp/a.sock" || p.Target() != "unix:/tmp/a.sock" {
		t.Errorf("socket to a guest socket = %+v", p)
	}
	if p := got["/host/t.sock"]; p.Guest != 8000 || p.Proto != "tcp" || p.Target() != "8000/tcp" {
		t.Errorf("socket to a guest port = %+v", p)
	}
	if p := got["127.0.0.1:29002"]; p.Guest != 8000 || p.URL() != "http://127.0.0.1:29002" {
		t.Errorf("port to a guest port = %+v", p)
	}

	rules := []rungv.PortRule{
		{Proto: "unix", HostIP: "127.0.0.1", HostPort: 29001, GuestSocket: "/tmp/a.sock", Source: "static"},
		{Proto: "unix", HostSocket: "/host/h.sock", GuestSocket: "/tmp/a.sock", Source: "static"},
		{Proto: "tcp", HostIP: "127.0.0.1", HostPort: 29002, GuestPort: 8000, Source: "static"},
	}
	ports := portsFromRules(rules)
	if len(ports) != 3 {
		t.Fatalf("portsFromRules = %+v", ports)
	}
	bySock := map[string]PublishedPort{}
	for _, p := range ports {
		bySock[p.Host] = p
	}
	if p := bySock["127.0.0.1:29001"]; p.GuestSocket != "/tmp/a.sock" || p.Guest != 0 {
		t.Errorf("rule to a guest socket = %+v", p)
	}
	if p := bySock["/host/h.sock"]; p.GuestSocket != "/tmp/a.sock" {
		t.Errorf("socket rule to a guest socket = %+v", p)
	}
}

func TestLiveMountsLeaveOverlaysAndHostPermsToARestart(t *testing.T) {
	a := Mount{Type: MountBind, Source: "/tmp/a", Target: "/a"}
	b := a
	b.Perms = PermsHost
	if mountsEqual(a, b) {
		t.Error("mountsEqual ignores perms")
	}
	o := Mount{Type: MountOverlay, Source: "basevol", Target: "/data"}
	u := o
	u.Upper = "branch"
	if mountsEqual(o, u) {
		t.Error("mountsEqual ignores the upper volume")
	}
	if !mountsEqual(u, u) {
		t.Error("mountsEqual: an overlay differs from itself")
	}
}

// A port that leads to a docker.sock of the guest's gives the DOCKER_HOST
// that reaches the engine there, by socket or by address.
func TestDockerHostOfAPort(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "dind.sock") // absolute as this system writes it
	for _, c := range []struct {
		p    PublishedPort
		want string
	}{
		{PublishedPort{Host: sock, GuestSocket: "/var/run/docker.sock", Proto: "unix"}, "unix://" + filepath.ToSlash(sock)},
		{PublishedPort{Host: "127.0.0.1:2375", GuestSocket: "/run/docker.sock", Proto: "unix"}, "tcp://127.0.0.1:2375"},
		{PublishedPort{Host: "0.0.0.0:2375", GuestSocket: "/var/run/docker.sock", Proto: "unix"}, "tcp://127.0.0.1:2375"},
		{PublishedPort{Host: "127.0.0.1:8080", GuestSocket: "/run/app.sock", Proto: "unix"}, ""},
		{PublishedPort{Host: "127.0.0.1:8080", Guest: 80, Proto: "tcp"}, ""},
	} {
		if got := c.p.DockerHost(); got != c.want {
			t.Errorf("DockerHost of %+v = %q, want %q", c.p, got, c.want)
		}
	}
}

// Sandboxes share a volume that none of them writes, as rungvx lets them:
// the volume under an overlay, and one mounted read-only.
func TestVolumesThatAreOnlyReadAreShared(t *testing.T) {
	over := func(id, upper string) Spec {
		return Spec{ID: id, Name: id, Image: "alpine", Mounts: []Mount{{Type: MountOverlay, Source: "base", Target: "/data", Upper: upper}}}
	}
	uses := over("a", "branch-a").VolumeUses()
	if len(uses) != 2 || uses["base"] || !uses["branch-a"] {
		t.Errorf("uses of an overlay = %v", uses)
	}
	readOnly := Spec{ID: "r", Name: "r", Image: "alpine", Mounts: []Mount{{Type: MountVolume, Source: "base", Target: "/d", ReadOnly: true}}}
	writes := Spec{ID: "w", Name: "w", Image: "alpine", Mounts: []Mount{{Type: MountVolume, Source: "base", Target: "/d"}}}
	root := Spec{ID: "root", Name: "root", Image: "alpine", RootfsVolume: "base"}
	for _, c := range []struct {
		name          string
		running, next Spec
		clash         bool
	}{
		{"two overlays of one base", over("a", "branch-a"), over("b", "branch-b"), false},
		{"two overlays in memory", over("a", ""), over("b", ""), false},
		{"an overlay and a read-only mount", over("a", ""), readOnly, false},
		{"two read-only mounts", readOnly, Spec{ID: "r2", Name: "r2", Image: "alpine", Mounts: readOnly.Mounts}, false},
		{"two overlays that keep their writes in one volume", over("a", "branch"), over("b", "branch"), true},
		{"an overlay of a volume that is written", writes, over("b", ""), true},
		{"a writer of a volume that is read", readOnly, writes, true},
		{"a root volume that is read", over("a", ""), root, true},
	} {
		s := &Supervisor{starting: map[string]Spec{c.running.ID: c.running}}
		if got := s.volumeHolderLocked(c.next) != ""; got != c.clash {
			t.Errorf("%s: clash %v, want %v", c.name, got, c.clash)
		}
	}
}

// A hold keeps the sandboxes of a volume from starting while it is copied,
// and is not given while one of them runs.
func TestHoldVolumes(t *testing.T) {
	spec := Spec{ID: "a", Name: "a", Image: "alpine", Mounts: []Mount{{Type: MountOverlay, Source: "base", Target: "/data"}}}
	s := &Supervisor{starting: map[string]Spec{"a": spec}}
	if _, err := s.HoldVolumes([]string{"base"}); err == nil {
		t.Error("held a volume that a starting sandbox reads")
	}
	s = &Supervisor{}
	release, err := s.HoldVolumes([]string{"base", "other"})
	if err != nil {
		t.Fatal(err)
	}
	if s.held["base"] != 1 {
		t.Errorf("held = %v", s.held)
	}
	release()
	release() // once is all it does
	if len(s.held) != 0 {
		t.Errorf("after release: %v", s.held)
	}
}

// What rungvx refuses of these options is refused before a start, and a
// port to a socket of the guest's needs no network of the guest's.
func TestValidationFollowsRungvx(t *testing.T) {
	base := Spec{Name: "a", Image: "alpine"}
	with := func(f func(*Spec)) Spec { s := base.Clone(); f(&s); return s }
	for name, s := range map[string]Spec{
		"a umask past 0777": with(func(s *Spec) { s.Umask = "1000" }),
		"perms=host with virtual symbolic links": with(func(s *Spec) {
			s.Mounts = []Mount{{Type: MountBind, Source: "/tmp", Target: "/src", Perms: PermsHost, Symlinks: SymlinksVirtual}}
		}),
		"two overlays with one upper": with(func(s *Spec) {
			s.Mounts = []Mount{{Type: MountOverlay, Source: "a", Target: "/a", Upper: "up"}, {Type: MountOverlay, Source: "b", Target: "/b", Upper: "up"}}
		}),
		"the root volume as an upper": with(func(s *Spec) {
			s.RootfsVolume = "root"
			s.Mounts = []Mount{{Type: MountOverlay, Source: "a", Target: "/a", Upper: "root"}}
		}),
		"a TCP port without a network": with(func(s *Spec) { s.Network, s.Ports = "none", []string{"8080:80"} }),
	} {
		if runtime.GOOS == "windows" && strings.Contains(name, "perms=host") {
			continue // refused there for another reason
		}
		if err := s.Validate(); err == nil {
			t.Errorf("%s passed validation", name)
		}
	}
	for name, s := range map[string]Spec{
		"umask 0777": with(func(s *Spec) { s.Umask = "0777" }),
		"umask 22":   with(func(s *Spec) { s.Umask = "22" }),
		"a port to a guest socket without a network": with(func(s *Spec) {
			s.Network, s.Ports = "none", []string{"127.0.0.1:2375:unix:/var/run/docker.sock"}
		}),
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// One file mounted by itself keeps no permissions of the host's.
	one := filepath.Join(t.TempDir(), "one.conf")
	_ = os.WriteFile(one, nil, 0o600)
	if runtime.GOOS != "windows" {
		file := with(func(s *Spec) {
			s.Mounts = []Mount{{Type: MountBind, Source: one, Target: "/etc/one.conf", Perms: PermsHost}}
		})
		folder := with(func(s *Spec) {
			s.Mounts = []Mount{{Type: MountBind, Source: filepath.Dir(one), Target: "/etc/one", Perms: PermsHost}}
		})
		if err := file.Prepare(); err == nil || folder.Prepare() != nil {
			t.Errorf("perms=host of one file: %v, of a folder: %v", err, folder.Prepare())
		}
	}
	// A perms mode is an option a rungvx before v0.32 does not take, the
	// default one written out as much as the other.
	virtual := with(func(s *Spec) {
		s.Mounts = []Mount{{Type: MountBind, Source: "/tmp", Target: "/src", Perms: SymlinksVirtual}}
	})
	if err := CheckFeatures(virtual, rungv.Features{}); err == nil || !strings.Contains(err.Error(), "v0.32") {
		t.Errorf("perms=virtual on an old rungvx: %v", err)
	}
	// A restart policy is the app's own, and no change of a run.
	running := with(func(s *Spec) { s.Memory = "1g" })
	edited := with(func(s *Spec) { s.Memory, s.Restart = "1g", RestartAlways })
	if _, ok := ComputeLiveDiff(running, edited, State{}); !ok {
		t.Error("a change of the restart policy alone asks for a restart")
	}
	if _, ok := LiveUpdate(running, edited); !ok {
		t.Error("a change of the restart policy alone is no live update")
	}
}

// A bundle restores under the name it was taken with, which rungvx keeps
// its host mounts by, whatever the sandbox is called by then.
func TestRestoreRunsUnderTheNameOfTheBundle(t *testing.T) {
	dir := t.TempDir()
	renamed := Spec{ID: "a", Name: "db-2", Image: "alpine"}
	if n := (SnapshotNote{Spec: Spec{Name: "db", Image: "alpine"}}).RunName(); n != "db" {
		t.Errorf("the name of a note = %q", n)
	}
	if n := (SnapshotNote{Spec: renamed, Name: "db"}).RunName(); n != "db" {
		t.Errorf("the name of a note that says another = %q", n)
	}
	if n := (SnapshotNote{Spec: renamed, Name: "--evil"}).RunName(); n != "db-2" {
		t.Errorf("the name of a note that says no name = %q", n)
	}
	if err := WriteSnapshotNote(dir, SnapshotNote{Spec: renamed, Name: "db"}); err != nil {
		t.Fatal(err)
	}
	note, ok := ReadSnapshotNote(dir)
	if !ok {
		t.Fatal("the note does not read")
	}
	run := renamed
	run.Name = note.RunName()
	args := run.RestoreArgs(dir, Paths{})
	if i := slices.Index(args, "--name"); i < 0 || args[i+1] != "db" {
		t.Errorf("restore arguments = %v", args)
	}
}
