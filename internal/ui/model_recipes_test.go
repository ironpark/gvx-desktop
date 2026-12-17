package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// recipeModel is an offline model on a store of its own, drawn by a probe.
func recipeModel(t *testing.T) (*Model, *ggui.Probe, store.Store) {
	t.Helper()
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	t.Cleanup(p.Close)
	p.Frame()
	return m, p, st
}

// The load balancer is the settings' until there is a cluster, and its
// sandbox's from then on; turning it on rewrites the sandbox, keeps what
// the user changed of it, and is saved.
func TestSetServiceLBMovesTheSettingAndTheSandbox(t *testing.T) {
	m, p, st := recipeModel(t)
	// A cluster made anew has the load balancer and Traefik, unless the
	// settings say otherwise.
	if !compute(func(r ggui.Read) bool { return m.ServiceLB(r) }) || !compute(func(r ggui.Read) bool { return m.Traefik(r) }) {
		t.Fatal("off with no cluster and no setting")
	}
	ggui.RunAction(func(u ggui.UI) { m.SetServiceLB(u, false) })
	p.Frame()
	if compute(func(r ggui.Read) bool { return m.ServiceLB(r) }) || compute(func(r ggui.Read) bool { return m.Traefik(r) }) {
		t.Fatal("the setting alone did not turn the load balancer off, and Traefik with it")
	}

	spec := recipes.KubernetesNodeWith(compute(func(r ggui.Read) bool { return m.ServiceLB(r) }))
	spec.Memory = "4g"
	ggui.RunAction(func(u ggui.UI) { m.saveSpecs(u, []sandbox.Spec{spec}) })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { m.SetServiceLB(u, true) })
	p.Frame()
	saved, err := st.Sandboxes()
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved sandboxes: %v, %v", saved, err)
	}
	if !recipes.ServiceLBOf(saved[0]) || recipes.TraefikOf(saved[0]) || saved[0].Memory != "4g" || len(saved[0].Ports) != 4 {
		t.Errorf("saved %q %v %q", saved[0].Command, saved[0].Ports, saved[0].Memory)
	}
	if set, _ := st.Settings(); set.K3sNoServiceLB || !set.K3sNoTraefik {
		t.Errorf("the settings were not saved: %+v", set)
	}
	// The sandbox's command counts over the setting.
	ggui.RunAction(func(u ggui.UI) { m.UpdateSettings(u, func(s *store.Settings) { s.K3sNoServiceLB = true }) })
	if !compute(func(r ggui.Read) bool { return m.ServiceLB(r) }) {
		t.Error("the setting won over the sandbox")
	}

	// Traefik is reached through the load balancer: on brings it, and the
	// load balancer going takes Traefik.
	ggui.RunAction(func(u ggui.UI) { m.SetServiceLB(u, false) })
	ggui.RunAction(func(u ggui.UI) { m.SetTraefik(u, true) })
	p.Frame()
	saved, _ = st.Sandboxes()
	if !recipes.TraefikOf(saved[0]) || !recipes.ServiceLBOf(saved[0]) || len(saved[0].Ports) != 4 {
		t.Errorf("Traefik on: %q %v", saved[0].Command, saved[0].Ports)
	}
	ggui.RunAction(func(u ggui.UI) { m.SetServiceLB(u, false) })
	p.Frame()
	saved, _ = st.Sandboxes()
	if recipes.TraefikOf(saved[0]) || recipes.ServiceLBOf(saved[0]) || len(saved[0].Ports) != 2 {
		t.Errorf("load balancer off: %q %v", saved[0].Command, saved[0].Ports)
	}
}

// A LoadBalancer service is reached on its own port while ServiceLB runs
// and the sandbox publishes the port, and on its NodePort otherwise.
func TestLoadBalancerReach(t *testing.T) {
	SetLanguage(LangEnglish)
	svc := kubeapi.Service{Metadata: kubeapi.Meta{Namespace: "default", Name: "web"}, Spec: kubeapi.ServiceSpec{Type: "LoadBalancer", Ports: []kubeapi.ServicePort{
		{Port: 80, NodePort: 30005, Protocol: "TCP"},
		{Port: 443, NodePort: 31443},
		{Port: 5432, NodePort: 31432},
	}}}
	off := recipes.KubernetesNode()
	got := nodePortReach(svc, off)
	if len(got) != 3 || got[0] != (NodePortReach{Port: 30005, Address: "127.0.0.1:30005"}) || got[1].LB || got[1].Address != "" {
		t.Errorf("ServiceLB off: %+v", got)
	}
	on := recipes.WithServiceLB(off, true)
	got = nodePortReach(svc, on)
	if len(got) != 3 || got[0] != (NodePortReach{Port: 80, LB: true, Address: "127.0.0.1:8080"}) ||
		got[1] != (NodePortReach{Port: 443, LB: true, Address: "127.0.0.1:8443"}) {
		t.Fatalf("ServiceLB on: %+v", got)
	}
	if got[0].URL() != "http://127.0.0.1:8080" || got[1].URL() != "https://127.0.0.1:8443" {
		t.Errorf("urls %s %s", got[0].URL(), got[1].URL())
	}
	if !got[2].LB || got[2].Port != 5432 || got[2].Address != "" ||
		got[2].Why != "ServiceLB takes port 5432 on the node, and the Kubernetes sandbox does not publish it. Add it to the sandbox's ports in its settings, or forward a port." {
		t.Errorf("an unpublished port: %+v", got[2])
	}
	// A NodePort the sandbox publishes still reaches it when the port does not.
	svc.Spec.Ports[2].NodePort = 30010
	if got := nodePortReach(svc, on); got[2] != (NodePortReach{Port: 30010, Address: "127.0.0.1:30010"}) {
		t.Errorf("through the NodePort: %+v", got[2])
	}
	// A NodePort service is the same with ServiceLB on.
	svc.Spec.Type = "NodePort"
	if got := nodePortReach(svc, on); got[0] != (NodePortReach{Port: 30005, Address: "127.0.0.1:30005"}) {
		t.Errorf("a NodePort service: %+v", got[0])
	}
}

