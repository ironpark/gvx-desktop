package ui

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/mcpserver"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// ---- Local HTTPS reverse proxy (*.localhost) ----------------------------

// LocalProxyState describes the runtime status and active routes of GVX
// Desktop's Labs *.localhost HTTP/HTTPS reverse proxy.
type LocalProxyState struct {
	Enabled   bool
	Running   bool
	HTTPAddr  string
	HTTPSAddr string
	HTTPPort  int
	HTTPSPort int
	CAPath    string
	Routes    []localproxy.Route
	Err       string
}

// Equal makes LocalProxyState comparable for ggui signals.
func (s LocalProxyState) Equal(o LocalProxyState) bool {
	return s.Enabled == o.Enabled &&
		s.Running == o.Running &&
		s.HTTPAddr == o.HTTPAddr &&
		s.HTTPSAddr == o.HTTPSAddr &&
		s.HTTPPort == o.HTTPPort &&
		s.HTTPSPort == o.HTTPSPort &&
		s.CAPath == o.CAPath &&
		s.Err == o.Err &&
		slices.EqualFunc(s.Routes, o.Routes, localproxy.Route.Equal)
}

var preferredWebPorts = []int{80, 443, 8080, 3000, 8000, 5173, 5000, 8443, 9000}

func webPortRank(port int) int {
	if i := slices.Index(preferredWebPorts, port); i >= 0 {
		return i
	}
	return len(preferredWebPorts)
}

