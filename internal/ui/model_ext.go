package ui

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/ext"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
	"github.com/ironpark/gvx-desktop/internal/uiblock"
	"github.com/ironpark/keychain"
)

type extViewSession struct {
	mu        sync.Mutex
	form      *blockForm
	tree      *uiblock.Node
	title     string
	state     string
	err       string
	streamErr string
	chrome    string
	stale     bool
	gone      bool
	rev       *ggui.StateValue[int]
}

func (m *Model) extensionViewSession(extID, viewID string) *extViewSession {
	key := extID + "/" + viewID
	m.extMu.Lock()
	defer m.extMu.Unlock()
	if m.extViews == nil {
		m.extViews = map[string]*extViewSession{}
	}
	sess, ok := m.extViews[key]
	if !ok {
		sess = &extViewSession{
			form: newBlockForm(),
			rev:  ggui.State(0),
		}
		m.extViews[key] = sess
	}
	return sess
}

// ShowExtensionTree puts tree in a view of an extension as if the extension
// had sent it: what the render tool shows a view with, where no extension
// runs.
func (m *Model) ShowExtensionTree(u ggui.UI, extID, viewID string, tree *uiblock.Node) {
	sess := m.extensionViewSession(extID, viewID)
	sess.mu.Lock()
	sess.tree, sess.state, sess.gone = tree, string(ext.StateRunning), false
	sess.mu.Unlock()
	u.Set(sess.rev, u.Peek(sess.rev)+1)
}

func (m *Model) clearExtensionViewSession(u ggui.UI, extID, viewID string) {
	key := extID + "/" + viewID
	m.extMu.Lock()
	sess := m.extViews[key]
	m.extMu.Unlock()
	if sess == nil {
		return
	}
	sess.mu.Lock()
	sess.tree = nil
	sess.err = ""
	sess.streamErr = ""
	sess.gone = false
	sess.stale = false
	sess.mu.Unlock()
	u.Update(sess.rev, func(v int) int { return v + 1 })
}

func (m *Model) dropExtensionViewSessions(u ggui.UI, extID string) {
	if m == nil || extID == "" {
		return
	}
	prefix := extID + "/"
	m.extMu.Lock()
	var dropped []*extViewSession
	for k, sess := range m.extViews {
		if strings.HasPrefix(k, prefix) {
			delete(m.extViews, k)
			if sess != nil {
				dropped = append(dropped, sess)
			}
		}
	}
	m.extMu.Unlock()
	for _, sess := range dropped {
		sess.mu.Lock()
		sess.tree = nil
		sess.title = ""
		sess.state = ""
		sess.err = ""
		sess.streamErr = ""
		sess.chrome = ""
		sess.stale = false
		sess.gone = true
		sess.mu.Unlock()
		u.Update(sess.rev, func(v int) int { return v + 1 })
	}
}

// SetExtensionManager attaches an extension Manager to the model (nil-safe).
// When non-nil, a background snapshot-diff poller keeps UI state synchronized
// even if the manager is mutated externally (e.g. via tests or background jobs).
func (m *Model) SetExtensionManager(u ggui.UI, mgr *ext.Manager) {
	if m == nil {
		return
	}
	m.setExtensionManager(u, mgr, false)
}

func (m *Model) setExtensionManager(u ggui.UI, mgr *ext.Manager, owned bool) {
	m.extLifeMu.Lock()
	defer m.extLifeMu.Unlock()

	m.stopWatchPoller()
	m.extMgrPtr.Store(mgr)
	m.cancelExtensionStream()
	m.extMu.Lock()
	m.extOwnedMgr = owned
	m.extMu.Unlock()

	if m.host != nil {
		m.post(m.refreshExtensions)
	} else {
		m.refreshExtensions(u)
	}
	if mgr != nil {
		m.startWatchPoller(mgr)
	}
}

