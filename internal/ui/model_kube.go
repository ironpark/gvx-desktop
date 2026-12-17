package ui

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// The cluster's views, a page each: its pods, the workloads that keep
// them, and the services that lead to them.
const (
	KubePods = iota
	KubeWorkloads
	KubeServices
	KubeIngresses
	KubeResources
	KubeHelm
)

// WorkloadRef names a workload: the Pods view shows only its pods while
// one is set.
type WorkloadRef struct{ Kind, Namespace, Name string }

// workload is the workload the ref names, as far as Owns reads one.
func (r WorkloadRef) workload() kubeapi.Workload {
	return kubeapi.Workload{Kind: r.Kind, Metadata: kubeapi.Meta{Namespace: r.Namespace, Name: r.Name}}
}

func refOf(w kubeapi.Workload) WorkloadRef { return WorkloadRef{w.Kind, w.Namespace(), w.Name()} }

// ownedPods keeps the pods of the workload ref names, or all of them for
// none.
func ownedPods(list []kubeapi.Pod, ref WorkloadRef) []kubeapi.Pod {
	if ref == (WorkloadRef{}) {
		return list
	}
	w := ref.workload()
	var out []kubeapi.Pod
	for _, p := range list {
		if w.Owns(p) {
			out = append(out, p)
		}
	}
	return out
}

// GoKube opens the page of one of the cluster's views.
func (m *Model) GoKube(u ggui.UI, view int) { m.Go(u, kubePage(view)) }

// kubePage is the page of a view of the cluster.
func kubePage(view int) string {
	switch view {
	case KubeWorkloads:
		return PageWorkloads
	case KubeServices:
		return PageServices
	}
	return PagePods
}

// clusterPage reports whether page shows what runs in the cluster: its
// pods, workloads, services, ingresses, config/storage resources, or Helm releases.
func clusterPage(page string) bool {
	return page == PagePods || page == PageWorkloads || page == PageServices || page == PageIngresses || page == PageKubeResources || page == PageHelm
}

// ShowPods opens the Pods view on all the pods the System switch leaves.
func (m *Model) ShowPods(u ggui.UI) { m.showPods(u, WorkloadRef{}, "") }

// ShowWorkloadPods opens the Pods view on the pods of a workload, the
// system's with them for a workload of its own.
func (m *Model) ShowWorkloadPods(u ggui.UI, w kubeapi.Workload) { m.showPods(u, refOf(w), "") }

// ShowNodePods opens the Pods view on the pods of a node, the system's
// among them: a node runs both.
func (m *Model) ShowNodePods(u ggui.UI, node string) {
	u.Set(m.SystemPods, true)
	m.showPods(u, WorkloadRef{}, node)
}

// showPods opens the Pods view on the pods of owner and on node, or all
// for neither, in every namespace and with no filter. A cluster that is
// not up has no pods to show: its page opens instead, where it is started.
func (m *Model) showPods(u ggui.UI, owner WorkloadRef, node string) {
	if u.Peek(m.PodsAccess) != PodsOpen {
		m.Go(u, PageKubernetes)
		return
	}
	if systemNamespace(owner.Namespace) {
		u.Set(m.SystemPods, true)
	}
	u.Set(m.PodOwner, owner)
	u.Set(m.PodNode, node)
	u.Set(m.PodQuery, "")
	u.Set(m.KubeNamespace, "")
	u.Set(m.PodSheet, false)
	m.Go(u, PagePods)
}

// OpenPod shows a pod's details in the sheet under the Pods view.
func (m *Model) OpenPod(u ggui.UI, key string) {
	if ns, _, _ := strings.Cut(key, "/"); systemNamespace(ns) {
		u.Set(m.SystemPods, true)
	}
	m.SelectPod(u, key)
	u.Set(m.PodSheet, true)
	m.raiseSheet(u)
	m.Go(u, PagePods)
}

// ClosePod puts the pod's details away and leaves the Pods view.
func (m *Model) ClosePod(u ggui.UI) { u.Set(m.PodSheet, false) }

// podOpen reports whether the chosen pod's details show: what reads its
// logs, events and YAML reads them then.
func (m *Model) podOpen(r ggui.Read) bool {
	return r.Get(m.Page) == PagePods && r.Get(m.PodSheet) && r.Get(m.Pod).Name() != ""
}

// visiblePods are the pods the Pods view lists: those the System switch,
// the workload and the node leave, in the chosen namespace, with the query
// in them.
func (m *Model) visiblePods(r ggui.Read) []kubeapi.Pod {
	list := ownedPods(userPods(r.Get(m.Pods).Items, r.Get(m.SystemPods)), r.Get(m.PodOwner))
	ns, node := r.Get(m.KubeNamespace), r.Get(m.PodNode)
	if ns != "" || node != "" {
		list = slices.DeleteFunc(slices.Clone(list), func(p kubeapi.Pod) bool {
			return ns != "" && p.Namespace() != ns || node != "" && p.Spec.Node != node
		})
	}
	return sortPods(filterPods(list, r.Get(m.PodQuery)))
}

// ---- Workloads ----------------------------------------------------------

// kindOrder puts the kinds as kubectl get all lists them.
func kindOrder(kind string) int {
	return slices.Index([]string{kubeapi.KindDeployment, kubeapi.KindStatefulSet, kubeapi.KindDaemonSet, kubeapi.KindJob, kubeapi.KindCronJob}, kind)
}

// sortWorkloads puts the user's namespaces first, then the system's, each
// by namespace, name and kind.
func sortWorkloads(list []kubeapi.Workload) []kubeapi.Workload {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b kubeapi.Workload) int {
		if sa, sb := systemNamespace(a.Namespace()), systemNamespace(b.Namespace()); sa != sb {
			if sa {
				return 1
			}
			return -1
		}
		if c := strings.Compare(a.Namespace(), b.Namespace()); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name(), b.Name()); c != 0 {
			return c
		}
		return kindOrder(a.Kind) - kindOrder(b.Kind)
	})
	return list
}

