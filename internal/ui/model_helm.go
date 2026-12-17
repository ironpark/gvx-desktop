package ui

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/helmchart"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
)

func helmReleasesEqual(a, b Listing[kubeapi.HelmRelease]) bool {
	return a.Err == b.Err && a.Loaded == b.Loaded && slices.EqualFunc(a.Items, b.Items, kubeapi.HelmRelease.Equal)
}

func artifactHubPackagesEqual(a, b []artifacthub.Package) bool {
	return slices.Equal(a, b)
}

// The steps of installing a chart: which chart, then what it is installed
// as and with which values.
const (
	HelmStepChart = iota
	HelmStepSettings
)

// OpenHelmInstall opens the Helm install dialog at its first step, the
// Artifact Hub chart browser.
func (m *Model) OpenHelmInstall(u ggui.UI) {
	u.Set(m.HelmInstallStep, HelmStepChart)
	u.Set(m.HelmValuesNote, "")
	u.Set(m.HelmCheckErr, "")
	u.Set(m.HelmEditingExisting, false)
	u.Set(m.HelmInstallErr, "")
	u.Set(m.HelmInstallBusy, false)
	u.Set(m.HelmReleaseName, "")
	u.Set(m.HelmTargetNS, "default")
	u.Set(m.HelmChartRepo, "")
	u.Set(m.HelmChartName, "")
	u.Set(m.HelmChartVersion, "")
	u.Set(m.HelmValues, "")
	u.Set(m.HelmSelected, artifacthub.PackageDetail{})
	u.Set(m.HelmInstallOpen, true)
	if len(u.Peek(m.HelmSearchResults)) == 0 && !m.Offline {
		m.SearchArtifactHub(u)
	}
}

// OpenHelmUpgrade opens the Helm dialog pre-filled to edit values or upgrade
// an existing k3s-managed HelmChart release.
func (m *Model) OpenHelmUpgrade(u ggui.UI, rel kubeapi.HelmRelease) {
	u.Set(m.HelmValuesNote, "")
	u.Set(m.HelmCheckErr, "")
	u.Set(m.HelmEditingExisting, true)
	u.Set(m.HelmInstallErr, "")
	u.Set(m.HelmInstallBusy, false)
	u.Set(m.HelmReleaseName, rel.Name)
	ns := rel.Namespace
	if ns == "" {
		ns = "default"
	}
	u.Set(m.HelmTargetNS, ns)
	u.Set(m.HelmChartRepo, rel.Repo)
	u.Set(m.HelmChartName, rel.Chart)
	u.Set(m.HelmChartVersion, rel.Version)
	u.Set(m.HelmValues, rel.ValuesContent)
	u.Set(m.HelmSelected, artifacthub.PackageDetail{})
	u.Set(m.HelmInstallOpen, true)
}

// FixHelmValues opens a release's values with the ones its chart says it
// needs in them, empty, for the user to fill in.
func (m *Model) FixHelmValues(u ggui.UI, rel kubeapi.HelmRelease, missing []string) {
	m.OpenHelmUpgrade(u, rel)
	m.AddHelmValues(u, missing)
}

// HelmSettingsStep goes on to what a chart is installed as: with the chart
// that was picked, or with none for one that is named by hand.
func (m *Model) HelmSettingsStep(u ggui.UI) { u.Set(m.HelmInstallStep, HelmStepSettings) }

// HelmChartStep goes back to choosing a chart.
func (m *Model) HelmChartStep(u ggui.UI) {
	u.Set(m.HelmInstallErr, "")
	u.Set(m.HelmCheckErr, "")
	u.Set(m.HelmInstallStep, HelmStepChart)
}

// openListedHelm shows the install of the release that was just asked
// for, once the cluster lists it and while its page still shows.
func (m *Model) openListedHelm(u ggui.UI) {
	key := m.helmOpenWhenListed
	if key == "" {
		return
	}
	rel, ok := chosenHelm(u.Peek(m.HelmReleases).Items, key)
	if !ok {
		return
	}
	m.helmOpenWhenListed = ""
	if u.Peek(m.Page) != PageHelm || u.Peek(m.HelmInstallOpen) {
		return
	}
	m.OpenHelmRelease(u, rel)
	u.Set(m.HelmTab, HelmTabInstall)
	if u.Peek(m.SheetHeight) < helmInstallHeight {
		u.Set(m.SheetHeight, helmInstallHeight)
	}
	m.LoadHelmLog(u)
}

// SearchArtifactHub queries Artifact Hub for Helm charts matching HelmSearchQuery.
func (m *Model) SearchArtifactHub(u ggui.UI) {
	if m.Offline {
		return
	}
	query := strings.TrimSpace(u.Peek(m.HelmSearchQuery))
	verified := u.Peek(m.HelmVerifiedOnly)
	u.Set(m.HelmSearching, true)
	u.Set(m.HelmSearchErr, "")
	var pkgs []artifacthub.Package
	m.async(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		pkgs, err = artifacthub.Search(ctx, query, artifacthub.SearchOptions{
			Limit:        20,
			VerifiedOnly: verified,
		})
		return err
	}, func(u ggui.UI, err error) {
		u.Set(m.HelmSearching, false)
		if err != nil {
			u.Set(m.HelmSearchErr, err.Error())
			return
		}
		u.Set(m.HelmSearchResults, pkgs)
	})
}

