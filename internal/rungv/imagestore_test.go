package rungv

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func wantFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
}

func wantLink(t *testing.T, from, store string) {
	t.Helper()
	if to, err := os.Readlink(from); err != nil || to != store {
		t.Errorf("link = %q (%v), want %s", to, err, store)
	}
}

func skipWithoutLinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the images of Windows stay where they are")
	}
}

func TestMoveImageStore(t *testing.T) {
	skipWithoutLinks(t)
	home := t.TempDir()
	from, store := filepath.Join(home, "Caches", "gvx", "layers"), filepath.Join(home, "Support", "gvx", "layers")
	files := map[string]string{"aa.f.erofs": "layer", "aa.f.erofs.sum": "s", "image-1.json": "i", "tag-1.json": "t", "blobs/sha256/bb": "b"}
	writeFiles(t, from, files)
	for range 2 { // a second call finds it done
		if err := moveImageStore(from, store); err != nil {
			t.Fatal(err)
		}
		wantFiles(t, store, files)
		wantFiles(t, from, files) // a rungv from a terminal
		wantLink(t, from, store)
	}

	// A cleaner removes the folder in the cache: the link goes, the images stay.
	if err := os.RemoveAll(filepath.Dir(from)); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, store, files)
	if err := moveImageStore(from, store); err != nil {
		t.Fatal(err)
	}
	wantLink(t, from, store)
	wantFiles(t, from, files)
}

