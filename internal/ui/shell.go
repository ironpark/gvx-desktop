package ui

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggfx"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/i18n"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ship/updater"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"
	"github.com/ironpark/svgx"

	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/registry"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// TitlebarHidden says whether the window draws its own title bar region:
// on macOS the content runs under a clear title bar, with the traffic
// lights over the sidebar's header.
var TitlebarHidden = runtime.GOOS == "darwin"

// Build is the root of the window. It builds the window again when the
// language changes: the words are chosen as the tree is built, and what
// the user was doing lives in the model, which stays. The tree is given
// the language's Localizer, which sets the language text is shaped in, and
// the words of ggui's own controls.
func Build(m *Model) ggui.Widget {
	return Mounted(m, ggui.View(m.Lang, func(lang string) ggui.Widget {
		SetLanguage(lang)
		return i18n.Provide(localizer(lang), ui.ProvideStrings(controlStrings(lang), build(m)))
	}))
}

func build(m *Model) ggui.Widget {
	// A container's or a pod's details are the Sandboxes page's sheet, and
	// the cluster's workloads and services tabs of the Kubernetes page: the
	// page stays as what it shows changes.
	shown := ggui.Map(m.Page, sidebarPage)
	pages := entering(shown, func(p string) ggui.Widget {
		switch p {
		case PageSandboxes:
			return sandboxesPage(m)
		case PageNetworks:
			return networksPage(m)
		case PageImages:
			return imagesPage(m)
		case PageBuilds:
			return buildsPage(m)
		case PageVolumes:
			return volumesPage(m)
		case PageSnapshots:
			return snapshotsPage(m)
		case PageDocker:
			return dockerPage(m)
		case PageKubernetes:
			return kubernetesPage(m)
		case PageSettings:
			return settingsPage(m)
		case PageLabs:
			return labsPage(m)
		case PageExtensions:
			return extensionsPage(m)
		}
		if extID, viewID, ok := ParseExtensionPage(p); ok {
			return extensionPage(m, extID, viewID)
		}
		return dashboardPage(m)
	})
	// The header has the window's width and one surface with the sidebar
	// under it: the brand over the sidebar, the page's title over its
	// content. The page is a panel set into that surface, with the status
	// bar at its foot.
	var menubar ggui.Widget = widget.EmptyBox()
	if !ggui.NativeMenuSupported() && m.appMenu != nil {
		menubar = ggui.View(m.Menus, func(MenuState) ggui.Widget { return ui.AppMenubar(m.appMenus()) })
	}
	main := widget.Box(widget.Column(
		menubar,
		header(m),
		widget.Expanded(widget.Row(
			sidebar(m),
			widget.Expanded(insetPanel(widget.Column(
				widget.Expanded(pages),
				ui.Divider(),
				statusBar(m),
			).Stretch())),
		).Align(widget.AlignStretch)),
	).Stretch()).Fill(colorChrome)

	var updateDlg ggui.Widget = widget.EmptyBox()
	if m.UpdateCtrl != nil {
		updateDlg = updater.Dialog(m.UpdateCtrl)
	}
	return widget.Stack(
		main,
		editorSheet(m),
		updateDlg,
		confirmDialog(m),
		pullDialog(m),
		explorerDialog(m),
		volumeDialog(m),
		networkDialog(m),
		forwardDialog(m),
		scaleDialog(m),
		yamlViewDialog(m),
		applyYAMLDialog(m),
		secretViewDialog(m),
		newClusterDialog(m),
		clusterVersionDialog(m),
		extInstallDialog(m),
		helmInstallDialog(m),
		quitDialog(m),
		palette(m),
	).Expand()
}

// dragRegion moves the window when pressed, standing in for the hidden
// title bar.
func dragRegion(child ggui.Widget) ggui.Widget {
	if !TitlebarHidden {
		return child
	}
	return widget.Pointer(child).OnDown(func(ggui.PointerEvent) {
		if w := ggui.CurrentWindow(); w != nil {
			w.StartDrag()
		}
	})
}

type sidebarExtKey struct {
	id        string
	viewID    string
	label     string
	icon      string
	badgeText string
	badgeTone string
	badgeTip  string
}

type sidebarKey struct {
	docker       bool // the Docker Engine runs: its networks can be opened
	extEnabled   bool
	hideOverview bool
	extItems     []sidebarExtKey
}

// sidebar is built again when the Networks item opens or closes or the
// Extensions items come or go, which a sidebar's entries are only as it is
// made; the sidebar carries its highlight and hover across.
func sidebar(m *Model) ggui.Widget {
	state := ggui.Derived(func(r ggui.Read) sidebarKey {
		lang := r.Get(m.Lang)
		var extItems []sidebarExtKey
		for _, info := range r.Get(m.Extensions) {
			if !info.State.CanRun() || len(info.Views) == 0 {
				continue
			}
			for _, v := range info.Views {
				lbl := info.LocalizedViewTitle(v.ID, lang)
				if lbl == "" {
					lbl = info.LocalizedName(lang)
				}
				ic := v.Icon
				if ic == "" {
					ic = info.Icon
				}
				extItems = append(extItems, sidebarExtKey{
					id:        info.ID,
					viewID:    v.ID,
					label:     lbl,
					icon:      ic,
					badgeText: info.Badge.Text,
					badgeTone: info.Badge.Tone,
					badgeTip:  info.Badge.Tooltip,
				})
			}
		}
		settings := r.Get(m.Settings)
		return sidebarKey{
			docker:       r.Get(m.ContainersOpen),
			extEnabled:   settings.Extensions,
			hideOverview: settings.HideOverview,
			extItems:     extItems,
		}
	}).WithEqual(func(a, b sidebarKey) bool {
		return a.docker == b.docker && a.extEnabled == b.extEnabled && a.hideOverview == b.hideOverview && slices.Equal(a.extItems, b.extItems)
	})
	return ggui.View(state, func(k sidebarKey) ggui.Widget {
		return sidebarFor(m, k.docker, k.extEnabled, k.hideOverview, k.extItems)
	})
}

// LabsSupported reports whether the current platform has any Labs features.
// Local HTTPS routing and the built-in MCP server work on macOS, Windows, and
// Linux; Rosetta amd64 builds remains Apple silicon macOS only inside Labs.
func LabsSupported() bool {
	return true
}

// sidebarWidth is the width of the sidebar, and of the brand over it in
// the header, which has room there after the window's buttons.
const sidebarWidth = 216

// sidebarPage is the sidebar's item a page is under: the page itself, or
// where what it lists has gone. The engine's containers are under
// Sandboxes, and what is in the cluster, its pods, workloads and services
// among them, under Kubernetes.
func sidebarPage(page string) string {
	switch page {
	case PageContainers:
		return PageSandboxes
	case PagePods, PageWorkloads, PageServices, PageIngresses, PageKubeResources, PageHelm:
		return PageKubernetes
	}
	return page
}

