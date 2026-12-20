// Package overlay joins the experimental sandbox engine's containers on
// user networks. Every sandbox has a NAT of its own, so containers cannot
// reach each other through it. Each container on a user network gets a
// WireGuard link (made in the guest by netinit) whose one peer is a hub in
// the app; the hub passes packets between containers that share a network.
// A DNS server per container answers the names of those containers and
// passes other names to the host's resolvers.
//
// The NAT stays as it was: the internet, published ports and
// host.docker.internal do not go through the hub.
package overlay

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/gvx-desktop/internal/overlay/guestcfg"
)

// Pool is where networks get their subnets, one /24 each, unless a client
// asks for its own. Podman uses the same range for its networks.
var Pool = netip.MustParsePrefix("10.89.0.0/16")

// HostGateway is the host as the sandboxes' NAT shows it: a guest that
// connects there reaches the host's 127.0.0.1.
const HostGateway = "10.0.2.2"

// DNSRelay is rungv's DNS relay as a guest reaches it. Given -host-dns, it
// sends every query to the container's DNS server.
const DNSRelay = "10.0.2.3"

// keepalive keeps each sandbox's NAT entry for the hub open, in seconds.
const keepalive = 25

// Member is a container on one or more user networks, as the engine
// records it.
type Member struct {
	ID string
	// Endpoints are the container's places, by network ID.
	Endpoints map[string]Endpoint
}

// Endpoint is a container's address and DNS names on one network.
type Endpoint struct {
	Addr  netip.Addr
	Names []string
}

// Fabric is the hub and the containers' DNS servers. The zero value is not
// usable; call New.
type Fabric struct {
	logf func(string, ...any)
	up   *upstreams

	mu      sync.Mutex
	hub     *hub
	peers   map[string]*peer // by container ID
	members map[string]Member
	closed  bool

	view   atomic.Pointer[view]
	router atomic.Pointer[router]
}

// peer is a container that joined: a running gvx sandbox with a
// WireGuard link (dns != nil, direct == nil), a direct L3 peer such as a
// micro-VM connected over vsock (direct != nil, dns == nil), or a gvx
// sandbox with a packet-link NIC (direct != nil, dns != nil, link).
type peer struct {
	priv     []byte
	pub      []byte
	mtu      int
	gen      uint64
	prefixes []netip.Prefix
	live     []netip.Addr // addresses configured on its link
	dns      *dnsServer
	direct   *DirectPeer
	isolated bool
	link     bool // a packet-link NIC (JoinLink)
}

// view is what packets and queries are checked against, rebuilt on every
// change.
type view struct {
	owner   map[netip.Addr]string          // live address → container
	nets    map[string]map[string]struct{} // container → network IDs
	members map[string]Member
	live    map[string][]netip.Addr
	direct  map[netip.Addr]*DirectPeer // live address → direct L3 peer
}

// DirectPeer is a handle for a container that exchanges raw IPv4 packets and
// DNS queries directly with Fabric (for example, a micro-VM container bridged
// over a vsock TUN + DNS stream) while interoperating seamlessly with
// WireGuard-connected gvx sandboxes on the same user networks.
type DirectPeer struct {
	f        *Fabric
	id       string
	isolated bool
	rx       chan []byte
	closed   chan struct{}
	once     sync.Once
}

func (p *DirectPeer) deliver(pkt []byte) {
	select {
	case <-p.closed:
		return
	default:
	}
	select {
	case p.rx <- append([]byte(nil), pkt...):
	case <-p.closed:
	default: // full: drop, as a congested link does
	}
}

func (p *DirectPeer) close() {
	p.once.Do(func() {
		close(p.closed)
	})
}

// Recv blocks until an IPv4 packet arrives for this peer or the peer leaves
// the fabric.
func (p *DirectPeer) Recv() ([]byte, bool) {
	select {
	case pkt := <-p.rx:
		return pkt, true
	case <-p.closed:
		return nil, false
	}
}

// Send injects a raw IPv4 packet sent by this peer into the fabric. Packets
// whose source address does not belong to this peer or whose destination is
// not reachable on a shared network are dropped.
func (p *DirectPeer) Send(pkt []byte) {
	src, dst, ok := ipv4Addrs(pkt)
	if !ok {
		return
	}
	v := p.f.view.Load()
	if v.owner[src] != p.id {
		return
	}
	dstID, ok := v.owner[dst]
	if !ok || !shares(v.nets[p.id], v.nets[dstID]) {
		return
	}
	if dstPeer := v.direct[dst]; dstPeer != nil {
		dstPeer.deliver(pkt)
		return
	}
	if r := p.f.router.Load(); r != nil {
		r.enqueue(pkt)
	}
}

