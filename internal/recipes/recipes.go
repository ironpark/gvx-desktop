// Package recipes holds the preset for the workload gvx documents, a
// Kubernetes node (rancher/k3s), and names the Docker API the app serves.
package recipes

import (
	"fmt"
	"path/filepath"
	"runtime"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// Docker names the Docker engine the app serves itself, where a recipe is
// named: it has no sandbox of its own. Kubernetes is the k3s recipe.
const (
	Docker     = "docker"
	Kubernetes = "k3s"
)

// DockerSocket is the host socket the app serves the Docker API on.
func DockerSocket() string { return rungv.ExpandHome("~/.gvx/docker.sock") }

// EngineSocketDir is the short directory holding the app's private engine
// sockets (buildkit.sock, buildkitd.sock). Unix domain socket paths are
// subject to OS sun_path limits (~104 bytes on macOS, ~108 bytes on Linux and
// Windows), so very long home directory paths may exceed that limit.
func EngineSocketDir() string { return rungv.ExpandHome("~/.gvx/engine") }

// DefaultDockerPort is the host port the app's proxy takes over TCP.
const DefaultDockerPort = 2375

// DockerAPI is how docker reaches the engine from this computer through the
// app's proxy: on the Unix socket ~/.gvx/docker.sock, or over TCP on a port
// of the loopback address. A Docker CLI on Windows reaches a Unix socket only
// from version 29 on; TCP works with any, on every system.
type DockerAPI struct {
	TCP  bool
	Port int // the host port, for TCP
}

// DefaultDockerAPI is the socket where sockets serve every CLI, and TCP on
// Windows.
func DefaultDockerAPI() DockerAPI {
	return DockerAPI{TCP: runtime.GOOS == "windows", Port: DefaultDockerPort}
}

func (a DockerAPI) port() int {
	if a.Port <= 0 || a.Port > 65535 {
		return DefaultDockerPort
	}
	return a.Port
}

// ListenAddr returns the network and address the app's proxy listens on.
func (a DockerAPI) ListenAddr() (network, address string) {
	if a.TCP {
		return "tcp", fmt.Sprintf("127.0.0.1:%d", a.port())
	}
	return "unix", DockerSocket()
}

// Host is the DOCKER_HOST value that reaches the engine.
func (a DockerAPI) Host() string {
	if a.TCP {
		return fmt.Sprintf("tcp://127.0.0.1:%d", a.port())
	}
	return "unix://" + filepath.ToSlash(DockerSocket())
}

// DockerHost is the DOCKER_HOST value that reaches an engine with the
// defaults.
func DockerHost() string { return DefaultDockerAPI().Host() }

// KubeconfigDir is the host directory the k3s recipe writes its kubeconfig to.
func KubeconfigDir() string { return rungv.ExpandHome("~/.gvx/k3s") }

// Kubeconfig is the kubeconfig file the k3s recipe writes.
func Kubeconfig() string { return filepath.Join(KubeconfigDir(), "kubeconfig.yaml") }

// K3sImage is the k3s release the recipe runs: the one of k3s's stable
// channel as this was written. It needs rungvx v0.31 (K3sImageFor).
const K3sImage = "rancher/k3s:v1.37.3-k3s1"

// K3sLegacyImage is the newest k3s release that runs on rungvx v0.30 and
// earlier: there the releases with CNI plugins v1.7.1 or later (v1.32.6,
// v1.33.2) cannot attach a pod (gfire-sigs/gvx#328), kube-proxy of v1.34 and
// later panics (gfire-sigs/gvx#327), and under v1.37 no container starts
// (gfire-sigs/gvx#329). rungvx v0.31 fixed the three.
const K3sLegacyImage = "rancher/k3s:v1.33.1-k3s1"

// K3sRungvx is the first rungvx release that runs K3sImage, and every k3s
// release after K3sLegacyImage.
const K3sRungvx = "v0.31.0"

// K3sImageFor is the k3s release a new cluster runs on the rungvx of
// version: K3sImage, or K3sLegacyImage on one before K3sRungvx. A version
// that does not read as a release's, as a build from source, counts as new.
func K3sImageFor(version string) string {
	if OldRungvxForK3s(version) {
		return K3sLegacyImage
	}
	return K3sImage
}

// OldRungvxForK3s reports a rungvx release, by its version, on which only
// the k3s releases up to K3sLegacyImage run.
func OldRungvxForK3s(version string) bool {
	return rungv.Before(version, K3sRungvx)
}

// K3sNeedsRungvx reports a k3s release that runs only on K3sRungvx and
// later, by what is known of them: v1.34 and later, and the releases of
// v1.33 and v1.32 that have CNI plugins v1.7.1 (v1.33.2, v1.32.6). An image
// that is not a release's is not known to.
func K3sNeedsRungvx(image string) bool {
	maj, min, pat, _, ok := ParseK3sVersion(K3sTagOf(NormalizeK3sImage(image)))
	if !ok {
		return false
	}
	switch {
	case maj != 1:
		return maj > 1
	case min >= 34:
		return true
	case min == 33:
		return pat >= 2
	case min == 32:
		return pat >= 6
	}
	return false
}

// KubernetesNode runs a single-node k3s server with its API on 6443, the
// NodePorts 30000-30019 published and its state in the volume k3s
// (docs/recipes/kubernetes.md). Its load balancer, ServiceLB, is off, and
// Traefik with it: the app turns both on in the cluster it makes, unless
// its settings say otherwise.
func KubernetesNode() sandbox.Spec { return KubernetesNodeWith(false) }

// KubernetesNodeWith is KubernetesNode with ServiceLB on when serviceLB is
// set, and the node's ports 80 and 443 published for it.
func KubernetesNodeWith(serviceLB bool) sandbox.Spec {
	spec := sandbox.Spec{
		ID:      sandbox.NewID(),
		Name:    "k3s",
		Image:   K3sImage,
		Command: k3sCommand(false),
		Env:     []string{"IPTABLES_MODE=legacy"},
		Ports:   []string{fmt.Sprintf("127.0.0.1:%d:%d", k3sAPIPort, k3sAPIPort), "127.0.0.1:30000-30019:30000-30019"},
		Mounts: []sandbox.Mount{
			{Type: sandbox.MountVolume, Source: "k3s", Target: "/var/lib/rancher"},
			{Type: sandbox.MountBind, Source: "~/.gvx/k3s", Target: "/output"},
		},
		Recipe:       Kubernetes,
		ReadyPattern: "k3s is up and running",
		CreatedAt:    time.Now(),
	}
	if serviceLB {
		spec = WithServiceLB(spec, true)
	}
	return spec
}

// Recipe describes a preset for the UI.
type Recipe struct {
	Key        string
	Title      string
	Summary    string
	Image      string
	Highlights []string
	New        func() sandbox.Spec
}

// All lists the presets.
func All() []Recipe {
	return []Recipe{
		{
			Key:     Kubernetes,
			Title:   "Kubernetes (k3s)",
			Summary: "A k3s cluster with a kubeconfig written to ~/.gvx/k3s. Add nodes once it runs.",
			Image:   K3sImage,
			Highlights: []string{
				"API server on 127.0.0.1:6443",
				"NodePorts 30000–30019 reachable from the host",
				"Optional load balancer on 127.0.0.1:8080 and :8443",
				"Cluster state persists in the k3s volume",
			},
			New: KubernetesNode,
		},
	}
}

// StopGrace is the supervisor's StopGrace: a recipe's sandbox ends with
// SIGTERM to its daemon (k3s, the registry), which saves its state as it
// ends, and gets the stop timeout to. A user's sandbox keeps the interrupt: a
// PID 1 that ignores SIGTERM would hold it for the whole timeout.
func StopGrace(spec sandbox.Spec, timeout time.Duration) (time.Duration, bool) {
	if spec.Recipe == "" {
		return 0, false
	}
	return timeout, true
}
