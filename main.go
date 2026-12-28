// Command gvx-desktop is a desktop app for gvx: it runs Linux containers
// as unprivileged gvx sandboxes, with no VM and no daemon, and manages
// their images, volumes and snapshots.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/dev/record"
	"github.com/ironpark/ggui/platform"
	uitheme "github.com/ironpark/ggui/ui/theme"

	"github.com/ironpark/gvx-desktop-vm/vmhelper"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/store"
	"github.com/ironpark/gvx-desktop/internal/ui"
)

// version is the app's, which a release build sets with -X main.version.
var version = "dev"

func main() {
	// The amd64 builder's VM helper is this executable too, started by the
	// app with vmhelper.Arg: a separate process with nothing of the app's.
	if len(os.Args) > 1 && os.Args[1] == vmhelper.Arg {
		os.Exit(vmhelper.Main(os.Args[2:]))
	}
	// ggui record runs the app to draw the README's tour (tour.go), which
	// reads none of the user's data and must not hand off to a copy of the
	// app already running, as SingleInstance would.
	record.Main()
	ui.AppVersion = version
	dataDir := flag.String("data-dir", "", "directory for sandboxes, settings and snapshots (default: the user config dir)")
	renderDir := flag.String("render-dir", "", "render the screens to PNG files in this directory, then exit")
	renderLang := flag.String("render-lang", "en", "the language -render-dir renders in: en, ko, ja, zh-Hans, zh-Hant, de or hi")
	hidden := flag.Bool(ui.HiddenFlag, false, "start in the tray without showing the window, as a start at login does")
	flag.Parse()

	dir := *dataDir
	if dir == "" {
		var err error
		if dir, err = store.DefaultDir(); err != nil {
			log.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatal(err)
	}
	st := store.Store{Dir: dir}
	if *renderDir != "" {
		if err := renderScreens(*renderLang, *renderDir); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := run(st, dir, *hidden); err != nil {
		log.Fatal(err)
	}
}

func run(st store.Store, dir string, hidden bool) error {
	var (
		app *ggui.App
		m   *ui.Model
	)
	m = ui.NewModel(st, dir)
	if home, err := os.UserHomeDir(); err == nil {
		m.ImageStoreDir = rungv.ImageStoreDir(runtime.GOOS, home)
	}
	// A start at login stays out of the way, in the tray, when there
	// is one to open the window from, or without a window when the app
	// keeps running in the background with its window closed.
	hidden = hidden && hidesOnClose(peek(m.Settings))
	cfg := ggui.Config{
		Hidden:         hidden,
		Title:          "GVX Desktop",
		Width:          1280,
		Height:         840,
		MinWidth:       880,
		MinHeight:      600,
		Resizable:      true,
		PlacementKey:   "main",
		TitlebarHidden: ui.TitlebarHidden,
		TrafficLights:  &ggui.Point{X: 18, Y: 18},
		Inspector:      "f12",
	}
	// What the app watches belongs to a mount, as what the model
	// follows does: the window's own, which is built, and lasts, while
	// the window is hidden in the tray too.
	app = ggui.New(cfg, func() ggui.Widget {
		return ggui.Component(func(b ggui.Build) ggui.Widget {
			installTray(b, app, m)
			// The menu bar is worded as it is built, so a change of
			// language builds it again, as does a change of what the
			// Docker and Kubernetes menus tell.
			b.Effect(func(r ggui.Read) ggui.Cleanup {
				lang := r.Get(m.Lang)
				_ = r.Get(m.Menus)
				ui.SetLanguage(lang)
				installMenus(r, app, m)
				return nil
			})
			return themed(m, ui.Build(m))
		})
	})
	m.Attach(app.MainWindow())
	m.FollowFocus(app.MainWindow().Focused())
	m.SetMenuSource(app.Menu)
	app.Setup(func() {
		ggui.RunAction(m.Start)
		if hidden {
			// The window is hidden already; this takes the app out of
			// the Dock too, and ShowFromTray brings the window back.
			app.HideToTray()
		}
	})
	installShortcuts(app, m)

	ui.SetQuit(app.Close)
	// On macOS a quit (⌘Q, the Dock's Quit, or the quit Apple event
	// that Homebrew sends before it replaces the app) reaches the window
	// as a close request too, right after OnQuitRequest. Only the close
	// button hides the app to the tray; a quit goes on to quit.
	quitAsked := false
	app.OnQuitRequest(func() { quitAsked = true })
	app.MainWindow().OnCloseRequest(func() bool {
		quitting := quitAsked
		quitAsked = false
		if !quitting && hidesOnClose(peek(m.Settings)) {
			app.HideToTray()
			return false
		}
		return ask(func(u ggui.UI) bool { return requestQuit(u, app, m) })
	})

	// Opening the app again, from another launch or (on macOS) from the
	// Finder or the Dock, brings its window back from the tray.
	app.OnReopen(app.ShowFromTray)
	err := app.SingleInstance("io.github.ironpark.gvx-desktop", func(platform.Launch) { app.ShowFromTray() })
	if errors.Is(err, platform.ErrRunning) {
		return nil
	}
	endActivity := beginBackgroundActivity()
	defer endActivity()
	// An interrupt or termination of the app ends it the same way a quit
	// does, so its sandboxes are stopped rather than orphaned.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigs
		app.Quit()
	}()
	runErr := app.Run()
	signal.Stop(sigs)
	// The shells of the terminals end with the app, and what they run in
	// their containers with them; so do the port forwards, and the
	// connections they carry.
	m.CloseTerminals()
	m.CloseForwards()
	m.CloseExtensions(8 * time.Second)
	m.CloseMCPServer()
	m.CloseLocalProxy()
	m.CloseLocalRegistry()
	m.CloseDockerProxy()
	ggui.RunAction(m.CloseExplorer)
	// Whatever ended the app, no sandbox outlives it: gvx has no daemon to
	// adopt them.
	var stopWG sync.WaitGroup
	stopWG.Go(func() { m.Supervisor().StopAll(10 * time.Second) })
	stopWG.Go(func() { m.CloseSandboxEngine(10 * time.Second) })
	stopWG.Wait()
	// Last, an update the user restarted for goes in place and the new app
	// starts; one downloaded and not asked for is removed.
	if err := m.FinishUpdate(); err != nil {
		log.Printf("update: %v", err)
	}
	return runErr
}

// requestQuit closes the app now when nothing runs, stops the sandboxes
// first when the settings say so, and asks otherwise.
func requestQuit(u ggui.UI, app *ggui.App, m *ui.Model) bool {
	if m.ActiveCount() == 0 {
		return true
	}
	if u.Peek(m.Settings).StopOnQuit {
		m.StopAllAndThen(u, app.Close)
		return false
	}
	app.ShowFromTray()
	return m.PrepareQuit(u)
}

func quit(u ggui.UI, app *ggui.App, m *ui.Model) {
	if requestQuit(u, app, m) {
		app.Close()
	}
}

// closeChord is ⌘W on macOS. Elsewhere a menu's chords are the window's
// shortcuts, and Ctrl+W there belongs to the terminal, which deletes a
// word with it.
func closeChord() string {
	if runtime.GOOS == "darwin" {
		return "cmd+w"
	}
	return ""
}

// closeWindow is ⌘W, which does what the window's close button does: it
// hides the app to the tray, or where closing does not, asks to quit.
func closeWindow(u ggui.UI, app *ggui.App, m *ui.Model) {
	if hidesOnClose(u.Peek(m.Settings)) {
		app.HideToTray()
		return
	}
	quit(u, app, m)
}

func trayAvailable() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "windows" }

