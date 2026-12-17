package ui

// The cluster's nodes: its server, the Kubernetes recipe's sandbox, and
// the agents that join it, one sandbox each, on the nodes' network
// (internal/nodenet, docs/design/k3s-clusters.md §2).

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/nodenet"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func nodesEqual(a, b []kubeapi.Node) bool { return reflect.DeepEqual(a, b) }

// ClusterNode is a node of the cluster as the Nodes card shows it: its
// sandbox, and what the API server says of it, once it registered.
type ClusterNode struct {
	Row    Row
	Server bool
	// Addr is its address on the nodes' network, "" while it is off it.
	Addr string
	// Registered says the API server lists it; Ready, Unschedulable, NodeName and Version are its.
	Registered, Ready, Unschedulable bool
	Version                          string
	NodeName                         string
}

// Equal compares two nodes.
func (n ClusterNode) Equal(o ClusterNode) bool {
	return n.Row.Equal(o.Row) && n.Server == o.Server && n.Addr == o.Addr &&
		n.Registered == o.Registered && n.Ready == o.Ready && n.Unschedulable == o.Unschedulable &&
		n.Version == o.Version && n.NodeName == o.NodeName
}

// controlPlaneLabel marks a server's node.
const controlPlaneLabel = "node-role.kubernetes.io/control-plane"

// clusterNodes lists the server and the agents of rows, in that order,
// with their nodes in kube. An agent's node has its sandbox's name; the
// server's is the one with the control plane.
func clusterNodes(rows []Row, kube []kubeapi.Node) []ClusterNode {
	var specs []sandbox.Spec
	byID := map[string]Row{}
	for _, r := range rows {
		specs = append(specs, r.Spec)
		byID[r.Spec.ID] = r
	}
	withKube := func(n ClusterNode, match func(kubeapi.Node) bool) ClusterNode {
		if a, ok := recipes.NodeAddr(n.Row.Spec); ok {
			n.Addr = a.String()
		}
		for _, k := range kube {
			if match(k) {
				n.Registered, n.Ready, n.Unschedulable = true, k.Ready(), k.Unschedulable()
				n.Version, n.NodeName = k.Status.NodeInfo.KubeletVersion, k.Name()
				break
			}
		}
		return n
	}
	var out []ClusterNode
	for _, r := range rows {
		if r.Spec.Recipe == recipes.Kubernetes {
			out = append(out, withKube(ClusterNode{Row: r, Server: true}, func(k kubeapi.Node) bool {
				_, ok := k.Metadata.Labels[controlPlaneLabel]
				return ok
			}))
			break
		}
	}
	for _, a := range recipes.Agents(specs) {
		name := a.Hostname
		if name == "" {
			name = a.Name
		}
		out = append(out, withKube(ClusterNode{Row: byID[a.ID]}, func(k kubeapi.Node) bool { return k.Name() == name }))
	}
	return out
}

// agentsOfServer are the IDs of the agents of server's cluster in specs:
// another cluster's agents are not its own.
func agentsOfServer(specs []sandbox.Spec, server sandbox.Spec) []string {
	var ids []string
	for _, a := range recipes.ClusterAgentSpecs(specs, recipes.ClusterNameOf(server)) {
		ids = append(ids, a.ID)
	}
	return ids
}

// forAgents calls fn with each of the agents of server's cluster and its
// state, as the server is paused, resumed, started or stopped.
func (m *Model) forAgents(u ggui.UI, server sandbox.Spec, fn func(_ ggui.UI, id string, st sandbox.State)) {
	for _, a := range agentsOfServer(u.Peek(m.Specs), server) {
		fn(u, a, m.sup.State(a))
	}
}