// ExchangeDNS answers a raw DNS wire query ("udp" or "tcp") for this peer.
// Container names on shared networks are answered from the fabric's view;
// other names go to the host's upstream resolvers (or return REFUSED when
// Joined with Isolated: true).
func (p *DirectPeer) ExchangeDNS(q []byte, network string) []byte {
	select {
	case <-p.closed:
		return nil
	default:
	}
	var up *upstreams
	if !p.isolated {
		up = p.f.up
	}
	return answerDNS(q, network, func(name string) []netip.Addr { return p.f.resolve(p.id, name) }, up)
}

// New returns a Fabric. It starts nothing until a container joins.
func New(logf func(string, ...any)) *Fabric {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	f := &Fabric{
		logf:    logf,
		up:      &upstreams{discoverCtx: hostDNSConfigContext},
		peers:   map[string]*peer{},
		members: map[string]Member{},
	}
	f.view.Store(&view{})
	return f
}

// JoinOptions are how a container joins.
type JoinOptions struct {
	// Isolated is a container only on internal networks: its DNS server
	// answers the containers' names and refuses the others, as Docker's
	// does on an internal network.
	Isolated bool
	// MTU is the link's MTU; 0 is LinkMTU.
	MTU int
}

// Join starts a container's side of the hub: a peer for addrs, the
// addresses its link will have, and a DNS server. It returns the guest's
// configuration and the DNS server's address for rungv -host-dns. A
// container that joined before is joined again with a new key.
func (f *Fabric) Join(id string, addrs []netip.Prefix, opts JoinOptions) (guestcfg.Config, netip.AddrPort, error) {
	if len(addrs) == 0 {
		return guestcfg.Config{}, netip.AddrPort{}, errors.New("overlay: no addresses")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return guestcfg.Config{}, netip.AddrPort{}, errors.New("overlay: closed")
	}
	if f.hub == nil {
		h, err := startHub(f.allow, f.deliverDirect, f.logf)
		if err != nil {
			return guestcfg.Config{}, netip.AddrPort{}, err
		}
		f.hub = h
		f.router.Store(h.router)
	}
	var prevGen uint64
	if old, ok := f.peers[id]; ok {
		prevGen = old.gen
	}
	f.leaveLocked(id)

	priv, pub, err := newKey()
	if err != nil {
		return guestcfg.Config{}, netip.AddrPort{}, err
	}
	live, strs, routes := expandAddrs(addrs)
	if err := f.hub.setPeer(pub, live); err != nil {
		return guestcfg.Config{}, netip.AddrPort{}, err
	}
	up := f.up
	if opts.Isolated {
		up = nil
	}
	dns, err := startDNS(func(name string) []netip.Addr { return f.resolve(id, name) }, up)
	if err != nil {
		_ = f.hub.removePeer(pub)
		return guestcfg.Config{}, netip.AddrPort{}, err
	}
	mtu := opts.MTU
	if mtu <= 0 {
		mtu = LinkMTU
	}
	f.peers[id] = &peer{
		priv:     slices.Clone(priv),
		pub:      slices.Clone(pub),
		mtu:      mtu,
		gen:      prevGen + 1,
		prefixes: slices.Clone(addrs),
		live:     live,
		dns:      dns,
	}
	f.rebuildLocked()

	return guestcfg.Config{
		PrivateKey:   priv,
		HubPublicKey: f.hub.pub,
		Endpoint:     netip.AddrPortFrom(netip.MustParseAddr(HostGateway), f.hub.port).String(),
		Addresses:    strs,
		Routes:       routes,
		MTU:          mtu,
		Keepalive:    keepalive,
	}, dns.addr, nil
}

// JoinDirect attaches a container that communicates via raw IPv4 packets and
// direct DNS exchanges (such as a micro-VM over vsock) without starting a
// WireGuard UDP peer or per-container host DNS listener.
func (f *Fabric) JoinDirect(id string, addrs []netip.Prefix, opts JoinOptions) (*DirectPeer, guestcfg.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dp, cfg, _, err := f.joinDirectLocked(id, addrs, opts, false)
	return dp, cfg, err
}

// JoinLink attaches a gvx sandbox whose packets come over a packet-link NIC
// (rungv --link-nic): a direct peer, as JoinDirect's, that ServeLink
// connects to the NIC's socket, and a DNS server, as Join's, for rungv
// -host-dns. The guest's configuration has Packet set and no keys.
func (f *Fabric) JoinLink(id string, addrs []netip.Prefix, opts JoinOptions) (*DirectPeer, guestcfg.Config, netip.AddrPort, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.joinDirectLocked(id, addrs, opts, true)
}

