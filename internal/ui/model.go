// Package ui is the desktop app's interface, built with ggui.
package ui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ship/updater"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/appupdate"
	"github.com/ironpark/gvx-desktop/internal/artifacthub"
	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/dockerproxy"
	"github.com/ironpark/gvx-desktop/internal/engine"
	"github.com/ironpark/gvx-desktop/internal/ext"
	"github.com/ironpark/gvx-desktop/internal/helmchart"
	"github.com/ironpark/gvx-desktop/internal/imagefs"
	"github.com/ironpark/gvx-desktop/internal/kubeapi"
	"github.com/ironpark/gvx-desktop/internal/localproxy"
	"github.com/ironpark/gvx-desktop/internal/localreg"
	"github.com/ironpark/gvx-desktop/internal/mcpserver"
	"github.com/ironpark/gvx-desktop/internal/nodenet"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/registry"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// Pages of the sidebar.
const (
	PageDashboard     = "dashboard"
	PageSandboxes     = "sandboxes"
	PageContainers    = "containers"
	PageNetworks      = "networks"
	PagePods          = "pods"
	PageWorkloads     = "workloads"
	PageServices      = "services"
	PageIngresses     = "ingresses"
	PageKubeResources = "kube-resources"
	PageHelm          = "helm"
	PageImages        = "images"
	PageBuilds        = "builds"
	PageVolumes       = "volumes"
	PageSnapshots     = "snapshots"
	PageDocker        = "docker"
	PageKubernetes    = "kubernetes"
	PageSettings      = "settings"
	// PageLabs holds what is still experimental, above Extensions and Settings in
	// the sidebar.
	PageLabs = "labs"
	// PageExtensions is the dedicated extension install/management page, shown
	// between Labs and Settings in the sidebar when Extensions are enabled.
	PageExtensions = "extensions"
	// PageExtensionPrefix is the route prefix for extension views ("ext:<ext-id>/<view-id>").
	PageExtensionPrefix = "ext:"
)

// ExtensionPage returns the navigation page key for an extension's view.
func ExtensionPage(extID, viewID string) string {
	return PageExtensionPrefix + extID + "/" + viewID
}

// ParseExtensionPage extracts extension ID and view ID from an extension page key.
func ParseExtensionPage(page string) (extID, viewID string, ok bool) {
	rest, has := strings.CutPrefix(page, PageExtensionPrefix)
	if !has {
		return "", "", false
	}
	extID, viewID, ok = strings.Cut(rest, "/")
	if !ok || extID == "" || viewID == "" {
		return "", "", false
	}
	return extID, viewID, true
}

// Engine is what the app knows of the rungv binary.
type Engine struct {
	Path               string
	Version            rungv.Version
	Info               rungv.Info
	GPURenderer        string // located gvx-gpu-renderer binary, if any
	GPURendererVersion string // recorded release tag for GPURenderer, if known
	Err                string
	Loading            bool
	Checked            bool
}

// Ready reports a binary that answered and has a backend to run on.
func (e Engine) Ready() bool {
	return e.Path != "" && e.Err == "" && e.Checked && len(e.Info.AvailableBackends) > 0
}

// Equal makes Engine comparable for signals.
func (e Engine) Equal(o Engine) bool {
	return e.Path == o.Path && e.Version == o.Version && e.GPURenderer == o.GPURenderer &&
		e.GPURendererVersion == o.GPURendererVersion && e.Err == o.Err && e.Loading == o.Loading &&
		e.Checked == o.Checked && e.Info.DefaultBackend == o.Info.DefaultBackend &&
		slices.Equal(e.Info.AvailableBackends, o.Info.AvailableBackends) &&
		slices.Equal(e.Info.BackendWarnings, o.Info.BackendWarnings) &&
		e.Info.HostLockdown == o.Info.HostLockdown && e.Info.Images == o.Info.Images &&
		e.Info.Volumes == o.Info.Volumes && e.Info.LayerCacheDir == o.Info.LayerCacheDir &&
		e.Info.VolumeDir == o.Info.VolumeDir
}

// Row is a sandbox with its runtime state, as the tables show it.
type Row struct {
	Spec  sandbox.Spec
	State sandbox.State
}

// Equal makes Row comparable for keyed rows.
func (r Row) Equal(o Row) bool { return r.Spec.Equal(o.Spec) && r.State.Equal(o.State) }

// Listing is a list loaded from rungv with its loading state.
type Listing[T any] struct {
	Items   []T
	Err     string
	Loading bool
	Loaded  bool
}

