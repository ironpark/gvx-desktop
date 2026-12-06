package sandbox

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// bundleAt writes a stand-in for a checkpoint bundle and returns its folder.
func bundleAt(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"manifest.json": `{"version":1,"goos":"linux","goarch":"arm64","platform":"systrap"}`,
		"state.img":     strings.Repeat("state", 4000),
		"pages.meta":    "meta",
		"pages.img":     strings.Repeat("\x00", 1<<16),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A snapshot goes out as one file and comes back as the bundle and the
// volumes it was written from, with the sandbox noted in the bundle.
func TestSnapshotFileRoundTrip(t *testing.T) {
	root := t.TempDir()
	bundle := bundleAt(t, filepath.Join(root, "from", "20261207-101500"))
	spec := Spec{ID: "one", Name: "db", Image: "postgres:17", CPUProfile: "portable",
		Mounts: []Mount{{Type: MountVolume, Source: "pgdata", Target: "/var/lib/data"}}}
	if err := WriteSnapshotNote(bundle, SnapshotNote{Spec: spec}); err != nil {
		t.Fatal(err)
	}
	// What a file manager leaves in a folder it showed stays behind.
	if err := os.WriteFile(filepath.Join(bundle, ".DS_Store"), []byte("finder"), 0o600); err != nil {
		t.Fatal(err)
	}
	vol := filepath.Join(root, "from", "pgdata.ext4")
	if err := os.WriteFile(vol, []byte(strings.Repeat("ext4", 5000)), 0o600); err != nil {
		t.Fatal(err)
	}
	goos, goarch, platform, err := BundleHost(bundle)
	if err != nil || goos != "linux" || goarch != "arm64" || platform != "systrap" {
		t.Fatalf("BundleHost = %s/%s %s, %v", goos, goarch, platform, err)
	}
	file := filepath.Join(root, "db"+SnapshotFileExt)
	head := SnapshotHead{Name: "20261207-101500", GOOS: goos, GOARCH: goarch, Platform: platform, ImageDigest: "sha256:abc", Spec: spec}
	if err := ExportSnapshot(context.Background(), file, head, bundle, map[string]string{"pgdata": vol}); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(file + "*.part"); len(left) > 0 {
		t.Errorf("a part file was left behind: %v", left)
	}

	got, attaches, err := ReadSnapshotHead(file)
	if err != nil || len(attaches) != 0 {
		t.Fatal(err, attaches)
	}
	if got.Format != 1 || got.Spec.Name != "db" || got.Spec.CPUProfile != "portable" || len(got.Volumes) != 1 || got.Volumes[0] != "pgdata" ||
		got.ImageDigest != "sha256:abc" || got.Bytes != 20000+4+1<<16+20000+int64(len(`{"version":1,"goos":"linux","goarch":"arm64","platform":"systrap"}`)) {
		t.Errorf("head = %+v", got)
	}

	to := filepath.Join(root, "to", "snapshots", "20261207-101500")
	volTo := func(name string) string { return filepath.Join(root, "to", "volumes", name+".ext4") }
	note := SnapshotNote{Spec: Spec{ID: "two", Name: "db-2", Image: "postgres:17"}, Name: "db"}
	if err := ImportSnapshot(context.Background(), file, got, nil, to, volTo, note); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(to, ".DS_Store")); err == nil {
		t.Error("a file manager's file went with the snapshot")
	}
	for _, name := range []string{"manifest.json", "state.img", "pages.meta", "pages.img"} {
		a, _ := os.ReadFile(filepath.Join(bundle, name))
		b, err := os.ReadFile(filepath.Join(to, name))
		if err != nil || string(a) != string(b) {
			t.Errorf("%s did not come back as written: %v", name, err)
		}
	}
	a, _ := os.ReadFile(vol)
	if b, err := os.ReadFile(volTo("pgdata")); err != nil || string(a) != string(b) {
		t.Errorf("the volume did not come back as written: %v", err)
	}
	if note, ok := ReadSnapshotNote(to); !ok || note.Spec.Name != "db-2" || note.RunName() != "db" {
		t.Errorf("the imported bundle's note = %+v, %v", note, ok)
	}

	// A file that is no longer the one that was read is not imported.
	changed := got
	changed.Bytes++
	other := filepath.Join(root, "to", "snapshots", "other")
	if err := ImportSnapshot(context.Background(), file, changed, nil, other, func(n string) string { return filepath.Join(root, "to", "v2", n+".ext4") }, note); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("an import of a file that changed: %v", err)
	}

	// A volume that is here already is not written over, and the bundle
	// that came with it is taken away again.
	again := filepath.Join(root, "to", "snapshots", "again")
	if err := ImportSnapshot(context.Background(), file, got, nil, again, volTo, note); err == nil {
		t.Error("an import over a volume that is here succeeded")
	}
	if _, err := os.Stat(again); err == nil {
		t.Error("the bundle of a failed import was left behind")
	}

	// A file that was damaged on its way is found out, whichever part of
	// it the damage is in, and leaves nothing.
	data, _ := os.ReadFile(file)
	for _, at := range []int{len(data) / 3, len(data) / 2, len(data) - 12} {
		bad := slices.Clone(data)
		bad[at] ^= 0x55
		damaged := filepath.Join(root, "damaged"+SnapshotFileExt)
		_ = os.WriteFile(damaged, bad, 0o600)
		dir := filepath.Join(root, "damaged-to")
		err := ImportSnapshot(context.Background(), damaged, got, nil, filepath.Join(dir, "snapshots", "b"), func(n string) string { return filepath.Join(dir, n+".ext4") }, note)
		if err == nil {
			t.Errorf("a file damaged at byte %d was imported", at)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) > 0 {
			t.Errorf("a file damaged at byte %d left %v behind", at, left)
		}
	}
	if b, _ := os.ReadFile(volTo("pgdata")); string(a) != string(b) {
		t.Error("a failed import changed the volume that was here")
	}
}

