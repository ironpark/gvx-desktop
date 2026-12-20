package engine

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/overlay"
	"github.com/ironpark/gvx-desktop/internal/overlay/guestcfg"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"golang.org/x/net/dns/dnsmessage"
)

func TestWithOverlayRunsNetinitInFront(t *testing.T) {
	spec := sandbox.Spec{
		ID:            "c1",
		Image:         "alpine",
		SetEntrypoint: true,
		Entrypoint:    "/docker-entrypoint.sh",
		Command:       rungv.FormatArgs([]string{"nginx", "-g", "daemon off;"}),
		Env:           []string{"A=1", "HOME=/data", "GVX_NET=stale"},
		User:          "app:app",
		Mounts:        []sandbox.Mount{{Type: sandbox.MountVolume, Source: "v", Target: "/v"}},
		ExtraArgs:     "-read-only",
	}
	cfg := guestcfg.Config{PrivateKey: make([]byte, 32), HubPublicKey: make([]byte, 32), Endpoint: "10.0.2.2:5000", Addresses: []string{"10.89.1.2/24"}}
	// Extra hosts alone: netinit runs, with no DNS server.
	hostsOnly, err := overlay.WithNetinit(spec, guestcfg.Config{Hosts: []string{"10.0.0.5\tdb"}}, "/data/netinit.d", netip.AddrPort{})
	if err != nil || hostsOnly.ExtraArgs != "-read-only" || hostsOnly.Entrypoint != guestcfg.Path {
		t.Fatalf("hosts only = %+v, %v", hostsOnly, err)
	}

	out, err := overlay.WithNetinit(spec, cfg, "/data/netinit.d", netip.MustParseAddrPort("127.0.0.1:5353"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Entrypoint != guestcfg.Path || !out.SetEntrypoint {
		t.Fatalf("entrypoint = %q", out.Entrypoint)
	}
	args, _ := rungv.SplitArgs(out.Command)
	if !slices.Equal(args, []string{"/docker-entrypoint.sh", "nginx", "-g", "daemon off;"}) {
		t.Fatalf("command = %q", args)
	}
	if out.User != overlay.NetinitUser {
		t.Fatalf("user = %q, want root named outright for netinit", out.User)
	}
	var enc []string
	for _, kv := range out.Env {
		if v, ok := strings.CutPrefix(kv, guestcfg.EnvVar+"="); ok {
			enc = append(enc, v)
		}
	}
	if len(enc) != 1 {
		t.Fatalf("env = %q", out.Env)
	}
	got, err := guestcfg.Decode(enc[0])
	if err != nil || got.User != "app:app" || !got.KeepHome || got.Endpoint != "10.0.2.2:5000" {
		t.Fatalf("config = %+v, %v", got, err)
	}
	last := out.Mounts[len(out.Mounts)-1]
	if last.Source != "/data/netinit.d" || last.Target != guestcfg.MountDir || !last.ReadOnly || last.Type != sandbox.MountBind {
		t.Fatalf("mount = %+v", last)
	}
	if out.ExtraArgs != "-read-only -host-dns 127.0.0.1:5353" {
		t.Fatalf("extra args = %q", out.ExtraArgs)
	}
	// The container's own record is untouched.
	if spec.User != "app:app" || len(spec.Mounts) != 1 || spec.Entrypoint != "/docker-entrypoint.sh" {
		t.Fatalf("spec changed: %+v", spec)
	}
}

func TestContainersOnUserNetworksJoinTheOverlay(t *testing.T) {
	te := newTestEngine(t)
	// A rungv before v0.42, which has no packet-link NICs: WireGuard.
	te.fake.NoRunFlags = []string{"link-nic", "dns-stub"}
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	if st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "gvxd-app"}); st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	mustCreate := func(name string, body map[string]any) containerCreateResponse {
		t.Helper()
		st, c, raw := createTestContainer(t, te, name, body)
		if st != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, st, raw)
		}
		return c
	}
	web := mustCreate("gvxd-web", map[string]any{
		"Image": "alpine", "Cmd": []string{"sleep", "100"}, "User": "nobody",
		"HostConfig":       map[string]any{"NetworkMode": "gvxd-app"},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{"gvxd-app": map[string]any{"Aliases": []string{"web"}}}},
	})
	db := mustCreate("gvxd-db", map[string]any{
		"Image": "alpine", "Cmd": []string{"sleep", "100"},
		"HostConfig":       map[string]any{"NetworkMode": "gvxd-app"},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{"gvxd-app": map[string]any{"IPAMConfig": map[string]any{"IPv4Address": "10.89.1.50"}}}},
	})
	plain := mustCreate("gvxd-plain", map[string]any{"Image": "alpine", "Cmd": []string{"sleep", "100"}})
	// An image whose USER is not root, as many are (USER app).
	te.fake.addImage("unprivileged:latest", ImageConfig{Cmd: []string{"sh"}, User: "app"})
	api := mustCreate("gvxd-api", map[string]any{
		"Image": "unprivileged", "Cmd": []string{"sleep", "100"},
		"HostConfig": map[string]any{"NetworkMode": "gvxd-app"},
	})
	for _, id := range []string{web.ID, db.ID, plain.ID, api.ID} {
		if st, body := te.do(t, http.MethodPost, "/containers/"+id+"/start", nil); st != http.StatusNoContent {
			t.Fatalf("start = %d %s", st, body)
		}
	}

	specs := map[string]sandbox.Spec{}
	for _, s := range te.fake.Started() {
		specs[s.ID] = s
	}
	cfgOf := func(s sandbox.Spec) guestcfg.Config {
		t.Helper()
		for _, kv := range s.Env {
			if v, ok := strings.CutPrefix(kv, guestcfg.EnvVar+"="); ok {
				c, err := guestcfg.Decode(v)
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
		}
		t.Fatalf("%s has no overlay config: %+v", s.Name, s)
		return guestcfg.Config{}
	}
	wcfg := cfgOf(specs[web.ID])
	if !slices.Equal(wcfg.Addresses, []string{"10.89.1.2/24"}) || wcfg.User != "nobody" || specs[web.ID].User != overlay.NetinitUser {
		t.Fatalf("web config = %+v, user %q", wcfg, specs[web.ID].User)
	}
	// The image's USER goes to netinit to drop to, and the sandbox is still
	// started as root: given no user, rungv would start it as the image's
	// USER, and netinit could then set up nothing.
	if acfg := cfgOf(specs[api.ID]); acfg.User != "app" || specs[api.ID].User != overlay.NetinitUser {
		t.Fatalf("api config = %+v, sandbox user %q", acfg, specs[api.ID].User)
	}
	args := specs[web.ID].ExtraArgs
	wantMTU := 60000
	validTune := strings.Contains(args, "-tune net.nat.mtu=60080")
	if runtime.GOOS == "windows" {
		wantMTU = 1420
		validTune = !strings.Contains(args, "net.nat.mtu=")
	}
	if !strings.Contains(args, "-host-dns 127.0.0.1:") || !validTune || wcfg.MTU != wantMTU {
		t.Fatalf("web extra args = %q, mtu %d", specs[web.ID].ExtraArgs, wcfg.MTU)
	}
	if dcfg := cfgOf(specs[db.ID]); !slices.Equal(dcfg.Addresses, []string{"10.89.1.50/24"}) {
		t.Fatalf("db addresses = %v", dcfg.Addresses)
	}
	if p := specs[plain.ID]; p.Entrypoint == guestcfg.Path || strings.Contains(p.ExtraArgs, "host-dns") {
		t.Fatalf("a container on the default bridge joined the overlay: %+v", p)
	}
	// Verify the netinit mount is a read-only directory holding netinit + .gvx_meta.
	var netMount *sandbox.Mount
	for i := range specs[web.ID].Mounts {
		if specs[web.ID].Mounts[i].Target == guestcfg.MountDir {
			netMount = &specs[web.ID].Mounts[i]
			break
		}
	}
	if netMount == nil || netMount.Type != sandbox.MountBind || !netMount.ReadOnly {
		t.Fatalf("web netinit mount = %+v", netMount)
	}
	for _, name := range []string{guestcfg.BinaryName, ".gvx_meta"} {
		if _, err := os.Stat(filepath.Join(netMount.Source, name)); err != nil {
			t.Fatalf("netinit mount dir missing %s: %v", name, err)
		}
	}

	fab := te.ovl.fab
	if fab == nil {
		t.Fatal("no overlay")
	}
	web2 := netip.MustParseAddr("10.89.1.2")
	db50 := netip.MustParseAddr("10.89.1.50")
	if !fab.CanReach(web2, db50) {
		t.Fatal("web cannot reach db")
	}

	// The network shows the subnet and the addresses.
	_, body := te.do(t, http.MethodGet, "/networks/gvxd-app", nil)
	var n dockerNetwork
	_ = json.Unmarshal(body, &n)
	if len(n.IPAM.Config) != 1 || n.IPAM.Config[0].Subnet != "10.89.1.0/24" || n.Containers[db.ID].IPv4Address != "10.89.1.50/24" {
		t.Fatalf("network = %s", body)
	}

	// db stops: web can no longer reach it.
	if st, body := te.do(t, http.MethodPost, "/containers/"+db.ID+"/stop?t=0", nil); st != http.StatusNoContent {
		t.Fatalf("stop = %d %s", st, body)
	}
	waitFor(t, func() bool { return !fab.CanReach(web2, db50) })

	// Disconnecting web from the network updates its record.
	if st, body := te.do(t, http.MethodPost, "/networks/gvxd-app/disconnect", map[string]any{"Container": web.ID}); st != http.StatusOK {
		t.Fatalf("disconnect = %d %s", st, body)
	}
	_, body = te.do(t, http.MethodGet, "/containers/"+web.ID+"/json", nil)
	var ins containerInspectResponse
	_ = json.Unmarshal(body, &ins)
	if _, ok := ins.NetworkSettings.Networks["gvxd-app"]; ok {
		t.Fatalf("web still shows gvxd-app: %s", body)
	}
	// And connecting it back gives it an address again.
	if st, body := te.do(t, http.MethodPost, "/networks/gvxd-app/connect", map[string]any{"Container": web.ID}); st != http.StatusOK {
		t.Fatalf("connect = %d %s", st, body)
	}
	_, body = te.do(t, http.MethodGet, "/containers/"+web.ID+"/json", nil)
	ins = containerInspectResponse{}
	_ = json.Unmarshal(body, &ins)
	if ep := ins.NetworkSettings.Networks["gvxd-app"]; ep.IPAddress == "" || ep.Gateway != "10.89.1.1" {
		t.Fatalf("web after connect = %+v", ep)
	}
	if st, _ := te.do(t, http.MethodPost, "/networks/gvxd-app/connect", map[string]any{"Container": web.ID}); st != http.StatusForbidden {
		t.Fatalf("second connect = %d, want 403", st)
	}
}