// userWorkloads leaves out the system's workloads unless system says to
// keep them, as the pods' switch does.
func userWorkloads(list []kubeapi.Workload, system bool) []kubeapi.Workload {
	if system {
		return list
	}
	return slices.DeleteFunc(slices.Clone(list), func(w kubeapi.Workload) bool { return systemNamespace(w.Namespace()) })
}

// filterWorkloads keeps the workloads whose kind, name, namespace or image
// has q in it, in either case.
func filterWorkloads(list []kubeapi.Workload, q string) []kubeapi.Workload {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return list
	}
	var out []kubeapi.Workload
	for _, w := range list {
		if strings.Contains(strings.ToLower(w.Kind+" "+w.Name()+" "+w.Namespace()+" "+strings.Join(w.Images, " ")), q) {
			out = append(out, w)
		}
	}
	return out
}

func workloadsEqual(a, b Listing[kubeapi.Workload]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.Workload.Equal)
}

// workloadHealth is a workload's health as its counts tell it, made
// Failing by a pod of it that fails: a Deployment whose new pod crashes
// waits on it as long as it is let, and its counts say only "changing".
// why is what to say of it in a tip.
func workloadHealth(w kubeapi.Workload, pods []kubeapi.Pod) (h kubeapi.Health, why string) {
	h = w.Health()
	switch {
	case w.Metadata.Deleted != nil:
		return h, tr("Deleting, with its pods…")
	case h == kubeapi.Done:
		return h, tr("Complete")
	case h == kubeapi.Failing && w.Kind == kubeapi.KindJob:
		return h, trn(w.Failed, "Failed: %d pod failed", "Failed: %d pods failed")
	case w.Kind == kubeapi.KindCronJob && w.Suspend:
		return h, tr("Suspended")
	case w.Kind == kubeapi.KindCronJob && w.Active > 0:
		return h, trn(w.Active, "%d active job", "%d active jobs")
	case w.Kind == kubeapi.KindCronJob:
		return h, tr("Scheduled: %s", w.Schedule)
	case h == kubeapi.Unknown:
		return h, tr("Scaled to 0")
	}
	for _, p := range pods {
		if s := p.Summarize(); w.Owns(p) && s.Health() == kubeapi.Failing {
			return kubeapi.Failing, p.Name() + ": " + s.Status
		}
	}
	switch {
	case h == kubeapi.Healthy:
		return h, tr("All %d ready", w.Desired)
	case w.Kind == kubeapi.KindJob:
		return h, trn(w.Active, "Running: %d pod active", "Running: %d pods active")
	case w.Rolling || w.UpToDate < w.Desired:
		return h, tr("Rolling out: %d of %d up to date", w.UpToDate, w.Desired)
	}
	return h, tr("%d of %d ready", w.Ready, w.Desired)
}

// kubectlWorkload is a kubectl command line on a workload, kind/name.
func kubectlWorkload(v LinkView, w kubeapi.Workload, verb string, more ...string) string {
	args := append([]string{verb, strings.ToLower(w.Kind) + "/" + w.Name(), "-n", w.Namespace()}, more...)
	return kubectlCommand(v, args...)
}

// ScaleWorkload asks for n replicas of a workload, and lists again.
func (m *Model) ScaleWorkload(w kubeapi.Workload, n int) {
	m.kubeDo(tr("Could not scale %s", w.Name()), func(ctx context.Context, c *kubeapi.Client) error {
		return c.Scale(ctx, w.Kind, w.Namespace(), w.Name(), n)
	})
}

// AskScale opens the dialog that scales a workload.
func (m *Model) AskScale(u ggui.UI, w kubeapi.Workload) {
	u.Set(m.ScaleTarget, w)
	u.Set(m.ScaleReplicas, float64(w.Desired))
	u.Set(m.ScaleOpen, true)
}

// AskRestart confirms and restarts a workload's pods, as kubectl rollout
// restart does.
func (m *Model) AskRestart(u ggui.UI, w kubeapi.Workload) {
	m.Offer(u, tr("Restart %s %s?", w.Kind, w.Name()),
		tr("Its pods are replaced from its template, a few at a time, as kubectl rollout restart does."),
		tr("Restart"), func(ggui.UI) {
			m.kubeDo(tr("Could not restart %s", w.Name()), func(ctx context.Context, c *kubeapi.Client) error {
				return c.Restart(ctx, w.Kind, w.Namespace(), w.Name(), time.Now())
			})
		})
}

// TriggerCronJob manually creates a Job from a CronJob.
func (m *Model) TriggerCronJob(u ggui.UI, w kubeapi.Workload) {
	if !w.Triggerable() {
		return
	}
	if m.Offline {
		m.toastOK(u, tr("Triggered %s", w.Name()), "")
		return
	}
	file := m.activeKubeconfig()
	var jobName string
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		jobName, err = c.TriggerCronJob(ctx, w.Namespace(), w.Name())
		return err
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not trigger %s", w.Name()), err)
			return
		}
		m.toastOK(u, tr("Triggered %s", w.Name()), tr("Created Job %s", jobName))
		m.LoadPods(u)
	})
}

// SetNodeSchedulable cordons or uncordons a Kubernetes node.
func (m *Model) SetNodeSchedulable(u ggui.UI, nodeName string, schedulable bool) {
	if nodeName == "" {
		return
	}
	title := tr("Could not cordon %s", nodeName)
	doneMsg := tr("Cordoned %s", nodeName)
	if schedulable {
		title = tr("Could not uncordon %s", nodeName)
		doneMsg = tr("Uncordoned %s", nodeName)
	}
	if m.Offline {
		m.toastOK(u, doneMsg, "")
		return
	}
	file := m.activeKubeconfig()
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return c.SetNodeSchedulable(ctx, nodeName, schedulable)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, title, err)
			return
		}
		m.toastOK(u, doneMsg, "")
		m.LoadPods(u)
	})
}

