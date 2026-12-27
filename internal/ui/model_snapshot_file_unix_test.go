//go:build !windows

package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// A snapshot goes out of one app as a file with its volumes, and comes
// into another as a sandbox with its snapshot and volumes; a computer
// that cannot take it says why before anything is written.
func TestSnapshotLeavesAndComesBack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	// A rungvx that lists one volume and one image, and pulls anything.
	volFrom := filepath.Join(root, "from-volumes")
	path, pulls := filepath.Join(root, "rungv"), filepath.Join(root, "pulls")
	script := `#!/bin/sh
case "$*" in
*-help*) exit 2 ;;
"volume ls"*) echo '{"Driver":"ext4lite","Name":"pgdata","Mountpoint":"` + filepath.Join(volFrom, "pgdata.ext4") + `"}' ;;
images*) echo '{"Repository":"postgres","Tag":"17","Digest":"sha256:` + strings.Repeat("ab", 32) + `","ID":"abc"}' ;;
pull*) echo "$*" >> "` + pulls + `" ;;
esac
exit 0
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rungv.ForgetFeatures(path) })
	if err := os.MkdirAll(volFrom, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volFrom, "pgdata.ext4"), []byte("the volume"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The app the snapshot leaves: a sandbox with a volume, a folder of
	// the computer, and a bundle taken of it.
	spec := sandbox.Spec{ID: sandbox.NewID(), Name: "db", Image: "postgres:17", Checkpoint: true, CPUProfile: "portable", AutoStart: true,
		Restart: sandbox.RestartAlways, Recipe: "k3s", Labels: map[string]string{"io.gvx.extension": "x"},
		Env: []string{"A=1", "GITHUB_TOKEN"}, ExtraArgs: "-lockdown=false",
		Mounts: []sandbox.Mount{
			{Type: sandbox.MountVolume, Source: "pgdata", Target: "/var/lib/data"},
			{Type: sandbox.MountBind, Source: filepath.Join(root, "not-here"), Target: "/src"},
		}}
	stA := store.Store{Dir: filepath.Join(root, "a")}
	if err := stA.SaveSandboxes([]sandbox.Spec{spec}); err != nil {
		t.Fatal(err)
	}
	a, pa := launch(t, stA, path)
	bundle := filepath.Join(a.sup.SnapshotRoot(spec.ID), "20261207-101500")
	if err := os.MkdirAll(bundle, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":1,"goos":"` + runtime.GOOS + `","goarch":"` + runtime.GOARCH + `","platform":"fake"}`
	for name, text := range map[string]string{"manifest.json": manifest, "state.img": "state", "pages.meta": "meta", "pages.img": "pages"} {
		if err := os.WriteFile(filepath.Join(bundle, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := sandbox.WriteSnapshotNote(bundle, sandbox.SnapshotNote{Spec: spec, ImageDigest: "sha256:" + strings.Repeat("ab", 32), Rungvx: "v0.42.0"}); err != nil {
		t.Fatal(err)
	}
	snaps := a.sup.Snapshots(spec.ID)
	if len(snaps) != 1 || snaps[0].CPUProfile != "portable" {
		t.Fatalf("the snapshots of the sandbox = %+v", snaps)
	}
	if got := a.SnapshotFileName(snaps[0]); got != "db-20261207-101500.gvxsnap" {
		t.Errorf("proposed file name = %q", got)
	}
	file := filepath.Join(root, "out", "db")
	_ = os.MkdirAll(filepath.Dir(file), 0o700)
	ggui.RunAction(func(u ggui.UI) { a.ExportSnapshot(u, snaps[0], file) })
	file += sandbox.SnapshotFileExt
	until(t, pa, "the snapshot file to be written", func() bool { _, err := os.Stat(file); return err == nil })
	head, _, err := sandbox.ReadSnapshotHead(file)
	if err != nil || head.ImageDigest != "sha256:"+strings.Repeat("ab", 32) || len(head.Volumes) != 1 || head.App != AppVersion || head.RunName != "db" || head.Rungvx != "v0.42.0" {
		t.Fatalf("the head of the file = %+v, %v", head, err)
	}
	// While a volume is written to a file no sandbox that mounts it starts,
	// and a volume written after the snapshot is no longer the snapshot's.
	release, err := a.sup.HoldVolumes([]string{"pgdata"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.sup.Start(spec); err == nil || !strings.Contains(err.Error(), "snapshot file") {
		t.Errorf("a start during an export: %v", err)
	}
	release()
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(volFrom, "pgdata.ext4"), later, later)
	stale := filepath.Join(root, "out", "stale"+sandbox.SnapshotFileExt)
	SetLanguage(LangEnglish) // the words the test looks for, whatever this computer speaks
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	ggui.RunAction(func(u ggui.UI) { a.ExportSnapshot(u, snaps[0], stale) })
	until(t, pa, "the export of a changed volume to be refused", func() bool {
		return extUISemHasText(pa.Semantics(), "written after this snapshot")
	})
	if _, err := os.Stat(stale); err == nil {
		t.Error("a snapshot whose volume changed was exported")
	}

	// The app it comes into, with a sandbox of the same name already.
	volTo := filepath.Join(root, "to-volumes")
	stB := store.Store{Dir: filepath.Join(root, "b")}
	if err := stB.SaveSandboxes([]sandbox.Spec{{ID: sandbox.NewID(), Name: "db", Image: "alpine"}}); err != nil {
		t.Fatal(err)
	}
	b, pb := launch(t, stB, path)
	ggui.RunAction(func(u ggui.UI) { u.Update(b.Engine, func(e Engine) Engine { e.Info.VolumeDir = volTo; return e }) })
	imp, err := b.ReadSnapshotFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if imp.Spec.Name != "db-2" || len(imp.Missing) != 1 || !strings.HasSuffix(imp.Missing[0], "not-here") {
		t.Errorf("what the import is to make: name %q, missing %v", imp.Spec.Name, imp.Missing)
	}
	// All it reaches of this computer is said before it is imported: the
	// folder it binds, the variable it copies and the flags it passes.
	reach := strings.Join(imp.Reach, "\n")
	for _, want := range []string{"not-here → /src", "$GITHUB_TOKEN", "-lockdown=false"} {
		if !strings.Contains(reach, want) {
			t.Errorf("what it reaches does not say %q:\n%s", want, reach)
		}
	}
	if strings.Contains(reach, "A=1") {
		t.Errorf("a value of its own counted as a reach:\n%s", reach)
	}
	ggui.RunAction(func(u ggui.UI) { b.ImportSnapshot(u, imp) })
	var made sandbox.Spec
	until(t, pb, "the sandbox of the snapshot to be made", func() bool {
		for _, s := range snapshot(b.Specs) {
			if s.Name == "db-2" {
				made = s
				return true
			}
		}
		return false
	})
	if made.ID == spec.ID || made.AutoStart || made.CPUProfile != "portable" || len(made.Mounts) != 2 {
		t.Errorf("the sandbox made = %+v", made)
	}
	// What only this app says of a sandbox, and what starts one unasked,
	// does not come in with a file.
	if made.Restart != "" || made.Recipe != "" || made.ContainerID != "" || len(made.Labels) != 0 {
		t.Errorf("the sandbox made kept restart %q, recipe %q, labels %v", made.Restart, made.Recipe, made.Labels)
	}
	got := b.sup.Snapshots(made.ID)
	if len(got) != 1 || got[0].Name != "20261207-101500" || got[0].CPUProfile != "portable" || got[0].Rungvx != "v0.42.0" {
		t.Fatalf("the snapshots of the sandbox made = %+v", got)
	}
	// The bundle restores under the name it was taken with, and leaves
	// again under the name the sandbox has here.
	if note, ok := sandbox.ReadSnapshotNote(got[0].Dir); !ok || note.RunName() != "db" || note.Spec.Name != "db-2" || note.Spec.AutoStart {
		t.Errorf("the note of the imported bundle = %+v, %v", note, ok)
	}
	if name := b.SnapshotFileName(got[0]); name != "db-2-20261207-101500.gvxsnap" {
		t.Errorf("the file name proposed for it here = %q", name)
	}
	if data, err := os.ReadFile(filepath.Join(volTo, "pgdata.ext4")); err != nil || string(data) != "the volume" {
		t.Errorf("the volume that came with it: %q, %v", data, err)
	}
	// The image of the digest is listed here, so nothing was pulled.
	if data, _ := os.ReadFile(pulls); len(data) > 0 {
		t.Errorf("pulled though the image is here: %s", data)
	}

	// A second import finds the volume here, and writes nothing.
	if _, err := b.ReadSnapshotFile(file); err == nil || !strings.Contains(err.Error(), "pgdata") {
		t.Errorf("an import over a volume that is here: %v", err)
	}
	// A snapshot of another kind of computer is refused by name.
	other := filepath.Join(root, "other"+sandbox.SnapshotFileExt)
	head.GOOS = "plan9"
	if err := sandbox.ExportSnapshot(t.Context(), other, head, bundle, nil); err != nil {
		t.Fatal(err)
	}
	// One that mounts a volume it does not bring would mount this
	// computer's, and one the app would not make is not made.
	SetLanguage(LangEnglish) // the second app set this computer's again
	for what, change := range map[string]func(*sandbox.SnapshotHead){
		"volumes":       func(h *sandbox.SnapshotHead) { h.Spec.RootfsVolume = "mine" },
		"not one the":   func(h *sandbox.SnapshotHead) { h.Spec.Name = "../evil" },
		"not one the 2": func(h *sandbox.SnapshotHead) { h.Spec.Umask = "9" },
	} {
		h := head
		h.GOOS, h.Spec = runtime.GOOS, head.Spec.Clone()
		h.Spec.Mounts = nil
		change(&h)
		bad := filepath.Join(root, "bad"+sandbox.SnapshotFileExt)
		if err := sandbox.ExportSnapshot(t.Context(), bad, h, bundle, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := b.ReadSnapshotFile(bad); err == nil || !strings.Contains(err.Error(), strings.TrimSuffix(what, " 2")) {
			t.Errorf("a snapshot file with %s: %v", what, err)
		}
		_ = os.Remove(bad)
	}
	if _, err := b.ReadSnapshotFile(other); err == nil || !strings.Contains(err.Error(), "plan9") {
		t.Errorf("a snapshot of another kind of computer: %v", err)
	}
}

func TestSnapshotImageReferences(t *testing.T) {
	d := "sha256:" + strings.Repeat("0", 64)
	for ref, want := range map[string]string{
		"alpine":                         "alpine@" + d,
		"alpine:3.20":                    "alpine@" + d,
		"registry.local:5000/team/app":   "registry.local:5000/team/app@" + d,
		"registry.local:5000/team/app:1": "registry.local:5000/team/app@" + d,
		"alpine@sha256:abc":              "alpine@" + d,
	} {
		if got := byDigest(ref, d); got != want {
			t.Errorf("byDigest(%q) = %q, want %q", ref, got, want)
		}
	}
	images := []rungv.Image{{Repository: "alpine", Tag: "3.20", Digest: "sha256:a"}, {Repository: "nginx", Tag: "latest", Digest: "sha256:b"},
		{Repository: "registry.local/team/app", Tag: "1", Digest: "sha256:c"}}
	for ref, want := range map[string]string{"alpine:3.20": "sha256:a", "nginx": "sha256:b", "docker.io/library/alpine:3.20": "sha256:a", "redis": "",
		// An image of the same name in another registry is another image.
		"ghcr.io/acme/alpine:3.20": "", "ghcr.io/acme/nginx": "", "app:1": "", "registry.local/team/app:1": "sha256:c", "docker.io/library/nginx": "sha256:b"} {
		if got := imageDigest(images, ref); got != want {
			t.Errorf("imageDigest(%q) = %q, want %q", ref, got, want)
		}
	}
}