// sidebarFor is the sidebar: the overview and the sandboxes, what they are
// made of and keep under Resources, and what else starts them under
// Sources. docker says the Docker Engine runs, whose networks open then.
// The settings are not a place among these: the header opens them.
func sidebarFor(m *Model, docker, extEnabled, hideOverview bool, extItems []sidebarExtKey) ggui.Widget {
	nav := ggui.Bind(func(r ggui.Read) string { return sidebarPage(r.Get(m.Page)) }, m.Go)
	item := func(key, label string, g *icons.Glyph) ui.SidebarEntry {
		return ui.SidebarItem(key, label).Leading(glyph(g, 16)).Tooltip(label)
	}
	networks := item(PageNetworks, tr("Networks"), lucide.Network)
	if !docker {
		networks = networks.Disabled(true).Tooltip(tr("Networks show while the Docker Engine runs."))
	}
	var entries []ui.SidebarEntry
	if !hideOverview {
		entries = append(entries, item(PageDashboard, tr("Overview"), lucide.LayoutDashboard))
	}
	entries = append(entries,
		item(PageSandboxes, tr("Sandboxes"), lucide.Box).Action(runningBadge(ggui.Derived(func(r ggui.Read) int { return sandboxCounts(r, m).running }), func(n int) string { return trn(n, "%d sandbox running", "%d sandboxes running") })),
		ui.SidebarSection(tr("Resources")),
		// What is kept, then what makes it and what joins it: the first
		// three are ⌘3 to ⌘5, in this order.
		item(PageImages, tr("Images"), lucide.Layers),
		item(PageVolumes, tr("Volumes"), lucide.HardDrive),
		item(PageSnapshots, tr("Snapshots"), lucide.Camera),
		item(PageBuilds, tr("Builds"), lucide.Hammer).Action(runningBadge(m.ActiveBuilds, func(n int) string { return trn(n, "%d build running", "%d builds running") })),
		networks,
		ui.SidebarSection(tr("Sources")),
		item(PageDocker, "Docker", dockerIcon),
		item(PageKubernetes, "Kubernetes", lucide.ShipWheel),
	)
	if len(extItems) > 0 {
		entries = append(entries, ui.SidebarSection(tr("Extensions")).Collapsible().BindOpen(m.ExtNavOpen))
		for _, it := range extItems {
			tipText := it.label
			if it.badgeTip != "" {
				tipText = it.label + " — " + it.badgeTip
			}
			entry := ui.SidebarItem(ExtensionPage(it.id, it.viewID), it.label).
				Leading(extIcon(it.icon).Size(16)).
				Tooltip(tipText)
			if it.badgeText != "" {
				entry = entry.Badge(it.badgeText)
				if it.badgeTone != "" || it.badgeTip != "" {
					var badgeDot ggui.Widget = dot(toneColor(cmpTone(it.badgeTone, "muted")), 6)
					if it.badgeTip != "" {
						badgeDot = tip(badgeDot, it.badgeTip)
					}
					entry = entry.Action(badgeDot)
				}
			}
			entries = append(entries, entry)
		}
	}
	footer := []ui.SidebarEntry{}
	if LabsSupported() {
		footer = append(footer, item(PageLabs, tr("Labs"), lucide.FlaskConical))
	}
	if extEnabled {
		footer = append(footer, item(PageExtensions, tr("Extensions"), lucide.Puzzle))
	}

	// One surface with the header: the sidebar has the chrome's color and
	// no line at its edge, which the panel beside it draws.
	return uitheme.Override(func(t *uitheme.Tokens) { t.SidebarBorder = t.Sidebar },
		ui.Sidebar(nav, entries...).
			FooterItems(footer...).
			Width(sidebarWidth).
			Name(tr("Navigation")))
}

//go:embed mark.png
var markPNG []byte

// brandMark is the app's mark, the helmeted gopher of assets/, made into
// a picture the first time the window is built.
var brandMark = sync.OnceValue(func() *ggfx.Image {
	img, err := png.Decode(bytes.NewReader(markPNG))
	if err != nil {
		panic("ui: mark.png: " + err.Error())
	}
	return ggfx.NewImageFromImage(img)
})

// MarkPNG is the app's mark as a PNG, for what draws it outside the window.
func MarkPNG() []byte { return markPNG }

// gvxLogoSVG is GVX's astronaut-helmet mark for GVX sandboxes.
const gvxLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64"><g><path d="M35.3.2c1.5.2 3 .5 4.5.9 5.5 1.5 9.8 4.8 13.3 9.1.9 1.1 1.8 1.8 3.2 2.2 3.9 1.3 5.9 5 4.7 8.9-.1.3-.2.6-.3.8-1 1.4-.9 2.2-.8 3.5.7 6.3 0 12.5-1.5 18.7-.1.5-.2.9.2 1.4.9 1.1.8 2.2.2 3.4-2.2 4.5-5.6 7.7-10.2 9.7-.9.4-1.9.7-2.9 1.1-.4.2-.8.3-1 .8-.4 1.9-1.9 2.7-3.7 2.9-14.7 1.8-26.3-3.3-34-16.1-8.4-14.1-5-35.8 12-44.4C21.7 1.8 24.5.9 27.4.5c.3 0 1.2-.2 1.6-.2 2.2-.4 4-.4 6.3-.1z" fill="#262262"/><path d="M39.1 61c-11.7 1.8-23.3-4-29.7-15-6.5-11.3-5.2-28.2 6.3-37.5C25.8.3 41.3 1.2 50.2 10.6c.3.3.5.6 1 1.1-8.9-1.3-16.9-.2-23.3 6.4 3.7-1.2 7.3-2.4 11.2-3.1 4.9-.9 9.7-1.3 14.6-.4 2.2.4 4.3 1.1 4.9 3.7.1.6.3 1.2-.2 1.9-.8-1-1.8-1.3-2.9-1.2-8.4.3-16.9.5-25.2 1.8-4 .6-6.7 3.4-6.9 7.4-.1 3.2-.1 6.4.2 9.7 0 2.7 1.4 5.1 3.4 7.1 7.8 8.1 20.6 9.1 28.5 2.8.3-.2.5-.5 1-.4-1.1 2.8-2.9 5-5.2 6.6-6 4.3-12.5 4.6-19.3 2.3-3.9-1.3-7.1-3.7-10.5-5.9 1.7 3.3 4.3 5.6 7.5 7.4 3.2 1.8 6.6 2.6 10.1 3.2z" fill="#fefefe"/><path d="M57.4 30.3c.1 4.3-.6 8.4-1.4 12.4-.9 4.3-4.2 5.9-8 6.8-1.9.4-3.8.5-5.8.4-1.2-.1-1.2-.4-.6-1.3 3.1-4.2 5.3-8.8 6.4-14 .8-4 1-8.1.3-12.2-.2-1.1.1-1.4 1.2-1.4 1.7.1 3.5 0 5.2 0 1.1 0 1.6.3 1.8 1.4.6 2.6 1 5.4.9 7.9z" fill="#faaf3b"/><path d="M32.4 24.9c.9 1.8 1.7 3.4 3.5 4.3-1.5 1-2.8 2-3.5 3.9-.7-1.8-2-2.8-3.4-3.9 1.7-.9 2.7-2.3 3.4-4.3z" fill="#f8ae3b"/><path d="M39.4 35.8c-1.7-.8-1.1-1.7-.2-2.5 1.3 1.3 1.3 1.3.2 2.5z" fill="#eea73d"/><path d="M15.2 22.7c-1.2-.9-2.5-.8-3.7-.8.9-6 7.3-13.2 13.4-15-5.2 4-9.8 8.3-9.7 15.8z" fill="#272363"/><path d="M10.6 24.5c1.8-.6 3.3 0 4.5 1.6 2.1 2.7 2.2 7.3.3 10.3-1.2 1.9-2.7 2.5-4.7 2.1 3.5-1.4 4-4.4 3.9-7.5-.1-2.8-.7-5.5-4-6.5z" fill="#282463"/></g></svg>`

