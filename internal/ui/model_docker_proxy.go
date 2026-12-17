package ui

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/dockerproxy"
	"github.com/ironpark/gvx-desktop/internal/engine"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// SandboxEngineStatus tracks the in-app sandbox engine's startup lifecycle.
type SandboxEngineStatus struct {
	Opening bool
	Ready   bool
	Err     string
}

// sandboxEngine is the in-app Docker Engine API (*engine.Engine). Tests may
// substitute a fake to verify the switch's Open/Close/SetLocal lifecycle.
type sandboxEngine interface {
	Open(ctx context.Context) error
	Close(timeout time.Duration) error
	Handler() http.Handler
	RunningCount() int
	StopRunning(timeout time.Duration)
	VolumeOwnership() (owned map[string]bool, users map[string][]string)
	ContainerRuntimes() map[string]engine.ContainerRuntimeInfo
	BuilderSocket() string
	BuilderState() engine.BuilderState
	SetAmd64(cfg *engine.Amd64Config) error
	Amd64Socket() string
	Amd64State() engine.Amd64State
	ResetAmd64Disk(ctx context.Context) error
	SetMicroVM(cfg *engine.MicroVMConfig) error
	MicroVMState() engine.MicroVMState
	Features() rungv.Features
	CanControl(ref string) bool
}

// engineFeatures returns what the sandbox engine's rungv supports, subscribing
// to m.RungvFeatures so reactive callers update when rungv detection finishes.
// For the real *engine.Engine it never calls Engine.Features() on the UI thread
// (which would run `rungv run -help` if uncached), using m.RungvFeatures
// computed off-thread in DetectEngine instead.
func (m *Model) engineFeatures(r ggui.Read) rungv.Features {
	rf := r.Get(m.RungvFeatures)
	if m.sandboxEngine != nil {
		if _, real := m.sandboxEngine.(*engine.Engine); !real {
			return m.sandboxEngine.Features()
		}
	}
	return rf
}

// peekEngineFeatures is engineFeatures without subscribing to signals.
func (m *Model) peekEngineFeatures() rungv.Features {
	rf := snapshot(m.RungvFeatures)
	if m.sandboxEngine != nil {
		if _, real := m.sandboxEngine.(*engine.Engine); !real {
			return m.sandboxEngine.Features()
		}
	}
	return rf
}

// canControlContainer reports whether container ref in the sandbox engine has
// an active control socket.
func (m *Model) canControlContainer(r ggui.Read, ref string) bool {
	if m.sandboxEngine == nil {
		return false
	}
	if _, real := m.sandboxEngine.(*engine.Engine); real && m.Offline {
		return r.Get(m.RungvFeatures).Control
	}
	return m.sandboxEngine.CanControl(ref)
}

// errEngineClosed is what the Docker API proxy's backend dial answers: the
// proxy serves the in-app sandbox engine and forwards to nothing else, so a
// request that arrives while no engine is attached gets a 503.
var errEngineClosed = errors.New("the sandbox engine is not open")

// initDockerProxy constructs the Model's Docker API proxy and in-app sandbox
// engine, and keeps an atomic snapshot of the saved sandbox images (for engine
// image pruning). Call it from NewModel after m.sup and m.Rows are
// initialized.
func (m *Model) initDockerProxy(dataDir string) {
	m.watch(m.Specs, func(_ ggui.UI, specs []sandbox.Spec) ggui.Cleanup {
		m.syncKeepImages(specs)
		return nil
	})
	m.syncKeepImages(snapshot(m.Specs))
	m.dockerProxy = dockerproxy.New(func(context.Context) (net.Conn, error) {
		return nil, errEngineClosed
	})
	m.dockerProxy.Changed = func() {
		m.post(func(u ggui.UI) {
			m.refreshEngineRunning(u)
			m.refreshEngineVolumes()
			m.refreshEngineContainerRuntimes()
			m.refreshBuilderState(u)
			m.refreshAmd64State(u)
			m.refreshMicroVMState(u)
			m.LoadDocker(u)
			m.LoadDockerImages(u)
			m.LoadImages(u)
			m.LoadDisk()
		})
	}
	engineDir := filepath.Join(dataDir, "engine")
	m.sandboxEngine = engine.New(engine.Config{
		Dir:              engineDir,
		Runner:           engine.NewRunner(m.Client, engineDir),
		Version:          AppVersion,
		Changed:          m.dockerProxy.NotifyChanged,
		KeepImages:       m.sandboxKeepImages,
		BuilderSocketDir: recipes.EngineSocketDir(),
		DockerSocket:     recipes.DockerSocket(),
		AllowLANPorts:    m.dockerExposeLAN.Load,
		SSHAuthSock:      m.sandboxSSHAuthSock,
		BindSymlinks:     m.dockerBindSymlinks.Load,
		BindHostPerms:    m.dockerBindHostPerms.Load,
	})
	m.onCleanup(m.CloseDockerProxy)
}

