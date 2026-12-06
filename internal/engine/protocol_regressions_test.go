package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

type pullAuthCapturingRunner struct {
	*fakeRunner
	mu            sync.Mutex
	pullAuthCalls []struct{ ref, platform, auth string }
	loadArchCalls []string
	tagArchCalls  []struct{ arch, src, target string }
}

func (r *pullAuthCapturingRunner) PullWithAuth(ctx context.Context, ref, platform, authPayload string, line func(string)) error {
	r.mu.Lock()
	r.pullAuthCalls = append(r.pullAuthCalls, struct{ ref, platform, auth string }{ref, platform, authPayload})
	r.mu.Unlock()
	return r.fakeRunner.Pull(ctx, ref, platform, line)
}

func (r *pullAuthCapturingRunner) LoadImagesArch(ctx context.Context, arch string, archive io.Reader, line func(string)) error {
	r.mu.Lock()
	r.loadArchCalls = append(r.loadArchCalls, arch)
	r.mu.Unlock()
	return r.fakeRunner.LoadImages(ctx, archive, line)
}

func (r *pullAuthCapturingRunner) TagImageArch(ctx context.Context, arch, source, target string) error {
	r.mu.Lock()
	r.tagArchCalls = append(r.tagArchCalls, struct{ arch, src, target string }{arch, source, target})
	r.mu.Unlock()
	return r.fakeRunner.TagImage(ctx, source, target)
}

func TestProtocolBurstAttachAndFollowLogsNoDrop(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})

	st, body := te.do(t, http.MethodPost, "/containers/create?name=burst-ctr", map[string]any{"Image": "alpine:3.20"})
	if st != http.StatusCreated {
		t.Fatalf("create = %d %s", st, body)
	}
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	if st, body := te.do(t, http.MethodPost, "/containers/"+cr.ID+"/start", nil); st != http.StatusNoContent {
		t.Fatalf("start = %d %s", st, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, te.srv.URL+"/v1.52/containers/"+cr.ID+"/logs?stdout=1&follow=1", nil)
	res, err := te.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("logs follow: %v", err)
	}
	defer res.Body.Close()

	// Emit a single burst of 600 lines (> old 256 buffer) and then stop container.
	const totalLines = 600
	var sb strings.Builder
	for i := range totalLines {
		fmt.Fprintf(&sb, "line-%04d\n", i)
	}
	te.onRunnerOutput(cr.ID, sandbox.Output{Stream: sandbox.Stdout, Data: []byte(sb.String())})
	if st, b := te.do(t, http.MethodPost, "/containers/"+cr.ID+"/stop?t=0", nil); st != http.StatusNoContent {
		t.Fatalf("stop = %d %s", st, b)
	}

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read follow body: %v", err)
	}
	gotOut, _ := streamDecodeMuxFrames(t, raw)
	lines := strings.Split(strings.TrimSuffix(gotOut, "\n"), "\n")
	if len(lines) != totalLines {
		t.Fatalf("follow burst received %d lines, want %d", len(lines), totalLines)
	}
	if lines[0] != "line-0000" || lines[totalLines-1] != fmt.Sprintf("line-%04d", totalLines-1) {
		t.Fatalf("unexpected first/last lines: %q .. %q", lines[0], lines[totalLines-1])
	}
}