// A file that is not a snapshot, or one whose entries reach outside where
// a snapshot's go, is refused with nothing written.
func TestSnapshotFileRefusesWhatIsNotOne(t *testing.T) {
	root := t.TempDir()
	write := func(name string, entries ...[2]string) string {
		file := filepath.Join(root, name)
		f, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		zw := gzip.NewWriter(f)
		tw := tar.NewWriter(zw)
		for _, e := range entries {
			_ = tw.WriteHeader(&tar.Header{Name: e[0], Mode: 0o600, Size: int64(len(e[1]))})
			_, _ = tw.Write([]byte(e[1]))
		}
		tw.Close()
		zw.Close()
		f.Close()
		return file
	}
	head := `{"format":1,"name":"n","goos":"linux","goarch":"arm64","spec":{"id":"x","name":"a","image":"alpine"},"volumes":["v"]}`
	bigHead := strings.Replace(head, `"name":"n"`, `"name":"n","bytes":1000`, 1)
	manifest := [2]string{"bundle/manifest.json", "{}"}
	plain := filepath.Join(root, "plain.gvxsnap")
	_ = os.WriteFile(plain, []byte("not a snapshot"), 0o600)
	if _, _, err := ReadSnapshotHead(plain); err == nil {
		t.Error("a plain file read as a snapshot")
	}
	for name, file := range map[string]string{
		"no head":           write("a", manifest),
		"a newer format":    write("b", [2]string{"snapshot.json", `{"format":99,"spec":{"image":"alpine"}}`}),
		"a path outside":    write("c", [2]string{"snapshot.json", head}, manifest, [2]string{"bundle/../../evil", "x"}),
		"a nested path":     write("d", [2]string{"snapshot.json", head}, manifest, [2]string{"bundle/sub/file", "x"}),
		"an unnamed volume": write("e", [2]string{"snapshot.json", head}, manifest, [2]string{"volumes/other.ext4", "x"}),
		"a stray entry":     write("f", [2]string{"snapshot.json", head}, manifest, [2]string{"elsewhere", "x"}),
		"a missing volume":  write("g", [2]string{"snapshot.json", head}, manifest),
		"more than it says": write("i", [2]string{"snapshot.json", strings.Replace(head, `"name":"n"`, `"name":"n","bytes":3`, 1)}, manifest, [2]string{"volumes/v.ext4", "more than three bytes"}),
		"a late manifest":   write("j", [2]string{"snapshot.json", bigHead}, [2]string{"bundle/state.img", "x"}, manifest, [2]string{"volumes/v.ext4", "x"}),
		"two manifests":     write("k", [2]string{"snapshot.json", bigHead}, manifest, manifest, [2]string{"volumes/v.ext4", "x"}),
		"a hidden file":     write("l", [2]string{"snapshot.json", bigHead}, manifest, [2]string{"bundle/.hidden", "x"}, [2]string{"volumes/v.ext4", "x"}),
		"a bad volume name": write("h", [2]string{"snapshot.json", strings.Replace(head, `["v"]`, `["../v"]`, 1)}, manifest),
	} {
		to := filepath.Join(root, "to-"+filepath.Base(file))
		// Read as far as it reads: an import is of a file that was read.
		want, attaches, _ := ReadSnapshotHead(file)
		err := ImportSnapshot(context.Background(), file, want, attaches, filepath.Join(to, "bundle"), func(n string) string { return filepath.Join(to, "vol", n+".ext4") }, SnapshotNote{})
		if err == nil {
			t.Errorf("%s: imported", name)
		}
		if left, _ := filepath.Glob(filepath.Join(to, "*", "*")); len(left) > 0 {
			t.Errorf("%s: left %v behind", name, left)
		}
		if _, err := os.Stat(filepath.Join(root, "evil")); err == nil {
			t.Errorf("%s: wrote outside", name)
		}
	}
}