// hidesOnClose reports whether closing the window hides it and leaves the
// app running: behind the tray icon where there is a tray, and on Linux,
// which has none, in the background, where opening the app again brings
// the window back.
func hidesOnClose(set store.Settings) bool {
	if trayAvailable() {
		return set.HideOnClose && !set.NoTray
	}
	return set.KeepRunning
}

// themed is child in the theme the settings ask for: dark, light, or as
// the system is.
func themed(m *ui.Model, child ggui.Widget) ggui.Widget {
	darkTheme, lightTheme := ui.Themes()
	dark := ggui.Combine(m.Settings, ggui.SystemDark(), func(s store.Settings, system bool) bool {
		switch s.Theme {
		case "dark":
			return true
		case "light":
			return false
		}
		return system
	})
	return uitheme.Provide(ggui.Map(dark, func(dark bool) *uitheme.Theme {
		if dark {
			return darkTheme
		}
		return lightTheme
	}), child)
}

// peek reads src once, where no action is under way to read it in: as the
// app starts, and as the window is asked to close.
func peek[T any](src ggui.Source[T]) (v T) {
	ggui.RunAction(func(u ggui.UI) { v = u.Peek(src) })
	return v
}

// ask runs fn as an action, for its answer.
func ask[T any](fn func(u ggui.UI) T) (v T) {
	ggui.RunAction(func(u ggui.UI) { v = fn(u) })
	return v
}

