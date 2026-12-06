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
		m.Engine.Set(Engine{Path: "/opt/gvx/rungvx", Checked: true, Version: rungv.Version{Program: "rungvx", Version: v}})
	}
	engine("v0.34.10002026113000")
	if got := m.DefaultK3sImage(); got != recipes.K3sImage {
		t.Errorf("on v0.34 the default is %s", got)
	}
	engine("v0.30.10042026113000")
	if got := m.DefaultK3sImage(); got != recipes.K3sLegacyImage {
		t.Errorf("on v0.30 the default is %s", got)
	}
	// What the settings name stays, and the recipe's own is not kept as a
	// choice: the default goes on following the recipe.
	m.SetDefaultK3sImage("rancher/k3s:v1.32.3-k3s1")
	if got := m.DefaultK3sImage(); got != "rancher/k3s:v1.32.3-k3s1" {
		t.Errorf("the chosen default is %s", got)
	}
	m.SetDefaultK3sImage(recipes.K3sLegacyImage)
	if got := ggui.Peek(m.Settings).K3sImage; got != "" {
		t.Errorf("the recipe's own release is kept in the settings as %q", got)
	}
	engine("v0.34.10002026113000")
	if got := m.DefaultK3sImage(); got != recipes.K3sImage {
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