// AskDrainNode confirms and drains non-DaemonSet pods off nodeName.
func (m *Model) AskDrainNode(u ggui.UI, nodeName string) {
	if nodeName == "" {
		return
	}
	m.Confirm(u,
		tr("Drain node %s?", nodeName),
		tr("Cordons the node and evicts non-DaemonSet pods so they reschedule elsewhere."),
		tr("Drain"),
		func(u ggui.UI) {
			if m.Offline {
				m.toastOK(u, tr("Drained %s", nodeName), "")
				return
			}
			file := m.activeKubeconfig()
			var evicted int
			m.async(func(ctx context.Context) error {
				c, err := kubeapi.Open(file)
				if err != nil {
					return err
				}
				defer c.Close()
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				evicted, err = c.DrainNode(ctx, nodeName)
				return err
			}, func(u ggui.UI, err error) {
				if err != nil {
					m.toastError(u, tr("Could not drain %s", nodeName), err)
					return
				}
				m.toastOK(u, tr("Drained %s", nodeName), trn(evicted, "Evicted %d pod", "Evicted %d pods"))
				m.LoadPods(u)
			})
		},
	)
}

func (m *Model) AskDeleteIngress(u ggui.UI, ing kubeapi.Ingress) {
	m.Confirm(u, tr("Delete Ingress %s?", ing.Name()), tr("Removes the Ingress rule from namespace %s.", ing.Namespace()), tr("Delete"), func(ggui.UI) {
		m.kubeDo(tr("Could not delete %s", ing.Name()), func(ctx context.Context, c *kubeapi.Client) error {
			return c.DeleteIngress(ctx, ing.Namespace(), ing.Name())
		})
	})
}

func (m *Model) AskDeleteConfigMap(u ggui.UI, cm kubeapi.ConfigMap) {
	m.Confirm(u, tr("Delete ConfigMap %s?", cm.Name()), tr("Removes the ConfigMap from namespace %s.", cm.Namespace()), tr("Delete"), func(ggui.UI) {
		m.kubeDo(tr("Could not delete %s", cm.Name()), func(ctx context.Context, c *kubeapi.Client) error {
			return c.DeleteConfigMap(ctx, cm.Namespace(), cm.Name())
		})
	})
}

func (m *Model) AskDeleteSecret(u ggui.UI, sec kubeapi.Secret) {
	m.Confirm(u, tr("Delete Secret %s?", sec.Name()), tr("Removes the Secret from namespace %s.", sec.Namespace()), tr("Delete"), func(ggui.UI) {
		m.kubeDo(tr("Could not delete %s", sec.Name()), func(ctx context.Context, c *kubeapi.Client) error {
			return c.DeleteSecret(ctx, sec.Namespace(), sec.Name())
		})
	})
}

func (m *Model) AskDeletePVC(u ggui.UI, pvc kubeapi.PersistentVolumeClaim) {
	m.Confirm(u, tr("Delete PVC %s?", pvc.Name()), tr("Removes the PersistentVolumeClaim from namespace %s.", pvc.Namespace()), tr("Delete"), func(ggui.UI) {
		m.kubeDo(tr("Could not delete %s", pvc.Name()), func(ctx context.Context, c *kubeapi.Client) error {
			return c.DeletePVC(ctx, pvc.Namespace(), pvc.Name())
		})
	})
}

func (m *Model) OpenSecretInspector(u ggui.UI, sec kubeapi.Secret) {
	u.Set(m.SecretViewTarget, sec)
	u.Set(m.SecretViewOpen, true)
}

func ingressesEqual(a, b Listing[kubeapi.Ingress]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.Ingress.Equal)
}

func configMapsEqual(a, b Listing[kubeapi.ConfigMap]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.ConfigMap.Equal)
}

func secretsEqual(a, b Listing[kubeapi.Secret]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.Secret.Equal)
}

func pvcsEqual(a, b Listing[kubeapi.PersistentVolumeClaim]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.PersistentVolumeClaim.Equal)
}

func nodeUsageEqual(a, b map[string]kubeapi.Usage) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// AskDeleteWorkload confirms and deletes a workload, with its pods.
func (m *Model) AskDeleteWorkload(u ggui.UI, w kubeapi.Workload) {
	n := len(ownedPods(u.Peek(m.Pods).Items, refOf(w)))
	m.Confirm(u, tr("Delete %s %s?", w.Kind, w.Name()), workloadDeleteText(w, n), tr("Delete"), func(ggui.UI) {
		m.kubeDo(tr("Could not delete %s", w.Name()), func(ctx context.Context, c *kubeapi.Client) error {
			return c.DeleteWorkload(ctx, w.Kind, w.Namespace(), w.Name())
		})
	})
}

// workloadDeleteText tells what deleting a workload of n pods takes with
// it.
func workloadDeleteText(w kubeapi.Workload, n int) string {
	if n == 0 {
		return tr("It has no pods now; nothing will start them again.")
	}
	return trn(n, "Its %d pod is deleted with it, and nothing starts it again.", "Its %d pods are deleted with it, and nothing starts them again.")
}

// kubeDo runs work with a client of the cluster, says what failed under
// title, and lists the cluster again.
func (m *Model) kubeDo(title string, work func(ctx context.Context, c *kubeapi.Client) error) {
	if m.Offline {
		return
	}
	file := m.activeKubeconfig()
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return work(ctx, c)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, title, err)
		}
		m.LoadPods(u)
	})
}

// ---- Services -----------------------------------------------------------

