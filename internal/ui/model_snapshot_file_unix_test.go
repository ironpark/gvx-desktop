//go:build !windows

package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
	if err := sandbox.WriteSnapshotNote(bundle, spec); err != nil {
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
	a.ExportSnapshot(snaps[0], file)
	file += sandbox.SnapshotFileExt
	until(t, pa, "the snapshot file to be written", func() bool { _, err := os.Stat(file); return err == nil })
	head, err := sandbox.ReadSnapshotHead(file)
	if err != nil || head.ImageDigest != "sha256:"+strings.Repeat("ab", 32) || len(head.Volumes) != 1 || head.App != AppVersion {
		t.Fatalf("the head of the file = %+v, %v", head, err)
	}

	// The app it comes into, with a sandbox of the same name already.
	volTo := filepath.Join(root, "to-volumes")
	stB := store.Store{Dir: filepath.Join(root, "b")}
	if err := stB.SaveSandboxes([]sandbox.Spec{{ID: sandbox.NewID(), Name: "db", Image: "alpine"}}); err != nil {
		t.Fatal(err)
	}
	b, pb := launch(t, stB, path)
	b.Engine.Update(func(e Engine) Engine { e.Info.VolumeDir = volTo; return e })
	imp, err := b.ReadSnapshotFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if imp.Name != "db-2" || len(imp.Missing) != 1 || !strings.HasSuffix(imp.Missing[0], "not-here") {
		t.Errorf("what the import is to make: name %q, missing %v", imp.Name, imp.Missing)
	}
	b.ImportSnapshot(imp)
	var made sandbox.Spec
	until(t, pb, "the sandbox of the snapshot to be made", func() bool {
		for _, s := range ggui.Peek(b.Specs) {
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
	got := b.sup.Snapshots(made.ID)
	if len(got) != 1 || got[0].Name != "20261207-101500" || got[0].CPUProfile != "portable" {
		t.Errorf("the snapshots of the sandbox made = %+v", got)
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
	images := []rungv.Image{{Repository: "alpine", Tag: "3.20", Digest: "sha256:a"}, {Repository: "nginx", Tag: "latest", Digest: "sha256:b"}}
	for ref, want := range map[string]string{"alpine:3.20": "sha256:a", "nginx": "sha256:b", "docker.io/library/alpine:3.20": "sha256:a", "redis": ""} {
		if got := imageDigest(images, ref); got != want {
			t.Errorf("imageDigest(%q) = %q, want %q", ref, got, want)
		}
	}
}