func startedConfig(t *testing.T, te *testEngine, id string) (sandbox.Spec, guestcfg.Config, bool) {
	t.Helper()
	var spec sandbox.Spec
	found := false
	for _, s := range te.fake.Started() {
		if s.ID == id {
			spec, found = s, true
		}
	}
	if !found {
		t.Fatalf("%s did not start", id)
	}
	for _, kv := range spec.Env {
		if v, ok := strings.CutPrefix(kv, guestcfg.EnvVar+"="); ok {
			c, err := guestcfg.Decode(v)
			if err != nil {
				t.Fatal(err)
			}
			return spec, c, true
		}
	}
	return spec, guestcfg.Config{}, false
}

func TestExtraHostsAndInternalNetworks(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	for _, n := range []map[string]any{{"Name": "gvxd-int", "Internal": true}, {"Name": "gvxd-pub"}} {
		if st, body := te.do(t, http.MethodPost, "/networks/create", n); st != http.StatusCreated {
			t.Fatalf("network create = %d %s", st, body)
		}
	}
	create := func(name string, body map[string]any) string {
		t.Helper()
		st, c, raw := createTestContainer(t, te, name, body)
		if st != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, st, raw)
		}
		if st, raw := te.do(t, http.MethodPost, "/containers/"+c.ID+"/start", nil); st != http.StatusNoContent {
			t.Fatalf("start %s = %d %s", name, st, raw)
		}
		return c.ID
	}
	hosts := create("gvxd-hosts", map[string]any{"Image": "alpine", "HostConfig": map[string]any{
		"ExtraHosts": []string{"db:10.0.0.5", "host.docker.internal:host-gateway"}}})
	internal := create("gvxd-internal", map[string]any{"Image": "alpine", "HostConfig": map[string]any{"NetworkMode": "gvxd-int"}})
	both := create("gvxd-both", map[string]any{"Image": "alpine", "HostConfig": map[string]any{"NetworkMode": "gvxd-int"},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{"gvxd-int": map[string]any{}, "gvxd-pub": map[string]any{}}}})

	spec, cfg, ok := startedConfig(t, te, hosts)
	if !ok || cfg.HasLink() || !slices.Equal(cfg.Hosts, []string{"10.0.0.5\tdb", "10.0.2.2\thost.docker.internal"}) || strings.Contains(spec.ExtraArgs, "host-dns") {
		t.Fatalf("extra hosts on the bridge = %+v (%v), extra args %q", cfg, ok, spec.ExtraArgs)
	}
	if _, cfg, _ := startedConfig(t, te, internal); !cfg.Isolated || !cfg.HasLink() {
		t.Fatalf("internal = %+v", cfg)
	}
	if _, cfg, _ := startedConfig(t, te, both); cfg.Isolated || len(cfg.Addresses) != 2 {
		t.Fatalf("internal and public = %+v", cfg)
	}

	if st, raw, _ := createTestContainer(t, te, "gvxd-bad", map[string]any{"Image": "alpine", "HostConfig": map[string]any{"ExtraHosts": []string{"nope"}}}); st != http.StatusBadRequest {
		t.Fatalf("bad extra host = %d %+v", st, raw)
	}
}

