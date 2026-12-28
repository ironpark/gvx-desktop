package rungv

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ImageStoreDir is where the app keeps the images on goos when the settings
// name no layer cache directory, or "" to leave them at rungv's default.
//
// rungv's default on macOS is in ~/Library/Caches, which cleaning tools empty
// and macOS may when the disk runs low. An image that a registry has can be
// downloaded again; one that was built here is lost, and so are the
// containers made with it. The folder is beside rungv's own volumes.
func ImageStoreDir(goos, home string) string {
	if goos != "darwin" || home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "gvx", "layers")
}

// KeepImages moves the images of c, whose rungv info is info, out of the
// cache folder to store, and points c there. It changes nothing when c has a
// layer cache directory of its own, when rungv's default is not in a cache
// folder, or when rungv cannot keep the volumes where they are meanwhile
// (before v0.24). It returns the info of c as it is now.
//
// Call it before anything runs from c.
func (c *Client) KeepImages(ctx context.Context, goos, home, store string, info Info) (Info, error) {
	if store == "" || c.CacheDir != "" || !CacheVolumeDir(goos, home, info.LayerCacheDir) || !c.HasRunFlag(ctx, "volume-dir") {
		return info, nil
	}
	volumes := c.VolumeDir
	if volumes == "" {
		if CacheVolumeDir(goos, home, info.VolumeDir) {
			// A rungv before v0.24 left the volumes in the cache folder too.
			// Listing them is what makes this one move them; naming their
			// folder, as below, would keep it from that for good.
			if _, err := c.Volumes(ctx); err != nil {
				return info, fmt.Errorf("move the volumes out of the cache folder: %w", err)
			}
			var err error
			if info, err = c.Info(ctx); err != nil {
				return info, err
			}
		}
		// With -cache-dir alone, rungv would look for the volumes in there.
		if volumes = info.VolumeDir; volumes == "" {
			return info, errors.New("the volume directory is unknown")
		}
	}
	if err := moveImageStore(info.LayerCacheDir, store); err != nil {
		return info, err
	}
	excludeFromBackup(store)
	kept := *c
	kept.CacheDir, kept.VolumeDir = store, volumes
	now, err := kept.Info(ctx)
	if err != nil {
		return info, err
	}
	*c = kept
	return now, nil
}

// moveImageStore moves the layer cache at from to store and leaves a link at
// from, so a rungv run from a terminal finds the same images, as gvx itself
// did when it moved the volumes. What empties the cache folder then removes
// the link and not the images; the next call makes the link again, and takes
// in what a rungv cached at from in the meantime.
//
// An error means that store cannot be used. When only the link fails, the
// images are safe and the error is logged.
func moveImageStore(from, store string) error {
	st, err := os.Lstat(from)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(store, 0o755); err != nil {
			return err
		}
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		// store may be gone while the link is not.
		if to, err := os.Readlink(from); err == nil && filepath.Clean(to) == filepath.Clean(store) {
			return os.MkdirAll(store, 0o755)
		}
		return fmt.Errorf("%s is a link to another folder", from) // someone moved it on purpose
	case !st.IsDir():
		return fmt.Errorf("%s is not a folder", from)
	default:
		if _, err := os.Lstat(store); errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(store), 0o755); err != nil {
				return err
			}
			// One rename: a crash leaves the images at one place or the other.
			if err := os.Rename(from, store); err != nil {
				return err
			}
			break
		}
		if err := os.MkdirAll(store, 0o755); err != nil {
			return err
		}
		if err := mergeImageStore(from, store); err != nil {
			log.Printf("rungvx: take the images of %s into %s: %v", from, store, err)
			return nil // the next start tries again
		}
	}
	if err := os.MkdirAll(filepath.Dir(from), 0o755); err != nil {
		log.Printf("rungvx: %v", err)
		return nil
	}
	if err := os.Symlink(store, from); err != nil {
		log.Printf("rungvx: link the layer cache: %v", err)
	}
	return nil
}

// mergeImageStore moves the files of the layer cache at from into store and
// removes from. It fails, with from still there, when files are left that it
// does not know what to do with, such as a download on its way.
func mergeImageStore(from, store string) error {
	var files []string
	var dirs []string
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
		} else {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// What refers to a file comes after it: the layers, then the records of
	// the images, then the tags.
	rank := func(name string) int {
		switch base := filepath.Base(name); {
		case strings.HasPrefix(base, "tag-"):
			return 2
		case strings.HasPrefix(base, "image-"):
			return 1
		}
		return 0
	}
	slices.SortStableFunc(files, func(a, b string) int { return rank(a) - rank(b) })

	moved := map[string]bool{}
	for _, name := range files {
		src, dst := filepath.Join(from, name), filepath.Join(store, name)
		st, err := os.Lstat(src)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".tmp") {
			if time.Since(st.ModTime()) < 24*time.Hour {
				continue // a download on its way; from stays
			}
			if err := os.Remove(src); err != nil {
				return err
			}
			continue
		}
		have, err := os.Lstat(dst)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		take := err != nil
		if !take && rank(name) > 0 {
			take = st.ModTime().After(have.ModTime())
		}
		// The checksum and identity files of a layer go with that layer: they
		// sort right after it, as they are its name and more.
		for _, ext := range []string{".sum", ".id"} {
			if layer, ok := strings.CutSuffix(name, ext); ok {
				if _, err := os.Lstat(filepath.Join(store, layer)); err == nil {
					take = moved[layer]
				}
			}
		}
		if !take {
			if err := os.Remove(src); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		moved[name] = true
	}
	for _, dir := range slices.Backward(dirs) {
		if err := os.Remove(filepath.Join(from, dir)); err != nil {
			return err
		}
	}
	return nil
}
