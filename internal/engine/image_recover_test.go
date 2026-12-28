package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

const recoverDigest = "tailscale/tailscale@sha256:72c1e19e0aedca96b8533bbb0b4368564410ff20b17e53b804eb6c1f04a31be4"

// putImage caches img under each of its tags and digests, and its ID.
func (f *fakeRunner) putImage(id string, tags, digests []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	img := ImageInspect{ID: id, RepoTags: tags, RepoDigests: digests, Architecture: hostImageArch, Os: "linux",
		Config: ImageConfig{Cmd: []string{"/bin/sh"}}}
	for _, k := range slices.Concat(tags, digests, []string{id}) {
		f.images[k] = img
	}
}

// wipeImages empties the layer cache, as a cleaner of ~/Library/Caches does.
func (f *fakeRunner) wipeImages() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.images)
}

func (f *fakeRunner) pulled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pulls)
}

func (f *fakeRunner) onPull(fn func(ctx context.Context, ref string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pullFunc = fn
}

// makeStopped creates a container of image, runs it once and stops it.
func makeStopped(t *testing.T, te *testEngine, image string, policy string) string {
	t.Helper()
	status, raw := te.do(t, "POST", "/containers/create", map[string]any{
		"Image": image, "HostConfig": map[string]any{"RestartPolicy": RestartPolicy{Name: policy}}})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	var created containerCreateResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if status, raw := te.do(t, "POST", "/containers/"+created.ID+"/start", nil); status != http.StatusNoContent {
		t.Fatalf("start: %d %s", status, raw)
	}
	if status, raw := te.do(t, "POST", "/containers/"+created.ID+"/stop?t=1", nil); status != http.StatusNoContent {
		t.Fatalf("stop: %d %s", status, raw)
	}
	return created.ID
}

func imageStateOf(t *testing.T, te *testEngine, id string) (state, imageState string) {
	t.Helper()
	_, raw := te.do(t, "GET", "/containers/json?all=1", nil)
	var list []containerListItem
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.ID == id {
			return c.State, c.ImageState
		}
	}
	t.Fatalf("no container %s", id)
	return "", ""
}

func TestStartPullsLostImageByDigest(t *testing.T) {
	te := newTestEngine(t)
	id := "sha256:" + fakeHex("ts")
	te.fake.putImage(id, []string{"tailscale/tailscale:stable"}, []string{recoverDigest})
	ctr := makeStopped(t, te, "docker.io/tailscale/tailscale:stable", "")
	if c, _ := te.lookup(ctr); c.ImageOrigin == nil || c.ImageOrigin.Digest != recoverDigest {
		t.Fatalf("origin = %+v", c.ImageOrigin)
	}

	te.fake.wipeImages()
	te.fake.onPull(func(_ context.Context, ref string) error {
		if _, st := imageStateOf(t, te, ctr); st != ImagePulling {
			t.Errorf("state while it downloads = %q", st)
		}
		te.fake.putImage(id, nil, []string{ref})
		return nil
	})
	if status, raw := te.do(t, "POST", "/containers/"+ctr+"/start", nil); status != http.StatusNoContent {
		t.Fatalf("start: %d %s", status, raw)
	}
	if got := te.fake.pulled(); !slices.Equal(got, []string{recoverDigest}) {
		t.Errorf("pulled %q, want the digest", got)
	}
	// rungv run takes the tag, so the tag must name the image again.
	if imgs, err := te.fake.InspectImages(t.Context(), "tailscale/tailscale:stable"); err != nil || imgs[0].ID != id {
		t.Errorf("tag after the pull: %v %v", imgs, err)
	}
	if state, st := imageStateOf(t, te, ctr); state != StatusRunning || st != "" {
		t.Errorf("after the start: %q %q", state, st)
	}
}