// A container on a user network has netinit make /etc/resolv.conf name the
// DNS relay, which knows the other containers' names: an image may ship a
// resolv.conf of its own (Debian's names 1.1.1.1), and rungv keeps it. A
// container that mounts its own resolv.conf, or a directory over /etc, keeps
// what it mounted, and netinit must not write through to the host.
func TestUserNetworksNameTheDNSRelay(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	if st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "gvxd-dns"}); st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	own := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(own, []byte("nameserver 192.0.2.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	etc := t.TempDir()
	for _, c := range []struct {
		name string
		hc   map[string]any
		want string
	}{
		{"gvxd-dns-net", map[string]any{"NetworkMode": "gvxd-dns"}, overlay.DNSRelay},
		// netinit binds a copy over the read-only root's file.
		{"gvxd-dns-ro", map[string]any{"NetworkMode": "gvxd-dns", "ReadonlyRootfs": true}, overlay.DNSRelay},
		{"gvxd-dns-own", map[string]any{"NetworkMode": "gvxd-dns", "Binds": []string{own + ":/etc/resolv.conf:ro"}}, ""},
		{"gvxd-dns-etc", map[string]any{"NetworkMode": "gvxd-dns", "Binds": []string{etc + ":/etc/"}}, ""},
		// No user network, so no DNS server of its own for the relay to ask.
		{"gvxd-dns-hosts", map[string]any{"ExtraHosts": []string{"db:10.0.0.5"}}, ""},
	} {
		st, ctr, raw := createTestContainer(t, te, c.name, map[string]any{"Image": "alpine", "Cmd": []string{"sleep", "100"}, "HostConfig": c.hc})
		if st != http.StatusCreated {
			t.Fatalf("create %s = %d %s", c.name, st, raw)
		}
		if st, body := te.do(t, http.MethodPost, "/containers/"+ctr.ID+"/start", nil); st != http.StatusNoContent {
			t.Fatalf("start %s = %d %s", c.name, st, body)
		}
		if _, cfg, ok := startedConfig(t, te, ctr.ID); !ok || cfg.DNS != c.want {
			t.Errorf("%s: DNS = %q (netinit %v), want %q", c.name, cfg.DNS, ok, c.want)
		}
	}
}

// A rungv without -tune keeps eth0 at 1500, so the link stays at 1420.
func TestOverlayWithoutTune(t *testing.T) {
	te := newTestEngine(t)
	te.fake.NoRunFlags = []string{"tune", "link-nic"}
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "gvxd-nt"})
	_, c, raw := createTestContainer(t, te, "gvxd-nt1", map[string]any{"Image": "alpine", "HostConfig": map[string]any{"NetworkMode": "gvxd-nt"}})
	if c.ID == "" {
		t.Fatalf("create: %s", raw)
	}
	te.do(t, http.MethodPost, "/containers/"+c.ID+"/start", nil)
	spec, cfg, ok := startedConfig(t, te, c.ID)
	if !ok || cfg.MTU != 1420 || strings.Contains(spec.ExtraArgs, "-tune") {
		t.Fatalf("mtu %d, extra args %q", cfg.MTU, spec.ExtraArgs)
	}
}