// act makes the callback of a shortcut or of a native menu's item, which
// ggui calls with nothing, out of an action.
func act(fn ggui.Action) func() {
	return func() { ggui.RunAction(fn) }
}

func installShortcuts(app *ggui.App, m *ui.Model) {
	// ⌘1 and on go where they went before the engine's containers became
	// rows of the Sandboxes page and the cluster's pods a view of the
	// Kubernetes page: ⌘7 and ⌘9 open those, while their engine runs.
	pages := []ggui.Action{
		func(u ggui.UI) { m.Go(u, ui.PageDashboard) },
		func(u ggui.UI) { m.Go(u, ui.PageSandboxes) },
		func(u ggui.UI) { m.Go(u, ui.PageImages) },
		func(u ggui.UI) { m.Go(u, ui.PageVolumes) },
		func(u ggui.UI) { m.Go(u, ui.PageSnapshots) },
		func(u ggui.UI) { m.Go(u, ui.PageDocker) },
		func(u ggui.UI) { showScope(u, m, ui.ScopeDocker) },
		func(u ggui.UI) { m.Go(u, ui.PageKubernetes) },
		m.ShowPods,
	}
	for i, open := range pages {
		app.Shortcut(fmt.Sprintf("cmd+%d", i+1), act(open))
	}
	app.Shortcut("cmd+k", act(func(u ggui.UI) {
		u.Set(m.PaletteQuery, "")
		u.Set(m.PaletteOpen, true)
	}))
	// Without a tray, and so without its Quit item, Ctrl+Q quits the app
	// when its window no longer does.
	if !trayAvailable() {
		app.Shortcut("cmd+q", act(func(u ggui.UI) { quit(u, app, m) }))
	}
}

// showScope opens the Sandboxes page on a source's rows while its engine
// runs, as the menus' entries for it are enabled then.
func showScope(u ggui.UI, m *ui.Model, scope string) {
	if u.Peek(m.ContainersOpen) {
		m.ShowScope(u, scope)
	}
}

