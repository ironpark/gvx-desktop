// Package sandbox describes the sandboxes the desktop app keeps and runs
// them as supervised rungv processes.
package sandbox

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// MountType names the kind of a mount.
type MountType string

const (
	MountVolume MountType = "volume" // a named ext4lite volume, or an .ext4 file at a path
	MountBind   MountType = "bind"   // a host directory or file
	MountTmpfs  MountType = "tmpfs"  // memory-backed
	// MountOverlay is a read-only base, a host directory or a named volume,
	// under a layer that takes the writes: the guest changes what it sees
	// and the base stays as it was. A host directory as the base needs
	// rungvx v0.32+.
	MountOverlay MountType = "overlay"
)

// PermsHost is the Mount.Perms of a bind mount that keeps modes and groups
// in the host's own files (rungvx v0.32+, macOS and Linux). The default
// keeps them beside the files, in .gvx_meta.
const PermsHost = "host"

// CPUProfiles are the values of Spec.CPUProfile, rungvx's --cpu-profile:
// the host's own features, the baseline every CPU of the architecture
// has, and the generations between.
var CPUProfiles = []string{CPUProfileHost, "portable", "x86-64-v2", "x86-64-v3", "armv8.0", "armv8.1", "armv8.2"}

// The values of Spec.Restart: what the app does with a sandbox whose guest
// ended by itself. A sandbox the user stopped stays stopped under each.
const (
	RestartNo        = "no"         // nothing; an empty Spec.Restart is this
	RestartOnFailure = "on-failure" // starts it again after it ended with an error
	RestartAlways    = "always"     // starts it again however it ended
)

// RestartPolicies are the values of Spec.Restart, in the order to offer them.
var RestartPolicies = []string{RestartNo, RestartOnFailure, RestartAlways}

// CPUProfileHost is the CPU profile that hides nothing: rungvx's default,
// as an empty Spec.CPUProfile is.
const CPUProfileHost = "host"

// SymlinkMode values for hostfs directory bind mounts (rungvx v0.26+).
const (
	SymlinksVirtual   = "virtual"   // store guest symlinks only in .gvx_meta (default)
	SymlinksContained = "contained" // materialize safe relative symlinks on macOS/Linux hosts
)

// UserHost is the Spec.User that runs the guest as the user of this
// computer that runs the sandbox, with its groups: rungvx's --user=host,
// on macOS and Linux (rungvx v0.35+). Only the word alone means it;
// "host:host" names a user of the image's.
const UserHost = "host"

// MinMemory is the least memory a sandbox can be limited to, in bytes:
// rungvx refuses a limit under it, and a limit of 0 is none.
const MinMemory = 6 << 20

// Mount is one mount of a sandbox.
type Mount struct {
	Type      MountType `json:"type"`
	Source    string    `json:"source,omitempty"` // volume name, image path, or host path
	Target    string    `json:"target"`
	ReadOnly  bool      `json:"readOnly,omitempty"`
	Size      string    `json:"size,omitempty"`      // tmpfs or ext4lite volume size cap, such as 64m or 2g
	Ephemeral bool      `json:"ephemeral,omitempty"` // volume mounts only: scratch ext4lite image discarded at exit (rungvx v0.22+)
	// NoAtime mounts an ext4lite volume with MS_NOATIME: reads leave its
	// access times, and its inodes, as they were (rungvx v0.38+).
	NoAtime  bool   `json:"noatime,omitempty"`
	Symlinks string `json:"symlinks,omitempty"` // bind mounts only: "", "virtual", or "contained" (rungvx v0.26+)
	// Perms is "", "virtual", or "host": of a bind mount (rungvx v0.32+),
	// or of an overlay whose base is a host folder, which then shows the
	// folder's own modes and owners (rungvx v0.35+).
	Perms string `json:"perms,omitempty"`
	// Scratch lets every user of the guest write over an overlay mount,
	// whatever the modes of its base say: what is written stays in the
	// layer above it, and a new file is its writer's. Reading, running
	// and changing a file's mode or owner keep their checks
	// (rungvx v0.35+).
	Scratch bool `json:"scratch,omitempty"`
	// Upper is the named volume that keeps what the guest writes over an
	// overlay mount's base. Empty keeps it in memory, gone when the
	// sandbox stops; Size then caps it.
	Upper string `json:"upper,omitempty"`
}