func (m *Model) stopWatchPoller() {
	m.extMu.Lock()
	cancel := m.extWatchCancel
	done := m.extWatchDone
	m.extWatchCancel = nil
	m.extWatchDone = nil
	m.extMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *Model) startWatchPoller(mgr *ext.Manager) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.extMu.Lock()
	m.extWatchCancel = cancel
	m.extWatchDone = done
	m.extMu.Unlock()

	go func() {
		defer close(done)
		lastList := mgr.List()
		lastSec := mgr.SecretStoreStatus()
		lastRoutes := mgr.LocalProxyRoutes()
		lastBuild := buildLogCounts(mgr, lastList)

		changes := mgr.Changes()
		pollInterval := func() time.Duration {
			if len(lastBuild) > 0 {
				return 100 * time.Millisecond
			}
			return time.Second
		}
		timer := time.NewTimer(pollInterval())
		defer timer.Stop()

		check := func() {
			curList := mgr.List()
			curSec := mgr.SecretStoreStatus()
			curRoutes := mgr.LocalProxyRoutes()
			curBuild := buildLogCounts(mgr, curList)
			if !extensionsEqual(lastList, curList) ||
				lastSec != curSec ||
				!slices.EqualFunc(lastRoutes, curRoutes, localproxy.Route.Equal) ||
				!maps.Equal(lastBuild, curBuild) {
				lastList = curList
				lastSec = curSec
				lastRoutes = curRoutes
				lastBuild = curBuild
				m.post(m.refreshExtensions)
			}
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
				check()
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(pollInterval())
			case <-timer.C:
				check()
				timer.Reset(pollInterval())
			}
		}
	}()
}

func buildLogCounts(mgr *ext.Manager, list []ext.ExtensionInfo) map[string]int {
	var out map[string]int
	for _, info := range list {
		if info.State == ext.StateBuilding {
			if out == nil {
				out = map[string]int{}
			}
			out[info.ID] = len(mgr.BuildLogs(info.ID))
		}
	}
	return out
}

func (m *Model) stopExtensionWatchers() {
	if m == nil {
		return
	}
	m.extLifeMu.Lock()
	defer m.extLifeMu.Unlock()

	m.stopWatchPoller()
	m.cancelExtensionStream()
	m.extMu.Lock()
	owned := m.extOwnedMgr
	m.extOwnedMgr = false
	m.extMu.Unlock()
	if owned {
		if mgr := m.extMgrPtr.Load(); mgr != nil {
			_ = mgr.Close(2 * time.Second)
		}
	}
}

// CloseExtensions cancels view subscriptions/watchers and gracefully closes the
// attached extension Manager within timeout. Safe on nil Model and idempotent.
func (m *Model) CloseExtensions(timeout time.Duration) {
	if m == nil {
		return
	}
	m.extLifeMu.Lock()
	defer m.extLifeMu.Unlock()

	m.stopWatchPoller()
	m.cancelExtensionStream()
	if mgr := m.extMgrPtr.Load(); mgr != nil {
		_ = mgr.Close(timeout)
	}
	m.extMu.Lock()
	m.extOwnedMgr = false
	m.extMu.Unlock()
}

// SetExtensionsEnabled turns the Labs Extensions feature on or off, persisting
// the setting and starting or stopping the owned extension Manager accordingly.
func (m *Model) SetExtensionsEnabled(u ggui.UI, enabled bool) {
	if m == nil {
		return
	}
	m.UpdateSettings(u, func(s *store.Settings) {
		s.Extensions = enabled
	})
	if enabled {
		if m.extMgrPtr.Load() == nil {
			m.initExtensions(u)
		}
		return
	}
	cur := u.Peek(m.Page)
	if cur == PageExtensions || strings.HasPrefix(cur, PageExtensionPrefix) {
		if LabsSupported() {
			m.Go(u, PageLabs)
		} else {
			m.Go(u, PageDashboard)
		}
	}
	m.stopOwnedExtensions(u)
}

func (m *Model) stopOwnedExtensions(u ggui.UI) {
	if m == nil {
		return
	}
	m.extLifeMu.Lock()
	m.extMu.Lock()
	owned := m.extOwnedMgr
	m.extMu.Unlock()
	if !owned {
		m.extLifeMu.Unlock()
		return
	}
	m.stopWatchPoller()
	m.cancelExtensionStream()
	mgr := m.extMgrPtr.Swap(nil)
	m.extMu.Lock()
	m.extOwnedMgr = false
	m.extMu.Unlock()
	m.extLifeMu.Unlock()

	if m.host != nil {
		m.post(m.refreshExtensions)
	} else {
		m.refreshExtensions(u)
	}
	if mgr != nil {
		go func() {
			_ = mgr.Close(5 * time.Second)
		}()
	}
}

