package recipes

import (
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestMultiClusterSpecsAndPortAllocation(t *testing.T) {
	def := KubernetesNode()
	if got := ClusterNameOf(def); got != DefaultClusterName {
		t.Fatalf("ClusterNameOf(default) = %q, want %q", got, DefaultClusterName)
	}
	if p := ClusterAPIPort(def); p != 6443 {
		t.Fatalf("ClusterAPIPort(default) = %d, want 6443", p)
	}

	staging := NewClusterServer(ClusterConfig{
		Name:        "Staging 01",
		Image:       "rancher/k3s:v1.32.3-k3s1",
		Traefik:     true,
		ExtraPorts:  []string{"127.0.0.1:8081:80"},
		ExtraMounts: []sandbox.Mount{{Source: "/tmp/src", Target: "/src"}},
	}, []sandbox.Spec{def})

	if got := ClusterNameOf(staging); got != "staging-01" {
		t.Fatalf("ClusterNameOf(staging) = %q, want staging-01", got)
	}
	if p := ClusterAPIPort(staging); p != 6444 {
		t.Fatalf("ClusterAPIPort(staging) = %d, want 6444", p)
	}
	// Additional clusters do not auto-claim NodePort 30000-30019 (recommended policy).
	if ranges := NodePortRanges(staging); len(ranges) != 0 {
		t.Fatalf("staging NodePortRanges = %v, want empty", ranges)
	}
	if !TraefikOf(staging) {
		t.Fatalf("staging should have Traefik enabled: %q", staging.Command)
	}
	if !slices.Equal(Clusters([]sandbox.Spec{staging, def}), []string{"k3s", "staging-01"}) {
		t.Fatalf("Clusters = %v", Clusters([]sandbox.Spec{staging, def}))
	}
	if !strings.HasSuffix(ClusterKubeconfig("staging-01"), "/staging-01/kubeconfig.yaml") {
		t.Fatalf("ClusterKubeconfig = %q", ClusterKubeconfig("staging-01"))
	}
}

func TestParseKindConfig(t *testing.T) {
	raw := `
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: My-Dev
nodes:
- role: control-plane
  image: kindest/node:v1.32.0
  kubeadmConfigPatches:
  - |
    kind: InitConfiguration
  extraPortMappings:
  - containerPort: 80
    hostPort: 8080
    protocol: TCP
  - containerPort: 443
    hostPort: 8443
    listenAddress: "127.0.0.1"
  extraMounts:
  - hostPath: /Users/me/project
    containerPath: /workspace
    readOnly: true
- role: worker
- role: worker
`
	res, err := ParseKindConfig(raw, "", false)
	if err != nil {
		t.Fatalf("ParseKindConfig: %v", err)
	}
	if res.Config.Name != "my-dev" {
		t.Fatalf("Name = %q, want my-dev", res.Config.Name)
	}
	if res.Config.Workers != 2 {
		t.Fatalf("Workers = %d, want 2", res.Config.Workers)
	}
	if res.Config.Image != "rancher/k3s:v1.32.3-k3s1" {
		t.Fatalf("Image = %q, want v1.32.3-k3s1", res.Config.Image)
	}
	if len(res.Config.ExtraPorts) != 2 || res.Config.ExtraPorts[0] != "127.0.0.1:8080:80" || res.Config.ExtraPorts[1] != "127.0.0.1:8443:443" {
		t.Fatalf("ExtraPorts = %v", res.Config.ExtraPorts)
	}
	if len(res.Config.ExtraMounts) != 1 || res.Config.ExtraMounts[0].Target != "/workspace" || !res.Config.ExtraMounts[0].ReadOnly {
		t.Fatalf("ExtraMounts = %+v", res.Config.ExtraMounts)
	}
	if len(res.Warnings) < 2 {
		t.Fatalf("expected kubeadm + image-mapping warnings, got %v", res.Warnings)
	}
}