// HostBase reports whether an overlay mount's base is a host directory
// rather than a named volume: a path, as a bind mount's source is.
func (m Mount) HostBase() bool {
	return m.Type == MountOverlay && (strings.ContainsAny(m.Source, `/\`) || strings.HasPrefix(m.Source, "~"))
}

// Spec is everything a sandbox starts with. Because a gvx sandbox locks its
// host process down before the guest runs, every port and mount here is
// fixed for the life of a run.
type Spec struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image"`
	// Command replaces the image Cmd, as a shell-quoted line.
	Command    string `json:"command,omitempty"`
	Entrypoint string `json:"entrypoint,omitempty"`
	// SetEntrypoint makes Entrypoint apply even when empty, which clears it.
	SetEntrypoint bool `json:"setEntrypoint,omitempty"`

	Env      []string `json:"env,omitempty"`      // KEY=VALUE, or KEY to copy from the host
	EnvFiles []string `json:"envFiles,omitempty"` // host .env files (--env-file)
	Ports    []string `json:"ports,omitempty"`    // rungv -p specs
	// UnixForwards forward guest Unix sockets to host Unix sockets (--unix-forward):
	// GUEST_PATH=HOST_SOCKET[,uid=N,gid=N,mode=0600].
	UnixForwards []string `json:"unixForwards,omitempty"`

	Mounts            []Mount `json:"mounts,omitempty"`
	Workspace         string  `json:"workspace,omitempty"`
	WorkspaceRO       bool    `json:"workspaceRO,omitempty"`
	WorkspaceSymlinks string  `json:"workspaceSymlinks,omitempty"` // "", "virtual", or "contained" (rungvx v0.26+)
	// WorkspaceOverlay mounts the workspace as the read-only base of an
	// overlay whose writes stay in memory: the guest works in /workspace
	// as if it could write there, and the folder is left as it was
	// (rungvx v0.32+).
	WorkspaceOverlay bool `json:"workspaceOverlay,omitempty"`
	// WorkspaceScratch lets every user of the guest write to a workspace
	// that keeps its changes in memory, as Mount.Scratch does
	// (rungvx v0.35+).
	WorkspaceScratch bool `json:"workspaceScratch,omitempty"`
	// WorkspacePerms is "" or "host": the workspace with the modes and
	// owners its files have on this computer, as a bind mount's perms=host
	// (rungvx v0.32+) or, where its changes are kept in memory, an
	// overlay's (rungvx v0.35+). A guest that runs as this computer's
	// user (UserHost) writes to such a workspace as that user does here.
	WorkspacePerms string `json:"workspacePerms,omitempty"`
	RootfsVolume   string `json:"rootfsVolume,omitempty"`
	ReadOnlyRoot   bool   `json:"readOnlyRoot,omitempty"` // --read-only (incompatible with RootfsVolume)

	Memory         string `json:"memory,omitempty"`         // 512m, 2g
	CPUs           string `json:"cpus,omitempty"`           // 1.5
	PidsLimit      int64  `json:"pidsLimit,omitempty"`      // --pids-limit (0 = unlimited)
	GPU            string `json:"gpu,omitempty"`            // "", "venus", or "virgl" (rungvx v0.28+ -tags ext_gpu)
	GPUMemoryLimit string `json:"gpuMemoryLimit,omitempty"` // -gpu-memory-limit (e.g. 512m, 2g)

	Network    string `json:"network,omitempty"` // nat (default), none, wg
	WGConf     string `json:"wgConf,omitempty"`
	IsolateLAN bool   `json:"isolateLAN,omitempty"`
	// NetTXBPS and NetRXBPS cap NAT bandwidth in bits per second (0 = unlimited).
	NetTXBPS uint64 `json:"netTxBps,omitempty"`
	NetRXBPS uint64 `json:"netRxBps,omitempty"`
	// NATPolicyFile is a host .json/.yaml/.yml NAT firewall policy file (--nat-policy-file).
	NATPolicyFile string `json:"natPolicyFile,omitempty"`
	// DynamicPortAddrs are extra host IP literals allowed for runtime `rungv port add`
	// under host lockdown (--dynamic-ports-addr).
	DynamicPortAddrs []string `json:"dynamicPortAddrs,omitempty"`
	// AutoPublishAddr is the host IP literal for --auto-publish (--auto-publish-addr).
	AutoPublishAddr string `json:"autoPublishAddr,omitempty"`
	Backend         string `json:"backend,omitempty"` // auto (default), hvf, whpx, kvm, systrap

	Hostname string `json:"hostname,omitempty"`
	User     string `json:"user,omitempty"`
	Workdir  string `json:"workdir,omitempty"`
	// Umask is the guest's initial umask, in octal such as 0002, or "host"
	// for this computer's own (rungvx v0.32+). Empty leaves rungvx's.
	Umask string `json:"umask,omitempty"`
	// CPUProfile keeps the guest to a set of CPU features, one of
	// CPUProfiles, so that a snapshot of it restores on another computer
	// of the same architecture (rungvx v0.34+). Empty is the host's own.
	CPUProfile string `json:"cpuProfile,omitempty"`
	// Restart is one of RestartPolicies: whether the app starts the
	// sandbox again when its guest ends by itself. Empty is RestartNo.
	Restart string `json:"restart,omitempty"`

	// Unprivileged turns --privileged off. rungv keeps it on by default,
	// because its privileges stay inside the sandbox.
	Unprivileged bool   `json:"unprivileged,omitempty"`
	HostCACerts  bool   `json:"hostCACerts,omitempty"`
	Pull         string `json:"pull,omitempty"` // missing (default), always, never

	// Checkpoint pre-opens a checkpoint directory and a control socket so
	// the running sandbox can be snapshotted.
	Checkpoint bool `json:"checkpoint,omitempty"`
	AutoStart  bool `json:"autoStart,omitempty"`

	// Recipe names the preset the sandbox came from: docker, k3s, or "".
	Recipe string `json:"recipe,omitempty"`
	// ReadyPattern is a log substring that marks the guest as ready.
	ReadyPattern string `json:"readyPattern,omitempty"`

	ExtraArgs string    `json:"extraArgs,omitempty"` // more rungv run flags, shell-quoted
	CreatedAt time.Time `json:"createdAt"`

	// Interactive gives the run a standard input that Supervisor.Stdin
	// writes to (rungv -i), in place of the empty one that stays open.
	Interactive bool `json:"interactive,omitempty"`
	// TTY runs the guest on a pseudo-terminal (rungv -t) that the
	// supervisor holds the other side of.
	TTY bool `json:"tty,omitempty"`
	// ContainerID marks a sandbox the app's Docker engine runs for a
	// container: it is not one of the user's sandboxes.
	ContainerID string `json:"containerId,omitempty"`
	// Labels stores host metadata such as extension ownership (io.gvx.extension).
	Labels map[string]string `json:"labels,omitempty"`
}

// NewID returns a short random identifier.
func NewID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

var (
	nameRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	volumeRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	memoryRe = regexp.MustCompile(`^(?i)\d+(\.\d+)?[bkmgt]?$`)
)

// SuggestName derives a sandbox name from an image reference.
func SuggestName(image string) string {
	name := image
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.IndexAny(name, ":@"); i >= 0 {
		name = name[:i]
	}
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, name)
	name = strings.Trim(name, "-._")
	if name == "" {
		return "sandbox"
	}
	return name
}

// Validate reports the first problem that would stop the sandbox.
func (s Spec) Validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return errors.New("Give the sandbox a name.")
	}
	if !nameRe.MatchString(s.Name) {
		return errors.New("Use letters, digits, '-', '_' and '.' in the name.")
	}
	if strings.TrimSpace(s.Image) == "" {
		return errors.New("Choose an image to run.")
	}
	if strings.ContainsAny(s.Image, " \t") {
		return errors.New("An image reference has no spaces.")
	}
	if strings.HasPrefix(strings.TrimSpace(s.Image), "-") {
		return errors.New("An image reference cannot start with '-'.")
	}
	for _, r := range s.Image {
		if r < 0x20 || r == 0x7f {
			return errors.New("An image reference cannot contain control characters.")
		}
	}
	if _, err := rungv.SplitArgs(s.Command); err != nil {
		return fmt.Errorf("Command: %v.", err)
	}
	if _, err := rungv.SplitArgs(s.ExtraArgs); err != nil {
		return fmt.Errorf("Extra flags: %v.", err)
	}
	for _, p := range s.Ports {
		if err := ValidatePort(p); err != nil {
			return err
		}
	}
	ufGuests := map[string]bool{}
	for _, uf := range s.UnixForwards {
		if err := ValidateUnixForward(uf); err != nil {
			return err
		}
		gp, _, _ := strings.Cut(strings.TrimSpace(uf), "=")
		gp = path.Clean(strings.TrimSpace(gp))
		if ufGuests[gp] {
			return fmt.Errorf("Two Unix forwards share the guest path %s.", gp)
		}
		ufGuests[gp] = true
	}
	targets := map[string]bool{}
	if s.Workspace != "" {
		targets["/workspace"] = true
	}
	if err := validateSymlinkMode(s.WorkspaceSymlinks); err != nil {
		return fmt.Errorf("Workspace symlinks: %w", err)
	}
	if s.Workspace != "" && s.WorkspaceSymlinks == SymlinksContained {
		if strings.Contains(rungv.ExpandHome(s.Workspace), ",") {
			return errors.New("Workspace path cannot contain a comma when host symbolic links are enabled.")
		}
	}
	if s.Workspace != "" && s.WorkspaceOverlay {
		switch {
		case s.WorkspaceRO:
			return errors.New("A workspace that keeps its changes in memory cannot also be read-only.")
		case s.WorkspaceSymlinks == SymlinksContained:
			return errors.New("A workspace that keeps its changes in memory creates no host symbolic links.")
		case strings.Contains(rungv.ExpandHome(s.Workspace), ","):
			return errors.New("Workspace path cannot contain a comma when its changes are kept in memory.")
		}
	}
	switch {
	case s.WorkspacePerms != "" && s.WorkspacePerms != PermsHost:
		return fmt.Errorf("Workspace: unsupported perms mode %q (use %q).", s.WorkspacePerms, PermsHost)
	case s.WorkspacePerms != "" && s.Workspace == "":
		return errors.New("Only a workspace has permissions of this computer's to keep.")
	case s.WorkspacePerms != "" && runtime.GOOS == "windows":
		return errors.New("Workspace: perms=host applies on macOS and Linux only.")
	case s.WorkspacePerms != "" && s.WorkspaceSymlinks == SymlinksVirtual:
		return errors.New("Workspace: perms=host keeps symbolic links in the host folder too, and cannot be combined with symlinks=virtual.")
	case s.WorkspacePerms != "" && strings.Contains(rungv.ExpandHome(s.Workspace), ","):
		return errors.New("Workspace path cannot contain a comma when it keeps the host's permissions.")
	}
	if s.WorkspaceScratch && (s.Workspace == "" || !s.WorkspaceOverlay) {
		return errors.New("Only a workspace that keeps its changes in memory can let every user of the guest write to it.")
	}
	if s.UsesHostUser() && runtime.GOOS == "windows" {
		return errors.New("Running as this computer's user (--user=host) applies on macOS and Linux only.")
	}
	if u := strings.TrimSpace(s.Umask); u != "" && u != "host" && !umaskRe.MatchString(u) {
		return errors.New("Write the umask in octal, such as 0022 or 0002, or as host.")
	}
	if r := strings.TrimSpace(s.Restart); r != "" && !slices.Contains(RestartPolicies, r) {
		return fmt.Errorf("Restart policy %q: use one of %s.", r, strings.Join(RestartPolicies, ", "))
	}
	if c := strings.TrimSpace(s.CPUProfile); c != "" && !slices.Contains(CPUProfiles, c) {
		return fmt.Errorf("CPU profile %q: use one of %s.", c, strings.Join(CPUProfiles, ", "))
	}
	for _, m := range s.Mounts {
		if err := m.Validate(); err != nil {
			return err
		}
		target := path.Clean(strings.TrimSpace(m.Target))
		if targets[target] {
			return fmt.Errorf("Two mounts share the guest path %s.", target)
		}
		targets[target] = true
	}
	if s.ReadOnlyRoot && s.RootfsVolume != "" {
		return errors.New("A read-only root file system cannot be combined with a persistent root volume.")
	}
	if s.RootfsVolume != "" {
		for _, m := range s.Mounts {
			if m.Type == MountVolume && !m.Ephemeral && m.Source == s.RootfsVolume {
				return errors.New("The root file system volume cannot also be mounted as a data volume.")
			}
		}
	}
	// The volume that keeps an overlay's writes is that overlay's alone.
	used := map[string]int{}
	for _, v := range s.Volumes() {
		used[v]++
	}
	for _, m := range s.Mounts {
		if m.Type == MountOverlay && m.Upper != "" && used[m.Upper] > 1 {
			return fmt.Errorf("Overlay at %s: the volume %s keeps its writes, and cannot be mounted anywhere else in the sandbox.", m.Target, m.Upper)
		}
	}
	if s.Memory != "" && !memoryRe.MatchString(s.Memory) {
		return errors.New("Write the memory limit as a number with a unit, such as 512m or 2g.")
	}
	if n := memoryBytes(s.Memory); n > 0 && n < MinMemory {
		return errors.New("The memory limit cannot be under 6m; 0 is no limit.")
	}
	if s.CPUs != "" {
		if v, err := strconv.ParseFloat(s.CPUs, 64); err != nil || v <= 0 {
			return errors.New("Write the CPU limit as a positive number, such as 1.5.")
		}
	}
	if s.PidsLimit < 0 {
		return errors.New("Write the PIDs limit as a positive integer, or leave it empty for unlimited.")
	}
	switch strings.ToLower(strings.TrimSpace(s.GPU)) {
	case "", "off", "venus", "virgl":
	default:
		return fmt.Errorf("Unsupported GPU mode %q (use off, venus, or virgl).", s.GPU)
	}
	if s.UsesGPU() && s.Checkpoint {
		return errors.New("GPU acceleration cannot be combined with snapshots (checkpoint and restore).")
	}
	if strings.TrimSpace(s.GPUMemoryLimit) != "" {
		if !s.UsesGPU() {
			return errors.New("GPU memory limit requires GPU acceleration (venus or virgl) to be enabled.")
		}
		if !memoryRe.MatchString(strings.TrimSpace(s.GPUMemoryLimit)) {
			return errors.New("Write the GPU memory limit as a number with a unit, such as 512m or 2g.")
		}
	}
	for _, e := range s.Env {
		if k, _, _ := strings.Cut(e, "="); strings.TrimSpace(k) == "" || strings.ContainsAny(k, " \t") {
			return fmt.Errorf("Environment entry %q needs a KEY.", e)
		}
	}
	if s.Network == "wg" && s.WGConf == "" {
		return errors.New("The WireGuard network needs a configuration file.")
	}
	isNAT := s.Network == "" || s.Network == "nat"
	if !isNAT {
		for _, p := range s.Ports {
			// A host socket, and a port that leads to a socket of the
			// guest's, go through no network of the guest's.
			if _, _, toSocket := cutUnixGuest(strings.TrimSpace(p)); !toSocket && !strings.HasPrefix(strings.TrimSpace(p), "unix:") {
				return errors.New("Published ports need the NAT network.")
			}
		}
	}
	if !isNAT && (s.NetTXBPS > 0 || s.NetRXBPS > 0) {
		return errors.New("Network bandwidth limits need the NAT network.")
	}
	if f := strings.TrimSpace(s.NATPolicyFile); f != "" {
		if !isNAT {
			return errors.New("NAT firewall policy needs the NAT network.")
		}
		switch strings.ToLower(filepath.Ext(f)) {
		case ".json", ".yaml", ".yml":
		default:
			return fmt.Errorf("NAT policy file %q must end in .json, .yaml, or .yml.", f)
		}
	}
	if len(s.DynamicPortAddrs) > 0 {
		if !isNAT {
			return errors.New("Dynamic port bind addresses need the NAT network.")
		}
		for _, raw := range s.DynamicPortAddrs {
			if _, err := parseBareIPAddr(raw); err != nil {
				return fmt.Errorf("Dynamic port bind address %q: must be a valid IP literal.", raw)
			}
		}
	}
	if a := strings.TrimSpace(s.AutoPublishAddr); a != "" {
		if !isNAT {
			return errors.New("Auto-publish address needs the NAT network.")
		}
		if !HasAutoPublish(s) {
			return errors.New("Auto-publish address requires auto-publish to be enabled.")
		}
		if _, err := parseBareIPAddr(a); err != nil {
			return fmt.Errorf("Auto-publish address %q: must be a valid IP literal.", a)
		}
	}
	return nil
}