func (m *Model) initExtensions(u ggui.UI) {
	if m.extMgrPtr.Load() != nil {
		m.refreshExtensions(u)
		return
	}
	if m.Offline || m.dataDir == "" {
		return
	}

	var (
		kc     keychain.Store
		kcNote string
	)
	if strings.EqualFold(strings.TrimSpace(os.Getenv(ext.KeychainEnvVar)), "file") {
		kc = nil
		kcNote = ext.KeychainEnvVar + "=file"
	} else if testing.Testing() {
		// Inside a ggui.Probe frame/Setup, CurrentKeychain() returns the
		// probe's isolated in-memory store; outside a probe fall back to a
		// fresh in-memory store so tests never touch the OS keychain.
		if cur := ggui.CurrentKeychain(); cur != nil && cur.Name() == "memory" {
			kc = cur
		} else {
			kc = keychain.NewMemory()
		}
	} else {
		kc, kcNote = ext.OpenSystemKeychain(context.Background())
	}

	mgr, err := ext.NewManager(ext.Config{
		DataDir:             m.dataDir,
		Keychain:            kc,
		KeychainNote:        kcNote,
		DeveloperMode:       m.developerMode.Load,
		HostInfo:            m.snapshotHostInfo,
		Supervisor:          m.sup,
		DockerEngineHandler: m.extensionDockerEngineHandler,
		ImageBuilder:        ext.NewEngineImageBuilder(m.extensionDockerEngineHandler),
		ImagePuller:         modelImagePuller{m: m},
		UIHost:              modelUIHost{m: m},
	})
	if err != nil {
		return
	}
	m.setExtensionManager(u, mgr, true)
	m.async(func(context.Context) error {
		// Use a long-lived background context for Manager.Start: Manager stores
		// this context as its lifetime baseCtx until Close() is called, whereas
		// m.async cancels its callback ctx as soon as Start returns.
		return mgr.Start(context.Background())
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Extensions failed to start"), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) followExtensions() {
	m.effect(func(r ggui.Read) ggui.Cleanup {
		set := r.Get(m.Settings)
		eng := r.Get(m.Engine)
		_ = r.Get(m.SandboxEngineStatus)
		_ = r.Get(m.Rows)
		cOpen := r.Get(m.ContainersOpen)
		m.developerMode.Store(set.DeveloperMode)
		hi := m.updateHostInfoSnapshot(r, set, eng, cOpen)

		if set.Extensions {
			// Extensions start in sandboxes, so not before rungvx was looked
			// for: one started sooner fails with "rungvx binary not found"
			// and stays failed, though rungvx is found a moment later.
			if m.extMgrPtr.Load() == nil && (eng.Checked || m.Offline) {
				ggui.RunAction(m.initExtensions)
			}
		} else {
			ggui.RunAction(m.stopOwnedExtensions)
		}

		if mgr := m.extMgrPtr.Load(); mgr != nil {
			if hi.Theme != "" && hi.Theme != m.extThemeSent {
				m.extThemeSent = hi.Theme
				mgr.NotifyHostEvent("host.theme", map[string]string{"theme": hi.Theme})
			}
			if hi.Locale != "" && hi.Locale != m.extLocaleSent {
				m.extLocaleSent = hi.Locale
				mgr.NotifyHostEvent("host.locale", map[string]string{"locale": hi.Locale})
			}
			dockerState := "stopped"
			if hi.DockerReady {
				dockerState = "ready"
			} else if r.Get(m.SandboxEngineStatus).Opening {
				dockerState = "starting"
			}
			if dockerState != m.extDockerStateSent {
				m.extDockerStateSent = dockerState
				mgr.NotifyHostEvent("docker.state", map[string]any{
					"state": dockerState,
					"mode":  hi.DockerMode,
					"ready": hi.DockerReady,
				})
			}
		}
		return nil
	})
}

func (m *Model) updateHostInfoSnapshot(r ggui.Read, set store.Settings, eng Engine, dockerReady bool) ext.HostInfo {
	theme := "light"
	switch set.Theme {
	case "dark":
		theme = "dark"
	case "light":
		theme = "light"
	default:
		if r.Get(ggui.SystemDark()) {
			theme = "dark"
		}
	}
	hi := ext.HostInfo{
		AppVersion:   AppVersion,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Locale:       ResolveLanguage(set.Language),
		Theme:        theme,
		DockerMode:   "sandbox",
		DockerReady:  dockerReady,
		RungvVersion: shortVersion(eng.Version.Version),
		UIRevision:   uiblock.Revision,
	}
	m.hostInfoSnap.Store(&hi)
	return hi
}

func (m *Model) snapshotHostInfo() ext.HostInfo {
	if p := m.hostInfoSnap.Load(); p != nil {
		return *p
	}
	return ext.HostInfo{
		UIRevision: uiblock.Revision,
		AppVersion: AppVersion,
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		Locale:     LangEnglish,
		Theme:      "light",
		DockerMode: "off",
	}
}

// extensionDockerEngineHandler is the sandbox engine as extensions reach it,
// for their own Docker endpoints and for image builds.
func (m *Model) extensionDockerEngineHandler() http.Handler {
	if m.sandboxEngine == nil {
		return nil
	}
	return m.sandboxEngine.Handler()
}

type modelImagePuller struct{ m *Model }

func (p modelImagePuller) Pull(ctx context.Context, ref string, line func(string)) error {
	return p.m.Client().Pull(ctx, ref, line)
}

type modelUIHost struct{ m *Model }

func (h modelUIHost) PickFolder(ctx context.Context, _ string) (string, bool, error) {
	if h.m.host == nil {
		return "", false, errors.New("desktop UI host is not attached")
	}
	dir, err := h.m.host.Dialogs().PickFolder(platform.FileDialog{Title: tr("Choose a folder")})
	if err != nil {
		if errors.Is(err, platform.ErrCanceled) || errors.Is(err, context.Canceled) {
			return "", false, nil
		}
		return "", false, err
	}
	if dir == "" {
		return "", false, nil
	}
	return dir, true, nil
}

func (h modelUIHost) OpenTerminal(targetType, targetID, _ string) error {
	switch targetType {
	case "sandbox":
		h.m.post(func(u ggui.UI) { h.m.ShowSandbox(u, targetID, SandboxTerminalTab) })
		return nil
	case "container":
		h.m.post(func(u ggui.UI) { h.m.ShowContainer(u, targetID, containerTerminalTab) })
		return nil
	default:
		return errors.New("unsupported terminal target")
	}
}

func (h modelUIHost) OpenURL(rawURL string) error {
	return platform.OpenURL(rawURL)
}

func (h modelUIHost) CopyText(text string) error {
	if h.m.host == nil {
		return errors.New("desktop UI host is not attached")
	}
	h.m.host.Clipboard().Write(text)
	return nil
}

func (h modelUIHost) ShowToast(level, message string) {
	h.m.post(func(u ggui.UI) {
		if h.m.quitting {
			return
		}
		toast := ui.Toast(message, "")
		switch level {
		case "success":
			toast = toast.Success()
		case "warning":
			toast = toast.Warning()
		case "error":
			toast = toast.Error()
		default:
			toast = toast.Info()
		}
		h.m.Toasts.Push(u, toast)
	})
}

func (h modelUIHost) Changed() {
	h.m.post(h.m.refreshExtensions)
}

// extensionLabel is the label a sandbox has of the extension it is of.
const extensionLabel = "io.gvx.extension"

// refreshExtStates reads how the sandbox of each extension that runs in one
// is: the supervisor keeps them, as it does the user's own.
func (m *Model) refreshExtStates(u ggui.UI) {
	if m == nil || m.ExtStates == nil || m.sup == nil {
		return
	}
	var states map[string]sandbox.State
	for _, info := range u.Peek(m.Extensions) {
		if info.RuntimeType != ext.RuntimeSandbox {
			continue
		}
		if states == nil {
			states = map[string]sandbox.State{}
		}
		id := ext.SandboxID(info.ID)
		states[id] = m.sup.State(id)
	}
	u.Set(m.ExtStates, states)
}

// extensionRows are the extensions that run in a sandbox now, each as the
// row of that sandbox: its name is the extension's, and of what the sandbox
// was started with only its image shows, not what it was handed to reach
// the app with.
func extensionRows(list []ext.ExtensionInfo, states map[string]sandbox.State) []Row {
	var rows []Row
	for _, info := range list {
		if info.RuntimeType != ext.RuntimeSandbox {
			continue
		}
		id := ext.SandboxID(info.ID)
		st, ok := states[id]
		if !ok || !st.Status.Active() {
			continue
		}
		name := info.Name
		if name == "" {
			name = info.ID
		}
		rows = append(rows, Row{
			Spec: sandbox.Spec{
				ID:     id,
				Name:   name,
				Image:  info.Source.ImageRef,
				Labels: map[string]string{extensionLabel: info.ID},
			},
			State: st,
		})
	}
	return rows
}

// OpenExtensionUnit opens the extension whose sandbox a row of the Sandboxes
// page is: its first view, or where the extensions are kept if it has none.
func (m *Model) OpenExtensionUnit(u ggui.UI, extID string) {
	for _, info := range u.Peek(m.Extensions) {
		if info.ID == extID && len(info.Views) > 0 {
			m.Go(u, ExtensionPage(extID, info.Views[0].ID))
			return
		}
	}
	m.Go(u, PageExtensions)
}

func (m *Model) refreshExtensions(u ggui.UI) {
	if m == nil || m.Extensions == nil {
		return
	}
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		u.Set(m.Extensions, nil)
		if m.ExtensionSecrets != nil {
			u.Set(m.ExtensionSecrets, ext.SecretStoreStatus{})
		}
		m.syncLocalProxy(u, false)
		return
	}
	list := mgr.List()
	u.Set(m.Extensions, list)
	m.refreshExtStates(u)
	if m.ExtensionSecrets != nil {
		u.Set(m.ExtensionSecrets, mgr.SecretStoreStatus())
	}
	if m.ExtBuildLogsTick != nil {
		for _, info := range list {
			if info.State == ext.StateBuilding {
				u.Update(m.ExtBuildLogsTick, func(v int) int { return v + 1 })
				break
			}
		}
	}
	m.syncLocalProxy(u, false)
}

func (m *Model) extensionLocalProxyRoutes() []localproxy.Route {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return nil
	}
	return mgr.LocalProxyRoutes()
}

