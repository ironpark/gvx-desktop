package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// A cluster that is well has no problems; what is wrong is told worst
// first, each kind once with the pods it is about.
func TestClusterProblems(t *testing.T) {
	now := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	node := func(name, cpu string) kubeapi.Node {
		var n kubeapi.Node
		n.Metadata.Name = name
		n.Status.Allocatable = map[string]string{"cpu": cpu}
		return n
	}
	old := func(p kubeapi.Pod) kubeapi.Pod { p.Metadata.Created = now.Add(-10 * time.Minute); return p }
	dns := func(phase string) kubeapi.Pod {
		p := old(testPod("kube-system", "coredns-ccb96694c-z9c6g", phase))
		p.Metadata.Labels = map[string]string{"k8s-app": "kube-dns"}
		if phase == "Running" {
			p.Status.Conditions = []kubeapi.Condition{{Type: "Ready", Status: "True"}}
		}
		return p
	}
	pending := func(p kubeapi.Pod, why string) kubeapi.Pod {
		p.Status.Conditions = []kubeapi.Condition{{Type: "PodScheduled", Status: "False", Reason: "Unschedulable", Message: why}}
		return p
	}
	waiting := func(ns, name, reason, msg string) kubeapi.Pod {
		p := old(testPod(ns, name, "Pending"))
		p.Spec.Node = "k3s"
		p.Status.Containers = []kubeapi.ContainerStatus{{Name: "c", State: kubeapi.ContainerState{Waiting: &kubeapi.Waiting{Reason: reason, Message: msg}}}}
		return p
	}
	kinds := func(list []ClusterProblem) []string {
		var out []string
		for _, p := range list {
			out = append(out, p.Kind)
		}
		return out
	}

	well := []kubeapi.Pod{dns("Running"), old(testPod("default", "web-1", "Running")), old(testPod("default", "job-1", "Succeeded"))}
	if got := clusterProblems([]kubeapi.Node{node("k3s", "30")}, well, now); len(got) != 0 {
		t.Fatalf("a cluster that is well: %+v", got)
	}
	// Nothing is said of a cluster that has not listed its nodes.
	if got := clusterProblems(nil, well, now); len(got) != 0 {
		t.Fatalf("no nodes listed: %+v", got)
	}

	// Nodes with no CPU keep coredns from every one of them: the nodes,
	// the DNS and the pods no node takes are told, in that order.
	why := "0/2 nodes are available: 2 Insufficient cpu."
	stuck := []kubeapi.Pod{
		pending(dns("Pending"), why),
		pending(old(testPod("default", "api-1", "Pending")), why),
		old(testPod("default", "web-1", "Running")),
	}
	got := clusterProblems([]kubeapi.Node{node("k3s", "0"), node("k3s-agent-1", "0")}, stuck, now)
	if want := []string{problemNoCPU, problemDNS, problemUnschedulable}; !slices.Equal(kinds(got), want) {
		t.Fatalf("no CPU: %v, want %v", kinds(got), want)
	}
	if got[1].Why != why || !slices.Equal(got[1].Pods, []string{"kube-system/coredns-ccb96694c-z9c6g"}) {
		t.Errorf("the DNS: %+v", got[1])
	}
	if !slices.Equal(got[2].Pods, []string{"default/api-1", "kube-system/coredns-ccb96694c-z9c6g"}) || got[2].Why != why {
		t.Errorf("the pods no node takes: %+v", got[2])
	}
	// One node that counts its CPUs is enough for the cluster to schedule.
	if got := clusterProblems([]kubeapi.Node{node("k3s", "0"), node("k3s-agent-1", "8")}, well, now); len(got) != 0 {
		t.Errorf("one node with CPU: %+v", got)
	}

	// The DNS has two minutes to come up, and is not missed where there
	// is none to run.
	young := dns("Pending")
	young.Metadata.Created = now.Add(-30 * time.Second)
	if got := clusterProblems([]kubeapi.Node{node("k3s", "30")}, []kubeapi.Pod{young}, now); len(got) != 0 {
		t.Errorf("a DNS that is starting: %+v", got)
	}
	if got := clusterProblems([]kubeapi.Node{node("k3s", "30")}, []kubeapi.Pod{old(testPod("default", "web-1", "Running"))}, now); len(got) != 0 {
		t.Errorf("a cluster without coredns: %+v", got)
	}

	// Images that are not pulled and pods that keep failing, apart; a pod
	// being deleted is no problem of the cluster's.
	gone := waiting("default", "old-1", "CrashLoopBackOff", "")
	deleted := now
	gone.Metadata.Deleted = &deleted
	failing := []kubeapi.Pod{
		dns("Running"),
		waiting("default", "app-1", "ImagePullBackOff", `Back-off pulling image "app:dev"`),
		waiting("default", "app-2", "ErrImagePull", "not found"),
		waiting("shop", "api-1", "CrashLoopBackOff", "back-off 5m0s restarting failed container"),
		gone,
	}
	got = clusterProblems([]kubeapi.Node{node("k3s", "30")}, failing, now)
	if want := []string{problemImage, problemFailing}; !slices.Equal(kinds(got), want) {
		t.Fatalf("failing pods: %v, want %v", kinds(got), want)
	}
	if !slices.Equal(got[0].Pods, []string{"default/app-1", "default/app-2"}) || got[0].Why != `c: Back-off pulling image "app:dev"` {
		t.Errorf("images: %+v", got[0])
	}
	if !slices.Equal(got[1].Pods, []string{"shop/api-1"}) {
		t.Errorf("failing: %+v", got[1])
	}

	SetLanguage(LangEnglish)
	if title, _ := problemText(got[0]); title != "2 pods cannot pull their image" {
		t.Errorf("title %q", title)
	}
	if title, _ := problemText(got[1]); title != "1 pod keeps failing" {
		t.Errorf("title %q", title)
	}
}

