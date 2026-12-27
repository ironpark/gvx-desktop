package sandbox

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// Status is where a sandbox is in its life.
type Status int

const (
	Stopped  Status = iota // never run, or stopped by the user
	Starting               // the process runs; the guest is not ready yet
	Running                // the guest is ready
	Stopping               // asked to stop
	Exited                 // the guest ended by itself with code 0
	Failed                 // the guest or rungv ended with an error
)

func (s Status) String() string {
	switch s {
	case Starting:
		return "Starting"
	case Running:
		return "Running"
	case Stopping:
		return "Stopping"
	case Exited:
		return "Exited"
	case Failed:
		return "Failed"
	}
	return "Stopped"
}

// Active reports whether a process is alive in this status.
func (s Status) Active() bool { return s == Starting || s == Running || s == Stopping }

// PublishedPort is a host endpoint rungv bound for the sandbox.
type PublishedPort struct {
	Host  string // 127.0.0.1:8080, or a socket path
	Guest int
	// GuestSocket is the Unix socket of the guest's the endpoint leads to,
	// in place of the port Guest, when Proto is unix (rungvx v0.30+).
	GuestSocket string
	Proto       string // tcp, udp, unix
	// Source is what published it: static (-p at start), auto (rungv's
	// -auto-publish, as the guest listened on it), or dynamic (port add).
	Source string
}

// Target names what the endpoint leads to in the guest: its port with the
// protocol, as 80/tcp, or its Unix socket, as unix:/run/app.sock.
func (p PublishedPort) Target() string {
	if p.GuestSocket != "" {
		return "unix:" + p.GuestSocket
	}
	return strconv.Itoa(p.Guest) + "/" + cmp.Or(p.Proto, "tcp")
}