func (m *Model) cancelExtensionStream() {
	if m == nil {
		return
	}
	m.extStreamMu.Lock()
	cancel := m.extStreamCancel
	m.extStreamCancel = nil
	m.extStreamKey = ""
	m.extStreamMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Model) ensureExtensionStream(extID, viewID, locale string) {
	key := extID + "/" + viewID + "\x00" + locale
	m.extStreamMu.Lock()
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		m.extStreamMu.Unlock()
		return
	}
	if m.extStreamKey == key && m.extStreamCancel != nil {
		m.extStreamMu.Unlock()
		return
	}
	prevCancel := m.extStreamCancel
	ctx, cancel := context.WithCancel(context.Background())
	m.extStreamKey = key
	m.extStreamCancel = cancel
	m.extStreamMu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}

	sess := m.extensionViewSession(extID, viewID)
	go func() {
		ch, err := mgr.SubscribeView(ctx, extID, viewID, locale)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.post(func(u ggui.UI) {
				sess.mu.Lock()
				sess.streamErr = err.Error()
				sess.mu.Unlock()
				u.Update(sess.rev, func(v int) int { return v + 1 })
			})
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case upd, ok := <-ch:
				if !ok {
					return
				}
				u := upd
				m.post(func(uc ggui.UI) {
					if ctx.Err() != nil {
						return
					}
					sess.mu.Lock()
					if u.Tree != nil {
						sess.tree = u.Tree
						sess.streamErr = ""
					} else if len(u.Ops) > 0 && sess.tree != nil {
						next, applyErr := uiblock.Apply(sess.tree, u.Ops)
						if applyErr != nil {
							sess.streamErr = applyErr.Error()
						} else {
							sess.tree = next
							sess.streamErr = ""
						}
					}
					if u.Title != "" {
						sess.title = u.Title
					}
					if u.State != "" {
						sess.state = u.State
					}
					sess.err = u.Error
					if u.Chrome != "" {
						sess.chrome = u.Chrome
					}
					sess.stale = u.Stale
					sess.gone = u.Gone
					sess.mu.Unlock()
					uc.Update(sess.rev, func(v int) int { return v + 1 })
				})
			}
		}
	}()
}