// A record of an older version has no digest: the tag is pulled, and what
// comes must be the image the container was made with.
func TestStartPullsLostImageByTag(t *testing.T) {
	for _, moved := range []bool{false, true} {
		te := newTestEngine(t)
		id := "sha256:" + fakeHex("tb")
		te.fake.putImage(id, []string{"ghcr.io/x/tb:1"}, []string{"ghcr.io/x/tb@sha256:" + fakeHex("d")})
		ctr := makeStopped(t, te, "ghcr.io/x/tb:1", "")
		te.ctr.mu.Lock()
		te.ctr.byID[ctr].ImageOrigin = nil
		te.ctr.mu.Unlock()

		te.fake.wipeImages()
		te.fake.onPull(func(_ context.Context, ref string) error {
			got := id
			if moved {
				got = "sha256:" + fakeHex("newer")
			}
			te.fake.putImage(got, []string{ref}, []string{"ghcr.io/x/tb@sha256:" + fakeHex("d")})
			return nil
		})
		started := len(te.fake.Started())
		status, raw := te.do(t, "POST", "/containers/"+ctr+"/start", nil)
		if !moved {
			if status != http.StatusNoContent {
				t.Fatalf("start: %d %s", status, raw)
			}
			if c, _ := te.lookup(ctr); c.ImageOrigin == nil || c.ImageOrigin.Digest == "" {
				t.Errorf("the origin was not kept: %+v", c.ImageOrigin)
			}
			continue
		}
		if status != http.StatusNotFound || !strings.Contains(string(raw), "recreate the container") {
			t.Errorf("moved tag: %d %s", status, raw)
		}
		if _, st := imageStateOf(t, te, ctr); st != ImageMoved {
			t.Errorf("state = %q", st)
		}
		// The other image must not be there for the next start to run.
		if _, err := te.fake.InspectImages(t.Context(), "ghcr.io/x/tb:1"); err == nil {
			t.Error("the other image stayed under the container's tag")
		}
		if status, _ := te.do(t, "POST", "/containers/"+ctr+"/start", nil); status != http.StatusNotFound {
			t.Errorf("second start: %d", status)
		}
		if n := len(te.fake.Started()); n != started {
			t.Errorf("%d sandboxes started on another image", n-started)
		}
	}
}

func TestStartNamesLostLocalImage(t *testing.T) {
	te := newTestEngine(t)
	te.fake.putImage("sha256:"+fakeHex("local"), []string{"basalt-admin:local"}, nil)
	ctr := makeStopped(t, te, "basalt-admin:local", "")
	te.fake.wipeImages()
	status, raw := te.do(t, "POST", "/containers/"+ctr+"/start", nil)
	if status != http.StatusNotFound || !strings.Contains(string(raw), "build or load it again") {
		t.Errorf("start: %d %s", status, raw)
	}
	if got := te.fake.pulled(); len(got) != 0 {
		t.Errorf("asked a registry for a local image: %q", got)
	}
	if _, st := imageStateOf(t, te, ctr); st != ImageGone {
		t.Errorf("state = %q", st)
	}

	// Built again, under another ID as builds have, it starts.
	te.fake.putImage("sha256:"+fakeHex("rebuilt"), []string{"basalt-admin:local"}, nil)
	if status, raw := te.do(t, "POST", "/containers/"+ctr+"/start", nil); status != http.StatusNoContent {
		t.Fatalf("start after a build: %d %s", status, raw)
	}
	if _, st := imageStateOf(t, te, ctr); st != "" {
		t.Errorf("state after a build = %q", st)
	}
}

// Only the tag is gone: nothing is downloaded.
func TestStartTagsImageAgain(t *testing.T) {
	te := newTestEngine(t)
	id := "sha256:" + fakeHex("local")
	te.fake.putImage(id, []string{"app:local"}, nil)
	ctr := makeStopped(t, te, "app:local", "")
	te.fake.wipeImages()
	te.fake.putImage(id, nil, nil)
	if status, raw := te.do(t, "POST", "/containers/"+ctr+"/start", nil); status != http.StatusNoContent {
		t.Fatalf("start: %d %s", status, raw)
	}
	if got := te.fake.pulled(); len(got) != 0 {
		t.Errorf("pulled %q", got)
	}
}