// A restart's join is not undone by the exit of the run before it.
func TestRestartKeepsTheNetwork(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	if st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "gvxd-r"}); st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	var ids []string
	for _, name := range []string{"gvxd-r1", "gvxd-r2"} {
		_, c, raw := createTestContainer(t, te, name, map[string]any{"Image": "alpine", "HostConfig": map[string]any{"NetworkMode": "gvxd-r"}})
		if c.ID == "" {
			t.Fatalf("create: %s", raw)
		}
		te.do(t, http.MethodPost, "/containers/"+c.ID+"/start", nil)
		ids = append(ids, c.ID)
	}
	// The exit's handling stalls after the record stopped running, so the
	// restart's start runs inside it.
	var stalled atomic.Bool
	testHookExitRecorded = func() {
		if stalled.CompareAndSwap(false, true) {
			time.Sleep(1500 * time.Millisecond)
		}
	}
	t.Cleanup(func() { testHookExitRecorded = nil })
	a, b := netip.MustParseAddr("10.89.1.2"), netip.MustParseAddr("10.89.1.3")
	for i := range 3 {
		if st, raw := te.do(t, http.MethodPost, "/containers/"+ids[0]+"/restart?t=0", nil); st != http.StatusNoContent {
			t.Fatalf("restart %d = %d %s", i, st, raw)
		}
		time.Sleep(1600 * time.Millisecond) // let a stalled exit finish
		if !te.ovl.fab.CanReach(a, b) {
			t.Fatalf("after restart %d, the container lost its network", i)
		}
	}
}

