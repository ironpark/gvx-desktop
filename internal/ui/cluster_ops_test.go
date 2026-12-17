package ui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// twoClusters gives the model a second cluster beside the one it has, and
// two agents of the first: what is done to one cluster leaves the other.
func twoClusters(t *testing.T, m *Model, k3s sandbox.Spec) (dev, a1, a2 sandbox.Spec) {
	t.Helper()
	specs := slices.Clone(snapshot(m.Specs))
	dev = recipes.NewClusterServer(recipes.ClusterConfig{Name: "dev"}, specs)
	a1 = recipes.KubernetesAgentNode(k3s, 1, "token")
	a2 = recipes.KubernetesAgentNode(k3s, 2, "token")
	ggui.RunAction(func(u ggui.UI) { m.saveSpecs(u, append(specs, dev, a1, a2)) })
	// Saving reads the states anew: the first cluster runs, as before.
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.States, map[string]sandbox.State{k3s.ID: {Status: sandbox.Running}, a1.ID: {Status: sandbox.Running}})
	})
	return dev, a1, a2
}

func imageOf(m *Model, id string) string {
	s, _ := m.spec(id)
	return s.Image
}

// A cluster's version is changed for its own nodes, and the dialog says
// what the step is before it is taken.
func TestChangeClusterVersion(t *testing.T) {
	m, p, k3s := kubeModel(t, true)
	dev, a1, a2 := twoClusters(t, m, k3s)
	frames(p)
	// Releases by where they stand to the one the cluster is made with:
	// the next minor version, one further on, and an older one. Nothing
	// pulls them.
	_, minor, _, _, ok := recipes.ParseK3sVersion(recipes.K3sTagOf(recipes.K3sImage))
	if !ok {
		t.Fatalf("the default %s is not a release", recipes.K3sImage)
	}
	next := fmt.Sprintf("rancher/k3s:v1.%d.1-k3s1", minor+1)
	far := fmt.Sprintf("rancher/k3s:v1.%d.2-k3s1", minor+3)
	const old = "rancher/k3s:v1.31.4-k3s1"

	ggui.RunAction(func(u ggui.UI) { m.OpenClusterVersion(u) })
	if !snapshot(m.ClusterVersionOpen) || snapshot(m.ClusterVersionImage) != recipes.K3sImage {
		t.Fatalf("the dialog opens on %q, open %v", snapshot(m.ClusterVersionImage), snapshot(m.ClusterVersionOpen))
	}
	if plan := compute(func(r ggui.Read) ClusterVersionPlan { return m.clusterVersionPlan(r) }); plan.Change != recipes.K3sSame || plan.Cluster != "k3s" || plan.Nodes != 3 || !plan.Running {
		t.Errorf("the plan at first: %+v", plan)
	}
	ggui.RunAction(func(u ggui.UI) { m.PickClusterVersion(u, far) })
	if plan := compute(func(r ggui.Read) ClusterVersionPlan { return m.clusterVersionPlan(r) }); plan.Change != recipes.K3sSkip || snapshot(m.ClusterVersionReset) {
		t.Errorf("a version two steps on: %+v, clean %v", plan, snapshot(m.ClusterVersionReset))
	}
	ggui.RunAction(func(u ggui.UI) { m.PickClusterVersion(u, old) })
	if plan := compute(func(r ggui.Read) ClusterVersionPlan { return m.clusterVersionPlan(r) }); plan.Change != recipes.K3sDowngrade || !snapshot(m.ClusterVersionReset) {
		t.Errorf("an older version starts clean: %+v, clean %v", plan, snapshot(m.ClusterVersionReset))
	}
	ggui.RunAction(func(u ggui.UI) { m.PickClusterVersion(u, next) })
	if plan := compute(func(r ggui.Read) ClusterVersionPlan { return m.clusterVersionPlan(r) }); plan.Change != recipes.K3sMinor || snapshot(m.ClusterVersionReset) {
		t.Errorf("the next version: %+v, clean %v", plan, snapshot(m.ClusterVersionReset))
	}
	ggui.RunAction(func(u ggui.UI) { m.SubmitClusterVersion(u) })
	if snapshot(m.ClusterVersionOpen) {
		t.Error("the dialog stays open")
	}
	for _, id := range []string{k3s.ID, a1.ID, a2.ID} {
		if got := imageOf(m, id); got != next {
			t.Errorf("node %s is on %q", id, got)
		}
	}
	if got := imageOf(m, dev.ID); got != recipes.K3sImage {
		t.Errorf("the other cluster moved to %q", got)
	}
	if got := compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }); got != next {
		t.Errorf("new clusters are made with %q", got)
	}

	// The other cluster, shown: its version alone.
	ggui.RunAction(func(u ggui.UI) { m.SelectCluster(u, "dev") })
	ggui.RunAction(func(u ggui.UI) { m.ChangeClusterVersion(u, "dev", far, false) })
	if imageOf(m, dev.ID) != far || imageOf(m, k3s.ID) != next || compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }) != next {
		t.Errorf("dev %q, k3s %q, default %q", imageOf(m, dev.ID), imageOf(m, k3s.ID), compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }))
	}
	if got := nextMinorImage([]recipes.K3sVersion{{Image: far}, {Image: next}, {Image: old}}, recipes.K3sImage, false); got != next {
		t.Errorf("the one step up is %q", got)
	}
}