// The engine opens after the cache was emptied: a container with a restart
// policy whose image no registry has stops with a reason instead of
// restarting for ever, one whose download fails is tried again, and neither
// keeps Open waiting.
func TestResumeWithLostImages(t *testing.T) {
	dir, fake := t.TempDir(), newFakeRunner()
	te := reopenTestEngine(t, dir, fake)
	fake.putImage("sha256:"+fakeHex("local"), []string{"built:local"}, nil)
	tsID := "sha256:" + fakeHex("ts")
	fake.putImage(tsID, []string{"tailscale/tailscale:stable"}, []string{recoverDigest})
	var ids []string
	for _, img := range []string{"built:local", "tailscale/tailscale:stable"} {
		_, raw := te.do(t, "POST", "/containers/create", map[string]any{
			"Image": img, "HostConfig": map[string]any{"RestartPolicy": RestartPolicy{Name: "unless-stopped"}}})
		var created containerCreateResponse
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		if status, raw := te.do(t, "POST", "/containers/"+created.ID+"/start", nil); status != http.StatusNoContent {
			t.Fatalf("start: %d %s", status, raw)
		}
		ids = append(ids, created.ID)
	}
	if err := te.Close(time.Second); err != nil {
		t.Fatal(err)
	}

	fake.wipeImages()
	started := len(fake.Started())
	var tries atomic.Int32
	release := make(chan struct{})
	fake.onPull(func(ctx context.Context, ref string) error {
		if tries.Add(1) == 1 {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return &rungv.Error{Args: []string{"pull", ref}, Code: 1, Stderr: "dial tcp: lookup registry-1.docker.io: no such host"}
		}
		fake.putImage(tsID, nil, []string{ref})
		return nil
	})
	te = reopenTestEngine(t, dir, fake) // returns while the first pull hangs
	waitFor(t, func() bool { state, st := imageStateOf(t, te, ids[0]); return state == StatusExited && st == ImageGone })
	waitFor(t, func() bool {
		state, st := imageStateOf(t, te, ids[1])
		return state == StatusRestarting && st == ImagePulling
	})
	close(release)
	waitFor(t, func() bool { state, st := imageStateOf(t, te, ids[1]); return state == StatusRunning && st == "" })
	if n := tries.Load(); n != 2 {
		t.Errorf("%d pulls, want the failed one and one more", n)
	}
	if n := len(fake.Started()) - started; n != 1 {
		t.Errorf("%d sandboxes started, want only the one with an image", n)
	}
	time.Sleep(400 * time.Millisecond) // four of the shortest restart delays
	if c, _ := te.lookup(ids[0]); c.State.Status != StatusExited || c.RestartCount != 0 || !strings.Contains(c.State.Error, "build or load it again") {
		t.Errorf("the lost local image: %s, %d restarts, %q", c.State.Status, c.RestartCount, c.State.Error)
	}
}