func normalizeLoopbackTarget(raw string) (target string, hostPort int, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, `\`) {
		return "", 0, false
	}
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil || portStr == "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(portStr)
	if err != nil || n <= 0 || n > 65535 {
		return "", 0, false
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "*" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, portStr), n, true
}

// deriveLocalProxyRoutes builds the deterministic *.localhost route table from
// running user sandboxes, running Docker containers (including Compose
// services), and active Kubernetes port forwards.
func deriveLocalProxyRoutes(rows []Row, containers []dockerapi.Container, forwards []PortForward) []localproxy.Route {
	taken := make(map[string]bool)
	out := make([]localproxy.Route, 0)
	addRoute := func(rt localproxy.Route) bool {
		if rt.Host == "" || rt.Target == "" || taken[rt.Host] {
			return false
		}
		taken[rt.Host] = true
		out = append(out, rt)
		return true
	}

	// 1. Running user sandboxes (excluding built-in engine/recipe sandboxes).
	type sandboxPort struct {
		target   string
		hostPort int
		guest    int
	}
	for _, r := range rows {
		if r.State.Status != sandbox.Running && r.State.Status != sandbox.Starting {
			continue
		}
		switch r.Spec.Recipe {
		case recipes.Kubernetes, recipes.Registry:
			continue
		}
		var ports []sandboxPort
		seenPort := make(map[string]bool)
		for _, p := range r.State.Ports {
			if p.Proto != "" && !strings.EqualFold(p.Proto, "tcp") {
				continue
			}
			target, hostPort, ok := normalizeLoopbackTarget(p.Host)
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s|%d", target, p.Guest)
			if seenPort[key] {
				continue
			}
			seenPort[key] = true
			ports = append(ports, sandboxPort{target: target, hostPort: hostPort, guest: p.Guest})
		}
		if len(ports) == 0 {
			continue
		}
		slices.SortFunc(ports, func(a, b sandboxPort) int {
			return cmp.Or(
				cmp.Compare(webPortRank(a.guest), webPortRank(b.guest)),
				cmp.Compare(a.guest, b.guest),
				cmp.Compare(a.hostPort, b.hostPort),
				strings.Compare(a.target, b.target),
			)
		})
		for i, p := range ports {
			var host string
			if i == 0 {
				host = localproxy.BuildHost(r.Spec.Name)
			} else {
				portNum := p.guest
				if portNum <= 0 {
					portNum = p.hostPort
				}
				host = localproxy.BuildHost(fmt.Sprintf("%s-%d", r.Spec.Name, portNum))
			}
			addRoute(localproxy.Route{
				Host:      host,
				Target:    p.target,
				Kind:      "sandbox",
				Name:      r.Spec.Name,
				GuestPort: p.guest,
			})
		}
	}

	// 2. Running Docker containers (standalone & Compose).
	type containerPort struct {
		publicPort  int
		privatePort int
	}
	for _, c := range containers {
		if !strings.EqualFold(c.State, "running") {
			continue
		}
		var ports []containerPort
		seenPort := make(map[[2]int]bool)
		for _, p := range c.Ports {
			if p.PublicPort <= 0 {
				continue
			}
			if p.Type != "" && !strings.EqualFold(p.Type, "tcp") {
				continue
			}
			key := [2]int{p.PublicPort, p.PrivatePort}
			if seenPort[key] {
				continue
			}
			seenPort[key] = true
			ports = append(ports, containerPort{publicPort: p.PublicPort, privatePort: p.PrivatePort})
		}
		if len(ports) == 0 {
			continue
		}
		slices.SortFunc(ports, func(a, b containerPort) int {
			return cmp.Or(
				cmp.Compare(webPortRank(a.privatePort), webPortRank(b.privatePort)),
				cmp.Compare(a.privatePort, b.privatePort),
				cmp.Compare(a.publicPort, b.publicPort),
			)
		})
		proj, svc := strings.TrimSpace(c.Project()), strings.TrimSpace(c.Service())
		ctrName := c.Name()
		for i, p := range ports {
			var host string
			if proj != "" && svc != "" {
				if i == 0 {
					host = localproxy.BuildHost(svc, proj)
				} else {
					portNum := p.privatePort
					if portNum <= 0 {
						portNum = p.publicPort
					}
					host = localproxy.BuildHost(fmt.Sprintf("%s-%d", svc, portNum), proj)
				}
			} else {
				if i == 0 {
					host = localproxy.BuildHost(ctrName)
				} else {
					portNum := p.privatePort
					if portNum <= 0 {
						portNum = p.publicPort
					}
					host = localproxy.BuildHost(fmt.Sprintf("%s-%d", ctrName, portNum))
				}
			}
			addRoute(localproxy.Route{
				Host:      host,
				Target:    fmt.Sprintf("127.0.0.1:%d", p.publicPort),
				Kind:      "container",
				Name:      ctrName,
				GuestPort: p.privatePort,
			})
		}
	}

	// 3. Active Kubernetes port forwards.
	for _, f := range forwards {
		if f.Local <= 0 {
			continue
		}
		var base, name string
		if f.Target.Service != "" {
			base = f.Target.Service
			name = "svc/" + f.Target.Service
		} else if f.Target.Pod != "" {
			base = f.Target.Pod
			name = "pod/" + f.Target.Pod
		} else {
			continue
		}
		host := localproxy.BuildHost(base, "k8s")
		if taken[host] && f.Target.Port > 0 {
			host = localproxy.BuildHost(fmt.Sprintf("%s-%d", base, f.Target.Port), "k8s")
		}
		if taken[host] {
			host = localproxy.BuildHost(fmt.Sprintf("%s-%d", base, f.Local), "k8s")
		}
		addRoute(localproxy.Route{
			Host:      host,
			Target:    f.Address(),
			Kind:      "k8s",
			Name:      name,
			GuestPort: f.Target.Port,
		})
	}

	slices.SortFunc(out, func(a, b localproxy.Route) int {
		return strings.Compare(a.Host, b.Host)
	})
	return out
}

func localProxyHTTPSURLFor(running bool, httpsPort int, routes []localproxy.Route, kind, name string) string {
	if !running || name == "" {
		return ""
	}
	for _, rt := range routes {
		if rt.Kind == kind && rt.Name == name {
			return localproxy.FormatURL("https", rt.Host, httpsPort)
		}
	}
	return ""
}

// LocalProxyURLFor returns the active https://*.localhost URL for the given
// resource kind ("sandbox", "container", "k8s") and name, or "" when the local
// proxy is not running or has no matching route. Call from the UI thread.
func (m *Model) LocalProxyURLFor(kind, name string) string {
	st := snapshot(m.LocalProxy)
	return localProxyHTTPSURLFor(st.Running, st.HTTPSPort, st.Routes, kind, name)
}

// followLocalProxy watches Settings, sandboxes, containers, and port forwards
// to keep the Labs *.localhost reverse proxy running and its routes synced.
func (m *Model) followLocalProxy() {
	m.effect(func(r ggui.Read) ggui.Cleanup {
		set := r.Get(m.Settings)
		rows := r.Get(m.Rows)
		ctrs := r.Get(m.DockerContainers).Items
		fwds := r.Get(m.Forwards)
		_ = r.Get(m.Services)
		_ = r.Get(m.ActiveCluster)
		ggui.RunAction(func(u ggui.UI) { m.syncLocalProxyWith(u, set, rows, ctrs, fwds, false) })
		return nil
	})
}

func (m *Model) syncLocalProxy(u ggui.UI, forceRetry bool) {
	m.syncLocalProxyWith(u,
		u.Peek(m.Settings),
		u.Peek(m.Rows),
		u.Peek(m.DockerContainers).Items,
		u.Peek(m.Forwards),
		forceRetry,
	)
}

func (m *Model) syncLocalProxyWith(u ggui.UI, set store.Settings, rows []Row, containers []dockerapi.Container, forwards []PortForward, forceRetry bool) {
	wantRunning := set.LocalProxy
	cfgHTTP := set.LocalProxyHTTPPortOrDefault()
	cfgHTTPS := set.LocalProxyHTTPSPortOrDefault()
	routes := deriveLocalProxyRoutes(rows, containers, forwards)
	extraRoutes := append(m.extensionLocalProxyRoutes(), m.kubeLocalProxyRoutes(u)...)
	if len(extraRoutes) > 0 {
		taken := make(map[string]bool, len(routes))
		for _, rt := range routes {
			taken[rt.Host] = true
		}
		for _, rt := range extraRoutes {
			if rt.Host == "" || rt.Target == "" || taken[rt.Host] {
				continue
			}
			taken[rt.Host] = true
			routes = append(routes, rt)
		}
		slices.SortFunc(routes, func(a, b localproxy.Route) int {
			return strings.Compare(a.Host, b.Host)
		})
	}

	caPath := ""
	if m.dataDir != "" {
		caPath = filepath.Join(m.dataDir, "localproxy", "ca.crt")
	}

	m.localProxyMu.Lock()
	wasWant := m.localProxyWant
	m.localProxyWant = wantRunning
	srv := m.localProxy
	m.localProxyRoutes = slices.Clone(routes)
	if m.LocalRoutes != nil {
		shown := slices.Clone(routes)
		m.post(func(u ggui.UI) { u.Set(m.LocalRoutes, shown) })
	}
	boundHTTP := m.localProxyBoundHTTP
	boundHTTPS := m.localProxyBoundHTTPS
	inFlight := m.localProxyInFlight
	m.localProxyMu.Unlock()

	if srv != nil && srv.CAPath() != "" {
		caPath = srv.CAPath()
	}

	portsChanged := srv != nil && (boundHTTP != cfgHTTP || boundHTTPS != cfgHTTPS)

	u.Update(m.LocalProxy, func(st LocalProxyState) LocalProxyState {
		st.Enabled = wantRunning
		st.Routes = slices.Clone(routes)
		if !st.Running {
			st.HTTPPort = cfgHTTP
			st.HTTPSPort = cfgHTTPS
		}
		if st.CAPath == "" {
			st.CAPath = caPath
		}
		if !wantRunning || forceRetry || portsChanged || (!wasWant && wantRunning) {
			st.Err = ""
		}
		return st
	})

	if m.Offline || m.quitting || m.dataDir == "" {
		return
	}

	running := srv != nil && srv.Running()
	if wantRunning {
		if running && !portsChanged && inFlight != "stop" {
			srv.SetRoutes(routes)
			httpAddr, httpsAddr := srv.HTTPAddr(), srv.HTTPSAddr()
			httpPort, httpsPort := srv.HTTPPort(), srv.HTTPSPort()
			ca := srv.CAPath()
			srvRoutes := srv.Routes()
			u.Update(m.LocalProxy, func(st LocalProxyState) LocalProxyState {
				st.Enabled = true
				st.Running = true
				st.HTTPAddr = httpAddr
				st.HTTPSAddr = httpsAddr
				st.HTTPPort = httpPort
				st.HTTPSPort = httpsPort
				st.CAPath = ca
				st.Routes = srvRoutes
				st.Err = ""
				return st
			})
			return
		}
		if inFlight == "start" && !forceRetry && !portsChanged {
			if srv != nil {
				srv.SetRoutes(routes)
			}
			return
		}
		if !forceRetry && !portsChanged && wasWant && u.Peek(m.LocalProxy).Err != "" {
			return
		}
		m.reconcileLocalProxy(true, cfgHTTP, cfgHTTPS, "start")
		return
	}

	if !running && inFlight != "start" {
		u.Update(m.LocalProxy, func(st LocalProxyState) LocalProxyState {
			st.Enabled = false
			st.Running = false
			st.HTTPAddr = ""
			st.HTTPSAddr = ""
			st.HTTPPort = cfgHTTP
			st.HTTPSPort = cfgHTTPS
			st.Err = ""
			return st
		})
		return
	}
	if inFlight == "stop" {
		return
	}
	m.reconcileLocalProxy(false, cfgHTTP, cfgHTTPS, "stop")
}

func (m *Model) reconcileLocalProxy(want bool, cfgHTTP, cfgHTTPS int, op string) {
	m.localProxyMu.Lock()
	m.localProxyDesired = want
	m.localProxyWantHTTP = cfgHTTP
	m.localProxyWantHTTPS = cfgHTTPS
	m.localProxySyncGen++
	gen := m.localProxySyncGen
	m.localProxyInFlight = op
	m.localProxyMu.Unlock()

	var (
		runningAfter   bool
		httpAddrAfter  string
		httpsAddrAfter string
		httpPortAfter  int
		httpsPortAfter int
		caPathAfter    string
		routesAfter    []localproxy.Route
	)

	m.async(func(context.Context) error {
		m.localProxyOpMu.Lock()
		defer m.localProxyOpMu.Unlock()

		m.localProxyMu.Lock()
		desired := m.localProxyDesired && !m.localProxyClosed
		wantHTTP := m.localProxyWantHTTP
		wantHTTPS := m.localProxyWantHTTPS
		routesCopy := slices.Clone(m.localProxyRoutes)
		srv := m.localProxy
		boundHTTP := m.localProxyBoundHTTP
		boundHTTPS := m.localProxyBoundHTTPS
		m.localProxyMu.Unlock()

		if !desired {
			if srv != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				err := srv.Stop(ctx)
				cancel()
				runningAfter = srv.Running()
				httpAddrAfter = srv.HTTPAddr()
				httpsAddrAfter = srv.HTTPSAddr()
				httpPortAfter = wantHTTP
				httpsPortAfter = wantHTTPS
				caPathAfter = srv.CAPath()
				routesAfter = routesCopy
				return err
			}
			httpPortAfter = wantHTTP
			httpsPortAfter = wantHTTPS
			routesAfter = routesCopy
			return nil
		}

		needNew := srv == nil || boundHTTP != wantHTTP || boundHTTPS != wantHTTPS
		if needNew {
			if srv != nil && srv.Running() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = srv.Stop(ctx)
				cancel()
			}
			bindHTTP, bindHTTPS := wantHTTP, wantHTTPS
			if m.localProxyTestPorts {
				bindHTTP, bindHTTPS = -1, -1
			}
			srv = localproxy.New(localproxy.Config{
				Dir:       filepath.Join(m.dataDir, "localproxy"),
				HTTPPort:  bindHTTP,
				HTTPSPort: bindHTTPS,
			})
			m.localProxyMu.Lock()
			m.localProxy = srv
			m.localProxyBoundHTTP = wantHTTP
			m.localProxyBoundHTTPS = wantHTTPS
			routesCopy = slices.Clone(m.localProxyRoutes)
			m.localProxyMu.Unlock()
		}

		srv.SetRoutes(routesCopy)
		err := srv.Start()
		runningAfter = srv.Running()
		if runningAfter {
			// Re-apply the latest routes in case syncLocalProxyWith updated
			// m.localProxyRoutes while srv was being created or started.
			m.localProxyMu.Lock()
			latestRoutes := slices.Clone(m.localProxyRoutes)
			m.localProxyMu.Unlock()
			srv.SetRoutes(latestRoutes)
		}
		httpAddrAfter = srv.HTTPAddr()
		httpsAddrAfter = srv.HTTPSAddr()
		if runningAfter {
			httpPortAfter = srv.HTTPPort()
			httpsPortAfter = srv.HTTPSPort()
		} else {
			httpPortAfter = wantHTTP
			httpsPortAfter = wantHTTPS
		}
		caPathAfter = srv.CAPath()
		routesAfter = srv.Routes()
		return err
	}, func(u ggui.UI, err error) {
		m.localProxyMu.Lock()
		stale := m.localProxySyncGen != gen
		if !stale {
			m.localProxyInFlight = ""
		}
		latestRoutes := slices.Clone(m.localProxyRoutes)
		srv := m.localProxy
		m.localProxyMu.Unlock()
		if stale || m.quitting {
			return
		}
		if runningAfter && srv != nil && !slices.EqualFunc(routesAfter, latestRoutes, localproxy.Route.Equal) {
			srv.SetRoutes(latestRoutes)
			routesAfter = srv.Routes()
		}
		u.Update(m.LocalProxy, func(st LocalProxyState) LocalProxyState {
			st.Running = runningAfter
			st.HTTPAddr = httpAddrAfter
			st.HTTPSAddr = httpsAddrAfter
			st.HTTPPort = httpPortAfter
			st.HTTPSPort = httpsPortAfter
			if caPathAfter != "" {
				st.CAPath = caPathAfter
			}
			if runningAfter {
				st.Routes = routesAfter
			}
			if err != nil {
				st.Err = err.Error()
			} else {
				st.Err = ""
			}
			return st
		})
	})
}

// SetLocalProxy enables or disables the Labs *.localhost reverse proxy.
func (m *Model) SetLocalProxy(u ggui.UI, enabled bool) {
	if u.Peek(m.Settings).LocalProxy != enabled {
		m.UpdateSettings(u, func(s *store.Settings) {
			s.LocalProxy = enabled
		})
	}
	m.syncLocalProxy(u, false)
}

// SetLocalProxyPorts updates the configured HTTP and HTTPS loopback ports for
// the local reverse proxy and restarts it immediately if running.
func (m *Model) SetLocalProxyPorts(u ggui.UI, httpPort, httpsPort int) {
	if httpPort < 1 || httpPort > 65535 || httpsPort < 1 || httpsPort > 65535 || httpPort == httpsPort {
		return
	}
	cur := u.Peek(m.Settings)
	if cur.LocalProxyHTTPPortOrDefault() == httpPort && cur.LocalProxyHTTPSPortOrDefault() == httpsPort {
		return
	}
	m.UpdateSettings(u, func(s *store.Settings) {
		s.LocalProxyHTTPPort = httpPort
		s.LocalProxyHTTPSPort = httpsPort
	})
	m.syncLocalProxy(u, false)
}

// RetryLocalProxy clears the last local proxy error and retries starting it.
func (m *Model) RetryLocalProxy(u ggui.UI) {
	m.syncLocalProxy(u, true)
}

// CloseLocalProxy stops the local proxy cleanly on shutdown.
func (m *Model) CloseLocalProxy() {
	m.localProxyMu.Lock()
	m.localProxyClosed = true
	m.localProxyDesired = false
	m.localProxyMu.Unlock()

	m.localProxyOpMu.Lock()
	defer m.localProxyOpMu.Unlock()
	m.localProxyMu.Lock()
	srv := m.localProxy
	m.localProxyMu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Stop(ctx)
}

// ---- Built-in AI Agent MCP server ---------------------------------------

// MCPServerState describes the runtime status and live tool call metrics of
// GVX Desktop's Labs built-in Streamable HTTP MCP server.
type MCPServerState struct {
	Enabled      bool
	Running      bool
	Addr         string
	EndpointURL  string
	Token        string
	Port         int
	CallCount    int64
	LastTool     string
	LastCalledAt time.Time
	LastErr      string
	Err          string
}

// Equal makes MCPServerState comparable for ggui signals.
func (s MCPServerState) Equal(o MCPServerState) bool {
	return s.Enabled == o.Enabled &&
		s.Running == o.Running &&
		s.Addr == o.Addr &&
		s.EndpointURL == o.EndpointURL &&
		s.Token == o.Token &&
		s.Port == o.Port &&
		s.CallCount == o.CallCount &&
		s.LastTool == o.LastTool &&
		s.LastCalledAt.Equal(o.LastCalledAt) &&
		s.LastErr == o.LastErr &&
		s.Err == o.Err
}

// mcpSnapshot is a thread-safe copy of UI state maintained on the UI goroutine
// and read by MCP HTTP request handlers without ever touching ggui signals off
// the UI thread.
type mcpSnapshot struct {
	specs          []sandbox.Spec
	states         map[string]sandbox.State
	containers     []dockerapi.Container
	containersOpen bool
	dockerHost     string
	stopTimeout    time.Duration
	proxyRunning   bool
	proxyHTTPPort  int
	proxyHTTPSPort int
	proxyRoutes    []localproxy.Route
	cachedImages   []rungv.Image
	offline        bool
}

func (m *Model) refreshMCPSnapshot(u ggui.UI) {
	specs := u.Peek(m.Specs)
	states := u.Peek(m.States)
	ctrs := u.Peek(m.DockerContainers).Items
	containersOpen := u.Peek(m.ContainersOpen)
	proxy := u.Peek(m.LocalProxy)
	set := u.Peek(m.Settings)
	imgs := u.Peek(m.Images).Items
	dockerHost := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })

	m.storeMCPSnapshot(specs, states, ctrs, containersOpen, dockerHost, set, proxy, imgs)
}

func (m *Model) storeMCPSnapshot(
	specs []sandbox.Spec,
	states map[string]sandbox.State,
	containers []dockerapi.Container,
	containersOpen bool,
	dockerHost string,
	set store.Settings,
	proxy LocalProxyState,
	cachedImages []rungv.Image,
) {
	specsCopy := make([]sandbox.Spec, len(specs))
	for i, s := range specs {
		specsCopy[i] = s.Clone()
	}
	statesCopy := maps.Clone(states)
	if statesCopy == nil {
		statesCopy = map[string]sandbox.State{}
	}
	timeout := time.Duration(set.StopTimeout) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	snap := mcpSnapshot{
		specs:          specsCopy,
		states:         statesCopy,
		containers:     slices.Clone(containers),
		containersOpen: containersOpen,
		dockerHost:     dockerHost,
		stopTimeout:    timeout,
		proxyRunning:   proxy.Running,
		proxyHTTPPort:  proxy.HTTPPort,
		proxyHTTPSPort: proxy.HTTPSPort,
		proxyRoutes:    slices.Clone(proxy.Routes),
		cachedImages:   slices.Clone(cachedImages),
		offline:        m.Offline,
	}
	m.mcpSnapMu.Lock()
	m.mcpSnap = snap
	m.mcpSnapMu.Unlock()
}

func (m *Model) snapshotMCP() mcpSnapshot {
	m.mcpSnapMu.RLock()
	defer m.mcpSnapMu.RUnlock()
	return m.mcpSnap
}

// callUI executes fn on the UI goroutine via m.post and waits for its result
// or context cancellation. Used by MCP HTTP handlers for safe UI mutations.
func (m *Model) callUI(ctx context.Context, fn func(ggui.UI) error) error {
	if m.host == nil {
		return errors.New("desktop UI host is not attached")
	}
	done := make(chan error, 1)
	m.post(func(u ggui.UI) {
		if m.quitting {
			done <- errors.New("GVX Desktop is shutting down")
			return
		}
		done <- fn(u)
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// followMCPServer maintains the thread-safe MCP state snapshot on the UI
// goroutine and watches Settings.MCPServer / Settings.MCPPort to start, stop,
// or restart the built-in MCP server.
func (m *Model) followMCPServer() {
	m.effect(func(r ggui.Read) ggui.Cleanup {
		specs := r.Get(m.Specs)
		states := r.Get(m.States)
		ctrs := r.Get(m.DockerContainers).Items
		containersOpen := r.Get(m.ContainersOpen)
		proxy := r.Get(m.LocalProxy)
		_ = r.Get(m.DockerEndpoint)
		set := r.Get(m.Settings)
		imgs := r.Get(m.Images).Items
		m.storeMCPSnapshot(specs, states, ctrs, containersOpen, m.dockerBackendHost(r), set, proxy, imgs)
		return nil
	})
	m.effect(func(r ggui.Read) ggui.Cleanup {
		set := r.Get(m.Settings)
		ggui.RunAction(func(u ggui.UI) { m.syncMCPServerWith(u, set, false) })
		return nil
	})
}

func (m *Model) syncMCPServer(u ggui.UI, forceRetry bool) {
	m.syncMCPServerWith(u, u.Peek(m.Settings), forceRetry)
}

func (m *Model) syncMCPServerWith(u ggui.UI, set store.Settings, forceRetry bool) {
	wantRunning := set.MCPServer
	cfgPort := set.MCPPortOrDefault()

	wasWant := m.mcpWant
	m.mcpWant = wantRunning

	m.mcpMu.Lock()
	srv := m.mcpSrv
	boundPort := m.mcpBoundPort
	m.mcpMu.Unlock()

	portChanged := srv != nil && boundPort != cfgPort

	u.Update(m.MCPServer, func(st MCPServerState) MCPServerState {
		st.Enabled = wantRunning
		if !st.Running {
			st.Port = cfgPort
		}
		if !wantRunning || forceRetry || portChanged || (!wasWant && wantRunning) {
			st.Err = ""
		}
		return st
	})

	if m.Offline || m.quitting {
		return
	}

	running := srv != nil && srv.Running()
	m.mcpMu.Lock()
	inFlight := m.mcpInFlight
	m.mcpMu.Unlock()
	if wantRunning {
		if running && !portChanged && inFlight != "stop" {
			addr := srv.Addr()
			ep := srv.EndpointURL()
			port := srv.Port()
			stats := srv.Stats()
			u.Update(m.MCPServer, func(st MCPServerState) MCPServerState {
				st.Enabled = true
				st.Running = true
				st.Addr = addr
				st.EndpointURL = ep
				st.Port = port
				st.CallCount = stats.CallCount
				st.LastTool = stats.LastTool
				st.LastCalledAt = stats.LastCalledAt
				st.LastErr = stats.LastErr
				st.Err = ""
				return st
			})
			return
		}
		if inFlight == "start" && !forceRetry && !portChanged {
			return
		}
		if !forceRetry && !portChanged && wasWant && u.Peek(m.MCPServer).Err != "" {
			return
		}
		m.reconcileMCPServer(true, cfgPort, "start")
		return
	}

	if !running && inFlight != "start" {
		u.Update(m.MCPServer, func(st MCPServerState) MCPServerState {
			st.Enabled = false
			st.Running = false
			st.Addr = ""
			st.EndpointURL = ""
			st.Port = cfgPort
			st.Err = ""
			return st
		})
		return
	}
	if inFlight == "stop" {
		return
	}
	m.reconcileMCPServer(false, cfgPort, "stop")
}

func (m *Model) reconcileMCPServer(want bool, cfgPort int, op string) {
	m.mcpMu.Lock()
	m.mcpDesired = want
	m.mcpWantPort = cfgPort
	m.mcpSyncGen++
	gen := m.mcpSyncGen
	m.mcpInFlight = op
	m.mcpMu.Unlock()

	var (
		runningAfter bool
		addrAfter    string
		epAfter      string
		tokenAfter   string
		portAfter    int
		statsAfter   mcpserver.Stats
	)

	m.async(func(context.Context) error {
		m.mcpOpMu.Lock()
		defer m.mcpOpMu.Unlock()

		m.mcpMu.Lock()
		desired := m.mcpDesired && !m.mcpClosed
		wantPort := m.mcpWantPort
		srv := m.mcpSrv
		boundPort := m.mcpBoundPort
		m.mcpMu.Unlock()

		if !desired {
			if srv != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				err := srv.Stop(ctx)
				cancel()
				runningAfter = srv.Running()
				addrAfter = srv.Addr()
				if runningAfter {
					epAfter = srv.EndpointURL()
					portAfter = srv.Port()
				} else {
					portAfter = wantPort
				}
				statsAfter = srv.Stats()
				return err
			}
			portAfter = wantPort
			return nil
		}

		needNew := srv == nil || boundPort != wantPort
		if needNew {
			if srv != nil && srv.Running() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = srv.Stop(ctx)
				cancel()
			}
			bindPort := wantPort
			if m.mcpTestPort < 0 {
				bindPort = -1
			}
			var token string
			if m.dataDir != "" {
				tok, tokErr := mcpserver.LoadOrCreateToken(m.dataDir)
				if tokErr != nil {
					portAfter = wantPort
					return tokErr
				}
				token = tok
			}
			srv = mcpserver.New(mcpserver.Config{
				Port:    bindPort,
				Version: AppVersion,
				Token:   token,
				Backend: &modelMCPBackend{m: m},
				OnActivity: func(stats mcpserver.Stats) {
					m.post(func(u ggui.UI) {
						if m.quitting {
							return
						}
						u.Update(m.MCPServer, func(st MCPServerState) MCPServerState {
							st.CallCount = stats.CallCount
							st.LastTool = stats.LastTool
							st.LastCalledAt = stats.LastCalledAt
							st.LastErr = stats.LastErr
							return st
						})
					})
				},
			})
			m.mcpMu.Lock()
			m.mcpSrv = srv
			m.mcpBoundPort = wantPort
			m.mcpMu.Unlock()
		}

		err := srv.Start()
		runningAfter = srv.Running()
		addrAfter = srv.Addr()
		tokenAfter = srv.Token()
		if runningAfter {
			epAfter = srv.EndpointURL()
			portAfter = srv.Port()
		} else {
			portAfter = wantPort
		}
		statsAfter = srv.Stats()
		return err
	}, func(u ggui.UI, err error) {
		m.mcpMu.Lock()
		stale := m.mcpSyncGen != gen
		if !stale {
			m.mcpInFlight = ""
		}
		m.mcpMu.Unlock()
		if stale || m.quitting {
			return
		}
		u.Update(m.MCPServer, func(st MCPServerState) MCPServerState {
			st.Running = runningAfter
			st.Addr = addrAfter
			st.EndpointURL = epAfter
			st.Token = tokenAfter
			st.Port = portAfter
			st.CallCount = statsAfter.CallCount
			st.LastTool = statsAfter.LastTool
			st.LastCalledAt = statsAfter.LastCalledAt
			st.LastErr = statsAfter.LastErr
			if err != nil {
				st.Err = err.Error()
			} else {
				st.Err = ""
			}
			return st
		})
	})
}

// SetMCPServer enables or disables the Labs built-in MCP server.
func (m *Model) SetMCPServer(u ggui.UI, enabled bool) {
	if u.Peek(m.Settings).MCPServer != enabled {
		m.UpdateSettings(u, func(s *store.Settings) {
			s.MCPServer = enabled
		})
	}
	m.syncMCPServer(u, false)
}

// SetMCPPort updates the configured MCP server loopback port and restarts the
// server immediately if running.
func (m *Model) SetMCPPort(u ggui.UI, port int) {
	if port < 1 || port > 65535 {
		return
	}
	if u.Peek(m.Settings).MCPPortOrDefault() == port {
		return
	}
	m.UpdateSettings(u, func(s *store.Settings) {
		s.MCPPort = port
	})
	m.syncMCPServer(u, false)
}

// RetryMCPServer clears the last MCP server error and retries starting it.
func (m *Model) RetryMCPServer(u ggui.UI) {
	m.syncMCPServer(u, true)
}

// CloseMCPServer stops the built-in MCP server cleanly on shutdown.
func (m *Model) CloseMCPServer() {
	m.mcpMu.Lock()
	m.mcpClosed = true
	m.mcpDesired = false
	m.mcpMu.Unlock()

	m.mcpOpMu.Lock()
	defer m.mcpOpMu.Unlock()
	m.mcpMu.Lock()
	srv := m.mcpSrv
	m.mcpMu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Stop(ctx)
}

// ---- MCP Backend implementation -----------------------------------------

type modelMCPBackend struct {
	m *Model
}

var _ mcpserver.Backend = (*modelMCPBackend)(nil)

func resolveSandboxSpec(specs []sandbox.Spec, target string) (sandbox.Spec, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return sandbox.Spec{}, errors.New("sandbox target is required")
	}
	for _, s := range specs {
		if s.ID == target {
			return s, nil
		}
	}
	for _, s := range specs {
		if s.Name == target {
			return s, nil
		}
	}
	for _, s := range specs {
		if strings.EqualFold(s.Name, target) {
			return s, nil
		}
	}
	return sandbox.Spec{}, fmt.Errorf("sandbox %q not found", target)
}

func (b *modelMCPBackend) sandboxState(snap mcpSnapshot, id string) sandbox.State {
	st := snap.states[id]
	if !snap.offline && b.m.sup != nil {
		live := b.m.sup.State(id)
		if live.Status != sandbox.Stopped || st.Status == sandbox.Stopped {
			st = live
		}
	}
	return st
}

func sandboxInfoFrom(spec sandbox.Spec, st sandbox.State, snap mcpSnapshot) mcpserver.SandboxInfo {
	status := strings.ToLower(st.Status.String())
	if st.Status.Active() && st.Paused {
		status = "paused"
	}
	var ports []string
	if len(st.Ports) > 0 {
		ports = make([]string, 0, len(st.Ports))
		for _, p := range st.Ports {
			if p.GuestSocket != "" || p.Guest > 0 {
				ports = append(ports, p.Host+"->"+p.Target())
			} else {
				ports = append(ports, p.Host)
			}
		}
	} else if len(spec.Ports) > 0 {
		ports = slices.Clone(spec.Ports)
	}
	return mcpserver.SandboxInfo{
		ID:         spec.ID,
		Name:       spec.Name,
		Image:      spec.Image,
		Status:     status,
		Paused:     st.Paused,
		Checkpoint: (spec.Checkpoint || st.CheckpointStream) && !spec.UsesGPU(),
		Ports:      ports,
		Recipe:     spec.Recipe,
		LocalURL:   localProxyHTTPSURLFor(snap.proxyRunning, snap.proxyHTTPSPort, snap.proxyRoutes, "sandbox", spec.Name),
	}
}

func (b *modelMCPBackend) ListSandboxes(_ context.Context) ([]mcpserver.SandboxInfo, error) {
	snap := b.m.snapshotMCP()
	out := make([]mcpserver.SandboxInfo, 0, len(snap.specs))
	for _, spec := range snap.specs {
		st := b.sandboxState(snap, spec.ID)
		out = append(out, sandboxInfoFrom(spec, st, snap))
	}
	return out, nil
}

func (b *modelMCPBackend) CreateSandbox(ctx context.Context, req mcpserver.CreateSandboxRequest) (mcpserver.SandboxInfo, error) {
	img := strings.TrimSpace(req.Image)
	if img == "" {
		return mcpserver.SandboxInfo{}, errors.New("image is required")
	}
	var info mcpserver.SandboxInfo
	err := b.m.callUI(ctx, func(u ggui.UI) error {
		specs := slices.Clone(u.Peek(b.m.Specs))
		baseName := strings.TrimSpace(req.Name)
		if baseName == "" {
			baseName = sandbox.SuggestName(img)
		}
		name := uniqueName(specs, baseName)
		spec := sandbox.Spec{
			ID:         sandbox.NewID(),
			Name:       name,
			Image:      img,
			Command:    strings.TrimSpace(req.Command),
			Env:        slices.Clone(req.Env),
			Ports:      slices.Clone(req.Ports),
			Workspace:  strings.TrimSpace(req.Workspace),
			Memory:     strings.TrimSpace(req.Memory),
			CPUs:       strings.TrimSpace(req.CPUs),
			Checkpoint: req.CheckpointEnabled(),
			CreatedAt:  time.Now(),
		}
		if err := spec.Validate(); err != nil {
			return err
		}
		specs = append(specs, spec)
		b.m.saveSpecs(u, specs)
		b.m.Select(u, spec.ID)
		if req.ShouldStart() {
			if !u.Peek(b.m.Engine).Ready() {
				b.m.refreshMCPSnapshot(u)
				return errors.New(engineProblem(u.Peek(b.m.Engine)))
			}
			b.m.StartSandbox(u, spec.ID)
		}
		b.m.refreshMCPSnapshot(u)
		snap := b.m.snapshotMCP()
		info = sandboxInfoFrom(spec, b.sandboxState(snap, spec.ID), snap)
		return nil
	})
	return info, err
}

func (b *modelMCPBackend) StartSandbox(ctx context.Context, target string) (mcpserver.SandboxInfo, error) {
	var info mcpserver.SandboxInfo
	err := b.m.callUI(ctx, func(u ggui.UI) error {
		spec, err := resolveSandboxSpec(u.Peek(b.m.Specs), target)
		if err != nil {
			return err
		}
		if !b.m.sup.State(spec.ID).Status.Active() {
			if !u.Peek(b.m.Engine).Ready() {
				return errors.New(engineProblem(u.Peek(b.m.Engine)))
			}
			b.m.StartSandbox(u, spec.ID)
		}
		b.m.refreshMCPSnapshot(u)
		snap := b.m.snapshotMCP()
		info = sandboxInfoFrom(spec, b.sandboxState(snap, spec.ID), snap)
		return nil
	})
	return info, err
}

func (b *modelMCPBackend) StopSandbox(ctx context.Context, target string) (mcpserver.SandboxInfo, error) {
	var (
		spec    sandbox.Spec
		stopIDs []string
		timeout time.Duration
	)
	if err := b.m.callUI(ctx, func(u ggui.UI) error {
		var err error
		spec, err = resolveSandboxSpec(u.Peek(b.m.Specs), target)
		if err != nil {
			return err
		}
		b.m.setResume(u, spec.ID, false)
		stopIDs = []string{spec.ID}
		if spec.Recipe == recipes.Kubernetes {
			for _, a := range agentsOfServer(u.Peek(b.m.Specs), spec) {
				b.m.setResume(u, a, false)
				stopIDs = append(stopIDs, a)
			}
		}
		timeout = time.Duration(u.Peek(b.m.Settings).StopTimeout) * time.Second
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		return nil
	}); err != nil {
		return mcpserver.SandboxInfo{}, err
	}

	var errs []error
	for _, id := range stopIDs {
		if err := b.m.sup.Stop(id, timeout); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return mcpserver.SandboxInfo{}, err
	}

	var info mcpserver.SandboxInfo
	err := b.m.callUI(ctx, func(u ggui.UI) error {
		b.m.refreshStates(u)
		b.m.refreshMCPSnapshot(u)
		snap := b.m.snapshotMCP()
		info = sandboxInfoFrom(spec, b.sandboxState(snap, spec.ID), snap)
		return nil
	})
	return info, err
}

func (b *modelMCPBackend) DeleteSandbox(ctx context.Context, target string) error {
	var (
		gone    []string
		timeout time.Duration
	)
	if err := b.m.callUI(ctx, func(u ggui.UI) error {
		specs := u.Peek(b.m.Specs)
		spec, err := resolveSandboxSpec(specs, target)
		if err != nil {
			return err
		}
		gone = []string{spec.ID}
		if spec.Recipe == recipes.Kubernetes {
			gone = append(gone, agentsOfServer(specs, spec)...)
		}
		timeout = time.Duration(u.Peek(b.m.Settings).StopTimeout) * time.Second
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		return nil
	}); err != nil {
		return err
	}

	var errs []error
	for _, g := range gone {
		if err := b.m.sup.Stop(g, timeout); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}

	return b.m.callUI(ctx, func(u ggui.UI) error {
		for _, g := range gone {
			b.m.sup.Forget(g)
			b.m.setResume(u, g, false)
		}
		specs := slices.DeleteFunc(slices.Clone(u.Peek(b.m.Specs)), func(s sandbox.Spec) bool {
			return slices.Contains(gone, s.ID)
		})
		if slices.Contains(gone, u.Peek(b.m.Selected)) {
			next := ""
			if len(specs) > 0 {
				next = specs[0].ID
			}
			b.m.Select(u, next)
		}
		b.m.saveSpecs(u, specs)
		b.m.refreshMCPSnapshot(u)
		return nil
	})
}

func readLimitedStream(r io.Reader, limit int64) string {
	if r == nil {
		return ""
	}
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, io.LimitReader(r, limit))
	_, _ = io.Copy(io.Discard, r)
	return buf.String()
}

func (b *modelMCPBackend) ExecInSandbox(ctx context.Context, target string, command []string, workdir string, env []string) (mcpserver.ExecResult, error) {
	snap := b.m.snapshotMCP()
	spec, err := resolveSandboxSpec(snap.specs, target)
	if err != nil {
		return mcpserver.ExecResult{}, err
	}
	ctrl, ok := b.m.sandboxControl(spec.ID)
	if !ok {
		return mcpserver.ExecResult{}, fmt.Errorf("sandbox %q is not running or does not expose a control socket", spec.Name)
	}
	cleanEnv := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.Contains(kv, "=") {
			cleanEnv = append(cleanEnv, kv)
		}
	}
	proc, err := ctrl.Exec(ctx, sandbox.ExecOptions{
		Argv:    command,
		Workdir: workdir,
		Env:     cleanEnv,
	})
	if err != nil {
		return mcpserver.ExecResult{}, err
	}
	defer func() { _ = proc.Close() }()

	// Read slightly over MaxOutputBytes so mcpserver's truncation marker fires cleanly.
	const captureLimit = int64(mcpserver.MaxOutputBytes) + 64
	var (
		stdout string
		stderr string
		wg     sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		stdout = readLimitedStream(proc.Stdout(), captureLimit)
	}()
	go func() {
		defer wg.Done()
		stderr = readLimitedStream(proc.Stderr(), captureLimit)
	}()

	code, waitErr := proc.Wait()
	wg.Wait()
	res := mcpserver.ExecResult{
		ExitCode: code,
		Stdout:   stdout,
		Stderr:   stderr,
	}
	if waitErr != nil {
		return res, waitErr
	}
	return res, nil
}

func (b *modelMCPBackend) SandboxLogs(_ context.Context, target string, tail int) (string, error) {
	snap := b.m.snapshotMCP()
	spec, err := resolveSandboxSpec(snap.specs, target)
	if err != nil {
		return "", err
	}
	if tail <= 0 {
		tail = mcpserver.DefaultLogTail
	}
	lines := b.m.sup.Logs(spec.ID).Tail(tail, 255)
	return strings.Join(lines, "\n"), nil
}

func (b *modelMCPBackend) CreateSnapshot(ctx context.Context, target string, leaveRunning bool) (mcpserver.SnapshotInfo, error) {
	snap := b.m.snapshotMCP()
	spec, err := resolveSandboxSpec(snap.specs, target)
	if err != nil {
		return mcpserver.SnapshotInfo{}, err
	}
	dir, err := b.m.sup.Checkpoint(ctx, spec.ID, leaveRunning)
	if err != nil {
		return mcpserver.SnapshotInfo{}, err
	}
	b.m.post(func(u ggui.UI) {
		if b.m.quitting {
			return
		}
		if !leaveRunning {
			b.m.setResume(u, spec.ID, false)
		}
		b.m.LoadSnapshots(u)
		b.m.refreshStates(u)
	})
	for _, s := range b.m.sup.Snapshots(spec.ID) {
		if s.Dir == dir {
			return mcpserver.SnapshotInfo{
				SandboxID:   spec.ID,
				SandboxName: spec.Name,
				Name:        s.Name,
				Dir:         s.Dir,
				Size:        s.Size,
				CreatedAt:   s.Time,
			}, nil
		}
	}
	return mcpserver.SnapshotInfo{
		SandboxID:   spec.ID,
		SandboxName: spec.Name,
		Name:        filepath.Base(dir),
		Dir:         dir,
		CreatedAt:   time.Now(),
	}, nil
}

func (b *modelMCPBackend) ListSnapshots(_ context.Context, target string) ([]mcpserver.SnapshotInfo, error) {
	snap := b.m.snapshotMCP()
	var specs []sandbox.Spec
	if strings.TrimSpace(target) != "" {
		spec, err := resolveSandboxSpec(snap.specs, target)
		if err != nil {
			return nil, err
		}
		specs = []sandbox.Spec{spec}
	} else {
		specs = snap.specs
	}
	out := make([]mcpserver.SnapshotInfo, 0)
	for _, spec := range specs {
		for _, s := range b.m.sup.Snapshots(spec.ID) {
			out = append(out, mcpserver.SnapshotInfo{
				SandboxID:   spec.ID,
				SandboxName: spec.Name,
				Name:        s.Name,
				Dir:         s.Dir,
				Size:        s.Size,
				CreatedAt:   s.Time,
			})
		}
	}
	slices.SortFunc(out, func(a, b mcpserver.SnapshotInfo) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return out, nil
}

func (b *modelMCPBackend) RestoreSnapshot(ctx context.Context, target string, snapshot string) (mcpserver.SandboxInfo, error) {
	snap := b.m.snapshotMCP()
	spec, err := resolveSandboxSpec(snap.specs, target)
	if err != nil {
		return mcpserver.SandboxInfo{}, err
	}
	var found *sandbox.Snapshot
	for _, s := range b.m.sup.Snapshots(spec.ID) {
		if s.Name == snapshot || s.Dir == snapshot {
			sc := s
			found = &sc
			break
		}
	}
	if found == nil {
		return mcpserver.SandboxInfo{}, fmt.Errorf("snapshot %q not found for sandbox %q", snapshot, spec.Name)
	}
	var info mcpserver.SandboxInfo
	err = b.m.callUI(ctx, func(u ggui.UI) error {
		curSpec, ok := b.m.spec(spec.ID)
		if !ok {
			return fmt.Errorf("sandbox %q was deleted", spec.Name)
		}
		if b.m.sup.State(curSpec.ID).Status.Active() {
			return fmt.Errorf("stop %s before restoring a snapshot", curSpec.Name)
		}
		if err := b.m.sup.Restore(curSpec, found.Dir); err != nil {
			return err
		}
		b.m.setResume(u, curSpec.ID, true)
		b.m.refreshStates(u)
		b.m.refreshMCPSnapshot(u)
		snapNow := b.m.snapshotMCP()
		info = sandboxInfoFrom(curSpec, b.sandboxState(snapNow, curSpec.ID), snapNow)
		return nil
	})
	return info, err
}

func (b *modelMCPBackend) ListContainers(ctx context.Context, all bool) ([]mcpserver.ContainerInfo, error) {
	snap := b.m.snapshotMCP()
	var items []dockerapi.Container
	if snap.containersOpen && !snap.offline && snap.dockerHost != "" {
		c, err := dockerapi.New(snap.dockerHost)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		items, err = c.Containers(ctx, all)
		if err != nil {
			return nil, err
		}
	} else {
		for _, ctr := range snap.containers {
			if !all && !strings.EqualFold(ctr.State, "running") {
				continue
			}
			items = append(items, ctr)
		}
	}
	out := make([]mcpserver.ContainerInfo, 0, len(items))
	for _, c := range items {
		var ports []string
		seen := make(map[string]bool)
		for _, p := range c.Ports {
			proto := p.Type
			if proto == "" {
				proto = "tcp"
			}
			var s string
			if p.PublicPort > 0 {
				s = fmt.Sprintf("%d->%d/%s", p.PublicPort, p.PrivatePort, proto)
			} else if p.PrivatePort > 0 {
				s = fmt.Sprintf("%d/%s", p.PrivatePort, proto)
			}
			if s != "" && !seen[s] {
				seen[s] = true
				ports = append(ports, s)
			}
		}
		name := c.Name()
		out = append(out, mcpserver.ContainerInfo{
			ID:       c.ID,
			ShortID:  c.ShortID(),
			Name:     name,
			Image:    c.Image,
			State:    c.State,
			Status:   c.Status,
			Ports:    ports,
			Project:  c.Project(),
			Service:  c.Service(),
			LocalURL: localProxyHTTPSURLFor(snap.proxyRunning, snap.proxyHTTPSPort, snap.proxyRoutes, "container", name),
		})
	}
	return out, nil
}

func (b *modelMCPBackend) ContainerLogs(ctx context.Context, target string, tail int) (string, error) {
	snap := b.m.snapshotMCP()
	if !snap.containersOpen || snap.dockerHost == "" {
		return "", errors.New("docker engine is not running")
	}
	c, err := dockerapi.New(snap.dockerHost)
	if err != nil {
		return "", err
	}
	defer c.Close()

	resolvedID := target
	if ctrs, err := c.Containers(ctx, true); err == nil {
		found := false
		for _, ctr := range ctrs {
			if ctr.ID == target || ctr.ShortID() == target || ctr.Name() == target {
				resolvedID = ctr.ID
				found = true
				break
			}
		}
		if !found {
			for _, ctr := range ctrs {
				if strings.EqualFold(ctr.Name(), target) || (len(target) >= 4 && strings.HasPrefix(ctr.ID, target)) {
					resolvedID = ctr.ID
					found = true
					break
				}
			}
		}
		if !found {
			return "", fmt.Errorf("container %q not found", target)
		}
	}

	if tail <= 0 {
		tail = mcpserver.DefaultLogTail
	}
	lines, err := c.Logs(ctx, resolvedID, tail)
	if err != nil {
		return "", err
	}
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = l.Text
	}
	return strings.Join(texts, "\n"), nil
}

func (b *modelMCPBackend) ListImages(ctx context.Context, source string) ([]mcpserver.ImageInfo, error) {
	snap := b.m.snapshotMCP()
	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		source = "all"
	}
	out := make([]mcpserver.ImageInfo, 0)

	if source == "all" || source == "cached" {
		var imgs []rungv.Image
		client := b.m.Client()
		if !snap.offline && client.Path != "" {
			if live, err := client.Images(ctx); err == nil {
				imgs = live
			} else {
				imgs = snap.cachedImages
			}
		} else {
			imgs = snap.cachedImages
		}
		for _, img := range imgs {
			out = append(out, mcpserver.ImageInfo{
				Source:     "cached",
				Repository: img.Repository,
				Tag:        img.Tag,
				ID:         img.ID,
				Digest:     img.Digest,
				SizeText:   formatSize(img.Size),
			})
		}
	}

	if source == "all" || source == "registry" {
		if srv := b.m.ensureLocalRegServer(); srv != nil {
			if entries, err := srv.List(); err == nil {
				for _, e := range entries {
					out = append(out, mcpserver.ImageInfo{
						Source:     "registry",
						Repository: e.Repository,
						Tag:        e.Tag,
						Digest:     e.Digest,
						Size:       e.Size,
						SizeText:   formatBytes(e.Size),
						Platforms:  slices.Clone(e.Platforms),
					})
				}
			}
		}
	}

	return out, nil
}

func (b *modelMCPBackend) ListRoutes(_ context.Context) ([]mcpserver.RouteInfo, error) {
	b.m.localProxyMu.Lock()
	srv := b.m.localProxy
	b.m.localProxyMu.Unlock()

	if srv != nil && srv.Running() {
		routes := srv.Routes()
		out := make([]mcpserver.RouteInfo, 0, len(routes))
		for _, rt := range routes {
			out = append(out, mcpserver.RouteInfo{
				Host:     rt.Host,
				Target:   rt.Target,
				Kind:     rt.Kind,
				Name:     rt.Name,
				HTTPURL:  srv.HTTPURL(rt.Host),
				HTTPSURL: srv.HTTPSURL(rt.Host),
			})
		}
		return out, nil
	}

	snap := b.m.snapshotMCP()
	if !snap.proxyRunning {
		return []mcpserver.RouteInfo{}, nil
	}
	out := make([]mcpserver.RouteInfo, 0, len(snap.proxyRoutes))
	for _, rt := range snap.proxyRoutes {
		out = append(out, mcpserver.RouteInfo{
			Host:     rt.Host,
			Target:   rt.Target,
			Kind:     rt.Kind,
			Name:     rt.Name,
			HTTPURL:  localproxy.FormatURL("http", rt.Host, snap.proxyHTTPPort),
			HTTPSURL: localproxy.FormatURL("https", rt.Host, snap.proxyHTTPSPort),
		})
	}
	return out, nil
}

// ---- Kubernetes *.k8s.localhost routes ----------------------------------

func (m *Model) kubeLocalProxyRoutes(u ggui.UI) []localproxy.Route {
	if u.Peek(m.PodsAccess) != PodsOpen {
		return nil
	}
	services := u.Peek(m.Services).Items
	if len(services) == 0 {
		return nil
	}
	clusterName := compute(func(r ggui.Read) string { return m.activeClusterName(r) })
	kubeconfig := m.activeKubeconfig()
	var out []localproxy.Route
	for _, svc := range services {
		if systemNamespace(svc.Namespace()) || (svc.Namespace() == "default" && svc.Name() == "kubernetes") {
			continue
		}
		if forwardable(svc) != "" {
			continue
		}
		chosenPort := 0
		for _, p := range svc.Spec.Ports {
			if p.Protocol != "" && !strings.EqualFold(p.Protocol, "TCP") {
				continue
			}
			if chosenPort == 0 || p.Port == 80 || p.Port == 8080 || p.Port == 3000 {
				chosenPort = p.Port
				if p.Port == 80 {
					break
				}
			}
		}
		if chosenPort <= 0 {
			continue
		}
		var host string
		if clusterName == "" || clusterName == recipes.DefaultClusterName {
			host = localproxy.BuildHost(svc.Name(), svc.Namespace(), "k8s")
		} else {
			host = localproxy.BuildHost(svc.Name(), svc.Namespace(), clusterName, "k8s")
		}
		if host == "" {
			continue
		}
		ns, name, port, cfgPath := svc.Namespace(), svc.Name(), chosenPort, kubeconfig
		out = append(out, localproxy.Route{
			Host:      host,
			Target:    fmt.Sprintf("k8s:%s/%s:%d", ns, name, port),
			Kind:      "k8s",
			Name:      ns + "/" + name,
			GuestPort: port,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				c, err := kubeapi.Open(cfgPath)
				if err != nil {
					return nil, err
				}
				pod, podPort, err := c.ServicePod(ctx, ns, name, port)
				if err != nil {
					c.Close()
					return nil, err
				}
				pc, err := c.DialPod(ctx, ns, pod, podPort)
				if err != nil {
					c.Close()
					return nil, err
				}
				return &kubeProxyConn{PortConn: pc, client: c}, nil
			},
		})
	}
	return out
}

type kubeProxyConn struct {
	*kubeapi.PortConn
	client *kubeapi.Client
	addr   kubeProxyAddr
}

type kubeProxyAddr string

func (kubeProxyAddr) Network() string  { return "k8s-portforward" }
func (a kubeProxyAddr) String() string { return string(a) }

func (k *kubeProxyConn) LocalAddr() net.Addr              { return kubeProxyAddr("127.0.0.1:0") }
func (k *kubeProxyConn) RemoteAddr() net.Addr             { return k.addr }
func (k *kubeProxyConn) SetDeadline(time.Time) error      { return nil }
func (k *kubeProxyConn) SetReadDeadline(time.Time) error  { return nil }
func (k *kubeProxyConn) SetWriteDeadline(time.Time) error { return nil }

func (k *kubeProxyConn) Close() error {
	err := k.PortConn.Close()
	k.client.Close()
	return err
}

// ---- MCP KubeBackend implementation -------------------------------------

var _ mcpserver.KubeBackend = (*modelMCPBackend)(nil)

func (b *modelMCPBackend) openKube() (*kubeapi.Client, error) {
	return kubeapi.Open(b.m.activeKubeconfig())
}

func (b *modelMCPBackend) ListKubePods(ctx context.Context, namespace string, includeSystem bool) ([]mcpserver.KubePodInfo, error) {
	c, err := b.openKube()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	pods, err := c.Pods(ctx)
	if err != nil {
		return nil, err
	}
	var out []mcpserver.KubePodInfo
	for _, p := range pods {
		if !includeSystem && systemNamespace(p.Namespace()) {
			continue
		}
		if namespace != "" && p.Namespace() != namespace {
			continue
		}
		sum := p.Summarize()
		out = append(out, mcpserver.KubePodInfo{
			Name:       p.Name(),
			Namespace:  p.Namespace(),
			Status:     sum.Status,
			Ready:      fmt.Sprintf("%d/%d", sum.Ready, sum.Total),
			Restarts:   sum.Restarts,
			Node:       p.Spec.Node,
			PodIP:      p.Status.PodIP,
			Containers: p.ContainerNames(),
		})
	}
	return out, nil
}

func (b *modelMCPBackend) KubePodLogs(ctx context.Context, namespace, pod, container string, tail int, previous bool) (string, error) {
	c, err := b.openKube()
	if err != nil {
		return "", err
	}
	defer c.Close()
	lines, err := c.LogsWithOptions(ctx, namespace, pod, container, kubeapi.LogOptions{
		Tail:     tail,
		Previous: previous,
	})
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, l := range lines {
		if !l.Time.IsZero() {
			sb.WriteString(l.Time.Format(time.RFC3339))
			sb.WriteByte(' ')
		}
		sb.WriteString(l.Text)
		sb.WriteByte('\n')
	}
	return sb.String(), nil
}

func (b *modelMCPBackend) ListKubeEvents(ctx context.Context, namespace string, warningsOnly bool) ([]mcpserver.KubeEventInfo, error) {
	c, err := b.openKube()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	evs, err := c.Events(ctx, namespace)
	if err != nil {
		return nil, err
	}
	var out []mcpserver.KubeEventInfo
	for _, ev := range evs {
		if warningsOnly && !ev.IsWarning() {
			continue
		}
		ts := ""
		if !ev.Time().IsZero() {
			ts = ev.Time().Format(time.RFC3339)
		}
		obj := ev.InvolvedObject.Kind + "/" + ev.InvolvedObject.Name
		out = append(out, mcpserver.KubeEventInfo{
			Type:      ev.Type,
			Reason:    ev.Reason,
			Message:   ev.Message,
			Namespace: ev.Metadata.Namespace,
			Object:    obj,
			Count:     ev.Count,
			Time:      ts,
		})
	}
	return out, nil
}

func (b *modelMCPBackend) ListKubeWorkloads(ctx context.Context, namespace string, includeSystem bool) ([]mcpserver.KubeWorkloadInfo, error) {
	c, err := b.openKube()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	wls, err := c.Workloads(ctx)
	if err != nil {
		return nil, err
	}
	var out []mcpserver.KubeWorkloadInfo
	for _, w := range wls {
		if !includeSystem && systemNamespace(w.Namespace()) {
			continue
		}
		if namespace != "" && w.Namespace() != namespace {
			continue
		}
		out = append(out, mcpserver.KubeWorkloadInfo{
			Kind:      w.Kind,
			Name:      w.Name(),
			Namespace: w.Namespace(),
			Ready:     w.ReadyText(),
			Images:    slices.Clone(w.Images),
		})
	}
	return out, nil
}

func (b *modelMCPBackend) ScaleKubeWorkload(ctx context.Context, kind, namespace, name string, replicas int) error {
	c, err := b.openKube()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Scale(ctx, kind, namespace, name, replicas); err != nil {
		return err
	}
	b.m.post(b.m.LoadPods)
	return nil
}

func (b *modelMCPBackend) RestartKubeWorkload(ctx context.Context, kind, namespace, name string) error {
	c, err := b.openKube()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Restart(ctx, kind, namespace, name, time.Now()); err != nil {
		return err
	}
	b.m.post(b.m.LoadPods)
	return nil
}

func (b *modelMCPBackend) ApplyKubeYAML(ctx context.Context, rawYAML string) ([]mcpserver.KubeApplyItem, error) {
	c, err := b.openKube()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	res, err := c.ApplyYAML(ctx, rawYAML)
	if err != nil {
		return nil, err
	}
	b.m.post(b.m.LoadPods)
	out := make([]mcpserver.KubeApplyItem, 0, len(res))
	for _, r := range res {
		out = append(out, mcpserver.KubeApplyItem{
			APIVersion: r.APIVersion,
			Kind:       r.Kind,
			Namespace:  r.Namespace,
			Name:       r.Name,
		})
	}
	return out, nil
}

func (b *modelMCPBackend) SearchHelmCharts(ctx context.Context, query string, verifiedOnly bool, limit int) ([]mcpserver.KubeChartInfo, error) {
	pkgs, err := artifacthub.Search(ctx, query, artifacthub.SearchOptions{
		Limit:        limit,
		VerifiedOnly: verifiedOnly,
	})
	if err != nil {
		return nil, err
	}
	out := make([]mcpserver.KubeChartInfo, 0, len(pkgs))
	for _, p := range pkgs {
		repo, chart := p.ChartSource()
		out = append(out, mcpserver.KubeChartInfo{
			Name:        p.Name,
			Repository:  p.Repository.Name,
			RepoURL:     repo,
			Chart:       chart,
			Version:     p.Version,
			AppVersion:  p.AppVersion,
			Description: p.Description,
			Verified:    p.Verified(),
			Stars:       p.Stars,
			URL:         p.PageURL(),
		})
	}
	return out, nil
}

func (b *modelMCPBackend) ListHelmReleases(ctx context.Context, namespace string, includeSystem bool) ([]mcpserver.KubeHelmReleaseInfo, error) {
	c, err := b.openKube()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	rels, err := c.HelmReleases(ctx)
	if err != nil {
		return nil, err
	}
	var out []mcpserver.KubeHelmReleaseInfo
	for _, r := range rels {
		if !includeSystem && systemNamespace(r.Namespace) {
			continue
		}
		if namespace != "" && r.Namespace != namespace {
			continue
		}
		out = append(out, mcpserver.KubeHelmReleaseInfo{
			Name:           r.Name,
			Namespace:      r.Namespace,
			Chart:          r.Chart,
			Repo:           r.Repo,
			Version:        r.Version,
			Status:         r.Status,
			Revision:       r.Revision,
			ManagedByK3s:   r.ManagedByK3s,
			ChartNamespace: r.ChartNamespace,
		})
	}
	return out, nil
}

func (b *modelMCPBackend) InstallHelmChart(ctx context.Context, req mcpserver.KubeHelmInstallRequest) error {
	c, err := b.openKube()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.InstallHelmChart(ctx, kubeapi.HelmInstallRequest{
		ReleaseName:     req.ReleaseName,
		TargetNamespace: req.Namespace,
		Repo:            req.Repo,
		Chart:           req.Chart,
		Version:         req.Version,
		ValuesContent:   req.ValuesYAML,
	}); err != nil {
		return err
	}
	b.m.post(b.m.LoadPods)
	return nil
}

func (b *modelMCPBackend) UninstallHelmChart(ctx context.Context, chartNamespace, releaseName string) error {
	c, err := b.openKube()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.DeleteHelmChart(ctx, chartNamespace, releaseName); err != nil {
		return err
	}
	b.m.post(b.m.LoadPods)
	return nil
}
