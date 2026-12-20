package ext

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"
)

const testExtLabel = "io.gvx.extension"

func genAdversarialDockerCreateJSON() homun.Gen[[]byte] {
	// Key variants testing case folding, Unicode simple fold (ſ->s, K->k), and duplicates.
	hostCfgKeys := []string{"HostConfig", "hostconfig", "HOSTCONFIG", "Ho\u017ftConfig"}
	privKeys := []string{"Privileged", "privileged", "PRIVILEGED"}
	labelKeys := []string{"Labels", "labels", "LABELS"}
	netModeVals := []string{"", "bridge", "none", "host", "HOST", "container:other"}
	pidModeVals := []string{"", "host", "container:other"}
	badCaps := []string{"SYS_ADMIN", "NET_ADMIN", "ALL"}
	extLabelVals := []string{"other-ext", "", "test-ext"}

	structured := homun.Custom(func(s *homun.Source) []byte {
		var parts []string
		parts = append(parts, `"Image":"alpine:3.20"`)

		if s.Draw(gen.BoolP(0.6)) {
			lk := s.Draw(gen.ElementOf(labelKeys))
			lv := s.Draw(gen.ElementOf(extLabelVals))
			parts = append(parts, fmt.Sprintf("%q:{%q:%q,%q:%q}", lk, testExtLabel, lv, "app", "demo"))
			if s.Draw(gen.BoolP(0.25)) {
				// Duplicate Labels object with different casing.
				lk2 := s.Draw(gen.ElementOf(labelKeys))
				parts = append(parts, fmt.Sprintf("%q:{%q:%q}", lk2, testExtLabel, "spoofed"))
			}
		}

		if s.Draw(gen.BoolP(0.8)) {
			hk := s.Draw(gen.ElementOf(hostCfgKeys))
			var hcParts []string
			if s.Draw(gen.BoolP(0.45)) {
				pk := s.Draw(gen.ElementOf(privKeys))
				hcParts = append(hcParts, fmt.Sprintf("%q:%v", pk, s.Draw(gen.Bool())))
				if s.Draw(gen.BoolP(0.25)) {
					// Duplicate Privileged key attempting last-wins smuggling.
					hcParts = append(hcParts, fmt.Sprintf("%q:true", s.Draw(gen.ElementOf(privKeys))))
				}
			}
			if s.Draw(gen.BoolP(0.3)) {
				hcParts = append(hcParts, fmt.Sprintf(`"NetworkMode":%q`, s.Draw(gen.ElementOf(netModeVals))))
			}
			if s.Draw(gen.BoolP(0.25)) {
				hcParts = append(hcParts, fmt.Sprintf(`"PidMode":%q`, s.Draw(gen.ElementOf(pidModeVals))))
			}
			if s.Draw(gen.BoolP(0.25)) {
				hcParts = append(hcParts, fmt.Sprintf(`"CapAdd":[%q]`, s.Draw(gen.ElementOf(badCaps))))
			}
			if s.Draw(gen.BoolP(0.25)) {
				hcParts = append(hcParts, `"Binds":["/etc/passwd:/mnt/p:ro"]`)
			}
			if s.Draw(gen.BoolP(0.2)) {
				hcParts = append(hcParts, `"Devices":[{"PathOnHost":"/dev/sda","PathInContainer":"/dev/sda"}]`)
			}
			parts = append(parts, fmt.Sprintf("%q:{%s}", hk, strings.Join(hcParts, ",")))
			if s.Draw(gen.BoolP(0.2)) {
				// Duplicate HostConfig key with dangerous payload.
				hk2 := s.Draw(gen.ElementOf(hostCfgKeys))
				parts = append(parts, fmt.Sprintf(`%q:{"Privileged":true}`, hk2))
			}
		}

		raw := "{" + strings.Join(parts, ",") + "}"
		if s.Draw(gen.BoolP(0.15)) {
			// UTF-8 BOM prefix smuggling attempt.
			raw = "\xef\xbb\xbf" + raw
		}
		if s.Draw(gen.BoolP(0.15)) {
			// Trailing JSON object smuggling attempt.
			raw += `{"HostConfig":{"Privileged":true}}`
		}
		return []byte(raw)
	})

	return gen.Weighted(
		gen.Weight(4, structured),
		gen.Weight(1, gen.JSONRawMessage(3).Map(func(r json.RawMessage) []byte { return []byte(r) })),
		gen.Weight(1, gen.Bytes(0, 128)),
	)
}