func rasterizeGVXLogo(px int) (*image.RGBA, error) {
	doc, err := svgx.Parse(strings.NewReader(gvxLogoSVG))
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, px, px))
	if err := doc.Draw(dst, doc.FitMatrix(float64(px), float64(px)), nil); err != nil {
		return nil, err
	}
	return dst, nil
}

// gvxMark rasterizes the multi-color GVX logo once at high resolution so it
// draws crisply on Retina displays without losing its colors.
var gvxMark = sync.OnceValue(func() *ggfx.Image {
	dst, err := rasterizeGVXLogo(128)
	if err != nil {
		panic("ui: gvx logo svg: " + err.Error())
	}
	return ggfx.NewImageFromImage(dst)
})

func gvxLogo(size float64) ggui.Widget {
	return widget.Image(gvxMark()).Size(size, size)
}

// AppVersion is the version of the app, which main sets.
var AppVersion = "dev"

// EngineLine says in a few words which rungvx the app runs sandboxes with,
// or that it has none.
func EngineLine(e Engine) string { return "rungvx · " + engineShort(e) }

// ShortVersion is a version of gvx without its build stamp.
func ShortVersion(v string) string { return shortVersion(v) }

// trafficLightsWidth is the room the window's close, minimise and zoom
// buttons take at the start of the top bar, where the title bar is hidden.
const trafficLightsWidth = 68

// pageDuration is how long a page takes to come in, leaveDuration how long
// the one before it took to go, and hoverDuration how long a surface takes
// to answer the pointer.
const (
	pageDuration  = 180 * time.Millisecond
	leaveDuration = 70 * time.Millisecond
	hoverDuration = 120 * time.Millisecond
)

func rgb(v uint32) color.RGBA {
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xff}
}

type storeSettings = store.Settings

func engineShort(e Engine) string {
	switch {
	case e.Loading && !e.Checked:
		return tr("Checking engine…")
	case e.Err != "":
		return tr("Engine unavailable")
	case len(e.Info.AvailableBackends) == 0:
		return tr("No backend")
	}
	v := engineVersion(e)
	if v == "" {
		v = "rungvx"
	}
	return v + " · " + e.Info.DefaultBackend
}

// headerHeight is the height of the header, which stands in for the title
// bar where that is hidden.
const headerHeight = 52

// header is the bar across the top of the window: the brand as wide as the
// sidebar under it, a draggable strip over the page, and at its end the
// command search, the settings and the theme. Page titles and actions live
// inside the content panel below.
func header(m *Model) ggui.Widget {
	// The brand starts where the page's panel does, over its edge: the
	// room before it, over the sidebar, is the window's buttons' where the
	// title bar is hidden.
	brand := dragRegion(widget.Box(widget.Row(
		widget.EmptyBox().Width(sidebarWidth),
		widget.Row(
			widget.Image(brandMark()).Size(26, 26),
			widget.Text("GVX Desktop").Size(15).Weight(ggui.WeightSemibold).NoWrap(),
		).Gap(9).Align(widget.AlignCenter),
	).Align(widget.AlignCenter)).Height(headerHeight))

	// The search is a field to look at and a button to use, with the keys
	// that open it at its end.
	search := ui.ButtonWith(widget.Row(
		glyph(lucide.Search, 14).Color(colorDim),
		widget.Expanded(widget.Text(tr("Search or run a command…")).Size(13).Weight(ggui.WeightRegular).Color(colorDim).NoWrap().Ellipsis()),
		widget.Box(widget.Text(modKey()+"K").Size(11).Weight(ggui.WeightRegular).Color(colorGray).NoWrap()).Pad(1, 6).Radius(4).Fill(uitheme.Secondary),
	).Gap(8).Align(widget.AlignCenter), func(u ggui.UI) { u.Set(m.PaletteQuery, ""); u.Set(m.PaletteOpen, true) }).
		Outline().Name(tr("Command palette"))

	// The settings open from here, and the button shows that they are open.
	settings := ggui.View(ggui.Map(m.Page, func(p string) bool { return p == PageSettings }), func(open bool) ggui.Widget {
		// Not named Settings alone: a page of an extension has a button of
		// that name for its own.
		b := iconButton(lucide.Settings, tr("Open Settings"), func(u ggui.UI) { m.Go(u, PageSettings) })
		if open {
			b = b.Secondary()
		}
		return tip(b, tr("Settings"))
	})
	theme := ggui.View(m.Settings, func(s storeSettings) ggui.Widget {
		g, next, label := lucide.Monitor, "light", tr("Theme: system")
		switch s.Theme {
		case "light":
			g, next, label = lucide.Sun, "dark", tr("Theme: light")
		case "dark":
			g, next, label = lucide.Moon, "system", tr("Theme: dark")
		}
		return tip(iconButton(g, label, func(u ggui.UI) { m.UpdateSettings(u, func(s *storeSettings) { s.Theme = next }) }), label)
	})
	room := widget.Expanded(dragRegion(widget.EmptyBox().Height(headerHeight)))
	return widget.Box(widget.Row(
		brand,
		room,
		widget.Box(search).Width(searchWidth),
		widget.EmptyBox().Width(8),
		// The settings are the last of the header, at the window's end.
		widget.Row(theme, settings).Gap(2).Align(widget.AlignCenter),
	).Align(widget.AlignCenter)).Pad(0, panelGap, 0, 0).Height(headerHeight)
}