// A cluster is deleted with its nodes, and the page shows one that is left.
func TestDeleteCluster(t *testing.T) {
	m, p, k3s := kubeModel(t, true)
	dev, a1, a2 := twoClusters(t, m, k3s)
	ggui.RunAction(func(u ggui.UI) { m.SelectCluster(u, "dev") })
	frames(p)

	// The first cluster's agents are not the second one's.
	if got := agentsOfServer(snapshot(m.Specs), dev); len(got) != 0 {
		t.Errorf("dev's agents: %v", got)
	}
	if got := agentsOfServer(snapshot(m.Specs), k3s); !slices.Equal(got, []string{a1.ID, a2.ID}) {
		t.Errorf("k3s's agents: %v", got)
	}

	ggui.RunAction(func(u ggui.UI) { m.DeleteCluster(u, "dev") })
	settle(t, p, func() bool { _, ok := m.spec(dev.ID); return !ok }, "the cluster to go")
	if got := recipes.Clusters(snapshot(m.Specs)); !slices.Equal(got, []string{"k3s"}) {
		t.Errorf("the clusters left: %v", got)
	}
	if snapshot(m.ActiveCluster) != "k3s" {
		t.Errorf("the page shows %q", snapshot(m.ActiveCluster))
	}
	for _, id := range []string{k3s.ID, a1.ID, a2.ID} {
		if _, ok := m.spec(id); !ok {
			t.Errorf("node %s of the other cluster went with it", id)
		}
	}

	// The last one, with its agents: nothing is left, and a new cluster
	// takes the first one's name.
	ggui.RunAction(func(u ggui.UI) { m.DeleteCluster(u, "k3s") })
	settle(t, p, func() bool { return len(recipes.Clusters(snapshot(m.Specs))) == 0 }, "the last cluster to go")
	for _, s := range snapshot(m.Specs) {
		if recipes.IsKubernetesNode(s) {
			t.Errorf("node %s is left", s.Name)
		}
	}
	if got := suggestClusterName(snapshot(m.Specs)); got != "k3s" {
		t.Errorf("a new cluster is named %q", got)
	}
}

func TestSuggestClusterName(t *testing.T) {
	k3s := recipes.KubernetesNode()
	specs := []sandbox.Spec{k3s}
	if got := suggestClusterName(specs); got != "dev" {
		t.Errorf("beside the first: %q", got)
	}
	specs = append(specs, recipes.NewClusterServer(recipes.ClusterConfig{Name: "dev"}, specs))
	if got := suggestClusterName(specs); got != "dev-2" {
		t.Errorf("beside dev: %q", got)
	}
}

// The new-cluster dialog opens with a name and a version: Create is a tap
// away.
func TestNewClusterOpensFilledIn(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageKubernetes) })
	ggui.RunAction(func(u ggui.UI) { m.OpenNewCluster(u) })
	frames(p)
	if snapshot(m.NewClusterName) != "dev" || snapshot(m.NewClusterImage) != recipes.K3sImage {
		t.Fatalf("the dialog opens on %q, %q", snapshot(m.NewClusterName), snapshot(m.NewClusterImage))
	}
	ggui.RunAction(func(u ggui.UI) { m.SubmitNewCluster(u) })
	frames(p)
	if got := recipes.Clusters(snapshot(m.Specs)); !slices.Equal(got, []string{"k3s", "dev"}) {
		t.Errorf("the clusters: %v", got)
	}
	if snapshot(m.ActiveCluster) != "dev" || snapshot(m.NewClusterOpen) {
		t.Errorf("the page shows %q, the dialog open %v", snapshot(m.ActiveCluster), snapshot(m.NewClusterOpen))
	}
}
