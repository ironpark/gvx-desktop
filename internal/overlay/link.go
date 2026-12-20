package overlay

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"sync"

	"github.com/ironpark/gvx-desktop/internal/overlay/guestcfg"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// maxLinkFrame is the largest packet a packet-link frame carries: an IPv4
// packet's 65535 bytes.
const maxLinkFrame = 65535

// linkBatch is how many packets the app writes to a link before it flushes.
const linkBatch = 64

// LinkNICArgs are the rungv run flags that give a sandbox a packet-link NIC
// for its networks, dialing socket, with mtu.
func LinkNICArgs(socket string, mtu int) []string {
	return []string{"-link-nic", "name=" + guestcfg.LinkName + ",socket=" + sandbox.KVValue(socket) + ",mtu=" + strconv.Itoa(mtu)}
}

// linkServer is the app's end of a sandbox's packet-link NIC: the Unix
// socket rungv dials, which carries the NIC's IP packets as rungv frames
// them, a 4-byte big-endian length and the packet. Packets from the NIC go
// into the fabric through peer, and the fabric's for it go out to the NIC.
type linkServer struct {
	ln   net.Listener
	peer *DirectPeer
	logf func(string, ...any)

	mu   sync.Mutex
	conn net.Conn
	w    *bufio.Writer
}

// ServeLink listens on path for the packet-link NIC of the sandbox that
// joined as peer (Fabric.JoinLink), until the peer leaves the fabric. rungv
// dials the socket once, before it starts the guest. A connection that
// comes later, as from a restore, takes the place of the one before.
func ServeLink(path string, peer *DirectPeer, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	// Only the app's own user may dial in: the socket is the container. On
	// Windows the socket has the ACL of its folder, the user's own; chmod
	// does not apply to it there.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			_ = ln.Close()
			return err
		}
	}
	s := &linkServer{ln: ln, peer: peer, logf: logf}
	go s.accept()
	go s.send()
	go func() {
		<-peer.closed
		s.close()
	}()
	return nil
}

func (s *linkServer) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		select {
		case <-s.peer.closed:
			_ = conn.Close()
			return
		default:
		}
		s.mu.Lock()
		old := s.conn
		s.conn, s.w = conn, bufio.NewWriterSize(conn, 256<<10)
		s.mu.Unlock()
		if old != nil {
			_ = old.Close()
		}
		go s.recv(conn)
	}
}

// recv passes the packets that come from the NIC to the fabric, which
// drops those not from the container's own addresses.
func (s *linkServer) recv(conn net.Conn) {
	r := bufio.NewReaderSize(conn, 256<<10)
	var hdr [4]byte
	buf := make([]byte, maxLinkFrame)
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n == 0 || n > maxLinkFrame {
			s.logf("overlay: link %s: frame of %d bytes", s.peer.id, n)
			s.drop(conn)
			return
		}
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			return
		}
		// Send copies what it keeps.
		s.peer.Send(buf[:n])
	}
}

// send writes the fabric's packets for the container to the NIC, a batch
// of what is waiting at a time, then flushes.
func (s *linkServer) send() {
	var hdr [4]byte
	for {
		pkt, ok := s.peer.Recv()
		if !ok {
			return
		}
		s.mu.Lock()
		conn, w := s.conn, s.w
		s.mu.Unlock()
		if w == nil {
			continue // no NIC yet: drop, as a link that is down does
		}
		var err error
		for n := 0; ; n++ {
			binary.BigEndian.PutUint32(hdr[:], uint32(len(pkt)))
			if _, err = w.Write(hdr[:]); err == nil {
				_, err = w.Write(pkt)
			}
			if err != nil || n+1 >= linkBatch || len(s.peer.rx) == 0 {
				break
			}
			if pkt, ok = s.peer.Recv(); !ok {
				break
			}
		}
		if err == nil {
			err = w.Flush()
		}
		if err != nil {
			s.drop(conn)
		}
		if !ok {
			return
		}
	}
}

// drop closes conn, if it is still the NIC's connection.
func (s *linkServer) drop(conn net.Conn) {
	s.mu.Lock()
	if s.conn == conn {
		s.conn, s.w = nil, nil
	}
	s.mu.Unlock()
	_ = conn.Close()
}

// close stops listening, which takes the socket file away, and closes the
// NIC's connection.
func (s *linkServer) close() {
	_ = s.ln.Close()
	s.mu.Lock()
	conn := s.conn
	s.conn, s.w = nil, nil
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}
