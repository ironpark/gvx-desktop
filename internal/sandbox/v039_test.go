package sandbox

import (
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// A rungvx that takes structured -net options (v0.39+) is given the
// network in one -net, in place of the flags it deprecates; an older one
// keeps the flags it knows.
func TestNetSpecArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host paths of this test are Unix paths")
	}
	nat := Spec{Name: "web", Image: "alpine", IsolateLAN: true, NetTXBPS: 1000, NetRXBPS: 2000, NATPolicyFile: "/etc/gvx/policy,v2.yaml"}
	if got, want := nat.RunArgs(Paths{}), []string{"run", "--name", "web",
		"-isolate-lan", "--net-tx-bps", "1000", "--net-rx-bps", "2000", "--nat-policy-file", "/etc/gvx/policy,v2.yaml", "alpine"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RunArgs (v0.38) = %q, want %q", got, want)
	}
	const spec = `nat,isolate-lan,policy="/etc/gvx/policy,v2.yaml",tx-bps=1000,rx-bps=2000`
	if got, want := nat.RunArgs(Paths{NetSpec: true}), []string{"run", "--name", "web", "-net", spec, "alpine"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RunArgs (v0.39) = %q, want %q", got, want)
	}
	if got := nat.RestoreArgs("/ck", Paths{NetSpec: true}); !slices.Contains(got, spec) || slices.Contains(got, "-isolate-lan") {
		t.Errorf("RestoreArgs (v0.39) = %q, want the -net spec alone", got)
	}

	// The default network with no options needs no -net at all.
	plain := Spec{Name: "web", Image: "alpine"}
	if got := plain.RunArgs(Paths{NetSpec: true}); slices.Contains(got, "-net") {
		t.Errorf("RunArgs of a plain NAT sandbox has -net: %q", got)
	}

	// WireGuard takes its file in the spec; LAN isolation is of NAT only.
	wg := Spec{Name: "vpn", Image: "alpine", Network: "wg", WGConf: "/etc/wg0.conf", IsolateLAN: true}
	if got, want := wg.RunArgs(Paths{NetSpec: true}), []string{"run", "--name", "vpn", "-net", "wg,conf=/etc/wg0.conf", "alpine"}; !reflect.DeepEqual(got, want) {
		t.Errorf("RunArgs (wg, v0.39) = %q, want %q", got, want)
	}
	if got := strings.Join(wg.RunArgs(Paths{}), " "); !strings.Contains(got, "-net wg -wg-conf /etc/wg0.conf -isolate-lan") {
		t.Errorf("RunArgs (wg, v0.38) = %s", got)
	}

	none := Spec{Name: "off", Image: "alpine", Network: "none"}
	if got := strings.Join(none.RunArgs(Paths{NetSpec: true}), " "); !strings.Contains(got, "-net none") {
		t.Errorf("RunArgs (none, v0.39) = %s", got)
	}
}

// Where rungvx reads quotes in a mount's spec (v0.39+), a path that a comma
// would split goes in quotes; plain paths, and every path for an older
// rungvx, go as they are.
func TestMountSpecQuoting(t *testing.T) {
	m := Mount{Type: MountBind, Source: `/data/a,b`, Target: "/mnt", Symlinks: SymlinksContained}
	if got, want := m.args(true), []string{"--mount", `type=bind,src="/data/a,b",dst=/mnt,symlinks=contained`}; !reflect.DeepEqual(got, want) {
		t.Errorf("args(quote) = %q, want %q", got, want)
	}
	if got, want := m.args(false), []string{"--mount", `type=bind,src=/data/a,b,dst=/mnt,symlinks=contained`}; !reflect.DeepEqual(got, want) {
		t.Errorf("args() = %q, want %q", got, want)
	}
	for in, want := range map[string]string{
		`/plain/path`:          `/plain/path`,
		`C:\Users\O'Brien\src`: `C:\Users\O'Brien\src`,
		`'quoted`:              `"'quoted"`,
		`"q"uote`:              `"""q""uote"`,
		` padded`:              `" padded"`,
		`/k=v`:                 `"/k=v"`,
		``:                     ``,
	} {
		if got := kvValue(in, true); got != want {
			t.Errorf("kvValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNoAtimeVolume(t *testing.T) {
	m := Mount{Type: MountVolume, Source: "pgdata", Target: "/var/lib/postgresql/data", NoAtime: true}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got, want := m.args(false), []string{"--mount", "type=volume,src=pgdata,dst=/var/lib/postgresql/data,noatime"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
	if err := (Mount{Type: MountTmpfs, Target: "/tmp", NoAtime: true}).Validate(); err == nil {
		t.Error("Validate accepted noatime on a tmpfs mount")
	}
	s := Spec{Name: "db", Image: "postgres", Mounts: []Mount{m}}
	if err := CheckFeatures(s, rungv.Features{}); err == nil || !strings.Contains(err.Error(), "v0.38") {
		t.Errorf("CheckFeatures = %v, want the v0.38 error", err)
	}
	if err := CheckFeatures(s, rungv.Features{NoAtime: true}); err != nil {
		t.Errorf("CheckFeatures with NoAtime = %v", err)
	}
	// rungvx mount add does not take noatime from the app: such a volume
	// is not attached live, but on the next start.
	st := State{Status: Running, Control: true, VolumeAttach: true}
	running := Spec{Name: "db", Image: "postgres"}
	if _, ok := ComputeLiveDiff(running, s, st); ok {
		t.Error("a noatime volume was attached live")
	}
}
