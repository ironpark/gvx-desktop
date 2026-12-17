//go:build !windows

package ui

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/overlay/guestcfg"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// fakeNodeRungv writes a rungv v0.20 that runs no sandbox: a run says
// k3s's ready lines, a server's and an agent's, notes its arguments in
// args, and waits for its interrupt.
func fakeNodeRungv(t *testing.T) (path, args string) { return fakeNodeRungvThat(t, "") }

// fakeNodeRungvThat is fakeNodeRungv whose run does also, once the server
// has said it is up, what the shell lines in then say.
func fakeNodeRungvThat(t *testing.T, then string) (path, args string) {
	t.Helper()
	dir := t.TempDir()
	path, args = filepath.Join(dir, "rungv"), filepath.Join(dir, "args")
	t.Cleanup(func() { rungv.ForgetFeatures(path) })
	script := `#!/bin/sh
if [ "$1" = "run" ] && [ "$2" = "-help" ]; then
  echo "  -control-socket string"
  echo "  -control-token-file string"
  exit 2
fi
[ "$1" = "run" ] || exit 0
printf '%s\n' "$*" >> "` + args + `"
echo 'k3s is up and running' >&2
` + then + `
echo 'Annotations and labels have been set successfully on node: n' >&2
trap 'exit 0' INT TERM
while true; do sleep 0.05; done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, args
}

// tokenControl is a server's control that gives its node token.
type tokenControl struct {
	sandbox.Control
	token string
}

func (c tokenControl) CopyFrom(context.Context, string, rungv.CopyOptions) (io.ReadCloser, error) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "node-token", Mode: 0o600, Size: int64(len(c.token) + 1)})
	_, _ = tw.Write([]byte(c.token + "\n"))
	_ = tw.Close()
	return io.NopCloser(&b), nil
}

// Adding a node moves the server onto the nodes' network, restarting it,
// and starts an agent with the server's token, on the network too; the
// cluster then starts and stops whole, and a node is removed alone.
func TestAddNode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rungvPath, argsFile := fakeNodeRungv(t)
	st := store.Store{Dir: t.TempDir()}
	m, p := launch(t, st, rungvPath)
	m.sup.StopGrace = nil // the stand-in ends at its interrupt
	m.controlOf = func(string) (sandbox.Control, bool) { return tokenControl{token: "K10cafe::server:secret"}, true }

	ggui.RunAction(func(u ggui.UI) { m.CreateFromRecipe(u, recipes.Kubernetes) })
	server, _ := m.RecipeSandbox(snapshot(m.Rows), recipes.Kubernetes)
	id := server.Spec.ID
	until(t, p, "the server to be up, as the model shows it", func() bool { return AddNodeBlocked(snapshot(m.Rows)) == "" })
	firstPID := m.sup.State(id).PID

	ggui.RunAction(func(u ggui.UI) { m.AddNode(u) })
	if !snapshot(m.ConfirmOpen) {
		t.Fatal("the first node did not ask before restarting the server")
	}
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	var agent sandbox.Spec
	until(t, p, "the agent to be up", func() bool {
		agents := recipes.Agents(snapshot(m.Specs))
		if len(agents) != 1 {
			return false
		}
		agent = agents[0]
		return m.sup.State(agent.ID).Status == sandbox.Running
	})
	if s, _ := m.spec(id); !strings.Contains(s.Command, "--node-ip=10.88.0.2") {
		t.Errorf("the server's command %q", s.Command)
	}
	if st := m.sup.State(id); st.Status != sandbox.Running || st.PID == firstPID {
		t.Errorf("the server did not restart: %+v", st)
	}
	if agent.Name != "k3s-agent-1" || !slices.Contains(agent.Env, "K3S_TOKEN=K10cafe::server:secret") {
		t.Errorf("agent %+v", agent)
	}
	runs, _ := os.ReadFile(argsFile)
	lines := strings.Split(strings.TrimSpace(string(runs)), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d runs, want the server twice and the agent:\n%s", len(lines), runs)
	}
	if strings.Contains(lines[0], guestcfg.Path) {
		t.Errorf("the single-node server ran netinit: %s", lines[0])
	}
	for _, l := range lines[1:] {
		if !strings.Contains(l, guestcfg.Path) || !strings.Contains(l, "GVX_NET=") || !strings.Contains(l, "-host-dns") {
			t.Errorf("a node ran off the network: %s", l)
		}
	}

	// An agent the server turns away for its password is let in again:
	// the server is made to forget the one it held the name to, once for
	// all the times the agent says so. No other sandbox's word does it.
	var mu sync.Mutex
	var forgot []string
	m.forgetNodePassword = func(_ context.Context, node string) error {
		mu.Lock()
		defer mu.Unlock()
		forgot = append(forgot, node)
		return nil
	}
	rejected := `level=info msg="Waiting to retrieve agent configuration; server is not ready: Node password rejected, duplicate hostname"`
	m.onSandboxLine(id, sandbox.Stderr, rejected)
	m.onSandboxLine(agent.ID, sandbox.Stderr, "level=info msg=\"Starting k3s agent\"")
	m.onSandboxLine(agent.ID, sandbox.Stderr, rejected)
	m.onSandboxLine(agent.ID, sandbox.Stderr, rejected)
	until(t, p, "the server to forget the agent's password", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(forgot) > 0
	})
	for range 5 {
		p.Frame()
	}
	mu.Lock()
	if !slices.Equal(forgot, []string{agent.Hostname}) {
		t.Errorf("the server forgot %q, want the agent's once", forgot)
	}
	mu.Unlock()
	if v := agent.Volumes(); !slices.Equal(v, []string{"k3s-agent-1", "k3s-agent-1-node"}) {
		t.Errorf("the agent's volumes %q, want its data and its identity", v)
	}

	// A second node needs no restart.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) }) // as the dialog closes
	ggui.RunAction(func(u ggui.UI) { m.AddNode(u) })
	if snapshot(m.ConfirmOpen) {
		t.Fatal("the second node asked again")
	}
	until(t, p, "the second agent", func() bool {
		agents := recipes.Agents(snapshot(m.Specs))
		return len(agents) == 2 && m.sup.State(agents[1].ID).Status == sandbox.Running
	})

	// The cluster stops and starts whole.
	ggui.RunAction(func(u ggui.UI) { m.StopSandbox(u, id) })
	until(t, p, "the cluster to stop", func() bool {
		for _, s := range snapshot(m.Specs) {
			if recipes.IsKubernetesNode(s) && m.sup.State(s.ID).Status.Active() {
				return false
			}
		}
		return true
	})
	ggui.RunAction(func(u ggui.UI) { m.StartSandbox(u, id) })
	until(t, p, "the cluster to start", func() bool {
		for _, s := range snapshot(m.Specs) {
			if recipes.IsKubernetesNode(s) && m.sup.State(s.ID).Status != sandbox.Running {
				return false
			}
		}
		return true
	})

	// A cluster reset makes the server's data anew, and its token with
	// it: the agents start again with the new one, once it can be read.
	m.controlOf = func(string) (sandbox.Control, bool) { return tokenControl{token: "K10beef::server:other"}, true }
	m.Offline = false // the reset is the real one, against the stand-in rungv
	ggui.RunAction(func(u ggui.UI) { m.resetCluster(u, id) })
	m.Offline = true
	until(t, p, "the agents to join the new cluster", func() bool {
		agents := recipes.Agents(snapshot(m.Specs))
		for _, a := range agents {
			if !slices.Contains(a.Env, "K3S_TOKEN=K10beef::server:other") || slices.Contains(a.Env, "K3S_TOKEN=K10cafe::server:secret") ||
				m.sup.State(a.ID).Status != sandbox.Running {
				return false
			}
		}
		return len(agents) == 2 && m.sup.State(id).Status == sandbox.Running
	})

	// A node goes alone, and leaves its cluster whichever way it is
	// deleted: as a node, or as the sandbox it is.
	ggui.RunAction(func(u ggui.UI) { m.AskDelete(u, agent.ID) })
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	until(t, p, "the node to go", func() bool { return len(recipes.Agents(snapshot(m.Specs))) == 1 })
	if m.sup.State(agent.ID).Status.Active() {
		t.Error("the removed node still runs")
	}
	if !m.sup.State(id).Status.Active() {
		t.Error("the server stopped with the node")
	}

	// Deleting the server deletes the cluster.
	ggui.RunAction(func(u ggui.UI) { m.AskDelete(u, id) })
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	until(t, p, "the cluster to go", func() bool {
		return !slices.ContainsFunc(snapshot(m.Specs), recipes.IsKubernetesNode)
	})
}

// A server of Kubernetes v1.34 or later ends once as it moves onto the
// nodes' network: kube-proxy ends the process over the node's address,
// which is not the one its Node had. The app starts it again, and the
// node is added as if it had stayed up.
func TestAddNodeRestartsServerOverItsAddress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	moved := filepath.Join(t.TempDir(), "moved")
	// The first run on the nodes' network ends as kube-proxy ends it.
	path, args := fakeNodeRungvThat(t, `case "$*" in
*"server --node-ip=10.88.0.2"*)
  if [ ! -e "`+moved+`" ]; then
    : > "`+moved+`"
    echo 'I1206 19:20:06.828336      34 node.go:209] "NodeIPs changed for the node" node="gvx" newNodeIPs=["10.88.0.2"] oldNodeIPs=["10.0.2.15"]' >&2
    exit 1
  fi;;