// sortServices orders services as sortPods orders pods.
func sortServices(list []kubeapi.Service) []kubeapi.Service {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b kubeapi.Service) int {
		if sa, sb := systemNamespace(a.Namespace()), systemNamespace(b.Namespace()); sa != sb {
			if sa {
				return 1
			}
			return -1
		}
		if c := strings.Compare(a.Namespace(), b.Namespace()); c != 0 {
			return c
		}
		return strings.Compare(a.Name(), b.Name())
	})
	return list
}

func userServices(list []kubeapi.Service, system bool) []kubeapi.Service {
	if system {
		return list
	}
	return slices.DeleteFunc(slices.Clone(list), func(s kubeapi.Service) bool { return systemNamespace(s.Namespace()) })
}

// filterServices keeps the services whose name, namespace, type or
// selector has q in it, in either case.
func filterServices(list []kubeapi.Service, q string) []kubeapi.Service {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return list
	}
	var out []kubeapi.Service
	for _, s := range list {
		if strings.Contains(strings.ToLower(s.Name()+" "+s.Namespace()+" "+s.Spec.Type+" "+s.SelectorText()), q) {
			out = append(out, s)
		}
	}
	return out
}

func servicesEqual(a, b Listing[kubeapi.Service]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.Service.Equal)
}

// portText is a port of a service as kubectl describe pairs them: the
// port, the target port it leads to, and its protocol, 80→http/TCP.
func portText(p kubeapi.ServicePort) string {
	proto := p.Protocol
	if proto == "" {
		proto = "TCP"
	}
	target := p.TargetPort.String()
	if p.TargetPort == (kubeapi.IntOrString{}) {
		target = itoa(p.Port)
	}
	return fmt.Sprintf("%d→%s/%s", p.Port, target, proto)
}

// NodePortReach is whether a port a service takes on the node reaches this
// computer, and where: a NodePort, or the port of a LoadBalancer service,
// which ServiceLB takes on the node.
type NodePortReach struct {
	Port    int
	LB      bool   // Port is the load balancer's, not a NodePort
	Address string // host:port on this computer, when it reaches it
	Why     string // why it does not, when it does not
}

// nodePortReach tells of each port a service takes on the node whether the
// cluster's sandbox publishes it, and so whether this computer reaches it.
// A LoadBalancer service is reached on its own port while ServiceLB runs
// and the sandbox publishes that port, and on its NodePort otherwise.
func nodePortReach(s kubeapi.Service, spec sandbox.Spec) []NodePortReach {
	lb := s.Spec.Type == "LoadBalancer" && recipes.ServiceLBOf(spec)
	var out []NodePortReach
	for _, p := range s.Spec.Ports {
		if p.Protocol != "" && p.Protocol != "TCP" {
			continue
		}
		if lb {
			if addr, ok := recipes.HostAddress(spec, p.Port); ok {
				out = append(out, NodePortReach{Port: p.Port, LB: true, Address: addr})
				continue
			}
		}
		if p.NodePort == 0 {
			if lb {
				out = append(out, NodePortReach{Port: p.Port, LB: true, Why: loadBalancerWhy(p.Port)})
			}
			continue
		}
		r := NodePortReach{Port: p.NodePort}
		if addr, ok := recipes.HostAddress(spec, p.NodePort); ok {
			r.Address = addr
		} else if lb {
			r.Port, r.LB, r.Why = p.Port, true, loadBalancerWhy(p.Port)
		} else {
			r.Why = nodePortWhy(p.NodePort, recipes.NodePortRanges(spec))
		}
		out = append(out, r)
	}
	return out
}

// URL is what a browser opens the port at: https for a load balancer's
// 443, http otherwise.
func (r NodePortReach) URL() string {
	if r.LB && r.Port == 443 {
		return "https://" + r.Address
	}
	return "http://" + r.Address
}

// loadBalancerWhy says why the port of a LoadBalancer service does not
// reach this computer.
func loadBalancerWhy(port int) string {
	return tr("ServiceLB takes port %d on the node, and the Kubernetes sandbox does not publish it. Add it to the sandbox's ports in its settings, or forward a port.", port)
}

// nodePortWhy says why a NodePort does not reach this computer.
func nodePortWhy(port int, ranges []string) string {
	if len(ranges) == 0 {
		return tr("The Kubernetes sandbox publishes no NodePorts, so %d does not reach this computer. Add a range to its ports in the sandbox settings, or forward a port.", port)
	}
	return tr("The Kubernetes sandbox publishes only NodePorts %s to this computer, and %d is not among them. Widen the range in the sandbox settings, or forward a port.",
		strings.Join(ranges, ", "), port)
}

// forwardable says why a service cannot have a port forwarded, or nothing
// when it can: one with no selector has no pods to carry it to.
func forwardable(s kubeapi.Service) string {
	switch {
	case s.Spec.Type == "ExternalName":
		return tr("An ExternalName service names a host outside the cluster; it has no pods.")
	case len(s.Spec.Selector) == 0:
		return tr("It has no selector, so no pods a port could be forwarded to.")
	}
	return ""
}

// ---- Loading --------------------------------------------------------------

