package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"
)

type synthLayerOp struct {
	kind    int // 0=reg, 1=dir, 2=symlink, 3=whiteout, 4=opaque
	path    string
	content string
}

type flatLayerEntry struct {
	typeflag byte
	content  string
	linkname string
}

func buildTarFromOps(ops []synthLayerOp) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, op := range ops {
		switch op.kind {
		case 0: // regular file
			_ = tw.WriteHeader(&tar.Header{
				Name:     op.path,
				Typeflag: tar.TypeReg,
				Mode:     0o644,
				Size:     int64(len(op.content)),
			})
			_, _ = tw.Write([]byte(op.content))
		case 1: // directory
			_ = tw.WriteHeader(&tar.Header{
				Name:     op.path + "/",
				Typeflag: tar.TypeDir,
				Mode:     0o755,
			})
		case 2: // symlink
			_ = tw.WriteHeader(&tar.Header{
				Name:     op.path,
				Typeflag: tar.TypeSymlink,
				Mode:     0o777,
				Linkname: op.content,
			})
		case 3: // whiteout
			dir, base := path.Split(op.path)
			_ = tw.WriteHeader(&tar.Header{
				Name:     dir + whiteoutPrefix + base,
				Typeflag: tar.TypeReg,
				Mode:     0o644,
				Size:     0,
			})
		case 4: // opaque dir marker
			dir := op.path
			if dir != "" {
				dir += "/"
			}
			_ = tw.WriteHeader(&tar.Header{
				Name:     dir + opaqueMarker,
				Typeflag: tar.TypeReg,
				Mode:     0o644,
				Size:     0,
			})
		}
	}
	_ = tw.Close()
	return buf.Bytes()
}

// applyLayerStackOracle is a simple flat-map reference model of OCI layer merging.
func applyLayerStackOracle(layers [][]synthLayerOp) (map[string]flatLayerEntry, error) {
	state := map[string]flatLayerEntry{}
	deleteUnder := func(prefix string) {
		for k := range state {
			if prefix == "" || strings.HasPrefix(k, prefix+"/") {
				delete(state, k)
			}
		}
	}
	for _, ops := range layers {
		// Track which paths were touched in THIS layer (opaque/whiteout only hide lower layers).
		inLayer := map[string]bool{}
		for _, op := range ops {
			switch op.kind {
			case 4: // opaque hides lower-layer children of op.path
				for k := range state {
					if inLayer[k] {
						continue
					}
					if op.path == "" || strings.HasPrefix(k, op.path+"/") {
						delete(state, k)
					}
				}
			case 3: // whiteout hides op.path and its subtree from lower layers
				for k := range state {
					if inLayer[k] {
						continue
					}
					if k == op.path || strings.HasPrefix(k, op.path+"/") {
						delete(state, k)
					}
				}
			case 0: // regular file replaces any dir subtree below it from lower layers
				for k := range state {
					if inLayer[k] {
						continue
					}
					if strings.HasPrefix(k, op.path+"/") {
						delete(state, k)
					}
				}
				state[op.path] = flatLayerEntry{typeflag: tar.TypeReg, content: op.content}
				inLayer[op.path] = true
			case 1: // directory
				state[op.path] = flatLayerEntry{typeflag: tar.TypeDir}
				inLayer[op.path] = true
			case 2: // symlink replaces any lower-layer children below it
				for k := range state {
					if inLayer[k] {
						continue
					}
					if strings.HasPrefix(k, op.path+"/") {
						delete(state, k)
					}
				}
				state[op.path] = flatLayerEntry{typeflag: tar.TypeSymlink, linkname: op.content}
				inLayer[op.path] = true
			}
		}
	}
	_ = deleteUnder
	return state, nil
}

// applyLayerStackCandidate runs engine.layerTree Apply+Emit and reads back the merged tar.
func applyLayerStackCandidate(layers [][]synthLayerOp) (map[string]flatLayerEntry, error) {
	tars := make([][]byte, len(layers))
	lt := newLayerTree()
	for i, ops := range layers {
		tars[i] = buildTarFromOps(ops)
		if err := lt.Apply(i, tar.NewReader(bytes.NewReader(tars[i]))); err != nil {
			return nil, err
		}
	}
	var merged bytes.Buffer
	tw := tar.NewWriter(&merged)
	for i := range layers {
		if err := lt.Emit(i, tar.NewReader(bytes.NewReader(tars[i])), tw); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}

	out := map[string]flatLayerEntry{}
	tr := tar.NewReader(&merged)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := layerName(hdr.Name)
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("duplicate emitted entry %q", name)
		}
		var body []byte
		if hdr.Typeflag == tar.TypeReg {
			body, err = io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
		}
		out[name] = flatLayerEntry{
			typeflag: hdr.Typeflag,
			content:  string(body),
			linkname: hdr.Linkname,
		}
	}
	return out, nil
}