func TestRegistryRef(t *testing.T) {
	for _, c := range []struct{ repo, tag, want string }{
		{"app", "dev", "host.docker.internal:5001/app:dev"},
		{"acme/app", "1.0", "host.docker.internal:5001/acme/app:1.0"},
		{"ghcr.io/acme/api", "dev", "host.docker.internal:5001/acme/api:dev"},
		{"localhost:5001/app", "dev", "host.docker.internal:5001/app:dev"},
		{"host.docker.internal:5001/app", "dev", "host.docker.internal:5001/app:dev"},
		{"localhost/app", "x", "host.docker.internal:5001/app:x"},
	} {
		if got := RegistryRef(DockerImageRow{Repository: c.repo, Tag: c.tag}); got != c.want {
			t.Errorf("%s:%s -> %s", c.repo, c.tag, got)
		}
	}
}

// Recipe sandboxes saved by an earlier version start with the registry's
// flags from then on, kept as the user had them otherwise; the Docker Engine
// recipe's sandbox, which the app runs no more, becomes a sandbox of the
// user's own with everything it had. The store is written once.
func TestOldRecipesAreUpgradedAtLoad(t *testing.T) {
	dir := t.TempDir()
	st := store.Store{Dir: dir}
	engine := dindSandbox()
	engine.Recipe, engine.Memory = recipes.Docker, "6g"
	engine.Ports = append([]string{"unix:~/.gvx/engine/dockerd.sock:2375"}, engine.Ports...)
	retired := engine.Clone()
	retired.Recipe = ""
	k3s := recipes.KubernetesNode()
	k3s.Command = "server --disable=traefik,servicelb --write-kubeconfig=/output/kubeconfig.yaml --write-kubeconfig-mode=644"
	web := sandbox.Spec{ID: "w", Name: "web", Image: "nginx", Command: "nginx -g 'daemon off;'", CreatedAt: k3s.CreatedAt.Add(time.Second)}
	if err := st.SaveSandboxes([]sandbox.Spec{engine, k3s, web}); err != nil {
		t.Fatal(err)
	}
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()
	saved, _ := st.Sandboxes()
	if len(saved) != 3 || !saved[0].Equal(retired) ||
		!strings.HasSuffix(saved[1].Command, " --private-registry=/output/registries.yaml") || recipes.ServiceLBOf(saved[1]) ||
		!saved[2].Equal(web) {
		t.Errorf("saved %+v", saved)
	}
	if got := snapshot(m.Specs); len(got) != 3 || !got[0].Equal(saved[0]) {
		t.Errorf("the model has %+v", got)
	}
	// It is listed with the user's sandboxes, and is no engine of the app's.
	if got := sandboxScope(saved[0]); got != ScopeStandalone {
		t.Errorf("listed under %q", got)
	}
	if got := snapshot(m.ContainersAccess); got != ContainersOpen {
		t.Errorf("containers %v with the old engine stopped", got)
	}
}

// With the built-in local registry turned off, pushing offers a one-click
// confirmation to enable it and push; in Auto mode it pushes without
// confirmation; dangling images are ignored.
func TestPushOffersTheRegistry(t *testing.T) {
	m, p, st := recipeModel(t)
	SetLanguage(LangEnglish) // the model speaks the system's

	var mu sync.Mutex
	var pushCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/tag"):
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/push"):
			mu.Lock()
			pushCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"Pushed"}` + "\n"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	m.dockerBackend = "tcp://" + strings.TrimPrefix(srv.URL, "http://")

	waitPushes := func(want int) {
		t.Helper()
		settle(t, p, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return pushCalls >= want
		}, "mock docker push")
	}

	img := DockerImageRow{ID: "sha256:1", Repository: "app", Tag: "dev"}

	// Mode Off: offers to enable local registry and push.
	ggui.RunAction(func(u ggui.UI) { m.SetLocalRegistryMode(u, store.LocalRegistryOff) })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { m.PushToRegistry(u, img) })
	if !snapshot(m.ConfirmOpen) || snapshot(m.ConfirmTitle) != "Enable local registry?" {
		t.Fatalf("asked %q, want Enable local registry?", snapshot(m.ConfirmTitle))
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	ggui.RunAction(func(u ggui.UI) { m.RunConfirmed(u) })
	waitPushes(1)
	if saved, _ := st.Settings(); saved.LocalRegistryMode() != store.LocalRegistryAuto {
		t.Fatalf("saved LocalRegistry = %q, want auto", saved.LocalRegistry)
	}

	// Mode Auto: pushes immediately without confirmation.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	ggui.RunAction(func(u ggui.UI) { m.PushToRegistry(u, img) })
	if snapshot(m.ConfirmOpen) {
		t.Fatalf("Auto mode unexpectedly asked %q", snapshot(m.ConfirmTitle))
	}
	waitPushes(2)

	// A dangling image has nothing to push.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ConfirmOpen, false) })
	ggui.RunAction(func(u ggui.UI) {
		m.PushToRegistry(u, DockerImageRow{ID: "sha256:2", Repository: "<none>", Tag: "<none>", Dangling: true})
	})
	if snapshot(m.ConfirmOpen) {
		t.Error("a dangling image was offered a push")
	}
	mu.Lock()
	gotPushes := pushCalls
	mu.Unlock()
	if gotPushes != 2 {
		t.Errorf("dangling image triggered push: count=%d, want 2", gotPushes)
	}
}
