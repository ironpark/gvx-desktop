package overlay

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"
)

type fabricPeer struct {
	id   string
	addr netip.Addr
	pfx  netip.Prefix
	name string
}

var homunPeers = []fabricPeer{
	{id: "c1", addr: netip.MustParseAddr("10.89.10.2"), pfx: netip.MustParsePrefix("10.89.10.2/24"), name: "svc-a"},
	{id: "c2", addr: netip.MustParseAddr("10.89.10.3"), pfx: netip.MustParsePrefix("10.89.10.3/24"), name: "svc-b"},
	{id: "c3", addr: netip.MustParseAddr("10.89.10.4"), pfx: netip.MustParsePrefix("10.89.10.4/24"), name: "svc-c"},
	{id: "c4", addr: netip.MustParseAddr("10.89.10.5"), pfx: netip.MustParsePrefix("10.89.10.5/24"), name: "svc-d"},
}

var homunNets = []string{"net-1", "net-2", "net-3"}

type fabricSUT struct {
	f     *Fabric
	mu    sync.Mutex
	peers map[string]*DirectPeer
}

type fabricModel struct {
	joined map[string]bool            // peerID -> currently joined
	nets   map[string]map[string]bool // peerID -> set of network IDs
}

func newFabricModel() fabricModel {
	m := fabricModel{
		joined: map[string]bool{},
		nets:   map[string]map[string]bool{},
	}
	for _, p := range homunPeers {
		m.nets[p.id] = map[string]bool{}
	}
	return m
}

func cloneFabricModel(m fabricModel) fabricModel {
	out := fabricModel{
		joined: maps.Clone(m.joined),
		nets:   make(map[string]map[string]bool, len(m.nets)),
	}
	for k, v := range m.nets {
		out.nets[k] = maps.Clone(v)
	}
	return out
}

func equalFabricModel(a, b fabricModel) bool {
	if !maps.Equal(a.joined, b.joined) || len(a.nets) != len(b.nets) {
		return false
	}
	for k, va := range a.nets {
		if !maps.Equal(va, b.nets[k]) {
			return false
		}
	}
	return true
}

func hashFabricModel(m fabricModel) uint64 {
	h := stateful.NewModelHasher()
	stateful.HashMap(h, m.joined,
		func(h *stateful.ModelHasher, k string) { h.WriteString(k) },
		func(h *stateful.ModelHasher, v bool) { h.WriteBool(v) },
	)
	stateful.HashMap(h, m.nets,
		func(h *stateful.ModelHasher, k string) { h.WriteString(k) },
		func(h *stateful.ModelHasher, ns map[string]bool) {
			stateful.HashMap(h, ns,
				func(h *stateful.ModelHasher, n string) { h.WriteString(n) },
				func(h *stateful.ModelHasher, v bool) { h.WriteBool(v) },
			)
		},
	)
	return h.Sum64()
}

func (m fabricModel) shareNet(a, b string) bool {
	for n := range m.nets[a] {
		if m.nets[b][n] {
			return true
		}
	}
	return false
}

func buildMembersFromMap(nets map[string]map[string]bool) []Member {
	out := make([]Member, 0, len(homunPeers))
	for _, p := range homunPeers {
		eps := map[string]Endpoint{}
		for netID := range nets[p.id] {
			eps[netID] = Endpoint{Addr: p.addr, Names: []string{p.id, p.name}}
		}
		out = append(out, Member{ID: p.id, Endpoints: eps})
	}
	return out
}

