package ui

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/registry"
)

func TestHelmTabAndArtifactHubDialog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/packages/search":
			_, _ = w.Write([]byte(`{
				"packages": [
					{
						"package_id": "p1",
						"name": "redis",
						"normalized_name": "redis",
						"version": "19.5.0",
						"app_version": "7.2.5",
						"description": "In-memory data structure store",
						"stars": 320,
						"repository": {
							"name": "bitnami",
							"display_name": "Bitnami",
							"url": "oci://registry-1.docker.io/bitnamicharts",
							"verified_publisher": true
						}
					}
				]
			}`))
		case "/api/v1/packages/helm/bitnami/redis/19.5.0":
			_, _ = w.Write([]byte(`{
				"package_id": "p1",
				"name": "redis",
				"normalized_name": "redis",
				"version": "19.5.0",
				"default_values": "architecture: standalone\n",
				"repository": {
					"name": "bitnami",
					"url": "oci://registry-1.docker.io/bitnamicharts",
					"verified_publisher": true
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Cleanup(artifacthub.Endpoint(srv.URL))

	m, p, _ := kubeModel(t, true)
	m.Offline = true
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Pods, Listing[kubeapi.Pod]{Loaded: true}) })
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.HelmReleases, Listing[kubeapi.HelmRelease]{
			Loaded: true,
			Items: []kubeapi.HelmRelease{
				{
					Name:           "cert-manager",
					Namespace:      "cert-manager",
					Chart:          "cert-manager",
					Repo:           "https://charts.jetstack.io",
					Version:        "v1.16.2",
					Status:         "deployed",
					Revision:       1,
					ManagedByK3s:   true,
					ChartNamespace: kubeapi.HelmChartNamespace,
				},
			},
		})
	})
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageHelm) })
	for range 3 {
		p.Frame()
	}

	shows := func(text string) bool {
		for _, n := range p.Semantics().All() {
			if n.Name == text {
				return true
			}
		}
		return false
	}
	if !shows("cert-manager") || !shows("v1.16.2") {
		t.Fatalf("Helm tab missing release row:\n%s", p.Semantics())
	}

	// Open Artifact Hub browser and search.
	m.Offline = false
	ggui.RunAction(func(u ggui.UI) { m.OpenHelmInstall(u) })
	settle(t, p, func() bool { return len(snapshot(m.HelmSearchResults)) == 1 }, "artifacthub search results")
	pkgs := snapshot(m.HelmSearchResults)
	if pkgs[0].Name != "redis" || !pkgs[0].Verified() {
		t.Fatalf("unexpected search result: %+v", pkgs[0])
	}

	// Pick the OCI chart and confirm detail + default values load.
	ggui.RunAction(func(u ggui.UI) { m.PickArtifactHubPackage(u, pkgs[0]) })
	settle(t, p, func() bool { return snapshot(m.HelmSelected).DefaultValues != "" }, "artifacthub package detail")
	if got := snapshot(m.HelmChartName); got != "oci://registry-1.docker.io/bitnamicharts/redis" {
		t.Fatalf("HelmChartName = %q", got)
	}
	if got := snapshot(m.HelmChartRepo); got != "" {
		t.Fatalf("HelmChartRepo = %q, want empty for OCI chart", got)
	}
	ggui.RunAction(func(u ggui.UI) { m.LoadDefaultHelmValues(u) })
	if got := snapshot(m.HelmValues); got != "architecture: standalone\n" {
		t.Fatalf("HelmValues = %q", got)
	}
	// Picking a chart goes on to the second step: what it is installed
	// as, with the chart that was picked told and no search.
	p.Frame()
	if snapshot(m.HelmInstallStep) != HelmStepSettings {
		t.Fatalf("picking a chart should go on to its settings")
	}
	if _, ok := p.Semantics().Find(ggui.RoleTextField, "Search Artifact Hub"); ok || !shows("Settings and install") {
		t.Errorf("the second step should be the settings alone:\n%s", p.Semantics())
	}
	if _, ok := p.Semantics().Find(ggui.RoleButton, "Install"); !ok {
		t.Errorf("the second step should install:\n%s", p.Semantics())
	}
	// Back is the first step again: the search, with what was found.
	p.Tap("Back")
	p.Frame()
	if _, ok := p.Semantics().Find(ggui.RoleTextField, "Search Artifact Hub"); !ok || !shows("Verified publishers only") || !shows("1 chart") {
		t.Errorf("the first step should search Artifact Hub:\n%s", p.Semantics())
	}
	if _, ok := p.Semantics().Find(ggui.RoleButton, "Install"); ok {
		t.Errorf("the first step should not install yet:\n%s", p.Semantics())
	}
	// A chart may be named by hand: the settings open with none picked.
	p.Tap("Name a chart myself")
	p.Frame()
	if snapshot(m.HelmInstallStep) != HelmStepSettings || snapshot(m.HelmSelected).Name != "" {
		t.Errorf("naming a chart by hand should open the settings with none picked")
	}
	// Opening the dialog again starts at the first step.
	ggui.RunAction(func(u ggui.UI) { m.OpenHelmInstall(u) })
	if snapshot(m.HelmInstallStep) != HelmStepChart {
		t.Errorf("the install dialog should open at choosing a chart")
	}

	// Open upgrade mode for an existing release.
	ggui.RunAction(func(u ggui.UI) { m.OpenHelmUpgrade(u, snapshot(m.HelmReleases).Items[0]) })
	p.Frame()
	if !snapshot(m.HelmEditingExisting) || snapshot(m.HelmReleaseName) != "cert-manager" {
		t.Fatalf("OpenHelmUpgrade did not prefill existing release")
	}
	// A release there is has the form alone: no search, and Upgrade.
	if _, ok := p.Semantics().Find(ggui.RoleTextField, "Search Artifact Hub"); ok || shows("Verified publishers only") {
		t.Errorf("configuring a release should not search Artifact Hub:\n%s", p.Semantics())
	}
	if _, ok := p.Semantics().Find(ggui.RoleButton, "Upgrade"); !ok {
		t.Errorf("configuring a release should offer Upgrade:\n%s", p.Semantics())
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.HelmInstallOpen, false) })
	p.Frame()

	// The tab counts what its view lists: with the System switch off, a
	// cluster with k3s's own releases alone says there is none of the
	// user's, and how many are behind the switch.
	ggui.RunAction(func(u ggui.UI) {
		u.Set(m.HelmReleases, Listing[kubeapi.HelmRelease]{Loaded: true, Items: []kubeapi.HelmRelease{
			{Name: "traefik", Namespace: "kube-system", ChartNamespace: "kube-system", Chart: "traefik", Status: "deployed", ManagedByK3s: true},
		}})
	})
	p.Frame()
	if shows("traefik") || !shows("No Helm releases yet") || !shows("1 system release hidden by the switch above.") {
		t.Errorf("Helm with the system's release alone:\n%s", p.Semantics())
	}
	p.Tap("Show system")
	p.Frame()
	if !shows("traefik") || shows("No Helm releases yet") {
		t.Errorf("Show system should list traefik:\n%s", p.Semantics())
	}
}

func TestLoadK3sVersionsFromRegistry(t *testing.T) {
	arch := runtime.GOARCH
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/repositories/rancher/k3s/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"results":[
			{"name":"v1.37.3-k3s1","images":[{"os":"linux","architecture":"` + arch + `"}]},
			{"name":"v1.37.3-rc1-k3s1","images":[{"os":"linux","architecture":"` + arch + `"}]},
			{"name":"v1.36.7-k3s1","images":[{"os":"linux","architecture":"` + arch + `"}]},
			{"name":"v1.35.9-k3s1","images":[{"os":"linux","architecture":"s390x"}]}
		]}`))
	}))
	defer srv.Close()
	t.Cleanup(registry.Endpoints(srv.URL, srv.URL))

	m, p, _ := kubeModel(t, false)
	ggui.RunAction(func(u ggui.UI) { m.OpenNewCluster(u) })
	settle(t, p, func() bool { return len(snapshot(m.K3sVersions)) == 2 }, "k3s versions from registry")
	got := snapshot(m.K3sVersions)
	if got[0].Image != "rancher/k3s:v1.37.3-k3s1" || got[1].Image != "rancher/k3s:v1.36.7-k3s1" {
		t.Fatalf("K3sVersions = %+v", got)
	}
}
