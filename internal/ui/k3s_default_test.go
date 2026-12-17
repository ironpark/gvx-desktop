package ui

import (
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// The Kubernetes release a new cluster is made with follows the rungvx in
// use: one before v0.31 runs nothing after the legacy release.
func TestDefaultK3sImageFollowsRungvx(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	frames(p)
	engine := func(v string) {
		ggui.RunAction(func(u ggui.UI) {
			u.Set(m.Engine, Engine{Path: "/opt/gvx/rungvx", Checked: true, Version: rungv.Version{Program: "rungvx", Version: v}})
		})
	}
	engine("v0.34.10002026113000")
	if got := compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }); got != recipes.K3sImage {
		t.Errorf("on v0.34 the default is %s", got)
	}
	engine("v0.30.10042026113000")
	if got := compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }); got != recipes.K3sLegacyImage {
		t.Errorf("on v0.30 the default is %s", got)
	}
	// What the settings name stays, and the recipe's own is not kept as a
	// choice: the default goes on following the recipe.
	ggui.RunAction(func(u ggui.UI) { m.SetDefaultK3sImage(u, "rancher/k3s:v1.32.3-k3s1") })
	if got := compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }); got != "rancher/k3s:v1.32.3-k3s1" {
		t.Errorf("the chosen default is %s", got)
	}
	ggui.RunAction(func(u ggui.UI) { m.SetDefaultK3sImage(u, recipes.K3sLegacyImage) })
	if got := snapshot(m.Settings).K3sImage; got != "" {
		t.Errorf("the recipe's own release is kept in the settings as %q", got)
	}
	engine("v0.34.10002026113000")
	if got := compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }); got != recipes.K3sImage {
		t.Errorf("after the update the default is %s", got)
	}
	if got := rungvxGains("v0.30.10042026113000"); len(got) != 3 {
		t.Errorf("rungvxGains(v0.30) = %q", got)
	}
	if got := rungvxGains("v0.32.10002026113000"); len(got) != 1 {
		t.Errorf("rungvxGains(v0.32) = %q", got)
	}
	if got := append(rungvxGains("v0.34.10002026113000"), rungvxGains("devel")...); len(got) != 0 {
		t.Errorf("rungvxGains of a current or unknown version = %q", got)
	}
}

// A cluster on an older release than new ones are made with is shown the
// step to take now: the release itself, or the next minor version when
// more than one lies between, and nothing when it is not behind.
func TestClusterUpgradeGoesOneMinorAtATime(t *testing.T) {
	const to = "rancher/k3s:v1.37.3-k3s1"
	for _, c := range []struct{ from, next string }{
		{"rancher/k3s:v1.33.1-k3s1", "rancher/k3s:v1.34.13-k3s1"},
		{"rancher/k3s:v1.36.7-k3s1", to},
		{"rancher/k3s:v1.37.1-k3s1", to},
		{to, ""},
		{"rancher/k3s:v1.38.0-k3s1", ""},
		{"example.com/k3s:custom", ""},
	} {
		u := clusterUpgradeOf(c.from, to, nil, false)
		if u.Next != c.next || (c.next != "") != (u.To == to) {
			t.Errorf("clusterUpgradeOf(%s) = %+v, want the step %q", c.from, u, c.next)
		}
	}
	// With no release of the minor version between, there is no step to offer.
	only := []recipes.K3sVersion{{Image: to}}
	if u := clusterUpgradeOf("rancher/k3s:v1.33.1-k3s1", to, only, false); u.Next != "" {
		t.Errorf("with no release between: %+v", u)
	}
	// On a rungvx that is old for k3s the step is a release that one runs:
	// of v1.32, one before v1.32.6.
	some := []recipes.K3sVersion{{Image: "rancher/k3s:v1.32.9-k3s1"}, {Image: "rancher/k3s:v1.32.3-k3s1"}, {Image: "rancher/k3s:v1.31.4-k3s1"}}
	if u := clusterUpgradeOf("rancher/k3s:v1.31.4-k3s1", recipes.K3sLegacyImage, some, true); u.Next != "rancher/k3s:v1.32.3-k3s1" {
		t.Errorf("on an old rungvx: %+v", u)
	}
	if u := clusterUpgradeOf("rancher/k3s:v1.31.4-k3s1", recipes.K3sLegacyImage, some[:1], true); u.Next != "" {
		t.Errorf("on an old rungvx with no release it runs: %+v", u)
	}
	if u := clusterUpgradeOf("rancher/k3s:v1.31.4-k3s1", to, some, false); u.Next != "rancher/k3s:v1.32.9-k3s1" {
		t.Errorf("on a new rungvx: %+v", u)
	}
}