func TestHomunLayerTreeDiffOracle(t *testing.T) {
	paths := []string{"a", "b", "d1", "d1/x", "d1/y", "d1/sub", "d1/sub/f", "d2", "d2/z"}
	dirs := []string{"", "d1", "d1/sub", "d2"}

	// Construct realistic single-layer tar streams: within a layer, each path appears at most once
	// and opaque/whiteout entries precede normal entries (standard OCI layer order).
	layerGen := homun.Custom(func(s *homun.Source) []synthLayerOp {
		var ops []synthLayerOp
		if s.Draw(gen.BoolP(0.25)) {
			ops = append(ops, synthLayerOp{kind: 4, path: s.Draw(gen.ElementOf(dirs))})
		}
		whPaths := s.Draw(gen.Subset(paths))
		for _, p := range whPaths {
			if s.Draw(gen.BoolP(0.35)) {
				ops = append(ops, synthLayerOp{kind: 3, path: p})
			}
		}
		chosen := s.Draw(gen.Subset(paths))
		for _, p := range chosen {
			kind := s.Draw(gen.IntRange(0, 2))
			content := s.Draw(gen.StringAlphaNum(1, 10))
			ops = append(ops, synthLayerOp{kind: kind, path: p, content: content})
		}
		return ops
	})

	stackGen := gen.SliceOf(layerGen, 1, 4)

	homun.CheckDiff(t, homun.DiffSpec[[][]synthLayerOp, map[string]flatLayerEntry]{
		Gen: stackGen,
		Clone: func(in [][]synthLayerOp) [][]synthLayerOp {
			out := make([][]synthLayerOp, len(in))
			for i, l := range in {
				out[i] = slices.Clone(l)
			}
			return out
		},
		Reference: applyLayerStackOracle,
		Candidate: applyLayerStackCandidate,
		Equal: func(ref, cand map[string]flatLayerEntry) bool {
			return maps.Equal(ref, cand)
		},
	}, homun.WithChecks(300))
}