// Model holds the app's state and actions. Signals belong to the UI
// thread; background work posts its results back through post.
type Model struct {
	store store.Store
	sup   *sandbox.Supervisor
	nodes *nodenet.Network // the cluster's nodes' network
	// readmitted is when the server was last made to forget each agent's
	// password; see readmitNode. forgetNodePassword stands in for the
	// cluster's API in tests.
	readmitted map[string]time.Time
	// nodeRestarted is when the app last started each node again that
	// ended over its address.
	nodeRestarted map[string]time.Time
	// restarts is where each sandbox with a restart policy stands; after
	// waits before a restart, time.AfterFunc onto the UI thread outside
	// tests.
	restarts           map[string]*restartState
	after              func(time.Duration, func())
	forgetNodePassword func(ctx context.Context, node string) error
	host               ggui.Host
	wiring             []func(b ggui.Build)
	mounted            bool
	appMenu            func() []ggui.MenuItem

	clientMu sync.Mutex
	client   *rungv.Client

	Toasts *toaster

	Page            *ggui.StateValue[string]
	Settings        *ggui.StateValue[store.Settings]
	Engine          *ggui.StateValue[Engine]
	RungvFeatures   *ggui.StateValue[rungv.Features]
	Update          *ggui.StateValue[Update]
	Releases        *ggui.StateValue[[]rungv.Release] // recent published gvx releases with a build for this host
	SelectedRelease *ggui.StateValue[string]          // chosen release tag in Settings; "" follows the newest
	Autostart       *ggui.StateValue[bool]            // registered to start at login
	BuildLog        *ggui.StateValue[string]          // the end of what a build from source printed
	release         rungv.Release                     // what Update tells of
	// AppUpdate is what the app knows of its own newest release; see
	// model_appupdate.go.
	AppUpdate  *ggui.StateValue[AppUpdate]
	UpdateCtrl *updater.Controller
	appRelease appupdate.Release // what AppUpdate tells of
	appStaged  *appupdate.Staged // downloaded, for a restart to put in place
	appRestart *appupdate.Staged // to finish once the app has ended
	// When the releases of the app and of rungvx were last asked for, and
	// what looks for them again; see update_schedule.go.
	appChecked, rungvxChecked checkClock
	appAsking, rungvxAsking   bool                // a check nobody asked for is on its way
	updateChecks              bool                // the app has started, and may look by itself
	windowFocused             ggui.Readable[bool] // whether the app's window has the focus
	dataDir                   string
	buildsState
	Now *ggui.StateValue[time.Time]
	// Lang is the language the app is worded in, from the settings or the
	// system: one of LanguageTags.
	Lang *ggui.DerivedValue[string]

	Specs                   *ggui.StateValue[[]sandbox.Spec]
	States                  *ggui.StateValue[map[string]sandbox.State]
	Rows                    *ggui.DerivedValue[[]Row]
	Active                  *ggui.DerivedValue[int]
	Running                 *ggui.DerivedValue[int]
	EngineRunning           *ggui.StateValue[int]
	TotalRunning            *ggui.DerivedValue[int]
	EngineVolumeUsers       *ggui.StateValue[map[string][]string]
	EngineContainerRuntimes *ggui.StateValue[map[string]engine.ContainerRuntimeInfo]
	BuilderState            *ggui.StateValue[engine.BuilderState]
	BuildxStatus            *ggui.StateValue[BuildxStatus]
	Amd64State              *ggui.StateValue[engine.Amd64State]
	MicroVMState            *ggui.StateValue[engine.MicroVMState]
	Amd64Check              *ggui.StateValue[Amd64CheckState]
	Amd64Resetting          *ggui.StateValue[bool]
	Selected                *ggui.StateValue[string]
	Logs                    *ggui.StateValue[[]sandbox.LogLine]
	DmesgMode               *ggui.StateValue[bool]
	DmesgLines              *ggui.StateValue[[]sandbox.LogLine]
	DmesgLoading            *ggui.StateValue[bool]
	Detail                  *ggui.StateValue[int]
	Query                   *ggui.StateValue[string]

	Images          *ggui.StateValue[Listing[rungv.Image]]
	Volumes         *ggui.StateValue[Listing[rungv.Volume]]
	Disk            *ggui.StateValue[[]rungv.DiskUsage]
	Snapshots       *ggui.StateValue[[]sandbox.Snapshot]
	SnapshotsLoaded *ggui.StateValue[bool]
	AddingNode      *ggui.StateValue[bool]
	BusyOps         *ggui.StateValue[map[string]bool]

	// ImageView chooses between the cached images (ImagesGVX or
	// ImagesDocker: gvx's own cache and the engine's images are one list)
	// and the built-in local OCI registry (ImagesRegistry).
	ImageView                  *ggui.StateValue[int]
	DockerImages               *ggui.StateValue[Listing[dockerapi.Image]]
	LocalRegistry              *ggui.StateValue[LocalRegistryState]
	LocalRegistryImages        *ggui.StateValue[Listing[localreg.ImageEntry]]
	LocalRegistryQuery         *ggui.StateValue[string]
	SelectedLocalRegistryImage *ggui.StateValue[string]
	LocalProxy                 *ggui.StateValue[LocalProxyState]
	MCPServer                  *ggui.StateValue[MCPServerState]

	DockerContainers *ggui.StateValue[Listing[dockerapi.Container]]
	DockerVersion    *ggui.StateValue[dockerapi.Version]
	// ContainersAccess says whether the Containers page can be used, which
	// is while the Docker Engine runs, and ContainersOpen is its yes.
	ContainersAccess *ggui.DerivedValue[ContainersAccess]
	ContainersOpen   *ggui.DerivedValue[bool]
	// RunningContainers counts the engine's running containers.
	RunningContainers *ggui.DerivedValue[int]
	// The Containers page: what filters its table, the container chosen in
	// it, which is the first when none is, the tab of its details, and the
	// last lines of its logs.
	SelectedContainer *ggui.StateValue[string]
	Container         *ggui.DerivedValue[dockerapi.Container]
	ContainerDetail   *ggui.StateValue[int]
	ContainerLogs     *ggui.StateValue[ContainerLogs]
	// The Networks page: the engine's networks, what narrows them, and the
	// one whose details are open (by ID or name; "" while none is), with
	// the form a network is made from.
	DockerNetworks  *ggui.StateValue[Listing[dockerapi.Network]]
	NetworkQuery    *ggui.StateValue[string]
	NetworkScope    *ggui.StateValue[string] // NetworkScopeAll, …InUse or …Unused
	SelectedNetwork *ggui.StateValue[string]
	Network         *ggui.DerivedValue[dockerapi.Network]
	NetworkTab      *ggui.StateValue[int]
	NetworkOpen     *ggui.StateValue[bool] // the dialog that makes one
	NetworkName     *ggui.StateValue[string]
	NetworkSubnet   *ggui.StateValue[string]
	NetworkGateway  *ggui.StateValue[string]
	NetworkInternal *ggui.StateValue[bool]
	KubeconfigReady *ggui.StateValue[bool]
	// Pods are the k3s cluster's, and PodsWaiting says its sandbox runs
	// and its API server has yet to answer: k3s is still coming up.
	Pods        *ggui.StateValue[Listing[kubeapi.Pod]]
	PodsWaiting *ggui.StateValue[bool]
	// KubeNodes are the cluster's nodes as its API server lists them,
	// read while the Kubernetes page shows them.
	KubeNodes *ggui.StateValue[[]kubeapi.Node]
	// PodsAccess says whether the Pods page can be used, which is while
	// the cluster's sandbox runs, and PodsOpen is its yes.
	PodsAccess *ggui.DerivedValue[PodsAccess]
	PodsOpen   *ggui.DerivedValue[bool]
	// RunningPods counts the cluster's running pods.
	RunningPods *ggui.DerivedValue[int]
	// The Pods page: what filters its table, whether it shows the system's
	// pods, the pod chosen in it (namespace/name), which is the first shown
	// when none is, the tab of its details, the container whose logs show,
	// as chosen and as it is, and the last lines of those.
	SystemPods      *ggui.StateValue[bool]
	SelectedPod     *ggui.StateValue[string]
	Pod             *ggui.DerivedValue[kubeapi.Pod]
	PodDetail       *ggui.StateValue[int]
	PodContainer    *ggui.StateValue[string]
	PodLogContainer *ggui.DerivedValue[string]
	PodLogs         *ggui.StateValue[ContainerLogs]
	PodLogPrevious  *ggui.StateValue[bool]
	PodLogFollow    *ggui.StateValue[bool]
	PodEvents       *ggui.StateValue[Listing[kubeapi.Event]]
	PodYAML         *ggui.StateValue[YAMLState]
	// PodOwner is the workload whose pods alone the Pods view shows, if
	// one is set, PodNode the node, and PodQuery what a pod's name,
	// namespace, node or status has to hold. PodSheet says the chosen
	// pod's details show under them.
	PodOwner *ggui.StateValue[WorkloadRef]
	PodQuery *ggui.StateValue[string]
	PodNode  *ggui.StateValue[string]
	PodSheet *ggui.StateValue[bool]
	// Workloads and Services are the cluster's, read with its pods while a
	// page shows them; the queries filter their tables.
	Workloads     *ggui.StateValue[Listing[kubeapi.Workload]]
	Services      *ggui.StateValue[Listing[kubeapi.Service]]
	Ingresses     *ggui.StateValue[Listing[kubeapi.Ingress]]
	ConfigMaps    *ggui.StateValue[Listing[kubeapi.ConfigMap]]
	Secrets       *ggui.StateValue[Listing[kubeapi.Secret]]
	PVCs          *ggui.StateValue[Listing[kubeapi.PersistentVolumeClaim]]
	NodeUsage     *ggui.StateValue[map[string]kubeapi.Usage]
	WorkloadQuery *ggui.StateValue[string]
	ServiceQuery  *ggui.StateValue[string]
	IngressQuery  *ggui.StateValue[string]
	KubeResQuery  *ggui.StateValue[string]
	KubeResKind   *ggui.StateValue[int]
	KubeNamespace *ggui.StateValue[string]
	WorkloadSort  *ggui.StateValue[TableSort]
	ServiceSort   *ggui.StateValue[TableSort]
	NodeSort      *ggui.StateValue[TableSort]
	// Secret inspector dialog.
	SecretViewOpen   *ggui.StateValue[bool]
	SecretViewTarget *ggui.StateValue[kubeapi.Secret]
	// Multi-cluster selection and "+ New cluster" / kind.yaml import dialog.
	ActiveCluster *ggui.StateValue[string]
	// The dialog that changes the Kubernetes version of the cluster the
	// page shows: whether it is open, the image picked in it, and whether
	// the cluster starts clean on it.
	ClusterVersionOpen  *ggui.StateValue[bool]
	ClusterVersionImage *ggui.StateValue[string]
	ClusterVersionReset *ggui.StateValue[bool]
	NewClusterOpen      *ggui.StateValue[bool]
	NewClusterName      *ggui.StateValue[string]
	NewClusterImage     *ggui.StateValue[string]
	NewClusterServiceLB *ggui.StateValue[bool]
	NewClusterTraefik   *ggui.StateValue[bool]
	NewClusterPorts     *ggui.StateValue[string]
	NewClusterMounts    *ggui.StateValue[string]
	NewClusterWarnings  *ggui.StateValue[[]string]
	NewClusterErr       *ggui.StateValue[string]
	// K3sVersions holds rancher/k3s image releases fetched from Docker Hub.
	K3sVersions        *ggui.StateValue[[]recipes.K3sVersion]
	K3sVersionsLoading *ggui.StateValue[bool]
	K3sVersionsErr     *ggui.StateValue[string]
	k3sVersionsLoaded  bool
	// Helm releases and Artifact Hub install/upgrade dialog.
	HelmReleases *ggui.StateValue[Listing[kubeapi.HelmRelease]]
	HelmQuery    *ggui.StateValue[string]
	// The release whose details show, by its key, the tab of them that is
	// open, and what was read for them: Helm's record of the release and
	// the lines its install job wrote.
	HelmOpen *ggui.StateValue[string]
	HelmTab  *ggui.StateValue[int]
	// SettingsTab is the part of the Settings page that shows.
	SettingsTab *ggui.StateValue[int]
	// ExtInstallOpen is whether the dialog that installs an extension is
	// up, and ExtInstallFrom the kind of source it asks for.
	ExtInstallOpen    *ggui.StateValue[bool]
	ExtInstallFrom    *ggui.StateValue[string]
	HelmDetail        *ggui.StateValue[HelmDetailState]
	HelmLog           *ggui.StateValue[ContainerLogs]
	HelmInstallOpen   *ggui.StateValue[bool]
	HelmSearchQuery   *ggui.StateValue[string]
	HelmVerifiedOnly  *ggui.StateValue[bool]
	HelmSearchResults *ggui.StateValue[[]artifacthub.Package]
	HelmSearching     *ggui.StateValue[bool]
	HelmSearchErr     *ggui.StateValue[string]
	HelmSelected      *ggui.StateValue[artifacthub.PackageDetail]
	HelmDetailLoading *ggui.StateValue[bool]
	HelmReleaseName   *ggui.StateValue[string]
	HelmTargetNS      *ggui.StateValue[string]
	HelmChartRepo     *ggui.StateValue[string]
	HelmChartName     *ggui.StateValue[string]
	HelmChartVersion  *ggui.StateValue[string]
	HelmValues        *ggui.StateValue[string]
	HelmInstallBusy   *ggui.StateValue[bool]
	HelmInstallErr    *ggui.StateValue[string]
	// HelmInstallStep is where the install dialog is: at choosing a chart,
	// or at what it is installed as. HelmValuesNote says what was put in
	// the values for the user to fill in.
	HelmInstallStep *ggui.StateValue[int]
	HelmValuesNote  *ggui.StateValue[string]
	// HelmCheckErr is what helm would fail with when it renders the chart
	// with the values there are, as rendering it here told: "" with
	// nothing, or before it was rendered.
	HelmCheckErr        *ggui.StateValue[string]
	HelmEditingExisting *ggui.StateValue[bool]
	// Resource YAML viewer dialog (for Workloads, Services, Nodes).
	YAMLViewOpen    *ggui.StateValue[bool]
	YAMLViewTitle   *ggui.StateValue[string]
	YAMLViewText    *ggui.StateValue[string]
	YAMLViewErr     *ggui.StateValue[string]
	YAMLViewLoading *ggui.StateValue[bool]
	// Apply YAML dialog.
	ApplyYAMLOpen *ggui.StateValue[bool]
	ApplyYAMLText *ggui.StateValue[string]
	ApplyYAMLBusy *ggui.StateValue[bool]
	ApplyYAMLErr  *ggui.StateValue[string]
	// What the running sandboxes (by ID), containers (by ID) and pods (by
	// namespace/name) use, read while a page shows them; see model_usage.go.
	SandboxUsage *ggui.StateValue[map[string]Usage]
	// UsageHistory is what ran used over the last minutes, for the charts.
	UsageHistory *ggui.StateValue[UsageHistory]
	// PortConflicts are the last ports a sandbox could not have here.
	PortConflicts *ggui.StateValue[[]PortConflict]
	// NATPolicies are the firewalls of the running sandboxes whose Network
	// tab was shown, by sandbox, and natPolicyAt when each was last read.
	NATPolicies *ggui.StateValue[map[string]NATPolicyView]
	natPolicyAt map[string]time.Time
	// LocalRoutes are the names the local proxy answers to, and where it
	// passes each.
	LocalRoutes *ggui.StateValue[[]localproxy.Route]
	// NetworkMap shows the Networks page as the connection map, not its
	// list.
	NetworkMap     *ggui.StateValue[bool]
	ContainerUsage *ggui.StateValue[map[string]Usage]
	PodUsage       *ggui.StateValue[map[string]PodUse]
	// Forwards are the port forwards that run, oldest first.
	Forwards *ggui.StateValue[[]PortForward]
	// The dialog that starts a port forward: what to, the ports typed, and
	// why it could not start.
	ForwardOpen   *ggui.StateValue[bool]
	ForwardDraft  *ggui.StateValue[ForwardDraft]
	ForwardRemote *ggui.StateValue[string]
	ForwardLocal  *ggui.StateValue[string]
	ForwardErr    *ggui.StateValue[string]
	// The dialog that scales a workload.
	ScaleOpen     *ggui.StateValue[bool]
	ScaleTarget   *ggui.StateValue[kubeapi.Workload]
	ScaleReplicas *ggui.StateValue[float64]
	// DockerEndpoint is the DOCKER_HOST value that reaches the Docker
	// Engine, as DockerHost says it.
	DockerEndpoint *ggui.DerivedValue[string]
	// DockerProxyErr is the last listener error from the app's Docker API
	// proxy, or empty when listening normally.
	DockerProxyErr *ggui.StateValue[string]
	// SandboxEngineStatus tracks the in-app sandbox engine startup lifecycle.
	SandboxEngineStatus *ggui.StateValue[SandboxEngineStatus]
	// DockerExposeLAN mirrors Settings.DockerExposeLAN for reactive UI bindings.
	DockerExposeLAN *ggui.StateValue[bool]
	// DockerSSHAgent mirrors Settings.DockerSSHAgent for reactive UI bindings.
	DockerSSHAgent *ggui.StateValue[bool]
	// DockerBindSymlinks mirrors Settings.DockerBindSymlinks for reactive UI bindings.
	DockerBindSymlinks *ggui.StateValue[bool]
	// DockerBindHostPerms mirrors Settings.DockerBindHostPerms for reactive UI bindings.
	DockerBindHostPerms *ggui.StateValue[bool]
	// DockerLink and KubeLink are the contexts docker and kubectl on this
	// machine reach the recipes' engines through.
	DockerLink, KubeLink *Link
	// BundledDocker describes the Docker CLI + plugins bundled inside this app
	// package and whether ~/.gvx/bin is wired into the user's terminal PATH.
	BundledDocker *ggui.StateValue[BundledDockerState]
	// RungvPath describes whether the active rungv binary is exposed via
	// ~/.gvx/bin and wired into the user's terminal PATH.
	RungvPath *ggui.StateValue[RungvPathState]
	// LinkCommandsOpen unfolds the commands that set the contexts up by hand.
	LinkCommandsOpen *ggui.StateValue[bool]
	// NotesOpen are the notes of the "Good to know" parts that are unfolded,
	// by their titles.
	NotesOpen *ggui.StateValue[[]string]
	// Menus is what the Docker and Kubernetes menus tell; see RecipeMenu.
	Menus *ggui.DerivedValue[MenuState]

	// Editor
	EditorOpen    *ggui.StateValue[bool]
	EditorTouched *ggui.StateValue[bool]
	// MountForm is the editor's form of one mount, while it is open, and
	// MountsAsText whether the editor shows the mounts as their lines.
	MountForm     *ggui.StateValue[MountForm]
	MountsAsText  *ggui.StateValue[bool]
	editorInitial Draft
	Draft         *ggui.StateValue[Draft]
	DraftError    *ggui.DerivedValue[string]
	// DraftWarning is what the draft asks for that the rungvx in use does
	// not take, which a start would refuse: "" for nothing, and while the
	// draft has an error or no rungvx has answered.
	DraftWarning *ggui.DerivedValue[string]
	DraftLine    *ggui.DerivedValue[string]
	DraftAction  *ggui.DerivedValue[editorAction]

	// Dialogs
	ConfirmOpen   *ggui.StateValue[bool]
	ConfirmTitle  *ggui.StateValue[string]
	ConfirmText   *ggui.StateValue[string]
	ConfirmLabel  *ggui.StateValue[string]
	ConfirmSafe   *ggui.StateValue[bool] // the action destroys nothing: its button is not red
	confirmAction func(ggui.UI)
	PullOpen      *ggui.StateValue[bool]
	PullTarget    *ggui.StateValue[int]
	PullRef       *ggui.StateValue[string]
	PullLog       *ggui.StateValue[string]
	Pulling       *ggui.StateValue[bool]

	// What the pull dialog's search of a registry found; see SearchTyped.
	SearchResults  *ggui.StateValue[[]registry.Result]
	SearchFor      *ggui.StateValue[string] // the words SearchResults answer
	SearchBusy     *ggui.StateValue[bool]
	SearchErr      *ggui.StateValue[string]
	SearchTags     *ggui.StateValue[[]string]
	SearchTagsOf   *ggui.StateValue[string] // the repository SearchTags are of
	SearchTagsBusy *ggui.StateValue[bool]
	search         search
	// Offline keeps the model from asking the network anything, as the
	// screens rendered with made-up state must not.
	Offline bool
	// ImageStoreDir is where the images are kept while the settings name no
	// layer cache directory; empty: where rungvx keeps them. Set it before
	// the first DetectEngine. Only the app itself does, as it moves the
	// images of whoever runs it.
	ImageStoreDir string
	// Image explorer dialog state (Files, Layers, Inspect).
	ExploreOpen      *ggui.StateValue[bool]
	ExploreTitle     *ggui.StateValue[string]
	ExploreSource    *ggui.StateValue[string]
	ExploreTab       *ggui.StateValue[int]
	ExploreLoading   *ggui.StateValue[bool]
	ExploreProgress  *ggui.StateValue[string]
	ExploreErr       *ggui.StateValue[string]
	ExploreDirErr    *ggui.StateValue[string]
	ExploreFilesNote *ggui.StateValue[string]
	ExploreLayers    *ggui.StateValue[[]imagefs.Layer]
	ExploreLayer     *ggui.StateValue[int]
	ExplorePath      *ggui.StateValue[string]
	ExploreQuery     *ggui.StateValue[string]
	ExploreEntries   *ggui.StateValue[[]imagefs.Entry]
	ExploreSelected  *ggui.StateValue[string]
	ExplorePreview   *ggui.StateValue[FilePreview]
	ExploreInspect   *ggui.StateValue[string]
	explorer         explorerSession
	VolumeOpen       *ggui.StateValue[bool]
	VolumeName       *ggui.StateValue[string]
	VolumeDriver     *ggui.StateValue[string]
	PaletteOpen      *ggui.StateValue[bool]
	PaletteQuery     *ggui.StateValue[string]
	QuitOpen         *ggui.StateValue[bool]
	// The Sandboxes page: the source it lists (ScopeAll for every one),
	// whether each source's rows are under a head, the sources and the
	// nodes folded, and the sheet that shows the chosen row under the
	// list, with the share of the page the list keeps beside it.
	Scope        *ggui.StateValue[string]
	GroupSources *ggui.StateValue[bool]
	SourceFolded *ggui.StateValue[map[string]bool]
	UnitSort     *ggui.StateValue[UnitSort]
	SheetOpen    *ggui.StateValue[bool]
	SheetSize    *ggui.StateValue[int] // SheetHalf, SheetFull or SheetPeek
	// SheetHeight is how tall the sheet stands at SheetHalf: where its
	// grip was last dragged to.
	SheetHeight *ggui.StateValue[float64]
	// The Overview page's tiles, and whether they are being changed.
	Overview     *ggui.StateValue[[]Tile]
	OverviewEdit *ggui.StateValue[bool]
	// What the page held when its edit began, for Cancel, and where the
	// tiles taken off it since were.
	overviewBefore    []Tile
	overviewAt        map[string]int
	SandboxStatus     *ggui.StateValue[string]
	ImageQuery        *ggui.StateValue[string]
	ImageUnusedOnly   *ggui.StateValue[bool]
	ImageSort         *ggui.StateValue[TableSort]
	LocalRegistrySort *ggui.StateValue[TableSort]
	VolumeQuery       *ggui.StateValue[string]
	VolumeScope       *ggui.StateValue[string]
	VolumeSort        *ggui.StateValue[TableSort]
	SnapshotQuery     *ggui.StateValue[string]
	ExploreSplit      *ggui.StateValue[float64]
	SelectedImage     *ggui.StateValue[string]
	SelectedVolume    *ggui.StateValue[string]

	dirty     atomic.Bool
	scheduled atomic.Bool
	logSeq    int64
	detectGen int
	dmesgGen  int
	quitting  bool

	runCLI                                     cliRunner                                                                     // runs docker and kubectl; tests replace it
	runVMHelper                                vmHelperRunner                                                                // runs __vm-helper check/install-rosetta; tests replace it
	syncAmd64NodeHook                          func(on bool)                                                                 // overrides syncAmd64Node in tests
	controlOf                                  func(id string) (sandbox.Control, bool)                                       // overrides m.sup.Control in tests
	pauseSandboxFn                             func(ctx context.Context, id string) error                                    // overrides m.sup.Pause in tests
	unpauseSandboxFn                           func(ctx context.Context, id string) error                                    // overrides m.sup.Unpause in tests
	updateSandboxFn                            func(ctx context.Context, id string, u rungv.Update) (rungv.Resources, error) // overrides m.sup.Update in tests
	applyLiveFn                                func(ctx context.Context, id string, diff sandbox.LiveDiff) error             // overrides m.sup.ApplyLive in tests
	dockerLoading, dockerAgain                 bool                                                                          // LoadDocker runs; it is wanted again after
	dockerNetworksLoading, dockerNetworksAgain bool                                                                          // LoadDockerNetworks runs; it is wanted again after
	dockerImagesLoading, dockerImagesAgain     bool                                                                          // LoadDockerImages runs; it is wanted again after
	logsLoading, logsAgain                     bool                                                                          // LoadContainerLogs runs; it is wanted again after
	podsLoading, podsAgain                     bool                                                                          // LoadPods runs; it is wanted again after
	// LoadHelmDetail and LoadHelmLog run; the first is wanted again after.
	// helmInstallShown says an install that is on shows, whose lines are
	// read again at each poll.
	helmDetailLoading, helmDetailAgain, helmLogLoading bool
	helmInstallShown                                   func(ggui.UI) bool
	// helmOpenWhenListed is the release that was just asked for: its
	// install shows as soon as the cluster lists it.
	helmOpenWhenListed string
	// helmCheck renders a chart as a release before it is installed: a
	// test's own takes the place of fetching and rendering it. The chart
	// that was fetched last is kept for the next check of it.
	helmCheck                        func(ctx context.Context, src helmchart.Source, rel helmchart.Release) (refused string, err error)
	helmFetched                      helmArchive
	podLogsLoading, podLogsAgain     bool                       // LoadPodLogs runs; it is wanted again after
	podLogCancel                     context.CancelFunc         // cancels live follow stream for PodLogs
	podEventsLoading, podEventsAgain bool                       // LoadPodEvents runs; wanted again after
	podYAMLLoading, podYAMLAgain     bool                       // LoadPodYAML runs; wanted again after
	podsAnswered                     bool                       // the cluster's API server answered since it started
	sandboxUsageLoading              bool                       // LoadSandboxUsage runs
	containerUsageLoading            bool                       // LoadContainerUsage runs
	sandboxSamples                   map[string]sandboxSample   // the last of each sandbox's, by ID
	containerStats                   map[string]dockerapi.Stats // the last of each container's, by ID
	terms                            liveTerminals
	forwards                         liveForwards
	forwarder                        forwarder // carries port forwards; tests replace it
	dockerProxy                      *dockerproxy.Proxy
	dockerProxyStarted               bool
	dockerBackend                    string // overrides recipes.DockerBackendHost() in tests
	dockerExposeLAN                  atomic.Bool
	dockerSSHAgent                   atomic.Bool
	dockerBindSymlinks               atomic.Bool
	dockerBindHostPerms              atomic.Bool
	sandboxEngine                    sandboxEngine // in-app Docker Engine API (*engine.Engine); tests may replace
	sandboxEngineGen                 int
	amd64Gen                         int
	microVMGen                       int
	rosettaState                     atomic.Int32 // 0=unknown, 1=missing, 2=installed
	buildxSyncGen                    int
	keepImages                       atomic.Pointer[[]string]
	buildCancelMu                    sync.Mutex
	buildCancel                      context.CancelFunc
	localRegMu                       sync.Mutex
	localRegOpMu                     sync.Mutex
	localReg                         *localreg.Server
	localRegPort                     int // 0 -> recipes.RegistryPort (5001); <0 -> ephemeral 127.0.0.1:0 (tests)
	localRegDesired                  bool
	localRegClosed                   bool
	localRegWant                     bool
	localRegInFlight                 string
	localRegSyncGen                  int
	localRegLoading                  bool
	localRegAgain                    bool
	localRegChangePending            atomic.Bool

	localProxyMu         sync.Mutex
	localProxyOpMu       sync.Mutex
	localProxy           *localproxy.Server
	localProxyTestPorts  bool // when true, bind ephemeral 127.0.0.1:0 ports (tests)
	localProxyDesired    bool
	localProxyClosed     bool
	localProxyWant       bool
	localProxyWantHTTP   int
	localProxyWantHTTPS  int
	localProxyBoundHTTP  int // configured HTTP port the current localProxy was created for
	localProxyBoundHTTPS int // configured HTTPS port the current localProxy was created for
	localProxyInFlight   string
	localProxySyncGen    int
	localProxyRoutes     []localproxy.Route

	mcpMu        sync.Mutex
	mcpOpMu      sync.Mutex
	mcpSrv       *mcpserver.Server
	mcpTestPort  int // when <0, bind ephemeral 127.0.0.1:0 port (tests)
	mcpDesired   bool
	mcpClosed    bool
	mcpWant      bool
	mcpWantPort  int
	mcpBoundPort int // configured port the current mcpSrv was created for
	mcpInFlight  string
	mcpSyncGen   int
	mcpSnapMu    sync.RWMutex
	mcpSnap      mcpSnapshot

	Extensions       *ggui.StateValue[[]ext.ExtensionInfo]
	ExtensionSecrets *ggui.StateValue[ext.SecretStoreStatus]
	ExtNavOpen       *ggui.StateValue[bool]
	// ExtStates is how the sandbox of each extension that runs in one is,
	// by the sandbox's ID, and ExtRows those of them that run, as rows of
	// the Sandboxes page: they are not among Rows, which are the user's own
	// to start, change and remove.
	ExtStates        *ggui.StateValue[map[string]sandbox.State]
	ExtRows          *ggui.DerivedValue[[]Row]
	ExtBuildLogsTick *ggui.StateValue[int]

	extMgrPtr          atomic.Pointer[ext.Manager]
	extOwnedMgr        bool
	extLifeMu          sync.Mutex
	extMu              sync.Mutex
	extWatchCancel     context.CancelFunc
	extWatchDone       chan struct{}
	extStreamMu        sync.Mutex
	extStreamKey       string
	extStreamCancel    context.CancelFunc
	extViews           map[string]*extViewSession
	developerMode      atomic.Bool
	hostInfoSnap       atomic.Pointer[ext.HostInfo]
	extThemeSent       string
	extLocaleSent      string
	extDockerStateSent string
}