// PickArtifactHubPackage selects a chart from Artifact Hub search results,
// pre-filling install fields and fetching its versions and default values.yaml.
func (m *Model) PickArtifactHubPackage(u ggui.UI, pkg artifacthub.Package) {
	repo, chart := pkg.ChartSource()
	u.Set(m.HelmChartRepo, repo)
	u.Set(m.HelmChartName, chart)
	u.Set(m.HelmChartVersion, pkg.Version)
	if strings.TrimSpace(u.Peek(m.HelmReleaseName)) == "" || !u.Peek(m.HelmEditingExisting) {
		u.Set(m.HelmReleaseName, pkg.NormalizedName)
		if pkg.NormalizedName == "" {
			u.Set(m.HelmReleaseName, pkg.Name)
		}
	}
	u.Set(m.HelmSelected, artifacthub.PackageDetail{Package: pkg})
	u.Set(m.HelmInstallErr, "")
	u.Set(m.HelmInstallStep, HelmStepSettings)
	if m.Offline {
		return
	}
	u.Set(m.HelmDetailLoading, true)
	slug := pkg.Slug()
	var detail artifacthub.PackageDetail
	m.async(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		detail, err = artifacthub.GetPackage(ctx, pkg.Repository.Name, pkg.NormalizedName, pkg.Version)
		return err
	}, func(u ggui.UI, err error) {
		u.Set(m.HelmDetailLoading, false)
		if err != nil || u.Peek(m.HelmSelected).Slug() != slug {
			return
		}
		u.Set(m.HelmSelected, detail)
		r, ch := detail.ChartSource()
		if ch != "" {
			u.Set(m.HelmChartRepo, r)
			u.Set(m.HelmChartName, ch)
		}
	})
}

// LoadDefaultHelmValues copies the selected Artifact Hub chart's default
// values.yaml into the values editor.
func (m *Model) LoadDefaultHelmValues(u ggui.UI) {
	d := u.Peek(m.HelmSelected)
	if strings.TrimSpace(d.DefaultValues) != "" {
		u.Set(m.HelmValues, d.DefaultValues)
	}
}

// helmArchive is a packaged chart that was fetched, and where from.
type helmArchive struct {
	mu   sync.Mutex
	key  string
	data []byte
}

// checkHelmChart fetches a chart and renders it as a release. refused is
// what helm would fail with, in its words; err says the chart could not
// be fetched, and so not checked.
func (m *Model) checkHelmChart(ctx context.Context, src helmchart.Source, rel helmchart.Release) (refused string, err error) {
	key := src.Repo + "\n" + src.Chart + "\n" + src.Version + "\n" + src.ContentURL
	m.helmFetched.mu.Lock()
	data := m.helmFetched.data
	if m.helmFetched.key != key {
		data = nil
	}
	m.helmFetched.mu.Unlock()
	if data == nil {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		if data, err = helmchart.Fetch(ctx, src); err != nil {
			return "", err
		}
		m.helmFetched.mu.Lock()
		m.helmFetched.key, m.helmFetched.data = key, data
		m.helmFetched.mu.Unlock()
	}
	if err := helmchart.Check(data, rel); err != nil {
		return err.Error(), nil
	}
	return "", nil
}

// helmProblemOfCheck reads what rendering a chart here told as helm's own
// failure is read.
func helmProblemOfCheck(refused string) helmProblem {
	if refused == "" {
		return helmProblem{}
	}
	return helmProblemOf(strings.Split("Error: INSTALLATION FAILED: "+refused, "\n"))
}

// AddHelmValues puts the values a chart says it needs in the values that
// are being written, empty, for the user to fill in.
func (m *Model) AddHelmValues(u ggui.UI, missing []string) {
	if len(missing) == 0 {
		return
	}
	u.Set(m.HelmValues, yamlWithPaths(u.Peek(m.HelmValues), missing))
	u.Set(m.HelmValuesNote, tr("Added to the values for you to fill in: %s", strings.Join(missing, ", ")))
	u.Set(m.HelmCheckErr, "")
}

// SubmitHelmInstall installs or upgrades the configured HelmChart via
// k3s's built-in helm-controller. The chart is rendered here with the
// values first, as helm will render it: what it would fail with is told
// in place of installing.
func (m *Model) SubmitHelmInstall(u ggui.UI) { m.submitHelm(u, true) }

// SubmitHelmInstallUnchecked installs what rendering the chart here
// refused: the cluster's helm has the last word.
func (m *Model) SubmitHelmInstallUnchecked(u ggui.UI) { m.submitHelm(u, false) }