// ingressURL is where this computer reaches an ingress: the host of its
// first rule, or localhost for one that takes any, on the port of this
// computer that leads to the node's 443 where the ingress has TLS for the
// host, and to its 80 otherwise. It is "" for a host with a wildcard, and
// while the cluster's sandbox publishes neither port.
func ingressURL(ing kubeapi.Ingress, spec sandbox.Spec) string {
	host, path := "localhost", ""
	if len(ing.Spec.Rules) > 0 {
		r := ing.Spec.Rules[0]
		if r.Host != "" {
			host = r.Host
		}
		if r.HTTP != nil && len(r.HTTP.Paths) > 0 && strings.HasPrefix(r.HTTP.Paths[0].Path, "/") {
			path = strings.TrimSuffix(r.HTTP.Paths[0].Path, "/")
		}
	}
	if strings.Contains(host, "*") {
		return ""
	}
	tls := false
	for _, t := range ing.Spec.TLS {
		tls = tls || len(t.Hosts) == 0 || slices.Contains(t.Hosts, host)
	}
	httpPort, httpsPort := recipes.WebPorts(spec)
	switch {
	case tls && httpsPort > 0:
		return localproxy.FormatURL("https", host, httpsPort) + path
	case httpPort > 0:
		return localproxy.FormatURL("http", host, httpPort) + path
	}
	return ""
}

// wantsDetails reports whether the cluster's workloads and services are
// read with its pods, as they are while a page shows them; services are
// also read while a port forward runs to one, which ends when it goes.
func (m *Model) wantsDetails(u ggui.UI) (workloads, services bool) {
	page := u.Peek(m.Page)
	shown := clusterPage(page) || page == PageKubernetes
	return shown, shown || slices.ContainsFunc(u.Peek(m.Forwards), func(f PortForward) bool { return f.Target.Service != "" })
}

// clusterList is what one refresh of the cluster reads.
type clusterList struct {
	pods                  []kubeapi.Pod
	workloads             []kubeapi.Workload
	services              []kubeapi.Service
	ingresses             []kubeapi.Ingress
	configMaps            []kubeapi.ConfigMap
	secrets               []kubeapi.Secret
	pvcs                  []kubeapi.PersistentVolumeClaim
	helmReleases          []kubeapi.HelmRelease
	metrics               []kubeapi.PodMetrics
	nodeMetrics           []kubeapi.NodeMetrics
	podsErr, wlErr, svErr error
	ingErr                error
	cmErr, secErr, pvcErr error
	helmErr               error
	metricsErr            error
	nodeMetricsErr        error
}

// listCluster reads the pods, and the workloads, services, ingresses, config
// resources, Helm releases, and metrics when asked to, all at once.
func listCluster(ctx context.Context, c *kubeapi.Client, workloads, services, ingresses, resources, helm, metrics, nodeMetrics bool) clusterList {
	var l clusterList
	var wg sync.WaitGroup
	if workloads {
		wg.Go(func() { l.workloads, l.wlErr = c.Workloads(ctx) })
	}
	if services {
		wg.Go(func() { l.services, l.svErr = c.Services(ctx) })
	}
	if ingresses {
		wg.Go(func() { l.ingresses, l.ingErr = c.Ingresses(ctx) })
	}
	if resources {
		wg.Go(func() { l.configMaps, l.cmErr = c.ConfigMaps(ctx) })
		wg.Go(func() { l.secrets, l.secErr = c.Secrets(ctx) })
		wg.Go(func() { l.pvcs, l.pvcErr = c.PVCs(ctx) })
	}
	if helm {
		wg.Go(func() { l.helmReleases, l.helmErr = c.HelmReleases(ctx) })
	}
	if metrics {
		wg.Go(func() { l.metrics, l.metricsErr = c.PodMetrics(ctx) })
	}
	if nodeMetrics {
		wg.Go(func() { l.nodeMetrics, l.nodeMetricsErr = c.NodeMetrics(ctx) })
	}
	l.pods, l.podsErr = c.Pods(ctx)
	wg.Wait()
	return l
}

// setDetails keeps what a refresh read of the workloads, services, ingresses,
// config resources, Helm releases, and metrics.
func (m *Model) setDetails(u ggui.UI, l clusterList, workloads, services, ingresses, resources, helm, metrics, nodeMetrics bool) {
	if metrics {
		u.Set(m.PodUsage, podUses(l.metrics))
	}
	if nodeMetrics && l.nodeMetricsErr == nil {
		nu := make(map[string]kubeapi.Usage, len(l.nodeMetrics))
		for _, nm := range l.nodeMetrics {
			nu[nm.Name()] = nm.Used()
		}
		u.Set(m.NodeUsage, nu)
	}
	if workloads {
		wl := Listing[kubeapi.Workload]{Items: sortWorkloads(l.workloads), Loaded: true}
		if l.wlErr != nil {
			wl.Err = l.wlErr.Error()
		}
		u.Set(m.Workloads, wl)
	}
	if services {
		sv := Listing[kubeapi.Service]{Items: sortServices(l.services), Loaded: true}
		if l.svErr != nil {
			sv.Err = l.svErr.Error()
		}
		u.Set(m.Services, sv)
	}
	if ingresses {
		ig := Listing[kubeapi.Ingress]{Items: l.ingresses, Loaded: true}
		if l.ingErr != nil {
			ig.Err = l.ingErr.Error()
		}
		u.Set(m.Ingresses, ig)
	}
	if resources {
		cm := Listing[kubeapi.ConfigMap]{Items: l.configMaps, Loaded: true}
		if l.cmErr != nil {
			cm.Err = l.cmErr.Error()
		}
		u.Set(m.ConfigMaps, cm)

		sec := Listing[kubeapi.Secret]{Items: l.secrets, Loaded: true}
		if l.secErr != nil {
			sec.Err = l.secErr.Error()
		}
		u.Set(m.Secrets, sec)

		pvc := Listing[kubeapi.PersistentVolumeClaim]{Items: l.pvcs, Loaded: true}
		if l.pvcErr != nil {
			pvc.Err = l.pvcErr.Error()
		}
		u.Set(m.PVCs, pvc)
	}
	if helm {
		hr := Listing[kubeapi.HelmRelease]{Items: l.helmReleases, Loaded: true}
		if l.helmErr != nil {
			hr.Err = l.helmErr.Error()
		}
		u.Set(m.HelmReleases, hr)
		m.openListedHelm(u)
	}
}