// ---- Extension UI actions -----------------------------------------------

func (m *Model) SendExtensionViewEvent(u ggui.UI, extID, viewID string, ev uiblock.Event) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	if ev.Locale == "" {
		ev.Locale = u.Peek(m.Lang)
	}
	m.async(func(context.Context) error {
		return mgr.SendViewEvent(extID, viewID, ev)
	}, func(u ggui.UI, err error) {
		if err != nil && !isIgnorableNoChangeHandlerError(ev, err) {
			m.toastError(u, tr("Extension action failed"), err)
		}
	})
}

func isIgnorableNoChangeHandlerError(ev uiblock.Event, err error) bool {
	if err == nil || ev.Kind != uiblock.EventChange {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "extension HTTP 400 (invalid_event):") &&
		strings.Contains(msg, "has no change handler")
}

func (m *Model) ReloadExtensionView(u ggui.UI, extID, viewID string) {
	m.cancelExtensionStream()
	m.clearExtensionViewSession(u, extID, viewID)
	m.refreshExtensions(u)
	if page := u.Peek(m.Page); page == ExtensionPage(extID, viewID) {
		m.ensureExtensionStream(extID, viewID, u.Peek(m.Lang))
	}
}

func (m *Model) RunExtensionCommand(u ggui.UI, extID, cmdID string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	locale := u.Peek(m.Lang)
	m.async(func(context.Context) error {
		return mgr.RunCommand(extID, cmdID, locale)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Command failed"), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) OpenExtensionWebUI(u ggui.UI, info ext.ExtensionInfo) {
	if info.WebUI == nil {
		return
	}
	lp := u.Peek(m.LocalProxy)
	port := lp.HTTPSPort
	if port <= 0 {
		port = store.DefaultLocalProxyHTTPSPort
	}
	host := localproxy.BuildHost(info.ID)
	url := localproxy.FormatURL("https", host, port) + info.WebUI.Path
	m.Open(u, url)
}

func (m *Model) InstallGitExtension(u ggui.UI, repo, ref string, onDone func(ggui.UI, error)) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		if onDone != nil {
			onDone(u, errors.New("extension manager unavailable"))
		}
		return
	}
	m.async(func(context.Context) error {
		_, err := mgr.InstallGit(strings.TrimSpace(repo), strings.TrimSpace(ref))
		return err
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Install failed"), err)
		} else {
			m.toastOK(u, tr("Extension installed"), tr("Review permissions and allow it to build."))
		}
		m.refreshExtensions(u)
		if onDone != nil {
			onDone(u, err)
		}
	})
}