func installMenus(r ggui.Read, app *ggui.App, m *ui.Model) {
	viewItems := []ggui.MenuItem{
		ggui.MenuAction(ui.T("Command Palette"), "cmd+k", act(func(u ggui.UI) {
			u.Set(m.PaletteQuery, "")
			u.Set(m.PaletteOpen, true)
		})),
		ggui.MenuAction(ui.T("Refresh"), "cmd+r", act(m.RefreshAll)),
		ggui.MenuSeparator(),
		ggui.MenuAction(ui.T("Overview"), "cmd+1", act(func(u ggui.UI) { m.Go(u, ui.PageDashboard) })).
			BindEnabled(ggui.Map(m.Settings, func(s store.Settings) bool { return !s.HideOverview })),
		ggui.MenuAction(ui.T("Sandboxes"), "cmd+2", act(func(u ggui.UI) { m.Go(u, ui.PageSandboxes) })),
		ggui.MenuAction(ui.T("Images"), "cmd+3", act(func(u ggui.UI) { m.Go(u, ui.PageImages) })),
		ggui.MenuAction(ui.T("Volumes"), "cmd+4", act(func(u ggui.UI) { m.Go(u, ui.PageVolumes) })),
		ggui.MenuAction(ui.T("Snapshots"), "cmd+5", act(func(u ggui.UI) { m.Go(u, ui.PageSnapshots) })),
		ggui.MenuAction(ui.T("Builds"), "", act(func(u ggui.UI) { m.Go(u, ui.PageBuilds) })),
		ggui.MenuAction(ui.T("Networks"), "", act(func(u ggui.UI) { m.Go(u, ui.PageNetworks) })).BindEnabled(m.ContainersOpen),
		ggui.MenuSeparator(),
		ggui.MenuAction("Docker", "cmd+6", act(func(u ggui.UI) { m.Go(u, ui.PageDocker) })),
		ggui.MenuAction(ui.T("Containers"), "cmd+7", act(func(u ggui.UI) { showScope(u, m, ui.ScopeDocker) })).BindEnabled(m.ContainersOpen),
		ggui.MenuSeparator(),
		ggui.MenuAction("Kubernetes", "cmd+8", act(func(u ggui.UI) { m.Go(u, ui.PageKubernetes) })),
		ggui.MenuAction(ui.T("Pods"), "cmd+9", act(m.ShowPods)).BindEnabled(m.PodsOpen),
		ggui.MenuAction(ui.T("Workloads"), "", act(func(u ggui.UI) { m.GoKube(u, ui.KubeWorkloads) })).BindEnabled(m.PodsOpen),
		ggui.MenuAction(ui.T("Services"), "", act(func(u ggui.UI) { m.GoKube(u, ui.KubeServices) })).BindEnabled(m.PodsOpen),
		ggui.MenuSeparator(),
		ggui.MenuAction(ui.T("Image registry"), "", act(m.OpenRegistry)),
	}
	if ui.LabsSupported() {
		viewItems = append(viewItems, ggui.MenuAction(ui.T("Labs"), "", act(func(u ggui.UI) { m.Go(u, ui.PageLabs) })))
	}
	viewItems = append(viewItems, ggui.MenuAction(ui.T("Extensions"), "", act(func(u ggui.UI) { m.Go(u, ui.PageExtensions) })).
		BindEnabled(ggui.Map(m.Settings, func(s store.Settings) bool { return s.Extensions })))
	app.SetMenu(
		ggui.Menu(ui.T("File"),
			ggui.MenuAction(ui.T("New Sandbox…"), "cmd+n", act(func(u ggui.UI) { m.NewSandbox(u, "") })),
			ggui.MenuAction(ui.T("Pull Image…"), "cmd+shift+p", act(func(u ggui.UI) { m.OpenPull(u, "") })),
			ggui.MenuAction(ui.T("Create Volume…"), "", act(m.OpenVolumeDialog)),
			ggui.MenuSeparator(),
			ggui.MenuAction(ui.T("Settings…"), "cmd+,", act(func(u ggui.UI) { m.Go(u, ui.PageSettings) })),
			ggui.MenuAction(ui.T("Check for Updates…"), "", act(func(u ggui.UI) { m.CheckAppUpdate(u, false) })),
			ggui.MenuSeparator(),
			ggui.MenuAction(ui.T("Close Window"), closeChord(), act(func(u ggui.UI) { closeWindow(u, app, m) })),
		),
		ggui.EditMenu(ggui.EditActions{}),
		ggui.Menu(ui.T("Sandbox"),
			ggui.MenuAction(ui.T("Open Docker"), "", act(m.OpenDocker)),
			ggui.MenuAction(ui.T("Start Kubernetes"), "", act(func(u ggui.UI) {
				m.CreateFromRecipe(u, recipes.Kubernetes)
				m.Go(u, ui.PageKubernetes)
			})),
			ggui.MenuSeparator(),
			ggui.MenuAction(ui.T("Stop All"), "", act(m.StopAll)).BindEnabled(ggui.Map(m.TotalRunning, func(n int) bool { return n > 0 })),
		),
		ggui.Menu("Docker", m.RecipeMenu(r, recipes.Docker, app.ShowFromTray)...),
		ggui.Menu("Kubernetes", m.RecipeMenu(r, recipes.Kubernetes, app.ShowFromTray)...),
		ggui.Menu(ui.T("View"), viewItems...),
	)
}

