package ui

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
)

// What is wrong in the cluster that its user would otherwise find by a
// pod that does not start: each kind is told once, with the pods it is
// about.
const (
	problemNoCPU         = "no-cpu"        // the nodes say they have no CPU for pods
	problemDNS           = "dns"           // the cluster's DNS does not run
	problemUnschedulable = "unschedulable" // pods no node takes
	problemImage         = "image"         // pods whose image is not pulled
	problemFailing       = "failing"       // pods that keep failing
)

// ClusterProblem is one thing wrong in the cluster: its kind, the pods it
// is about, most telling first, and what the first of them says of it.
type ClusterProblem struct {
	Kind string
	Pods []string // their keys
	Why  string
}

// Equal compares two problems.
func (p ClusterProblem) Equal(o ClusterProblem) bool {
	return p.Kind == o.Kind && p.Why == o.Why && slices.Equal(p.Pods, o.Pods)
}

// dnsGrace is how long the cluster's DNS has to come up before it is
// missed: a cluster that starts pulls its image first.
const dnsGrace = 2 * time.Minute

// imageWaits are the states of a pod whose image is not pulled.
var imageWaits = []string{"ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull", "Init:ImagePullBackOff", "Init:ErrImagePull"}

// unschedulable reports whether no node takes the pod.
func unschedulable(p kubeapi.Pod) bool {
	if p.Spec.Node != "" {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == "PodScheduled" && c.Status == "False" && c.Reason == "Unschedulable" {
			return true
		}
	}
	return false
}

// clusterProblems reads what is wrong from the cluster's nodes and pods as
// they are at now, the worst first: nodes with no CPU, which keep every
// pod that asks for some from them; the DNS, without which no pod finds a
// service by its name; then the pods no node takes, those whose image is
// not pulled, and those that keep failing.
func clusterProblems(nodes []kubeapi.Node, pods []kubeapi.Pod, now time.Time) []ClusterProblem {
	var out []ClusterProblem
	if len(nodes) > 0 && !slices.ContainsFunc(nodes, func(n kubeapi.Node) bool { return !n.NoCPU() }) {
		out = append(out, ClusterProblem{Kind: problemNoCPU})
	}

	// The DNS is missed when it has pods and none is ready, once they
	// had the time to start.
	var dns []kubeapi.Pod
	for _, p := range pods {
		if p.Namespace() == "kube-system" && p.Metadata.Labels["k8s-app"] == "kube-dns" && p.Metadata.Deleted == nil {
			dns = append(dns, p)
		}
	}
	if len(dns) > 0 && !slices.ContainsFunc(dns, kubeapi.Pod.Ready) &&
		!slices.ContainsFunc(dns, func(p kubeapi.Pod) bool { return now.Sub(p.Metadata.Created) < dnsGrace }) {
		pr := ClusterProblem{Kind: problemDNS, Why: dns[0].Message()}
		for _, p := range dns {
			pr.Pods = append(pr.Pods, p.Key())
		}
		out = append(out, pr)
	}

	by := map[string]*ClusterProblem{}
	add := func(kind string, p kubeapi.Pod) {
		pr := by[kind]
		if pr == nil {
			pr = &ClusterProblem{Kind: kind, Why: p.Message()}
			by[kind] = pr
		}
		pr.Pods = append(pr.Pods, p.Key())
	}
	for _, p := range sortPods(pods) {
		if p.Metadata.Deleted != nil {
			continue
		}
		s := p.Summarize()
		switch {
		case unschedulable(p):
			add(problemUnschedulable, p)
		case slices.Contains(imageWaits, s.Status):
			add(problemImage, p)
		case s.Health() == kubeapi.Failing:
			add(problemFailing, p)
		}
	}
	for _, kind := range []string{problemUnschedulable, problemImage, problemFailing} {
		if pr := by[kind]; pr != nil {
			out = append(out, *pr)
		}
	}
	return out
}

// problemText is a problem in words: what is wrong, and what follows from
// it or is to be done.
func problemText(p ClusterProblem) (title, text string) {
	n := len(p.Pods)
	switch p.Kind {
	case problemNoCPU:
		return tr("The nodes report no CPU"),
			tr("A pod that asks for CPU, as coredns and metrics-server do, finds no node to run on. Restart the cluster: its nodes count their CPUs again as they start.")
	case problemDNS:
		return tr("The cluster's DNS is not running"),
			tr("Pods cannot find a service by its name until coredns runs.")
	case problemUnschedulable:
		return trn(n, "%d pod is not scheduled", "%d pods are not scheduled"),
			tr("No node takes them: what they ask for is more than the nodes have, or their rules leave no node.")
	case problemImage:
		return trn(n, "%d pod cannot pull its image", "%d pods cannot pull their image"),
			tr("An image built on this computer is not in the cluster until it is loaded into it, with Load into cluster on the Images page, or pushed to the local registry as %s/name:tag.", recipes.RegistryLocal())
	}
	return trn(n, "%d pod keeps failing", "%d pods keep failing"),
		tr("Its logs, and the ones of the run before, say why.")
}

// problemsEqual compares what is wrong for signals.
func problemsEqual(a, b []ClusterProblem) bool { return slices.EqualFunc(a, b, ClusterProblem.Equal) }

// RestartCluster stops the cluster's nodes, the agents and then the
// server, and starts it whole again: what a node takes as it starts, it
// takes then.
func (m *Model) RestartCluster(u ggui.UI) {
	server, ok := compute2(func(r ggui.Read) (Row, bool) { return m.activeClusterRow(r, u.Peek(m.Rows)) })
	if !ok {
		return
	}
	ids := agentsOfServer(u.Peek(m.Specs), server.Spec)
	timeout := time.Duration(u.Peek(m.Settings).StopTimeout) * time.Second
	m.async(func(context.Context) error {
		var wg sync.WaitGroup
		for _, id := range ids {
			wg.Go(func() { _ = m.sup.Stop(id, timeout) })
		}
		wg.Wait()
		return m.sup.Stop(server.Spec.ID, timeout)
	}, func(u ggui.UI, _ error) { m.StartSandbox(u, server.Spec.ID) })
}

// AskRestartCluster restarts the cluster once the user says so: its pods
// stop with their nodes and come back as the cluster does.
func (m *Model) AskRestartCluster(u ggui.UI) {
	m.Offer(u, tr("Restart the cluster?"),
		tr("Its nodes stop and start again, and its pods with them. What is kept in the cluster stays."),
		tr("Restart"), m.RestartCluster)
}

// ShowProblemPods opens the Pods view on the pods a problem is about: the
// one, or with several the view filtered to their state.
func (m *Model) ShowProblemPods(u ggui.UI, p ClusterProblem) {
	if len(p.Pods) == 0 {
		return
	}
	if len(p.Pods) == 1 {
		m.OpenPod(u, p.Pods[0])
		return
	}
	u.Set(m.SystemPods, true)
	m.showPods(u, WorkloadRef{}, "")
	// What the pods have in common in the view's own words: its Status
	// column, which the filter reads.
	for _, pod := range u.Peek(m.Pods).Items {
		if pod.Key() == p.Pods[0] {
			u.Set(m.PodQuery, pod.Summarize().Status)
			break
		}
	}
}