// NewModel loads the saved state. Call it under a ggui owner (ggui.Root).
func NewModel(st store.Store, dataDir string) *Model {
	settings, _ := st.Settings()
	SetLanguage(ResolveLanguage(settings.Language))
	specs, _ := st.Sandboxes()
	if up, changed := upgradeRecipes(specs); changed {
		if err := st.SaveSandboxes(up); err == nil {
			specs = up
		}
	}
	m := &Model{
		store:   st,
		dataDir: dataDir,
		Toasts:  &toaster{},

		Page:            ggui.State(homePage(settings)),
		Settings:        ggui.State(settings),
		Engine:          ggui.State(Engine{Loading: true}),
		RungvFeatures:   ggui.State(rungv.Features{}),
		Update:          ggui.State(Update{Source: settings.UpdateChannel == ChannelSource, Repo: rungv.Source{Repo: settings.SourceRepo, Branch: settings.SourceBranch}.DisplayRepo(), Branch: rungv.Source{Repo: settings.SourceRepo, Branch: settings.SourceBranch}.BranchName()}),
		Releases:        ggui.State([]rungv.Release(nil)).WithEqual(func(a, b []rungv.Release) bool { return slices.EqualFunc(a, b, releaseEqual) }),
		SelectedRelease: ggui.State(""),
		Autostart:       ggui.State(false), // read by Start
		BuildLog:        ggui.State(""),
		AppUpdate:       ggui.State(AppUpdate{Install: appupdate.Detect()}),
		Now:             ggui.State(time.Now()),

		Specs:                   ggui.State(specs).WithEqual(func(a, b []sandbox.Spec) bool { return slices.EqualFunc(a, b, sandbox.Spec.Equal) }),
		States:                  ggui.State(map[string]sandbox.State{}).WithEqual(nil),
		EngineRunning:           ggui.State(0),
		EngineVolumeUsers:       ggui.State(map[string][]string(nil)).WithEqual(stringSliceMapEqual),
		EngineContainerRuntimes: ggui.State(map[string]engine.ContainerRuntimeInfo(nil)).WithEqual(maps.Equal[map[string]engine.ContainerRuntimeInfo]),
		BuilderState:            ggui.State(engine.BuilderState{Status: engine.BuilderIdle}),
		BuildxStatus:            ggui.State(BuildxStatus{}).WithEqual(BuildxStatus.Equal),
		Amd64State:              ggui.State(engine.Amd64State{Status: engine.BuilderIdle}).WithEqual(engine.Amd64State.Equal),
		MicroVMState:            ggui.State(engine.MicroVMState{}).WithEqual(engine.MicroVMState.Equal),
		Amd64Check:              ggui.State(Amd64CheckState{}).WithEqual(Amd64CheckState.Equal),
		Amd64Resetting:          ggui.State(false),
		Selected:                ggui.State(""),
		Logs:                    ggui.State([]sandbox.LogLine(nil)).WithEqual(nil),
		DmesgMode:               ggui.State(false),
		DmesgLines:              ggui.State([]sandbox.LogLine(nil)).WithEqual(nil),
		DmesgLoading:            ggui.State(false),
		Detail:                  ggui.State(0),
		Query:                   ggui.State(""),

		Images:                     ggui.State(Listing[rungv.Image]{}).WithEqual(nil),
		Volumes:                    ggui.State(Listing[rungv.Volume]{}).WithEqual(nil),
		Disk:                       ggui.State([]rungv.DiskUsage(nil)).WithEqual(slices.Equal[[]rungv.DiskUsage]),
		Snapshots:                  ggui.State([]sandbox.Snapshot(nil)).WithEqual(slices.Equal[[]sandbox.Snapshot]),
		SnapshotsLoaded:            ggui.State(false),
		AddingNode:                 ggui.State(false),
		BusyOps:                    ggui.State(map[string]bool{}).WithEqual(maps.Equal[map[string]bool]),
		ImageView:                  ggui.State(ImagesGVX),
		DockerImages:               ggui.State(Listing[dockerapi.Image]{}).WithEqual(nil),
		LocalRegistry:              ggui.State(LocalRegistryState{Mode: settings.LocalRegistryMode()}).WithEqual(LocalRegistryState.Equal),
		LocalRegistryImages:        ggui.State(Listing[localreg.ImageEntry]{}).WithEqual(localRegistryImagesEqual),
		LocalRegistryQuery:         ggui.State(""),
		SelectedLocalRegistryImage: ggui.State(""),
		LocalProxy: ggui.State(LocalProxyState{
			Enabled:   settings.LocalProxy,
			HTTPPort:  settings.LocalProxyHTTPPortOrDefault(),
			HTTPSPort: settings.LocalProxyHTTPSPortOrDefault(),
		}).WithEqual(LocalProxyState.Equal),
		MCPServer: ggui.State(MCPServerState{
			Enabled: settings.MCPServer,
			Port:    settings.MCPPortOrDefault(),
		}).WithEqual(MCPServerState.Equal),

		DockerContainers:    ggui.State(Listing[dockerapi.Container]{}).WithEqual(nil),
		DockerVersion:       ggui.State(dockerapi.Version{}),
		DockerProxyErr:      ggui.State(""),
		SandboxEngineStatus: ggui.State(SandboxEngineStatus{}),
		DockerExposeLAN:     ggui.State(settings.DockerExposeLAN),
		DockerSSHAgent:      ggui.State(settings.DockerSSHAgent),
		DockerBindSymlinks:  ggui.State(settings.DockerBindSymlinks),
		DockerBindHostPerms: ggui.State(settings.DockerBindHostPerms),
		BundledDocker:       ggui.State(BundledDockerState{}).WithEqual(BundledDockerState.Equal),
		RungvPath:           ggui.State(RungvPathState{}).WithEqual(RungvPathState.Equal),
		SelectedContainer:   ggui.State(""),
		ContainerDetail:     ggui.State(0),
		ContainerLogs:       ggui.State(ContainerLogs{}).WithEqual(ContainerLogs.Equal),
		DockerNetworks:      ggui.State(Listing[dockerapi.Network]{}).WithEqual(nil),
		NetworkQuery:        ggui.State(""),
		NetworkScope:        ggui.State(NetworkScopeAll),
		SelectedNetwork:     ggui.State(""),
		NetworkTab:          ggui.State(0),
		NetworkOpen:         ggui.State(false),
		NetworkName:         ggui.State(""),
		NetworkSubnet:       ggui.State(""),
		NetworkGateway:      ggui.State(""),
		NetworkInternal:     ggui.State(false),
		SandboxUsage:        ggui.State(map[string]Usage(nil)).WithEqual(usageEqual),
		UsageHistory:        ggui.State(UsageHistory(nil)).WithEqual(nil),
		PortConflicts:       ggui.State([]PortConflict(nil)).WithEqual(nil),
		NATPolicies:         ggui.State(map[string]NATPolicyView(nil)).WithEqual(nil),
		LocalRoutes:         ggui.State([]localproxy.Route(nil)).WithEqual(nil),
		NetworkMap:          ggui.State(false),
		ContainerUsage:      ggui.State(map[string]Usage(nil)).WithEqual(usageEqual),
		PodUsage:            ggui.State(map[string]PodUse(nil)).WithEqual(podUsageEqual),
		KubeconfigReady:     ggui.State(false),
		Pods:                ggui.State(Listing[kubeapi.Pod]{}).WithEqual(podsEqual),
		KubeNodes:           ggui.State([]kubeapi.Node(nil)).WithEqual(nodesEqual),
		PodsWaiting:         ggui.State(false),
		SystemPods:          ggui.State(false),
		SelectedPod:         ggui.State(""),
		PodDetail:           ggui.State(0),
		PodContainer:        ggui.State(""),
		PodLogs:             ggui.State(ContainerLogs{}).WithEqual(ContainerLogs.Equal),
		PodLogPrevious:      ggui.State(false),
		PodLogFollow:        ggui.State(false),
		PodEvents:           ggui.State(Listing[kubeapi.Event]{}).WithEqual(eventsEqual),
		PodYAML:             ggui.State(YAMLState{}),
		PodOwner:            ggui.State(WorkloadRef{}),
		PodQuery:            ggui.State(""),
		PodNode:             ggui.State(""),
		PodSheet:            ggui.State(false),
		Workloads:           ggui.State(Listing[kubeapi.Workload]{}).WithEqual(workloadsEqual),
		Services:            ggui.State(Listing[kubeapi.Service]{}).WithEqual(servicesEqual),
		Ingresses:           ggui.State(Listing[kubeapi.Ingress]{}).WithEqual(ingressesEqual),
		ConfigMaps:          ggui.State(Listing[kubeapi.ConfigMap]{}).WithEqual(configMapsEqual),
		Secrets:             ggui.State(Listing[kubeapi.Secret]{}).WithEqual(secretsEqual),
		PVCs:                ggui.State(Listing[kubeapi.PersistentVolumeClaim]{}).WithEqual(pvcsEqual),
		NodeUsage:           ggui.State(map[string]kubeapi.Usage(nil)).WithEqual(nodeUsageEqual),
		WorkloadQuery:       ggui.State(""),
		ServiceQuery:        ggui.State(""),
		IngressQuery:        ggui.State(""),
		KubeResQuery:        ggui.State(""),
		KubeResKind:         ggui.State(0),
		KubeNamespace:       ggui.State(""),
		WorkloadSort:        ggui.State(TableSort{}),
		ServiceSort:         ggui.State(TableSort{}),
		NodeSort:            ggui.State(TableSort{}),
		SecretViewOpen:      ggui.State(false),
		SecretViewTarget:    ggui.State(kubeapi.Secret{}).WithEqual(kubeapi.Secret.Equal),
		ActiveCluster:       ggui.State(recipes.DefaultClusterName),
		ClusterVersionOpen:  ggui.State(false),
		ClusterVersionImage: ggui.State(""),
		ClusterVersionReset: ggui.State(false),
		NewClusterOpen:      ggui.State(false),
		NewClusterName:      ggui.State(""),
		NewClusterImage:     ggui.State(recipes.K3sImage),
		NewClusterServiceLB: ggui.State(false),
		NewClusterTraefik:   ggui.State(false),
		NewClusterPorts:     ggui.State(""),
		NewClusterMounts:    ggui.State(""),
		NewClusterWarnings:  ggui.State([]string(nil)).WithEqual(slicesEqualStr),
		NewClusterErr:       ggui.State(""),
		K3sVersions:         ggui.State([]recipes.K3sVersion(nil)).WithEqual(slices.Equal[[]recipes.K3sVersion]),
		K3sVersionsLoading:  ggui.State(false),
		K3sVersionsErr:      ggui.State(""),
		HelmReleases:        ggui.State(Listing[kubeapi.HelmRelease]{}).WithEqual(helmReleasesEqual),
		HelmQuery:           ggui.State(""),
		HelmOpen:            ggui.State(""),
		HelmTab:             ggui.State(HelmTabOverview),
		SettingsTab:         ggui.State(SettingsGeneral),
		ExtInstallOpen:      ggui.State(false),
		ExtInstallFrom:      ggui.State(ExtFromGit),
		HelmDetail:          ggui.State(HelmDetailState{}).WithEqual(nil),
		HelmLog:             ggui.State(ContainerLogs{}).WithEqual(ContainerLogs.Equal),
		HelmInstallOpen:     ggui.State(false),
		HelmSearchQuery:     ggui.State(""),
		HelmVerifiedOnly:    ggui.State(true),
		HelmSearchResults:   ggui.State([]artifacthub.Package(nil)).WithEqual(artifactHubPackagesEqual),
		HelmSearching:       ggui.State(false),
		HelmSearchErr:       ggui.State(""),
		HelmSelected:        ggui.State(artifacthub.PackageDetail{}).WithEqual(nil),
		HelmDetailLoading:   ggui.State(false),
		HelmReleaseName:     ggui.State(""),
		HelmTargetNS:        ggui.State("default"),
		HelmChartRepo:       ggui.State(""),
		HelmChartName:       ggui.State(""),
		HelmChartVersion:    ggui.State(""),
		HelmValues:          ggui.State(""),
		HelmInstallBusy:     ggui.State(false),
		HelmInstallErr:      ggui.State(""),
		HelmInstallStep:     ggui.State(HelmStepChart),
		HelmValuesNote:      ggui.State(""),
		HelmCheckErr:        ggui.State(""),
		HelmEditingExisting: ggui.State(false),
		YAMLViewOpen:        ggui.State(false),
		YAMLViewTitle:       ggui.State(""),
		YAMLViewText:        ggui.State(""),
		YAMLViewErr:         ggui.State(""),
		YAMLViewLoading:     ggui.State(false),
		ApplyYAMLOpen:       ggui.State(false),
		ApplyYAMLText:       ggui.State(""),
		ApplyYAMLBusy:       ggui.State(false),
		ApplyYAMLErr:        ggui.State(""),
		Forwards:            ggui.State([]PortForward(nil)).WithEqual(slices.Equal[[]PortForward]),
		ForwardOpen:         ggui.State(false),
		ForwardDraft:        ggui.State(ForwardDraft{}).WithEqual(ForwardDraft.Equal),
		ForwardRemote:       ggui.State(""),
		ForwardLocal:        ggui.State(""),
		ForwardErr:          ggui.State(""),
		ScaleOpen:           ggui.State(false),
		ScaleTarget:         ggui.State(kubeapi.Workload{}).WithEqual(kubeapi.Workload.Equal),
		ScaleReplicas:       ggui.State(1.0),
		LinkCommandsOpen:    ggui.State(false),
		NotesOpen:           ggui.State([]string(nil)).WithEqual(slices.Equal[[]string]),

		EditorOpen:    ggui.State(false),
		EditorTouched: ggui.State(false),
		MountForm:     ggui.State(MountForm{}),
		MountsAsText:  ggui.State(false),
		Draft:         ggui.State(Draft{}),

		ConfirmOpen:       ggui.State(false),
		ConfirmTitle:      ggui.State(""),
		ConfirmText:       ggui.State(""),
		ConfirmLabel:      ggui.State(tr("Confirm")),
		ConfirmSafe:       ggui.State(false),
		PullOpen:          ggui.State(false),
		PullTarget:        ggui.State(PullTargetGVX),
		PullRef:           ggui.State(""),
		PullLog:           ggui.State(""),
		Pulling:           ggui.State(false),
		SearchResults:     ggui.State([]registry.Result(nil)),
		SearchFor:         ggui.State(""),
		SearchBusy:        ggui.State(false),
		SearchErr:         ggui.State(""),
		SearchTags:        ggui.State([]string(nil)),
		SearchTagsOf:      ggui.State(""),
		SearchTagsBusy:    ggui.State(false),
		ExploreOpen:       ggui.State(false),
		ExploreTitle:      ggui.State(""),
		ExploreSource:     ggui.State(""),
		ExploreTab:        ggui.State(ExploreFiles),
		ExploreLoading:    ggui.State(false),
		ExploreProgress:   ggui.State(""),
		ExploreErr:        ggui.State(""),
		ExploreDirErr:     ggui.State(""),
		ExploreFilesNote:  ggui.State(""),
		ExploreLayers:     ggui.State([]imagefs.Layer(nil)).WithEqual(func(a, b []imagefs.Layer) bool { return slices.EqualFunc(a, b, imagefs.Layer.Equal) }),
		ExploreLayer:      ggui.State(0),
		ExplorePath:       ggui.State("/"),
		ExploreQuery:      ggui.State(""),
		ExploreEntries:    ggui.State([]imagefs.Entry(nil)).WithEqual(func(a, b []imagefs.Entry) bool { return slices.EqualFunc(a, b, imagefs.Entry.Equal) }),
		ExploreSelected:   ggui.State(""),
		ExplorePreview:    ggui.State(FilePreview{}).WithEqual(FilePreview.Equal),
		ExploreInspect:    ggui.State(""),
		VolumeOpen:        ggui.State(false),
		VolumeName:        ggui.State(""),
		VolumeDriver:      ggui.State("ext4lite"),
		PaletteOpen:       ggui.State(false),
		PaletteQuery:      ggui.State(""),
		QuitOpen:          ggui.State(false),
		Scope:             ggui.State(ScopeAll),
		GroupSources:      ggui.State(true),
		SourceFolded:      ggui.State(map[string]bool{ScopeSystem: true}),
		UnitSort:          ggui.State(UnitSort{}),
		SheetOpen:         ggui.State(false),
		SheetSize:         ggui.State(SheetHalf),
		SheetHeight:       ggui.State(sheetHalfH),
		Overview:          ggui.State(parseOverview(settings.Overview)),
		OverviewEdit:      ggui.State(false),
		SandboxStatus:     ggui.State("all"),
		ImageQuery:        ggui.State(""),
		ImageUnusedOnly:   ggui.State(false),
		ImageSort:         ggui.State(TableSort{}),
		LocalRegistrySort: ggui.State(TableSort{}),
		VolumeQuery:       ggui.State(""),
		VolumeScope:       ggui.State(VolumeScopeAll),
		VolumeSort:        ggui.State(TableSort{}),
		SnapshotQuery:     ggui.State(""),
		ExploreSplit:      ggui.State(0.47),
		SelectedImage:     ggui.State(""),
		SelectedVolume:    ggui.State(""),
		Extensions:        ggui.State([]ext.ExtensionInfo(nil)).WithEqual(extensionsEqual),
		ExtensionSecrets:  ggui.State(ext.SecretStoreStatus{}),
		ExtNavOpen:        ggui.State(true),
		ExtStates:         ggui.State(map[string]sandbox.State(nil)),
		ExtBuildLogsTick:  ggui.State(0),
		extViews:          map[string]*extViewSession{},
		runCLI:            runCLI,
		runVMHelper:       defaultVMHelperRunner,
		forwarder:         forwardThroughCluster,
	}
	m.dockerExposeLAN.Store(settings.DockerExposeLAN)
	m.dockerSSHAgent.Store(settings.DockerSSHAgent)
	m.dockerBindSymlinks.Store(settings.DockerBindSymlinks)
	m.dockerBindHostPerms.Store(settings.DockerBindHostPerms)
	m.developerMode.Store(settings.DeveloperMode)
	compute(func(r ggui.Read) ext.HostInfo { return m.updateHostInfoSnapshot(r, settings, Engine{}, false) })
	m.watchAmd64Check()
	m.onCleanup(m.Toasts.Close)
	m.onCleanup(m.CloseLocalRegistry)
	m.onCleanup(m.CloseLocalProxy)
	m.onCleanup(m.CloseMCPServer)
	m.onCleanup(m.stopExtensionWatchers)
	m.nodes = &nodenet.Network{Dir: filepath.Join(dataDir, "nodes"), Client: m.Client}
	m.sup = &sandbox.Supervisor{
		Client:    m.Client,
		DataDir:   dataDir,
		Notify:    m.onEvent,
		Prepare:   recipes.Prepare,
		StopGrace: recipes.StopGrace,
		Launch:    m.launch,
		Line:      m.onSandboxLine,
	}
	m.Lang = ggui.Map(m.Settings, func(s store.Settings) string { return ResolveLanguage(s.Language) })
	m.Rows = ggui.Combine(m.Specs, m.States, func(specs []sandbox.Spec, states map[string]sandbox.State) []Row {
		rows := make([]Row, len(specs))
		for i, s := range specs {
			rows[i] = Row{Spec: s, State: states[s.ID]}
		}
		return rows
	}).WithEqual(func(a, b []Row) bool { return slices.EqualFunc(a, b, Row.Equal) })
	m.ExtRows = ggui.Combine(m.Extensions, m.ExtStates, extensionRows).
		WithEqual(func(a, b []Row) bool { return slices.EqualFunc(a, b, Row.Equal) })
	m.initDockerProxy(dataDir)
	m.initBuilds(dataDir)
	m.DockerEndpoint = ggui.Map(m.Settings, func(set store.Settings) string {
		return dockerSettingOf(set).Host()
	})
	m.newLinks()
	m.ContainersAccess = ggui.Map(m.SandboxEngineStatus, func(st SandboxEngineStatus) ContainersAccess {
		if st.Opening {
			return ContainersStarting
		}
		return ContainersOpen
	})
	m.ContainersOpen = ggui.Map(m.ContainersAccess, func(a ContainersAccess) bool { return a == ContainersOpen })
	m.RunningContainers = ggui.Map(m.DockerContainers, func(l Listing[dockerapi.Container]) int {
		n := 0
		for _, c := range l.Items {
			if c.State == "running" {
				n++
			}
		}
		return n
	})
	m.Container = ggui.Combine(m.DockerContainers, m.SelectedContainer, func(l Listing[dockerapi.Container], id string) dockerapi.Container {
		return chosenContainer(l.Items, id)
	}).WithEqual(dockerapi.Container.Equal)
	m.Network = ggui.Combine(m.DockerNetworks, m.SelectedNetwork, func(l Listing[dockerapi.Network], id string) dockerapi.Network {
		return chosenNetwork(l.Items, id)
	}).WithEqual(dockerapi.Network.Equal)
	m.PodsAccess = ggui.Map(m.Rows, podsAccess)
	m.PodsOpen = ggui.Map(m.PodsAccess, func(a PodsAccess) bool { return a == PodsOpen })
	m.RunningPods = ggui.Map(m.Pods, func(l Listing[kubeapi.Pod]) int {
		running, _, _ := podCounts(l.Items)
		return running
	})
	m.Pod = ggui.Derived(func(r ggui.Read) kubeapi.Pod {
		return chosenPod(ownedPods(userPods(r.Get(m.Pods).Items, r.Get(m.SystemPods)), r.Get(m.PodOwner)), r.Get(m.SelectedPod))
	}).WithEqual(kubeapi.Pod.Equal)
	m.watch(m.SystemPods, func(u ggui.UI, on bool) ggui.Cleanup {
		if !on {
			if ref := u.Peek(m.PodOwner); ref != (WorkloadRef{}) && systemNamespace(ref.Namespace) {
				u.Set(m.PodOwner, WorkloadRef{})
			}
		}
		return nil
	})
	m.PodLogContainer = ggui.Combine(m.Pod, m.PodContainer, podLogContainer)
	m.Menus = ggui.Derived(func(r ggui.Read) MenuState {
		ctrs := r.Get(m.DockerContainers)
		s := menuState(r.Get(m.Rows), ctrs, r.Get(m.Pods), r.Get(m.PodsWaiting), r.Get(m.DockerLink.View), r.Get(m.KubeLink.View))
		s.SandboxEngineStatus = r.Get(m.SandboxEngineStatus)
		s.Forwards = menuForwards(r.Get(m.Forwards))
		return s
	}).WithEqual(MenuState.Equal)
	m.Active = m.States.Map(func(states map[string]sandbox.State) int {
		n := 0
		for _, st := range states {
			if st.Status.Active() {
				n++
			}
		}
		return n
	})
	m.Running = m.States.Map(func(states map[string]sandbox.State) int {
		n := 0
		for _, st := range states {
			if st.Status.Active() && !st.Paused {
				n++
			}
		}
		return n
	})
	m.TotalRunning = ggui.Combine(m.Active, m.EngineRunning, func(a, b int) int { return a + b })
	m.DraftError = ggui.Combine(m.Draft, m.Specs, func(d Draft, specs []sandbox.Spec) string {
		spec, err := d.Spec()
		if err != nil {
			return err.Error()
		}
		if err := spec.Validate(); err != nil {
			return err.Error()
		}
		for _, s := range specs {
			if s.Name == spec.Name && s.ID != spec.ID {
				return tr("another sandbox is called %s", spec.Name)
			}
		}
		return ""
	})
	m.DraftWarning = ggui.Derived(func(r ggui.Read) string {
		feat := r.Get(m.RungvFeatures)
		if r.Get(m.DraftError) != "" || !r.Get(m.Engine).Ready() {
			return ""
		}
		spec, err := r.Get(m.Draft).Spec()
		if err != nil {
			return ""
		}
		if err := sandbox.CheckFeatures(spec, feat); err != nil {
			return err.Error()
		}
		return ""
	})
	m.DraftAction = ggui.Combine(m.Draft, m.States, func(d Draft, states map[string]sandbox.State) editorAction {
		if d.ID == "" {
			return editorAction{}
		}
		st := states[d.ID]
		active, ok := m.activeSpec(d.ID)
		spec, err := d.Spec()
		if err != nil {
			run := st.Status.Active()
			return editorAction{
				running:      run,
				control:      run && st.Control,
				dynamicPorts: run && st.DynamicPorts,
				bindAttach:   run && (st.BindAttach || st.LiveMounts),
				volumeAttach: run && st.VolumeAttach,
				netQoS:       run && st.NetQoS,
				natPolicy:    run && st.NATPolicy,
			}
		}
		return editorActionOf(st, active, ok, spec)
	})
	m.DraftLine = m.Draft.Map(func(d Draft) string {
		spec, err := d.Spec()
		if err != nil {
			return "# " + err.Error()
		}
		p := m.previewPaths()
		if spec.Checkpoint {
			p.ControlSocket, p.CheckpointDir = "<control.sock>", "<snapshot-dir>"
		}
		return wrapCommand(spec.RunArgs(p))
	})
	m.initAppUpdater(dataDir)
	return m
}