// clearCluster forgets what was read of the cluster, as it stops.
func (m *Model) clearCluster(u ggui.UI) {
	m.stopPodLogStream()
	u.Set(m.Pods, Listing[kubeapi.Pod]{})
	u.Set(m.PodEvents, Listing[kubeapi.Event]{})
	u.Set(m.PodYAML, YAMLState{})
	u.Set(m.Workloads, Listing[kubeapi.Workload]{})
	u.Set(m.Services, Listing[kubeapi.Service]{})
	u.Set(m.Ingresses, Listing[kubeapi.Ingress]{})
	u.Set(m.ConfigMaps, Listing[kubeapi.ConfigMap]{})
	u.Set(m.Secrets, Listing[kubeapi.Secret]{})
	u.Set(m.PVCs, Listing[kubeapi.PersistentVolumeClaim]{})
	u.Set(m.HelmReleases, Listing[kubeapi.HelmRelease]{})
	u.Set(m.PodUsage, nil)
	u.Set(m.NodeUsage, nil)
	u.Set(m.KubeNodes, nil)
}

// ---- Namespaces, sorting, YAML, Apply -----------------------------------

// kubeNamespaces lists all unique namespaces present in pods, workloads and
// services, user namespaces first then system namespaces, sorted alphabetically.
func kubeNamespaces(pods []kubeapi.Pod, workloads []kubeapi.Workload, services []kubeapi.Service, includeSystem bool) []string {
	seen := map[string]bool{}
	add := func(ns string) {
		if ns == "" {
			return
		}
		if !includeSystem && systemNamespace(ns) {
			return
		}
		seen[ns] = true
	}
	for _, p := range pods {
		add(p.Namespace())
	}
	for _, w := range workloads {
		add(w.Namespace())
	}
	for _, s := range services {
		add(s.Namespace())
	}
	out := make([]string, 0, len(seen))
	for ns := range seen {
		out = append(out, ns)
	}
	slices.SortFunc(out, func(a, b string) int {
		sa, sb := systemNamespace(a), systemNamespace(b)
		if sa != sb {
			if sa {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	return out
}

func namespaceWorkloads(list []kubeapi.Workload, ns string) []kubeapi.Workload {
	if ns == "" {
		return list
	}
	var out []kubeapi.Workload
	for _, w := range list {
		if w.Namespace() == ns {
			out = append(out, w)
		}
	}
	return out
}

func namespaceServices(list []kubeapi.Service, ns string) []kubeapi.Service {
	if ns == "" {
		return list
	}
	var out []kubeapi.Service
	for _, s := range list {
		if s.Namespace() == ns {
			out = append(out, s)
		}
	}
	return out
}

const (
	WorkloadSortKind      = "kind"
	WorkloadSortName      = "name"
	WorkloadSortNamespace = "namespace"
	WorkloadSortReady     = "ready"
	WorkloadSortAge       = "age"
)

const (
	ServiceSortName      = "name"
	ServiceSortNamespace = "namespace"
	ServiceSortType      = "type"
	ServiceSortClusterIP = "clusterIP"
	ServiceSortAge       = "age"
)

const (
	NodeSortName    = "name"
	NodeSortRole    = "role"
	NodeSortAddress = "address"
	NodeSortStatus  = "status"
	NodeSortVersion = "version"
)

func (m *Model) ToggleWorkloadSort(u ggui.UI, key string) {
	defaultDesc := key == WorkloadSortAge || key == WorkloadSortReady
	u.Set(m.WorkloadSort, nextTableSort(u.Peek(m.WorkloadSort), key, defaultDesc))
}

func (m *Model) ToggleServiceSort(u ggui.UI, key string) {
	defaultDesc := key == ServiceSortAge
	u.Set(m.ServiceSort, nextTableSort(u.Peek(m.ServiceSort), key, defaultDesc))
}

func (m *Model) ToggleNodeSort(u ggui.UI, key string) {
	u.Set(m.NodeSort, nextTableSort(u.Peek(m.NodeSort), key, false))
}

func sortWorkloadsBy(list []kubeapi.Workload, s TableSort) []kubeapi.Workload {
	if s.Key == "" {
		return list
	}
	out := slices.Clone(list)
	slices.SortStableFunc(out, func(a, b kubeapi.Workload) int {
		var d int
		switch s.Key {
		case WorkloadSortKind:
			d = cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind))
		case WorkloadSortName:
			d = strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
		case WorkloadSortNamespace:
			d = strings.Compare(a.Namespace(), b.Namespace())
		case WorkloadSortReady:
			d = cmp.Compare(a.Ready, b.Ready)
			if d == 0 {
				d = cmp.Compare(a.Desired, b.Desired)
			}
		case WorkloadSortAge:
			d = a.Metadata.Created.Compare(b.Metadata.Created)
		}
		if d == 0 {
			d = strings.Compare(a.Key(), b.Key())
		}
		if s.Desc {
			return -d
		}
		return d
	})
	return out
}

func sortServicesBy(list []kubeapi.Service, s TableSort) []kubeapi.Service {
	if s.Key == "" {
		return list
	}
	out := slices.Clone(list)
	slices.SortStableFunc(out, func(a, b kubeapi.Service) int {
		var d int
		switch s.Key {
		case ServiceSortName:
			d = strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
		case ServiceSortNamespace:
			d = strings.Compare(a.Namespace(), b.Namespace())
		case ServiceSortType:
			d = strings.Compare(a.Spec.Type, b.Spec.Type)
		case ServiceSortClusterIP:
			d = strings.Compare(a.Spec.ClusterIP, b.Spec.ClusterIP)
		case ServiceSortAge:
			d = a.Metadata.Created.Compare(b.Metadata.Created)
		}
		if d == 0 {
			d = strings.Compare(a.Key(), b.Key())
		}
		if s.Desc {
			return -d
		}
		return d
	})
	return out
}

func sortNodesBy(list []ClusterNode, s TableSort) []ClusterNode {
	if s.Key == "" {
		return list
	}
	out := slices.Clone(list)
	slices.SortStableFunc(out, func(a, b ClusterNode) int {
		var d int
		switch s.Key {
		case NodeSortName:
			d = strings.Compare(strings.ToLower(a.Row.Spec.Name), strings.ToLower(b.Row.Spec.Name))
		case NodeSortRole:
			ra, rb := 1, 1
			if a.Server {
				ra = 0
			}
			if b.Server {
				rb = 0
			}
			d = cmp.Compare(ra, rb)
		case NodeSortAddress:
			d = strings.Compare(a.Addr, b.Addr)
		case NodeSortStatus:
			sa, sb := nodeSortRank(a), nodeSortRank(b)
			d = cmp.Compare(sa, sb)
		case NodeSortVersion:
			d = strings.Compare(a.Version, b.Version)
		}
		if d == 0 {
			d = strings.Compare(a.Row.Spec.Name, b.Row.Spec.Name)
		}
		if s.Desc {
			return -d
		}
		return d
	})
	return out
}

func nodeSortRank(n ClusterNode) int {
	switch {
	case n.Ready:
		return 0
	case n.Registered:
		return 1
	case n.Row.State.Status.Active():
		return 2
	default:
		return 3
	}
}

// OpenResourceYAML fetches and displays clean YAML for a Kubernetes resource.
func (m *Model) OpenResourceYAML(u ggui.UI, kind, namespace, name string) {
	title := kind + " " + name
	if namespace != "" {
		title = kind + " " + namespace + "/" + name
	}
	u.Set(m.YAMLViewTitle, title)
	u.Set(m.YAMLViewText, "")
	u.Set(m.YAMLViewErr, "")
	u.Set(m.YAMLViewLoading, true)
	u.Set(m.YAMLViewOpen, true)
	if m.Offline {
		u.Set(m.YAMLViewLoading, false)
		u.Set(m.YAMLViewText, fmt.Sprintf("apiVersion: v1\nkind: %s\nmetadata:\n  name: %s\n  namespace: %s\n", kind, name, namespace))
		return
	}
	file := m.activeKubeconfig()
	var text string
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		text, err = c.ObjectYAML(ctx, kind, namespace, name)
		return err
	}, func(u ggui.UI, err error) {
		u.Set(m.YAMLViewLoading, false)
		if err != nil {
			u.Set(m.YAMLViewErr, err.Error())
			return
		}
		u.Set(m.YAMLViewText, text)
	})
}