// AddNodeBlocked says why a node cannot be added now, or "" when one can:
// the cluster's server must run, with rungv's control, which reads its
// token.
func AddNodeBlocked(rows []Row) string {
	var specs []sandbox.Spec
	for _, r := range rows {
		specs = append(specs, r.Spec)
	}
	for _, r := range rows {
		if r.Spec.Recipe != recipes.Kubernetes {
			continue
		}
		switch {
		case r.State.Status != sandbox.Running || r.State.Paused:
			return tr("Start the cluster to add a node.")
		case !r.State.Control:
			return tr("Adding nodes needs rungvx 0.20 or later.")
		case recipes.NextAgent(specs) == 0:
			return tr("The cluster has as many nodes as its network holds.")
		}
		return ""
	}
	return tr("Set up Kubernetes to add a node.")
}

// addNodeBlocked is AddNodeBlocked for the cluster the page shows. The
// nodes' network has one server's address: the cluster named k3s is the
// one that takes more nodes.
func (m *Model) addNodeBlocked(r ggui.Read, rows []Row) string {
	if server, ok := m.activeClusterRow(r, rows); ok && recipes.ClusterNameOf(server.Spec) != recipes.DefaultClusterName {
		return tr("Only the cluster named %s takes more nodes.", recipes.DefaultClusterName)
	}
	return AddNodeBlocked(rows)
}

// AddNode adds an agent to the cluster and starts it. The first one moves
// the server onto the nodes' network, which restarts it: the user is asked
// first.
func (m *Model) AddNode(u ggui.UI) {
	if u.Peek(m.AddingNode) {
		return
	}
	rows := u.Peek(m.Rows)
	if why := compute(func(r ggui.Read) string { return m.addNodeBlocked(r, rows) }); why != "" {
		m.toastError(u, tr("Could not add a node"), errors.New(why))
		return
	}
	var server Row
	if s, ok := recipes.ClusterServerSpec(u.Peek(m.Specs), recipes.DefaultClusterName); ok {
		for _, r := range rows {
			if r.Spec.ID == s.ID {
				server = r
			}
		}
	}
	if _, on := recipes.NodeAddr(server.Spec); on {
		m.addAgent(u, server.Spec.ID)
		return
	}
	m.Offer(u, tr("Add a node?"),
		tr("The cluster's server restarts to join the network its nodes share, and its pods restart with it. Then the new node joins."),
		tr("Restart and add"), func(u ggui.UI) {
			if u.Peek(m.AddingNode) {
				return
			}
			u.Set(m.AddingNode, true)
			moved := recipes.WithNodeNetwork(server.Spec)
			m.replaceSpec(u, moved)
			timeout := time.Duration(u.Peek(m.Settings).StopTimeout) * time.Second
			m.async(func(context.Context) error { return m.sup.Stop(moved.ID, timeout) }, func(u ggui.UI, _ error) {
				m.StartSandbox(u, moved.ID)
				m.addAgent(u, moved.ID)
			})
		})
}

// nodeTokenWait is how long adding a node waits for the server to be up
// and its token to be there.
const nodeTokenWait = 4 * time.Minute

// addAgent reads the join token from the running server serverID, as soon
// as it is up, then saves and starts a new agent.
func (m *Model) addAgent(u ggui.UI, serverID string) {
	u.Set(m.AddingNode, true)
	toast := m.Toasts.Push(u, ui.Toast(tr("Adding a node"), tr("Waiting for the cluster's server…")).Loading())
	var token string
	m.async(func(ctx context.Context) (err error) {
		token, err = m.serverToken(ctx, serverID)
		return err
	}, func(u ggui.UI, err error) {
		u.Set(m.AddingNode, false)
		if err != nil {
			m.Toasts.Update(u, toast, ui.Toast(tr("Could not add a node"), err.Error()).Error())
			return
		}
		specs := u.Peek(m.Specs)
		server, ok := m.spec(serverID)
		n := recipes.NextAgent(specs)
		if !ok || n == 0 {
			m.Toasts.Update(u, toast, ui.Toast(tr("Could not add a node"), AddNodeBlocked(u.Peek(m.Rows))).Error())
			return
		}
		agent := recipes.KubernetesAgentNode(server, n, token)
		agent.Name = uniqueName(specs, agent.Name)
		agent.Hostname = agent.Name
		m.saveSpecs(u, append(slices.Clone(specs), agent))
		m.StartSandbox(u, agent.ID)
		m.Toasts.Update(u, toast, ui.Toast(tr("Added %s", agent.Name), tr("It joins the cluster in a minute or so.")).Success())
	})
}