func (m *Model) InstallLocalExtension(u ggui.UI, dir string, onDone func(ggui.UI, error)) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		if onDone != nil {
			onDone(u, errors.New("extension manager unavailable"))
		}
		return
	}
	m.async(func(context.Context) error {
		_, err := mgr.InstallLocal(strings.TrimSpace(dir))
		return err
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Install failed"), err)
		} else {
			m.toastOK(u, tr("Extension installed"), tr("Review permissions and allow it to build."))
		}
		m.refreshExtensions(u)
		if onDone != nil {
			onDone(u, err)
		}
	})
}

func (m *Model) InstallImageExtension(u ggui.UI, ref string, onDone func(ggui.UI, error)) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		if onDone != nil {
			onDone(u, errors.New("extension manager unavailable"))
		}
		return
	}
	m.async(func(context.Context) error {
		_, err := mgr.InstallImage(strings.TrimSpace(ref))
		return err
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Install failed"), err)
		} else {
			m.toastOK(u, tr("Extension installed"), tr("Review permissions and allow it to build."))
		}
		m.refreshExtensions(u)
		if onDone != nil {
			onDone(u, err)
		}
	})
}

func (m *Model) AllowExtension(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.AllowAndBuild(id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not start %s", id), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) DenyExtension(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.Deny(id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not deny %s", id), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) RevokeExtensionPermissions(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.RevokePermissions(id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not revoke permissions"), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) EnableExtension(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.Enable(id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not enable %s", id), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) DisableExtension(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.Disable(id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not disable %s", id), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) RebuildExtension(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.Rebuild(id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Rebuild failed"), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) UpdateExtension(id string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	var updated, needsApproval bool
	m.async(func(context.Context) error {
		var err error
		updated, needsApproval, err = mgr.Update(id)
		return err
	}, func(u ggui.UI, err error) {
		switch {
		case err != nil:
			m.toastError(u, tr("Update failed"), err)
		case !updated:
			m.toastOK(u, tr("Already up to date"), id)
		case needsApproval:
			m.toastOK(u, tr("Extension updated"), tr("Review new permissions and allow it to build."))
		default:
			m.toastOK(u, tr("Extension updated"), id)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) UninstallExtension(u ggui.UI, id string, purgeData bool) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	if cur := u.Peek(m.Page); strings.HasPrefix(cur, PageExtensionPrefix+id+"/") {
		m.Go(u, PageExtensions)
	}
	m.extStreamMu.Lock()
	activeForID := strings.HasPrefix(m.extStreamKey, id+"/")
	m.extStreamMu.Unlock()
	if activeForID {
		m.cancelExtensionStream()
	}
	m.async(func(context.Context) error {
		return mgr.Uninstall(id, purgeData)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Uninstall failed"), err)
		} else {
			m.dropExtensionViewSessions(u, id)
			m.toastOK(u, tr("Extension uninstalled"), id)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) RemoveExtensionFolder(id, dir string) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.RemoveAllowedFolder(id, dir)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not remove folder"), err)
		}
		m.refreshExtensions(u)
	})
}

