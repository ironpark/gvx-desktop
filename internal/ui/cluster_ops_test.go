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
	specs := slices.Clone(ggui.Peek(m.Specs))
	dev = recipes.NewClusterServer(recipes.ClusterConfig{Name: "dev"}, specs)
	a1 = recipes.KubernetesAgentNode(k3s, 1, "token")
	a2 = recipes.KubernetesAgentNode(k3s, 2, "token")
	m.saveSpecs(append(specs, dev, a1, a2))
	// Saving reads the states anew: the first cluster runs, as before.
	m.States.Set(map[string]sandbox.State{k3s.ID: {Status: sandbox.Running}, a1.ID: {Status: sandbox.Running}})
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

	m.OpenClusterVersion()
	if !m.ClusterVersionOpen.Get() || m.ClusterVersionImage.Get() != recipes.K3sImage {
		t.Fatalf("the dialog opens on %q, open %v", m.ClusterVersionImage.Get(), m.ClusterVersionOpen.Get())
	}
	if plan := m.clusterVersionPlan(); plan.Change != recipes.K3sSame || plan.Cluster != "k3s" || plan.Nodes != 3 || !plan.Running {
		t.Errorf("the plan at first: %+v", plan)
	}
	m.PickClusterVersion(far)
	if plan := m.clusterVersionPlan(); plan.Change != recipes.K3sSkip || m.ClusterVersionReset.Get() {
		t.Errorf("a version two steps on: %+v, clean %v", plan, m.ClusterVersionReset.Get())
	}
	m.PickClusterVersion(old)
	if plan := m.clusterVersionPlan(); plan.Change != recipes.K3sDowngrade || !m.ClusterVersionReset.Get() {
		t.Errorf("an older version starts clean: %+v, clean %v", plan, m.ClusterVersionReset.Get())
	}
	m.PickClusterVersion(next)
	if plan := m.clusterVersionPlan(); plan.Change != recipes.K3sMinor || m.ClusterVersionReset.Get() {
		t.Errorf("the next version: %+v, clean %v", plan, m.ClusterVersionReset.Get())
	}
	m.SubmitClusterVersion()
	if m.ClusterVersionOpen.Get() {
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
	if got := m.DefaultK3sImage(); got != next {
		t.Errorf("new clusters are made with %q", got)
	}

	// The other cluster, shown: its version alone.
	m.SelectCluster("dev")
	m.ChangeClusterVersion("dev", far, false)
	if imageOf(m, dev.ID) != far || imageOf(m, k3s.ID) != next || m.DefaultK3sImage() != next {
		t.Errorf("dev %q, k3s %q, default %q", imageOf(m, dev.ID), imageOf(m, k3s.ID), m.DefaultK3sImage())
	}
	if got := nextMinorImage([]recipes.K3sVersion{{Image: far}, {Image: next}, {Image: old}}, recipes.K3sImage, false); got != next {
		t.Errorf("the one step up is %q", got)
	}
}

// A cluster is deleted with its nodes, and the page shows one that is left.
func TestDeleteCluster(t *testing.T) {
	m, p, k3s := kubeModel(t, true)
	dev, a1, a2 := twoClusters(t, m, k3s)
	m.SelectCluster("dev")
	frames(p)

	// The first cluster's agents are not the second one's.
	if got := agentsOfServer(ggui.Peek(m.Specs), dev); len(got) != 0 {
		t.Errorf("dev's agents: %v", got)
	}
	if got := agentsOfServer(ggui.Peek(m.Specs), k3s); !slices.Equal(got, []string{a1.ID, a2.ID}) {
		t.Errorf("k3s's agents: %v", got)
	}

	m.DeleteCluster("dev")
	settle(t, p, func() bool { _, ok := m.spec(dev.ID); return !ok }, "the cluster to go")
	if got := recipes.Clusters(ggui.Peek(m.Specs)); !slices.Equal(got, []string{"k3s"}) {
		t.Errorf("the clusters left: %v", got)
	}
	if m.ActiveCluster.Get() != "k3s" {
		t.Errorf("the page shows %q", m.ActiveCluster.Get())
	}
	for _, id := range []string{k3s.ID, a1.ID, a2.ID} {
		if _, ok := m.spec(id); !ok {
			t.Errorf("node %s of the other cluster went with it", id)
		}
	}

	// The last one, with its agents: nothing is left, and a new cluster
	// takes the first one's name.
	m.DeleteCluster("k3s")
	settle(t, p, func() bool { return len(recipes.Clusters(ggui.Peek(m.Specs))) == 0 }, "the last cluster to go")
	for _, s := range ggui.Peek(m.Specs) {
		if recipes.IsKubernetesNode(s) {
			t.Errorf("node %s is left", s.Name)
		}
	}
	if got := suggestClusterName(ggui.Peek(m.Specs)); got != "k3s" {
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
	m.Go(PageKubernetes)
	m.OpenNewCluster()
	frames(p)
	if m.NewClusterName.Get() != "dev" || m.NewClusterImage.Get() != recipes.K3sImage {
		t.Fatalf("the dialog opens on %q, %q", m.NewClusterName.Get(), m.NewClusterImage.Get())
	}
	m.SubmitNewCluster()
	frames(p)
	if got := recipes.Clusters(ggui.Peek(m.Specs)); !slices.Equal(got, []string{"k3s", "dev"}) {
		t.Errorf("the clusters: %v", got)
	}
	if m.ActiveCluster.Get() != "dev" || m.NewClusterOpen.Get() {
		t.Errorf("the page shows %q, the dialog open %v", m.ActiveCluster.Get(), m.NewClusterOpen.Get())
	}
}