// serverToken waits for the server serverID to be up and reads the token
// its agents join with.
func (m *Model) serverToken(ctx context.Context, serverID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeTokenWait)
	defer cancel()
	for {
		if ctl, ok := m.sandboxControl(serverID); ok && m.sup.State(serverID).Status == sandbox.Running {
			if token, err := nodenet.ServerToken(ctx, ctl); err == nil {
				return token, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", errors.New(tr("The cluster's server did not come up."))
		case <-time.After(2 * time.Second):
		}
	}
}

// rejoinAgents starts the cluster's agents once its server serverID, whose
// data was made anew, is up: with the token it has now, which is not the
// one they were made with and would be turned away with.
func (m *Model) rejoinAgents(u ggui.UI, serverID string) {
	server, ok := m.spec(serverID)
	if !ok || len(agentsOfServer(u.Peek(m.Specs), server)) == 0 {
		return
	}
	cluster := recipes.ClusterNameOf(server)
	var token string
	m.async(func(ctx context.Context) (err error) {
		token, err = m.serverToken(ctx, serverID)
		return err
	}, func(u ggui.UI, err error) {
		if err != nil {
			if server, ok := m.spec(serverID); ok {
				m.toastError(u, tr("Could not start %s", server.Name), err)
			}
			return
		}
		specs := slices.Clone(u.Peek(m.Specs))
		var agents []string
		for i, s := range specs {
			if s.Recipe == recipes.KubernetesAgent && recipes.ClusterNameOf(s) == cluster {
				specs[i] = recipes.WithAgentToken(s, token)
				agents = append(agents, s.ID)
			}
		}
		m.saveSpecs(u, specs)
		for _, a := range agents {
			m.StartSandbox(u, a)
		}
	})
}

// replaceSpec saves spec in place of the spec with its ID.
func (m *Model) replaceSpec(u ggui.UI, spec sandbox.Spec) {
	specs := slices.Clone(u.Peek(m.Specs))
	for i, s := range specs {
		if s.ID == spec.ID {
			specs[i] = spec
		}
	}
	m.saveSpecs(u, specs)
}

// AskRemoveNode confirms and removes an agent: its sandbox stops, its node
// leaves the cluster, and its sandbox and volume are deleted.
func (m *Model) AskRemoveNode(u ggui.UI, id string) {
	spec, ok := m.spec(id)
	if !ok || spec.Recipe != recipes.KubernetesAgent {
		return
	}
	m.Confirm(u, tr("Remove %s?", spec.Name),
		tr("Its pods are made again on the other nodes, if a controller keeps them. Its sandbox and its volume are deleted."),
		tr("Remove node"), func(u ggui.UI) { m.removeAgents(u, []sandbox.Spec{spec}, true) })
}

// removeAgents stops the agents, deletes their nodes from the cluster when
// deleteNodes says to and its API server answers, and deletes their
// sandboxes and volumes.
func (m *Model) removeAgents(u ggui.UI, agents []sandbox.Spec, deleteNodes bool) {
	if len(agents) == 0 {
		return
	}
	timeout := time.Duration(u.Peek(m.Settings).StopTimeout) * time.Second
	m.async(func(ctx context.Context) error {
		var errs []error
		for _, a := range agents {
			errs = append(errs, m.sup.Stop(a.ID, timeout))
		}
		if _, err := os.Stat(recipes.Kubeconfig()); deleteNodes && err == nil {
			if c, err := kubeapi.Open(recipes.Kubeconfig()); err == nil {
				for _, a := range agents {
					_ = c.DeleteNode(ctx, a.Hostname) // a cluster that is down keeps it NotReady
				}
				c.Close()
			}
		}
		for _, a := range agents {
			for _, v := range a.Volumes() {
				if c := m.Client(); c != nil {
					errs = append(errs, c.RemoveVolume(ctx, v))
				}
			}
		}
		return errors.Join(errs...)
	}, func(u ggui.UI, err error) {
		ids := map[string]bool{}
		for _, a := range agents {
			ids[a.ID] = true
			m.sup.Forget(a.ID)
			m.setResume(u, a.ID, false)
		}
		m.saveSpecs(u, slices.DeleteFunc(slices.Clone(u.Peek(m.Specs)), func(s sandbox.Spec) bool { return ids[s.ID] }))
		if err != nil {
			m.toastError(u, tr("Could not remove every part of the node"), err)
		}
		m.LoadVolumes(u)
		m.LoadPods(u)
	})
}

