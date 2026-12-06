package sandbox

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A snapshot leaves the computer as one file: a gzip-compressed tar of a
// head that says what it is, the files of the checkpoint bundle, and the
// images of the named volumes the sandbox mounts. rungvx restores a bundle
// only beside volumes that are as they were when it was taken, so the
// volumes travel with it.
const (
	// SnapshotFileExt is the extension of a snapshot written as one file.
	SnapshotFileExt = ".gvxsnap"

	snapshotFileFormat = 1
	snapshotHeadName   = "snapshot.json"
	snapshotBundleDir  = "bundle/"
	snapshotVolumeDir  = "volumes/"
	volumeImageExt     = ".ext4"

	// snapshotNoteName is the file the app keeps in a bundle beside
	// rungvx's own, which rungvx leaves alone.
	snapshotNoteName = "desktop.json"
)

// SnapshotNote is what the app notes in a bundle when it is taken: the
// sandbox as it was then, which is what the bundle restores as.
type SnapshotNote struct {
	Spec Spec `json:"spec"`
}

// WriteSnapshotNote notes spec in the bundle at dir.
func WriteSnapshotNote(dir string, spec Spec) error {
	data, err := json.MarshalIndent(SnapshotNote{Spec: spec}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, snapshotNoteName), data, 0o600)
}

// ReadSnapshotNote reads what the app noted in the bundle at dir; ok is
// false of a bundle with no note, as one taken before the app wrote them.
func ReadSnapshotNote(dir string) (note SnapshotNote, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, snapshotNoteName))
	if err != nil || json.Unmarshal(data, &note) != nil || note.Spec.Image == "" {
		return SnapshotNote{}, false
	}
	return note, true
}

// SnapshotHead says what a snapshot file holds, and where it restores.
type SnapshotHead struct {
	Format   int       `json:"format"`
	App      string    `json:"app,omitempty"` // the version of the app that wrote the file
	Exported time.Time `json:"exported"`
	Name     string    `json:"name"`  // the bundle's name
	Taken    time.Time `json:"taken"` // when the snapshot was taken
	// GOOS, GOARCH and Platform are where the bundle was taken, from its
	// manifest: rungvx restores it only on the same.
	GOOS     string `json:"goos"`
	GOARCH   string `json:"goarch"`
	Platform string `json:"platform,omitempty"`
	// ImageDigest is the digest of the image the sandbox ran, when the
	// app knew it: the bundle restores over that image's layers only.
	ImageDigest string   `json:"imageDigest,omitempty"`
	Spec        Spec     `json:"spec"`
	Volumes     []string `json:"volumes,omitempty"`
	Bytes       int64    `json:"bytes"` // what the bundle and the volumes take, unpacked
}

