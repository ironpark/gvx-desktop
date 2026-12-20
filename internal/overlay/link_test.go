//go:build unix

package overlay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// linkDir is a directory short enough for socket paths: t.TempDir is not
// on macOS.
func linkDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gvxl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// ipv4Packet is an IPv4 packet from src to dst carrying size bytes.
func ipv4Packet(src, dst string, size int) []byte {
	p := make([]byte, 20+size)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	p[9] = 17
	s, d := netip.MustParseAddr(src).As4(), netip.MustParseAddr(dst).As4()
	copy(p[12:], s[:])
	copy(p[16:], d[:])
	for i := range size {
		p[20+i] = byte(i)
	}
	return p
}

func writeFrame(t *testing.T, c net.Conn, pkt []byte) {
	t.Helper()
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(pkt)))
	if _, err := c.Write(append(hdr[:], pkt...)); err != nil {
		t.Fatal(err)
	}
}

func readFrame(c net.Conn, wait time.Duration) ([]byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(wait))
	var hdr [4]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return nil, err
	}
	pkt := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	_, err := io.ReadFull(c, pkt)
	return pkt, err
}

func dialLink(t *testing.T, path string) net.Conn {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// Two sandboxes with packet-link NICs reach each other through the fabric,
// as rungv's frames carry their packets, whatever their size; a packet from
// an address that is not the sandbox's goes nowhere, and a connection that
// comes later takes the place of the first.
func TestPacketLinksCarryPacketsBetweenSandboxes(t *testing.T) {
	f := New(t.Logf)
	t.Cleanup(f.Close)
	dir := linkDir(t)
	join := func(id, addr string) (string, netip.AddrPort) {
		t.Helper()
		peer, cfg, dns, err := f.JoinLink(id, []netip.Prefix{netip.MustParsePrefix(addr + "/24")}, JoinOptions{MTU: PacketLinkMTU})
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.Packet || cfg.PrivateKey != nil || cfg.Endpoint != "" || cfg.MTU != PacketLinkMTU || !dns.IsValid() {
			t.Fatalf("%s: config %+v, DNS server %v", id, cfg, dns)
		}
		sock := filepath.Join(dir, id+".link")
		if err := ServeLink(sock, peer, t.Logf); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: socket %v, %v; want mode 0600", id, fi, err)
		}
		return sock, dns
	}
	webSock, webDNS := join("web", "10.89.1.2")
	dbSock, _ := join("db", "10.89.1.3")
	f.SetMembers([]Member{
		{ID: "web", Endpoints: map[string]Endpoint{"n1": {Addr: netip.MustParseAddr("10.89.1.2"), Names: []string{"web"}}}},
		{ID: "db", Endpoints: map[string]Endpoint{"n1": {Addr: netip.MustParseAddr("10.89.1.3"), Names: []string{"db", "Postgres"}}}},
	})

	web, db := dialLink(t, webSock), dialLink(t, dbSock)
	time.Sleep(50 * time.Millisecond) // the accepts

	for _, size := range []int{1, 1400, 2100, 59000} {
		pkt := ipv4Packet("10.89.1.2", "10.89.1.3", size)
		writeFrame(t, web, pkt)
		got, err := readFrame(db, 5*time.Second)
		if err != nil || !bytes.Equal(got, pkt) {
			t.Fatalf("%d bytes: db read %d bytes, %v", size, len(got), err)
		}
	}
	// A burst goes across whole and in order.
	for i := range 200 {
		writeFrame(t, db, ipv4Packet("10.89.1.3", "10.89.1.2", 1000+i))
	}
	for i := range 200 {
		got, err := readFrame(web, 5*time.Second)
		if err != nil || len(got) != 20+1000+i {
			t.Fatalf("burst packet %d: %d bytes, %v", i, len(got), err)
		}
	}

	// A spoofed source goes nowhere.
	writeFrame(t, web, ipv4Packet("10.89.1.9", "10.89.1.3", 10))
	if got, err := readFrame(db, 200*time.Millisecond); err == nil {
		t.Fatalf("a spoofed packet arrived: %d bytes", len(got))
	}

	// A connection that comes later, as after a restore, takes over.
	db2 := dialLink(t, dbSock)
	time.Sleep(50 * time.Millisecond)
	pkt := ipv4Packet("10.89.1.2", "10.89.1.3", 64)
	writeFrame(t, web, pkt)
	if got, err := readFrame(db2, 5*time.Second); err != nil || !bytes.Equal(got, pkt) {
		t.Fatalf("the new connection read %d bytes, %v", len(got), err)
	}
	if _, err := readFrame(db, time.Second); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the old connection stays open: %v", err)
	}

	// The sandbox's DNS server answers its network's names in any case.
	if got := aRecords(query(t, webDNS, "udp", "postgres", dnsmessage.TypeA)); !slices.Equal(got, []string{"10.89.1.3"}) {
		t.Fatalf("postgres = %v", got)
	}

	// Leaving takes the socket and the DNS server away.
	f.Leave("db")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(dbSock); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the socket stays after the sandbox left")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := readFrame(db2, 2*time.Second); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the NIC's connection stays open after the sandbox left: %v", err)
	}
}

// A frame longer than an IP packet can be is not a frame: the connection
// closes.
func TestPacketLinkRefusesOversizedFrames(t *testing.T) {
	f := New(t.Logf)
	t.Cleanup(f.Close)
	peer, _, _, err := f.JoinLink("web", []netip.Prefix{netip.MustParsePrefix("10.89.1.2/24")}, JoinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(linkDir(t), "web.link")
	if err := ServeLink(sock, peer, t.Logf); err != nil {
		t.Fatal(err)
	}
	c := dialLink(t, sock)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], 70000)
	if _, err := c.Write(hdr[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := readFrame(c, 2*time.Second); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the connection stays open: %v", err)
	}
}