// URL is an address a browser can open, or "" for a socket or UDP port.
func (p PublishedPort) URL() string {
	if p.Proto != "tcp" || strings.HasPrefix(p.Host, "/") || strings.Contains(p.Host, `\`) {
		return ""
	}
	host := p.Host
	if after, ok := strings.CutPrefix(host, "0.0.0.0:"); ok {
		host = "127.0.0.1:" + after
	}
	return "http://" + host
}

// DockerHost is the DOCKER_HOST that reaches the Docker engine in the
// guest through this port, "" of a port that does not lead to a
// docker.sock of the guest's.
func (p PublishedPort) DockerHost() string {
	if path.Base(p.GuestSocket) != "docker.sock" {
		return ""
	}
	if filepath.IsAbs(p.Host) {
		return "unix://" + filepath.ToSlash(p.Host)
	}
	host := p.Host
	if after, ok := strings.CutPrefix(host, "0.0.0.0:"); ok {
		host = "127.0.0.1:" + after
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		return ""
	}
	return "tcp://" + host
}

// State is a snapshot of a sandbox's runtime state.
type State struct {
	Status    Status
	PID       int
	StartedAt time.Time
	ReadyAt   time.Time
	ExitedAt  time.Time
	ExitCode  int
	Error     string // the cause of a failure
	Advice    string // what to do about it
	Platform  string // the engine rungv picked: hvf, whpx, systrap
	Ports     []PublishedPort
	Restored  string // the checkpoint bundle this run resumed, if any
	LogSeq    int64
	// Signal is the signal that ended the process, 0 when it exited by
	// itself; ExitCode is then -1.
	Signal int
	// Control reports a run with a control socket (rungv v0.20): exec,
	// cp, pause, stats, top, update and a graceful stop work on it
	// (Supervisor.Control). Owner: W1.
	Control bool
	// Paused reports a run whose guest Supervisor.Pause froze; Status
	// stays Running. Owner: W1.
	Paused bool
	// DynamicPorts reports that the run started with --dynamic-ports (live port add/rm).
	DynamicPorts bool
	// BindAttach reports that the run started with --allow-bind-attach (live host bind mounts).
	BindAttach bool
	// VolumeAttach reports that the run started with --allow-volume-attach (live ext4lite volume mounts).
	VolumeAttach bool
	// CheckpointStream reports that this rungvx supports streamed gvx-ctrl/2
	// checkpoints (`rungvx checkpoint -o <dir> -z`) without pre-opening a
	// bundle directory at launch.
	CheckpointStream bool
	// LiveMounts reports that the run supports live host bind mounts via
	// --allow-bind-attach (POSIX SCM_RIGHTS) or `rungv mount serve` (rpcfs,
	// including on Windows).
	LiveMounts bool
	// NetQoS reports that the run supports live NAT bandwidth limits (--net-tx-bps/--net-rx-bps).
	NetQoS bool
	// NATPolicy reports that the run supports live NAT firewall policy inspection and replacement.
	NATPolicy bool
	// Busy are the host ports -auto-publish could not take, because
	// something on this computer has them, until the guest lets the port
	// go or it is published after all.
	Busy []PublishedPort
}

// Equal makes State comparable for signals.
func (st State) Equal(o State) bool {
	if !slices.Equal(st.Ports, o.Ports) || !slices.Equal(st.Busy, o.Busy) {
		return false
	}
	return st.Status == o.Status && st.PID == o.PID && st.StartedAt.Equal(o.StartedAt) &&
		st.ReadyAt.Equal(o.ReadyAt) && st.ExitedAt.Equal(o.ExitedAt) && st.ExitCode == o.ExitCode &&
		st.Error == o.Error && st.Advice == o.Advice && st.Platform == o.Platform &&
		st.Restored == o.Restored && st.LogSeq == o.LogSeq && st.Signal == o.Signal &&
		st.Control == o.Control && st.Paused == o.Paused &&
		st.DynamicPorts == o.DynamicPorts && st.BindAttach == o.BindAttach &&
		st.VolumeAttach == o.VolumeAttach && st.CheckpointStream == o.CheckpointStream &&
		st.LiveMounts == o.LiveMounts && st.NetQoS == o.NetQoS && st.NATPolicy == o.NATPolicy
}

// Event is a change the supervisor reports.
type Event struct {
	ID    string
	Kind  EventKind
	State State
	Port  string // the host address rungv could not publish, for EventPortBusy
}

// EventKind classifies an Event.
type EventKind int

const (
	EventChanged  EventKind = iota // state or logs changed
	EventReady                     // the guest became ready
	EventExited                    // the process ended
	EventPortBusy                  // rungv could not publish a port: Port names it
)

// Supervisor runs sandboxes as rungv child processes. It is the daemon gvx
// does not have: it owns each process, keeps its output, and tells the UI
// what changed. Its methods are safe for concurrent use.
type Supervisor struct {
	// Client returns the rungv client to start processes with.
	Client func() *rungv.Client
	// DataDir holds control sockets and checkpoint bundles.
	DataDir string
	// Notify receives events from the supervisor's goroutines.
	Notify func(Event)
	// Prepare, when set, writes what a spec reads from this computer as it
	// starts, before rungv runs: the files a recipe gives its guest.
	Prepare func(Spec) error
	// Launch, when set, returns what rungv runs for a spec that starts: the
	// spec as it is, or with what the run needs besides (a network of the
	// app's), and a function, which may be nil, called once when the run
	// ends or fails to start. The sandbox keeps the spec it was given.
	Launch func(Spec) (run Spec, release func(), err error)
	// StopGrace, when set, says which sandboxes Stop ends as docker stop
	// ends a container (Shutdown with SIGTERM) and how long they get,
	// given the stop timeout: those whose daemon keeps state. The others,
	// and runs without a control socket, end with an interrupt.
	StopGrace func(spec Spec, timeout time.Duration) (grace time.Duration, ok bool)
	// Output, when set, receives what the guest of every run writes, as it
	// comes and without rungv's own lines, from the goroutines reading it.
	// It must not block. The log buffers get the same output either way.
	Output func(id string, o Output)
	// Line, when set, receives each line a run writes, rungv's own
	// included, after the log buffer has it, from the goroutines reading
	// it. It must not block.
	Line func(id string, stream Stream, line string)

	mu       sync.Mutex
	procs    map[string]*proc
	starting map[string]Spec
	// held counts, by volume, the holds of HoldVolumes not released yet.
	held map[string]int
	logs map[string]*LogBuffer
}

type proc struct {
	cmd           *exec.Cmd
	client        *rungv.Client
	state         State
	spec          Spec
	runName       string // the name rungvx runs it under, the spec's unless restored
	rungvx        string // the version of rungvx it started with, "" when not known
	restoredBy    string // the version that wrote the bundle it restored, "" when not known
	paths         Paths
	socketIsTCP   bool
	done          chan struct{}
	stopping      bool
	checkpointing bool
	interactive   bool
	// portSync is set while syncPorts runs for the proc, portAgain when
	// it is to read the ports once more as it ends.
	portSync, portAgain bool
	// release is Launch's, called as the run ends.
	release      func()
	eventsCancel context.CancelFunc
	serves       map[string]*serveProc
	servesClosed bool

	stdinMu     sync.Mutex
	stdinW      *os.File
	stdinClosed bool
	term        *term
	closed      bool
}

func (p *proc) closeStdio() {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.stdinW != nil && !p.stdinClosed {
		p.stdinClosed = true
		_ = p.stdinW.Close()
	}
	if p.term != nil {
		_ = p.term.close()
	}
}

func (s *Supervisor) notify(e Event) {
	if s.Notify != nil {
		s.Notify(e)
	}
}

// Logs returns the log buffer of a sandbox, creating it.
func (s *Supervisor) Logs(id string) *LogBuffer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logsLocked(id)
}

func (s *Supervisor) logsLocked(id string) *LogBuffer {
	if s.logs == nil {
		s.logs = map[string]*LogBuffer{}
	}
	b := s.logs[id]
	if b == nil {
		b = NewLogBuffer(5000)
		s.logs[id] = b
	}
	return b
}

// State returns the state of a sandbox.
func (s *Supervisor) State(id string) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.procs[id]; p != nil {
		st := p.state
		st.Ports = append([]PublishedPort(nil), st.Ports...)
		st.Busy = append([]PublishedPort(nil), st.Busy...)
		st.LogSeq = s.logsLocked(id).Seq()
		return st
	}
	return State{LogSeq: s.logsLocked(id).Seq()}
}

// ActiveSpec returns a copy of the spec the active process for id started with,
// and false when no process for id is active.
func (s *Supervisor) ActiveSpec(id string) (Spec, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.procs[id]; p != nil && p.state.Status.Active() {
		return p.spec.Clone(), true
	}
	return Spec{}, false
}

// Running lists the IDs of sandboxes with a live process.
func (s *Supervisor) Running() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, p := range s.procs {
		if p.state.Status.Active() {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// SnapshotRoot is the directory holding the checkpoint bundles of a sandbox.
func (s *Supervisor) SnapshotRoot(id string) string {
	return filepath.Join(s.DataDir, "snapshots", id)
}

// maxSocketPath keeps a socket path inside sockaddr_un on every host.
const maxSocketPath = 100

// sockName returns the file stem for a sandbox's control socket: the ID
// directly when short (such as user 8-hex IDs), or the first 16 hex digits of
// sha256(id) for longer IDs (such as 64-hex engine container IDs).
func sockName(id string) string {
	if len(id) > 0 && len(id) <= 16 && !strings.ContainsAny(id, `/\:`) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:8])
}

func joinForOS(goos string, elem ...string) string {
	if goos == "windows" {
		parts := make([]string, 0, len(elem))
		for _, e := range elem {
			if e == "" {
				continue
			}
			e = strings.TrimRight(e, `\/`)
			if len(parts) > 0 {
				e = strings.TrimLeft(e, `\/`)
			}
			if e != "" {
				parts = append(parts, e)
			}
		}
		return strings.Join(parts, `\`)
	}
	return filepath.Join(elem...)
}

type pathsEnv struct {
	goos           string
	dataDir        string
	euid           int
	tempDir        string
	mkdir          func(dir string) error
	ensurePrivate  func(dir string) error
	removeExisting func(sock, token string)
}

func computePaths(env pathsEnv, spec Spec, feat rungv.Features, snapshotDir string) (Paths, error) {
	if !feat.Control && !spec.Checkpoint {
		return Paths{}, nil
	}
	var ckptDir string
	if spec.Checkpoint {
		ckptDir = snapshotDir
		if env.mkdir != nil {
			if err := env.mkdir(ckptDir); err != nil {
				return Paths{}, err
			}
		}
	}
	if !feat.Control && env.goos == "windows" {
		// v0.19 checkpoint on Windows uses loopback TCP.
		return Paths{ControlSocket: "127.0.0.1:0", CheckpointDir: ckptDir}, nil
	}

	name := sockName(spec.ID)
	var sock string
	if env.dataDir != "" {
		runDir := joinForOS(env.goos, env.dataDir, "run")
		cand := joinForOS(env.goos, runDir, name+".sock")
		if len(cand) <= maxSocketPath {
			if env.mkdir != nil {
				if err := env.mkdir(runDir); err != nil {
					return Paths{}, err
				}
			}
			sock = cand
		}
	}
	if sock == "" {
		var short string
		if env.goos == "windows" {
			short = joinForOS(env.goos, env.tempDir, "gvxd")
			if env.mkdir != nil {
				if err := env.mkdir(short); err != nil {
					return Paths{}, err
				}
			}
		} else {
			short = fmt.Sprintf("/tmp/gvxd-%d", env.euid)
			if env.ensurePrivate != nil {
				if err := env.ensurePrivate(short); err != nil {
					return Paths{}, err
				}
			}
		}
		sock = joinForOS(env.goos, short, name+".sock")
	}

	var tokenFile string
	if feat.Control && env.goos == "windows" {
		tokenFile = sock + ".token"
	}
	if env.removeExisting != nil {
		env.removeExisting(sock, tokenFile)
	}
	return Paths{
		ControlSocket: sock,
		TokenFile:     tokenFile,
		Control:       feat.Control,
		CheckpointDir: ckptDir,
	}, nil
}

// pathsFor allocates the control socket, optional token file, and (for
// Checkpoint specs) a fresh bundle directory.
func (s *Supervisor) pathsFor(spec Spec, feat rungv.Features) (Paths, error) {
	snapDir := ""
	if spec.Checkpoint {
		snapDir = filepath.Join(s.SnapshotRoot(spec.ID), time.Now().Format("20060102-150405"))
	}
	return computePaths(pathsEnv{
		goos:    runtime.GOOS,
		dataDir: s.DataDir,
		euid:    currentEUID(),
		tempDir: os.TempDir(),
		mkdir: func(dir string) error {
			return os.MkdirAll(dir, 0o700)
		},
		ensurePrivate: ensurePrivateSocketDir,
		removeExisting: func(sock, token string) {
			removeSocketFile(sock)
			removeTokenFile(token)
		},
	}, spec, feat, snapDir)
}

// Start runs the spec. It fails when the sandbox already runs.
func (s *Supervisor) Start(spec Spec) error {
	return s.launch(spec, "")
}

// Restore resumes the checkpoint bundle in dir under the spec's sandbox.
func (s *Supervisor) Restore(spec Spec, dir string) error {
	return s.launch(spec, dir)
}

// CheckFeatures reports the first thing spec asks for that a rungvx with
// feat does not take, naming the release that does: what a start checks,
// and what the editor says before one.
func CheckFeatures(spec Spec, feat rungv.Features) error {
	if len(spec.UnixForwards) > 0 && !feat.UnixForward {
		return errors.New("Unix socket forwarding (--unix-forward) requires rungvx v0.21 or later.")
	}
	if (spec.NetTXBPS > 0 || spec.NetRXBPS > 0) && !feat.NetQoS {
		return errors.New("Network bandwidth limits (--net-tx-bps / --net-rx-bps) require rungvx v0.21 or later.")
	}
	if strings.TrimSpace(spec.NATPolicyFile) != "" && !feat.NATPolicy {
		return errors.New("NAT firewall policy (--nat-policy-file) requires rungvx v0.21 or later.")
	}
	if len(spec.DynamicPortAddrs) > 0 && !feat.DynamicPortAddrs {
		return errors.New("Dynamic port bind addresses (--dynamic-ports-addr) require rungvx v0.21 or later.")
	}
	if strings.TrimSpace(spec.AutoPublishAddr) != "" && !feat.AutoPublishAddr {
		return errors.New("Auto-publish bind address (--auto-publish-addr) requires rungvx v0.21 or later.")
	}
	if spec.UsesBindSymlinks() && !feat.BindSymlinks {
		return errors.New("Host symbolic links in bind mounts (symlinks=contained) require rungvx v0.26 or later.")
	}
	if spec.UsesUnixGuestPorts() && !feat.UnixGuestPorts {
		return errors.New("Published ports that lead to a Unix socket of the guest's (HOST:unix:/guest.sock) require rungvx v0.30 or later.")
	}
	if spec.UsesPerms() && !feat.HostPerms {
		return errors.New("Host permissions on bind mounts (perms=host) require rungvx v0.32 or later.")
	}
	if spec.UsesHostOverlay() && !feat.HostOverlay {
		return errors.New("Copy-on-write mounts over a host folder require rungvx v0.32 or later.")
	}
	if strings.TrimSpace(spec.Umask) != "" && !feat.Umask {
		return errors.New("A umask for the guest (--umask) requires rungvx v0.32 or later.")
	}
	if spec.UsesHostUser() && !feat.HostUser {
		return errors.New("Running as this computer's user (--user=host) requires rungvx v0.35 or later.")
	}
	if spec.UsesOverlayOptions() && !feat.OverlayOptions {
		return errors.New("Copy-on-write mounts that every user can write to, or that show a host folder's permissions, require rungvx v0.35 or later.")
	}
	if spec.UsesCPUProfile() && !feat.CPUProfile {
		return errors.New("CPU profiles (--cpu-profile) require rungvx v0.34 or later.")
	}
	if spec.UsesNoAtime() && !feat.NoAtime {
		return errors.New("Volumes without access times (noatime) require rungvx v0.38 or later.")
	}
	if spec.UsesVolumeOptions() && !feat.VolumeOptions {
		return errors.New("Volume size limits and ephemeral volumes require rungvx v0.22 or later.")
	}
	if spec.PidsLimit > 0 && !feat.PidsLimit {
		return errors.New("PIDs limits (--pids-limit) require rungvx v0.20 or later.")
	}
	if spec.UsesGPU() && !feat.GPU {
		return errors.New("GPU acceleration (-gpu) requires a rungvx build with GPU support (darwin/arm64-ext, v0.28+).")
	}
	return nil
}

func (s *Supervisor) launch(spec Spec, restoreDir string) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if restoreDir != "" && spec.UsesGPU() {
		return errors.New("sandboxes with GPU acceleration cannot be restored from snapshots")
	}
	client := s.Client()
	if client == nil || client.Path == "" {
		return rungv.ErrNotFound
	}
	s.mu.Lock()
	if p := s.procs[spec.ID]; p != nil && p.state.Status.Active() {
		s.mu.Unlock()
		return fmt.Errorf("%s is already running", spec.Name)
	}
	if _, busy := s.starting[spec.ID]; busy {
		s.mu.Unlock()
		return fmt.Errorf("%s is already starting", spec.Name)
	}
	if other := s.volumeHolderLocked(spec); other != "" {
		s.mu.Unlock()
		return fmt.Errorf("a volume of %s is in use by the running sandbox %s", spec.Name, other)
	}
	for v := range spec.VolumeUses() {
		if s.held[v] > 0 {
			s.mu.Unlock()
			return fmt.Errorf("the volume %s of %s is being written to a snapshot file: start it when that is done", v, spec.Name)
		}
	}
	if s.starting == nil {
		s.starting = map[string]Spec{}
	}
	s.starting[spec.ID] = spec.Clone()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.starting, spec.ID)
		s.mu.Unlock()
	}()

	if err := spec.Prepare(); err != nil {
		return err
	}
	if s.Prepare != nil {
		if err := s.Prepare(spec); err != nil {
			return err
		}
	}
	feat := client.Features(context.Background())
	if err := CheckFeatures(spec, feat); err != nil {
		return err
	}
	paths, err := s.pathsFor(spec, feat)
	if err != nil {
		return err
	}
	createdCheckpointDir := ""
	if restoreDir == "" && paths.CheckpointDir != "" {
		createdCheckpointDir = paths.CheckpointDir
	}
	isNAT := spec.Network == "" || spec.Network == "nat"
	paths.DynamicPorts = feat.DynamicPorts && spec.ContainerID == "" && isNAT
	paths.AllowBindAttach = feat.BindAttach && runtime.GOOS != "windows" && spec.ContainerID == ""
	paths.AllowVolumeAttach = feat.VolumeAttach && runtime.GOOS != "windows" && spec.ContainerID == ""
	paths.RestoreLiveMounts = feat.RestoreLiveMounts
	paths.RestoreUser = feat.RestoreUser
	paths.NetSpec = feat.NetSpec
	if HasAutoPublish(spec) && !feat.AutoPublish {
		// An older rungv would refuse the run: it starts without, and
		// reaches this computer through the ports it publishes.
		spec = WithAutoPublish(spec, false)
	}
	run := spec
	var release func()
	if s.Launch != nil {
		if run, release, err = s.Launch(spec); err != nil {
			if createdCheckpointDir != "" {
				_ = os.RemoveAll(createdCheckpointDir)
			}
			return err
		}
	}
	started := false
	var (
		stderr  *os.File
		stderrW *os.File
	)
	defer func() {
		if started {
			return
		}
		if stderr != nil {
			_ = stderr.Close()
		}
		if stderrW != nil {
			_ = stderrW.Close()
		}
		if createdCheckpointDir != "" {
			_ = os.RemoveAll(createdCheckpointDir)
		}
		if release != nil {
			release()
		}
	}()
	var args []string
	restoredBy := ""
	if restoreDir != "" {
		// The resumed sandbox keeps the bundle directory it was restored
		// from pre-opened, so its next snapshot rewrites that bundle.
		if paths.CheckpointDir != "" {
			_ = os.Remove(paths.CheckpointDir)
			paths.CheckpointDir = restoreDir
		}
		// rungvx keeps a bundle's host mounts by the name the sandbox ran
		// under, and restores it under no other: the sandbox may have been
		// renamed since, or come from another computer where a sandbox of
		// its name is already.
		if note, ok := ReadSnapshotNote(restoreDir); ok {
			run.Name, restoredBy = note.RunName(), note.Rungvx
		}
		args = run.RestoreArgs(restoreDir, paths)
	} else {
		args = run.RunArgs(paths)
	}

	// An update replaces the binary under a sandbox that runs: what its
	// snapshots are written by is the version it starts with.
	version := client.BinaryVersion(context.Background())
	cmd := client.Command(context.Background(), args...)
	// A pipe of its own rather than StderrPipe: on Windows a run with a
	// terminal is started without exec.Cmd.Start (startCmd).
	stderr, stderrW, err = os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stderr = stderrW
	var (
		stdout          io.Reader
		stdinW          *os.File
		ptyTerm         *term
		closeAfterStart func()
		closeOnFail     func()
	)
	if spec.TTY {
		var closeSlave func()
		ptyTerm, stdout, closeSlave, err = openPTY(cmd)
		if err != nil {
			return err
		}
		closeAfterStart = closeSlave
		closeOnFail = func() {
			closeSlave()
			_ = ptyTerm.close()
		}
	} else {
		stdout, err = cmd.StdoutPipe()
		if err != nil {
			return err
		}
		// The guest reads rungv's standard input; give it a pipe that
		// stays open so non-interactive shells and servers do not see EOF
		// and quit. Spec.Interactive exposes stdinW through Supervisor.Stdin.
		stdinR, w, err := os.Pipe()
		if err != nil {
			if c, ok := stdout.(io.Closer); ok {
				_ = c.Close()
			}
			return err
		}
		stdinW = w
		cmd.Stdin = stdinR
		closeAfterStart = func() { _ = stdinR.Close() }
		closeOnFail = func() {
			_ = stdinR.Close()
			_ = stdinW.Close()
		}
	}

	logs := s.Logs(spec.ID)
	what := "Starting"
	if restoreDir != "" {
		what = "Restoring " + filepath.Base(restoreDir)
	}
	logs.Add(System, fmt.Sprintf("── %s %s · %s", what, spec.Name, time.Now().Format("2006-01-02 15:04:05")))
	logs.Add(System, "$ rungvx "+rungv.FormatArgs(redactArgs(args)))

	if err := startCmd(context.Background(), cmd, ptyTerm); err != nil {
		closeOnFail()
		logs.Add(System, "failed to start: "+err.Error())
		return err
	}
	closeAfterStart()
	_ = stderrW.Close()
	stderrW = nil
	started = true

	var eventsCtx context.Context
	var eventsCancel context.CancelFunc
	if paths.Control && paths.ControlSocket != "" {
		eventsCtx, eventsCancel = context.WithCancel(context.Background())
	}

	bindAttach := paths.Control && paths.AllowBindAttach
	p := &proc{
		cmd:          cmd,
		client:       client,
		spec:         spec.Clone(),
		runName:      run.Name,
		rungvx:       version,
		restoredBy:   restoredBy,
		paths:        paths,
		socketIsTCP:  paths.ControlSocket == "127.0.0.1:0",
		done:         make(chan struct{}),
		interactive:  spec.Interactive,
		release:      release,
		eventsCancel: eventsCancel,
		stdinW:       stdinW,
		term:         ptyTerm,
		state: State{
			Status:           Starting,
			PID:              cmd.Process.Pid,
			StartedAt:        time.Now(),
			Restored:         restoreDir,
			Control:          paths.Control,
			DynamicPorts:     paths.Control && paths.DynamicPorts,
			BindAttach:       bindAttach,
			VolumeAttach:     paths.Control && paths.AllowVolumeAttach,
			CheckpointStream: paths.Control && feat.CheckpointStream,
			LiveMounts:       bindAttach || (paths.Control && feat.KeepBlobs),
			NetQoS:           paths.Control && feat.NetQoS && isNAT,
			NATPolicy:        paths.Control && feat.NATPolicy && isNAT,
		},
	}
	if spec.ReadyPattern == "" {
		p.state.Status = Running
		p.state.ReadyAt = p.state.StartedAt
	}
	s.mu.Lock()
	if s.procs == nil {
		s.procs = map[string]*proc{}
	}
	delete(s.starting, spec.ID)
	s.procs[spec.ID] = p
	s.mu.Unlock()
	s.notify(Event{ID: spec.ID, Kind: EventChanged, State: s.State(spec.ID)})
	if eventsCtx != nil {
		go s.watchEvents(eventsCtx, spec.ID, p)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go s.pump(spec.ID, p, stdout, Stdout, &wg)
	go s.pump(spec.ID, p, stderr, Stderr, &wg)
	go func() {
		wg.Wait()
		_ = stderr.Close()
		err := waitCmd(cmd, ptyTerm)
		p.closeStdio()
		s.exited(spec.ID, p, err)
	}()
	return nil
}

// volumeHolderLocked names a running sandbox that mounts a volume of spec.
func (s *Supervisor) volumeHolderLocked(spec Spec) string {
	want := spec.VolumeUses()
	if len(want) == 0 {
		return ""
	}
	// Two sandboxes that only read a volume share it: one of them writing
	// it is what the other cannot have.
	clash := func(other Spec) bool {
		for v, writes := range other.VolumeUses() {
			if mine, ok := want[v]; ok && (mine || writes) {
				return true
			}
		}
		return false
	}
	for id, p := range s.procs {
		if id != spec.ID && p.state.Status.Active() && clash(p.spec) {
			return p.spec.Name
		}
	}
	for id, st := range s.starting {
		if id != spec.ID && clash(st) {
			return st.Name
		}
	}
	return ""
}

// HoldVolumes keeps every sandbox that mounts one of the volumes names
// from starting until release is called, as while their images are copied.
// It fails, holding nothing, when a sandbox that runs or starts mounts one.
func (s *Supervisor) HoldVolumes(names []string) (release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uses := func(spec Spec) bool {
		u := spec.VolumeUses()
		return slices.ContainsFunc(names, func(v string) bool { _, ok := u[v]; return ok })
	}
	for _, p := range s.procs {
		if p.state.Status.Active() && uses(p.spec) {
			return nil, fmt.Errorf("the sandbox %s has a volume of it open", p.spec.Name)
		}
	}
	for _, st := range s.starting {
		if uses(st) {
			return nil, fmt.Errorf("the sandbox %s has a volume of it open", st.Name)
		}
	}
	if s.held == nil {
		s.held = map[string]int{}
	}
	for _, v := range names {
		s.held[v]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, v := range names {
				if s.held[v]--; s.held[v] <= 0 {
					delete(s.held, v)
				}
			}
		})
	}, nil
}

func (s *Supervisor) pump(id string, p *proc, r io.Reader, stream Stream, wg *sync.WaitGroup) {
	defer wg.Done()
	logs := s.Logs(id)
	var split lineSplitter
	var filter rungvFilter
	emitLine := func(line string) {
		logs.Add(stream, line)
		ev := Event{ID: id, Kind: EventChanged}
		s.mu.Lock()
		if stream == Stderr {
			if busy, ok := p.state.portLine(line); ok {
				if busy != "" {
					ev.Kind, ev.Port = EventPortBusy, busy
				}
				if p.state.Status != Starting { // the sync at ready covers those
					s.syncPortsLocked(id, p)
				}
			} else if rest, ok := rungv.CutProgram(line, ": "); ok && strings.HasPrefix(rest, "platform=") {
				p.state.Platform = strings.TrimSpace(strings.TrimPrefix(rest, "platform="))
			}
		}
		if p.state.Status == Starting && p.spec.ReadyPattern != "" && strings.Contains(line, p.spec.ReadyPattern) {
			p.state.Status = Running
			p.state.ReadyAt = time.Now()
			ev.Kind = EventReady
			s.syncPortsLocked(id, p)
		}
		s.mu.Unlock()
		ev.State = s.State(id)
		s.notify(ev)
		if s.Line != nil {
			s.Line(id, stream, line)
		}
	}
	emitOutput := func(data []byte) {
		if s.Output == nil || len(data) == 0 {
			return
		}
		cp := make([]byte, len(data))
		copy(cp, data)
		s.Output(id, Output{Stream: stream, Data: cp})
	}
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if s.Output != nil {
				if stream == Stderr {
					emitOutput(filter.write(chunk))
				} else {
					emitOutput(chunk)
				}
			}
			split.write(chunk, emitLine)
		}
		if err != nil {
			// On Linux, reading the PTY master returns EIO once the slave closes.
			if stream == Stdout && p.term != nil && isPTYEIO(err) {
				break
			}
			break
		}
	}
	if s.Output != nil && stream == Stderr {
		emitOutput(filter.flush())
	}
	split.flush(emitLine)
}

func (s *Supervisor) exited(id string, p *proc, err error) {
	if p.eventsCancel != nil {
		p.eventsCancel()
	}
	s.stopAllServes(p)
	logs := s.Logs(id)
	s.mu.Lock()
	code := 0
	if p.cmd.ProcessState != nil {
		code = p.cmd.ProcessState.ExitCode()
	}
	p.state.ExitCode = code
	p.state.Signal = waitSignal(p.cmd.ProcessState)
	p.state.ExitedAt = time.Now()
	p.state.PID = 0
	p.state.Paused = false
	switch {
	case p.stopping:
		p.state.Status = Stopped
	case err == nil && code == 0:
		p.state.Status = Exited
	default:
		p.state.Status = Failed
		tail := failureTail(logs.Tail(dumpLines, Stderr))
		msg := ""
		for _, t := range slices.Backward(tail) {
			if t := strings.TrimSpace(t); t != "" && !publishRe.MatchString(t) {
				msg = t
				break
			}
		}
		if msg == "" && err != nil {
			msg = err.Error()
		}
		p.state.Error = msg
		p.state.Advice = rungv.Diagnose(strings.Join(tail, "\n"), code)
		if p.restoredBy != "" && rungv.IsStateMismatch(strings.Join(tail, "\n")) {
			p.state.Advice += " That was rungvx " + p.restoredBy + "."
		}
	}
	if p.paths.ControlSocket != "" && !p.socketIsTCP {
		removeSocketFile(p.paths.ControlSocket)
	}
	if p.paths.TokenFile != "" {
		removeTokenFile(p.paths.TokenFile)
	}
	// rungv opens the bundle files before the lockdown; drop the bundle
	// directory of a run that never wrote a snapshot into it.
	if p.paths.CheckpointDir != "" && p.state.Restored == "" && !bundleComplete(p.paths.CheckpointDir) {
		_ = os.RemoveAll(p.paths.CheckpointDir)
	}
	st := p.state
	// Release outside s.mu to avoid lock-order inversion with external hooks,
	// while still closing p.done only after release completes so a Start
	// waiting on Stop sees the run released.
	release := p.release
	p.release = nil
	s.mu.Unlock()
	if release != nil {
		release()
	}
	close(p.done)

	switch st.Status {
	case Stopped:
		logs.Add(System, "── Stopped")
	case Exited:
		logs.Add(System, "── Exited with code 0")
	default:
		logs.Add(System, fmt.Sprintf("── Failed with code %d", st.ExitCode))
	}
	s.notify(Event{ID: id, Kind: EventExited, State: s.State(id)})
}

// Stop asks a sandbox to end with an interrupt, as Ctrl-C in a terminal
// does, and kills it when it has not ended after timeout. A sandbox
// StopGrace picks, with a control socket, ends as docker stop ends a
// container instead (Shutdown): its daemon gets SIGTERM and time to stop
// what it runs and save its state.
func (s *Supervisor) Stop(id string, timeout time.Duration) error {
	s.mu.Lock()
	p := s.procs[id]
	if p == nil || !p.state.Status.Active() {
		s.mu.Unlock()
		return nil
	}
	if s.StopGrace != nil && p.state.Control && p.paths.ControlSocket != "" {
		spec := p.spec.Clone()
		stopGrace := s.StopGrace
		s.mu.Unlock()
		if grace, ok := stopGrace(spec, timeout); ok {
			return s.Shutdown(id, "SIGTERM", grace)
		}
		s.mu.Lock()
		p = s.procs[id]
		if p == nil || !p.state.Status.Active() {
			s.mu.Unlock()
			return nil
		}
	}
	p.stopping = true
	p.state.Status = Stopping
	proc := p.cmd.Process
	done := p.done
	s.mu.Unlock()
	s.notify(Event{ID: id, Kind: EventChanged, State: s.State(id)})
	s.Logs(id).Add(System, "── Stopping…")

	if runtime.GOOS == "windows" {
		_ = proc.Kill()
	} else if err := proc.Signal(os.Interrupt); err != nil {
		_ = proc.Kill()
	}
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		_ = proc.Kill()
		<-done
		return nil
	}
}

// StopAll stops every running sandbox in parallel.
func (s *Supervisor) StopAll(timeout time.Duration) {
	var wg sync.WaitGroup
	for _, id := range s.Running() {
		wg.Go(func() {
			_ = s.Stop(id, timeout)
		})
	}
	wg.Wait()
}

// Forget drops what the supervisor keeps of a stopped sandbox.
func (s *Supervisor) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.procs[id]; p != nil && p.state.Status.Active() {
		return
	}
	delete(s.procs, id)
	delete(s.logs, id)
}

// ErrNoCheckpoint reports a sandbox started without checkpoint support.
var ErrNoCheckpoint = errors.New("the sandbox was started without snapshot support; enable it in the sandbox settings and restart")

// checkpointRetryDelays bounds how long Checkpoint waits/retries when a
// freshly started sandbox's control socket has not yet finished binding.
var checkpointRetryDelays = []time.Duration{
	50 * time.Millisecond,
	100 * time.Millisecond,
	200 * time.Millisecond,
	400 * time.Millisecond,
	800 * time.Millisecond,
	time.Second,
	time.Second,
	time.Second,
}

// Checkpoint writes a snapshot of a running sandbox. Without leaveRunning
// the sandbox stops once the bundle is written. It returns the bundle
// directory.
//
// On gvx-ctrl/2 sandboxes (State.Control == true), snapshots can be streamed
// on demand via `rungvx checkpoint -o <dir> -z` even when Spec.Checkpoint was
// not enabled at start, and repeated snapshots during one run each write to a
// fresh timestamped directory instead of overwriting the pre-opened bundle dir.
func (s *Supervisor) Checkpoint(ctx context.Context, id string, leaveRunning bool) (string, error) {
	s.mu.Lock()
	p := s.procs[id]
	if p == nil || !p.state.Status.Active() {
		s.mu.Unlock()
		return "", errors.New("the sandbox is not running")
	}
	if p.state.Status == Stopping || p.stopping {
		s.mu.Unlock()
		return "", errors.New("the sandbox is stopping")
	}
	if p.checkpointing {
		s.mu.Unlock()
		return "", errors.New("a snapshot is already in progress")
	}
	if p.spec.UsesGPU() {
		s.mu.Unlock()
		return "", errors.New("sandboxes with GPU acceleration cannot be snapshotted")
	}
	if p.paths.ControlSocket == "" || (!p.state.CheckpointStream && p.paths.CheckpointDir == "") {
		s.mu.Unlock()
		return "", ErrNoCheckpoint
	}
	if p.state.Paused {
		s.mu.Unlock()
		return "", errors.New("Resume the sandbox first")
	}
	paths := p.paths
	note := SnapshotNote{Spec: p.spec.Clone(), Name: p.runName, Rungvx: p.rungvx}
	canStream := p.state.CheckpointStream
	done := p.done
	p.checkpointing = true
	if !leaveRunning {
		p.stopping = true
	}
	s.mu.Unlock()
	resetPending := func() {
		s.mu.Lock()
		p.checkpointing = false
		if !leaveRunning && p.state.Status != Stopping {
			p.stopping = false
		}
		s.mu.Unlock()
	}
	client := s.clientFor(p)
	if client == nil || client.Path == "" {
		resetPending()
		return "", rungv.ErrNotFound
	}
	useStream := canStream && (paths.CheckpointDir == "" || bundleComplete(paths.CheckpointDir))
	destDir := paths.CheckpointDir
	if useStream {
		if err := os.MkdirAll(s.SnapshotRoot(id), 0o700); err != nil {
			resetPending()
			return "", err
		}
		destDir = s.allocateSnapshotDir(id)
	}
	s.Logs(id).Add(System, "── Writing snapshot to "+destDir)
	target := rungv.Target{Socket: paths.ControlSocket, TokenFile: paths.TokenFile}
	fail := func(err error) (string, error) {
		if useStream && destDir != "" && !bundleComplete(destDir) {
			_ = os.RemoveAll(destDir)
		}
		resetPending()
		s.Logs(id).Add(System, "snapshot failed: "+err.Error())
		return "", err
	}
	for attempt := 0; ; attempt++ {
		var err error
		if useStream {
			err = client.CheckpointWithOptions(ctx, target, rungv.CheckpointOptions{
				Output:       destDir,
				LeaveRunning: leaveRunning,
				Compress:     true,
			})
		} else {
			err = client.CheckpointTarget(ctx, target, destDir, leaveRunning)
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		if !rungv.IsUnreachable(err) || attempt >= len(checkpointRetryDelays) {
			return fail(err)
		}
		select {
		case <-done:
			return fail(err)
		case <-ctx.Done():
			return fail(ctx.Err())
		default:
		}
		timer := time.NewTimer(checkpointRetryDelays[attempt])
		select {
		case <-done:
			timer.Stop()
			return fail(err)
		case <-ctx.Done():
			timer.Stop()
			return fail(ctx.Err())
		case <-timer.C:
		}
	}
	s.mu.Lock()
	p.checkpointing = false
	s.mu.Unlock()
	// What the sandbox was goes with the bundle: it leaves the computer as
	// that, and restores under the name it had. A bundle without the note
	// still restores, under the name the sandbox has then.
	_ = WriteSnapshotNote(destDir, note)
	s.Logs(id).Add(System, "── Snapshot written")
	s.notify(Event{ID: id, Kind: EventChanged, State: s.State(id)})
	return destDir, nil
}

// allocateSnapshotDir picks a fresh timestamped bundle directory under
// SnapshotRoot(id), disambiguating same-second snapshots with a numeric suffix.
func (s *Supervisor) allocateSnapshotDir(id string) string {
	root := s.SnapshotRoot(id)
	base := time.Now().Format("20060102-150405")
	cand := filepath.Join(root, base)
	if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
		return cand
	}
	for i := 2; i <= 999; i++ {
		cand = filepath.Join(root, fmt.Sprintf("%s-%d", base, i))
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return filepath.Join(root, fmt.Sprintf("%s-%d", base, time.Now().UnixNano()))
}

// redactArgs returns a copy of args with sensitive values (secretEnv's and
// --token/-token values) replaced before logging a command line.
func redactArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out); i++ {
		a := out[i]
		switch {
		case a == "--token" || a == "-token":
			if i+1 < len(out) {
				out[i+1] = "<redacted>"
				i++
			}
		case strings.HasPrefix(a, "--token="):
			out[i] = "--token=<redacted>"
		case strings.HasPrefix(a, "-token="):
			out[i] = "-token=<redacted>"
		case a == "-e" || a == "--env" || a == "-env":
			if i+1 < len(out) {
				if r, ok := redactEnv(out[i+1]); ok {
					out[i+1] = r
					i++
				}
			}
		default:
			for _, p := range []string{"-e=", "--env=", "-env=", ""} {
				if rest, ok := strings.CutPrefix(a, p); ok {
					if r, ok := redactEnv(rest); ok {
						out[i] = p + r
						break
					}
				}
			}
		}
	}
	return out
}

// secretEnv are the variables whose values the log leaves out: netinit's
// keys, a k3s node's join token, and extension host/runtime bearer tokens.
var secretEnv = map[string]bool{
	"GVX_NET":        true,
	"K3S_TOKEN":      true,
	"GVX_HOST_TOKEN": true,
	"GVX_EXT_TOKEN":  true,
}

// redactEnv is kv with its value left out, when kv sets a secretEnv to
// something.
func redactEnv(kv string) (string, bool) {
	k, v, ok := strings.Cut(kv, "=")
	if !ok || v == "" || !secretEnv[k] {
		return "", false
	}
	return k + "=<redacted>", true
}

// Snapshot is a checkpoint bundle on disk.
type Snapshot struct {
	SandboxID string
	Dir       string
	Name      string
	Time      time.Time
	Size      int64
	// CPUProfile is the CPU profile the sandbox ran with when the bundle
	// was taken, where the app noted it: "" is unknown or the host's own.
	CPUProfile string
	// Rungvx is the version of rungvx that wrote the bundle, "" when the
	// app did not note it.
	Rungvx string
}

// dumpLines is how much of stderr is searched for the start of a dump of
// rungvx's, which takes some sixty lines.
const dumpLines = 400

// failureTail is the end of a failed run's stderr, eight lines at most,
// that says why it failed. rungvx ends some errors, as of a checkpoint it
// cannot read, with a dump of its goroutines, which says nothing to the
// user: the tail ends at the error above it then.
func failureTail(lines []string) []string {
	for i := len(lines) - 1; i > 0; i-- {
		if strings.HasPrefix(lines[i], "goroutine ") && strings.HasSuffix(strings.TrimSpace(lines[i]), "]:") && strings.HasPrefix(lines[i-1], "rungv") {
			lines = slices.Clone(lines[:i])
			lines[i-1] = strings.TrimSuffix(strings.TrimSpace(lines[i-1]), ":")
			break
		}
	}
	return lines[max(0, len(lines)-8):]
}

// Snapshots lists the complete bundles of a sandbox, newest first.
func (s *Supervisor) Snapshots(id string) []Snapshot {
	root := s.SnapshotRoot(id)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []Snapshot
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if !bundleComplete(dir) {
			continue
		}
		snap := Snapshot{SandboxID: id, Dir: dir, Name: e.Name()}
		name := e.Name()
		if t, err := time.ParseInLocation("20060102-150405", name, time.Local); err == nil {
			snap.Time = t
		} else if len(name) > 15 && name[15] == '-' {
			if t, err := time.ParseInLocation("20060102-150405", name[:15], time.Local); err == nil {
				snap.Time = t
			} else if info, err := e.Info(); err == nil {
				snap.Time = info.ModTime()
			}
		} else if info, err := e.Info(); err == nil {
			snap.Time = info.ModTime()
		}
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				snap.Size += info.Size()
			}
		}
		if note, ok := ReadSnapshotNote(dir); ok {
			snap.Rungvx = note.Rungvx
			if note.Spec.UsesCPUProfile() {
				snap.CPUProfile = strings.TrimSpace(note.Spec.CPUProfile)
			}
		}
		out = append(out, snap)
	}
	slices.SortFunc(out, CompareSnapshots)
	return out
}

// CompareSnapshots orders snapshots newest first, breaking same-second ties
// numerically on a trailing "-N" counter (e.g. "-10" before "-9") and then
// lexicographically on Name and Dir for deterministic display.
func CompareSnapshots(a, b Snapshot) int {
	if !a.Time.Equal(b.Time) {
		if a.Time.After(b.Time) {
			return -1
		}
		return 1
	}
	if sa, sb := snapshotSuffixNum(a.Name), snapshotSuffixNum(b.Name); sa != sb {
		if sa > sb {
			return -1
		}
		return 1
	}
	if c := strings.Compare(b.Name, a.Name); c != 0 {
		return c
	}
	return strings.Compare(b.Dir, a.Dir)
}

func snapshotSuffixNum(name string) int {
	if len(name) > 16 && name[15] == '-' {
		if n, err := strconv.Atoi(name[16:]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// bundleComplete reports whether dir holds a written checkpoint bundle:
// rungv creates the files empty when the run starts, and fills them on a
// checkpoint.
func bundleComplete(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "manifest.json"))
	return err == nil && st.Size() > 0
}
