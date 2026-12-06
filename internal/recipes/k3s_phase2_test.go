package recipes

import (
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestTraefikAndExtraMountsAndNodePortRange(t *testing.T) {
	k3s := KubernetesNode()
	if TraefikOf(k3s) {
		t.Fatalf("new cluster should have Traefik disabled: %q", k3s.Command)
	}
	withT := WithTraefik(k3s, true)
	if !TraefikOf(withT) || strings.Contains(withT.Command, "traefik") {
		t.Fatalf("WithTraefik(true) command = %q", withT.Command)
	}
	if len(LoadBalancerPorts(withT)) != 2 {
		t.Fatalf("WithTraefik(true) LoadBalancerPorts = %v, want [80 443]", LoadBalancerPorts(withT))
	}
	off := WithTraefik(withT, false)
	if TraefikOf(off) || len(LoadBalancerPorts(off)) != 0 {
		t.Fatalf("WithTraefik(false): traefik=%v ports=%v", TraefikOf(off), off.Ports)
	}

	// ExtraMounts preserves /var/lib/rancher and /output.
	withM := WithExtraMounts(k3s, []sandbox.Mount{{Source: "/tmp/code", Target: "/workspace", ReadOnly: true}})
	if got := ExtraMountsOf(withM); len(got) != 1 || got[0].Target != "/workspace" || got[0].Type != sandbox.MountBind {
		t.Fatalf("ExtraMountsOf = %+v", got)
	}
	if len(withM.Mounts) != 3 {
		t.Fatalf("total mounts = %d, want 3", len(withM.Mounts))
	}

	// NodePort range update.
	ranged := WithNodePortRange(k3s, 30020, 30039)
	if got := NodePortRanges(ranged); len(got) != 1 || got[0] != "30020–30039" {
		t.Fatalf("NodePortRanges = %v, want [30020–30039]", got)
	}
	none := WithNodePortRange(ranged, 0, -1)
	if got := NodePortRanges(none); len(got) != 0 {
		t.Fatalf("removed NodePortRanges = %v", got)
	}
}

func TestK3sVersionsFromTagsAndMerge(t *testing.T) {
	raw := []string{
		"latest",
		"v1.36.7-rc2-k3s1",
		"v1.35.11-k3s1-amd64",
		"v1.35.10-k3s1",
		"v1.37.3-k3s1",
		"v1.37.3-k3s2",
		"v1.36.7-k3s1",
		"v1.37.3-k3s1", // duplicate
		"v1.35.10-alpha1-k3s1",
	}
	got := K3sVersionsFromTags(raw, 10)
	want := []string{
		"rancher/k3s:v1.37.3-k3s2",
		"rancher/k3s:v1.37.3-k3s1",
		"rancher/k3s:v1.36.7-k3s1",
		"rancher/k3s:v1.35.10-k3s1",
	}
	if len(got) != len(want) {
		t.Fatalf("K3sVersionsFromTags len = %d (%+v), want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i].Image != want[i] {
			t.Errorf("got[%d] = %+v, want %s", i, got[i], want[i])
		}
	}

	merged := MergeK3sVersions(got, []string{"docker.io/rancher/k3s:v1.34.2-k3s1", "nginx:alpine"}, "rancher/k3s:v1.30.0-k3s1")
	// The remote releases, the local one, the current one and the default
	// K3sImage, each once.
	want = append(want, "rancher/k3s:v1.34.2-k3s1", "rancher/k3s:v1.30.0-k3s1")
	if !slices.Contains(want, K3sImage) {
		want = append(want, K3sImage)
	}
	if len(merged) != len(want) {
		t.Fatalf("MergeK3sVersions len = %d, want %d: %+v", len(merged), len(want), merged)
	}
	for _, img := range want {
		if !slices.ContainsFunc(merged, func(v K3sVersion) bool { return v.Image == img }) {
			t.Errorf("MergeK3sVersions lacks %s: %+v", img, merged)
		}
	}
	if merged[0].Image != "rancher/k3s:v1.37.3-k3s2" || merged[len(merged)-1].Image != "rancher/k3s:v1.30.0-k3s1" {
		t.Fatalf("unexpected order: %+v", merged)
	}
}

func TestWebPorts(t *testing.T) {
	bare := KubernetesNode()
	if h, s := WebPorts(bare); h != 0 || s != 0 {
		t.Fatalf("WebPorts of a node with neither = %d, %d", h, s)
	}
	if got := WithWebPorts(bare, 9000, 9443); len(got.Ports) != len(bare.Ports) {
		t.Fatalf("WithWebPorts published ports on a node with neither: %v", got.Ports)
	}
	on := WithTraefik(WithServiceLB(bare, true), true)
	if h, s := WebPorts(on); h != ServiceLBHTTPPort || s != ServiceLBHTTPSPort {
		t.Fatalf("WebPorts = %d, %d, want the defaults", h, s)
	}

	// A second cluster, and a port something else listens on, take the
	// next pair.
	if h, s := FreeWebPorts(nil, nil); h != ServiceLBHTTPPort || s != ServiceLBHTTPSPort {
		t.Fatalf("FreeWebPorts with nothing in the way = %d, %d", h, s)
	}
	if h, s := FreeWebPorts([]sandbox.Spec{on}, nil); h != ServiceLBHTTPPort+1 || s != ServiceLBHTTPSPort+1 {
		t.Fatalf("FreeWebPorts beside a cluster = %d, %d", h, s)
	}
	busy := func(p int) bool { return p != ServiceLBHTTPPort && p != ServiceLBHTTPSPort+1 }
	if h, s := FreeWebPorts(nil, busy); h != ServiceLBHTTPPort+2 || s != ServiceLBHTTPSPort+2 {
		t.Fatalf("FreeWebPorts around busy ports = %d, %d", h, s)
	}

	moved := WithWebPorts(on, 8081, 8444)
	if h, s := WebPorts(moved); h != 8081 || s != 8444 {
		t.Fatalf("WebPorts after WithWebPorts = %d, %d (%v)", h, s, moved.Ports)
	}
	if len(moved.Ports) != len(on.Ports) {
		t.Fatalf("WithWebPorts left %v", moved.Ports)
	}
	// Either of ServiceLB and Traefik keeps them, and with both off they go.
	if h, _ := WebPorts(WithServiceLB(moved, false)); h != 8081 {
		t.Fatalf("turning ServiceLB off with Traefik on took the web ports: %v", WithServiceLB(moved, false).Ports)
	}
	off := WithTraefik(WithServiceLB(moved, false), false)
	if h, s := WebPorts(off); h != 0 || s != 0 || len(off.Ports) != len(bare.Ports) {
		t.Fatalf("both off left %v", off.Ports)
	}

	// Ports the user published their own way are theirs.
	own := bare.Clone()
	own.Ports = append(own.Ports, "0.0.0.0:80:80")
	lb := WithServiceLB(own, true)
	if h, s := WebPorts(lb); h != 80 || s != ServiceLBHTTPSPort {
		t.Fatalf("WebPorts with the user's own 80 = %d, %d", h, s)
	}
	if got := WithServiceLB(lb, false); !slices.Contains(got.Ports, "0.0.0.0:80:80") {
		t.Fatalf("turning ServiceLB off took the user's own port: %v", got.Ports)
	}
}