// Stopping the container, or closing the engine, while its image downloads
// leaves it stopped.
func TestStopWhileImageDownloads(t *testing.T) {
	for _, closeEngine := range []bool{false, true} {
		dir, fake := t.TempDir(), newFakeRunner()
		te := reopenTestEngine(t, dir, fake)
		id := "sha256:" + fakeHex("ts")
		fake.putImage(id, []string{"tailscale/tailscale:stable"}, []string{recoverDigest})
		_, raw := te.do(t, "POST", "/containers/create", map[string]any{
			"Image": "tailscale/tailscale:stable", "HostConfig": map[string]any{"RestartPolicy": RestartPolicy{Name: "always"}}})
		var created containerCreateResponse
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		te.do(t, "POST", "/containers/"+created.ID+"/start", nil)
		_ = te.Close(time.Second)
		fake.wipeImages()
		started := len(fake.Started())
		release, done := make(chan struct{}), make(chan error, 1)
		fake.onPull(func(ctx context.Context, ref string) error {
			var err error
			select {
			case <-release:
				fake.putImage(id, nil, []string{ref})
			case <-ctx.Done():
				err = ctx.Err()
			}
			done <- err
			return err
		})
		te = reopenTestEngine(t, dir, fake)
		waitFor(t, func() bool { return len(fake.pulled()) == 1 })
		if closeEngine {
			_ = te.Close(time.Second)
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("closing the engine did not end the download: %v", err)
			}
		} else {
			if status, raw := te.do(t, "POST", "/containers/"+created.ID+"/stop", nil); status != http.StatusNoContent {
				t.Fatalf("stop: %d %s", status, raw)
			}
			close(release)
			<-done
		}
		time.Sleep(200 * time.Millisecond)
		if n := len(fake.Started()) - started; n != 0 {
			t.Errorf("close=%v: started %d times after the stop", closeEngine, n)
		}
	}
}

// Two containers of one image download it once.
func TestLostImageDownloadsOnce(t *testing.T) {
	te := newTestEngine(t)
	id := "sha256:" + fakeHex("ts")
	te.fake.putImage(id, []string{"tailscale/tailscale:stable"}, []string{recoverDigest})
	a := makeStopped(t, te, "tailscale/tailscale:stable", "")
	b := makeStopped(t, te, "tailscale/tailscale:stable", "")
	te.fake.wipeImages()
	te.fake.onPull(func(_ context.Context, ref string) error {
		time.Sleep(100 * time.Millisecond)
		te.fake.putImage(id, nil, []string{ref})
		return nil
	})
	errs := make(chan error, 2)
	for _, c := range []string{a, b} {
		go func() { errs <- te.startContainer(c) }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if got := te.fake.pulled(); len(got) != 1 {
		t.Errorf("pulled %q", got)
	}
}

// A cache that lost a layer file, not the record, has lost the image too.
func TestLostLayerFileIsLostImage(t *testing.T) {
	te := newTestEngine(t)
	_, layers := addCachedMicroVMImage(t, te, "", "built:local", ImageConfig{Cmd: []string{"/bin/sh"}}, 2)
	ctr := makeStopped(t, te, "built:local", "")
	c, err := te.lookup(ctr)
	if err != nil {
		t.Fatal(err)
	}
	if te.containerImageMissing(t.Context(), &c) {
		t.Fatal("a whole image is missing")
	}
	if err := os.Remove(layers[1]); err != nil {
		t.Fatal(err)
	}
	if status, _ := te.do(t, "POST", "/containers/"+ctr+"/start", nil); status != http.StatusNotFound {
		t.Errorf("start without a layer: %d", status)
	}
	if _, st := imageStateOf(t, te, ctr); st != ImageGone {
		t.Errorf("state = %q", st)
	}
}

func TestImageOriginOf(t *testing.T) {
	d := func(repo string) string { return repo + "@sha256:" + fakeHex(repo) }
	for _, tc := range []struct {
		ref     string
		digests []string
		want    string
	}{
		{"nginx:alpine", []string{d("other"), d("nginx")}, d("nginx")},
		{"docker.io/library/nginx", []string{d("nginx")}, d("nginx")},
		{"localhost:5001/a/b:1", []string{d("localhost:5001/a/b")}, d("localhost:5001/a/b")},
		{"mine:1", []string{d("nginx")}, d("nginx")}, // docker tag nginx mine:1
		{"mine:1", nil, ""},
		{"mine:1", []string{"<none>"}, ""},
	} {
		if got := imageOriginOf(ImageInspect{RepoDigests: tc.digests}, tc.ref).Digest; got != tc.want {
			t.Errorf("%s of %q = %q, want %q", tc.ref, tc.digests, got, tc.want)
		}
	}
}