func TestHomunFabricNetworkIsolationLinearizable(t *testing.T) {
	peerIdxGen := gen.IntRange(0, len(homunPeers)-1)
	pairIdxGen := gen.Pair(peerIdxGen, peerIdxGen)

	type netAssignArgs struct {
		peerIdx int
		nets    []string
	}
	netAssignGen := homun.Custom(func(s *homun.Source) netAssignArgs {
		return netAssignArgs{
			peerIdx: s.Draw(peerIdxGen),
			nets:    s.Draw(gen.Subset(homunNets)),
		}
	})

	joinRule := stateful.StaticRuleErr("JoinDirect", 4, peerIdxGen,
		func(s *fabricSUT, idx int) (struct{}, error) {
			p := homunPeers[idx]
			dp, _, err := s.f.JoinDirect(p.id, []netip.Prefix{p.pfx}, JoinOptions{Isolated: true})
			if err != nil {
				return struct{}{}, err
			}
			s.mu.Lock()
			s.peers[p.id] = dp
			s.mu.Unlock()
			return struct{}{}, nil
		},
		func(m *fabricModel, idx int, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("JoinDirect(%s): %v", homunPeers[idx].id, err)
			}
			m.joined[homunPeers[idx].id] = true
			return nil
		},
	)

	leaveRule := stateful.StaticRule("Leave", 3, peerIdxGen,
		func(s *fabricSUT, idx int) struct{} {
			id := homunPeers[idx].id
			s.f.Leave(id)
			s.mu.Lock()
			delete(s.peers, id)
			s.mu.Unlock()
			return struct{}{}
		},
		func(m *fabricModel, idx int, _ struct{}) error {
			delete(m.joined, homunPeers[idx].id)
			return nil
		},
	)

	setNetRule := stateful.StaticRule("SetMembership", 4, netAssignGen,
		func(s *fabricSUT, a netAssignArgs) struct{} {
			// Rebuild the whole member list from current fabric view + update for a.peerIdx.
			s.mu.Lock()
			defer s.mu.Unlock()
			v := s.f.view.Load()
			cur := map[string]map[string]bool{}
			for _, p := range homunPeers {
				cur[p.id] = map[string]bool{}
				for netID := range v.nets[p.id] {
					cur[p.id][netID] = true
				}
			}
			target := homunPeers[a.peerIdx].id
			cur[target] = map[string]bool{}
			for _, n := range a.nets {
				cur[target][n] = true
			}
			s.f.SetMembers(buildMembersFromMap(cur))
			return struct{}{}
		},
		func(m *fabricModel, a netAssignArgs, _ struct{}) error {
			target := homunPeers[a.peerIdx].id
			m.nets[target] = map[string]bool{}
			for _, n := range a.nets {
				m.nets[target][n] = true
			}
			return nil
		},
	)

	canReachRule := stateful.StaticRule("CanReach", 5, pairIdxGen,
		func(s *fabricSUT, pair gen.Tuple2[int, int]) bool {
			return s.f.CanReach(homunPeers[pair.First].addr, homunPeers[pair.Second].addr)
		},
		func(m *fabricModel, pair gen.Tuple2[int, int], got bool) error {
			src := homunPeers[pair.First].id
			dst := homunPeers[pair.Second].id
			want := m.joined[src] && m.joined[dst] && m.shareNet(src, dst)
			if got != want {
				return fmt.Errorf("CanReach(%s->%s)=%v, want %v (joined=%v,%v share=%v)",
					src, dst, got, want, m.joined[src], m.joined[dst], m.shareNet(src, dst))
			}
			return nil
		},
	)

	resolveRule := stateful.StaticRule("ResolveDNS", 5, pairIdxGen,
		func(s *fabricSUT, pair gen.Tuple2[int, int]) []netip.Addr {
			asker := homunPeers[pair.First].id
			targetName := homunPeers[pair.Second].name
			return s.f.resolve(asker, targetName)
		},
		func(m *fabricModel, pair gen.Tuple2[int, int], got []netip.Addr) error {
			asker := homunPeers[pair.First].id
			target := homunPeers[pair.Second]
			wantPresent := m.joined[target.id] && m.shareNet(asker, target.id)
			if wantPresent {
				if !slices.Contains(got, target.addr) {
					return fmt.Errorf("resolve(%s, %q)=%v, want %s", asker, target.name, got, target.addr)
				}
			} else {
				if len(got) != 0 {
					return fmt.Errorf("DNS isolation violation: resolve(%s, %q)=%v, want empty", asker, target.name, got)
				}
			}
			return nil
		},
	)

	// Run both sequential (with packet delivery isolation check) and parallel linearizability.
	stateful.Run(t, stateful.Config[*fabricSUT, fabricModel]{
		Init: func(t *homun.T) (*fabricSUT, fabricModel) {
			f := New(nil)
			return &fabricSUT{f: f, peers: map[string]*DirectPeer{}}, newFabricModel()
		},
		CloseSUT: func(s *fabricSUT) { s.f.Close() },
		Actions: []stateful.ActionSpec[*fabricSUT, fabricModel]{
			joinRule, leaveRule, setNetRule, canReachRule, resolveRule,
		},
		CheckInvariant: func(s *fabricSUT, m fabricModel) error {
			// Verify DirectPeer.Send NEVER delivers packets across disjoint networks
			// and ALWAYS delivers packets between joined peers on a shared network.
			s.mu.Lock()
			defer s.mu.Unlock()
			for i, src := range homunPeers {
				dpSrc := s.peers[src.id]
				if dpSrc == nil {
					continue
				}
				for j, dst := range homunPeers {
					if i == j {
						continue
					}
					dpDst := s.peers[dst.id]
					if dpDst == nil {
						continue
					}
					// Drain any stale packets first.
					for len(dpDst.rx) > 0 {
						<-dpDst.rx
					}
					pkt := makeIPv4Packet(src.addr.As4(), dst.addr.As4(), byte(i*10+j))
					dpSrc.Send(pkt)
					shared := m.shareNet(src.id, dst.id)
					select {
					case got := <-dpDst.rx:
						if !shared {
							return fmt.Errorf("packet isolation violation: %s -> %s delivered across disjoint networks", src.id, dst.id)
						}
						if got[20] != byte(i*10+j) {
							return fmt.Errorf("packet payload corrupted: got %x", got[20])
						}
					default:
						if shared {
							return fmt.Errorf("packet dropped between shared peers %s -> %s", src.id, dst.id)
						}
					}
				}
			}
			return nil
		},
	}, homun.WithChecks(80))

	stateful.RunParallel(t, stateful.ParallelConfig[*fabricSUT, fabricModel]{
		Config: stateful.Config[*fabricSUT, fabricModel]{
			Init: func(t *homun.T) (*fabricSUT, fabricModel) {
				f := New(nil)
				return &fabricSUT{f: f, peers: map[string]*DirectPeer{}}, newFabricModel()
			},
			CloseSUT: func(s *fabricSUT) { s.f.Close() },
			Actions: []stateful.ActionSpec[*fabricSUT, fabricModel]{
				joinRule, leaveRule, setNetRule, canReachRule, resolveRule,
			},
		},
		Workers:          3,
		MaxPrefixSteps:   4,
		MaxParallelSteps: 4,
		ParallelRetries:  3,
		CloneModel:       cloneFabricModel,
		EqualModel:       equalFabricModel,
		HashModel:        hashFabricModel,
	}, homun.WithChecks(60), homun.WithPropID("overlay_fabric_parallel_isolation"))
}