// installTray puts gvx in the menu bar (macOS) or notification area
// (Windows), for as long as the settings ask for it: the app keeps
// sandboxes running with its window hidden.
func installTray(b ggui.Build, app *ggui.App, m *ui.Model) {
	if !trayAvailable() {
		return
	}
	var tray *ggui.Tray
	show := app.ShowFromTray
	type trayUpdate struct {
		name        string
		downloading bool
		ready       bool
	}
	// The newest app the tray offers, as its menu tells it: coarse state
	// (available / downloading / ready) so a download does not rebuild the
	// menu on every percentage tick.
	appUpdate := ggui.Combine(m.AppUpdate, m.Settings, func(u ui.AppUpdate, s store.Settings) trayUpdate {
		if !u.Offered(s) {
			return trayUpdate{}
		}
		return trayUpdate{name: u.Name(), downloading: u.Downloading, ready: u.Ready}
	})
	rebuild := func(u ggui.UI) {
		if tray == nil {
			return
		}
		ui.SetLanguage(u.Peek(m.Lang))
		engine, update := u.Peek(m.Engine), u.Peek(m.Update)
		// A recipe's menu reads what it tells of as a calculation does; here
		// it is read once, and what watches Menus builds the menu again.
		recipeMenu := func(recipe string) []ggui.MenuItem {
			return u.Peek(ggui.Derived(func(r ggui.Read) []ggui.MenuItem { return m.RecipeMenu(r, recipe, show) }))
		}
		items := []ggui.MenuItem{
			ggui.MenuAction(ui.T("Open GVX Desktop"), "", show),
			ggui.MenuAction(ui.EngineLine(engine), "", nil).BindEnabled(ggui.Const(false)),
		}
		if update.Available(engine) && !update.Installing {
			items = append(items, ggui.MenuAction(ui.T("Update rungvx to %s", update.Name()), "", act(m.InstallRungv)))
		}
		if tu := u.Peek(appUpdate); tu.name != "" {
			switch {
			case tu.downloading:
				items = append(items, ggui.MenuAction(ui.T("Downloading GVX Desktop %s…", tu.name), "", nil).BindEnabled(ggui.Const(false)))
			case tu.ready:
				items = append(items, ggui.MenuAction(ui.T("Restart to update to %s", tu.name), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.UpdateApp(u) }) }))
			default:
				items = append(items, ggui.MenuAction(ui.T("Update GVX Desktop to %s", tu.name), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.UpdateApp(u) }) }))
			}
		}
		items = append(items, ggui.MenuSeparator())
		rows := u.Peek(m.Rows)
		running, active := 0, 0
		for _, r := range rows {
			id, name := r.Spec.ID, r.Spec.Name
			label := "○ " + name
			actions := []ggui.MenuItem{ggui.MenuAction(ui.T("Start"), "", act(func(u ggui.UI) { m.StartSandbox(u, id) }))}
			if r.State.Status.Active() {
				active++
				label = "● " + name
				if r.State.Paused {
					label += " · " + ui.T("Paused")
				} else {
					running++
				}
				actions = nil
				switch {
				case r.State.Paused:
					actions = append(actions, ggui.MenuAction(ui.T("Resume"), "", act(func(u ggui.UI) { m.ResumeSandbox(u, id) })))
				case r.State.Control:
					actions = append(actions, ggui.MenuAction(ui.T("Pause"), "", act(func(u ggui.UI) { m.PauseSandbox(u, id) })))
				}
				actions = append(actions,
					ggui.MenuAction(ui.T("Stop"), "", act(func(u ggui.UI) { m.StopSandbox(u, id) })),
					ggui.MenuAction(ui.T("Restart"), "", func() { m.RestartSandbox(id) }),
				)
			}
			actions = append(actions, ggui.MenuAction(ui.T("Show Logs"), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.ShowSandbox(u, id, 0) }) }))
			items = append(items, ggui.Menu(label, actions...))
		}
		engRunning := u.Peek(m.EngineRunning)
		if len(rows) == 0 {
			if engRunning > 0 {
				items = append(items, ggui.MenuAction(ui.TN(engRunning, "%d container running", "%d containers running"), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.ShowScope(u, ui.ScopeDocker) }) }))
			} else {
				items = append(items, ggui.MenuAction(ui.T("No sandboxes"), "", nil).BindEnabled(ggui.Const(false)))
			}
		}
		totalRunning := running + engRunning
		totalActive := active + engRunning
		items = append(items,
			ggui.MenuSeparator(),
			ggui.Menu("Docker", recipeMenu(recipes.Docker)...),
			ggui.Menu("Kubernetes", recipeMenu(recipes.Kubernetes)...),
			ggui.MenuSeparator(),
			ggui.MenuAction(ui.T("New Sandbox…"), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.NewSandbox(u, "") }) }),
			ggui.MenuAction(ui.T("Pull Image…"), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.OpenPull(u, "") }) }),
			ggui.MenuAction(ui.T("Stop All"), "", act(m.StopAll)).BindEnabled(ggui.Const(totalActive > 0)),
			ggui.MenuSeparator(),
			ggui.MenuAction(ui.T("Settings…"), "", func() { show(); ggui.RunAction(func(u ggui.UI) { m.Go(u, ui.PageSettings) }) }),
			ggui.MenuAction(ui.T("Quit GVX Desktop"), "", act(func(u ggui.UI) { quit(u, app, m) })),
		)
		tray.SetMenu(items...)
		if totalRunning > 0 {
			tray.SetTitle(fmt.Sprint(totalRunning))
			tray.SetTooltip(fmt.Sprintf(ui.T("GVX Desktop · %d running"), totalRunning))
		} else {
			tray.SetTitle("")
			tray.SetTooltip("GVX Desktop")
		}
	}
	wanted := ggui.Map(m.Settings, func(s store.Settings) bool { return !s.NoTray })
	b.Watch(wanted, func(u ggui.UI, on bool) ggui.Cleanup {
		switch {
		case on && tray == nil:
			icon, template := trayIconConfig()
			tray = app.AddTray(ggui.TrayConfig{Icon: icon, Template: template, Tooltip: "GVX Desktop"})
			rebuild(u)
		case !on && tray != nil:
			tray.Remove()
			tray = nil
		}
		return nil
	})
	// The menu tells of all of these, so each builds it again. Of the
	// sandboxes it tells only names and whether they run: a line of a log
	// changes a row, and must not replace a menu that may be open.
	type entry struct {
		id, name string
		active   bool
		control  bool
		paused   bool
	}
	entries := ggui.Map(m.Rows, func(rows []ui.Row) []entry {
		out := make([]entry, len(rows))
		for i, r := range rows {
			out[i] = entry{r.Spec.ID, r.Spec.Name, r.State.Status.Active(), r.State.Control, r.State.Paused}
		}
		return out
	}).WithEqual(slices.Equal[[]entry])
	b.Watch(entries, func(u ggui.UI, _ []entry) ggui.Cleanup {
		rebuild(u)
		return nil
	})
	b.Watch(m.EngineRunning, func(u ggui.UI, _ int) ggui.Cleanup {
		rebuild(u)
		return nil
	})
	b.Watch(m.Menus, func(u ggui.UI, _ ui.MenuState) ggui.Cleanup {
		rebuild(u)
		return nil
	})
	b.Watch(m.Engine, func(u ggui.UI, _ ui.Engine) ggui.Cleanup {
		rebuild(u)
		return nil
	})
	b.Watch(m.Update, func(u ggui.UI, _ ui.Update) ggui.Cleanup {
		rebuild(u)
		return nil
	})
	b.Watch(appUpdate, func(u ggui.UI, _ trayUpdate) ggui.Cleanup {
		rebuild(u)
		return nil
	})
	b.Watch(m.Lang, func(u ggui.UI, _ string) ggui.Cleanup {
		rebuild(u)
		return nil
	})
}

