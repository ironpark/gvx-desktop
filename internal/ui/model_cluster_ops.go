package ui

// What is done to a cluster as a whole from the Kubernetes page: another
// Kubernetes version for it, a clean start, and its deletion. Each is of
// the cluster the page shows, its server and the agents that joined it,
// and leaves the other clusters alone.

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// clusterParts is a cluster as its sandboxes make it: its name, its
// server, and every node of it, the server first.
type clusterParts struct {
	Name   string
	Server sandbox.Spec
	Nodes  []sandbox.Spec
}

// ids are the IDs of the cluster's nodes, its agents first: they stop
// before the server they hang on.
func (c clusterParts) ids() (agents []string, server string) {
	for _, n := range c.Nodes[1:] {
		agents = append(agents, n.ID)
	}
	return agents, c.Server.ID
}

// volumes are the volumes the cluster's nodes keep their state in.
func (c clusterParts) volumes() []string {
	var out []string
	for _, n := range c.Nodes {
		for _, mt := range n.Mounts {
			if mt.Type == sandbox.MountVolume && mt.Source != "" && !slices.Contains(out, mt.Source) {
				out = append(out, mt.Source)
			}
		}
	}
	return out
}

// partsOf are the parts of the cluster named name in specs.
func partsOf(specs []sandbox.Spec, name string) (clusterParts, bool) {
	server, ok := recipes.ClusterServerSpec(specs, name)
	if !ok {
		return clusterParts{}, false
	}
	c := clusterParts{Name: recipes.ClusterNameOf(server), Server: server, Nodes: []sandbox.Spec{server}}
	c.Nodes = append(c.Nodes, recipes.ClusterAgentSpecs(specs, c.Name)...)
	return c, true
}

// activeParts are the parts of the cluster the Kubernetes page shows.
func (m *Model) activeParts() (clusterParts, bool) {
	row, ok := m.activeClusterRow(ggui.Peek(m.Rows))
	if !ok {
		return clusterParts{}, false
	}
	return partsOf(ggui.Peek(m.Specs), recipes.ClusterNameOf(row.Spec))
}

// activeClusterRows keeps of rows the nodes of the cluster the Kubernetes
// page shows: its server and the agents that joined it.
func (m *Model) activeClusterRows(rows []Row) []Row {
	server, ok := m.activeClusterRow(rows)
	if !ok {
		return nil
	}
	name := recipes.ClusterNameOf(server.Spec)
	var out []Row
	for _, r := range rows {
		if recipes.IsKubernetesNode(r.Spec) && recipes.ClusterNameOf(r.Spec) == name {
			out = append(out, r)
		}
	}
	return out
}

// activeClusterRowOf follows the server of the cluster the page shows.
func activeClusterRowOf(m *Model) ggui.Readable[Row] {
	return ggui.Derived(func() Row {
		m.ActiveCluster.Get()
		r, _ := m.activeClusterRow(m.Rows.Get())
		return r
	}).WithEqual(Row.Equal)
}

// nextMinorImage is the newest release in versions of the minor version
// after from's, the one step Kubernetes upgrades by, or "" with none. On
// an old rungvx (recipes.OldRungvxForK3s) it is the newest that one runs.
func nextMinorImage(versions []recipes.K3sVersion, from string, oldRungvx bool) string {
	for _, v := range versions { // newest first
		if recipes.K3sChangeOf(from, v.Image) == recipes.K3sMinor && !(oldRungvx && recipes.K3sNeedsRungvx(v.Image)) {
			return v.Image
		}
	}
	return ""
}

// ClusterUpgrade is the way from a cluster's release to the one new
// clusters are made with: To is that release, and Next the step to take
// now, which is To itself unless minor versions lie between. The zero
// value is a cluster with nothing newer to go to.
type ClusterUpgrade struct{ To, Next string }

// clusterUpgradeOf is the ClusterUpgrade of a cluster on from when new
// clusters are made with to, with versions the releases there are, on a
// rungvx that is old for k3s or not.
func clusterUpgradeOf(from, to string, versions []recipes.K3sVersion, oldRungvx bool) ClusterUpgrade {
	switch recipes.K3sChangeOf(from, to) {
	case recipes.K3sPatch, recipes.K3sMinor:
		return ClusterUpgrade{To: to, Next: to}
	case recipes.K3sSkip:
		if next := nextMinorImage(recipes.MergeK3sVersions(versions, nil, from), from, oldRungvx); next != "" {
			return ClusterUpgrade{To: to, Next: next}
		}
	}
	return ClusterUpgrade{}
}