func TestHomunLogsStoreInvariants(t *testing.T) {
	homun.Check(t, func(t *homun.T) {
		raw := t.Draw("raw", gen.Bytes(0, 256))
		stream := t.Draw("stream", gen.ElementOf([]string{"stdout", "stderr"}))
		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

		// 1. logsSplitEntries preserves exact bytes and splits strictly after '\n'.
		entries := logsSplitEntries(stream, raw, now)
		var rebuilt bytes.Buffer
		for i, e := range entries {
			rebuilt.WriteString(e.Log)
			t.Always("stream_matches", e.Stream == stream)
			if i < len(entries)-1 {
				t.Always("non_last_ends_newline", strings.HasSuffix(e.Log, "\n"))
			}
		}
		t.Always("split_rebuilds_exact_bytes", bytes.Equal(rebuilt.Bytes(), raw))

		// 2. streamWriteMuxFrame round-trips stream ID + payload.
		var muxBuf bytes.Buffer
		streamByte := byte(1)
		if stream == "stderr" {
			streamByte = 2
		}
		if err := streamWriteMuxFrame(&muxBuf, streamByte, raw); err != nil {
			t.Fatalf("streamWriteMuxFrame: %v", err)
		}
		if len(raw) == 0 {
			t.Always("empty_mux_writes_nothing", muxBuf.Len() == 0)
		} else {
			b := muxBuf.Bytes()
			if len(b) != 8+len(raw) {
				t.Fatalf("mux len=%d, want %d", len(b), 8+len(raw))
			}
			t.Always("mux_stream_byte", b[0] == streamByte)
			t.Always("mux_len_header", int(binary.BigEndian.Uint32(b[4:8])) == len(raw))
			t.Always("mux_payload_exact", bytes.Equal(b[8:], raw))
		}

		// 3. logsReadFile skips partial corrupt tail & logsCompactFile retains newest half.
		nLines := t.Draw("n_lines", gen.IntRange(2, 16))
		addCorruptTail := t.Draw("corrupt_tail", gen.Bool())
		logPath := filepath.Join(t.TempDir(), "ctr.log")
		var fileData bytes.Buffer
		wantLines := make([]logsEntry, nLines)
		for i := range nLines {
			e := logsEntry{
				Log:    fmt.Sprintf("line-%d\n", i),
				Stream: stream,
				Time:   now.Add(time.Duration(i) * time.Second),
			}
			wantLines[i] = e
			enc, err := logsEncodeEntry(e)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			fileData.Write(enc)
		}
		if addCorruptTail {
			fileData.WriteString(`{"log":"truncated`)
		}
		if err := os.WriteFile(logPath, fileData.Bytes(), 0o600); err != nil {
			t.Fatalf("write log file: %v", err)
		}
		readBack, _, err := logsReadFile(logPath)
		if err != nil {
			t.Fatalf("logsReadFile: %v", err)
		}
		if len(readBack) != len(wantLines) {
			t.Fatalf("logsReadFile len=%d, want %d (corruptTail=%v)", len(readBack), len(wantLines), addCorruptTail)
		}
		for i := range wantLines {
			if readBack[i].Log != wantLines[i].Log || readBack[i].Stream != wantLines[i].Stream {
				t.Fatalf("logsReadFile[%d]=%+v, want %+v", i, readBack[i], wantLines[i])
			}
		}

		if !addCorruptTail {
			if _, err := logsCompactFile(logPath); err != nil {
				t.Fatalf("logsCompactFile: %v", err)
			}
			afterCompact, _, err := logsReadFile(logPath)
			if err != nil {
				t.Fatalf("logsReadFile after compact: %v", err)
			}
			expectedKept := wantLines[len(wantLines)/2:]
			if len(afterCompact) != len(expectedKept) {
				t.Fatalf("compacted len=%d, want %d", len(afterCompact), len(expectedKept))
			}
			for i := range expectedKept {
				if afterCompact[i].Log != expectedKept[i].Log {
					t.Fatalf("compacted[%d]=%q, want %q", i, afterCompact[i].Log, expectedKept[i].Log)
				}
			}
		}
		t.CoverBool("corrupt_tail", 25, 25, addCorruptTail)
	}, homun.WithChecks(150))
}

