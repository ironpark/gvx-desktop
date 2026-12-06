package recipes

import (
	"strings"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestK3sImageForRungvx(t *testing.T) {
	for version, want := range map[string]string{
		"v0.30.10042026113000": K3sLegacyImage,
		"v0.29.0":              K3sLegacyImage,
		"0.30.1":               K3sLegacyImage,
		"v0.31.10002026113000": K3sImage,
		"v0.34.10002026113000": K3sImage,
		"v1.0.0":               K3sImage,
		// Not a release's version: a build from source, or none read yet.
		"":      K3sImage,
		"devel": K3sImage,
	} {
		if got := K3sImageFor(version); got != want {
			t.Errorf("K3sImageFor(%q) = %s, want %s", version, got, want)
		}
	}
	if K3sVersions[0].Image != K3sImage {
		t.Errorf("the first fallback version is %s, want the default %s", K3sVersions[0].Image, K3sImage)
	}
	// The legacy release is one the fallback list offers, for a rungvx
	// that runs nothing newer.
	found := false
	for _, v := range K3sVersions {
		found = found || v.Image == K3sLegacyImage
	}
	if !found {
		t.Errorf("K3sVersions lacks the legacy release %s", K3sLegacyImage)
	}
	for img, want := range map[string]bool{
		K3sImage:                    true,
		"rancher/k3s:v1.33.13-k3s2": true,
		"rancher/k3s:v1.34.13-k3s1": true,
		K3sLegacyImage:              false,
		"rancher/k3s:v1.32.3-k3s1":  false,
		"rancher/k3s:v1.32.13-k3s1": true,
		"rancher/k3s:v1.31.14-k3s1": false,
		"example.com/k3s:custom":    false,
	} {
		if got := K3sNeedsRungvx(img); got != want {
			t.Errorf("K3sNeedsRungvx(%s) = %v, want %v", img, got, want)
		}
	}
	if !OldRungvxForK3s("v0.30.10042026113000") || OldRungvxForK3s("v0.31.10002026113000") || OldRungvxForK3s("devel") {
		t.Error("OldRungvxForK3s: v0.30 is old, v0.31 and a build from source are not")
	}
	if c := K3sChangeOf(K3sLegacyImage, K3sImage); c != K3sSkip {
		t.Errorf("K3sChangeOf(legacy, default) = %v, want a skip of minor versions", c)
	}
}

// A node ended over its address when its own run said so in its last
// lines: not a run before it, a node the user stopped, or another sandbox.
func TestNodeEndedOverAddress(t *testing.T) {
	start := time.Now()
	line := func(at time.Duration, text string) sandbox.LogLine {
		return sandbox.LogLine{Time: start.Add(at), Stream: sandbox.Stderr, Text: text}
	}
	said := `I1206 19:20:06.828336      34 node.go:209] "` + NodeIPsChanged + `" node="gvx"`
	log := []sandbox.LogLine{line(time.Second, "k3s is up and running"), line(2*time.Second, said)}
	node := KubernetesNode()
	failed := sandbox.State{Status: sandbox.Failed, StartedAt: start, ExitCode: 1}
	if !NodeEndedOverAddress(node, failed, log) {
		t.Error("a node that ended over its address is not seen to")
	}
	for name, c := range map[string]struct {
		spec sandbox.Spec
		st   sandbox.State
		log  []sandbox.LogLine
	}{
		"another sandbox": {sandbox.Spec{Name: "web"}, failed, log},
		"stopped":         {node, sandbox.State{Status: sandbox.Stopped, StartedAt: start}, log},
		"running":         {node, sandbox.State{Status: sandbox.Running, StartedAt: start}, log},
		"another reason":  {node, failed, log[:1]},
		"the run before":  {node, sandbox.State{Status: sandbox.Failed, StartedAt: start.Add(time.Minute)}, log},
		"nothing written": {node, failed, nil},
	} {
		if NodeEndedOverAddress(c.spec, c.st, c.log) {
			t.Errorf("%s: seen as ended over its address", name)
		}
	}
}

// A kind node image of no release the app knows becomes the release new
// clusters are made with on the rungvx in use, not one it cannot run.
func TestKindImportFollowsTheDefault(t *testing.T) {
	raw := "kind: Cluster\napiVersion: kind.x-k8s.io/v1alpha4\nnodes:\n- role: control-plane\n  image: kindest/node:v1.99.0\n"
	res, err := ParseKindConfig(raw, K3sImageFor("v0.30.1"), true)
	if err != nil || res.Config.Image != K3sLegacyImage {
		t.Errorf("on rungvx 0.30: image %q, %v, want %s", res.Config.Image, err, K3sLegacyImage)
	}
	res, err = ParseKindConfig(raw, "", false)
	if err != nil || res.Config.Image != K3sImage {
		t.Errorf("with no default: image %q, %v, want %s", res.Config.Image, err, K3sImage)
	}
	// On a rungvx that is old for k3s, a release it does not run is none
	// to map to, though the app knows it.
	res, _ = ParseKindConfig(strings.Replace(raw, "v1.99.0", "v1.35.0", 1), K3sLegacyImage, true)
	if res.Config.Image != K3sLegacyImage {
		t.Errorf("a release an old rungvx does not run: image %q", res.Config.Image)
	}
	// A release the app knows stays the one the file asks for.
	res, _ = ParseKindConfig(strings.Replace(raw, "v1.99.0", "v1.35.0", 1), K3sLegacyImage, false)
	if !strings.Contains(res.Config.Image, "v1.35.") {
		t.Errorf("a known release: image %q", res.Config.Image)
	}
}