// readmitEvery is how often the app answers one agent's rejected password:
// an agent says so every few seconds until it is let in.
const readmitEvery = 30 * time.Second

// launch is the supervisor's Launch: a node of the cluster runs as
// recipes.NodeAsRun has it, on the nodes' network when it has an address
// there.
func (m *Model) launch(spec sandbox.Spec) (sandbox.Spec, func(), error) {
	return m.nodes.Launch(recipes.NodeAsRun(spec))
}

// onSandboxLine sees each line a sandbox writes, on the goroutine reading
// it: an agent the cluster's server turns away for its password is let in
// again.
func (m *Model) onSandboxLine(id string, _ sandbox.Stream, line string) {
	if strings.Contains(line, recipes.NodePasswordRejected) {
		m.post(func(u ggui.UI) { m.readmitNode(u, id) })
	}
}

// nodeRestartEvery is how often the app starts one node again that ended
// over its address: once is what it takes, and a node that goes on ending
// is left ended, for its log to say why.
const nodeRestartEvery = 2 * time.Minute

// restartNodeOverAddress starts the cluster's node spec again when it has
// just ended over its address (recipes.NodeEndedOverAddress). It reports a
// node started again, whose end is not one to tell the user of.
func (m *Model) restartNodeOverAddress(u ggui.UI, spec sandbox.Spec) bool {
	if !recipes.NodeEndedOverAddress(spec, m.sup.State(spec.ID), m.sup.Logs(spec.ID).Snapshot()) {
		return false
	}
	if last, ok := m.nodeRestarted[spec.ID]; ok && time.Since(last) < nodeRestartEvery {
		return false
	}
	if m.nodeRestarted == nil {
		m.nodeRestarted = map[string]time.Time{}
	}
	m.nodeRestarted[spec.ID] = time.Now()
	m.startSandbox(u, spec.ID, false)
	return m.sup.State(spec.ID).Status.Active()
}

// readmitNode makes the cluster's server forget the password it holds the
// agent id to, so that its next try joins. The server keeps the password a
// node's name first joined with and turns away any other; an agent keeps
// its own in a volume, and has another only when that copy is gone: an
// agent made before it had the volume, one whose volume was deleted, or a
// new one under the name of a node that was removed while the cluster was
// down. The names are the app's own to give, so the agent with one is the
// node of that name.
func (m *Model) readmitNode(_ ggui.UI, id string) {
	spec, ok := m.spec(id)
	if !ok || spec.Recipe != recipes.KubernetesAgent || m.quitting {
		return
	}
	if at, ok := m.readmitted[id]; ok && time.Since(at) < readmitEvery {
		return
	}
	if m.readmitted == nil {
		m.readmitted = map[string]time.Time{}
	}
	m.readmitted[id] = time.Now()
	m.async(func(ctx context.Context) error {
		if m.forgetNodePassword != nil {
			return m.forgetNodePassword(ctx, spec.Hostname)
		}
		c, err := kubeapi.Open(recipes.Kubeconfig())
		if err != nil {
			return err
		}
		defer c.Close()
		return c.ForgetNodePassword(ctx, spec.Hostname)
	}, func(ggui.UI, error) {
		// A server that did not answer is asked again when the agent has
		// said so for readmitEvery more.
	})
}