func parseBareIPAddr(raw string) (netip.Addr, error) {
	s := strings.TrimSpace(raw)
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, err
	}
	if addr.Zone() != "" {
		return netip.Addr{}, errors.New("IP address must not include a zone")
	}
	return addr, nil
}

const maxUnixSocketPathLen = 107

// ValidateUnixForward checks a --unix-forward specification of the form
// GUEST_PATH=HOST_SOCKET[,uid=N][,gid=N][,mode=0600].
func ValidateUnixForward(spec string) error {
	raw := strings.TrimSpace(spec)
	guestPath, rhs, ok := strings.Cut(raw, "=")
	if !ok {
		return fmt.Errorf("Unix forward %q: write GUEST_PATH=HOST_SOCKET[,uid=N,gid=N,mode=0600].", spec)
	}
	guestPath = strings.TrimSpace(guestPath)
	if !strings.HasPrefix(guestPath, "/") || guestPath == "/" {
		return fmt.Errorf("Unix forward guest path %q must be an absolute path other than /.", guestPath)
	}
	if strings.ContainsRune(guestPath, 0) {
		return fmt.Errorf("Unix forward guest path %q must not contain NUL bytes.", guestPath)
	}
	if strings.ContainsRune(guestPath, ',') {
		return fmt.Errorf("Unix forward guest path %q must not contain ','.", guestPath)
	}
	for seg := range strings.SplitSeq(guestPath, "/") {
		if seg == ".." {
			return fmt.Errorf("Unix forward guest path %q must not contain '..'.", guestPath)
		}
	}
	if len(guestPath) > maxUnixSocketPathLen {
		return fmt.Errorf("Unix forward guest path %q exceeds the %d-byte socket path limit.", guestPath, maxUnixSocketPathLen)
	}
	parts := strings.Split(rhs, ",")
	hostSock := strings.TrimSpace(parts[0])
	if hostSock == "" {
		return fmt.Errorf("Unix forward %q: host socket path must not be empty.", spec)
	}
	if strings.ContainsRune(hostSock, 0) {
		return fmt.Errorf("Unix forward %q: host socket path must not contain NUL bytes.", spec)
	}
	for _, opt := range parts[1:] {
		opt = strings.TrimSpace(opt)
		if opt == "" {
			continue
		}
		k, v, hasEq := strings.Cut(opt, "=")
		if !hasEq {
			return fmt.Errorf("Unix forward %q: option %q must be key=value.", spec, opt)
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch k {
		case "uid":
			if _, err := strconv.ParseUint(v, 10, 32); err != nil {
				return fmt.Errorf("Unix forward %q: invalid uid %q.", spec, v)
			}
		case "gid":
			if _, err := strconv.ParseUint(v, 10, 32); err != nil {
				return fmt.Errorf("Unix forward %q: invalid gid %q.", spec, v)
			}
		case "mode":
			n, err := strconv.ParseUint(v, 8, 32)
			if err != nil || n == 0 || n > 0o777 {
				return fmt.Errorf("Unix forward %q: mode %q must be octal 0001..0777.", spec, v)
			}
		default:
			return fmt.Errorf("Unix forward %q: unknown option %q (want uid, gid, or mode).", spec, k)
		}
	}
	return nil
}

func validateSymlinkMode(mode string) error {
	switch mode {
	case "", SymlinksVirtual, SymlinksContained:
		return nil
	default:
		return fmt.Errorf("unsupported symlink mode %q (use %q or %q).", mode, SymlinksVirtual, SymlinksContained)
	}
}

// UsesBindSymlinks reports whether the spec configures hostfs symlink mode
// options that require rungvx v0.26+ (--mount ...,symlinks=...).
func (s Spec) UsesBindSymlinks() bool {
	if s.Workspace != "" && s.WorkspaceSymlinks == SymlinksContained {
		return true
	}
	for _, m := range s.Mounts {
		if m.Type == MountBind && m.Symlinks != "" {
			return true
		}
	}
	return false
}

// UsesHostPerms reports whether a bind mount keeps its modes in the host's
// own files (perms=host, rungvx v0.32+).
func (s Spec) UsesHostPerms() bool {
	return s.workspaceBindPerms() || slices.ContainsFunc(s.Mounts, func(m Mount) bool { return m.Type == MountBind && m.Perms == PermsHost })
}

// workspaceBindPerms reports whether the workspace is a bind mount that
// names a perms mode: one that is written to in place.
func (s Spec) workspaceBindPerms() bool {
	return s.Workspace != "" && s.WorkspacePerms != "" && !s.WorkspaceOverlay
}

// UsesPerms reports whether a bind mount names a perms mode at all, the
// default one included: a rungvx before v0.32 refuses the option itself.
func (s Spec) UsesPerms() bool {
	return s.workspaceBindPerms() || slices.ContainsFunc(s.Mounts, func(m Mount) bool { return m.Type == MountBind && m.Perms != "" })
}

// UsesOverlayOptions reports whether an overlay takes what rungvx v0.35
// brought to them: scratch, or the modes and owners of a host folder
// (--mount type=overlay,...,scratch and ...,perms=host).
func (s Spec) UsesOverlayOptions() bool {
	return s.Workspace != "" && s.WorkspaceOverlay && (s.WorkspaceScratch || s.WorkspacePerms != "") ||
		slices.ContainsFunc(s.Mounts, func(m Mount) bool { return m.Type == MountOverlay && (m.Scratch || m.Perms != "") })
}

// UsesHostUser reports whether the guest runs as the user of this
// computer that runs the sandbox (--user=host, rungvx v0.35+).
func (s Spec) UsesHostUser() bool { return strings.TrimSpace(s.User) == UserHost }

// memoryBytes is a memory size as rungvx reads it, in bytes: 0 of one it
// would not read, which Validate's pattern has refused by then.
func memoryBytes(size string) float64 {
	raw := strings.ToLower(strings.TrimSpace(size))
	mult := 1.0
	if n := len(raw); n > 0 {
		if i := strings.IndexByte("bkmgt", raw[n-1]); i >= 0 {
			raw, mult = raw[:n-1], float64(int64(1)<<(10*i))
		}
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n * mult
}

// UsesHostOverlay reports whether an overlay has a host directory as its
// base, the workspace's or a mount's (rungvx v0.32+).
func (s Spec) UsesHostOverlay() bool {
	return s.Workspace != "" && s.WorkspaceOverlay || slices.ContainsFunc(s.Mounts, Mount.HostBase)
}

// RestartsAfter reports whether the sandbox's policy starts it again after
// a run that ended in status: one that failed under on-failure, and one
// that failed or ended with code 0 under always. A run the user stopped
// ends Stopped, which no policy starts again.
func (s Spec) RestartsAfter(status Status) bool {
	switch strings.TrimSpace(s.Restart) {
	case RestartOnFailure:
		return status == Failed
	case RestartAlways:
		return status == Failed || status == Exited
	}
	return false
}

// UsesCPUProfile reports whether the guest is kept to a CPU profile other
// than the host's own (rungvx v0.34+).
func (s Spec) UsesCPUProfile() bool {
	c := strings.TrimSpace(s.CPUProfile)
	return c != "" && c != CPUProfileHost
}

// UsesUnixGuestPorts reports whether a published port leads to a Unix
// socket of the guest's (rungvx v0.30+).
func (s Spec) UsesUnixGuestPorts() bool {
	return slices.ContainsFunc(s.Ports, func(p string) bool { _, _, ok := cutUnixGuest(strings.TrimSpace(p)); return ok })
}

// UsesVolumeOptions reports whether the spec configures ext4lite volume
// mount options (size= or ephemeral) that require rungvx v0.22+.
func (s Spec) UsesVolumeOptions() bool {
	for _, m := range s.Mounts {
		if m.Type == MountVolume && (m.Ephemeral || m.Size != "") {
			return true
		}
	}
	return false
}

// UsesNoAtime reports whether a volume mount of the spec takes noatime.
func (s Spec) UsesNoAtime() bool {
	for _, m := range s.Mounts {
		if m.Type == MountVolume && m.NoAtime {
			return true
		}
	}
	return false
}

// UsesGPU reports whether the spec enables virtio-gpu acceleration (-gpu).
func (s Spec) UsesGPU() bool {
	mode := strings.ToLower(strings.TrimSpace(s.GPU))
	return mode != "" && mode != "off"
}

// Validate reports what is wrong with the mount by itself, in words for
// the user: Spec.Validate adds what is wrong among a sandbox's mounts.
func (m Mount) Validate() error {
	rawTarget := strings.TrimSpace(m.Target)
	if !strings.HasPrefix(rawTarget, "/") {
		return fmt.Errorf("Mount target %q must be an absolute guest path other than /.", m.Target)
	}
	cleanTarget := path.Clean(rawTarget)
	if cleanTarget == "/" {
		return fmt.Errorf("Mount target %q must be an absolute guest path other than /.", m.Target)
	}
	for _, p := range []string{"/proc", "/sys", "/dev"} {
		if (cleanTarget == p || strings.HasPrefix(cleanTarget, p+"/")) && cleanTarget != "/dev/shm" && !strings.HasPrefix(cleanTarget, "/dev/shm/") {
			return fmt.Errorf("Mount target %s is reserved by the guest kernel.", m.Target)
		}
	}
	if err := validateSymlinkMode(m.Symlinks); err != nil {
		return fmt.Errorf("Mount at %s: %w", m.Target, err)
	}
	if m.Symlinks != "" && m.Type != MountBind {
		return fmt.Errorf("Mount at %s: symlink mode applies to bind mounts only.", m.Target)
	}
	if m.Ephemeral && m.Type != MountVolume {
		return fmt.Errorf("Mount at %s: ephemeral applies to volume mounts only.", m.Target)
	}
	if m.NoAtime && m.Type != MountVolume {
		return fmt.Errorf("Mount at %s: noatime applies to volume mounts only.", m.Target)
	}
	switch m.Perms {
	case "", SymlinksVirtual, PermsHost:
	default:
		return fmt.Errorf("Mount at %s: unsupported perms mode %q (use %q or %q).", m.Target, m.Perms, SymlinksVirtual, PermsHost)
	}
	if m.Perms != "" && m.Type != MountBind && !m.HostBase() {
		return fmt.Errorf("Mount at %s: perms applies to bind mounts and to overlays over a host folder only.", m.Target)
	}
	if m.Scratch && m.Type != MountOverlay {
		return fmt.Errorf("Mount at %s: scratch applies to overlay mounts only.", m.Target)
	}
	if m.Perms == PermsHost && runtime.GOOS == "windows" {
		return fmt.Errorf("Mount at %s: perms=host applies on macOS and Linux only.", m.Target)
	}
	if m.Perms == PermsHost && m.Symlinks == SymlinksVirtual {
		return fmt.Errorf("Mount at %s: perms=host keeps symbolic links in the host folder too, and cannot be combined with symlinks=virtual.", m.Target)
	}
	if m.Upper != "" && m.Type != MountOverlay {
		return fmt.Errorf("Mount at %s: upper applies to overlay mounts only.", m.Target)
	}
	switch m.Type {
	case MountVolume:
		if m.Size != "" && !memoryRe.MatchString(m.Size) {
			return fmt.Errorf("Volume at %s: write size as a number with a unit, such as 512m or 2g.", m.Target)
		}
		if m.Ephemeral && m.ReadOnly {
			return fmt.Errorf("Volume at %s: ephemeral volumes cannot be read-only.", m.Target)
		}
		if !m.Ephemeral {
			if m.Source == "" {
				return fmt.Errorf("The volume at %s needs a name.", m.Target)
			}
			if !strings.ContainsAny(m.Source, `/\`) && !volumeRe.MatchString(m.Source) {
				return fmt.Errorf("Volume name %q: use letters, digits, '-', '_' and '.'.", m.Source)
			}
		} else if m.Source != "" && !strings.ContainsAny(m.Source, `/\`) && !volumeRe.MatchString(m.Source) {
			return fmt.Errorf("Volume name %q: use letters, digits, '-', '_' and '.'.", m.Source)
		}
	case MountBind:
		if m.Source == "" {
			return fmt.Errorf("The bind mount at %s needs a host path.", m.Target)
		}
		if (m.Symlinks != "" || m.Perms != "") && (strings.Contains(rungv.ExpandHome(m.Source), ",") || strings.Contains(m.Target, ",")) {
			return fmt.Errorf("Bind mount at %s: paths cannot contain a comma when symlinks or perms mode is set.", m.Target)
		}
	case MountOverlay:
		if m.Source == "" {
			return fmt.Errorf("The overlay at %s needs a base: a host folder or a volume name.", m.Target)
		}
		if !m.HostBase() && !volumeRe.MatchString(m.Source) {
			return fmt.Errorf("Volume name %q: use letters, digits, '-', '_' and '.'.", m.Source)
		}
		if m.Upper != "" && !volumeRe.MatchString(m.Upper) {
			return fmt.Errorf("Volume name %q: use letters, digits, '-', '_' and '.'.", m.Upper)
		}
		if m.Upper != "" && m.Upper == m.Source {
			return fmt.Errorf("Overlay at %s: the volume that keeps the writes cannot be the base.", m.Target)
		}
		if m.Size != "" && m.Upper != "" {
			return fmt.Errorf("Overlay at %s: a size caps writes kept in memory, not those kept in a volume.", m.Target)
		}
		if m.Size != "" && !memoryRe.MatchString(m.Size) {
			return fmt.Errorf("Overlay at %s: write size as a number with a unit, such as 512m or 2g.", m.Target)
		}
		if m.ReadOnly {
			return fmt.Errorf("Overlay at %s: an overlay is there to be written to; mount the base read-only as a bind mount or a volume.", m.Target)
		}
		if strings.Contains(rungv.ExpandHome(m.Source), ",") || strings.Contains(m.Target, ",") {
			return fmt.Errorf("Overlay at %s: paths cannot contain a comma.", m.Target)
		}
	case MountTmpfs:
		if m.Size != "" && !memoryRe.MatchString(m.Size) {
			return fmt.Errorf("Tmpfs at %s: write size as a number with a unit, such as 512m or 2g.", m.Target)
		}
	default:
		return fmt.Errorf("Unknown mount type %q.", m.Type)
	}
	return nil
}

// portIP is the address a published port may name: IPv6 in brackets, or
// IPv4.
const portIP = `\[[0-9a-fA-F:.]+\]|\d{1,3}(?:\.\d{1,3}){3}`

var portRe = regexp.MustCompile(`^(?:(` + portIP + `):)?(?:(\d+(?:-\d+)?):)?(\d+(?:-\d+)?)(?:/(tcp|udp))?$`)

// hostPortRe is the host side of a port that leads to a guest socket: one
// port, on every address or on one.
var hostPortRe = regexp.MustCompile(`^(?:(?:` + portIP + `):)?(\d+)$`)

var umaskRe = regexp.MustCompile(`^0?[0-7]{1,3}$`)

// cutUnixGuest splits a -p specification that leads to a Unix socket of
// the guest's, HOST:unix:GUEST_SOCK (rungvx v0.30+), into its host side, a
// port with or without an address or unix:HOST_SOCK, and the socket.
func cutUnixGuest(p string) (host, guest string, ok bool) {
	i := strings.LastIndex(p, ":unix:")
	if i <= 0 {
		return "", "", false
	}
	return p[:i], p[i+len(":unix:"):], true
}

// ValidatePort checks a -p specification.
func ValidatePort(p string) error {
	p = strings.TrimSpace(p)
	if host, guest, ok := cutUnixGuest(p); ok {
		// To a Unix socket of the guest's, from a host socket or a host port.
		if !strings.HasPrefix(guest, "/") || path.Clean(guest) == "/" {
			return fmt.Errorf("Port %q: the guest socket must be an absolute path.", p)
		}
		if strings.Contains(p, ",") {
			return fmt.Errorf("Port %q: a socket path cannot contain a comma.", p)
		}
		if sock, isSock := strings.CutPrefix(host, "unix:"); isSock {
			if sock == "" {
				return fmt.Errorf("Port %q: write unix:HOST_SOCKET:unix:/guest.sock.", p)
			}
			return nil
		}
		m := hostPortRe.FindStringSubmatch(host)
		if m == nil {
			return fmt.Errorf("Port %q: write [IP:]HOST_PORT:unix:/guest.sock or unix:HOST_SOCKET:unix:/guest.sock.", p)
		}
		if _, err := rangeLen(m[1]); err != nil {
			return fmt.Errorf("Port %q: %v", p, err)
		}
		return nil
	}
	if after, ok := strings.CutPrefix(p, "unix:"); ok {
		rest := after
		i := strings.LastIndexByte(rest, ':')
		if i <= 0 {
			return fmt.Errorf("Port %q: write unix:PATH:GUEST_PORT.", p)
		}
		if _, err := strconv.Atoi(rest[i+1:]); err != nil {
			return fmt.Errorf("Port %q: the guest port must be a number.", p)
		}
		if strings.Contains(rest, ",") {
			return fmt.Errorf("Port %q: a socket path cannot contain a comma.", p)
		}
		return nil
	}
	m := portRe.FindStringSubmatch(p)
	if m == nil {
		return fmt.Errorf("Port %q: write [IP:][HOST:]GUEST[/udp], such as 8080:80.", p)
	}
	host, guest := m[2], m[3]
	gl, err := rangeLen(guest)
	if err != nil {
		return fmt.Errorf("Port %q: %v", p, err)
	}
	if host != "" {
		hl, err := rangeLen(host)
		if err != nil {
			return fmt.Errorf("Port %q: %v", p, err)
		}
		if hl != gl {
			return fmt.Errorf("Port %q: the host and guest ranges must have the same length.", p)
		}
	}
	return nil
}

func rangeLen(s string) (int, error) {
	lo, hi, isRange := strings.Cut(s, "-")
	a, err := strconv.Atoi(lo)
	if err != nil || a > 65535 {
		return 0, errors.New("ports run from 0 to 65535.")
	}
	if !isRange {
		return 1, nil
	}
	b, err := strconv.Atoi(hi)
	if err != nil || b > 65535 || b < a {
		return 0, errors.New("a range runs from a low port to a higher one.")
	}
	if b-a+1 > 1024 {
		return 0, errors.New("one range holds at most 1024 ports.")
	}
	return b - a + 1, nil
}

// Paths are the host files a run of a sandbox uses besides its spec.
type Paths struct {
	// ControlSocket is set when the spec has Checkpoint (as with rungv
	// v0.19) and, with a rungv whose Features have Control, for every run:
	// passed as -control-socket. See docs/design/gvx-v020.md §4.1.
	ControlSocket string
	// TokenFile is set with ControlSocket where the socket needs a token
	// (a Unix socket on Windows): --control-token-file on run and restore,
	// --token-file on every client command (rungv.Target). Owner: W1.
	TokenFile string
	// Control reports that the run's socket speaks gvx-ctrl/2: the rungv
	// that starts it has Features.Control. Owner: W1.
	Control       bool
	CheckpointDir string // set when the spec has Checkpoint
	// DynamicPorts passes --dynamic-ports on run and restore so `rungv port add`
	// works under host lockdown.
	DynamicPorts bool
	// AllowBindAttach passes --allow-bind-attach on run and restore so POSIX
	// SCM_RIGHTS `rungv mount add --type bind` works under host lockdown.
	AllowBindAttach bool
	// AllowVolumeAttach passes --allow-volume-attach on run and restore so POSIX
	// SCM_RIGHTS `rungv mount add --type volume` works under host lockdown.
	AllowVolumeAttach bool
	// RestoreLiveMounts reports that rungv restore accepts --attach-bind and
	// --serve, so RestoreArgs inspects <dir>/manifest.json to reattach
	// checkpointed dynamic bind and rpcfs mounts.
	RestoreLiveMounts bool
	// RestoreUser reports that rungv restore takes --user. A restore keeps
	// the user its first process ran as, and gives what is started in the
	// sandbox afterwards (rungv exec, a terminal) the user it is told
	// here: without it, root.
	RestoreUser bool
	// NetSpec reports that rungv takes structured -net options and quoted
	// spec values (rungv v0.39+): the network goes in one -net, in place
	// of the standalone flags it deprecates, and a mount's paths are
	// quoted where a comma or a quote would split them.
	NetSpec bool
}

// RunArgs is the argument vector of rungv run for the spec, without the
// rungv executable itself.
func (s Spec) RunArgs(p Paths) []string {
	args := []string{"run"}
	args = append(args, s.flags(p, false, nil)...)
	args = append(args, s.Image)
	cmd, _ := rungv.SplitArgs(s.Command)
	return append(args, cmd...)
}

const maxRestoreManifestBytes = 1 << 20

type restoreManifest struct {
	Mounts []restoreManifestMount `json:"mounts,omitempty"`
}

type restoreManifestMount struct {
	Type       string `json:"type"`
	GuestPath  string `json:"guest_path"`
	ReadOnly   bool   `json:"read_only"`
	Kind       string `json:"kind,omitempty"`
	Dynamic    bool   `json:"dynamic,omitempty"`
	Label      string `json:"label,omitempty"`
	SingleFile bool   `json:"single_file,omitempty"`
}

// BundleAttaches lists the host paths a restore of the bundle at dir
// attaches on the manifest's word, whatever the sandbox's mounts say: the
// folders that were attached to it or served to it while it ran.
func BundleAttaches(dir string) []string {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil || len(data) > maxRestoreManifestBytes {
		return nil
	}
	return manifestAttaches(data)
}

// manifestAttaches is BundleAttaches of a manifest's bytes.
func manifestAttaches(data []byte) []string {
	var m restoreManifest
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	var out []string
	for _, mm := range m.Mounts {
		label := strings.TrimSpace(mm.Label)
		switch strings.ToLower(strings.TrimSpace(mm.Type)) {
		case "bind":
			if mm.Dynamic && label != "" {
				out = append(out, label)
			}
		case "rpcfs":
			if label != "" {
				out = append(out, label)
			}
		}
	}
	return out
}

// restoreLiveMountFlags reads <dir>/manifest.json and returns guest paths that
// must be omitted from -v/-workspace along with the --attach-bind and --serve
// values required to reattach checkpointed dynamic bind and rpcfs mounts.
func (s Spec) restoreLiveMountFlags(dir string) (skipTargets map[string]bool, attachBinds, serveMounts []string) {
	f, err := os.Open(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, nil, nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRestoreManifestBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxRestoreManifestBytes {
		return nil, nil, nil
	}
	var m restoreManifest
	if err := json.Unmarshal(data, &m); err != nil || len(m.Mounts) == 0 {
		return nil, nil, nil
	}

	specBinds := make(map[string]string, len(s.Mounts)+1)
	if ws := strings.TrimSpace(s.Workspace); ws != "" && !s.WorkspaceOverlay {
		specBinds["/workspace"] = rungv.ExpandHome(ws)
	}
	for _, sm := range s.Mounts {
		if sm.Type != MountBind {
			continue
		}
		gp := path.Clean(strings.TrimSpace(sm.Target))
		if src := strings.TrimSpace(sm.Source); gp != "" && src != "" {
			specBinds[gp] = rungv.ExpandHome(src)
		}
	}

	resolveHost := func(mm restoreManifestMount, guestPath string) string {
		if label := strings.TrimSpace(mm.Label); label != "" {
			return rungv.ExpandHome(label)
		}
		return specBinds[guestPath]
	}

	seen := make(map[string]bool, len(m.Mounts))
	for _, mm := range m.Mounts {
		rawGuest := strings.TrimSpace(mm.GuestPath)
		if !strings.HasPrefix(rawGuest, "/") {
			continue
		}
		guestPath := path.Clean(rawGuest)
		if guestPath == "/" || seen[guestPath] {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(mm.Type)) {
		case "bind":
			if !mm.Dynamic {
				continue
			}
			hostPath := resolveHost(mm, guestPath)
			if hostPath == "" {
				continue
			}
			seen[guestPath] = true
			if skipTargets == nil {
				skipTargets = map[string]bool{}
			}
			skipTargets[guestPath] = true
			attachBinds = append(attachBinds, volumeSpec(hostPath, guestPath, mm.ReadOnly))
		case "rpcfs":
			seen[guestPath] = true
			if skipTargets == nil {
				skipTargets = map[string]bool{}
			}
			skipTargets[guestPath] = true
			if hostPath := resolveHost(mm, guestPath); hostPath != "" {
				serveMounts = append(serveMounts, volumeSpec(hostPath, guestPath, mm.ReadOnly))
			}
		}
	}
	return skipTargets, attachBinds, serveMounts
}

// RestoreArgs resumes the checkpoint bundle in dir with the same mounts,
// ports and network the bundle was written with.
func (s Spec) RestoreArgs(dir string, p Paths) []string {
	args := []string{"restore", "-checkpoint-dir", dir}
	// A restore takes a new listener and directory for the next snapshot.
	if p.ControlSocket != "" {
		args = append(args, "-control-socket", p.ControlSocket)
	}
	if p.TokenFile != "" {
		args = append(args, "--control-token-file", p.TokenFile)
	}
	var skipMounts map[string]bool
	var attachBinds, serveMounts []string
	if p.RestoreLiveMounts && dir != "" {
		skipMounts, attachBinds, serveMounts = s.restoreLiveMountFlags(dir)
	}
	args = append(args, s.flags(Paths{
		DynamicPorts:      p.DynamicPorts,
		AllowBindAttach:   p.AllowBindAttach,
		AllowVolumeAttach: p.AllowVolumeAttach,
		RestoreUser:       p.RestoreUser,
		NetSpec:           p.NetSpec,
	}, true, skipMounts)...)
	for _, ab := range attachBinds {
		args = append(args, "--attach-bind", ab)
	}
	for _, sm := range serveMounts {
		args = append(args, "--serve", sm)
	}
	return args
}

func (s Spec) flags(p Paths, restore bool, skipMounts map[string]bool) []string {
	var a []string
	add := func(v ...string) { a = append(a, v...) }
	// The name is the guest's container ID, which a restore needs to match
	// the bundle's host mounts.
	if s.Name != "" {
		add("--name", s.Name)
	}
	if s.User != "" && (!restore || p.RestoreUser) {
		add("--user", s.User)
	}
	if !restore {
		if s.Hostname != "" {
			add("--hostname", s.Hostname)
		}
		if s.SetEntrypoint || s.Entrypoint != "" {
			add("--entrypoint", s.Entrypoint)
		}
		for _, e := range s.Env {
			add("-e", e)
		}
		for _, ef := range s.EnvFiles {
			if f := strings.TrimSpace(ef); f != "" {
				add("--env-file", rungv.ExpandHome(f))
			}
		}
		if s.Memory != "" {
			add("--memory", s.Memory)
		}
		if s.CPUs != "" {
			add("--cpus", s.CPUs)
		}
		if s.PidsLimit > 0 {
			add("--pids-limit", strconv.FormatInt(s.PidsLimit, 10))
		}
		if s.UsesGPU() {
			add("-gpu", strings.ToLower(strings.TrimSpace(s.GPU)))
			if lim := strings.TrimSpace(s.GPUMemoryLimit); lim != "" {
				add("-gpu-memory-limit", lim)
			}
		}
		if s.ReadOnlyRoot {
			add("--read-only")
		}
		if s.Backend != "" && s.Backend != "auto" {
			add("--backend", s.Backend)
		}
		if s.Unprivileged {
			add("--privileged=false")
		}
		if s.HostCACerts {
			add("--host-ca-certs")
		}
		if s.Pull != "" && s.Pull != "missing" {
			add("--pull", s.Pull)
		}
		if s.UsesCPUProfile() {
			add("--cpu-profile", strings.TrimSpace(s.CPUProfile))
		}
		if s.Interactive {
			add("-i")
		}
		if s.TTY {
			add("-t")
		}
	}
	if s.Workdir != "" {
		add("--workdir", s.Workdir)
	}
	if u := strings.TrimSpace(s.Umask); u != "" {
		add("--umask", u)
	}
	isNAT := s.Network == "" || s.Network == "nat"
	if p.NetSpec {
		if n := s.netSpec(); n != "" {
			add("-net", n)
		}
	} else {
		switch s.Network {
		case "", "nat":
		default:
			add("-net", s.Network)
		}
		if s.Network == "wg" && s.WGConf != "" {
			add("-wg-conf", rungv.ExpandHome(s.WGConf))
		}
		if s.IsolateLAN {
			add("-isolate-lan")
		}
		if isNAT {
			if s.NetTXBPS > 0 {
				add("--net-tx-bps", strconv.FormatUint(s.NetTXBPS, 10))
			}
			if s.NetRXBPS > 0 {
				add("--net-rx-bps", strconv.FormatUint(s.NetRXBPS, 10))
			}
			if f := strings.TrimSpace(s.NATPolicyFile); f != "" {
				add("--nat-policy-file", rungv.ExpandHome(f))
			}
		}
	}
	if isNAT {
		if !restore {
			if a := strings.TrimSpace(s.AutoPublishAddr); a != "" && HasAutoPublish(s) {
				add("--auto-publish-addr", a)
			}
		}
		if p.DynamicPorts {
			add("--dynamic-ports")
		}
		for _, addr := range s.DynamicPortAddrs {
			if a := strings.TrimSpace(addr); a != "" {
				add("--dynamic-ports-addr", a)
			}
		}
	}
	for _, port := range s.Ports {
		add("-p", strings.TrimSpace(port))
	}
	for _, uf := range s.UnixForwards {
		if u := strings.TrimSpace(uf); u != "" {
			add("--unix-forward", u)
		}
	}
	if s.Workspace != "" && !skipMounts["/workspace"] {
		if s.WorkspaceOverlay {
			add(Mount{Type: MountOverlay, Source: s.Workspace, Target: "/workspace", Scratch: s.WorkspaceScratch, Perms: s.WorkspacePerms}.overlayArgs(true, p.NetSpec)...)
		} else if s.WorkspaceSymlinks == SymlinksContained || s.WorkspacePerms != "" {
			add(bindMountArgs(rungv.ExpandHome(s.Workspace), "/workspace", s.WorkspaceRO, s.WorkspaceSymlinks, s.WorkspacePerms, p.NetSpec)...)
		} else {
			add("-workspace", rungv.ExpandHome(s.Workspace))
			if s.WorkspaceRO {
				add("-ro")
			}
		}
	}
	if s.RootfsVolume != "" {
		add("-rootfs-volume", rungv.ExpandHome(s.RootfsVolume))
	}
	for _, m := range s.Mounts {
		if len(skipMounts) > 0 && skipMounts[path.Clean(strings.TrimSpace(m.Target))] {
			continue
		}
		add(m.args(p.NetSpec)...)
	}
	if p.AllowBindAttach {
		add("--allow-bind-attach")
	}
	if p.AllowVolumeAttach {
		add("--allow-volume-attach")
	}
	if !restore && p.ControlSocket != "" {
		add("-control-socket", p.ControlSocket)
	}
	if !restore && p.TokenFile != "" {
		add("--control-token-file", p.TokenFile)
	}
	if !restore && p.CheckpointDir != "" {
		add("-checkpoint-dir", p.CheckpointDir)
	}
	if !restore {
		extra, _ := rungv.SplitArgs(s.ExtraArgs)
		a = append(a, extra...)
	}
	return a
}

// args are the rungv flags of the mount. quote says that rungv reads
// --mount values with quotes (rungv v0.39+), so a path that holds a comma
// or starts with a quote goes in quotes.
func (m Mount) args(quote bool) []string {
	kv := func(v string) string { return kvValue(v, quote) }
	switch m.Type {
	case MountTmpfs:
		v := m.Target
		var opts []string
		if m.Size != "" {
			opts = append(opts, "size="+m.Size)
		}
		if m.ReadOnly {
			opts = append(opts, "ro")
		}
		if len(opts) > 0 {
			v += ":" + strings.Join(opts, ",")
		}
		return []string{"--tmpfs", v}
	case MountVolume:
		if strings.ContainsAny(m.Source, `/\`) || m.Size != "" || m.Ephemeral || m.NoAtime {
			// An .ext4 image at a host path, or volume options (size=, ephemeral),
			// go through --mount type=volume,...
			v := "type=volume"
			if m.Source != "" {
				src := m.Source
				if strings.ContainsAny(src, `/\`) {
					src = rungv.ExpandHome(src)
				}
				v += ",src=" + kv(src)
			}
			v += ",dst=" + kv(m.Target)
			if m.Size != "" {
				v += ",size=" + m.Size
			}
			if m.Ephemeral {
				v += ",ephemeral"
			}
			if m.NoAtime {
				v += ",noatime"
			}
			if m.ReadOnly {
				v += ",readonly"
			}
			return []string{"--mount", v}
		}
		return []string{"-v", volumeSpec(m.Source, m.Target, m.ReadOnly)}
	case MountOverlay:
		return m.overlayArgs(m.HostBase(), quote)
	default:
		src := rungv.ExpandHome(m.Source)
		if m.Symlinks != "" || m.Perms != "" {
			return bindMountArgs(src, m.Target, m.ReadOnly, m.Symlinks, m.Perms, quote)
		}
		return []string{"-v", volumeSpec(src, m.Target, m.ReadOnly)}
	}
}

// overlayArgs is the --mount of an overlay: its base read-only, a host
// directory when hostBase says so and a named volume otherwise, under the
// volume Upper, or under memory that Size caps.
func (m Mount) overlayArgs(hostBase, quote bool) []string {
	src := m.Source
	if hostBase {
		src = rungv.ExpandHome(src)
	}
	v := "type=overlay,src=" + kvValue(src, quote) + ",dst=" + kvValue(m.Target, quote)
	if hostBase {
		v += ",driver=hostfs"
	}
	if m.Upper != "" {
		v += ",upper=" + kvValue(m.Upper, quote)
	} else if m.Size != "" {
		v += ",tmpfs-size=" + m.Size
	}
	if m.Perms != "" && hostBase {
		v += ",perms=" + m.Perms
	}
	if m.Scratch {
		v += ",scratch"
	}
	return []string{"--mount", v}
}

func bindMountArgs(src, dst string, ro bool, symlinks, perms string, quote bool) []string {
	v := "type=bind,src=" + kvValue(src, quote) + ",dst=" + kvValue(dst, quote)
	if ro {
		v += ",readonly"
	}
	if symlinks != "" {
		v += ",symlinks=" + symlinks
	}
	if perms != "" {
		v += ",perms=" + perms
	}
	return []string{"--mount", v}
}

// netSpec is the spec's network as one structured -net value (rungv
// v0.39+): "" of the default NAT network with no options. LAN isolation
// is of the NAT network only, which is all rungv ever applied it to.
func (s Spec) netSpec() string {
	switch s.Network {
	case "", "nat":
		parts := []string{"nat"}
		if s.IsolateLAN {
			parts = append(parts, "isolate-lan")
		}
		if f := strings.TrimSpace(s.NATPolicyFile); f != "" {
			parts = append(parts, "policy="+kvValue(rungv.ExpandHome(f), true))
		}
		if s.NetTXBPS > 0 {
			parts = append(parts, "tx-bps="+strconv.FormatUint(s.NetTXBPS, 10))
		}
		if s.NetRXBPS > 0 {
			parts = append(parts, "rx-bps="+strconv.FormatUint(s.NetRXBPS, 10))
		}
		if len(parts) == 1 {
			return ""
		}
		return strings.Join(parts, ",")
	case "wg":
		if s.WGConf != "" {
			return "wg,conf=" + kvValue(rungv.ExpandHome(s.WGConf), true)
		}
	}
	return s.Network
}

// kvValue writes v as a value of a comma-separated key=value spec. With
// quote, a value that a comma would split, or whose leading quote or
// outer spaces rungv would read as syntax, goes in double quotes, a
// quote in it doubled; rungv takes backslashes as they are, so Windows
// paths need none. Without quote it is v, as rungv before v0.39 reads it.
func kvValue(v string, quote bool) string {
	if !quote || v == "" {
		return v
	}
	if !strings.ContainsAny(v, ",=") && v[0] != '"' && v[0] != '\'' &&
		strings.TrimSpace(v) == v {
		return v
	}
	return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
}

// KVValue is v as a value of a comma-separated key=value spec of rungv
// v0.39 or later, quoted as kvValue quotes it.
func KVValue(v string) string { return kvValue(v, true) }

func volumeSpec(src, dst string, ro bool) string {
	v := src + ":" + dst
	if ro {
		v += ":ro"
	}
	return v
}

// CommandLine is the run command as one line a person could paste into a
// shell.
func (s Spec) CommandLine(p Paths) string {
	return "rungvx " + rungv.FormatArgs(s.RunArgs(p))
}

// Prepare creates the host directories a run needs before rungv starts:
// the parent of each published Unix socket. rungv creates missing bind
// directories and volume images itself.
func (s Spec) Prepare() error {
	for _, sock := range s.UnixSockets() {
		if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
			return err
		}
	}
	// rungvx keeps the host's permissions for a folder, not for one file
	// mounted by itself: said here, in the words of the mount.
	for _, m := range s.Mounts {
		if m.Type != MountBind || m.Perms != PermsHost {
			continue
		}
		if info, err := os.Stat(rungv.ExpandHome(m.Source)); err == nil && !info.IsDir() {
			return fmt.Errorf("Mount at %s: perms=host applies to a folder, and %s is a file.", m.Target, m.Source)
		}
	}
	return nil
}

// Volumes lists the named volumes the spec mounts, its root volume
// included.
func (s Spec) Volumes() []string {
	var out []string
	if s.RootfsVolume != "" && !strings.ContainsAny(s.RootfsVolume, `/\`) {
		out = append(out, s.RootfsVolume)
	}
	for _, m := range s.Mounts {
		if m.Type == MountVolume && !m.Ephemeral && m.Source != "" && !strings.ContainsAny(m.Source, `/\`) {
			out = append(out, m.Source)
		}
		if m.Type == MountOverlay {
			// The volume under an overlay, and the one that keeps its writes.
			if m.Source != "" && !m.HostBase() {
				out = append(out, m.Source)
			}
			if m.Upper != "" {
				out = append(out, m.Upper)
			}
		}
	}
	return out
}

// VolumeUses is how the spec uses each named volume it mounts: true of one
// it writes, false of one it only reads, under an overlay or mounted
// read-only. rungvx lets sandboxes share a volume that none of them
// writes, and gives a volume that one writes to that one alone.
func (s Spec) VolumeUses() map[string]bool {
	uses := map[string]bool{}
	use := func(name string, writes bool) { uses[name] = uses[name] || writes }
	if s.RootfsVolume != "" && !strings.ContainsAny(s.RootfsVolume, `/\`) {
		use(s.RootfsVolume, true)
	}
	for _, m := range s.Mounts {
		if m.Type == MountVolume && !m.Ephemeral && m.Source != "" && !strings.ContainsAny(m.Source, `/\`) {
			use(m.Source, !m.ReadOnly)
		}
		if m.Type == MountOverlay {
			if m.Source != "" && !m.HostBase() {
				use(m.Source, false)
			}
			if m.Upper != "" {
				use(m.Upper, true)
			}
		}
	}
	return uses
}

// UnixSockets lists the expanded host socket paths the spec publishes.
func (s Spec) UnixSockets() []string {
	var out []string
	for _, port := range s.Ports {
		if sock := hostSocket(port); sock != "" {
			out = append(out, rungv.ExpandHome(sock))
		}
	}
	return out
}

// hostSocket is the host Unix socket a published port listens on, or ""
// for one that listens on an address: unix:HOST_SOCK:GUEST_PORT, and
// unix:HOST_SOCK:unix:GUEST_SOCK.
func hostSocket(port string) string {
	port = strings.TrimSpace(port)
	host, _, ok := cutUnixGuest(port)
	if !ok {
		host = port[:max(strings.LastIndexByte(port, ':'), 0)]
	}
	sock, _ := strings.CutPrefix(host, "unix:")
	if sock == host {
		return "" // an address, not a socket
	}
	return sock
}

// Clone returns a deep copy of the spec.
func (s Spec) Clone() Spec {
	c := s
	c.Env = append([]string(nil), s.Env...)
	c.EnvFiles = append([]string(nil), s.EnvFiles...)
	c.Ports = append([]string(nil), s.Ports...)
	c.UnixForwards = append([]string(nil), s.UnixForwards...)
	c.DynamicPortAddrs = append([]string(nil), s.DynamicPortAddrs...)
	c.Mounts = append([]Mount(nil), s.Mounts...)
	c.Labels = maps.Clone(s.Labels)
	return c
}

// Equal compares two specs field by field; a nil and an empty list are
// the same.
func (s Spec) Equal(o Spec) bool {
	a, errA := json.Marshal(s)
	b, errB := json.Marshal(o)
	return errA == nil && errB == nil && bytes.Equal(a, b)
}

// autoPublish is the rungv flag that publishes on 127.0.0.1, under the same
// number, every TCP port the guest comes to listen on or forward, and
// takes it back when the guest stops: what a sandbox whose ports are not
// known when it starts needs, such as a Docker Engine.
const autoPublish = "-auto-publish"

// isAutoPublish reports whether arg is the flag, however it is written, and
// what it is set to.
func isAutoPublish(arg string) (on, ok bool) {
	name, value, valued := strings.Cut(strings.TrimPrefix(arg, "-"), "=")
	if name != autoPublish && name != autoPublish[1:] || !strings.HasPrefix(arg, "-") {
		return false, false
	}
	return !valued || value != "false" && value != "0", true
}

// AutoPublishSet reports whether the spec's extra flags say anything about
// auto-publishing, on or off.
func AutoPublishSet(s Spec) bool {
	extra, _ := rungv.SplitArgs(s.ExtraArgs)
	for _, a := range extra {
		if _, ok := isAutoPublish(a); ok {
			return true
		}
	}
	return false
}

// HasAutoPublish reports whether the spec runs with -auto-publish.
func HasAutoPublish(s Spec) bool {
	extra, _ := rungv.SplitArgs(s.ExtraArgs)
	on := false
	for _, a := range extra {
		if v, ok := isAutoPublish(a); ok {
			on = v
		}
	}
	return on
}

// WithAutoPublish returns the spec with -auto-publish among its extra
// flags, or without it.
func WithAutoPublish(s Spec, on bool) Spec {
	extra, err := rungv.SplitArgs(s.ExtraArgs)
	if err != nil {
		return s
	}
	out := make([]string, 0, len(extra)+1)
	for _, a := range extra {
		if _, ok := isAutoPublish(a); !ok {
			out = append(out, a)
		}
	}
	if on {
		out = append(out, autoPublish)
	}
	s = s.Clone()
	s.ExtraArgs = rungv.FormatArgs(out)
	return s
}