// A rungv from a terminal made a cache of its own after a cleaner removed the
// link: its images join the others.
func TestMoveImageStoreMerges(t *testing.T) {
	skipWithoutLinks(t)
	home := t.TempDir()
	from, store := filepath.Join(home, "from"), filepath.Join(home, "store")
	writeFiles(t, store, map[string]string{
		"aa.f.erofs": "old", "aa.f.erofs.sum": "old-sum", "aa.f.erofs.id": "old-id",
		"cc.f.erofs.sum": "stale", "tag-1.json": "old", "tag-2.json": "kept"})
	writeFiles(t, from, map[string]string{
		"aa.f.erofs": "new", "aa.f.erofs.sum": "new-sum", "aa.f.erofs.id": "new-id",
		"bb.f.erofs": "b", "bb.f.erofs.sum": "b-sum",
		"cc.f.erofs": "c", "cc.f.erofs.sum": "c-sum",
		"tag-1.json": "new", "tag-2.json": "older", "tag-3.json": "3", "stale.tmp": "x"})
	past, future := time.Now().Add(-48*time.Hour), time.Now().Add(time.Hour)
	for name, at := range map[string]time.Time{"tag-1.json": future, "tag-2.json": past, "stale.tmp": past} {
		if err := os.Chtimes(filepath.Join(from, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := moveImageStore(from, store); err != nil {
		t.Fatal(err)
	}
	wantLink(t, from, store)
	wantFiles(t, store, map[string]string{
		"aa.f.erofs": "old", "aa.f.erofs.sum": "old-sum", "aa.f.erofs.id": "old-id", // a layer keeps its own checksum
		"bb.f.erofs": "b", "bb.f.erofs.sum": "b-sum",
		"cc.f.erofs": "c", "cc.f.erofs.sum": "c-sum",
		"tag-1.json": "new", "tag-2.json": "kept", "tag-3.json": "3"})
	if _, err := os.Stat(filepath.Join(store, "stale.tmp")); err == nil {
		t.Error("a leftover of a download was kept")
	}
}

func TestMoveImageStoreLeavesDownloads(t *testing.T) {
	skipWithoutLinks(t)
	home := t.TempDir()
	from, store := filepath.Join(home, "from"), filepath.Join(home, "store")
	writeFiles(t, store, map[string]string{"aa": "a"})
	writeFiles(t, from, map[string]string{"bb": "b", "123.tmp": "half"})
	if err := moveImageStore(from, store); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, store, map[string]string{"aa": "a", "bb": "b"})
	wantFiles(t, from, map[string]string{"123.tmp": "half"})
}

// Whoever moved the cache with a link of their own keeps it there.
func TestMoveImageStoreRespectsOwnLink(t *testing.T) {
	skipWithoutLinks(t)
	home := t.TempDir()
	from, store, disk := filepath.Join(home, "from"), filepath.Join(home, "store"), filepath.Join(home, "disk")
	writeFiles(t, disk, map[string]string{"aa": "a"})
	if err := os.Symlink(disk, from); err != nil {
		t.Fatal(err)
	}
	if err := moveImageStore(from, store); err == nil {
		t.Error("no error")
	}
	wantLink(t, from, disk)
	if _, err := os.Stat(store); err == nil {
		t.Error("store was made")
	}
}

// stubRungv is a rungv whose info says what its flags do to the folders, and
// which moves the volumes out of the cache when it lists them, as gvx does.
func stubRungv(t *testing.T, home string, volumeFlag bool) *Client {
	t.Helper()
	bin := filepath.Join(home, "rungvx")
	flag := ""
	if volumeFlag {
		flag = "  -volume-dir string"
	}
	script := `#!/bin/sh
home="` + home + `"
[ "$1" = run ] && { echo "Usage:"; echo "` + flag + `"; exit 2; }
cmd=$1; [ "$cmd" = volume ] && shift; shift
cache="$home/Library/Caches/gvx/layers"; vols="$home/Library/Application Support/gvx/volumes"
[ -d "$home/Library/Caches/gvx/volumes" ] && vols="$home/Library/Caches/gvx/volumes"
if [ "$cmd" = volume ] && [ -d "$home/Library/Caches/gvx/volumes" ] && [ "$1" != -cache-dir ]; then
  mkdir -p "$home/Library/Application Support/gvx"
  mv "$home/Library/Caches/gvx/volumes" "$home/Library/Application Support/gvx/volumes"
fi
while [ $# -gt 0 ]; do case "$1" in
  -cache-dir) cache=$2; vols="$2/volumes"; shift 2;;
  -volume-dir) vols=$2; shift 2;;
  *) shift;; esac; done
[ "$cmd" = info ] && printf '{"OS":"darwin","LayerCacheDir":"%s","VolumeDir":"%s"}\n' "$cache" "$vols"
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ForgetFeatures(bin) })
	return &Client{Path: bin}
}

func TestKeepImages(t *testing.T) {
	skipWithoutLinks(t)
	for _, tc := range []struct {
		name       string
		goos       string
		old        bool   // a rungv without -volume-dir
		cacheDir   string // the setting
		volumeDir  string // the setting
		oldVolumes bool   // the volumes are still in the cache folder
		kept       bool
	}{
		{name: "default", goos: "darwin", kept: true},
		{name: "volume setting", goos: "darwin", volumeDir: "/data/vols", kept: true},
		{name: "volumes in the cache", goos: "darwin", oldVolumes: true, kept: true},
		{name: "cache setting", goos: "darwin", cacheDir: "/data/cache"},
		{name: "old rungv", goos: "darwin", old: true},
		{name: "linux", goos: "linux"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			c := stubRungv(t, home, !tc.old)
			c.CacheDir, c.VolumeDir = tc.cacheDir, tc.volumeDir
			from := filepath.Join(home, "Library", "Caches", "gvx", "layers")
			writeFiles(t, from, map[string]string{"aa": "a"})
			if tc.oldVolumes {
				writeFiles(t, filepath.Join(home, "Library", "Caches", "gvx", "volumes"), map[string]string{"db/disk": "data"})
			}
			before := *c
			info, err := c.Info(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			store := ImageStoreDir("darwin", home)
			now, err := c.KeepImages(context.Background(), tc.goos, home, store, info)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.kept {
				if *c != before || now.LayerCacheDir != info.LayerCacheDir {
					t.Errorf("client %+v, info %+v", c, now)
				}
				wantFiles(t, from, map[string]string{"aa": "a"})
				if _, err := os.Lstat(store); err == nil {
					t.Error("store was made")
				}
				return
			}
			vols := tc.volumeDir
			if vols == "" {
				vols = filepath.Join(home, "Library", "Application Support", "gvx", "volumes")
			}
			if c.CacheDir != store || now.LayerCacheDir != store || c.VolumeDir != vols || now.VolumeDir != vols {
				t.Errorf("client %+v, info %+v; want %s and %s", c, now, store, vols)
			}
			wantFiles(t, store, map[string]string{"aa": "a"})
			wantLink(t, from, store)
			if tc.oldVolumes {
				wantFiles(t, vols, map[string]string{"db/disk": "data"})
			}
			if args := strings.Join(c.Command(context.Background(), "run", "alpine").Args, " "); !strings.Contains(args, "-cache-dir "+store) || !strings.Contains(args, "-volume-dir "+vols) {
				t.Errorf("run args: %s", args)
			}
		})
	}
}