func (f *Fabric) joinDirectLocked(id string, addrs []netip.Prefix, opts JoinOptions, link bool) (*DirectPeer, guestcfg.Config, netip.AddrPort, error) {
	if len(addrs) == 0 {
		return nil, guestcfg.Config{}, netip.AddrPort{}, errors.New("overlay: no addresses")
	}
	if f.closed {
		return nil, guestcfg.Config{}, netip.AddrPort{}, errors.New("overlay: closed")
	}
	var prevGen uint64
	if old, ok := f.peers[id]; ok {
		prevGen = old.gen
	}
	f.leaveLocked(id)

	var dns *dnsServer
	if link {
		up := f.up
		if opts.Isolated {
			up = nil
		}
		var err error
		dns, err = startDNS(func(name string) []netip.Addr { return f.resolve(id, name) }, up)
		if err != nil {
			return nil, guestcfg.Config{}, netip.AddrPort{}, err
		}
	}
	live, strs, routes := expandAddrs(addrs)
	mtu := opts.MTU
	if mtu <= 0 {
		mtu = LinkMTU
	}
	dp := &DirectPeer{
		f:        f,
		id:       id,
		isolated: opts.Isolated,
		rx:       make(chan []byte, routerQueued),
		closed:   make(chan struct{}),
	}
	f.peers[id] = &peer{
		mtu:      mtu,
		gen:      prevGen + 1,
		prefixes: slices.Clone(addrs),
		live:     live,
		direct:   dp,
		dns:      dns,
		isolated: opts.Isolated,
		link:     link,
	}
	f.rebuildLocked()

	cfg := guestcfg.Config{
		Addresses: strs,
		Routes:    routes,
		MTU:       mtu,
		Isolated:  opts.Isolated,
		Packet:    link,
	}
	var dnsAddr netip.AddrPort
	if dns != nil {
		dnsAddr = dns.addr
	}
	return dp, cfg, dnsAddr, nil
}

func (f *Fabric) deliverDirect(dst netip.Addr, pkt []byte) bool {
	v := f.view.Load()
	dp := v.direct[dst]
	if dp == nil {
		return false
	}
	dp.deliver(pkt)
	return true
}

func expandAddrs(addrs []netip.Prefix) (live []netip.Addr, strs []string, routes []string) {
	if len(addrs) == 0 {
		return nil, nil, nil
	}
	live = make([]netip.Addr, 0, len(addrs))
	strs = make([]string, 0, len(addrs))
	routes = []string{Pool.String()}
	for _, p := range addrs {
		live = append(live, p.Addr())
		strs = append(strs, p.String())
		if !Pool.Contains(p.Addr()) {
			r := p.Masked().String()
			if !slices.Contains(routes, r) {
				routes = append(routes, r)
			}
		}
	}
	return live, strs, routes
}

// PeerAddrs returns the link prefixes currently recorded for a joined
// container, or false if the container did not join the hub.
func (f *Fabric) PeerAddrs(id string) ([]netip.Prefix, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.peers[id]
	if !ok {
		return nil, false
	}
	return slices.Clone(p.prefixes), true
}

// SetAddrs updates a joined container's allowed IPs on the hub and returns
// a guestcfg.Config with the container's existing key and the new addresses
// and routes, plus the peer's new generation for safe rollback on failure.
// ok is false when id did not join the hub at start.
func (f *Fabric) SetAddrs(id string, addrs []netip.Prefix) (cfg guestcfg.Config, gen uint64, ok bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return guestcfg.Config{}, 0, false, nil
	}
	p, exists := f.peers[id]
	if !exists {
		return guestcfg.Config{}, 0, false, nil
	}
	live, strs, routes := expandAddrs(addrs)
	if p.direct != nil {
		p.gen++
		p.prefixes = slices.Clone(addrs)
		p.live = live
		f.rebuildLocked()
		return guestcfg.Config{
			Addresses: strs,
			Routes:    routes,
			MTU:       p.mtu,
			Isolated:  p.isolated,
			Packet:    p.link,
		}, p.gen, true, nil
	}
	if f.hub == nil {
		return guestcfg.Config{}, 0, false, nil
	}
	if err := f.hub.setPeer(p.pub, live); err != nil {
		return guestcfg.Config{}, 0, true, err
	}
	p.gen++
	p.prefixes = slices.Clone(addrs)
	p.live = live
	f.rebuildLocked()
	return guestcfg.Config{
		PrivateKey:   slices.Clone(p.priv),
		HubPublicKey: slices.Clone(f.hub.pub),
		Endpoint:     netip.AddrPortFrom(netip.MustParseAddr(HostGateway), f.hub.port).String(),
		Addresses:    strs,
		Routes:       routes,
		MTU:          p.mtu,
		Keepalive:    keepalive,
	}, p.gen, true, nil
}