func TestNetworkSubnets(t *testing.T) {
	te := newTestEngine(t)
	create := func(body map[string]any) (int, string) {
		st, b := te.do(t, http.MethodPost, "/networks/create", body)
		return st, string(b)
	}
	if st, b := create(map[string]any{"Name": "gvxd-a"}); st != http.StatusCreated {
		t.Fatalf("a = %d %s", st, b)
	}
	if st, b := create(map[string]any{"Name": "gvxd-b", "IPAM": map[string]any{"Config": []map[string]any{{"Subnet": "172.28.0.0/16", "Gateway": "172.28.5.254"}}}}); st != http.StatusCreated {
		t.Fatalf("b = %d %s", st, b)
	}
	if st, b := create(map[string]any{"Name": "gvxd-c", "IPAM": map[string]any{"Config": []map[string]any{{"Subnet": "172.28.3.0/24"}}}}); st != http.StatusForbidden {
		t.Fatalf("overlapping c = %d %s", st, b)
	}
	if st, b := create(map[string]any{"Name": "gvxd-d"}); st != http.StatusCreated {
		t.Fatalf("d = %d %s", st, b)
	}
	a, _ := te.network("gvxd-a")
	b, _ := te.network("gvxd-b")
	d, _ := te.network("gvxd-d")
	if a.Subnet != "10.89.1.0/24" || a.Gateway != "10.89.1.1" || b.Subnet != "172.28.0.0/16" || b.Gateway != "172.28.5.254" || d.Subnet != "10.89.2.0/24" {
		t.Fatalf("subnets: a %s %s, b %s %s, d %s", a.Subnet, a.Gateway, b.Subnet, b.Gateway, d.Subnet)
	}
	// A taken or outside address is refused.
	ep, err := te.connectNetwork("gvxd-b", strings.Repeat("1", 64), nil, "172.28.0.9")
	if err != nil || ep.IPAddress != "172.28.0.9" || ep.IPPrefixLen != 16 {
		t.Fatalf("static = %+v %v", ep, err)
	}
	if _, err := te.connectNetwork("gvxd-b", strings.Repeat("2", 64), nil, "172.28.0.9"); err == nil {
		t.Fatal("a taken address was given twice")
	}
	if _, err := te.connectNetwork("gvxd-b", strings.Repeat("2", 64), nil, "10.0.0.1"); err == nil {
		t.Fatal("an address outside the subnet was given")
	}
	// The gateway is elsewhere, so the first address is free.
	ep, err = te.connectNetwork("gvxd-b", strings.Repeat("2", 64), nil, "")
	if err != nil || ep.IPAddress != "172.28.0.1" {
		t.Fatalf("next = %+v %v", ep, err)
	}
}