// OpenApplyYAML opens the Apply YAML manifest dialog.
func (m *Model) OpenApplyYAML(u ggui.UI) {
	u.Set(m.ApplyYAMLErr, "")
	u.Set(m.ApplyYAMLBusy, false)
	u.Set(m.ApplyYAMLOpen, true)
}

// LoadApplyYAMLFile reads a local YAML file into the Apply YAML editor.
func (m *Model) LoadApplyYAMLFile(u ggui.UI, path string) {
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		u.Set(m.ApplyYAMLErr, err.Error())
		return
	}
	u.Set(m.ApplyYAMLErr, "")
	u.Set(m.ApplyYAMLText, string(data))
}

// SubmitApplyYAML applies the YAML manifest(s) in ApplyYAMLText via Server-Side Apply.
func (m *Model) SubmitApplyYAML(u ggui.UI) {
	raw := strings.TrimSpace(u.Peek(m.ApplyYAMLText))
	if raw == "" || u.Peek(m.ApplyYAMLBusy) {
		return
	}
	u.Set(m.ApplyYAMLErr, "")
	if m.Offline {
		u.Set(m.ApplyYAMLOpen, false)
		m.toastOK(u, tr("Manifest applied"), "")
		return
	}
	u.Set(m.ApplyYAMLBusy, true)
	file := m.activeKubeconfig()
	var results []kubeapi.ApplyResult
	m.async(func(ctx context.Context) error {
		c, err := kubeapi.Open(file)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		results, err = c.ApplyYAML(ctx, raw)
		return err
	}, func(u ggui.UI, err error) {
		u.Set(m.ApplyYAMLBusy, false)
		if err != nil {
			u.Set(m.ApplyYAMLErr, err.Error())
			return
		}
		u.Set(m.ApplyYAMLOpen, false)
		u.Set(m.ApplyYAMLText, "")
		m.toastOK(u, trn(len(results), "Applied %d resource", "Applied %d resources"), "")
		m.LoadPods(u)
	})
}

// ---- Multi-cluster & kind.yaml import -----------------------------------

func (m *Model) activeClusterName(r ggui.Read) string {
	if name := strings.TrimSpace(r.Get(m.ActiveCluster)); name != "" {
		return name
	}
	return recipes.DefaultClusterName
}

func (m *Model) activeKubeconfig() string {
	return recipes.ClusterKubeconfig(compute(func(r ggui.Read) string { return m.activeClusterName(r) }))
}

func (m *Model) activeClusterRow(rd ggui.Read, rows []Row) (Row, bool) {
	want := m.activeClusterName(rd)
	var fallback Row
	hasFallback := false
	for _, r := range rows {
		if r.Spec.Recipe != recipes.Kubernetes {
			continue
		}
		if recipes.ClusterNameOf(r.Spec) == want {
			return r, true
		}
		if !hasFallback {
			fallback, hasFallback = r, true
		}
	}
	return fallback, hasFallback
}