func TestHomunHealthcheckStateMachineSyncTest(t *testing.T) {
	// 0=pass, 1=fail, 2=timeout
	outcomeGen := gen.SliceOf(gen.IntRange(0, 2), 3, 10)

	homun.Check(t, func(t *homun.T) {
		retries := t.Draw("retries", gen.IntRange(1, 3))
		startPeriodTicks := t.Draw("start_period_ticks", gen.IntRange(0, 2))
		outcomes := t.Draw("outcomes", outcomeGen)
		dir := t.TempDir()

		homun.SyncTest(t, func(t *homun.T) {
			fake := newFakeRunner()
			fake.features = rungv.Features{Control: true}
			fake.Script = func(p *fakeProc) int { return <-p.end }
			fake.addImage("app:1", ImageConfig{Cmd: []string{"/bin/sleep", "60"}})

			var stepIdx atomic.Int32
			ctl := &fakeControl{
				execFn: func(ctx context.Context, _ sandbox.ExecOptions) (sandbox.ExecProcess, error) {
					idx := int(stepIdx.Add(1)) - 1
					outcome := 0
					if idx < len(outcomes) {
						outcome = outcomes[idx]
					}
					return newFakeExecProc(100+idx, func(p *fakeExecProc) (int, error) {
						switch outcome {
						case 0:
							_, _ = p.stdoutW.Write([]byte("ok\n"))
							return 0, nil
						case 1:
							_, _ = p.stderrW.Write([]byte("err\n"))
							return 1, nil
						default:
							<-ctx.Done()
							return 137, ctx.Err()
						}
					}), nil
				},
			}

			eng := New(Config{Dir: dir, Runner: fake, Version: "test"})
			eng.openHealthMonitors()
			defer eng.closeHealthMonitors()

			interval := 100 * time.Millisecond
			startInterval := 100 * time.Millisecond
			timeout := 40 * time.Millisecond
			startPeriod := time.Duration(startPeriodTicks) * interval

			ctrID := "hc-ctr-0001"
			hc := &HealthConfig{
				Test:          []string{"CMD", "probe"},
				Interval:      interval,
				StartInterval: startInterval,
				Timeout:       timeout,
				StartPeriod:   startPeriod,
				Retries:       retries,
			}
			now := time.Now()
			eng.ctr.mu.Lock()
			eng.ctr.byID = map[string]*Container{
				ctrID: {
					ID:     ctrID,
					Name:   "hc",
					runGen: 1,
					State: ContainerState{
						Status:    StatusRunning,
						StartedAt: now,
						Health:    &ContainerHealth{Status: HealthStarting},
					},
				},
			}
			eng.ctr.mu.Unlock()

			fake.mu.Lock()
			if fake.controls == nil {
				fake.controls = map[string]sandbox.Control{}
			}
			fake.procs[ctrID] = &fakeProc{state: sandbox.State{Status: sandbox.Running}, control: ctl}
			fake.controls[ctrID] = ctl
			fake.mu.Unlock()

			eng.startHealthMonitor(ctrID, 1, hc, now)
			homun.Settle()

			// Track reference Docker health state machine as we step virtual time.
			modelStatus := HealthStarting
			modelStreak := 0
			elapsed := time.Duration(0)

			for i, outcome := range outcomes {
				stepWait := interval
				if outcome == 2 {
					stepWait = interval + timeout
				}
				homun.Advance(stepWait + time.Millisecond)
				elapsed += stepWait + time.Millisecond

				inSP := startPeriod > 0 && elapsed < startPeriod
				if int(stepIdx.Load()) < i+1 {
					// Advance once more if a previous timeout shifted the schedule.
					homun.Advance(interval)
					elapsed += interval
				}

				// Inspect health state invariants.
				eng.ctr.mu.Lock()
				c := eng.ctr.byID[ctrID]
				var h ContainerHealth
				if c != nil && c.State.Health != nil {
					h = *c.State.Health
					h.Log = slices.Clone(c.State.Health.Log)
				}
				eng.ctr.mu.Unlock()

				t.Always("health_log_bounded", len(h.Log) <= maxHealthLogEntries, "log len=%d > %d", len(h.Log), maxHealthLogEntries)
				t.Always("valid_health_status",
					h.Status == HealthStarting || h.Status == HealthHealthy || h.Status == HealthUnhealthy,
					"unexpected status %q", h.Status)
				if h.Status == HealthHealthy {
					t.Always("healthy_streak_below_retries", h.FailingStreak < retries, "healthy with streak %d >= retries %d", h.FailingStreak, retries)
				}
				if h.Status == HealthUnhealthy {
					t.Always("unhealthy_streak_at_least_retries", h.FailingStreak >= retries, "unhealthy with streak %d < retries %d", h.FailingStreak, retries)
				}
				if outcome == 0 {
					modelStatus = HealthHealthy
					modelStreak = 0
				} else if !inSP || modelStatus != HealthStarting {
					modelStreak++
					if modelStreak >= retries {
						modelStatus = HealthUnhealthy
					}
				}
				_ = modelStatus
			}

			// Verify at least one probe ran and monitor stops cleanly on closeHealthMonitors.
			t.Always("probes_ran", stepIdx.Load() >= 1, "expected at least 1 probe")
			eng.ctr.mu.Lock()
			c := eng.ctr.byID[ctrID]
			finalStatus := ""
			sawTimeoutExit := false
			if c != nil && c.State.Health != nil {
				finalStatus = c.State.Health.Status
				for _, l := range c.State.Health.Log {
					if l.ExitCode == -1 {
						sawTimeoutExit = true
					}
				}
			}
			eng.ctr.mu.Unlock()

			t.Sometimes("reached_healthy", finalStatus == HealthHealthy)
			t.Sometimes("reached_unhealthy", finalStatus == HealthUnhealthy)
			t.Sometimes("saw_timeout_exit", sawTimeoutExit)
		})
	}, homun.WithChecks(60))
}