// The folders a restore attaches on the bundle's own word are read from a
// snapshot file before anything of it is unpacked.
func TestSnapshotFileSaysWhatItsBundleAttaches(t *testing.T) {
	root := t.TempDir()
	bundle := bundleAt(t, filepath.Join(root, "b"))
	manifest := `{"version":1,"goos":"linux","goarch":"arm64","mounts":[` +
		`{"type":"bind","guest_path":"/src","label":"/Users/me/src"},` +
		`{"type":"bind","guest_path":"/live","dynamic":true,"label":"/Users/me/.ssh"},` +
		`{"type":"rpcfs","guest_path":"/served","label":"/Users/me/served"}]}`
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "s"+SnapshotFileExt)
	if err := ExportSnapshot(context.Background(), file, SnapshotHead{Spec: Spec{Name: "a", Image: "alpine"}}, bundle, nil); err != nil {
		t.Fatal(err)
	}
	head, attaches, err := ReadSnapshotHead(file)
	if err != nil || !slices.Equal(attaches, []string{"/Users/me/.ssh", "/Users/me/served"}) {
		t.Fatalf("attaches = %v, %v", attaches, err)
	}
	// An import that was shown other folders than the bundle attaches is
	// of another file than the one that was read.
	to := filepath.Join(root, "to", "b")
	if err := ImportSnapshot(context.Background(), file, head, nil, to, nil, SnapshotNote{}); err == nil {
		t.Error("imported a bundle that attaches folders no one was shown")
	}
	if err := ImportSnapshot(context.Background(), file, head, attaches, to, nil, SnapshotNote{}); err != nil {
		t.Error(err)
	}
}

// A volume changed while it is written to a snapshot file fails the export.
func TestSnapshotExportOfAVolumeInUse(t *testing.T) {
	root := t.TempDir()
	bundle := bundleAt(t, filepath.Join(root, "b"))
	vol := filepath.Join(root, "v.ext4")
	if err := os.WriteFile(vol, []byte("ext4"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := &growAt{Context: context.Background(), file: vol}
	file := filepath.Join(root, "s"+SnapshotFileExt)
	err := ExportSnapshot(ctx, file, SnapshotHead{Spec: Spec{Name: "a", Image: "alpine"}}, bundle, map[string]string{"v": vol})
	if err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Errorf("export of a volume that grew meanwhile: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "s*")); len(left) > 0 {
		t.Errorf("a failed export left %v", left)
	}
}

// growAt is a context that appends to file each time it is asked whether
// it has ended, which a copy asks before every read.
type growAt struct {
	context.Context
	file string
}

func (g *growAt) Err() error {
	if f, err := os.OpenFile(g.file, os.O_APPEND|os.O_WRONLY, 0); err == nil {
		_, _ = f.WriteString("more")
		f.Close()
	}
	return nil
}