// SelectCluster switches the Kubernetes views to cluster name and reloads.
func (m *Model) SelectCluster(u ggui.UI, name string) {
	name = recipes.SanitizeClusterName(name)
	if name == "" {
		name = recipes.DefaultClusterName
	}
	if u.Peek(m.ActiveCluster) == name {
		return
	}
	u.Set(m.ActiveCluster, name)
	m.clearCluster(u)
	m.podsAnswered = false
	m.CheckKubeconfig(u)
	m.LoadPods(u)
}

// OpenNewCluster opens the create-cluster / kind.yaml import dialog.
func (m *Model) OpenNewCluster(u ggui.UI) {
	set := u.Peek(m.Settings)
	// A name that is free, so that Create is one tap away, and the version
	// new clusters are made with.
	u.Set(m.NewClusterName, suggestClusterName(u.Peek(m.Specs)))
	u.Set(m.NewClusterImage, compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }))
	u.Set(m.NewClusterServiceLB, !set.K3sNoServiceLB)
	u.Set(m.NewClusterTraefik, !set.K3sNoTraefik)
	u.Set(m.NewClusterPorts, "")
	u.Set(m.NewClusterMounts, "")
	u.Set(m.NewClusterWarnings, nil)
	u.Set(m.NewClusterErr, "")
	u.Set(m.NewClusterOpen, true)
	m.LoadK3sVersions(u, false)
}

// ImportKindYAMLFile reads a Kind Cluster YAML file and populates the new-cluster dialog.
func (m *Model) ImportKindYAMLFile(u ggui.UI, path string) {
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		u.Set(m.NewClusterErr, err.Error())
		return
	}
	res, err := recipes.ParseKindConfig(string(data), compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }), recipes.OldRungvxForK3s(u.Peek(m.Engine).Version.Version))
	if err != nil {
		u.Set(m.NewClusterErr, err.Error())
		return
	}
	u.Set(m.NewClusterErr, "")
	if res.Config.Name != "" {
		u.Set(m.NewClusterName, res.Config.Name)
	}
	if res.Config.Image != "" {
		u.Set(m.NewClusterImage, res.Config.Image)
	}
	u.Set(m.NewClusterPorts, strings.Join(res.Config.ExtraPorts, "\n"))
	var mountLines []string
	for _, mt := range res.Config.ExtraMounts {
		line := mt.Source + ":" + mt.Target
		if mt.ReadOnly {
			line += ":ro"
		}
		mountLines = append(mountLines, line)
	}
	u.Set(m.NewClusterMounts, strings.Join(mountLines, "\n"))
	u.Set(m.NewClusterWarnings, res.Warnings)
}

// SubmitNewCluster validates and creates a new k3s cluster sandbox and starts it.
func (m *Model) SubmitNewCluster(u ggui.UI) {
	name := recipes.SanitizeClusterName(u.Peek(m.NewClusterName))
	if name == "" {
		u.Set(m.NewClusterErr, tr("Enter a cluster name."))
		return
	}
	specs := u.Peek(m.Specs)
	if _, exists := recipes.ClusterServerSpec(specs, name); exists {
		u.Set(m.NewClusterErr, tr("A cluster named %s already exists.", name))
		return
	}
	var extraPorts []string
	for line := range strings.SplitSeq(u.Peek(m.NewClusterPorts), "\n") {
		if p := strings.TrimSpace(line); p != "" {
			extraPorts = append(extraPorts, p)
		}
	}
	var extraMounts []sandbox.Mount
	for line := range strings.SplitSeq(u.Peek(m.NewClusterMounts), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) < 2 {
			u.Set(m.NewClusterErr, tr("Invalid bind mount %q (use host:container[:ro]).", line))
			return
		}
		mt := sandbox.Mount{
			Type:     sandbox.MountBind,
			Source:   strings.TrimSpace(parts[0]),
			Target:   strings.TrimSpace(parts[1]),
			ReadOnly: len(parts) >= 3 && strings.TrimSpace(parts[2]) == "ro",
		}
		extraMounts = append(extraMounts, mt)
	}
	spec := recipes.NewClusterServer(recipes.ClusterConfig{
		Name:  name,
		Image: u.Peek(m.NewClusterImage),
		// Traefik is reached through the load balancer.
		ServiceLB:   u.Peek(m.NewClusterServiceLB) || u.Peek(m.NewClusterTraefik),
		Traefik:     u.Peek(m.NewClusterTraefik),
		ExtraPorts:  extraPorts,
		ExtraMounts: extraMounts,
	}, specs)
	spec = m.onFreeWebPorts(u, spec)
	spec.Name = uniqueName(specs, spec.Name)
	m.saveSpecs(u, append(slices.Clone(specs), spec))
	u.Set(m.NewClusterOpen, false)
	u.Set(m.ActiveCluster, name)
	m.clearCluster(u)
	m.podsAnswered = false
	m.StartSandbox(u, spec.ID)
	m.toastOK(u, tr("Created cluster %s", name), tr("API server on 127.0.0.1:%d", recipes.ClusterAPIPort(spec)))
}

// onFreeWebPorts puts a new cluster's ports 80 and 443, which ServiceLB and
// Traefik answer on, on ports of this computer that are free: 8080 and
// 8443, or the next pair when another cluster has those or something else
// listens there, so the cluster starts beside it.
func (m *Model) onFreeWebPorts(u ggui.UI, spec sandbox.Spec) sandbox.Spec {
	var free func(int) bool
	if !m.Offline {
		free = loopbackPortFree
	}
	h, s := recipes.FreeWebPorts(u.Peek(m.Specs), free)
	return recipes.WithWebPorts(spec, h, s)
}

// loopbackPortFree reports whether nothing answers on a port of the
// loopback, and it can be listened on. Both are asked: where a server
// listens on every address, the loopback's port alone can still be bound.
func loopbackPortFree(port int) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if c, err := net.DialTimeout("tcp", addr, 150*time.Millisecond); err == nil {
		c.Close()
		return false
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}