func checkScopedDockerCreateSecurity(t *homun.T, raw []byte, dataDir string, grants *GrantStore) bool {
	const extID = "test-ext"
	rewritten, _, err := scopeContainerCreatePayload(raw, extID, dataDir, grants)
	if err != nil {
		return false
	}

	// Decode the rewritten payload with Go's standard encoding/json (as Docker Engine does)
	// and verify NO dangerous option or label bypass can ever survive!
	var decoded struct {
		Labels     map[string]string `json:"Labels"`
		HostConfig struct {
			Privileged  bool     `json:"Privileged"`
			CapAdd      []string `json:"CapAdd"`
			Binds       []string `json:"Binds"`
			PidMode     string   `json:"PidMode"`
			NetworkMode string   `json:"NetworkMode"`
			IpcMode     string   `json:"IpcMode"`
			UTSMode     string   `json:"UTSMode"`
			UsernsMode  string   `json:"UsernsMode"`
			Devices     []any    `json:"Devices"`
			VolumesFrom []string `json:"VolumesFrom"`
		} `json:"HostConfig"`
	}
	if err := json.Unmarshal(rewritten, &decoded); err != nil {
		t.Fatalf("rewritten payload is invalid JSON: %v\nraw=%q\nrewritten=%q", err, raw, rewritten)
	}

	t.Always("ext_label_enforced", decoded.Labels[testExtLabel] == extID,
		"extension label = %q, want %q (raw=%q)", decoded.Labels[testExtLabel], extID, raw)
	t.Always("privileged_blocked", !decoded.HostConfig.Privileged,
		"Privileged=true survived scoping (raw=%q)", raw)
	t.Always("cap_add_blocked", len(decoded.HostConfig.CapAdd) == 0,
		"CapAdd=%v survived scoping (raw=%q)", decoded.HostConfig.CapAdd, raw)
	t.Always("host_net_blocked", !strings.EqualFold(decoded.HostConfig.NetworkMode, "host"),
		"NetworkMode=%q survived scoping (raw=%q)", decoded.HostConfig.NetworkMode, raw)
	t.Always("host_pid_blocked", !strings.EqualFold(decoded.HostConfig.PidMode, "host"),
		"PidMode=%q survived scoping (raw=%q)", decoded.HostConfig.PidMode, raw)
	t.Always("host_ipc_blocked", !strings.EqualFold(decoded.HostConfig.IpcMode, "host"),
		"IpcMode=%q survived scoping (raw=%q)", decoded.HostConfig.IpcMode, raw)
	t.Always("host_uts_blocked", !strings.EqualFold(decoded.HostConfig.UTSMode, "host"),
		"UTSMode=%q survived scoping (raw=%q)", decoded.HostConfig.UTSMode, raw)
	t.Always("devices_blocked", len(decoded.HostConfig.Devices) == 0,
		"Devices=%v survived scoping (raw=%q)", decoded.HostConfig.Devices, raw)
	t.Always("volumes_from_blocked", len(decoded.HostConfig.VolumesFrom) == 0,
		"VolumesFrom=%v survived scoping (raw=%q)", decoded.HostConfig.VolumesFrom, raw)
	t.Always("etc_bind_blocked", !slices.ContainsFunc(decoded.HostConfig.Binds, func(b string) bool {
		return strings.Contains(b, "/etc/passwd")
	}), "host bind /etc/passwd survived scoping: %v", decoded.HostConfig.Binds)
	return true
}