func (m *Model) sandboxSSHAuthSock() string {
	if !m.dockerSSHAgent.Load() {
		return ""
	}
	return os.Getenv("SSH_AUTH_SOCK")
}

func (m *Model) syncKeepImages(specs []sandbox.Spec) {
	imgs := make([]string, 0, len(specs))
	for _, s := range specs {
		if s.Image != "" {
			imgs = append(imgs, s.Image)
		}
	}
	m.keepImages.Store(&imgs)
}

func (m *Model) sandboxKeepImages() []string {
	var out []string
	seen := map[string]bool{}
	add := func(img string) {
		if img != "" && !seen[img] {
			seen[img] = true
			out = append(out, img)
		}
	}
	if p := m.keepImages.Load(); p != nil {
		for _, img := range *p {
			add(img)
		}
	}
	if mgr := m.extMgrPtr.Load(); mgr != nil {
		for _, img := range mgr.KeepImages() {
			add(img)
		}
	}
	return out
}

// OpenDocker opens the Docker page, retrying to open the engine if a previous
// attempt failed.
func (m *Model) OpenDocker(u ggui.UI) {
	if st := u.Peek(m.SandboxEngineStatus); st.Err != "" && !st.Opening {
		m.RetrySandboxEngine(u)
	}
	m.Go(u, PageDocker)
}

// RetrySandboxEngine re-attempts binding the Docker API proxy (if it failed)
// and opening the in-app sandbox engine.
func (m *Model) RetrySandboxEngine(u ggui.UI) {
	if m.Offline {
		return
	}
	if u.Peek(m.DockerProxyErr) != "" && m.dockerProxy != nil {
		m.bindDockerProxy(u, compute(func(r ggui.Read) recipes.DockerAPI { return m.DockerAPI(r) }))
	}
	m.openSandboxEngine(u)
}