func (m *Model) submitHelm(u ggui.UI, check bool) {
	name := strings.TrimSpace(u.Peek(m.HelmReleaseName))
	chart := strings.TrimSpace(u.Peek(m.HelmChartName))
	if name == "" || chart == "" || u.Peek(m.HelmInstallBusy) {
		return
	}
	req := kubeapi.HelmInstallRequest{
		ReleaseName:     name,
		TargetNamespace: strings.TrimSpace(u.Peek(m.HelmTargetNS)),
		Repo:            strings.TrimSpace(u.Peek(m.HelmChartRepo)),
		Chart:           chart,
		Version:         strings.TrimSpace(u.Peek(m.HelmChartVersion)),
		ValuesContent:   u.Peek(m.HelmValues),
	}
	editing := u.Peek(m.HelmEditingExisting)
	u.Set(m.HelmInstallErr, "")
	u.Set(m.HelmCheckErr, "")
	// Without a cluster nothing is fetched either, but by a test's own.
	checker := m.helmCheck
	if checker == nil && !m.Offline {
		checker = m.checkHelmChart
	}
	if !check {
		checker = nil
	}
	if m.Offline && checker == nil {
		u.Set(m.HelmInstallOpen, false)
		m.toastOK(u, tr("Installed %s", name), "")
		return
	}
	src := helmchart.Source{Repo: req.Repo, Chart: req.Chart, Version: req.Version}
	// Artifact Hub told where the archive of the version it showed is.
	if d := u.Peek(m.HelmSelected); d.ContentURL != "" && d.Version == req.Version {
		if r, c := d.ChartSource(); r == req.Repo && c == req.Chart {
			src.ContentURL = d.ContentURL
		}
	}
	rel := helmchart.Release{Name: req.ReleaseName, Namespace: req.TargetNamespace, Values: req.ValuesContent, Upgrade: editing}
	if nodes := u.Peek(m.KubeNodes); len(nodes) > 0 {
		rel.KubeVersion = nodes[0].Status.NodeInfo.KubeletVersion
	}
	u.Set(m.HelmInstallBusy, true)
	file := m.activeKubeconfig()
	offline := m.Offline
	refused := ""
	m.async(func(ctx context.Context) error {
		var c *kubeapi.Client
		if !offline {
			var err error
			if c, err = kubeapi.Open(file); err != nil {
				return err
			}
			defer c.Close()
		}
		if checker != nil {
			// A chart may render by what the cluster serves: one that
			// does not tell is not what the chart is held to.
			ok := true
			if c != nil {
				apiCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				versions, err := c.APIVersions(apiCtx)
				cancel()
				rel.APIVersions, ok = versions, err == nil
			}
			if ok {
				// A chart that cannot be fetched from here is left to
				// the cluster's helm, which may reach what this cannot.
				if r, err := checker(ctx, src, rel); err == nil && r != "" {
					refused = r
					return nil
				}
			}
		}
		if c == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.InstallHelmChart(ctx, req)
	}, func(u ggui.UI, err error) {
		u.Set(m.HelmInstallBusy, false)
		if err != nil {
			u.Set(m.HelmInstallErr, err.Error())
			return
		}
		if refused != "" {
			u.Set(m.HelmCheckErr, refused)
			return
		}
		u.Set(m.HelmInstallOpen, false)
		if editing {
			m.toastOK(u, tr("Updated %s", name), tr("k3s helm-controller is applying the chart changes."))
		} else {
			ns := req.TargetNamespace
			if ns == "" {
				ns = "default"
			}
			// What helm makes of the chart shows as it runs: what only
			// the cluster can refuse is told there.
			m.helmOpenWhenListed = ns + "/" + name
			m.toastOK(u, tr("Installing %s", name), tr("k3s helm-controller is deploying the chart into %s.", ns))
		}
		m.LoadPods(u)
	})
}

// AskUninstallHelm confirms and deletes a k3s-managed HelmChart release.
func (m *Model) AskUninstallHelm(u ggui.UI, rel kubeapi.HelmRelease) {
	if !rel.ManagedByK3s {
		return
	}
	m.Confirm(u,
		tr("Uninstall %s?", rel.Name),
		tr("Deletes the HelmChart resource so k3s uninstalls %s from namespace %s.", rel.Name, rel.Namespace),
		tr("Uninstall"),
		func(ggui.UI) {
			m.kubeDo(tr("Could not uninstall %s", rel.Name), func(ctx context.Context, c *kubeapi.Client) error {
				return c.DeleteHelmChart(ctx, rel.ChartNamespace, rel.Name)
			})
		},
	)
}

// ShowHelmInstallPods opens the Pods view on the helm-controller Job's
// pods, which are the system's whatever namespace the chart names.
func (m *Model) ShowHelmInstallPods(u ggui.UI, rel kubeapi.HelmRelease) {
	if rel.JobName == "" {
		return
	}
	u.Set(m.SystemPods, true)
	m.showPods(u, WorkloadRef{Kind: kubeapi.KindJob, Namespace: rel.ChartNamespace, Name: rel.JobName}, "")
}