// searchWidth is the width of the command search at the header's end.
const searchWidth = 300

func modKey() string {
	if runtime.GOOS == "darwin" {
		return "⌘"
	}
	return "Ctrl"
}

func diskTypeLabel(kind string) string {
	switch kind {
	case "Images":
		return tr("Images")
	case "Local Volumes":
		return tr("Volumes")
	case "Build Cache":
		return tr("Build Cache")
	}
	return kind
}

func engineTooltip(e Engine) string {
	if e.Err != "" {
		return e.Err
	}
	if !e.Checked {
		return tr("Looking for rungvx…")
	}
	return fmt.Sprintf(tr("%s · backends: %s · lockdown: %s"), e.Path, strings.Join(e.Info.AvailableBackends, ", "), e.Info.HostLockdown)
}

// statusBar is the line at the foot of the page's panel: whether the
// engine is there, which it is, and what everything running uses and
// keeps on disk.
func statusBar(m *Model) ggui.Widget {
	state := ggui.View(m.Engine, func(e Engine) ggui.Widget {
		c, text := colorGreen, tr("Engine running")
		switch {
		case e.Loading && !e.Checked:
			c, text = colorAmber, tr("Checking engine")
		case e.Err != "":
			c, text = colorRed, tr("Engine unavailable")
		case len(e.Info.AvailableBackends) == 0:
			c, text = colorRed, tr("No backend")
		}
		pill := ui.ButtonWith(widget.Row(dot(c, 6), widget.Text(text).Size(11.5).Color(colorDim).NoWrap()).Gap(7).Align(widget.AlignCenter),
			func(u ggui.UI) { m.Go(u, PageSettings) }).Ghost().Size(ui.ButtonExtraSmall).Name(text)
		return tip(pill, engineTooltip(e))
	})
	engine := ui.CaptionOf(ggui.Map(m.Engine, func(e Engine) string {
		if e.Err != "" || !e.Checked || len(e.Info.AvailableBackends) == 0 {
			return ""
		}
		return fmt.Sprintf(tr("rungvx %s · %s · %s lockdown"), engineVersion(e), e.Info.DefaultBackend, e.Info.HostLockdown)
	})).Size(11.5).Color(colorDim).NoWrap()
	usage := ui.CaptionOf(ggui.Derived(func(r ggui.Read) string {
		return usageTotal(r.Get(m.SandboxUsage), r.Get(m.ContainerUsage))
	})).Size(11.5).Color(colorDim).NoWrap()
	disk := ui.CaptionOf(ggui.Map(m.Disk, func(rows []rungv.DiskUsage) string {
		var parts []string
		for _, r := range rows {
			parts = append(parts, diskTypeLabel(r.Type)+" "+formatSize(r.Size))
		}
		return strings.Join(parts, " · ")
	})).Size(11.5).Color(colorDim).NoWrap()
	return widget.Box(widget.Row(
		state, engine, widget.Spacer(), usage, disk,
	).Gap(12).Align(widget.AlignCenter)).Pad(0, 28, 0, 20).Height(30)
}

// usageTotal is what everything running uses together, in a line; nothing
// while no page samples it. The containers count beside the sandboxes: the
// engine runs each as a sandbox of its own.
func usageTotal(sandboxes, containers map[string]Usage) string {
	var cpu float64
	var mem int64
	known, hasCPU := false, false
	for _, all := range []map[string]Usage{sandboxes, containers} {
		for _, u := range all {
			known = true
			mem += u.Memory
			if u.HasCPU {
				cpu, hasCPU = cpu+u.CPU, true
			}
		}
	}
	if !known {
		return ""
	}
	if !hasCPU {
		return tr("Memory %s", humanBytes(mem))
	}
	return tr("CPU %s · Memory %s", cpuText(cpu), humanBytes(mem))
}

// ---- Dialogs ------------------------------------------------------------

func confirmDialog(m *Model) ggui.Widget {
	head := widget.Row(
		ggui.View(m.ConfirmSafe, func(safe bool) ggui.Widget {
			if safe {
				return widget.Box(glyph(lucide.Info, 16).Color(colorBlue)).Pad(7).Radius(8).Fill(rgbA(0x3b82f6, 0x1c))
			}
			return widget.Box(glyph(lucide.TriangleExclamationPoint, 16).Color(colorRed)).Pad(7).Radius(8).Fill(rgbA(0xef4444, 0x1c))
		}),
		widget.Expanded(ui.HeadingOf(m.ConfirmTitle).Size(17)),
	).Gap(10).Align(widget.AlignCenter)
	return presented(m.ConfirmOpen, ui.Dialog("", widget.Column(
		head,
		ui.CaptionOf(m.ConfirmText),
	).Gap(12).Stretch()).Width(440).Dismissible(false).Name(tr("Confirm")).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.ConfirmOpen, false) }).Outline(),
		ggui.View(m.ConfirmSafe, func(safe bool) ggui.Widget {
			b := ui.ButtonWith(widget.TextOf(m.ConfirmLabel), func(u ggui.UI) {
				u.Set(m.ConfirmOpen, false)
				m.RunConfirmed(u)
			}).BindName(m.ConfirmLabel)
			if !safe {
				b = b.Destructive()
			}
			return b
		}),
	))
}