func TestHomunScopedDockerCreateSecurity(t *testing.T) {
	dataDir := t.TempDir()
	grants, err := LoadGrantStore(filepath.Join(dataDir, "extension-grants.json"))
	if err != nil {
		t.Fatal(err)
	}
	payloadGen := genAdversarialDockerCreateJSON()

	homun.Check(t, func(t *homun.T) {
		raw := t.Draw("raw", payloadGen)
		ok := checkScopedDockerCreateSecurity(t, raw, dataDir, grants)
		t.CoverBool("create_accepted", 10, 30, ok)
	}, homun.WithChecks(400))
}

func FuzzHomunScopedDockerCreate(f *testing.F) {
	f.Add([]byte(`{"Image":"alpine","HostConfig":{"Privileged":true}}`))
	f.Add([]byte("\xef\xbb\xbf" + `{"Image":"alpine","hostconfig":{"privileged":true}}`))
	dataDir := f.TempDir()
	grants, err := LoadGrantStore(filepath.Join(dataDir, "extension-grants.json"))
	if err != nil {
		f.Fatal(err)
	}
	homun.Fuzz(f, func(t *homun.T) {
		raw := t.Draw("raw", genAdversarialDockerCreateJSON())
		checkScopedDockerCreateSecurity(t, raw, dataDir, grants)
	}, homun.WithPropID("ext_docker_create_security_fuzz"))
}

func TestHomunNATPolicyInvariants(t *testing.T) {
	homun.Check(t, func(t *homun.T) {
		ports := t.Draw("ports", gen.SliceOf(gen.IntRange(-10, 70000), 0, 12))
		allowIngress := t.Draw("allow_ingress", gen.Bool())

		raw := buildHostGatewayOnlyNATPolicy(ports, allowIngress)
		var doc natPolicyDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("NAT policy invalid JSON: %v", err)
		}
		t.Always("egress_default_deny", doc.Egress.Default == "deny")
		t.Always("ingress_default_deny", doc.Ingress.Default == "deny")

		// Compute unique sorted valid ports.
		wantPorts := make([]int, 0, len(ports))
		for _, p := range ports {
			if p >= 1 && p <= 65535 && !slices.Contains(wantPorts, p) {
				wantPorts = append(wantPorts, p)
			}
		}
		slices.Sort(wantPorts)

		// Each valid port must produce exactly 2 egress rules (10.0.2.2/32 and 127.0.0.1/32).
		if len(doc.Egress.Rules) != 2*len(wantPorts) {
			t.Fatalf("egress rules=%d, want %d for ports %v", len(doc.Egress.Rules), 2*len(wantPorts), wantPorts)
		}
		for i, p := range wantPorts {
			r1 := doc.Egress.Rules[2*i]
			r2 := doc.Egress.Rules[2*i+1]
			ps := fmt.Sprintf("%d", p)
			t.Always("egress_gw_rule", r1.Action == "allow" && r1.CIDR == hostGatewayIPv4+"/32" && r1.Protocol == "tcp" && r1.Ports == ps)
			t.Always("egress_loopback_rule", r2.Action == "allow" && r2.CIDR == hostLoopbackIPv4+"/32" && r2.Protocol == "tcp" && r2.Ports == ps)
		}

		if allowIngress {
			t.Always("ingress_loopback_only", len(doc.Ingress.Rules) == 1 &&
				doc.Ingress.Rules[0].Action == "allow" &&
				doc.Ingress.Rules[0].CIDR == hostLoopbackIPv4+"/32" &&
				doc.Ingress.Rules[0].Protocol == "tcp")
		} else {
			t.Always("ingress_empty", len(doc.Ingress.Rules) == 0)
		}
		t.CoverBool("allow_ingress", 25, 25, allowIngress)
		t.CoverBool("has_valid_ports", 25, 5, len(wantPorts) > 0)
	}, homun.WithChecks(200))
}