// wrapCommand formats a rungv command over several lines, one flag and its
// value per line, as the recipes in the gvx docs are written.
func wrapCommand(args []string) string {
	var b strings.Builder
	b.WriteString("rungvx")
	i := 0
	if len(args) > 0 {
		b.WriteString(" " + rungv.Quote(args[0]))
		i = 1
	}
	for i < len(args) {
		a := args[i]
		if strings.HasPrefix(a, "-") && !strings.Contains(a, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && takesValue(a) {
			b.WriteString(" \\\n  " + rungv.Quote(a) + " " + rungv.Quote(args[i+1]))
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			b.WriteString(" \\\n  " + rungv.Quote(a))
			i++
			continue
		}
		// The image and its command.
		b.WriteString(" \\\n  " + rungv.FormatArgs(args[i:]))
		break
	}
	return b.String()
}

func takesValue(flag string) bool {
	switch flag {
	case "-ro", "-isolate-lan", "--host-ca-certs", "--privileged=false",
		"-read-only", "--read-only",
		"-auto-publish", "--auto-publish",
		"-dynamic-ports", "--dynamic-ports",
		"-allow-bind-attach", "--allow-bind-attach",
		"-allow-volume-attach", "--allow-volume-attach",
		"-keep-blobs", "--keep-blobs",
		"-i", "-t":
		return false
	}
	return true
}

// Attach gives the model its host once the app exists.
func (m *Model) Attach(host ggui.Host) {
	m.host = host
	if m.UpdateCtrl != nil && host != nil {
		m.UpdateCtrl.SetPost(host.Post)
	}
}

// SetMenuSource supplies the application menu items for non-macOS windows
// that render ui.AppMenubar inside the window frame.
func (m *Model) SetMenuSource(fn func() []ggui.MenuItem) { m.appMenu = fn }

func (m *Model) appMenus() []ggui.MenuItem {
	if m.appMenu == nil {
		return nil
	}
	return m.appMenu()
}

// Supervisor is the model's process supervisor.
func (m *Model) Supervisor() *sandbox.Supervisor { return m.sup }

// Client returns the current rungv client; safe from any goroutine.
func (m *Model) Client() *rungv.Client {
	m.clientMu.Lock()
	defer m.clientMu.Unlock()
	if m.client == nil {
		return &rungv.Client{}
	}
	c := *m.client
	return &c
}

func (m *Model) post(fn func(ggui.UI)) {
	if m.host != nil {
		m.host.Post(func() { ggui.RunAction(fn) })
	}
}

// async runs work on a goroutine and done with its error on the UI thread.
func (m *Model) async(work func(ctx context.Context) error, done func(ggui.UI, error)) {
	m.asyncFor(10*time.Minute, work, done)
}

func (m *Model) toastError(u ggui.UI, title string, err error) {
	desc := err.Error()
	if advice := rungv.Diagnose(desc, 0); advice != "" {
		desc += "\n" + advice
	}
	m.Toasts.Push(u, ui.Toast(title, desc).Error().Duration(8*time.Second))
}

func (m *Model) toastOK(u ggui.UI, title, desc string) {
	m.Toasts.Push(u, ui.Toast(title, desc).Success())
}

// Confirm asks before running action.
func (m *Model) Confirm(u ggui.UI, title, text, label string, action func(ggui.UI)) {
	u.Set(m.ConfirmTitle, title)
	u.Set(m.ConfirmText, text)
	u.Set(m.ConfirmLabel, label)
	m.confirmAction = action
	u.Set(m.ConfirmSafe, false)
	u.Set(m.ConfirmOpen, true)
}

// Offer asks before running an action that destroys nothing, such as
// starting what another action needs.
func (m *Model) Offer(u ggui.UI, title, text, label string, action func(ggui.UI)) {
	m.Confirm(u, title, text, label, action)
	u.Set(m.ConfirmSafe, true)
}

// RunConfirmed runs the pending confirmation.
func (m *Model) RunConfirmed(u ggui.UI) {
	if fn := m.confirmAction; fn != nil {
		m.confirmAction = nil
		fn(u)
	}
}

// homePage is the app's main page: Overview unless hidden in Settings, in
// which case Sandboxes is the main page.
func homePage(s store.Settings) string {
	if s.HideOverview {
		return PageSandboxes
	}
	return PageDashboard
}

// Go switches the page. The Containers page opens only while the Docker
// Engine runs, and the cluster's views, its pods among them, only while
// the cluster does, as the sidebar and the menus that lead there say.
func (m *Model) Go(u ggui.UI, page string) {
	if page == PageDashboard && u.Peek(m.Settings).HideOverview {
		page = PageSandboxes
	}
	if (page == PageContainers || page == PageNetworks) && u.Peek(m.ContainersAccess) != ContainersOpen ||
		clusterPage(page) && u.Peek(m.PodsAccess) != PodsOpen {
		return
	}
	if prev := u.Peek(m.Page); prev != page && strings.HasPrefix(prev, PageExtensionPrefix) {
		m.cancelExtensionStream()
	}
	if page != PageDashboard {
		// Its tiles as they were changed are kept, as by Done.
		m.DoneOverview(u)
	}
	u.Set(m.Page, page)
	switch page {
	case PageImages:
		m.LoadImages(u)
		m.LoadDockerImages(u)
		m.LoadLocalRegistry(u)
	case PageBuilds:
		// The builder's state as it is now: its history is followed while
		// it runs.
		m.refreshBuilderState(u)
	case PageVolumes:
		m.LoadVolumes(u)
	case PageSnapshots:
		m.LoadSnapshots(u)
	case PageDashboard:
		m.LoadDisk()
		m.LoadSnapshots(u)
		m.LoadDocker(u)
		m.LoadDockerNetworks(u)
		m.LoadPods(u)
	case PageSandboxes:
		m.LoadDocker(u)
		m.LoadPods(u)
	case PageSettings:
		m.LoadDisk()
		m.LoadLocalRegistry(u)
	case PageLabs:
		if amd64BuilderPlatform() {
			m.CheckAmd64(u)
			m.refreshAmd64State(u)
			m.refreshMicroVMState(u)
		}
		m.refreshExtensions(u)
	case PageExtensions:
		m.refreshExtensions(u)
	case PageDocker:
		m.LoadDocker(u)
		m.LoadDockerImages(u)
		m.LoadDockerNetworks(u)
	case PageContainers:
		u.Set(m.SheetOpen, true)
		m.raiseSheet(u)
		m.LoadDocker(u)
	case PageNetworks:
		m.LoadDocker(u)
		m.LoadDockerNetworks(u)
	case PageKubernetes:
		m.CheckKubeconfig(u)
		m.LoadPods(u)
	case PagePods, PageWorkloads, PageServices:
		m.LoadPods(u)
	}
}

// connectTab is the index of the Connect tab of the sandbox details.
const connectTab = 1

// ---- Engine -------------------------------------------------------------

// Start locates rungv, loads everything and starts the autostart
// sandboxes. Call it on the UI thread after Attach.
func (m *Model) Start(u ggui.UI) {
	m.refreshStates(u)
	if specs := u.Peek(m.Specs); len(specs) > 0 {
		u.Set(m.Selected, specs[0].ID)
	}
	if !m.Offline {
		u.Set(m.SandboxEngineStatus, SandboxEngineStatus{Opening: true})
	}
	m.DetectEngine(u, func(u ggui.UI, ok bool) {
		if ok {
			m.startWithApp(u)
		}
	})
	m.syncBundledDocker(u)
	m.refreshRungvPathState(u)
	m.startDockerProxy(u)
	m.followLocalRegistry()
	m.followLocalProxy()
	m.followMCPServer()
	// followExtensions starts the extensions once rungvx was looked for.
	m.followExtensions()
	m.followDocker()
	m.followPods()
	m.followHelm()
	m.followForwards()
	m.followSandboxUsage()
	m.followUsageHistory()
	m.followContainerUsage()
	m.followLinks()
	// A registration to start at login names the program; one that has
	// moved since is named again.
	m.refreshAutostart(u)
	if !u.Peek(m.Settings).NoUpdateCheck {
		m.CheckUpdate(u, true)
	}
	m.startAppUpdates(u)
	stopNow := make(chan struct{})
	m.onCleanup(func() { close(stopNow) })
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopNow:
				return
			case <-t.C:
				m.post(func(u ggui.UI) { u.Set(m.Now, time.Now()) })
			}
		}
	}()
}