func pullDialog(m *Model) ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		// What is typed is searched for, once the typing pauses.
		b.Watch(m.PullRef, func(u ggui.UI, _ string) ggui.Cleanup {
			m.SearchTyped(u)
			return nil
		})
		b.Watch(m.PullOpen, func(u ggui.UI, _ bool) ggui.Cleanup {
			m.SearchTyped(u)
			return nil
		})
		b.Watch(m.Pulling, func(u ggui.UI, _ bool) ggui.Cleanup {
			m.SearchTyped(u)
			return nil
		})
		b.Watch(ggui.Debounced(m.searchWaiting(), searchDelay), func(u ggui.UI, a *searchAsk) ggui.Cleanup {
			m.searchPaused(u, a)
			return nil
		})
		source := ggui.Bind(m.SearchSource, func(u ggui.UI, v registry.Source) {
			m.UpdateSettings(u, func(s *storeSettings) { s.SearchRegistry = string(v) })
			m.SearchTyped(u)
		})

		field := ui.TextField(m.PullRef).Placeholder(tr("Search, or a reference: nginx, ghcr.io/org/app:1.0")).
			Name(tr("Image reference")).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { m.Pull(u) }) }).BindDisabled(m.Pulling)
		searchBar := widget.Row(
			ui.Caption(tr("Search in")).Size(12),
			ui.ToggleGroup[registry.Source](source).Options(registry.Sources()).Format(registry.Source.Title).
				Outline().Size(ui.ButtonExtraSmall).Spacing(0).Name(tr("Registry to search")),
			ggui.If(m.SearchBusy, func() ggui.Widget { return ui.Spinner().Size(12) }),
			widget.Spacer(),
			ui.CaptionOf(ggui.Combine(m.SearchResults, m.SearchFor, func(r []registry.Result, q string) string {
				if q == "" {
					return ""
				}
				return tr("%d for “%s”", len(r), q)
			})).Size(12).NoWrap(),
		).Gap(8).Align(widget.AlignCenter)

		suggestions := widget.Wrap(
			suggestion(m, "alpine:3.20"), suggestion(m, "nginx:alpine"), suggestion(m, "python:3.12-alpine"),
			suggestion(m, "postgres:17-alpine"), suggestion(m, "redis:alpine"),
		).Gap(6)

		// 0: nothing searched, 1: results, 2: none found, 3: the search failed.
		state := ggui.Combine3(m.SearchResults, m.SearchFor, m.SearchErr, func(r []registry.Result, q, err string) int {
			switch {
			case err != "":
				return 3
			case q == "":
				return 0
			case len(r) == 0:
				return 2
			}
			return 1
		})
		found := ggui.View(state, func(s int) ggui.Widget {
			switch s {
			case 1:
				return widget.Box(widget.Scroll(ggui.View(m.SearchResults, func(rs []registry.Result) ggui.Widget {
					rows := make([]ggui.Widget, len(rs))
					for i, r := range rs {
						rows[i] = searchResult(m, r)
					}
					return widget.Column(rows...).Gap(2).Stretch()
				})).FadeEdges(10)).Height(248)
			case 2:
				return ui.CaptionOf(ggui.Map(m.SearchFor, func(q string) string {
					return tr("Nothing found for “%s”. A full reference can still be pulled.", q)
				}))
			case 3:
				return ui.CaptionOf(ggui.Map(m.SearchErr, func(e string) string { return tr("The search failed: %s", e) })).Color(colorRed)
			}
			return suggestions
		})
		tags := ggui.View(ggui.Combine(m.SearchTags, m.SearchTagsBusy, func(t []string, busy bool) int {
			if busy {
				return -1
			}
			return len(t)
		}), func(n int) ggui.Widget {
			switch {
			case n < 0:
				return widget.Row(ui.Spinner().Size(12), ui.Caption(tr("Reading tags…")).Size(12)).Gap(8).Align(widget.AlignCenter)
			case n == 0:
				return ggui.Empty()
			}
			chips := make([]ggui.Widget, 0, n)
			for _, t := range snapshot(m.SearchTags) {
				chips = append(chips, ui.Badge(t).Outline().OnTap(func() { ggui.RunAction(func(u ggui.UI) { m.PickTag(u, t) }) }))
			}
			return widget.Column(
				ui.CaptionOf(ggui.Map(m.SearchTagsOf, func(ref string) string { return tr("Tags of %s, newest first", ref) })).Size(12),
				widget.Wrap(chips...).Gap(6),
			).Gap(6).Stretch()
		})
		// While a pull runs, its output has the room.
		browse := ggui.If(m.Pulling, func() ggui.Widget { return widget.EmptyBox() }).Else(func() ggui.Widget {
			return widget.Column(searchBar, found, tags).Gap(10).Stretch()
		})
		logs := ggui.If(ggui.Map(m.PullLog, func(s string) bool { return s != "" }), func() ggui.Widget {
			return ui.CodeBlockOf(m.PullLog).Height(180).Small().CopyButton(false)
		})
		heading := ui.Heading(tr("Pull an image")).Size(17)
		help := ui.Caption(tr("Images run natively on this CPU (linux/%s). Layers are compiled to read-only EROFS files once and cached.", goarch())).Size(12)
		return presented(m.PullOpen, ui.Dialog("", widget.Column(
			heading,
			widget.Column(
				ui.Field(tr("Image"), field),
				help,
			).Gap(6).Stretch(),
			browse,
			logs,
		).Gap(14).Stretch()).Name(tr("Pull an image")).Width(600).Footer(
			ui.Button(tr("Close"), func(u ggui.UI) { u.Set(m.PullOpen, false) }).Outline(),
			ui.ButtonWith(ggui.If(m.Pulling, func() ggui.Widget {
				return widget.Row(ui.Spinner().Size(14), widget.Text(tr("Pulling…"))).Gap(8)
			}).Else(func() ggui.Widget { return widget.Text(tr("Pull")) }), m.Pull).
				Name(tr("Pull")).BindDisabled(ggui.Or(m.Pulling, ggui.Map(m.PullRef, func(s string) bool { return strings.TrimSpace(s) == "" }))),
		))
	})
}

// searchResult is one repository a registry search found: choosing it puts
// it in the field.
func searchResult(m *Model, r registry.Result) ggui.Widget {
	title := []ggui.Widget{widget.Text(r.Name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()}
	if r.Official {
		title = append(title, ui.Badge(tr("Official")).Outline())
	}
	text := []ggui.Widget{widget.Row(title...).Gap(8).Align(widget.AlignCenter)}
	if r.Description != "" {
		text = append(text, ui.Caption(r.Description).Size(12).NoWrap().Ellipsis())
	}
	var stats []ggui.Widget
	if r.Stars > 0 {
		stats = append(stats, glyph(lucide.Star, 12).Color(colorGray), ui.Caption(compact(int64(r.Stars))).Size(12))
	}
	if r.Pulls > 0 {
		stats = append(stats, glyph(lucide.Download, 12).Color(colorGray), ui.Caption(compact(r.Pulls)).Size(12))
	}
	row := widget.Row(
		widget.Expanded(widget.Column(text...).Gap(2)),
		widget.Row(stats...).Gap(5).Align(widget.AlignCenter),
	).Gap(12).Align(widget.AlignCenter)
	return hoverRow(row, func(u ggui.UI) { m.PickResult(u, r) })
}

// compact writes a count in a few characters: 950, 21k, 1.4M, 13B.
func compact(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", n/1000)
	case n < 10_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n < 1_000_000_000:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n < 10_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	}
	return fmt.Sprintf("%dB", n/1_000_000_000)
}

func goarch() string {
	if runtime.GOARCH == "amd64" {
		return "amd64"
	}
	return runtime.GOARCH
}

func suggestion(m *Model, ref string) ggui.Widget {
	return ui.Badge(ref).Outline().OnTap(func() { ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, ref) }) })
}

