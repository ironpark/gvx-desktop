package main

import (
	"os"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/dev/record"
	"github.com/ironpark/ggui/fonts/gofont"
	uitheme "github.com/ironpark/ggui/ui/theme"

	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/registry"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/store"
	"github.com/ironpark/gvx-desktop/internal/ui"
)

// tourStart is the time the tour's clock reads, as renderScreens's does.
var tourStart = time.Date(2026, 11, 16, 15, 30, 0, 0, time.Local)

// The README's animation is a walk through the app with demo data, as
// renderScreens draws it, with the app's motion and nothing captured from
// the screen. ggui record draws it from the repository's root (main calls
// record.Main) as frames on a transparent backdrop, which img2webp makes an
// animated WebP of; DEVELOPMENT.md has the two commands:
//
//	ggui record --frames DIR --backdrop transparent --width 1040 --frame mac --fps 15
//
// It is drawn at twice its size, as a Retina display shows it, and scaled
// down, which reads sharper than drawing it at 1x.
//
// The walk: the Overview and a chart set to another metric from its menu;
// a sandbox's logs and its Network tab; a build's trace; the networks as
// a map; the cluster's pods and Helm releases; the command palette, in
// the light theme and back.
func init() {
	var (
		m    *ui.Model
		dir  string
		dark *ggui.StateValue[bool]
	)
	record.Register(record.Tour{
		Size:  ggui.Sz(1280, 800),
		Scale: 2,
		// Drawn as the window it is on a Mac: no title bar, the window
		// buttons over the sidebar.
		Frame:          record.FrameMac,
		TitlebarHidden: true,
		Start:          tourStart,
		Setup: func(p *ggui.Probe) {
			rungv.HomeDir = func() (string, error) { return demoHome, nil }
			// A probe has no system fonts: without a mono font of its own the
			// terminal would space Go Regular out over a grid.
			ggui.SetDefaultMonoFont(gofont.Mono())
			var err error
			if dir, err = os.MkdirTemp("", "gvxd-tour"); err != nil {
				panic(err)
			}
			st := store.Store{Dir: dir}
			if err := st.SaveSandboxes(demoSpecs()); err != nil {
				panic(err)
			}
			set := store.DefaultSettings()
			set.Theme, set.Language = "dark", "en"
			_ = st.SaveSettings(set)

			m = ui.NewModel(st, dir)
			m.Offline = true
			m.Attach(p)
			ggui.RunAction(func(u ggui.UI) {
				demoState(u, m, tourStart)
				u.Set(m.Forwards, demoForwards())
				u.Set(m.HelmReleases, ui.Listing[kubeapi.HelmRelease]{Loaded: true, Items: demoHelm(tourStart)})
			})
			dark = ggui.State(true)
		},
		Build: func() ggui.Widget {
			darkTheme, lightTheme := ui.Themes()
			return uitheme.Provide(ggui.Map(dark, func(dark bool) *uitheme.Theme {
				if dark {
					return darkTheme
				}
				return lightTheme
			}), ui.Build(m))
		},
		Script: func(r *record.Recorder) {
			defer os.RemoveAll(dir)
			const look, glance = 1000 * time.Millisecond, 500 * time.Millisecond
			// press glides the cursor to a point of the window and clicks
			// there, and tap to what has a label: the tour goes through
			// the app as a person would, by its sidebar and its buttons.
			press := func(x, y float64, then time.Duration) {
				r.MoveTo(ggui.Pt(x, y), 550*time.Millisecond)
				r.Click()
				r.Hold(then)
			}
			tap := func(label string, then time.Duration) {
				r.ClickLabel(label)
				r.Hold(then)
			}
			// The sidebar's rows, top to bottom, and the header's buttons.
			const side = 70.0
			const (
				overview, sandboxes, builds, networks, kubernetes = 75.0, 111.0, 299.0, 335.0, 451.0
				header, palette, theme                            = 26.0, 1040.0, 1231.0
			)

			// The Overview, down to its charts; the first is set to show
			// the network from its menu.
			r.Hold(look)
			r.MoveTo(ggui.Pt(740, 520), 450*time.Millisecond)
			r.Scroll(ggui.Pt(0, -22), 800*time.Millisecond)
			r.Hold(glance)
			tap("Options of CPU", glance)
			tap("Network", look)
			r.Key("escape")
			r.Hold(glance / 2)

			// A sandbox: its logs, then what it sends and receives and its
			// firewall, in a sheet made as tall as the page.
			press(side, sandboxes, glance)
			tap("web", 800*time.Millisecond)
			tap("Make the details taller", glance/2)
			// Up to the tabs between two columns of the list under the
			// sheet, whose headers would show their tips on the way.
			r.MoveTo(ggui.Pt(690, 300), 350*time.Millisecond)
			tap("Network", look+glance/2)
			tap("Close the details", glance/2)
			tap("New sandbox", 1100*time.Millisecond)
			r.Key("escape")
			r.Hold(glance / 2)

			// A build: its timing, and its trace as a waterfall.
			press(side, builds, glance)
			tap("shop/api:latest", 800*time.Millisecond)
			tap("Trace", look)

			// The networks, as a map of what reaches what.
			press(side, networks, glance)
			tap("Map", look+glance/2)

			// The cluster, its pods and its Helm releases.
			press(side, kubernetes, 700*time.Millisecond)
			tap("Pods", 800*time.Millisecond)
			tap("Helm", 900*time.Millisecond)

			// The command palette, in the light theme, and back to where
			// the tour began.
			r.MoveTo(ggui.Pt(theme, header), 550*time.Millisecond)
			r.Then(700*time.Millisecond, func() { ggui.RunAction(func(u ggui.UI) { u.Set(dark, false) }) })
			press(palette, header, 900*time.Millisecond)
			r.Key("escape")
			r.Hold(glance / 2)
			press(side, overview, 700*time.Millisecond)
			r.MoveTo(ggui.Pt(theme, header), 550*time.Millisecond)
			r.Then(glance, func() { ggui.RunAction(func(u ggui.UI) { u.Set(dark, true) }) })
		},
	})
}

// demoHome stands for the home directory in the pictures.
const demoHome = "/Users/me"

// demoSearch is what a registry would answer a search for nginx.
func demoSearch() []registry.Result {
	return []registry.Result{
		{Name: "nginx", Description: "Official build of Nginx.", Stars: 21422, Pulls: 13593185359, Official: true},
		{Name: "nginx/nginx-ingress", Description: "NGINX and NGINX Plus Ingress Controllers for Kubernetes", Stars: 124, Pulls: 1088795042},
		{Name: "nginx/nginx-prometheus-exporter", Description: "NGINX Prometheus Exporter for NGINX and NGINX Plus", Stars: 53, Pulls: 92683082},
		{Name: "bitnami/nginx", Description: "Bitnami Secure Image for nginx", Stars: 208, Pulls: 310412345},
		{Name: "nginxinc/nginx-unprivileged", Description: "Unprivileged NGINX Dockerfiles", Stars: 189, Pulls: 912000111},
		{Name: "linuxserver/nginx", Description: "An Nginx container, brought to you by LinuxServer.io.", Stars: 231, Pulls: 43000000},
	}
}