func TestHomunNetworkIPAMStateful(t *testing.T) {
	type netModel struct {
		nets map[string]struct {
			subnet  netip.Prefix
			gateway netip.Addr
			ips     map[string]netip.Addr // containerID -> IP
		}
	}

	netNames := []string{"net-a", "net-b", "net-c", "net-d"}
	ctrIDs := []string{"ctr-1", "ctr-2", "ctr-3", "ctr-4", "ctr-5"}

	createAutoRule := stateful.StaticRuleErr("CreateAutoNet", 4, gen.ElementOf(netNames),
		func(e *Engine, name string) (subnetAlloc, error) {
			e.net.mu.Lock()
			defer e.net.mu.Unlock()
			if _, err := e.findNetworkLocked(name); err == nil {
				return subnetAlloc{}, errConflict("network already exists")
			}
			alloc, err := e.allocSubnetLocked("", "")
			if err != nil {
				return subnetAlloc{}, err
			}
			id := deterministicHex64("test-net:" + name)
			e.net.byID[id] = &Network{
				ID:         id,
				Name:       name,
				Driver:     "bridge",
				Created:    time.Now().UTC(),
				Containers: map[string][]string{},
				Subnet:     alloc.subnet.String(),
				Gateway:    alloc.gateway.String(),
				IPs:        map[string]string{},
			}
			return alloc, e.saveNetworksLocked()
		},
		func(m *netModel, name string, alloc subnetAlloc, err error) error {
			if _, exists := m.nets[name]; exists {
				if err == nil {
					return fmt.Errorf("duplicate network %q succeeded", name)
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("create network %q failed unexpectedly: %v", name, err)
			}
			for otherName, other := range m.nets {
				if other.subnet.Overlaps(alloc.subnet) {
					return fmt.Errorf("subnet %s for %q overlaps %s of %q", alloc.subnet, name, other.subnet, otherName)
				}
			}
			if !alloc.subnet.Contains(alloc.gateway) {
				return fmt.Errorf("gateway %s outside subnet %s", alloc.gateway, alloc.subnet)
			}
			m.nets[name] = struct {
				subnet  netip.Prefix
				gateway netip.Addr
				ips     map[string]netip.Addr
			}{
				subnet:  alloc.subnet,
				gateway: alloc.gateway,
				ips:     map[string]netip.Addr{},
			}
			return nil
		},
	)

	type connectArgs struct {
		netName string
		ctrID   string
	}
	connectGen := homun.Custom(func(s *homun.Source) connectArgs {
		return connectArgs{
			netName: s.Draw(gen.ElementOf(netNames)),
			ctrID:   s.Draw(gen.ElementOf(ctrIDs)),
		}
	})

	connectRule := stateful.StaticRuleErr("Connect", 5, connectGen,
		func(e *Engine, a connectArgs) (EndpointSettings, error) {
			return e.connectNetwork(a.netName, a.ctrID, []string{a.ctrID}, "")
		},
		func(m *netModel, a connectArgs, ep EndpointSettings, err error) error {
			nm, exists := m.nets[a.netName]
			if !exists {
				if err == nil {
					return fmt.Errorf("connect to missing network %q succeeded", a.netName)
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("connect %s to %s failed: %v", a.ctrID, a.netName, err)
			}
			ip, perr := netip.ParseAddr(ep.IPAddress)
			if perr != nil {
				return fmt.Errorf("invalid assigned IP %q: %v", ep.IPAddress, perr)
			}
			if !nm.subnet.Contains(ip) || ip == nm.subnet.Addr() || ip == lastAddr(nm.subnet) || ip == nm.gateway {
				return fmt.Errorf("illegal IP %s assigned on %s (gw=%s)", ip, nm.subnet, nm.gateway)
			}
			for otherCtr, otherIP := range nm.ips {
				if otherCtr != a.ctrID && otherIP == ip {
					return fmt.Errorf("duplicate IP %s assigned to %s and %s on %s", ip, otherCtr, a.ctrID, a.netName)
				}
			}
			nm.ips[a.ctrID] = ip
			return nil
		},
	)

	disconnectRule := stateful.StaticRule("Disconnect", 3, gen.ElementOf(ctrIDs),
		func(e *Engine, ctrID string) struct{} {
			e.disconnectNetworks(ctrID)
			return struct{}{}
		},
		func(m *netModel, ctrID string, _ struct{}) error {
			for _, nm := range m.nets {
				delete(nm.ips, ctrID)
			}
			return nil
		},
	)

	removeNetRule := stateful.StaticRuleErr("RemoveNet", 3, gen.ElementOf(netNames),
		func(e *Engine, name string) (struct{}, error) {
			e.net.mu.Lock()
			defer e.net.mu.Unlock()
			n, err := e.findNetworkLocked(name)
			if err != nil {
				return struct{}{}, err
			}
			if len(n.Containers) > 0 {
				return struct{}{}, errConflict("network has active endpoints")
			}
			delete(e.net.byID, n.ID)
			return struct{}{}, e.saveNetworksLocked()
		},
		func(m *netModel, name string, _ struct{}, err error) error {
			nm, exists := m.nets[name]
			if !exists || len(nm.ips) > 0 {
				if err == nil {
					return fmt.Errorf("remove missing/busy network %q succeeded", name)
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("remove empty network %q failed: %v", name, err)
			}
			delete(m.nets, name)
			return nil
		},
	)

	stateful.Run(t, stateful.Config[*Engine, netModel]{
		Init: func(t *homun.T) (*Engine, netModel) {
			fake := newFakeRunner()
			eng := New(Config{Dir: t.TempDir(), Runner: fake, Version: "test"})
			if err := eng.Open(t.Context()); err != nil {
				panic(err)
			}
			return eng, netModel{
				nets: map[string]struct {
					subnet  netip.Prefix
					gateway netip.Addr
					ips     map[string]netip.Addr
				}{},
			}
		},
		CloseSUT: func(e *Engine) { _ = e.Close(time.Second) },
		Actions: []stateful.ActionSpec[*Engine, netModel]{
			createAutoRule, connectRule, disconnectRule, removeNetRule,
		},
		CheckInvariant: func(e *Engine, m netModel) error {
			// Verify builtins always exist and user subnets remain pairwise disjoint.
			e.net.mu.Lock()
			defer e.net.mu.Unlock()
			for _, builtin := range []string{"bridge", "host", "none"} {
				if _, err := e.findNetworkLocked(builtin); err != nil {
					return fmt.Errorf("builtin network %q disappeared: %v", builtin, err)
				}
			}
			var prefixes []netip.Prefix
			for _, n := range e.net.byID {
				if n.Subnet == "" {
					continue
				}
				p, err := netip.ParsePrefix(n.Subnet)
				if err != nil {
					return fmt.Errorf("invalid stored subnet %q: %v", n.Subnet, err)
				}
				for _, prev := range prefixes {
					if prev.Overlaps(p) {
						return fmt.Errorf("overlapping subnets stored: %s vs %s", prev, p)
					}
				}
				prefixes = append(prefixes, p)
			}
			return nil
		},
	}, homun.WithChecks(100))
}

func TestHomunAllocSubnetGatewayValidation(t *testing.T) {
	homun.Check(t, func(t *homun.T) {
		oct2 := t.Draw("oct2", gen.UintRange[byte](16, 250))
		oct3 := t.Draw("oct3", gen.UintRange[byte](0, 250))
		bits := t.Draw("bits", gen.IntRange(16, 30))
		rawPrefix := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, oct2, oct3, 0}), bits).Masked()

		eng := New(Config{Dir: t.TempDir(), Runner: newFakeRunner(), Version: "test"})
		eng.net.byID = map[string]*Network{}

		// Network address and broadcast address MUST be rejected as gateway.
		eng.net.mu.Lock()
		_, errNet := eng.allocSubnetLocked(rawPrefix.String(), rawPrefix.Addr().String())
		_, errBcast := eng.allocSubnetLocked(rawPrefix.String(), lastAddr(rawPrefix).String())
		// First usable host address MUST be accepted as gateway.
		alloc, errHost := eng.allocSubnetLocked(rawPrefix.String(), rawPrefix.Addr().Next().String())
		eng.net.mu.Unlock()

		t.Always("reject_network_addr_gateway", errNet != nil,
			"accepted network addr %s as gateway for %s", rawPrefix.Addr(), rawPrefix)
		t.Always("reject_broadcast_addr_gateway", errBcast != nil,
			"accepted broadcast addr %s as gateway for %s", lastAddr(rawPrefix), rawPrefix)
		t.Always("accept_host_addr_gateway", errHost == nil && alloc.gateway == rawPrefix.Addr().Next(),
			"rejected valid host gateway %s for %s: %v", rawPrefix.Addr().Next(), rawPrefix, errHost)
	}, homun.WithChecks(150))
}