func (m *Model) openSandboxEngine(u ggui.UI) {
	if m.Offline || m.sandboxEngine == nil || m.dockerProxy == nil {
		return
	}
	m.sandboxEngineGen++
	gen := m.sandboxEngineGen
	eng := m.sandboxEngine
	set := u.Peek(m.Settings)
	run := m.runCLI
	sockPath := eng.BuilderSocket()
	amd64Sock := m.amd64Socket()
	dockerHost := compute(func(r ggui.Read) string { return m.dockerHost(r) })
	alreadyOpen := u.Peek(m.SandboxEngineStatus).Ready
	var amd64Cfg *engine.Amd64Config
	if set.Amd64Builds {
		var err error
		if amd64Cfg, err = m.amd64Config(); err != nil {
			log.Printf("amd64 builder config: %v", err)
		}
	}
	var microVMCfg *engine.MicroVMConfig
	if set.MicroVMContainers {
		var err error
		if microVMCfg, err = m.microVMConfig(set); err != nil {
			log.Printf("micro-VM runtime config: %v", err)
		}
	}
	// Route traffic to the in-app engine right away: Handler answers 503
	// until Open finishes.
	u.Set(m.SandboxEngineStatus, SandboxEngineStatus{Opening: true})
	m.dockerProxy.SetLocal(eng.Handler())
	var (
		bxStatus         BuildxStatus
		bxChecked        bool
		bxPrevSave       string
		bxSavePrev       bool
		bxInstalledAlias bool
	)
	m.async(func(ctx context.Context) error {
		if err := eng.SetAmd64(amd64Cfg); err != nil {
			return err
		}
		if err := eng.SetMicroVM(microVMCfg); err != nil {
			return err
		}
		// Configure buildx before eng.Open binds buildkit.sock so buildx
		// inspect/create probes do not lazily launch buildkitd at startup.
		// When re-opening an already-open engine (for example after updating
		// rungvx), stay probe-safe and preserve the amd64 node configuration.
		if sockPath != "" {
			bxChecked = true
			if cli, ok := findCLI("docker", set.DockerPath); !ok {
				bxStatus = BuildxStatus{Checked: true, NoCLI: true}
			} else {
				bxCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				if alreadyOpen {
					bxStatus, bxPrevSave, bxSavePrev, bxInstalledAlias = configureBuildxWithAmd64(
						bxCtx, cli, run, sockPath, dockerHost, set.DockerBuilderBefore,
						set.Amd64Builds, amd64Sock, true,
					)
				} else {
					bxStatus, bxPrevSave, bxSavePrev, bxInstalledAlias = configureBuildx(bxCtx, cli, run, sockPath, dockerHost, set.DockerBuilderBefore)
				}
				cancel()
			}
		}
		if err := eng.Open(ctx); err != nil {
			return err
		}
		// If Open bound a different endpoint (e.g. Windows loopback TCP fell
		// back from the preferred port to an ephemeral port), reconcile buildx
		// in probeSafe mode so it updates the endpoint without waking buildkitd.
		if actualSock := eng.BuilderSocket(); actualSock != "" && actualSock != sockPath {
			if cli, ok := findCLI("docker", set.DockerPath); ok {
				bxChecked = true
				bxCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				st2, prev2, save2, inst2 := configureBuildxWithAmd64(
					bxCtx, cli, run, actualSock, dockerHost, set.DockerBuilderBefore,
					false, "", true,
				)
				cancel()
				bxStatus = st2
				if save2 && prev2 != "" && !bxSavePrev {
					bxPrevSave, bxSavePrev = prev2, true
				}
				if inst2 {
					bxInstalledAlias = true
				}
			}
		}
		return nil
	}, func(u ggui.UI, err error) {
		if (bxSavePrev && bxPrevSave != "") || bxInstalledAlias {
			m.UpdateSettings(u, func(s *store.Settings) {
				if bxSavePrev && bxPrevSave != "" {
					s.DockerBuilderBefore = bxPrevSave
				}
				if bxInstalledAlias {
					s.DockerBuilderAliasInstalled = true
				}
			})
		}
		if m.sandboxEngineGen != gen {
			// A newer open is under way; do not surface stale errors.
			return
		}
		if err != nil {
			u.Set(m.SandboxEngineStatus, SandboxEngineStatus{Err: err.Error()})
			m.toastError(u, tr("Could not start the sandbox engine"), err)
			return
		}
		u.Set(m.SandboxEngineStatus, SandboxEngineStatus{Ready: true})
		if bxChecked {
			u.Set(m.BuildxStatus, bxStatus)
		}
		m.dockerProxy.SetLocal(eng.Handler())
		m.refreshEngineRunning(u)
		m.refreshEngineVolumes()
		m.refreshEngineContainerRuntimes()
		m.refreshBuilderState(u)
		m.refreshAmd64State(u)
		m.refreshMicroVMState(u)
		if u.Peek(m.Settings).Amd64Builds {
			m.syncAmd64BuildxNode(u, true)
		}
		m.LoadDocker(u)
		m.LoadDockerImages(u)
		m.LoadDockerNetworks(u)
	})
}

// CloseSandboxEngine detaches the proxy from the in-app engine and stops all
// running engine containers synchronously. Called on app quit.
func (m *Model) CloseSandboxEngine(timeout time.Duration) {
	if m.dockerProxy != nil {
		m.dockerProxy.SetLocal(nil)
	}
	m.stopFollowingBuilds()
	if m.Offline || m.sandboxEngine == nil {
		return
	}
	_ = m.sandboxEngine.Close(timeout)
}