// UpgradeCluster opens the version dialog of the cluster the page shows
// on the release img, for the user to see what the step does and take it.
func (m *Model) UpgradeCluster(img string) {
	m.OpenClusterVersion()
	m.PickClusterVersion(img)
}

// clusterRunning reports whether any node of the cluster is up.
func (m *Model) clusterRunning(c clusterParts) bool {
	states := ggui.Peek(m.States)
	for _, n := range c.Nodes {
		if states[n.ID].Status.Active() {
			return true
		}
	}
	return false
}

// stopCluster stops the cluster's nodes, its agents before its server,
// and waits for them: for the worker of an async.
func (m *Model) stopCluster(c clusterParts, timeout time.Duration) error {
	agents, server := c.ids()
	var wg sync.WaitGroup
	for _, id := range agents {
		wg.Go(func() { _ = m.sup.Stop(id, timeout) })
	}
	wg.Wait()
	if !m.sup.State(server).Status.Active() {
		return nil
	}
	return m.sup.Stop(server, timeout)
}

// ---- Version ------------------------------------------------------------

// ClusterVersionPlan is what changing the cluster's Kubernetes version
// would do, as the dialog says it before it is done.
type ClusterVersionPlan struct {
	Cluster  string
	From, To string // the images
	Change   recipes.K3sChange
	Running  bool
	Nodes    int
}

// OpenClusterVersion opens the dialog that changes the Kubernetes version
// of the cluster the page shows, on the version it runs.
func (m *Model) OpenClusterVersion() {
	c, ok := m.activeParts()
	if !ok {
		return
	}
	img := recipes.NormalizeK3sImage(c.Server.Image)
	if img == "" {
		img = m.DefaultK3sImage()
	}
	m.ClusterVersionImage.Set(img)
	m.ClusterVersionReset.Set(false)
	m.ClusterVersionOpen.Set(true)
	m.LoadK3sVersions(false)
}

// PickClusterVersion picks the version the dialog would change to. A
// downgrade starts clean unless the user says otherwise: Kubernetes does
// not read the data of a newer version.
func (m *Model) PickClusterVersion(img string) {
	img = recipes.NormalizeK3sImage(img)
	if img == "" || img == ggui.Peek(m.ClusterVersionImage) {
		return
	}
	m.ClusterVersionImage.Set(img)
	if c, ok := m.activeParts(); ok {
		m.ClusterVersionReset.Set(recipes.K3sChangeOf(c.Server.Image, img) == recipes.K3sDowngrade)
	}
}

// clusterVersionPlan is the plan for the version that is picked.
func (m *Model) clusterVersionPlan() ClusterVersionPlan {
	m.Rows.Get()
	m.ActiveCluster.Get()
	to := m.ClusterVersionImage.Get()
	c, ok := m.activeParts()
	if !ok {
		return ClusterVersionPlan{To: to, Change: recipes.K3sUnknown}
	}
	from := recipes.NormalizeK3sImage(c.Server.Image)
	return ClusterVersionPlan{Cluster: c.Name, From: from, To: to, Change: recipes.K3sChangeOf(from, to),
		Running: m.clusterRunning(c), Nodes: len(c.Nodes)}
}

// SubmitClusterVersion changes the cluster to the version that is picked:
// its nodes get the image, and a cluster that runs restarts on it, with
// what is kept in it, or clean when the dialog's switch says so.
func (m *Model) SubmitClusterVersion() {
	c, ok := m.activeParts()
	if !ok {
		m.ClusterVersionOpen.Set(false)
		return
	}
	img := recipes.NormalizeK3sImage(ggui.Peek(m.ClusterVersionImage))
	reset := ggui.Peek(m.ClusterVersionReset)
	m.ClusterVersionOpen.Set(false)
	if img == "" || (img == recipes.NormalizeK3sImage(c.Server.Image) && !reset) {
		return
	}
	m.ChangeClusterVersion(c.Name, img, reset)
}