func TestProtocolNetworksAndVolumesRegexFilterAndSlashes(t *testing.T) {
	te := newTestEngine(t)

	for _, name := range []string{"myproj_default", "myproj_default_extra", "org/net"} {
		if st, b := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": name}); st != http.StatusCreated {
			t.Fatalf("network create %s = %d %s", name, st, b)
		}
	}
	for _, name := range []string{"myproj_data", "myproj_data_extra"} {
		if st, b := te.do(t, http.MethodPost, "/volumes/create", map[string]any{"Name": name}); st != http.StatusCreated {
			t.Fatalf("volume create %s = %d %s", name, st, b)
		}
	}

	// Anchored regex name filter for networks (Compose v5 pattern).
	netFilter := url.QueryEscape(`{"name":{"^myproj_default$":true}}`)
	st, body := te.do(t, http.MethodGet, "/networks?filters="+netFilter, nil)
	if st != http.StatusOK {
		t.Fatalf("networks regex filter = %d %s", st, body)
	}
	var nets []struct {
		Name string `json:"Name"`
	}
	_ = json.Unmarshal(body, &nets)
	if len(nets) != 1 || nets[0].Name != "myproj_default" {
		t.Fatalf("networks regex filter = %+v, want [myproj_default]", nets)
	}

	// Scope filter on networks: swarm returns empty, local returns networks.
	swarmFilter := url.QueryEscape(`{"scope":{"swarm":true}}`)
	st, body = te.do(t, http.MethodGet, "/networks?filters="+swarmFilter, nil)
	if st != http.StatusOK || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("networks scope=swarm = %d %s, want []", st, body)
	}

	// Invalid regex -> 400.
	badFilter := url.QueryEscape(`{"name":{"[invalid":true}}`)
	if st, _ := te.do(t, http.MethodGet, "/networks?filters="+badFilter, nil); st != http.StatusBadRequest {
		t.Fatalf("networks invalid regex = %d, want 400", st)
	}

	// Slash-containing network name inspect & delete.
	if st, b := te.do(t, http.MethodGet, "/networks/org/net", nil); st != http.StatusOK {
		t.Fatalf("inspect slash network = %d %s", st, b)
	}
	if st, b := te.do(t, http.MethodDelete, "/networks/org/net", nil); st != http.StatusNoContent {
		t.Fatalf("delete slash network = %d %s", st, b)
	}

	// Anchored regex name filter for volumes.
	volFilter := url.QueryEscape(`{"name":{"^myproj_data$":true}}`)
	st, body = te.do(t, http.MethodGet, "/volumes?filters="+volFilter, nil)
	if st != http.StatusOK {
		t.Fatalf("volumes regex filter = %d %s", st, body)
	}
	var vols struct {
		Volumes []struct {
			Name string `json:"Name"`
		} `json:"Volumes"`
	}
	_ = json.Unmarshal(body, &vols)
	if len(vols.Volumes) != 1 || vols.Volumes[0].Name != "myproj_data" {
		t.Fatalf("volumes regex filter = %+v, want [myproj_data]", vols.Volumes)
	}
}