// DetectEngine looks for rungv and asks it about the host.
func (m *Model) DetectEngine(u ggui.UI, then func(_ ggui.UI, ok bool)) {
	set := u.Peek(m.Settings)
	m.detectGen++
	gen := m.detectGen
	u.Update(m.Engine, func(e Engine) Engine { e.Loading = true; return e })
	type result struct {
		e        Engine
		c        *rungv.Client
		features rungv.Features
	}
	var r result
	m.async(func(ctx context.Context) error {
		path, err := rungv.Locate(set.RungvPath)
		r.e = Engine{Path: path, Checked: true}
		if err != nil {
			r.e.Err = tr("rungvx was not found. Install it, or set its path in Settings.")
			return nil
		}
		c := &rungv.Client{Path: path, CacheDir: rungv.ExpandHome(set.CacheDir), VolumeDir: rungv.ExpandHome(set.VolumeDir)}
		r.c = c
		if v, err := c.Version(ctx); err == nil {
			r.e.Version = v
		} else {
			r.e.Err = tr("rungvx did not run: ") + err.Error()
			return nil
		}
		info, err := c.Info(ctx)
		if err != nil {
			r.e.Err = tr("rungvx info failed: ") + err.Error()
			return nil
		}
		if home, err := os.UserHomeDir(); err == nil {
			// Nothing runs from the cache yet: the engine opens after this.
			if info, err = c.KeepImages(ctx, runtime.GOOS, home, m.ImageStoreDir, info); err != nil {
				log.Printf("rungvx: the images stay in %s: %v", info.LayerCacheDir, err)
			}
		}
		r.e.Info = info
		r.features = c.Features(ctx)
		r.e.GPURenderer = rungv.LocateGPURenderer(path)
		r.e.GPURendererVersion = rungv.GPURendererVersion(path)
		return nil
	}, func(u ggui.UI, _ error) {
		if m.detectGen != gen {
			return
		}
		m.clientMu.Lock()
		if r.e.Err == "" {
			m.client = r.c
		} else {
			m.client = nil
		}
		m.clientMu.Unlock()
		u.Set(m.RungvFeatures, r.features)
		u.Set(m.Engine, r.e)
		m.refreshRungvPathState(u)
		ok := r.e.Path != "" && r.e.Err == ""
		ready := ok && len(r.e.Info.AvailableBackends) > 0
		if ok {
			m.LoadImages(u)
			m.LoadVolumes(u)
			m.LoadDisk()
			m.LoadSnapshots(u)
		}
		if ready {
			m.openSandboxEngine(u)
		} else {
			u.Set(m.SandboxEngineStatus, SandboxEngineStatus{Opening: false})
		}
		if then != nil {
			then(u, ready)
		}
	})
}