// ChangeClusterVersion gives the nodes of the cluster named name the k3s
// image img. A cluster that runs is restarted on it; reset starts it with
// its data cleared, which a stopped one is started for too.
func (m *Model) ChangeClusterVersion(name, img string, reset bool) {
	specs := slices.Clone(ggui.Peek(m.Specs))
	c, ok := partsOf(specs, name)
	if !ok {
		return
	}
	for i, s := range specs {
		if recipes.IsKubernetesNode(s) && recipes.ClusterNameOf(s) == c.Name {
			specs[i] = recipes.WithK3sImage(s, img)
		}
	}
	m.saveSpecs(specs)
	if c.Name == recipes.DefaultClusterName {
		// The next cluster is made with what this one was moved to.
		m.SetDefaultK3sImage(img)
	}
	tag := recipes.K3sTagOf(img)
	switch {
	case reset:
		m.resetCluster(c.Server.ID)
	case m.clusterRunning(c):
		if m.Offline {
			m.toastOK(tr("Kubernetes %s", tag), "")
			return
		}
		toast := m.Toasts.Push(ui.Toast(tr("Changing to Kubernetes %s…", tag), tr("The cluster's nodes restart on it.")).Loading())
		timeout := time.Duration(ggui.Peek(m.Settings).StopTimeout) * time.Second
		m.async(func(context.Context) error { return m.stopCluster(c, timeout) }, func(err error) {
			if err != nil {
				m.Toasts.Update(toast, ui.Toast(tr("Could not restart the cluster"), err.Error()).Error())
				return
			}
			m.clearCluster()
			m.podsAnswered = false
			m.StartSandbox(c.Server.ID)
			m.Toasts.Update(toast, ui.Toast(tr("The cluster starts on Kubernetes %s", tag),
				tr("Its image is pulled first when it is not here yet. Its pods come back in a minute or two.")).Success())
		})
	default:
		m.toastOK(tr("Kubernetes %s", tag), tr("The cluster starts on it the next time."))
	}
}

// ---- Reset --------------------------------------------------------------

// AskResetCluster confirms and resets the cluster the page shows to a
// clean state: its nodes stop, their data is deleted, and it starts anew.
func (m *Model) AskResetCluster() {
	c, ok := m.activeParts()
	if !ok {
		return
	}
	m.Confirm(
		tr("Reset cluster %s?", c.Name),
		tr("Stops the cluster and removes all cluster data, workloads, and volumes (k3s), then starts a clean cluster."),
		tr("Reset cluster"),
		func() { m.resetCluster(c.Server.ID) },
	)
}

// resetCluster clears the data of the cluster whose server is serverID
// and starts it clean. Its agents keep who they are, and join again with
// the server's new token.
func (m *Model) resetCluster(serverID string) {
	if m.Offline {
		m.toastOK(tr("Cluster reset"), "")
		return
	}
	server, ok := m.spec(serverID)
	if !ok {
		return
	}
	c, ok := partsOf(ggui.Peek(m.Specs), recipes.ClusterNameOf(server))
	if !ok {
		return
	}
	// What k3s keeps: an agent's identity is its own, and stays.
	var vols []string
	for _, n := range c.Nodes {
		for _, mt := range n.Mounts {
			if mt.Type == sandbox.MountVolume && mt.Target == "/var/lib/rancher" && mt.Source != "" {
				vols = append(vols, mt.Source)
			}
		}
	}
	timeout := time.Duration(ggui.Peek(m.Settings).StopTimeout) * time.Second
	client := m.Client()
	toast := m.Toasts.Push(ui.Toast(tr("Resetting cluster…"), tr("Stopping nodes and clearing cluster state…")).Loading())
	m.async(func(ctx context.Context) error {
		_ = m.stopCluster(c, timeout)
		for _, vol := range vols {
			_ = client.RemoveVolume(ctx, vol)
		}
		return nil
	}, func(err error) {
		if err != nil {
			m.Toasts.Update(toast, ui.Toast(tr("Could not reset cluster"), err.Error()).Error())
			return
		}
		m.clearCluster()
		m.podsAnswered = false
		m.Toasts.Update(toast, ui.Toast(tr("Cluster reset"), tr("Starting a clean Kubernetes cluster…")).Success())
		// The server alone: its agents join once it has its new token.
		m.startSandbox(serverID, false)
		m.rejoinAgents(serverID)
		m.LoadVolumes()
	})
}