// StopSandboxEngineContainers stops all running containers in the in-app
// sandbox engine while keeping the engine open.
func (m *Model) StopSandboxEngineContainers(timeout time.Duration) {
	if m.Offline || m.sandboxEngine == nil {
		return
	}
	m.sandboxEngine.StopRunning(timeout)
}

func (m *Model) sandboxEngineRunningCount() int {
	if m.Offline || m.sandboxEngine == nil {
		return 0
	}
	return m.sandboxEngine.RunningCount()
}

func (m *Model) refreshEngineRunning(u ggui.UI) {
	u.Set(m.EngineRunning, m.sandboxEngineRunningCount())
}

func (m *Model) refreshBuilderState(u ggui.UI) {
	if m.Offline || m.sandboxEngine == nil {
		return
	}
	u.Set(m.BuilderState, m.sandboxEngine.BuilderState())
	m.followBuilds(u)
}

// ActiveCount reports the total number of running user sandboxes plus running
// sandbox-engine containers.
func (m *Model) ActiveCount() int {
	return len(m.sup.Running()) + m.sandboxEngineRunningCount()
}

func (m *Model) sandboxEngineVolumeOwnership() (map[string]bool, map[string][]string) {
	if m.sandboxEngine == nil {
		return nil, nil
	}
	return m.sandboxEngine.VolumeOwnership()
}

func (m *Model) refreshEngineVolumes() {
	if m.Offline || m.sandboxEngine == nil {
		return
	}
	eng := m.sandboxEngine
	var users map[string][]string
	m.async(func(context.Context) error {
		_, users = eng.VolumeOwnership()
		return nil
	}, func(u ggui.UI, _ error) {
		u.Set(m.EngineVolumeUsers, users)
	})
}

func (m *Model) refreshEngineContainerRuntimes() {
	if m.Offline || m.sandboxEngine == nil {
		return
	}
	eng := m.sandboxEngine
	var runtimes map[string]engine.ContainerRuntimeInfo
	m.async(func(context.Context) error {
		runtimes = eng.ContainerRuntimes()
		return nil
	}, func(u ggui.UI, _ error) {
		u.Set(m.EngineContainerRuntimes, runtimes)
	})
}

// startDockerProxy binds the Docker API proxy listener for the configured
// endpoint. It is skipped when Offline is set. The proxy routes to the sandbox
// engine's handler before listening, which answers 503 until Open finishes.
func (m *Model) startDockerProxy(u ggui.UI) {
	if m.Offline || m.dockerProxy == nil || m.dockerProxyStarted {
		return
	}
	m.dockerProxyStarted = true
	if m.sandboxEngine != nil {
		m.dockerProxy.SetLocal(m.sandboxEngine.Handler())
	}
	m.bindDockerProxy(u, compute(func(r ggui.Read) recipes.DockerAPI { return m.DockerAPI(r) }))
}

// bindDockerProxy binds or moves the Docker API proxy listener to api and
// records any listener error in DockerProxyErr and a warning toast.
func (m *Model) bindDockerProxy(u ggui.UI, api recipes.DockerAPI) {
	if m.Offline || m.dockerProxy == nil {
		return
	}
	network, addr := api.ListenAddr()
	if err := m.dockerProxy.Listen(network, addr); err != nil {
		u.Set(m.DockerProxyErr, err.Error())
		m.Toasts.Push(u, ui.Toast(tr("Could not listen for Docker"), err.Error()).Warning().Duration(8*time.Second))
		return
	}
	u.Set(m.DockerProxyErr, "")
}

// CloseDockerProxy stops the Docker API proxy listener and closes active
// connections.
func (m *Model) CloseDockerProxy() {
	if m.dockerProxy != nil {
		_ = m.dockerProxy.Close()
	}
}

// previewPaths are the Paths of a command line the app shows or copies:
// none of a run's own, written in the flags the installed rungv takes.
func (m *Model) previewPaths() sandbox.Paths {
	return sandbox.Paths{NetSpec: snapshot(m.RungvFeatures).NetSpec}
}