// SignRungv signs the binary with the hypervisor entitlement (macOS).
func (m *Model) SignRungv(u ggui.UI) {
	path := u.Peek(m.Engine).Path
	if path == "" {
		return
	}
	m.async(func(ctx context.Context) error {
		return rungv.Sign(ctx, path)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Signing failed"), err)
			return
		}
		rungv.ForgetFeatures(path)
		if abs, err := filepath.Abs(path); err == nil && abs != path {
			rungv.ForgetFeatures(abs)
		}
		m.toastOK(u, tr("rungvx signed"), tr("Hypervisor.framework access is granted."))
		m.DetectEngine(u, nil)
	})
}

// ---- Sandboxes ----------------------------------------------------------

func (m *Model) onEvent(e sandbox.Event) {
	switch e.Kind {
	case sandbox.EventPortBusy:
		m.post(func(u ggui.UI) { m.notePortBusy(u, e); m.announce(u, e) })
	case sandbox.EventReady, sandbox.EventExited:
		m.post(func(u ggui.UI) {
			if e.Kind == sandbox.EventExited && u.Peek(m.Selected) == e.ID {
				u.Set(m.DmesgMode, false)
				u.Set(m.DmesgLines, nil)
			}
			m.refreshStates(u)
			m.announce(u, e)
		})
	default:
		m.dirty.Store(true)
		if m.scheduled.CompareAndSwap(false, true) {
			time.AfterFunc(120*time.Millisecond, func() {
				m.scheduled.Store(false)
				if m.dirty.Swap(false) {
					m.post(m.refreshStates)
				}
			})
		}
	}
}

func (m *Model) announce(u ggui.UI, e sandbox.Event) {
	spec, ok := m.spec(e.ID)
	if !ok || m.quitting {
		return
	}
	st := m.sup.State(e.ID)
	switch e.Kind {
	case sandbox.EventPortBusy:
		_, port, _ := net.SplitHostPort(e.Port)
		n, err := strconv.Atoi(port)
		if err != nil {
			return
		}
		m.Toasts.Push(u, ui.Toast(tr("Port %d is already in use on this computer", n),
			tr("A container publishes it, and will not be reachable at 127.0.0.1:%d until what uses it stops.", n)).Warning().Duration(8*time.Second).
			Action(tr("Logs"), func(u ggui.UI) { m.ShowSandbox(u, e.ID, 0) }))
	case sandbox.EventReady:
		m.toastOK(u, tr("%s is ready", spec.Name), m.readyText(spec))
		if spec.Recipe == recipes.Kubernetes {
			m.CheckKubeconfig(u)
			m.CheckLink(m.KubeLink) // it has written its kubeconfig now
		}
	case sandbox.EventExited:
		if m.restartNodeOverAddress(u, spec) {
			return
		}
		again, gaveUp := m.restartByPolicy(u, spec, e.State)
		if again {
			m.LoadVolumes(u)
			m.LoadSnapshots(u)
			return
		}
		// An engine that ended before it was ever ready is not started again
		// with the app, to fail there again; one that ended after it was up
		// is, as the user left it running: it may have been ended with the
		// session at a logout.
		if (e.State.Status == sandbox.Failed || e.State.Status == sandbox.Exited) && e.State.ReadyAt.IsZero() {
			m.setResume(u, e.ID, false)
		}
		switch st.Status {
		case sandbox.Failed:
			desc := st.Error
			if st.Advice != "" {
				desc = st.Advice + "\n" + st.Error
			}
			if gaveUp {
				desc = tr("It ended %d times in a row soon after it started, and is not started again.", restartMaxTries) + "\n" + desc
			}
			m.Toasts.Push(u, ui.Toast(fmt.Sprintf(tr("%s failed (exit %d)"), spec.Name, st.ExitCode), desc).Error().Duration(10*time.Second).
				Action(tr("Logs"), func(u ggui.UI) { m.ShowSandbox(u, e.ID, 0) }))
		case sandbox.Exited:
			if gaveUp {
				m.Toasts.Push(u, ui.Toast(tr("%s exited", spec.Name), tr("It ended %d times in a row soon after it started, and is not started again.", restartMaxTries)).Warning().Duration(10*time.Second).
					Action(tr("Logs"), func(u ggui.UI) { m.ShowSandbox(u, e.ID, 0) }))
				break
			}
			m.Toasts.Push(u, ui.Toast(tr("%s exited", spec.Name), tr("The guest command finished with code 0.")).Info())
		}
		m.LoadVolumes(u)
		m.LoadSnapshots(u)
	}
}

func (m *Model) readyText(s sandbox.Spec) string {
	switch s.Recipe {
	case recipes.Kubernetes:
		return tr("kubectl can reach the cluster with KUBECONFIG=%s.", recipes.Kubeconfig())
	case recipes.Registry:
		return tr("Push images to %s from the Docker Engine; pods pull them from there.", recipes.RegistryHost())
	}
	return tr("The sandbox is running.")
}

// refreshStates copies the supervisor's states and the selected logs into
// signals.
func (m *Model) refreshStates(u ggui.UI) {
	specs := u.Peek(m.Specs)
	states := make(map[string]sandbox.State, len(specs))
	for _, s := range specs {
		states[s.ID] = m.sup.State(s.ID)
	}
	u.Set(m.States, states)
	m.refreshExtStates(u)
	m.refreshLogs(u)
}