func TestNetworksFromBeforeTheOverlayGetSubnets(t *testing.T) {
	dir := t.TempDir()
	cid := strings.Repeat("a", 64)
	old := `{"version":1,"networks":[{"id":"` + strings.Repeat("e", 64) + `","name":"gvxd-old","driver":"bridge","created":"2026-01-01T00:00:00Z","containers":{"` + cid + `":["web"]}}]}`
	if err := os.WriteFile(filepath.Join(dir, "networks.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	te := reopenTestEngine(t, dir, newFakeRunner())
	n, err := te.network("gvxd-old")
	if err != nil || n.Subnet != "10.89.1.0/24" || n.IPs[cid] != "10.89.1.2" {
		t.Fatalf("old network = %+v, %v", n, err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A container on a user network answers to its hostname in any case, as
// docker's resolver has it, and netinit relays docker's embedded DNS
// address to the DNS relay: nginx's "resolver 127.0.0.11" and a Node
// fetch("http://platypus") of a container whose hostname is Platypus (#27).
func TestHostnameAndEmbeddedDNSOnUserNetworks(t *testing.T) {
	// rungvx v0.42 serves 127.0.0.11 itself (-dns-stub); with an older
	// rungv, a relay netinit leaves running does.
	t.Run("dns-stub", func(t *testing.T) { testHostnameAndEmbeddedDNS(t, nil) })
	t.Run("relay", func(t *testing.T) { testHostnameAndEmbeddedDNS(t, []string{"dns-stub", "link-nic"}) })
}

func testHostnameAndEmbeddedDNS(t *testing.T, noRunFlags []string) {
	te := newTestEngine(t)
	te.fake.NoRunFlags = noRunFlags
	stub := !slices.Contains(noRunFlags, "dns-stub")
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	if st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "gvxd-27"}); st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	start := func(name string, body map[string]any) string {
		t.Helper()
		st, c, raw := createTestContainer(t, te, name, body)
		if st != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, st, raw)
		}
		if st, b := te.do(t, http.MethodPost, "/containers/"+c.ID+"/start", nil); st != http.StatusNoContent {
			t.Fatalf("start %s = %d %s", name, st, b)
		}
		return c.ID
	}
	next := start("gvxd-27-next", map[string]any{
		"Image": "alpine", "Cmd": []string{"sleep", "100"}, "Hostname": "Platypus",
		"HostConfig": map[string]any{"NetworkMode": "gvxd-27"},
	})
	proxy := start("gvxd-27-nginx", map[string]any{
		"Image": "alpine", "Cmd": []string{"sleep", "100"},
		"HostConfig": map[string]any{"NetworkMode": "gvxd-27"},
	})

	for _, id := range []string{next, proxy} {
		spec, cfg, ok := startedConfig(t, te, id)
		hasStub := strings.Contains(spec.ExtraArgs, "-dns-stub 127.0.0.11:53")
		switch {
		case !ok:
			t.Errorf("%s did not start with netinit", shortHex(id))
		case stub && (!hasStub || cfg.EmbeddedDNS != ""):
			t.Errorf("%s: extra args %q, embedded DNS relay %q; want -dns-stub and no relay", shortHex(id), spec.ExtraArgs, cfg.EmbeddedDNS)
		case !stub && (hasStub || cfg.EmbeddedDNS != "10.0.2.3:53"):
			t.Errorf("%s: extra args %q, embedded DNS relay %q; want a relay to 10.0.2.3:53", shortHex(id), spec.ExtraArgs, cfg.EmbeddedDNS)
		}
	}
	// Extra hosts alone join no network, so there is nothing to relay to.
	hostsOnly := start("gvxd-27-hosts", map[string]any{
		"Image": "alpine", "Cmd": []string{"sleep", "100"},
		"HostConfig": map[string]any{"ExtraHosts": []string{"db:10.0.0.5"}},
	})
	if spec, cfg, ok := startedConfig(t, te, hostsOnly); !ok || cfg.EmbeddedDNS != "" || strings.Contains(spec.ExtraArgs, "-dns-stub") {
		t.Errorf("extra hosts only: embedded DNS = %q, extra args %q (netinit %v), want none", cfg.EmbeddedDNS, spec.ExtraArgs, ok)
	}

	st, body := te.do(t, http.MethodGet, "/containers/"+next+"/json", nil)
	if st != http.StatusOK {
		t.Fatalf("inspect = %d %s", st, body)
	}
	var ins containerInspectResponse
	if err := json.Unmarshal(body, &ins); err != nil {
		t.Fatal(err)
	}
	ep := ins.NetworkSettings.Networks["gvxd-27"]
	if !slices.Contains(ep.DNSNames, "Platypus") {
		t.Fatalf("DNSNames = %v, want the hostname", ep.DNSNames)
	}

	// The proxy's DNS server, which its relay asks, finds the hostname in
	// lower case.
	spec, _, _ := startedConfig(t, te, proxy)
	_, server, ok := strings.Cut(spec.ExtraArgs, "-host-dns ")
	if !ok {
		t.Fatalf("proxy has no DNS server: %q", spec.ExtraArgs)
	}
	server, _, _ = strings.Cut(server, " ")
	if got := lookupA(t, server, "platypus"); !slices.Equal(got, []string{ep.IPAddress}) {
		t.Fatalf("platypus = %v, want %s", got, ep.IPAddress)
	}
}

// lookupA asks the DNS server at addr, over UDP, for name's A records.
func lookupA(t *testing.T, addr, name string) []string {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 27, RecursionDesired: true})
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
	q, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(q); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("query %s: %v", name, err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(buf[:n]); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range m.Answers {
		if r, ok := a.Body.(*dnsmessage.AResource); ok {
			out = append(out, netip.AddrFrom4(r.A).String())
		}
	}
	return out
}