func (m *Model) SetExtensionSetting(id, key string, val any) {
	mgr := m.extMgrPtr.Load()
	if mgr == nil {
		return
	}
	m.async(func(context.Context) error {
		return mgr.SetSetting(id, key, val)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not save setting"), err)
		}
		m.refreshExtensions(u)
	})
}

// ---- Equality helpers for signals ---------------------------------------

func extensionsEqual(a, b []ext.ExtensionInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !extensionInfoEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func extensionInfoEqual(a, b ext.ExtensionInfo) bool {
	if a.ID != b.ID ||
		a.Name != b.Name ||
		a.Description != b.Description ||
		a.Icon != b.Icon ||
		a.Version != b.Version ||
		a.Publisher != b.Publisher ||
		a.Bundled != b.Bundled ||
		a.State != b.State ||
		a.Error != b.Error ||
		a.Badge != b.Badge ||
		a.Source != b.Source ||
		a.RuntimeType != b.RuntimeType ||
		a.Unsandboxed != b.Unsandboxed ||
		a.StorageUsed != b.StorageUsed ||
		a.StorageQuota != b.StorageQuota ||
		!slices.Equal(a.Permissions, b.Permissions) ||
		!slices.Equal(a.Granted, b.Granted) ||
		!slices.Equal(a.Denied, b.Denied) ||
		!slices.Equal(a.Asked, b.Asked) ||
		!slices.Equal(a.AllowedFolders, b.AllowedFolders) ||
		!slices.Equal(a.Views, b.Views) ||
		!slices.Equal(a.Commands, b.Commands) ||
		!toolsEqual(a.Tools, b.Tools) ||
		!settingsSummaryEqual(a.Settings, b.Settings) ||
		!webUIEqual(a.WebUI, b.WebUI) ||
		!a.I18nEqual(b) {
		return false
	}
	return true
}

func toolsEqual(a, b []ext.ToolInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Description != b[i].Description || !slices.Equal(a[i].Params, b[i].Params) {
			return false
		}
	}
	return true
}

func settingsSummaryEqual(a, b []ext.SettingSummary) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key ||
			a[i].Type != b[i].Type ||
			a[i].Label != b[i].Label ||
			a[i].Description != b[i].Description ||
			a[i].Set != b[i].Set ||
			a[i].Value != b[i].Value ||
			a[i].Default != b[i].Default ||
			!slices.Equal(a[i].Options, b[i].Options) {
			return false
		}
	}
	return true
}

func webUIEqual(a, b *ext.WebUIInfo) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