func (m *Model) refreshLogs(u ggui.UI) {
	id := u.Peek(m.Selected)
	if id == "" {
		if m.logSeq != -1 {
			u.Set(m.Logs, nil)
			m.logSeq = -1
		}
		return
	}
	logs := m.sup.Logs(id)
	if seq := logs.Seq(); seq != m.logSeq {
		m.logSeq = seq
		u.Set(m.Logs, logs.Snapshot())
	}
}

// Select shows a sandbox in the detail panel.
func (m *Model) Select(u ggui.UI, id string) {
	if u.Peek(m.Selected) == id {
		return
	}
	u.Set(m.Selected, id)
	u.Set(m.DmesgMode, false)
	u.Set(m.DmesgLines, nil)
	m.logSeq = -2
	m.refreshLogs(u)
}

// ShowSandbox opens the sandboxes page on a sandbox and detail tab.
func (m *Model) ShowSandbox(u ggui.UI, id string, tab int) {
	m.Select(u, id)
	u.Set(m.Detail, tab)
	u.Set(m.SheetOpen, true)
	m.raiseSheet(u)
	m.Go(u, PageSandboxes)
}

func (m *Model) spec(id string) (sandbox.Spec, bool) {
	for _, s := range snapshot(m.Specs) {
		if s.ID == id {
			return s, true
		}
	}
	return sandbox.Spec{}, false
}

func (m *Model) saveSpecs(u ggui.UI, specs []sandbox.Spec) {
	u.Set(m.Specs, specs)
	if err := m.store.SaveSandboxes(specs); err != nil {
		m.toastError(u, tr("Could not save sandboxes"), err)
	}
	m.refreshStates(u)
}

// StartSandbox starts a saved sandbox.
func (m *Model) StartSandbox(u ggui.UI, id string) {
	m.forgetRestart(id)
	m.startSandbox(u, id, true)
}

// startSandbox is StartSandbox, the cluster's server with its agents when
// whole says so: alone, they are started when they can join it.
func (m *Model) startSandbox(u ggui.UI, id string, whole bool) {
	spec, ok := m.spec(id)
	if !ok || m.sup.State(id).Status.Active() {
		return // a cluster's agent its server started already
	}
	if !u.Peek(m.Engine).Ready() {
		m.toastError(u, tr("The engine is not ready"), errors.New(engineProblem(u.Peek(m.Engine))))
		return
	}
	if err := m.sup.Start(spec); err != nil {
		m.toastError(u, tr("Could not start %s", spec.Name), err)
		return
	}
	m.setResume(u, id, true)
	if spec.Recipe == recipes.Kubernetes && whole {
		// The cluster starts whole: its agents with its server.
		m.forAgents(u, spec, func(u ggui.UI, a string, st sandbox.State) {
			if !st.Status.Active() {
				m.StartSandbox(u, a)
			}
		})
	}
	m.refreshStates(u)
	m.LoadVolumes(u)
}

// startWithApp starts what starts with the app: the sandboxes set to, and
// the recipe sandboxes the user left running when the app last ended.
func (m *Model) startWithApp(u ggui.UI) {
	for _, id := range launchStarts(u.Peek(m.Specs), u.Peek(m.Settings).Resume) {
		m.StartSandbox(u, id)
	}
}

// launchStarts picks from specs the sandboxes to start with the app.
func launchStarts(specs []sandbox.Spec, resume []string) []string {
	var ids []string
	for _, s := range specs {
		if s.AutoStart || s.Recipe != "" && slices.Contains(resume, s.ID) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// setResume notes whether the user wants a recipe sandbox running, so that
// one left running starts again with the app. The recipe sandboxes are the
// engines the app hosts for docker and kubectl; any sandbox can be set to
// start with the app instead. It is the user's will that counts: starting
// and stopping one note it, and quitting, which stops every sandbox, does
// not.
func (m *Model) setResume(u ggui.UI, id string, on bool) {
	if spec, ok := m.spec(id); on && (!ok || spec.Recipe == "") {
		return
	}
	if slices.Contains(u.Peek(m.Settings).Resume, id) == on {
		return
	}
	m.UpdateSettings(u, func(s *store.Settings) {
		s.Resume = slices.DeleteFunc(slices.Clone(s.Resume), func(r string) bool { return r == id })
		if on {
			s.Resume = append(s.Resume, id)
		}
	})
}

func engineProblem(e Engine) string {
	switch {
	case e.Err != "":
		return e.Err
	case len(e.Info.AvailableBackends) == 0:
		return tr("rungvx found no execution backend on this host.")
	}
	return tr("rungvx is still being checked.")
}

// StopSandbox stops a running sandbox, as the user asked: a recipe
// sandbox is not started again with the app.
func (m *Model) StopSandbox(u ggui.UI, id string) {
	m.forgetRestart(id)
	m.setResume(u, id, false)
	timeout := time.Duration(u.Peek(m.Settings).StopTimeout) * time.Second
	go func() { _ = m.sup.Stop(id, timeout) }()
	if spec, ok := m.spec(id); ok && spec.Recipe == recipes.Kubernetes {
		// and the cluster stops whole.
		m.forAgents(u, spec, func(u ggui.UI, a string, st sandbox.State) {
			if st.Status.Active() {
				m.StopSandbox(u, a)
			}
		})
	}
}

// RestartSandbox stops and starts a sandbox.
func (m *Model) RestartSandbox(id string) {
	timeout := time.Duration(snapshot(m.Settings).StopTimeout) * time.Second
	m.async(func(context.Context) error {
		return m.sup.Stop(id, timeout)
	}, func(u ggui.UI, _ error) { m.StartSandbox(u, id) })
}

// PauseSandbox freezes a running sandbox over its control socket.
// Any open terminal sessions in the sandbox are closed (and swept) first while
// the guest can still accept exec calls.
func (m *Model) PauseSandbox(u ggui.UI, id string) {
	spec, ok := m.spec(id)
	if !ok {
		return
	}
	if spec.Recipe == recipes.Kubernetes {
		m.forAgents(u, spec, func(u ggui.UI, a string, st sandbox.State) {
			if st.Status == sandbox.Running && !st.Paused && st.Control {
				m.PauseSandbox(u, a)
			}
		})
	}
	m.async(func(ctx context.Context) error {
		m.closeTerminalsFor(sandboxTermTarget(id))
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if m.pauseSandboxFn != nil {
			return m.pauseSandboxFn(ctx, id)
		}
		return m.sup.Pause(ctx, id)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not pause %s", spec.Name), err)
		}
		m.refreshStates(u)
	})
}

// ResumeSandbox thaws a paused sandbox over its control socket and drains any
// terminal sweeps that were deferred while it was paused.
func (m *Model) ResumeSandbox(u ggui.UI, id string) {
	spec, ok := m.spec(id)
	if !ok {
		return
	}
	if spec.Recipe == recipes.Kubernetes {
		m.forAgents(u, spec, func(u ggui.UI, a string, st sandbox.State) {
			if st.Status.Active() && st.Paused {
				m.ResumeSandbox(u, a)
			}
		})
	}
	m.async(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		if m.unpauseSandboxFn != nil {
			err = m.unpauseSandboxFn(ctx, id)
		} else {
			err = m.sup.Unpause(ctx, id)
		}
		if err != nil {
			return err
		}
		m.drainSandboxSweeps(ctx, id)
		return nil
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.toastError(u, tr("Could not resume %s", spec.Name), err)
		}
		m.refreshStates(u)
	})
}

func (m *Model) sandboxControl(id string) (sandbox.Control, bool) {
	if m.controlOf != nil {
		return m.controlOf(id)
	}
	if m.sup == nil {
		return nil, false
	}
	return m.sup.Control(id)
}

func (m *Model) activeSpec(id string) (sandbox.Spec, bool) {
	if m.sup != nil {
		if s, ok := m.sup.ActiveSpec(id); ok {
			return s, true
		}
	}
	if m.Offline {
		if s, ok := m.spec(id); ok && snapshot(m.States)[id].Status.Active() {
			return s, true
		}
	}
	return sandbox.Spec{}, false
}

func (m *Model) applyLiveSandbox(ctx context.Context, id string, diff sandbox.LiveDiff) error {
	if m.applyLiveFn != nil {
		return m.applyLiveFn(ctx, id, diff)
	}
	if m.updateSandboxFn != nil && !diff.Update.IsZero() &&
		diff.NATPolicyFile == "" &&
		len(diff.AddPorts) == 0 && len(diff.RemovePorts) == 0 &&
		len(diff.AddMounts) == 0 && len(diff.RemoveMounts) == 0 &&
		len(diff.RemountMounts) == 0 {
		_, err := m.updateSandboxFn(ctx, id, diff.Update)
		return err
	}
	return m.sup.ApplyLive(ctx, id, diff)
}

func liveDiffToastDesc(diff sandbox.LiveDiff) string {
	if diff.NATPolicyFile == "" &&
		len(diff.AddPorts) == 0 && len(diff.RemovePorts) == 0 &&
		len(diff.AddMounts) == 0 && len(diff.RemoveMounts) == 0 &&
		len(diff.RemountMounts) == 0 &&
		diff.Update.PidsLimit == nil &&
		diff.Update.NetTXBPS == nil && diff.Update.NetRXBPS == nil {
		return tr("The running sandbox has the new memory, CPU and LAN settings.")
	}
	return tr("The running sandbox has been updated without restarting.")
}

// AskDelete confirms and removes a sandbox.
func (m *Model) AskDelete(u ggui.UI, id string) {
	spec, ok := m.spec(id)
	if !ok {
		return
	}
	if spec.Recipe == recipes.KubernetesAgent {
		// A node leaves its cluster as it goes, and takes its volumes.
		m.AskRemoveNode(u, id)
		return
	}
	text := tr("The sandbox definition and its logs are removed. Volumes and images stay.")
	if m.sup.State(id).Status.Active() {
		text = tr("The sandbox is running and will be stopped. ") + text
	}
	// The cluster's server goes with its agents.
	gone := []string{id}
	if spec.Recipe == recipes.Kubernetes {
		if agents := agentsOfServer(u.Peek(m.Specs), spec); len(agents) > 0 {
			gone = append(gone, agents...)
			text = trn(len(agents), "Its %d other node is deleted with it. ", "Its %d other nodes are deleted with it. ") + text
		}
	}
	m.Confirm(u, tr("Delete %s?", spec.Name), text, tr("Delete sandbox"), func(u ggui.UI) {
		timeout := time.Duration(u.Peek(m.Settings).StopTimeout) * time.Second
		for _, g := range gone {
			m.forgetRestart(g)
		}
		m.async(func(context.Context) error {
			var errs []error
			for _, g := range gone {
				errs = append(errs, m.sup.Stop(g, timeout))
			}
			return errors.Join(errs...)
		}, func(u ggui.UI, _ error) {
			for _, g := range gone {
				m.sup.Forget(g)
				m.setResume(u, g, false)
			}
			specs := slices.DeleteFunc(slices.Clone(u.Peek(m.Specs)), func(s sandbox.Spec) bool { return slices.Contains(gone, s.ID) })
			if slices.Contains(gone, u.Peek(m.Selected)) {
				next := ""
				if len(specs) > 0 {
					next = specs[0].ID
				}
				m.Select(u, next)
			}
			m.saveSpecs(u, specs)
			m.Toasts.Push(u, ui.Toast(tr("Deleted %s", spec.Name), tr("Its volumes are still listed under Volumes.")).Info())
		})
	})
}

// Duplicate copies a sandbox into the editor as a new one.
func (m *Model) Duplicate(u ggui.UI, id string) {
	spec, ok := m.spec(id)
	if !ok {
		return
	}
	c := spec.Clone()
	c.ID = ""
	c.Name = uniqueName(u.Peek(m.Specs), spec.Name+"-copy")
	c.AutoStart = false
	m.OpenEditor(u, c)
}

func uniqueName(specs []sandbox.Spec, name string) string {
	taken := map[string]bool{}
	for _, s := range specs {
		taken[s.Name] = true
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d", name, i); !taken[n] {
			return n
		}
	}
}

// NewSandbox opens the editor on an empty sandbox, or one for image.
func (m *Model) NewSandbox(u ggui.UI, image string) {
	spec := sandbox.Spec{Image: image}
	if image != "" {
		spec.Name = uniqueName(u.Peek(m.Specs), sandbox.SuggestName(image))
	}
	m.OpenEditor(u, spec)
}

// EditSandbox opens the editor on a saved sandbox.
func (m *Model) EditSandbox(u ggui.UI, id string) {
	if spec, ok := m.spec(id); ok {
		m.OpenEditor(u, spec)
	}
}

// OpenEditor shows the editor sheet with spec.
func (m *Model) OpenEditor(u ggui.UI, spec sandbox.Spec) {
	d := DraftFrom(spec)
	m.editorInitial = d
	u.Set(m.EditorTouched, false)
	u.Set(m.MountForm, MountForm{})
	u.Set(m.MountsAsText, false)
	u.Set(m.Draft, d)
	u.Set(m.EditorOpen, true)
}