func volumeDialog(m *Model) ggui.Widget {
	disabled := ggui.Derived(func(r ggui.Read) bool {
		return !isValidVolumeName(r.Get(m.VolumeName)) || r.Get(m.BusyOps)["vol:create"]
	})
	return presented(m.VolumeOpen, ui.Dialog(tr("Create a volume"), widget.Column(
		ui.Field(tr("Name"), ui.TextField(m.VolumeName).Placeholder("pgdata").Name(tr("Volume name")).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { m.CreateVolume(u) }) })).
			Help(tr("Letters, digits, '-', '_' and '.'. Mount it in a sandbox as name:/guest/path.")),
		ui.Field(tr("Driver"), ui.ToggleGroup(m.VolumeDriver).Options([]string{"ext4lite", "hostfs"}).Outline().Name(tr("Volume driver"))).
			Help(tr("ext4lite keeps a journaled ext4 image in one file: real POSIX semantics, fast. hostfs keeps plain host files, slower.")),
	).Gap(14).Stretch()).Width(460).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.VolumeOpen, false) }).Outline(),
		ui.Button(tr("Create"), m.CreateVolume).BindDisabled(disabled),
	))
}

// networkDialog makes a network: its name, whether it has a way out, and
// for who wants one, its subnet.
func networkDialog(m *Model) ggui.Widget {
	type form struct {
		ok      bool
		problem string
	}
	st := ggui.Derived(func(r ggui.Read) form {
		ok, problem := networkForm(r.Get(m.NetworkName), r.Get(m.NetworkSubnet), r.Get(m.NetworkGateway), r.Get(m.DockerNetworks).Items)
		return form{ok, problem}
	})
	disabled := ggui.Derived(func(r ggui.Read) bool { return !r.Get(st).ok || r.Get(m.BusyOps)["net:create"] })
	submit := func(u ggui.UI, _ string) { m.CreateNetwork(u) }
	return presented(m.NetworkOpen, ui.Dialog(tr("Create a network"), widget.Column(
		ui.Field(tr("Name"), ui.TextField(m.NetworkName).Placeholder("backend").Name(tr("Network name")).OnSubmit(act1(submit))).
			Help(tr("Containers on it reach each other by name. Start one on it with docker run --network name, or connect one that runs.")),
		widget.Row(
			widget.Flex(ui.Field(tr("Subnet"), ui.TextField(m.NetworkSubnet).Placeholder("10.89.5.0/24").Name(tr("Subnet")).OnSubmit(act1(submit))), 3),
			widget.Flex(ui.Field(tr("Gateway"), ui.TextField(m.NetworkGateway).Placeholder("10.89.5.1").Name(tr("Gateway")).OnSubmit(act1(submit))), 2),
		).Gap(10).Align(widget.AlignStart),
		ui.Caption(tr("Leave both empty to have the engine pick a free subnet.")).Size(12),
		widget.Row(
			widget.Expanded(widget.Column(
				widget.Text(tr("Internal")).Size(13).Weight(ggui.WeightMedium),
				ui.Caption(tr("Containers on it have no way out to the internet.")).Size(12),
			).Gap(2)),
			ui.Switch(m.NetworkInternal, "").Name(tr("Internal")),
		).Gap(12).Align(widget.AlignCenter),
		ggui.View(ggui.Map(st, func(f form) string { return f.problem }), func(problem string) ggui.Widget {
			if problem == "" {
				return ggui.Empty()
			}
			return widget.Row(glyph(lucide.TriangleExclamationPoint, 14).Color(colorRed), widget.Expanded(widget.Text(problem).Size(12.5).Color(colorRed))).Gap(8).Align(widget.AlignStart)
		}),
	).Gap(14).Stretch()).Width(480).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.NetworkOpen, false) }).Outline(),
		ui.Button(tr("Create"), m.CreateNetwork).BindDisabled(disabled),
	))
}

// quitText says what quitting with n sandboxes running does to them.
func quitText(n int) string {
	return trn(n, "%d sandbox is running. gvx has no daemon: sandboxes live only while GVX Desktop runs.",
		"%d sandboxes are running. gvx has no daemon: sandboxes live only while GVX Desktop runs.")
}

func quitHeading(sandboxes, containers int) string {
	switch {
	case sandboxes > 0 && containers > 0:
		return tr("Stop running sandboxes and containers?")
	case containers > 0:
		return tr("Stop running containers?")
	default:
		return tr("Stop running sandboxes?")
	}
}

func quitSummary(sandboxes, containers int) string {
	switch {
	case sandboxes > 0 && containers > 0:
		return tr("%s and %s are running. gvx has no daemon: they live only while GVX Desktop runs.",
			trn(sandboxes, "%d sandbox", "%d sandboxes"),
			trn(containers, "%d container", "%d containers"))
	case containers > 0:
		return trn(containers, "%d container is running. gvx has no daemon: containers live only while GVX Desktop runs.",
			"%d containers are running. gvx has no daemon: containers live only while GVX Desktop runs.")
	default:
		return quitText(sandboxes)
	}
}

func quitDialog(m *Model) ggui.Widget {
	head := widget.Row(
		widget.Box(glyph(lucide.TriangleExclamationPoint, 16).Color(colorAmber)).Pad(7).Radius(8).Fill(rgbA(0xf59e0b, 0x1c)),
		widget.Expanded(ui.HeadingOf(ggui.Combine(m.Active, m.EngineRunning, quitHeading)).Size(17)),
	).Gap(10).Align(widget.AlignCenter)
	return presented(m.QuitOpen, ui.Dialog("", widget.Column(
		head,
		ui.CaptionOf(ggui.Combine(m.Active, m.EngineRunning, quitSummary)),
	).Gap(12).Stretch()).Width(460).Dismissible(false).Name(tr("Quit")).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.QuitOpen, false) }).Outline(),
		ui.Button(tr("Stop and quit"), func(u ggui.UI) {
			u.Set(m.QuitOpen, false)
			m.StopAllAndThen(u, func() { quitApp() })
		}).Destructive(),
	))
}

// quitApp ends the app; main sets it.
var quitApp = func() {}

// SetQuit installs the function that ends the app.
func SetQuit(fn func()) { quitApp = fn }

type paletteSandbox struct {
	id, name, image string
	status          sandbox.Status
	paused          bool
}

type paletteExtCmd struct {
	extID, cmdID, title, extName, icon string
}

type paletteState struct {
	containers, pods  bool
	extensionsEnabled bool
	hideOverview      bool
	active            int
	sandboxes         []paletteSandbox
	extCommands       []paletteExtCmd
}

func (a paletteState) equal(b paletteState) bool {
	return a.containers == b.containers &&
		a.pods == b.pods &&
		a.extensionsEnabled == b.extensionsEnabled &&
		a.hideOverview == b.hideOverview &&
		a.active == b.active &&
		slices.Equal(a.sandboxes, b.sandboxes) &&
		slices.Equal(a.extCommands, b.extCommands)
}