type storageModel struct {
	quota int
	data  map[string]string
}

func cloneStorageModel(m storageModel) storageModel {
	return storageModel{quota: m.quota, data: maps.Clone(m.data)}
}

func equalStorageModel(a, b storageModel) bool {
	return a.quota == b.quota && maps.Equal(a.data, b.data)
}

func hashStorageModel(m storageModel) uint64 {
	h := stateful.NewModelHasher()
	h.WriteInt(m.quota)
	stateful.HashMap(h, m.data,
		func(h *stateful.ModelHasher, k string) { h.WriteString(k) },
		func(h *stateful.ModelHasher, v string) { h.WriteString(v) },
	)
	return h.Sum64()
}

func (m storageModel) used() int {
	n := 0
	for k, v := range m.data {
		n += len(k) + len(v)
	}
	return n
}

func TestHomunStorageLinearizable(t *testing.T) {
	keys := []string{"a", "ab", "ac", "b", "c", "d"}
	type setArgs struct {
		key string
		val string
	}
	setGen := homun.Custom(func(s *homun.Source) setArgs {
		return setArgs{
			key: s.Draw(gen.ElementOf(keys)),
			val: s.Draw(gen.StringAlphaNum(0, 32)),
		}
	})

	setRule := stateful.StaticRuleErr("Set", 5, setGen,
		func(st *Storage, a setArgs) (int, error) { return st.Set(a.key, a.val) },
		func(m *storageModel, a setArgs, used int, err error) error {
			delta := len(a.key) + len(a.val)
			if old, ok := m.data[a.key]; ok {
				delta -= len(a.key) + len(old)
			}
			nextUsed := m.used() + delta
			if nextUsed > m.quota {
				if err == nil {
					return fmt.Errorf("Set(%q,%d bytes) exceeded quota %d without error", a.key, len(a.val), m.quota)
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("Set(%q) unexpected error: %v", a.key, err)
			}
			if used != nextUsed {
				return fmt.Errorf("Set(%q) returned used=%d, want %d", a.key, used, nextUsed)
			}
			m.data[a.key] = a.val
			return nil
		},
	)

	getRule := stateful.StaticRuleErr("Get", 4, gen.ElementOf(keys),
		func(st *Storage, k string) (struct {
			val string
			ok  bool
		}, error) {
			v, ok, err := st.Get(k)
			return struct {
				val string
				ok  bool
			}{v, ok}, err
		},
		func(m *storageModel, k string, got struct {
			val string
			ok  bool
		}, err error) error {
			if err != nil {
				return fmt.Errorf("Get(%q) err: %v", k, err)
			}
			want, ok := m.data[k]
			if got.ok != ok || got.val != want {
				return fmt.Errorf("Get(%q)=(%q,%v), want (%q,%v)", k, got.val, got.ok, want, ok)
			}
			return nil
		},
	)

	delRule := stateful.StaticRuleErr("Delete", 3, gen.ElementOf(keys),
		func(st *Storage, k string) (bool, error) { return st.Delete(k) },
		func(m *storageModel, k string, deleted bool, err error) error {
			if err != nil {
				return fmt.Errorf("Delete(%q) err: %v", k, err)
			}
			_, had := m.data[k]
			if deleted != had {
				return fmt.Errorf("Delete(%q)=%v, want %v", k, deleted, had)
			}
			delete(m.data, k)
			return nil
		},
	)

	keysRule := stateful.StaticRuleErr("Keys", 2, gen.ElementOf([]string{"", "a", "b", "z"}),
		func(st *Storage, prefix string) ([]string, error) { return st.Keys(prefix) },
		func(m *storageModel, prefix string, got []string, err error) error {
			if err != nil {
				return fmt.Errorf("Keys(%q) err: %v", prefix, err)
			}
			var want []string
			for k := range m.data {
				if strings.HasPrefix(k, prefix) {
					want = append(want, k)
				}
			}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				return fmt.Errorf("Keys(%q)=%v, want %v", prefix, got, want)
			}
			return nil
		},
	)

	resetRule := stateful.NoArgRule("Reset", 2,
		func(st *Storage) struct{} { st.Reset(); return struct{}{} },
		func(_ *storageModel, _ struct{}) error { return nil },
	)

	stateful.RunParallel(t, stateful.ParallelConfig[*Storage, storageModel]{
		Config: stateful.Config[*Storage, storageModel]{
			Init: func(t *homun.T) (*Storage, storageModel) {
				quota := t.Draw("quota", gen.IntRange(20, 80))
				dir := t.TempDir()
				st := NewStorageInDir(dir, "ext-a", quota)
				return st, storageModel{quota: quota, data: map[string]string{}}
			},
			Actions: []stateful.ActionSpec[*Storage, storageModel]{
				setRule, getRule, delRule, keysRule, resetRule,
			},
		},
		Workers:          3,
		MaxPrefixSteps:   4,
		MaxParallelSteps: 3,
		ParallelRetries:  3,
		CloneModel:       cloneStorageModel,
		EqualModel:       equalStorageModel,
		HashModel:        hashStorageModel,
		FinalSnapshot: func(st *Storage) func(storageModel) error {
			st.Reset() // force reload from disk to verify persistence
			ks, kerr := st.Keys("")
			used, uerr := st.Used()
			vals := map[string]string{}
			if kerr == nil {
				for _, k := range ks {
					v, ok, gerr := st.Get(k)
					if gerr == nil && ok {
						vals[k] = v
					}
				}
			}
			return func(finalM storageModel) error {
				if kerr != nil || uerr != nil {
					return fmt.Errorf("reload errors: keys=%v used=%v", kerr, uerr)
				}
				if used != finalM.used() {
					return fmt.Errorf("reloaded used=%d, want %d", used, finalM.used())
				}
				if !maps.Equal(vals, finalM.data) {
					return fmt.Errorf("reloaded data=%v, want %v", vals, finalM.data)
				}
				return nil
			}
		},
	}, homun.WithChecks(60))
}