// EditorDirty reports whether the draft in the open editor differs from when
// the editor opened.
func (m *Model) EditorDirty(u ggui.UI) bool {
	return u.Peek(m.Draft) != m.editorInitial
}

// CloseEditor closes the editor sheet, asking for confirmation when the user
// has unsaved changes.
func (m *Model) CloseEditor(u ggui.UI) {
	if !u.Peek(m.EditorOpen) {
		return
	}
	if m.EditorDirty(u) {
		m.Confirm(u, tr("Discard unsaved changes?"),
			tr("Your edits to the sandbox settings have not been saved."),
			tr("Discard changes"),
			func(u ggui.UI) { u.Set(m.EditorOpen, false) })
		return
	}
	u.Set(m.EditorOpen, false)
}

// isBusy reports whether an asynchronous mutation keyed by k is in flight.
func (m *Model) isBusy(k string) bool {
	return snapshot(m.BusyOps)[k]
}

// setBusy marks or clears an in-flight mutation key k for reactive UI buttons.
func (m *Model) setBusy(u ggui.UI, k string, on bool) {
	setKeys(u, m.BusyOps, on, k)
}

// SaveDraft stores the editor's sandbox, and starts it with start.
func (m *Model) SaveDraft(u ggui.UI, start bool) bool {
	u.Set(m.EditorTouched, true)
	d := u.Peek(m.Draft)
	spec, err := d.Spec()
	if err == nil {
		err = spec.Validate()
	}
	if err != nil {
		m.toastError(u, tr("Check the sandbox settings"), err)
		return false
	}
	specs := slices.Clone(u.Peek(m.Specs))
	for _, s := range specs {
		if s.Name == spec.Name && s.ID != spec.ID {
			m.toastError(u, tr("Name in use"), errors.New(tr("another sandbox is called %s", spec.Name)))
			return false
		}
	}
	st := sandbox.State{}
	if spec.ID != "" {
		st = m.sup.State(spec.ID)
		if !st.Status.Active() && m.Offline {
			st = u.Peek(m.States)[spec.ID]
		}
	}
	active := spec.ID != "" && st.Status.Active()
	var (
		applyLive   bool
		liveChecked bool
		liveDiff    sandbox.LiveDiff
	)
	if active && st.Control {
		if runningSpec, ok := m.activeSpec(spec.ID); ok {
			if diff, live := sandbox.ComputeLiveDiff(runningSpec, spec, st); live {
				liveChecked = true
				if !diff.IsZero() {
					applyLive = true
					liveDiff = diff
				}
			}
		}
	}
	if spec.ID == "" {
		spec.ID = sandbox.NewID()
		spec.CreatedAt = time.Now()
		specs = append(specs, spec)
	} else {
		i := slices.IndexFunc(specs, func(s sandbox.Spec) bool { return s.ID == spec.ID })
		if i < 0 {
			specs = append(specs, spec)
		} else {
			if active && !start && !liveChecked && !specs[i].Equal(spec) {
				m.Toasts.Push(u, ui.Toast(tr("Saved %s", spec.Name), tr("Restart the sandbox to apply the changes: ports and mounts are fixed while it runs.")).Warning())
			}
			specs[i] = spec
		}
	}
	m.saveSpecs(u, specs)
	u.Set(m.EditorOpen, false)
	m.Select(u, spec.ID)
	if applyLive && start {
		id, name, diff := spec.ID, spec.Name, liveDiff
		m.async(func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return m.applyLiveSandbox(ctx, id, diff)
		}, func(u ggui.UI, err error) {
			if err != nil {
				m.toastError(u, tr("Could not change the running sandbox"), err)
				return
			}
			m.toastOK(u, tr("Applied to %s", name), liveDiffToastDesc(diff))
			m.refreshStates(u)
		})
		return true
	}
	if applyLive && !start {
		m.Toasts.Push(u, ui.Toast(tr("Saved %s", spec.Name), tr("Saved for the next start without changing the running sandbox.")).Info())
		return true
	}
	if liveChecked {
		// Controllable running sandbox with zero live diff (e.g. only AutoStart
		// changed or nothing changed): keep the spec saved without restarting.
		return true
	}
	if start {
		if active {
			m.RestartSandbox(spec.ID)
		} else {
			m.StartSandbox(u, spec.ID)
		}
		u.Set(m.Detail, 0)
		m.Go(u, PageSandboxes)
	}
	return true
}

// CreateFromRecipe saves the preset's sandbox once and starts it.
func (m *Model) CreateFromRecipe(u ggui.UI, key string) {
	for _, s := range u.Peek(m.Specs) {
		if s.Recipe == key {
			m.Select(u, s.ID)
			if !m.sup.State(s.ID).Status.Active() {
				m.StartSandbox(u, s.ID)
			}
			return
		}
	}
	var spec sandbox.Spec
	switch key {
	case recipes.Kubernetes:
		set := u.Peek(m.Settings)
		spec = recipes.KubernetesNodeWith(!set.K3sNoServiceLB)
		if !set.K3sNoTraefik {
			spec = recipes.WithTraefik(spec, true)
		}
		spec = m.onFreeWebPorts(u, spec)
		spec = recipes.WithK3sImage(spec, compute(func(r ggui.Read) string { return m.DefaultK3sImage(r) }))
	case recipes.Registry:
		spec = recipes.ImageRegistry()
	default:
		return
	}
	spec.Name = uniqueName(u.Peek(m.Specs), spec.Name)
	m.saveSpecs(u, append(slices.Clone(u.Peek(m.Specs)), spec))
	m.Select(u, spec.ID)
	m.StartSandbox(u, spec.ID)
}

// upgradeRecipes brings the recipe sandboxes an earlier version of the app
// saved to what the recipes make now, as recipes.Upgrade does: they start
// so the next time, with what the user changed of them.
func upgradeRecipes(specs []sandbox.Spec) ([]sandbox.Spec, bool) {
	out := slices.Clone(specs)
	upgraded := false
	for i, s := range out {
		if up, changed := recipes.Upgrade(s); changed {
			out[i], upgraded = up, true
		}
	}
	return out, upgraded
}

// OpenRecipe shows what a preset's sandbox runs: the Docker and Kubernetes
// pages, and for the image registry, which has no page, its sandbox's
// Connect tab.
func (m *Model) OpenRecipe(u ggui.UI, key string) {
	switch key {
	case recipes.Docker:
		m.Go(u, PageDocker)
	case recipes.Kubernetes:
		m.Go(u, PageKubernetes)
	default:
		if r, ok := m.RecipeSandbox(u.Peek(m.Rows), key); ok {
			m.ShowSandbox(u, r.Spec.ID, connectTab)
		}
	}
}

// RecipeSandbox returns the sandbox made from a preset.
func (m *Model) RecipeSandbox(rows []Row, key string) (Row, bool) {
	for _, r := range rows {
		if r.Spec.Recipe == key {
			return r, true
		}
	}
	return Row{}, false
}

// ClearLogs empties the logs of a sandbox.
func (m *Model) ClearLogs(u ggui.UI, id string) {
	m.sup.Logs(id).Clear()
	m.logSeq = -2
	m.refreshLogs(u)
}

// LoadSandboxDmesg fetches buffered guest kernel logs (rungvx dmesg) for id.
func (m *Model) LoadSandboxDmesg(u ggui.UI, id string) {
	if id == "" {
		return
	}
	m.dmesgGen++
	gen := m.dmesgGen
	u.Set(m.DmesgLoading, true)
	var out string
	m.async(func(ctx context.Context) error {
		dCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var err error
		out, err = m.sup.Dmesg(dCtx, id, rungv.DmesgOptions{Tail: 500})
		return err
	}, func(u ggui.UI, err error) {
		if m.dmesgGen != gen {
			return
		}
		u.Set(m.DmesgLoading, false)
		if u.Peek(m.Selected) != id {
			return
		}
		if err != nil {
			m.Toasts.Push(u, ui.Toast(tr("Could not read kernel logs"), err.Error()).Error())
			return
		}
		now := time.Now()
		var lines []sandbox.LogLine
		for i, line := range strings.Split(strings.TrimRight(out, "\r\n"), "\n") {
			if line == "" {
				continue
			}
			lines = append(lines, sandbox.LogLine{
				Seq:    int64(i + 1),
				Time:   now,
				Stream: sandbox.Stdout,
				Text:   line,
			})
		}
		u.Set(m.DmesgLines, lines)
	})
}

// SetSandboxLogLevel updates the running sandbox's Sentry log verbosity
// (rungvx debug --log-level warning|info|debug).
func (m *Model) SetSandboxLogLevel(_ ggui.UI, id, level string) {
	spec, _ := m.spec(id)
	m.async(func(ctx context.Context) error {
		dCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return m.sup.SetLogLevel(dCtx, id, level)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.Toasts.Push(u, ui.Toast(tr("Could not change log level"), err.Error()).Error())
			return
		}
		m.Toasts.Push(u, ui.Toast(tr("Log level updated"), tr("%s now logs at %s level.", spec.Name, level)).Success())
	})
}

// ---- Snapshots ----------------------------------------------------------

// Checkpoint snapshots a running sandbox.
func (m *Model) Checkpoint(u ggui.UI, id string, leaveRunning bool) {
	spec, _ := m.spec(id)
	toast := m.Toasts.Push(u, ui.Toast(tr("Writing snapshot"), tr("Saving memory, tasks and volumes of %s…", spec.Name)).Loading())
	var dir string
	m.async(func(ctx context.Context) error {
		var err error
		if dir, err = m.sup.Checkpoint(ctx, id, leaveRunning); err == nil {
			noteImageDigest(ctx, m.Client(), dir)
		}
		return err
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.Toasts.Update(u, toast, ui.Toast(tr("Snapshot failed"), err.Error()).Error())
			return
		}
		if !leaveRunning {
			m.setResume(u, id, false) // the user stopped it with the snapshot
		}
		what := tr("The sandbox stopped after the snapshot.")
		if leaveRunning {
			what = tr("The sandbox keeps running.")
		}
		m.Toasts.Update(u, toast, ui.Toast(tr("Snapshot saved"), what+tr(" Restore it from the Snapshots page.")).Success())
		_ = dir
		m.LoadSnapshots(u)
		m.refreshStates(u)
	})
}

// LoadSnapshots lists the bundles of every sandbox.
func (m *Model) LoadSnapshots(u ggui.UI) {
	specs := u.Peek(m.Specs)
	var snaps []sandbox.Snapshot
	m.async(func(context.Context) error {
		for _, s := range specs {
			snaps = append(snaps, m.sup.Snapshots(s.ID)...)
		}
		slices.SortFunc(snaps, sandbox.CompareSnapshots)
		return nil
	}, func(u ggui.UI, _ error) {
		u.Set(m.Snapshots, snaps)
		u.Set(m.SnapshotsLoaded, true)
	})
}

// Restore resumes a snapshot, and asks first when another version of
// rungvx took it: it restores only if that one's saved state is the same.
func (m *Model) Restore(u ggui.UI, snap sandbox.Snapshot) {
	spec, ok := m.spec(snap.SandboxID)
	if !ok {
		m.toastError(u, tr("Cannot restore"), errors.New(tr("the sandbox of this snapshot was deleted")))
		return
	}
	if m.sup.State(spec.ID).Status.Active() {
		m.toastError(u, tr("Cannot restore"), errors.New(tr("stop %s first", spec.Name)))
		return
	}
	if now, other := m.otherRungvx(snap.Rungvx); other {
		m.Offer(u, tr("Restore with another rungvx?"),
			tr("This snapshot was taken with rungvx %s, and this computer has %s now. One version restores the snapshots of another only when what it saves did not change between them, so this may fail. The snapshot is kept if it does.", shortVersion(snap.Rungvx), shortVersion(now)),
			tr("Restore"), func(u ggui.UI) { m.restore(u, spec, snap) })
		return
	}
	m.restore(u, spec, snap)
}

func (m *Model) restore(u ggui.UI, spec sandbox.Spec, snap sandbox.Snapshot) {
	m.forgetRestart(spec.ID)
	if err := m.sup.Restore(spec, snap.Dir); err != nil {
		m.toastError(u, tr("Could not restore %s", spec.Name), err)
		return
	}
	m.setResume(u, spec.ID, true)
	m.ShowSandbox(u, spec.ID, 0)
	m.refreshStates(u)
}

// DeleteSnapshot removes a bundle after confirmation.
func (m *Model) DeleteSnapshot(u ggui.UI, snap sandbox.Snapshot) {
	m.Confirm(u, tr("Delete snapshot?"), tr("The bundle %s (%s) is removed from disk.", snap.Name, formatBytes(snap.Size)), tr("Delete snapshot"), func(ggui.UI) {
		m.async(func(context.Context) error { return removeAll(snap.Dir) }, func(u ggui.UI, err error) {
			if err != nil {
				m.toastError(u, tr("Could not delete the snapshot"), err)
			}
			m.LoadSnapshots(u)
		})
	})
}
