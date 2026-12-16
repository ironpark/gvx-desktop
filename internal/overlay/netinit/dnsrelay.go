//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/ironpark/gvx-desktop/internal/overlay/guestcfg"
)

const (
	// relayReady is what the relay writes to its parent once it listens.
	relayReady = "ok"
	// relayStartWait is how long netinit waits for the relay to listen
	// before it runs the container's command without it.
	relayStartWait = 3 * time.Second
	// relayQueryTimeout bounds one UDP query to the upstream.
	relayQueryTimeout = 5 * time.Second
	// relayIdle closes a TCP connection that has passed nothing for it.
	relayIdle = 30 * time.Second
	// relayInflight bounds the UDP queries waiting on the upstream; one
	// past it is dropped, and the client asks again.
	relayInflight = 64
)

// startDNSRelay starts netinit again as the relay of guestcfg.EmbeddedDNSAddr
// to upstream, and waits until it listens. It runs on as a process of the
// container's own, in a session of its own so that a terminal's signals pass
// it by; the sandbox ends it with the rest when the command exits.
func startDNSRelay(upstream string) error {
	self, err := os.Executable()
	if err != nil {
		self = guestcfg.Path
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.Command(self, guestcfg.RelayArg, guestcfg.EmbeddedDNSAddr, upstream)
	cmd.ExtraFiles = []*os.File{w} // fd 3
	cmd.Env = []string{"GOMAXPROCS=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	// The relay is the command's to keep: netinit does not wait for it.
	defer cmd.Process.Release()

	got := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(r, 512))
		got <- strings.TrimSpace(string(b))
	}()
	select {
	case msg := <-got:
		if msg == relayReady {
			return nil
		}
		if msg == "" {
			msg = "it exited"
		}
		return errors.New(msg)
	case <-time.After(relayStartWait):
		return fmt.Errorf("it did not listen within %s", relayStartWait)
	}
}

// runDNSRelay is the relay process: it listens on addr over UDP and TCP,
// says so on fd 3, and passes each query to upstream and its answer back.
func runDNSRelay(addr, upstream string) int {
	ready := os.NewFile(3, "ready")
	fail := func(err error) int {
		if ready != nil {
			fmt.Fprintf(ready, "%v\n", err)
			ready.Close()
		}
		return 1
	}
	pc, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return fail(err)
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		pc.Close()
		return fail(err)
	}
	if ready != nil {
		fmt.Fprintln(ready, relayReady)
		ready.Close()
	}
	go relayTCP(ln, upstream)
	relayUDP(pc, upstream)
	return 0
}

func relayUDP(pc net.PacketConn, upstream string) {
	inflight := make(chan struct{}, relayInflight)
	buf := make([]byte, 64<<10)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		select {
		case inflight <- struct{}{}:
		default:
			continue
		}
		q := append([]byte(nil), buf[:n]...)
		go func() {
			defer func() { <-inflight }()
			if a := relayQuery(q, upstream); a != nil {
				_, _ = pc.WriteTo(a, from)
			}
		}()
	}
}

// relayQuery asks upstream q over UDP and returns its answer, nil when none
// came in time.
func relayQuery(q []byte, upstream string) []byte {
	c, err := net.Dial("udp4", upstream)
	if err != nil {
		return nil
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(relayQueryTimeout))
	if _, err := c.Write(q); err != nil {
		return nil
	}
	a := make([]byte, 64<<10)
	n, err := c.Read(a)
	if err != nil {
		return nil
	}
	return a[:n]
}

func relayTCP(ln net.Listener, upstream string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		go relayConn(conn, upstream)
	}
}

// relayConn passes one DNS-over-TCP connection to upstream, both ways,
// until either side closes it or it idles.
func relayConn(conn net.Conn, upstream string) {
	defer conn.Close()
	up, err := net.DialTimeout("tcp4", upstream, relayQueryTimeout)
	if err != nil {
		return
	}
	defer up.Close()
	done := make(chan struct{}, 2)
	pass := func(dst, src net.Conn) {
		buf := make([]byte, 16<<10)
		for {
			_ = src.SetReadDeadline(time.Now().Add(relayIdle))
			n, err := src.Read(buf)
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}
	go pass(up, conn)
	go pass(conn, up)
	<-done
	<-done
}