// With rungvx v0.42, a container on a user network gets a packet-link NIC:
// rungv dials a socket of the app's, whose frames carry the container's
// packets to the others' sockets, with no WireGuard and no NAT MTU to
// raise. The socket goes when the container stops.
func TestContainersOnUserNetworksUsePacketLinks(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:latest", ImageConfig{Cmd: []string{"sh"}})
	if st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "gvxd-pl"}); st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	socks := map[string]string{}
	for _, name := range []string{"gvxd-pl-web", "gvxd-pl-db"} {
		st, c, raw := createTestContainer(t, te, name, map[string]any{
			"Image": "alpine", "Cmd": []string{"sleep", "100"},
			"HostConfig": map[string]any{"NetworkMode": "gvxd-pl"},
		})
		if st != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, st, raw)
		}
		if st, b := te.do(t, http.MethodPost, "/containers/"+c.ID+"/start", nil); st != http.StatusNoContent {
			t.Fatalf("start %s = %d %s", name, st, b)
		}
		spec, cfg, ok := startedConfig(t, te, c.ID)
		if !ok || !cfg.Packet || cfg.PrivateKey != nil || cfg.Endpoint != "" || cfg.MTU != overlay.PacketLinkMTU {
			t.Fatalf("%s: config %+v (netinit %v)", name, cfg, ok)
		}
		args, err := rungv.SplitArgs(spec.ExtraArgs)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(args, "-link-nic")
		if i < 0 || i+1 >= len(args) || slices.Contains(args, "-tune") {
			t.Fatalf("%s: extra args %q, want -link-nic and no -tune", name, args)
		}
		_, rest, _ := strings.Cut(args[i+1], "socket=")
		sock, mtu, _ := strings.Cut(rest, ",")
		if !strings.HasPrefix(args[i+1], "name=gvx0,") || mtu != "mtu=60000" {
			t.Fatalf("%s: -link-nic %q", name, args[i+1])
		}
		socks[c.ID] = sock
	}
	var ids []string
	for id := range socks {
		ids = append(ids, id)
	}
	addrOf := func(id string) string {
		_, cfg, _ := startedConfig(t, te, id)
		p := netip.MustParsePrefix(cfg.Addresses[0])
		return p.Addr().String()
	}
	a, b := ids[0], ids[1]
	ca, err := net.Dial("unix", socks[a])
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	cb, err := net.Dial("unix", socks[b])
	if err != nil {
		t.Fatal(err)
	}
	defer cb.Close()
	time.Sleep(50 * time.Millisecond)

	pkt := make([]byte, 20+30000)
	pkt[0] = 0x45
	src, dst := netip.MustParseAddr(addrOf(a)).As4(), netip.MustParseAddr(addrOf(b)).As4()
	copy(pkt[12:], src[:])
	copy(pkt[16:], dst[:])
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(pkt)))
	if _, err := ca.Write(append(frame, pkt...)); err != nil {
		t.Fatal(err)
	}
	_ = cb.SetReadDeadline(time.Now().Add(5 * time.Second))
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(cb, hdr); err != nil {
		t.Fatalf("the other container read nothing: %v", err)
	}
	got := make([]byte, binary.BigEndian.Uint32(hdr))
	if _, err := io.ReadFull(cb, got); err != nil || !bytes.Equal(got, pkt) {
		t.Fatalf("the other container read %d bytes, %v", len(got), err)
	}

	if st, body := te.do(t, http.MethodPost, "/containers/"+b+"/stop", nil); st != http.StatusNoContent {
		t.Fatalf("stop = %d %s", st, body)
	}
	waitFor(t, func() bool {
		_, err := os.Stat(socks[b])
		return errors.Is(err, os.ErrNotExist)
	})
}
