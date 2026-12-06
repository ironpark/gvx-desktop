package sandbox

import (
	"reflect"
	"runtime"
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
	} {
		if _, ok := st.portLine(l); !ok {
			t.Fatalf("portLine(%q) is not a port line", l)
		}
	}
	got := map[string]PublishedPort{}
	for _, p := range st.Ports {
		got[p.Host] = p
	}
	if len(got) != 4 {
		t.Fatalf("ports = %+v, want 4", st.Ports)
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
	for _, c := range []struct {
		p    PublishedPort
		want string
	}{
		{PublishedPort{Host: "/Users/me/dind.sock", GuestSocket: "/var/run/docker.sock", Proto: "unix"}, "unix:///Users/me/dind.sock"},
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