esac`)
	st := store.Store{Dir: t.TempDir()}
	m, p := launch(t, st, path)
	m.sup.StopGrace = nil // the stand-in ends at its interrupt
	m.controlOf = func(string) (sandbox.Control, bool) { return tokenControl{token: "K10cafe::server:secret"}, true }

	ggui.RunAction(func(u ggui.UI) { m.CreateFromRecipe(u, recipes.Kubernetes) })
	server, _ := m.RecipeSandbox(snapshot(m.Rows), recipes.Kubernetes)
	id := server.Spec.ID
	until(t, p, "the server to be up, as the model shows it", func() bool { return AddNodeBlocked(snapshot(m.Rows)) == "" })

	ggui.RunAction(func(u ggui.UI) { m.AddNode(u) })
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	until(t, p, "the server to be up again and the agent with it", func() bool {
		agents := recipes.Agents(snapshot(m.Specs))
		if len(agents) != 1 || m.sup.State(agents[0].ID).Status != sandbox.Running {
			return false
		}
		runs, _ := os.ReadFile(args)
		return m.sup.State(id).Status == sandbox.Running && strings.Count(string(runs), "server --node-ip=10.88.0.2") == 2
	})
	runs, _ := os.ReadFile(args)
	if n := strings.Count(strings.TrimSpace(string(runs)), "\n") + 1; n != 4 {
		t.Errorf("%d runs, want the server three times and the agent:\n%s", n, runs)
	}

	// A server the user stops stays stopped, whatever its log says.
	ggui.RunAction(func(u ggui.UI) { m.StopSandbox(u, id) })
	until(t, p, "the server to stop", func() bool { return !m.sup.State(id).Status.Active() })
	for range 5 {
		p.Frame()
	}
	if st := m.sup.State(id).Status; st.Active() {
		t.Errorf("a server the user stopped was started again: %v", st)
	}
}