// An ingress opens on the port of this computer that leads to the node's
// 80, or with TLS for its host to its 443.
func TestIngressURL(t *testing.T) {
	ing := func(host, path string, tls ...string) kubeapi.Ingress {
		var i kubeapi.Ingress
		rule := kubeapi.IngressRule{Host: host}
		if path != "" {
			rule.HTTP = &struct {
				Paths []kubeapi.IngressPath `json:"paths,omitempty"`
			}{Paths: []kubeapi.IngressPath{{Path: path}}}
		}
		i.Spec.Rules = []kubeapi.IngressRule{rule}
		if len(tls) > 0 {
			i.Spec.TLS = append(i.Spec.TLS, struct {
				Hosts      []string `json:"hosts,omitempty"`
				SecretName string   `json:"secretName,omitempty"`
			}{Hosts: tls})
		}
		return i
	}
	bare := recipes.KubernetesNode()
	on := recipes.WithTraefik(recipes.WithServiceLB(bare, true), true)
	moved := recipes.WithWebPorts(on, 80, 443)
	for _, c := range []struct {
		name string
		ing  kubeapi.Ingress
		spec sandbox.Spec
		want string
	}{
		{"a host", ing("web.localhost", "/"), on, "http://web.localhost:8080"},
		{"a path", ing("web.localhost", "/api/"), on, "http://web.localhost:8080/api"},
		{"any host", ing("", "/"), on, "http://localhost:8080"},
		{"TLS for the host", ing("web.localhost", "/", "web.localhost"), on, "https://web.localhost:8443"},
		{"TLS for another host", ing("web.localhost", "/", "other.localhost"), on, "http://web.localhost:8080"},
		{"the usual ports", ing("web.localhost", "/app"), moved, "http://web.localhost/app"},
		{"a wildcard", ing("*.example.com", "/"), on, ""},
		{"no port published", ing("web.localhost", "/"), bare, ""},
	} {
		if got := ingressURL(c.ing, c.spec); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The Cluster view says what is wrong while anything is, with the way to
// it, and nothing of a cluster that is well.
func TestTheClusterViewSaysWhatIsWrong(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text {
				return true
			}
		}
		return false
	}
	node := func(cpu string) kubeapi.Node {
		var n kubeapi.Node
		n.Metadata.Name = "k3s"
		n.Status.Allocatable = map[string]string{"cpu": cpu}
		return n
	}
	why := "0/1 nodes are available: 1 Insufficient cpu."
	stuck := testPod("default", "api-1", "Pending")
	stuck.Status.Conditions = []kubeapi.Condition{{Type: "PodScheduled", Status: "False", Reason: "Unschedulable", Message: why}}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.KubeNodes, []kubeapi.Node{node("0")}) })
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.Pods, Listing[kubeapi.Pod]{Loaded: true, Items: []kubeapi.Pod{stuck, testPod("default", "web-1", "Running")}})
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageKubernetes) })
	p.Frame()
	if !shows("Needs attention") || !shows("The nodes report no CPU") || !shows("1 pod is not scheduled") || !shows(why) {
		t.Fatalf("the Cluster view of nodes with no CPU:\n%s", p.Semantics())
	}
	// The nodes take their CPUs as they start: the way is a restart, asked first.
	p.Tap("Restart cluster")
	p.Frame()
	if got := snapshot(m.ConfirmTitle); got != "Restart the cluster?" || !snapshot(m.ConfirmSafe) || !snapshot(m.ConfirmOpen) {
		t.Errorf("confirm title %q, safe %v", got, snapshot(m.ConfirmSafe))
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	p.Frame()
	// The pod no node takes opens in the Pods view.
	p.Tap("Open pod")
	p.Frame()
	if snapshot(m.Page) != PagePods || !snapshot(m.PodSheet) || snapshot(m.Pod).Name() != "api-1" {
		t.Errorf("Open pod: page %s, sheet %v, pod %s", snapshot(m.Page), snapshot(m.PodSheet), snapshot(m.Pod).Name())
	}

	ggui.RunAction(func(u ggui.UI) { u.Set(m.KubeNodes, []kubeapi.Node{node("8")}) })
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.Pods, Listing[kubeapi.Pod]{Loaded: true, Items: []kubeapi.Pod{testPod("default", "web-1", "Running")}})
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageKubernetes) })
	p.Frame()
	if shows("Needs attention") {
		t.Errorf("a cluster that is well:\n%s", p.Semantics())
	}
}