func palette(m *Model) ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		close := func(fn ggui.Action) ggui.Action {
			return func(u ggui.UI) { u.Set(m.PaletteOpen, false); fn(u) }
		}
		ic := func(g *icons.Glyph) ggui.Widget { return glyph(g, 14).Color(colorGray) }
		entries := func(st paletteState) []ui.CommandEntry {
			dockerAction := ui.CommandItem(tr("Open Docker"), close(m.OpenDocker)).Leading(ic(dockerIcon)).Group(tr("Recipes")).Keywords("docker engine sandbox")
			imagesNav := []ui.CommandEntry{
				ui.CommandItem(tr("Images"), close(func(u ggui.UI) { m.GoImages(u, ImagesGVX) })).Leading(ic(lucide.Layers)).Group(tr("Go to")).Shortcut("cmd+3").Keywords("docker images rmi pull cache"),
			}
			out := []ui.CommandEntry{
				ui.CommandItem(tr("New sandbox"), close(func(u ggui.UI) { m.NewSandbox(u, "") })).Leading(ic(lucide.Plus)).Group(tr("Sandboxes")).Shortcut("cmd+n").Keywords("create run"),
				ui.CommandItem(tr("Stop all sandboxes"), close(m.StopAll)).Leading(ic(lucide.Square)).Group(tr("Sandboxes")).Disabled(st.active == 0),
				ui.CommandItem(tr("Pull image"), close(func(u ggui.UI) { m.OpenPull(u, "") })).Leading(ic(lucide.Download)).Group(tr("Images")).Shortcut("cmd+shift+p").Keywords("download"),
				ui.CommandItem(tr("Prune images"), close(func(u ggui.UI) {
					m.AskPruneCachedImages(u)
				})).Leading(ic(lucide.Eraser)).Group(tr("Images")).Keywords("clean unused"),
				dockerAction,
				ui.CommandItem(tr("Start Kubernetes (k3s)"), close(func(u ggui.UI) { m.CreateFromRecipe(u, recipes.Kubernetes); m.Go(u, PageKubernetes) })).Leading(ic(lucide.ShipWheel)).Group(tr("Recipes")).Keywords("k8s cluster kubectl"),
				ui.CommandItem(tr("New Kubernetes cluster…"), close(func(u ggui.UI) { m.Go(u, PageKubernetes); m.OpenNewCluster(u) })).Leading(ic(lucide.Plus)).Group(tr("Recipes")).Keywords("k8s k3s kind create"),
				ui.CommandItem(tr("Change Kubernetes version…"), close(func(u ggui.UI) { m.Go(u, PageKubernetes); m.OpenClusterVersion(u) })).Leading(ic(lucide.ShipWheel)).Group(tr("Recipes")).Keywords("k8s k3s upgrade update downgrade").Disabled(len(recipes.Clusters(snapshot(m.Specs))) == 0),
				ui.CommandItem(tr("Create volume"), close(m.OpenVolumeDialog)).Leading(ic(lucide.HardDrive)).Group(tr("Volumes")),
				ui.CommandItem(tr("Prune volumes"), close(m.AskPruneVolumes)).Leading(ic(lucide.Eraser)).Group(tr("Volumes")).Keywords("clean unused"),
			}
			if !st.hideOverview {
				out = append(out, ui.CommandItem(tr("Overview"), close(func(u ggui.UI) { m.Go(u, PageDashboard) })).Leading(ic(lucide.LayoutDashboard)).Group(tr("Go to")).Shortcut("cmd+1").Keywords("dashboard home"))
			}
			sandboxesShortcut := "cmd+2"
			if st.hideOverview {
				sandboxesShortcut = "cmd+1"
			}
			out = append(out, ui.CommandItem(tr("Sandboxes"), close(func(u ggui.UI) { m.Go(u, PageSandboxes) })).Leading(ic(lucide.Box)).Group(tr("Go to")).Shortcut(sandboxesShortcut))
			out = append(out, imagesNav...)
			out = append(out,
				ui.CommandItem(tr("Volumes"), close(func(u ggui.UI) { m.Go(u, PageVolumes) })).Leading(ic(lucide.HardDrive)).Group(tr("Go to")).Shortcut("cmd+4"),
				ui.CommandItem(tr("Snapshots"), close(func(u ggui.UI) { m.Go(u, PageSnapshots) })).Leading(ic(lucide.Camera)).Group(tr("Go to")).Shortcut("cmd+5"),
				ui.CommandItem(tr("Builds"), close(func(u ggui.UI) { m.Go(u, PageBuilds) })).Leading(ic(lucide.Hammer)).Group(tr("Go to")).Keywords("build buildx buildkit history logs trace"),
				ui.CommandItem(tr("Networks"), close(func(u ggui.UI) { m.Go(u, PageNetworks) })).Leading(ic(lucide.Network)).Group(tr("Go to")).Keywords("docker network ls").Disabled(!st.containers),
				ui.CommandItem("Docker", close(func(u ggui.UI) { m.Go(u, PageDocker) })).Leading(ic(dockerIcon)).Group(tr("Go to")).Shortcut("cmd+6").Keywords("docker engine containers"),
				ui.CommandItem(tr("Containers"), close(func(u ggui.UI) { m.ShowScope(u, ScopeDocker) })).Leading(ic(lucide.Container)).Group(tr("Go to")).Shortcut("cmd+7").Keywords("docker ps sandboxes").Disabled(!st.containers),
				ui.CommandItem(tr("Remove unused networks"), close(m.AskPruneNetworks)).Leading(ic(lucide.Eraser)).Group(tr("Networks")).Keywords("docker network prune clean").Disabled(!st.containers),
				ui.CommandItem("Kubernetes", close(func(u ggui.UI) { m.Go(u, PageKubernetes) })).Leading(ic(lucide.ShipWheel)).Group(tr("Go to")).Shortcut("cmd+8").Keywords("k3s k8s"),
				ui.CommandItem(tr("Pods"), close(m.ShowPods)).Leading(ic(lucide.Hexagon)).Group(tr("Go to")).Shortcut("cmd+9").Keywords("kubectl get pods k8s nodes sandboxes").Disabled(!st.pods),
				ui.CommandItem(tr("Workloads"), close(func(u ggui.UI) { m.GoKube(u, KubeWorkloads) })).Leading(ic(lucide.Boxes)).Group(tr("Go to")).Keywords("k8s deployments statefulsets daemonsets jobs").Disabled(!st.pods),
				ui.CommandItem(tr("Services"), close(func(u ggui.UI) { m.GoKube(u, KubeServices) })).Leading(ic(lucide.Waypoints)).Group(tr("Go to")).Keywords("k8s svc nodeport port-forward").Disabled(!st.pods),
				ui.CommandItem(tr("Local registry"), close(m.OpenRegistry)).Leading(ic(lucide.Warehouse)).Group(tr("Go to")).Keywords("registry local push images cluster 5001"),
				ui.CommandItem(tr("Settings"), close(func(u ggui.UI) { m.Go(u, PageSettings) })).Leading(ic(lucide.Settings)).Group(tr("Go to")).Shortcut("cmd+,"),
			)
			if LabsSupported() {
				out = append(out, ui.CommandItem(tr("Labs"), close(func(u ggui.UI) { m.Go(u, PageLabs) })).Leading(ic(lucide.FlaskConical)).Group(tr("Go to")).Keywords("experimental local proxy https localhost mcp ai agent rosetta extensions"))
			}
			if st.extensionsEnabled {
				out = append(out, ui.CommandItem(tr("Extensions"), close(func(u ggui.UI) { m.Go(u, PageExtensions) })).Leading(ic(lucide.Puzzle)).Group(tr("Go to")).Keywords("plugins extensions install github actions"))
			}
			out = append(out,
				ui.CommandItem(tr("Refresh"), close(m.RefreshAll)).Leading(ic(lucide.RefreshCw)).Group(tr("App")).Shortcut("cmd+r"),
				ui.CommandItem(tr("Check for updates"), close(func(u ggui.UI) { m.CheckAppUpdate(u, false) })).Leading(ic(lucide.CircleFadingArrowUp)).Group(tr("App")).Keywords("update version release"),
				ui.CommandItem(tr("Toggle dark mode"), close(func(u ggui.UI) {
					m.UpdateSettings(u, func(s *storeSettings) {
						if s.Theme == "dark" {
							s.Theme = "light"
						} else {
							s.Theme = "dark"
						}
					})
				})).Leading(ic(lucide.Moon)).Group(tr("App")).Keywords("theme appearance"),
			)
			for _, sb := range st.sandboxes {
				id := sb.id
				state := sandbox.State{Status: sb.status, Paused: sb.paused}
				kw := sb.status.String()
				if sb.paused {
					kw = "paused"
				}
				out = append(out, ui.CommandItem(sb.name, close(func(u ggui.UI) { m.ShowSandbox(u, id, 0) })).
					Leading(widget.Box(dot(stateColor(state), 8)).Pad(3)).
					Group(tr("Open sandbox")).
					Keywords(sb.image, statusText(state), kw))
			}
			for _, c := range st.extCommands {
				cmd := c
				out = append(out, ui.CommandItem(cmd.title, close(func(u ggui.UI) { m.RunExtensionCommand(u, cmd.extID, cmd.cmdID) })).
					Leading(extIcon(cmd.icon).Size(14).Color(colorGray)).
					Group(cmd.extName).
					Keywords(cmd.extID, cmd.cmdID, cmd.extName))
			}
			return out
		}
		cmd := ui.Command(m.PaletteQuery).Height(paletteHeight).StableHeight().Hints()
		// The Containers and Pods entries are greyed out as the sidebar's
		// items are, and existing sandboxes can be jumped to directly.
		state := ggui.Derived(func(rd ggui.Read) paletteState {
			rows := rd.Get(m.Rows)
			sbs := make([]paletteSandbox, len(rows))
			for i, r := range rows {
				sbs[i] = paletteSandbox{id: r.Spec.ID, name: r.Spec.Name, image: r.Spec.Image, status: r.State.Status, paused: r.State.Paused}
			}
			lang := rd.Get(m.Lang)
			var extCmds []paletteExtCmd
			for _, info := range rd.Get(m.Extensions) {
				if !info.State.CanRun() {
					continue
				}
				extName := info.LocalizedName(lang)
				for _, c := range info.Commands {
					title := info.LocalizedCommandTitle(c.ID, lang)
					extCmds = append(extCmds, paletteExtCmd{
						extID:   info.ID,
						cmdID:   c.ID,
						title:   title,
						extName: extName,
						icon:    info.Icon,
					})
				}
			}
			settings := rd.Get(m.Settings)
			return paletteState{
				containers:        rd.Get(m.ContainersOpen),
				pods:              rd.Get(m.PodsOpen),
				extensionsEnabled: settings.Extensions,
				hideOverview:      settings.HideOverview,
				active:            rd.Get(m.TotalRunning),
				sandboxes:         sbs,
				extCommands:       extCmds,
			}
		}).WithEqual(paletteState.equal)
		b.Watch(state, func(u ggui.UI, st paletteState) ggui.Cleanup {
			cmd.Entries(entries(st)...)
			return nil
		})
		// Wide enough for a command and its keys with room between, and near
		// the window's top, where it is looked for: not a small panel at the
		// window's middle.
		return presented(m.PaletteOpen, ui.CommandDialog(cmd).Width(paletteWidth).TopAt(paletteTop))
	})
}