// RevertAddrs restores id's hub allowed IPs to prev only if id is still
// joined at expectedGen (not restarted or superseded by a newer update).
func (f *Fabric) RevertAddrs(id string, expectedGen uint64, prev []netip.Prefix) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	p, exists := f.peers[id]
	if !exists || p.gen != expectedGen {
		return false
	}
	live, _, _ := expandAddrs(prev)
	if p.direct == nil {
		if f.hub == nil {
			return false
		}
		if err := f.hub.setPeer(p.pub, live); err != nil {
			f.logf("overlay: revert peer: %v", err)
			return false
		}
	}
	p.gen++
	p.prefixes = slices.Clone(prev)
	p.live = live
	f.rebuildLocked()
	return true
}

// Leave takes a container off the hub, when its sandbox stopped.
func (f *Fabric) Leave(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.leaveLocked(id) {
		f.rebuildLocked()
	}
}

func (f *Fabric) leaveLocked(id string) bool {
	p, ok := f.peers[id]
	if !ok {
		return false
	}
	delete(f.peers, id)
	if p.direct != nil {
		p.direct.close()
		if p.dns != nil {
			go p.dns.close()
		}
		return true
	}
	if f.hub != nil {
		if err := f.hub.removePeer(p.pub); err != nil {
			f.logf("overlay: remove peer: %v", err)
		}
	}
	if p.dns != nil {
		go p.dns.close()
	}
	return true
}

// SetMembers replaces what the Fabric knows of the containers' networks:
// which containers share a network, and their names. The engine calls it
// after every change.
func (f *Fabric) SetMembers(members []Member) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members = make(map[string]Member, len(members))
	for _, m := range members {
		f.members[m.ID] = m
	}
	f.rebuildLocked()
}

func (f *Fabric) rebuildLocked() {
	v := &view{
		owner:   map[netip.Addr]string{},
		nets:    map[string]map[string]struct{}{},
		members: f.members,
		live:    map[string][]netip.Addr{},
		direct:  map[netip.Addr]*DirectPeer{},
	}
	for id, p := range f.peers {
		for _, a := range p.live {
			v.owner[a] = id
			if p.direct != nil {
				v.direct[a] = p.direct
			}
		}
		v.live[id] = p.live
	}
	for id, m := range f.members {
		set := make(map[string]struct{}, len(m.Endpoints))
		for netID := range m.Endpoints {
			set[netID] = struct{}{}
		}
		v.nets[id] = set
	}
	f.view.Store(v)
}

// Close stops the hub and the DNS servers.
func (f *Fabric) Close() {
	f.mu.Lock()
	f.closed = true
	var dnsToClose []*dnsServer
	for id, p := range f.peers {
		if p.dns != nil {
			dnsToClose = append(dnsToClose, p.dns)
			p.dns = nil
		}
		f.leaveLocked(id)
	}
	if f.hub != nil {
		f.router.Store(nil)
		f.hub.close()
		f.hub = nil
	}
	f.rebuildLocked()
	f.mu.Unlock()
	for _, d := range dnsToClose {
		d.close()
	}
	if f.up != nil {
		f.up.close()
	}
}

// CanReach reports whether a packet from src may reach dst: both are
// containers that joined and share a network.
func (f *Fabric) CanReach(src, dst netip.Addr) bool { return f.allow(src, dst) }

func (f *Fabric) allow(src, dst netip.Addr) bool {
	v := f.view.Load()
	a, ok := v.owner[src]
	if !ok {
		return false
	}
	b, ok := v.owner[dst]
	if !ok {
		return false
	}
	return shares(v.nets[a], v.nets[b])
}

func shares(a, b map[string]struct{}) bool {
	for n := range a {
		if _, ok := b[n]; ok {
			return true
		}
	}
	return false
}

// resolve answers name for the container asker: the addresses of the
// running containers that share a network with it and have the name
// there. A container answers with its address on that network when its
// link has it, and with another of its link's addresses when it joined the
// network after it started.
func (f *Fabric) resolve(asker, name string) []netip.Addr {
	v := f.view.Load()
	mine := v.nets[asker]
	if len(mine) == 0 {
		return nil
	}
	var out []netip.Addr
	for id, m := range v.members {
		live := v.live[id]
		if len(live) == 0 {
			continue
		}
		for netID, ep := range m.Endpoints {
			if _, ok := mine[netID]; !ok {
				continue
			}
			if !slices.ContainsFunc(ep.Names, func(n string) bool { return strings.EqualFold(n, name) }) {
				continue
			}
			addr := ep.Addr
			if !slices.Contains(live, addr) {
				addr = live[0]
			}
			if !slices.Contains(out, addr) {
				out = append(out, addr)
			}
		}
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	return out
}