// A cluster whose load balancer and Traefik run without the node's ports
// 80 and 443 published says so, and one step publishes them on a free pair
// and offers the restart that takes.
func TestReachWeb(t *testing.T) {
	m, p, k3s := kubeModel(t, true)
	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text {
				return true
			}
		}
		return false
	}
	// As a cluster made before the ports were the recipe's: both run,
	// neither port is published.
	bare := k3s.Clone()
	bare.Command = strings.Replace(bare.Command, "--disable=traefik,servicelb ", "", 1)
	if !recipes.TraefikOf(bare) || !recipes.ServiceLBOf(bare) {
		t.Fatalf("command %q", bare.Command)
	}
	up := func() {
		ggui.RunAction(func(u ggui.UI) { u.Set(m.States, map[string]sandbox.State{k3s.ID: {Status: sandbox.Running}}) })
	}
	ggui.RunAction(func(u ggui.UI) { m.saveSpecs(u, []sandbox.Spec{bare}) })
	up()
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageKubernetes) })
	p.Frame()
	if !shows("Traefik and the load balancer run, but the node's ports 80 and 443 are not published") {
		t.Fatalf("the cluster's HTTP fact:\n%s", p.Semantics())
	}
	p.Tap("Publish ports")
	p.Frame()
	spec, _ := m.spec(k3s.ID)
	if h, s := recipes.WebPorts(spec); h != recipes.ServiceLBHTTPPort || s != recipes.ServiceLBHTTPSPort {
		t.Errorf("published %d and %d", h, s)
	}
	if got := snapshot(m.ConfirmTitle); got != "Restart the cluster?" || !snapshot(m.ConfirmOpen) {
		t.Errorf("a running cluster should be offered a restart, got %q", got)
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	p.Frame()
	if !shows("127.0.0.1:8080 · :8443") || shows("Publish ports") {
		t.Errorf("the cluster's HTTP fact once published:\n%s", p.Semantics())
	}

	// With both off, the one step turns them on with the ports.
	ggui.RunAction(func(u ggui.UI) { m.saveSpecs(u, []sandbox.Spec{k3s}) })
	up()
	p.Frame()
	if !shows("the load balancer and Traefik are off") {
		t.Fatalf("the cluster's HTTP fact with both off:\n%s", p.Semantics())
	}
	p.Tap("Turn on")
	p.Frame()
	spec, _ = m.spec(k3s.ID)
	if h, _ := recipes.WebPorts(spec); !recipes.TraefikOf(spec) || !recipes.ServiceLBOf(spec) || h == 0 {
		t.Errorf("Turn on: command %q, ports %v", spec.Command, spec.Ports)
	}
}