// BundleHost reads from the manifest of the bundle at dir where it was
// taken, which is the only place rungvx restores it.
func BundleHost(dir string) (goos, goarch, platform string, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return "", "", "", err
	}
	var m struct {
		GOOS     string `json:"goos"`
		GOARCH   string `json:"goarch"`
		Platform string `json:"platform"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", "", "", fmt.Errorf("the snapshot's manifest does not read: %w", err)
	}
	return m.GOOS, m.GOARCH, m.Platform, nil
}

// ExportSnapshot writes the bundle at bundleDir and the volume images in
// volumes, name to file, as one snapshot file at dest. head's Format,
// Exported, Volumes and Bytes are filled in here. Nothing is left at dest
// when it fails.
func ExportSnapshot(ctx context.Context, dest string, head SnapshotHead, bundleDir string, volumes map[string]string) (err error) {
	type entry struct {
		name, file string
		size       int64
	}
	var entries []entry
	files, err := os.ReadDir(bundleDir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if info, err := f.Info(); err == nil && info.Mode().IsRegular() && f.Name() != snapshotNoteName {
			entries = append(entries, entry{snapshotBundleDir + f.Name(), filepath.Join(bundleDir, f.Name()), info.Size()})
		}
	}
	head.Volumes = nil
	for name, file := range volumes {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("the volume %s is not one image file, and cannot be exported", name)
		}
		head.Volumes = append(head.Volumes, name)
		entries = append(entries, entry{snapshotVolumeDir + name + volumeImageExt, file, info.Size()})
	}
	slices.Sort(head.Volumes)
	head.Format, head.Exported, head.Bytes = snapshotFileFormat, time.Now().UTC().Truncate(time.Second), 0
	for _, e := range entries {
		head.Bytes += e.size
	}
	headData, err := json.MarshalIndent(head, "", "  ")
	if err != nil {
		return err
	}

	part := dest + ".part"
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(part, dest)
		}
		if err != nil {
			_ = os.Remove(part)
		}
	}()
	zw, _ := gzip.NewWriterLevel(out, gzip.BestSpeed)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: snapshotHeadName, Mode: 0o600, Size: int64(len(headData)), ModTime: head.Exported}); err != nil {
		return err
	}
	if _, err := tw.Write(headData); err != nil {
		return err
	}
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o600, Size: e.size, ModTime: head.Exported}); err != nil {
			return err
		}
		in, err := os.Open(e.file)
		if err != nil {
			return err
		}
		// A file that grew since it was measured is cut to its measure,
		// and one that shrank fails the entry: neither is a snapshot.
		_, err = io.Copy(tw, ctxReader{ctx, io.LimitReader(in, e.size)})
		in.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// ReadSnapshotHead reads what the snapshot file at file holds.
func ReadSnapshotHead(file string) (SnapshotHead, error) {
	in, err := os.Open(file)
	if err != nil {
		return SnapshotHead{}, err
	}
	defer in.Close()
	tr, err := snapshotReader(in)
	if err != nil {
		return SnapshotHead{}, err
	}
	return readSnapshotHead(tr)
}

func snapshotReader(in io.Reader) (*tar.Reader, error) {
	zr, err := gzip.NewReader(in)
	if err != nil {
		return nil, errNotSnapshot
	}
	return tar.NewReader(zr), nil
}

var errNotSnapshot = errors.New("this is not a snapshot file of GVX Desktop")

// readSnapshotHead reads the head, which is the file's first entry.
func readSnapshotHead(tr *tar.Reader) (SnapshotHead, error) {
	var head SnapshotHead
	h, err := tr.Next()
	if err != nil || h.Name != snapshotHeadName || h.Size > 4<<20 {
		return head, errNotSnapshot
	}
	if err := json.NewDecoder(tr).Decode(&head); err != nil || head.Format < 1 {
		return head, errNotSnapshot
	}
	if head.Format > snapshotFileFormat {
		return head, errors.New("this snapshot file was written by a newer GVX Desktop: update the app to import it")
	}
	if head.Spec.Image == "" {
		return head, errNotSnapshot
	}
	for _, v := range head.Volumes {
		if !volumeRe.MatchString(v) {
			return head, errNotSnapshot
		}
	}
	return head, nil
}

// ImportSnapshot unpacks the snapshot file at file: its bundle into
// bundleDir, which it makes, and each volume image to the path volumePath
// gives for its name, where nothing may be yet. What it wrote is taken
// away again when it fails.
func ImportSnapshot(ctx context.Context, file, bundleDir string, volumePath func(name string) string) (err error) {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	tr, err := snapshotReader(in)
	if err != nil {
		return err
	}
	head, err := readSnapshotHead(tr)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(bundleDir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(bundleDir, 0o700); err != nil {
		return err
	}
	wrote := []string{}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(bundleDir)
			for _, f := range wrote {
				_ = os.Remove(f)
			}
		}
	}()
	got := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the snapshot file is damaged: %w", err)
		}
		var dest string
		switch name := path.Clean(h.Name); {
		case h.Typeflag != tar.TypeReg:
			return errNotSnapshot
		case strings.HasPrefix(name, snapshotBundleDir):
			base := strings.TrimPrefix(name, snapshotBundleDir)
			if base == "" || base != filepath.Base(base) || strings.HasPrefix(base, ".") || base == snapshotNoteName {
				return errNotSnapshot
			}
			dest = filepath.Join(bundleDir, base)
		case strings.HasPrefix(name, snapshotVolumeDir) && strings.HasSuffix(name, volumeImageExt):
			vol := strings.TrimSuffix(strings.TrimPrefix(name, snapshotVolumeDir), volumeImageExt)
			if !slices.Contains(head.Volumes, vol) || got[vol] {
				return errNotSnapshot
			}
			got[vol] = true
			dest = volumePath(vol)
			if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				return err
			}
		default:
			return errNotSnapshot
		}
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		wrote = append(wrote, dest)
		_, err = io.Copy(out, ctxReader{ctx, tr})
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	if len(got) != len(head.Volumes) || !bundleComplete(bundleDir) {
		return errors.New("the snapshot file is damaged: it ends before its last part")
	}
	return WriteSnapshotNote(bundleDir, head.Spec)
}

// ctxReader reads from r until ctx ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