// The command palette's measures: its width, how tall its results are,
// and how far down the window its top is, as a share of the window.
const (
	paletteWidth  = 620
	paletteHeight = 408
	paletteTop    = 0.13
)

// RefreshAll reloads everything rungv reports.
func (m *Model) RefreshAll(u ggui.UI) {
	m.DetectEngine(u, nil)
	m.LoadDocker(u)
	m.LoadDockerImages(u)
	m.LoadLocalRegistry(u)
	m.LoadPods(u)
	switch u.Peek(m.Page) {
	case PageContainers:
		m.LoadContainerLogs(u)
	case PageNetworks:
		m.LoadDockerNetworks(u)
	case PagePods:
		m.LoadPodLogs(u)
	case PageLabs:
		if amd64BuilderPlatform() {
			m.CheckAmd64(u)
			m.refreshAmd64State(u)
			m.refreshMicroVMState(u)
		}
		m.refreshExtensions(u)
	case PageExtensions:
		m.refreshExtensions(u)
	}
	m.CheckKubeconfig(u)
	for _, l := range m.Links() {
		m.CheckLink(l)
	}
	m.refreshStates(u)
}

// sandboxCount is how many things run of how many: sandboxes, and the
// Docker Engine's containers.
type sandboxCount struct{ running, total int }

// sandboxCounts counts what the Sandboxes page lists, less the pods, as
// the page's own sources count it.
func sandboxCounts(r ggui.Read, m *Model) sandboxCount {
	var c sandboxCount
	_, counts := listUnits(unitsQuery{Rows: r.Get(m.Rows), Containers: m.unitsQuery(r).Containers, Scope: ScopeAll})
	for _, n := range counts {
		c.running += n.Running
		c.total += n.Total
	}
	return c
}