// trayIconConfig picks the tray icon image and template flag for the host OS.
// macOS uses a monochrome template silhouette for its menu bar; Windows uses
// the full-color mark in its taskbar notification area.
func trayIconConfig() (image.Image, bool) {
	return trayIconConfigForOS(runtime.GOOS)
}

func trayIconConfigForOS(goos string) (image.Image, bool) {
	if goos == "windows" {
		return trayColorIcon(), false
	}
	return trayTemplateIcon(), true
}

// trayColorIcon decodes the app's full-color mark for non-template trays
// (Windows taskbar). Returning nil falls back to the executable's color icon.
func trayColorIcon() image.Image {
	src, err := png.Decode(bytes.NewReader(ui.MarkPNG()))
	if err != nil {
		return nil
	}
	return src
}

// trayTemplateIcon is the app's mark as the macOS menu bar wants it, one color:
// the helmet's shell, which is the light part of the mark, with the visor open in it.
func trayTemplateIcon() image.Image {
	const size, glyph = 36, 32 // 18pt at 2x, with a point of air around
	src, err := png.Decode(bytes.NewReader(ui.MarkPNG()))
	if err != nil {
		return image.NewNRGBA(image.Rect(0, 0, size, size))
	}
	b := src.Bounds()
	n := b.Dx() / glyph
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range glyph {
		for x := range glyph {
			var light float64
			for dy := range n {
				for dx := range n {
					r, g, bl, a := src.At(b.Min.X+x*n+dx, b.Min.Y+y*n+dy).RGBA()
					if a == 0 {
						continue
					}
					if (0.299*float64(r)+0.587*float64(g)+0.114*float64(bl))/float64(a) > 0.8 {
						light += float64(a) / 0xffff
					}
				}
			}
			img.SetNRGBA(x+(size-glyph)/2, y+(size-glyph)/2, color.NRGBA{A: uint8(255 * light / float64(n*n))})
		}
	}
	return img
}