func TestProtocolExecSyncNoAttachAndDetachedTTY(t *testing.T) {
	te, ctl := newControlTestEngine(t)
	cid := createAndStartContainer(t, te, "exec-sync-ctr", nil)

	// 1. Exec with Attach* all false and Detach: false must block until exit.
	release := make(chan struct{})
	ctl.execFn = func(ctx context.Context, opts sandbox.ExecOptions) (sandbox.ExecProcess, error) {
		return newFakeExecProc(101, func(p *fakeExecProc) (int, error) {
			<-release
			return 0, nil
		}), nil
	}
	st, body := te.do(t, http.MethodPost, "/v1.52/containers/"+cid+"/exec", map[string]any{
		"Cmd": []string{"echo", "sync"},
	})
	if st != http.StatusCreated {
		t.Fatalf("exec create = %d %s", st, body)
	}
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	doneCh := make(chan int, 1)
	go func() {
		s, _ := te.do(t, http.MethodPost, "/v1.52/exec/"+cr.ID+"/start", map[string]any{"Detach": false})
		doneCh <- s
	}()
	select {
	case s := <-doneCh:
		t.Fatalf("sync exec with Attach*=false returned early with status %d", s)
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	if s := <-doneCh; s != http.StatusOK {
		t.Fatalf("sync exec status = %d, want 200", s)
	}
	st, body = te.do(t, http.MethodGet, "/v1.52/exec/"+cr.ID+"/json", nil)
	if st != http.StatusOK {
		t.Fatalf("exec inspect = %d %s", st, body)
	}
	var ins struct {
		Running  bool `json:"Running"`
		ExitCode *int `json:"ExitCode"`
	}
	_ = json.Unmarshal(body, &ins)
	if ins.Running || ins.ExitCode == nil || *ins.ExitCode != 0 {
		t.Fatalf("post-sync exec inspect = %+v, want Running=false ExitCode=0", ins)
	}

	// 2. Detached exec with Tty: true preserves TTY option and ProcessConfig.tty.
	var gotOpts sandbox.ExecOptions
	ctl.execFn = func(ctx context.Context, opts sandbox.ExecOptions) (sandbox.ExecProcess, error) {
		gotOpts = opts
		return newFakeExecProc(102, func(p *fakeExecProc) (int, error) {
			return 0, nil
		}), nil
	}
	st, body = te.do(t, http.MethodPost, "/v1.52/containers/"+cid+"/exec", map[string]any{
		"Cmd": []string{"sh"},
		"Tty": true,
	})
	if st != http.StatusCreated {
		t.Fatalf("exec -dt create = %d %s", st, body)
	}
	_ = json.Unmarshal(body, &cr)
	if st, b := te.do(t, http.MethodPost, "/v1.52/exec/"+cr.ID+"/start", map[string]any{"Detach": true, "Tty": true}); st != http.StatusOK {
		t.Fatalf("exec -dt start = %d %s", st, b)
	}
	if !gotOpts.TTY {
		t.Fatal("detached exec -dt did not preserve TTY=true")
	}
	st, body = te.do(t, http.MethodGet, "/v1.52/exec/"+cr.ID+"/json", nil)
	var insDT struct {
		ProcessConfig struct {
			Tty bool `json:"tty"`
		} `json:"ProcessConfig"`
	}
	_ = json.Unmarshal(body, &insDT)
	if !insDT.ProcessConfig.Tty {
		t.Fatalf("exec -dt ProcessConfig.tty = false, want true")
	}
}

func TestProtocolBindCreateMountpointLogConfigAndNetDedup(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})

	st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "dedup-net"})
	if st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	var netRes struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &netRes)

	missingBind := filepath.Join(t.TempDir(), "new-mountpoint")
	st, body = te.do(t, http.MethodPost, "/containers/create?name=bind-create-ctr", map[string]any{
		"Image": "alpine:3.20",
		"HostConfig": map[string]any{
			"NetworkMode": netRes.ID,
			"Mounts": []map[string]any{{
				"Type":        "bind",
				"Source":      missingBind,
				"Target":      "/app/data",
				"BindOptions": map[string]any{"CreateMountpoint": true},
			}},
		},
		"NetworkingConfig": map[string]any{
			"EndpointsConfig": map[string]any{
				"dedup-net": map[string]any{
					"Aliases": []string{"web"},
				},
			},
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("create with CreateMountpoint = %d %s", st, body)
	}
	if info, err := os.Stat(missingBind); err != nil || !info.IsDir() {
		t.Fatalf("expected bind mountpoint directory to be created, err=%v", err)
	}

	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	// Inspect includes HostConfig.LogConfig and deduplicated network with merged alias.
	st, body = te.do(t, http.MethodGet, "/containers/"+cr.ID+"/json", nil)
	if st != http.StatusOK {
		t.Fatalf("inspect = %d %s", st, body)
	}
	var ins struct {
		HostConfig struct {
			LogConfig struct {
				Type   string            `json:"Type"`
				Config map[string]string `json:"Config"`
			} `json:"LogConfig"`
		} `json:"HostConfig"`
		NetworkSettings struct {
			Networks map[string]struct {
				Aliases []string `json:"Aliases"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	_ = json.Unmarshal(body, &ins)
	if ins.HostConfig.LogConfig.Type != "json-file" || ins.HostConfig.LogConfig.Config == nil {
		t.Fatalf("HostConfig.LogConfig = %+v, want json-file with non-nil Config", ins.HostConfig.LogConfig)
	}
	ep, ok := ins.NetworkSettings.Networks["dedup-net"]
	if !ok || !slices.Contains(ep.Aliases, "web") {
		t.Fatalf("expected merged network alias web on dedup-net, got %+v", ins.NetworkSettings.Networks)
	}

	// Ancestor filter matches 12-char short image ID without sha256: prefix.
	c, _ := te.lookup(cr.ID)
	shortID := strings.TrimPrefix(c.ImageID, "sha256:")[:12]
	ancFilter := url.QueryEscape(fmt.Sprintf(`{"ancestor":{%q:true}}`, shortID))
	st, body = te.do(t, http.MethodGet, "/containers/json?all=1&filters="+ancFilter, nil)
	if st != http.StatusOK || !strings.Contains(string(body), cr.ID) {
		t.Fatalf("ancestor short ID filter = %d %s, want %s", st, body, cr.ID)
	}
}

func TestProtocolLinuxSignalsAndNonStopReloadPreservesRestart(t *testing.T) {
	// Canonical Linux signal numbers independent of macOS host constants.
	cases := []struct {
		in   string
		want string
	}{
		{"19", "SIGSTOP"},
		{"17", "SIGCHLD"},
		{"18", "SIGCONT"},
		{"10", "SIGUSR1"},
		{"12", "SIGUSR2"},
		{"SIGWINCH", "SIGWINCH"},
		{"SIGABRT", "SIGABRT"},
		{"SIGRTMIN+3", "SIGRTMIN+3"},
	}
	for _, tc := range cases {
		sig, err := parseSignal(tc.in)
		if err != nil {
			t.Fatalf("parseSignal(%q) error: %v", tc.in, err)
		}
		if got := signalName(sig); got != tc.want {
			t.Errorf("signalName(parseSignal(%q)) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Sending SIGHUP (non-stop signal) to a RestartPolicy=always container must
	// NOT mark StoppedByUser=true.
	te, _ := newControlTestEngine(t)
	cid := createAndStartContainer(t, te, "sighup-restart", map[string]any{
		"HostConfig": map[string]any{
			"RestartPolicy": map[string]any{"Name": "always"},
		},
	})
	if st, b := te.do(t, http.MethodPost, "/containers/"+cid+"/kill?signal=SIGHUP", nil); st != http.StatusNoContent {
		t.Fatalf("kill SIGHUP = %d %s", st, b)
	}
	c, _ := te.lookup(cid)
	if c.State.StoppedByUser {
		t.Fatal("SIGHUP unexpectedly set StoppedByUser=true")
	}
}

func TestProtocolRouterHeadersVersionAndMethodNotAllowed(t *testing.T) {
	te := newTestEngine(t)

	// Common Docker headers present on non-ping responses.
	res, err := te.srv.Client().Get(te.srv.URL + "/v1.52/version")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("Api-Version") != APIVersion || res.Header.Get("Ostype") != "linux" || res.Header.Get("Docker-Experimental") != "true" {
		t.Fatalf("missing common headers: %v", res.Header)
	}

	// Version out of range -> 400 (except /_ping).
	if st, _ := te.do(t, http.MethodGet, "/v1.10/version", nil); st != http.StatusBadRequest {
		t.Fatalf("too old version = %d, want 400", st)
	}
	if st, _ := te.do(t, http.MethodGet, "/v1.99/version", nil); st != http.StatusBadRequest {
		t.Fatalf("too new version = %d, want 400", st)
	}
	if st, _ := te.do(t, http.MethodGet, "/v1.99/_ping", nil); st != http.StatusOK {
		t.Fatalf("/_ping with newer version = %d, want 200", st)
	}

	// Wrong HTTP method on valid route -> 405.
	if st, _ := te.do(t, http.MethodDelete, "/v1.52/version", nil); st != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method = %d, want 405", st)
	}

	// stats?stream=1&one-shot=1 -> 400.
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})
	_, body := te.do(t, http.MethodPost, "/containers/create?name=stats-err", map[string]any{"Image": "alpine:3.20"})
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)
	if st, _ := te.do(t, http.MethodGet, "/containers/"+cr.ID+"/stats?stream=1&one-shot=1", nil); st != http.StatusBadRequest {
		t.Fatalf("stats stream+one-shot = %d, want 400", st)
	}

	// logs?since=10m relative duration accepted.
	if st, _ := te.do(t, http.MethodGet, "/containers/"+cr.ID+"/logs?stdout=1&since=10m", nil); st != http.StatusOK {
		t.Fatalf("logs since=10m = %d, want 200", st)
	}
}

func TestProtocolEventsUntilZeroAndLeadingSlashContainerFilter(t *testing.T) {
	te := newTestEngine(t)

	// until=0 means no upper bound (stays live rather than exiting at 1970-01-01).
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f := url.QueryEscape(`{"container":{"/ev-ctr":true}}`)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, te.srv.URL+"/v1.52/events?until=0&filters="+f, nil)
	res, err := te.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	defer res.Body.Close()

	go func() {
		time.Sleep(50 * time.Millisecond)
		te.emit(Event{
			Type:       "container",
			Action:     "start",
			ID:         "111122223333",
			Attributes: map[string]string{"name": "ev-ctr"},
		})
	}()

	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("expected live event with until=0 and /ev-ctr filter, got err=%v", err)
	}
	if !strings.Contains(line, `"ev-ctr"`) {
		t.Fatalf("unexpected event line: %s", line)
	}
}

func TestProtocolPullAuthBuildOptionsAndTarStreamZeroWrite(t *testing.T) {
	fake := newFakeRunner()
	fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})
	runner := &pullAuthCapturingRunner{fakeRunner: fake}
	e := New(Config{Dir: t.TempDir(), Runner: runner, Version: "0.0.0-test"})
	if err := e.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close(time.Second) })
	srv := httptest.NewServer(e.Handler())
	defer srv.Close()

	// 1. POST /images/create with valid X-Registry-Auth forwards to PullWithAuth.
	authHdr := base64.URLEncoding.EncodeToString([]byte(`{"username":"alice","password":"secret","serveraddress":"ghcr.io"}`))
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1.52/images/create?fromImage=ghcr.io/org/priv&tag=1", nil)
	req.Header.Set("X-Registry-Auth", authHdr)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("pull with auth = %d, want 200", res.StatusCode)
	}
	if len(runner.pullAuthCalls) != 1 || !strings.Contains(runner.pullAuthCalls[0].auth, `"alice"`) {
		t.Fatalf("PullWithAuth calls = %+v, want 1 call with alice", runner.pullAuthCalls)
	}

	// Malformed X-Registry-Auth -> 400.
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1.52/images/create?fromImage=alpine&tag=3.20", nil)
	badReq.Header.Set("X-Registry-Auth", "!!!not-base64!!!")
	badRes, err := srv.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("pull bad auth = %d, want 400", badRes.StatusCode)
	}

	// 2. POST /build?version=2 or session=... -> 501 immediately.
	for _, q := range []string{"version=2", "session=abc123"} {
		r, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1.52/build?"+q, nil)
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotImplemented {
			t.Fatalf("build?%s = %d, want 501", q, resp.StatusCode)
		}
	}

	// 3. parseBuildRequest networkmode & X-Registry-Config parsing.
	regCfg := base64.StdEncoding.EncodeToString([]byte(`{"ghcr.io":{"username":"bob","password":"pw"}}`))
	breq := httptest.NewRequest(http.MethodPost, "/v1.52/build?networkmode=none", nil)
	breq.Header.Set("X-Registry-Config", regCfg)
	opts, err := parseBuildRequest(breq)
	if err != nil {
		t.Fatalf("parseBuildRequest: %v", err)
	}
	if opts.NetworkMode != "none" || !bytes.Contains(opts.RegistryConfig, []byte(`"ghcr.io"`)) {
		t.Fatalf("parsed build opts = %+v", opts)
	}
	args := buildctlArgs("unix:///sock", opts)
	if !slices.Contains(args, "force-network-mode=none") {
		t.Fatalf("buildctlArgs missing force-network-mode=none: %v", args)
	}
	badNetReq := httptest.NewRequest(http.MethodPost, "/v1.52/build?networkmode=customnet", nil)
	if _, err := parseBuildRequest(badNetReq); statusOf(err) != http.StatusNotImplemented {
		t.Fatalf("unsupported networkmode err = %v, want 501", err)
	}

	// 4. tarStreamWriter.Write(nil) followed by data sets Content-Type: application/x-tar cleanly.
	rec := httptest.NewRecorder()
	tw := &tarStreamWriter{w: rec}
	if n, err := tw.Write(nil); err != nil || n != 0 {
		t.Fatalf("zero write = %d %v", n, err)
	}
	if tw.started {
		t.Fatal("zero write must not mark tarStreamWriter started")
	}
	if _, err := tw.Write([]byte("tar-bytes")); err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/x-tar" {
		t.Fatalf("tarStreamWriter Content-Type = %q, want application/x-tar", got)
	}
}

func TestWS3StopAndKillDuringRestartingEndStreams(t *testing.T) {
	for _, action := range []string{"stop", "kill"} {
		t.Run(action, func(t *testing.T) {
			te := newTestEngine(t)
			te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})

			st, body := te.do(t, http.MethodPost, "/containers/create?name=rst-"+action, map[string]any{
				"Image": "alpine:3.20",
				"HostConfig": map[string]any{
					"RestartPolicy": map[string]any{"Name": "always"},
				},
			})
			if st != http.StatusCreated {
				t.Fatalf("create = %d %s", st, body)
			}
			var cr struct {
				ID string `json:"Id"`
			}
			_ = json.Unmarshal(body, &cr)

			if st, body := te.do(t, http.MethodPost, "/containers/"+cr.ID+"/start", nil); st != http.StatusNoContent {
				t.Fatalf("start = %d %s", st, body)
			}

			// Put container directly into StatusRestarting with a long backoff timer
			// so stop/kill intercepts it without any EventExited.
			te.ctr.mu.Lock()
			c := te.ctr.byID[cr.ID]
			c.State.Status = StatusRestarting
			c.restartGen++
			c.restartTimer = time.AfterFunc(time.Hour, func() {})
			te.ctr.mu.Unlock()
			te.notify()

			logsDone := make(chan error, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, te.srv.URL+"/v1.52/containers/"+cr.ID+"/logs?stdout=1&follow=1", nil)
			res, err := te.srv.Client().Do(req)
			if err != nil {
				t.Fatalf("logs follow: %v", err)
			}
			go func() {
				defer res.Body.Close()
				_, err := io.ReadAll(res.Body)
				logsDone <- err
			}()

			attachConn, attachBR, head := attachDialHijack(t, te.srv.URL,
				"POST /v1.52/containers/"+cr.ID+"/attach?stdout=1&stream=1 HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			defer attachConn.Close()
			if !strings.Contains(head, "101") {
				t.Fatalf("attach head = %q", head)
			}
			attachDone := make(chan error, 1)
			go func() {
				_, err := io.ReadAll(attachBR)
				attachDone <- err
			}()

			path := "/containers/" + cr.ID + "/" + action
			if action == "stop" {
				path += "?t=0"
			}
			if st, b := te.do(t, http.MethodPost, path, nil); st != http.StatusNoContent {
				t.Fatalf("%s = %d %s", action, st, b)
			}

			select {
			case err := <-logsDone:
				if err != nil {
					t.Fatalf("logs follow err = %v", err)
				}
			case <-time.After(time.Second):
				t.Fatalf("logs -f hung after %s during StatusRestarting", action)
			}
			select {
			case err := <-attachDone:
				if err != nil {
					t.Fatalf("attach err = %v", err)
				}
			case <-time.After(time.Second):
				t.Fatalf("attach hung after %s during StatusRestarting", action)
			}
		})
	}
}

func TestWS3FastRestartExitDrainsLogsBeforeReturning(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})

	st, body := te.do(t, http.MethodPost, "/containers/create?name=fast-rst", map[string]any{
		"Image": "alpine:3.20",
	})
	if st != http.StatusCreated {
		t.Fatalf("create = %d %s", st, body)
	}
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	if st, body := te.do(t, http.MethodPost, "/containers/"+cr.ID+"/start", nil); st != http.StatusNoContent {
		t.Fatalf("start = %d %s", st, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, te.srv.URL+"/v1.52/containers/"+cr.ID+"/logs?stdout=1&follow=1", nil)
	res, err := te.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("logs follow: %v", err)
	}
	defer res.Body.Close()

	// Run 1 emits a line and transitions into StatusRestarting.
	te.onRunnerOutput(cr.ID, sandbox.Output{Stream: sandbox.Stdout, Data: []byte("run-1\n")})
	te.ctr.mu.Lock()
	te.ctr.byID[cr.ID].State.Status = StatusRestarting
	te.ctr.mu.Unlock()
	te.streamsEvent(sandbox.Event{Kind: sandbox.EventExited, ID: cr.ID, State: sandbox.State{ExitCode: 1}})

	// Give logs -f a moment to re-subscribe and enter the restart-wait loop.
	time.Sleep(40 * time.Millisecond)

	// Simulate a fast run 2 that outputs and exits back to StatusExited before
	// logs -f observes StatusRunning.
	te.onRunnerOutput(cr.ID, sandbox.Output{Stream: sandbox.Stdout, Data: []byte("run-2-fast\n")})
	te.ctr.mu.Lock()
	te.ctr.byID[cr.ID].State.Status = StatusExited
	te.ctr.mu.Unlock()
	te.streamsEvent(sandbox.Event{Kind: sandbox.EventExited, ID: cr.ID, State: sandbox.State{ExitCode: 0}})
	te.notify()

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read follow body: %v", err)
	}
	gotOut, _ := streamDecodeMuxFrames(t, raw)
	if !strings.Contains(gotOut, "run-1\n") || !strings.Contains(gotOut, "run-2-fast\n") {
		t.Fatalf("logs output = %q, want both run-1 and run-2-fast", gotOut)
	}
}

func TestWS3RunHijackStdinWriteErrorWatchesPeerClose(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("peer-close detection requires darwin/linux unix socket")
	}

	sockDir, err := os.MkdirTemp("/tmp", "ws3-stdin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srvCh := make(chan net.Conn, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			srvCh <- c
		}
	}()
	cliConn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	srvConn := <-srvCh
	defer srvConn.Close()

	done := make(chan struct{})
	defer close(done)
	var peerClosed atomic.Bool
	stdinFinished := make(chan struct{})
	go func() {
		defer close(stdinFinished)
		runHijackStdin(hijackStdinConfig{
			conn: srvConn,
			br:   bufio.NewReader(srvConn),
			done: done,
			writeSink: func([]byte) error {
				return io.ErrClosedPipe
			},
			onPeerClose: func() {
				peerClosed.Store(true)
			},
		})
	}()

	// Trigger writeSink error in Phase 1; runHijackStdin must stay alive in Phase 2
	// until cliConn closes.
	if _, err := cliConn.Write([]byte("trigger-broken-pipe")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	select {
	case <-stdinFinished:
		t.Fatal("runHijackStdin returned immediately on writeSink error instead of watching peer close")
	default:
	}

	_ = cliConn.Close()
	select {
	case <-stdinFinished:
	case <-time.After(time.Second):
		t.Fatal("runHijackStdin did not exit after client closed in Phase 2")
	}
	if !peerClosed.Load() {
		t.Fatal("onPeerClose was not called when client closed after writeSink error")
	}

	// Also verify TTY detachKeys still work after writeSink fails.
	srvConn2, cliConn2 := net.Pipe()
	defer srvConn2.Close()
	defer cliConn2.Close()
	done2 := make(chan struct{})
	defer close(done2)
	var detached atomic.Bool
	stdinFinished2 := make(chan struct{})
	go func() {
		defer close(stdinFinished2)
		runHijackStdin(hijackStdinConfig{
			conn:      srvConn2,
			br:        bufio.NewReader(srvConn2),
			detachSeq: []byte{16, 17},
			done:      done2,
			writeSink: func([]byte) error { return io.ErrClosedPipe },
			onDetach:  func() { detached.Store(true) },
		})
	}()
	_, _ = cliConn2.Write([]byte("broken"))
	_, _ = cliConn2.Write([]byte{16, 17})
	select {
	case <-stdinFinished2:
	case <-time.After(time.Second):
		t.Fatal("runHijackStdin did not honor detachSeq after writeSink error")
	}
	if !detached.Load() {
		t.Fatal("onDetach was not called after writeSink error")
	}
}

func TestWS3SyncNoAttachExecStartRespectsRequestCancel(t *testing.T) {
	te, fc := newControlTestEngine(t)
	cid := createAndStartContainer(t, te, "exec-cancel", nil)

	releaseExec := make(chan struct{})
	execStarted := make(chan struct{})
	fc.execFn = func(ctx context.Context, o sandbox.ExecOptions) (sandbox.ExecProcess, error) {
		return newFakeExecProc(99, func(p *fakeExecProc) (int, error) {
			close(execStarted)
			<-releaseExec
			return 7, nil
		}), nil
	}

	st, body := te.do(t, http.MethodPost, "/containers/"+cid+"/exec", map[string]any{
		"Cmd":          []string{"/bin/sleep", "60"},
		"AttachStdin":  false,
		"AttachStdout": false,
		"AttachStderr": false,
	})
	if st != http.StatusCreated {
		t.Fatalf("exec create = %d %s", st, body)
	}
	var ex struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &ex)

	handlerReturned := make(chan struct{}, 1)
	wrappedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		te.Handler().ServeHTTP(w, r)
		if strings.HasSuffix(r.URL.Path, "/exec/"+ex.ID+"/start") {
			select {
			case handlerReturned <- struct{}{}:
			default:
			}
		}
	}))
	defer wrappedSrv.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	reqDone := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, wrappedSrv.URL+"/v1.52/exec/"+ex.ID+"/start", strings.NewReader(`{"Detach":false}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := wrappedSrv.Client().Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		reqDone <- err
	}()

	<-execStarted
	cancel()
	select {
	case err := <-reqDone:
		if err == nil {
			t.Fatal("expected cancelled error from sync no-attach execStart")
		}
	case <-time.After(time.Second):
		t.Fatal("sync no-attach execStart did not return promptly on request cancel")
	}
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("server execStart handler did not return promptly on request cancel")
	}

	// Background exec continues to completion and records ExitCode=7.
	close(releaseExec)
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, body := te.do(t, http.MethodGet, "/exec/"+ex.ID+"/json", nil)
		if st == http.StatusOK {
			var info struct {
				Running  bool `json:"Running"`
				ExitCode int  `json:"ExitCode"`
			}
			_ = json.Unmarshal(body, &info)
			if !info.Running {
				if info.ExitCode != 7 {
					t.Fatalf("exec ExitCode = %d, want 7", info.ExitCode)
				}
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("background exec did not finish after client disconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWS3PlanMountsPurityAndUnixForwardDelimiters(t *testing.T) {
	// 1. Relative HostConfig.Mounts bind source -> 400.
	_, err := planMountsWithOptions(HostConfig{
		Mounts: []MountSpec{{
			Type:   "bind",
			Source: "relative/path",
			Target: "/data",
		}},
	}, ContainerConfig{}, mountPlanOptions{})
	if statusOf(err) != http.StatusBadRequest {
		t.Fatalf("relative bind mount err = %v (status %d), want 400", err, statusOf(err))
	}

	// 2. CreateMountpoint: true must NOT create host dir during planMountsWithOptions
	// (e.g. if a later mount fails validation, no directory is left behind).
	base := t.TempDir()
	ghostDir := filepath.Join(base, "never-created")
	_, err = planMountsWithOptions(HostConfig{
		Mounts: []MountSpec{
			{
				Type:        "bind",
				Source:      ghostDir,
				Target:      "/ok",
				BindOptions: &BindOptions{CreateMountpoint: true},
			},
			{
				Type:   "bind",
				Source: "relative/invalid",
				Target: "/bad",
			},
		},
	}, ContainerConfig{}, mountPlanOptions{})
	if statusOf(err) != http.StatusBadRequest {
		t.Fatalf("second mount invalid err = %v, want 400", err)
	}
	if _, statErr := os.Stat(ghostDir); !os.IsNotExist(statErr) {
		t.Fatalf("planMountsWithOptions created host directory %s despite validation failure", ghostDir)
	}

	// 3. Valid CreateMountpoint: true preserves SymlinksContained when bindSymlinks
	// is enabled, and creates the directory during materializeMounts.
	realDir := filepath.Join(base, "created-on-materialize")
	planned, err := planMountsWithOptions(HostConfig{
		Mounts: []MountSpec{{
			Type:        "bind",
			Source:      realDir,
			Target:      "/data",
			BindOptions: &BindOptions{CreateMountpoint: true},
		}},
	}, ContainerConfig{}, mountPlanOptions{bindSymlinks: true})
	if err != nil {
		t.Fatalf("planMountsWithOptions CreateMountpoint: %v", err)
	}
	if len(planned) != 1 || planned[0].spec.Symlinks != sandbox.SymlinksContained {
		t.Fatalf("CreateMountpoint Symlinks = %q, want %q", planned[0].spec.Symlinks, sandbox.SymlinksContained)
	}
	if _, statErr := os.Stat(realDir); !os.IsNotExist(statErr) {
		t.Fatalf("planMountsWithOptions created %s prematurely", realDir)
	}
	if runtime.GOOS != "windows" {
		if _, err := planMountsWithOptions(HostConfig{
			Mounts: []MountSpec{{Type: "bind", Source: "C:/win/path", Target: "/win"}},
		}, ContainerConfig{}, mountPlanOptions{}); statusOf(err) != http.StatusBadRequest {
			t.Fatalf("Windows drive path on Unix err = %v, want 400", err)
		}
	}

	te := newTestEngine(t)
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})
	st, body := te.do(t, http.MethodPost, "/containers/create?name=mkmp", map[string]any{
		"Image": "alpine:3.20",
		"HostConfig": map[string]any{
			"Mounts": []map[string]any{{
				"Type":        "bind",
				"Source":      realDir,
				"Target":      "/data",
				"BindOptions": map[string]any{"CreateMountpoint": true},
			}},
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("create with CreateMountpoint = %d %s", st, body)
	}
	if fi, statErr := os.Stat(realDir); statErr != nil || !fi.IsDir() {
		t.Fatalf("expected %s to exist as directory after materializeMounts, err=%v", realDir, statErr)
	}

	// 4. --unix-forward rejects '=' or ',' in target or ',' in host socket path.
	if runtime.GOOS != "windows" {
		sockDir, err := os.MkdirTemp("/tmp", "ws3-uf-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		goodSock := filepath.Join(sockDir, "ok.sock")
		ln1, err := net.Listen("unix", goodSock)
		if err != nil {
			t.Fatal(err)
		}
		defer ln1.Close()

		commaSock := filepath.Join(sockDir, "bad,comma.sock")
		ln2, err := net.Listen("unix", commaSock)
		if err != nil {
			t.Fatal(err)
		}
		defer ln2.Close()

		opts := mountPlanOptions{unixForward: true}
		for _, tc := range []struct {
			src, dst string
		}{
			{goodSock, "/run/a=b.sock"},
			{goodSock, "/run/a,b.sock"},
			{commaSock, "/run/ok.sock"},
		} {
			_, _, err := resolveUnixForwardBind(tc.src, tc.dst, opts)
			if statusOf(err) != http.StatusBadRequest {
				t.Fatalf("resolveUnixForwardBind(%q, %q) = %v, want 400", tc.src, tc.dst, err)
			}
		}
	}
}

// With host permissions on for the engine, a folder a container binds is
// mounted perms=host, and what cannot take the mode is left without it.
func TestPlanMountsHostPerms(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "src")
	file := filepath.Join(base, "app.conf")
	comma := filepath.Join(base, "a,b")
	for _, d := range []string{dir, comma} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	hc := HostConfig{Binds: []string{dir + ":/src", file + ":/etc/app.conf:ro", comma + ":/c"}}
	for _, on := range []bool{true, false} {
		planned, err := planMountsWithOptions(hc, ContainerConfig{}, mountPlanOptions{bindHostPerms: on})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, pm := range planned {
			got[pm.spec.Target] = pm.spec.Perms
		}
		want := map[string]string{"/src": "", "/etc/app.conf": "", "/c": ""}
		if on {
			want["/src"] = sandbox.PermsHost
		}
		for target, w := range want {
			if got[target] != w {
				t.Errorf("host perms %v: perms of %s = %q, want %q", on, target, got[target], w)
			}
		}
	}
}
