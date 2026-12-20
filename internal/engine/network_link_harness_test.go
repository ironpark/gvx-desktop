//go:build !windows

package engine

// Real docker CLI over real sandboxes on user networks: Docker's embedded
// DNS address, a hostname with capitals, a bulk transfer between two
// containers, a network connected to a running container, and an internal
// network. With rungvx v0.42 the networks are packet-link NICs and rungv
// serves 127.0.0.11; with an older rungv, WireGuard links and netinit's
// relay. Skipped unless GVX_ENGINE_HARNESS=1 and without -short.

import (
	"strings"
	"testing"
)

func TestHarnessUserNetworkLinks(t *testing.T) {
	h := startHarness(t)
	if _, errOut, code := h.docker(t, "", "pull", "alpine:3.20"); code != 0 {
		t.Fatalf("pull: %s", errOut)
	}
	packet := h.client.HasRunFlag(t.Context(), "link-nic")
	t.Logf("rungv has -link-nic: %v", packet)
	for _, n := range []string{"gvxd-l-a", "gvxd-l-b"} {
		if _, errOut, code := h.docker(t, "", "network", "create", n); code != 0 {
			t.Fatalf("network create %s: %s", n, errOut)
		}
	}
	if _, errOut, code := h.docker(t, "", "network", "create", "--internal", "gvxd-l-int"); code != 0 {
		t.Fatalf("network create internal: %s", errOut)
	}
	t.Cleanup(func() {
		h.docker(t, "", "rm", "-f", "gvxd-l-sink", "gvxd-l-late")
		h.docker(t, "", "network", "rm", "gvxd-l-a", "gvxd-l-b", "gvxd-l-int")
	})
	// The sink keeps what comes on 9000, adding to it, as the loop that
	// listens again would otherwise empty it; it answers HTTP on 8080.
	if _, errOut, code := h.docker(t, "", "run", "-d", "--name", "gvxd-l-sink", "--network", "gvxd-l-a",
		"--hostname", "Platypus", "alpine:3.20", "sh", "-c",
		`(while true; do nc -l -p 9000 >> /tmp/got; done) & while true; do printf "HTTP/1.0 200 OK\r\n\r\nsink\n" | nc -l -p 8080; done`); code != 0 {
		t.Fatalf("run sink: %s", errOut)
	}

	run := func(t *testing.T, network, script string) string {
		t.Helper()
		out, errOut, code := h.docker(t, "", "run", "--rm", "--network", network, "alpine:3.20", "sh", "-c", script)
		if code != 0 {
			t.Fatalf("(%d) out=%q err=%q", code, out, errOut)
		}
		return out
	}

	t.Run("link", func(t *testing.T) {
		// Both links are 60000 bytes on macOS and Linux.
		out := run(t, "gvxd-l-a", "cat /sys/class/net/gvx0/mtu; ps -o args | grep -c '[g]vx-dns-relay' || true")
		lines := strings.Fields(out)
		if len(lines) != 2 || lines[0] != "60000" {
			t.Fatalf("gvx0: %q", out)
		}
		relays := lines[1]
		if packet && relays != "0" || !packet && relays != "1" {
			t.Fatalf("netinit DNS relays running: %s (packet link %v)", relays, packet)
		}
	})

	t.Run("embedded_dns_and_hostname", func(t *testing.T) {
		out := run(t, "gvxd-l-a",
			"nslookup gvxd-l-sink 127.0.0.11 | grep -c '^Address: 10\\.89\\.'; "+
				"nslookup platypus 127.0.0.11 | grep -c '^Address: 10\\.89\\.'; "+
				"nslookup -type=a example.com 127.0.0.11 >/dev/null && echo internet; "+
				"wget -qO- -T 5 http://platypus:8080/")
		if strings.Fields(out)[0] != "1" || strings.Fields(out)[1] != "1" || !strings.Contains(out, "internet") || !strings.Contains(out, "sink") {
			t.Fatalf("out=%q", out)
		}
		// The sink finds its own hostname in lower case too.
		got, errOut, code := h.docker(t, "", "exec", "gvxd-l-sink", "sh", "-c", "getent hosts platypus && getent hosts Platypus")
		if code != 0 {
			t.Fatalf("exec getent (%d): %q %q", code, got, errOut)
		}
	})

	t.Run("bulk_transfer", func(t *testing.T) {
		// busybox nc ends at the end of its input, and what the sandbox
		// had yet to send goes with it when it exits: stay a moment.
		run(t, "gvxd-l-a", "head -c 50000000 /dev/zero | nc -w 2 gvxd-l-sink 9000; sleep 3")
		var got string
		for range 20 {
			// busybox nc -l may not see the sender's close: the size of
			// what it kept tells.
			out, _, _ := h.docker(t, "", "exec", "gvxd-l-sink", "stat", "-c", "%s", "/tmp/got")
			if got = strings.TrimSpace(out); got == "50000000" {
				return
			}
			run(t, "gvxd-l-a", "sleep 0.5")
		}
		t.Fatalf("the sink received %q bytes, want 50000000", got)
	})

	t.Run("connect_running", func(t *testing.T) {
		if _, errOut, code := h.docker(t, "", "run", "-d", "--name", "gvxd-l-late", "--network", "gvxd-l-b", "alpine:3.20", "sleep", "300"); code != 0 {
			t.Fatalf("run late: %s", errOut)
		}
		if _, errOut, code := h.docker(t, "", "network", "connect", "gvxd-l-a", "gvxd-l-late"); code != 0 {
			t.Fatalf("network connect: %s", errOut)
		}
		var out string
		for range 20 {
			o, _, code := h.docker(t, "", "exec", "gvxd-l-late", "wget", "-qO-", "-T", "2", "http://gvxd-l-sink:8080/")
			if out = o; code == 0 && strings.Contains(o, "sink") {
				break
			}
		}
		if !strings.Contains(out, "sink") {
			t.Fatalf("after connect: %q", out)
		}
		if _, errOut, code := h.docker(t, "", "network", "disconnect", "gvxd-l-a", "gvxd-l-late"); code != 0 {
			t.Fatalf("network disconnect: %s", errOut)
		}
		if o, _, code := h.docker(t, "", "exec", "gvxd-l-late", "wget", "-qO-", "-T", "2", "http://gvxd-l-sink:8080/"); code == 0 {
			t.Fatalf("reached the sink after disconnect: %q", o)
		}
	})

	t.Run("internal", func(t *testing.T) {
		out := run(t, "gvxd-l-int", "nslookup -type=a example.com 127.0.0.11 >/dev/null 2>&1 && echo leaked; wget -qO- -T 3 http://1.1.1.1/ >/dev/null 2>&1 && echo leaked; echo done")
		if strings.Contains(out, "leaked") {
			t.Fatalf("an internal network reached out: %q", out)
		}
	})
}