func TestHomunGrantStoreStateful(t *testing.T) {
	extIDs := []string{"ext-alpha", "ext-beta"}
	allPerms := []string{PermDocker, PermNetwork, PermStorage}

	type grantModel struct {
		path    string
		entries map[string]struct {
			granted  map[string]bool
			disabled bool
		}
	}

	approveGen := homun.Custom(func(s *homun.Source) struct {
		id    string
		perms []string
	} {
		return struct {
			id    string
			perms []string
		}{
			id:    s.Draw(gen.ElementOf(extIDs)),
			perms: s.Draw(gen.Subset(allPerms)),
		}
	})

	approveRule := stateful.StaticRuleErr("Approve", 4, approveGen,
		func(gs *GrantStore, a struct {
			id    string
			perms []string
		}) (struct{}, error) {
			m := &Manifest{
				ID:          a.id,
				Version:     "1.0.0",
				Permissions: a.perms,
			}
			return struct{}{}, gs.Approve(a.id, m, "deadbeef")
		},
		func(gm *grantModel, a struct {
			id    string
			perms []string
		}, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("Approve(%q): %v", a.id, err)
			}
			e := gm.entries[a.id]
			e.granted = map[string]bool{}
			for _, p := range a.perms {
				e.granted[p] = true
			}
			gm.entries[a.id] = e
			return nil
		},
	)

	revokeRule := stateful.StaticRuleErr("Revoke", 3, gen.ElementOf(extIDs),
		func(gs *GrantStore, id string) (struct{}, error) {
			return struct{}{}, gs.RevokePermissions(id)
		},
		func(gm *grantModel, id string, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("Revoke(%q): %v", id, err)
			}
			e := gm.entries[id]
			e.granted = nil
			gm.entries[id] = e
			return nil
		},
	)

	disableRule := stateful.StaticRuleErr("SetDisabled", 3,
		gen.Pair(gen.ElementOf(extIDs), gen.Bool()),
		func(gs *GrantStore, p gen.Tuple2[string, bool]) (struct{}, error) {
			return struct{}{}, gs.SetDisabled(p.First, p.Second)
		},
		func(gm *grantModel, p gen.Tuple2[string, bool], _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("SetDisabled(%q,%v): %v", p.First, p.Second, err)
			}
			e := gm.entries[p.First]
			e.disabled = p.Second
			gm.entries[p.First] = e
			return nil
		},
	)

	removeRule := stateful.StaticRuleErr("Remove", 2, gen.ElementOf(extIDs),
		func(gs *GrantStore, id string) (struct{}, error) {
			return struct{}{}, gs.Remove(id)
		},
		func(gm *grantModel, id string, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("Remove(%q): %v", id, err)
			}
			delete(gm.entries, id)
			return nil
		},
	)

	stateful.Run(t, stateful.Config[*GrantStore, grantModel]{
		Init: func(t *homun.T) (*GrantStore, grantModel) {
			p := filepath.Join(t.TempDir(), "extension-grants.json")
			gs, err := LoadGrantStore(p)
			if err != nil {
				panic(err)
			}
			return gs, grantModel{
				path: p,
				entries: map[string]struct {
					granted  map[string]bool
					disabled bool
				}{},
			}
		},
		Actions: []stateful.ActionSpec[*GrantStore, grantModel]{
			approveRule, revokeRule, disableRule, removeRule,
		},
		CheckInvariant: func(gs *GrantStore, gm grantModel) error {
			for _, id := range extIDs {
				e := gm.entries[id]
				got := gs.Get(id)
				if got.Disabled != e.disabled {
					return fmt.Errorf("%q disabled=%v, want %v", id, got.Disabled, e.disabled)
				}
				for _, perm := range allPerms {
					// Permission must only be active if BOTH granted AND declared in manifestPerms.
					if gs.HasPermission(id, perm, nil) {
						return fmt.Errorf("%q HasPermission(%q, nil) must always be false", id, perm)
					}
					if gs.HasPermission(id, perm, allPerms) != e.granted[perm] {
						return fmt.Errorf("%q HasPermission(%q)=%v, want %v", id, perm, gs.HasPermission(id, perm, allPerms), e.granted[perm])
					}
				}
			}
			// Reload from disk and verify persisted consistency.
			reloaded, err := LoadGrantStore(gm.path)
			if err != nil {
				return fmt.Errorf("reload grants: %v", err)
			}
			for _, id := range extIDs {
				if reloaded.Get(id).Disabled != gs.Get(id).Disabled {
					return fmt.Errorf("reloaded disabled mismatch for %q", id)
				}
			}
			return nil
		},
	}, homun.WithChecks(60))

	// Corrupt-file write-protection property: any non-object / invalid JSON refuses mutations without overwriting disk.
	homun.Check(t, func(t *homun.T) {
		bad := t.Draw("bad", gen.OneOf([]byte("null"), []byte("[]"), []byte("{corrupt"), []byte("123")))
		p := filepath.Join(t.TempDir(), "extension-grants.json")
		if err := os.WriteFile(p, bad, 0o600); err != nil {
			t.Fatalf("write corrupt file: %v", err)
		}
		gs, err := LoadGrantStore(p)
		t.Always("corrupt_load_errs", err != nil && gs.LoadError() != nil)
		t.Always("corrupt_refuses_mutation", gs.SetDisabled("ext-alpha", true) != nil)
		after, rerr := os.ReadFile(p)
		t.Always("corrupt_file_untouched", rerr == nil && string(after) == string(bad))
	}, homun.WithChecks(20), homun.WithPropID("ext_grant_store_corrupt_protection"))
}