// ---- Deletion -----------------------------------------------------------

// AskDeleteCluster confirms and deletes the cluster the page shows: its
// nodes, what they keep, and its kubeconfig.
func (m *Model) AskDeleteCluster() {
	c, ok := m.activeParts()
	if !ok {
		return
	}
	text := trn(len(c.Nodes),
		"Its %d node stops and is deleted, with everything in the cluster: its workloads, its volumes and its kubeconfig. Images stay.",
		"Its %d nodes stop and are deleted, with everything in the cluster: its workloads, its volumes and its kubeconfig. Images stay.")
	m.Confirm(tr("Delete cluster %s?", c.Name), text, tr("Delete cluster"), func() { m.DeleteCluster(c.Name) })
}

// DeleteCluster deletes the cluster named name: its nodes stop and their
// sandboxes go, with their volumes, so that a cluster made under the name
// again starts clean, and with the kubeconfig k3s wrote for it. The
// Kubernetes page then shows another cluster, when there is one.
func (m *Model) DeleteCluster(name string) {
	c, ok := partsOf(ggui.Peek(m.Specs), name)
	if !ok {
		return
	}
	var gone []string
	for _, n := range c.Nodes {
		gone = append(gone, n.ID)
	}
	vols := c.volumes()
	timeout := time.Duration(ggui.Peek(m.Settings).StopTimeout) * time.Second
	client := m.Client()
	offline := m.Offline
	toast := m.Toasts.Push(ui.Toast(tr("Deleting cluster %s…", c.Name), tr("Stopping its nodes…")).Loading())
	var kept []string // the volumes that could not be deleted
	m.async(func(ctx context.Context) error {
		if offline {
			return nil
		}
		err := m.stopCluster(c, timeout)
		if err != nil {
			return err
		}
		for _, vol := range vols {
			if client.RemoveVolume(ctx, vol) != nil {
				kept = append(kept, vol)
			}
		}
		// The kubeconfig is of a cluster that is no more: kubectl would
		// find nothing behind it.
		if file := recipes.ClusterKubeconfig(c.Name); file != "" {
			if rmErr := os.Remove(file); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			if c.Name != recipes.DefaultClusterName {
				_ = os.Remove(recipes.ClusterKubeconfigDir(c.Name)) // when nothing else is in it
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			m.Toasts.Update(toast, ui.Toast(tr("Could not delete cluster %s", c.Name), err.Error()).Error())
			return
		}
		for _, g := range gone {
			m.sup.Forget(g)
			m.setResume(g, false)
		}
		specs := slices.DeleteFunc(slices.Clone(ggui.Peek(m.Specs)), func(s sandbox.Spec) bool { return slices.Contains(gone, s.ID) })
		if slices.Contains(gone, ggui.Peek(m.Selected)) {
			m.Select("")
		}
		m.saveSpecs(specs)
		// The page shows a cluster that is left, the first one.
		next := ""
		if left := recipes.Clusters(specs); len(left) > 0 {
			next = left[0]
		}
		m.ActiveCluster.Set(next)
		m.clearCluster()
		m.podsAnswered = false
		m.CheckKubeconfig()
		m.LoadPods()
		m.LoadVolumes()
		text := tr("Its nodes, its volumes and its kubeconfig are gone.")
		if len(kept) > 0 {
			text = tr("Its nodes are gone. These volumes could not be deleted, and are under Volumes: %s", strings.Join(kept, ", "))
		}
		m.Toasts.Update(toast, ui.Toast(tr("Deleted cluster %s", c.Name), text).Success())
	})
}

// ---- New cluster --------------------------------------------------------

// suggestClusterName is a name for a new cluster that none in specs has:
// the default cluster's when there is none, and dev, dev-2 and so on
// beside it.
func suggestClusterName(specs []sandbox.Spec) string {
	have := recipes.Clusters(specs)
	if !slices.Contains(have, recipes.DefaultClusterName) {
		return recipes.DefaultClusterName
	}
	for n := 1; ; n++ {
		name := "dev"
		if n > 1 {
			name = "dev-" + itoa(n)
		}
		if !slices.Contains(have, name) {
			return name
		}
	}
}
