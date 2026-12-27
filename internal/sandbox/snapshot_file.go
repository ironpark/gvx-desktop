package sandbox

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	snapshotManifest   = snapshotBundleDir + "manifest.json"
	snapshotVolumeDir  = "volumes/"
	volumeImageExt     = ".ext4"

	// snapshotNoteName is the file the app keeps in a bundle beside
	// rungvx's own, which rungvx leaves alone.
	snapshotNoteName = "desktop.json"
)

// SnapshotNote is what the app notes in a bundle when it is taken: the
// sandbox as it was then, which is what the bundle leaves the computer as.
// A restore runs the sandbox as it is by then, under the name noted.
type SnapshotNote struct {
	Spec Spec `json:"spec"`
	// Name is what rungvx ran the sandbox as when the bundle was taken,
	// when that is not Spec.Name: rungvx keeps the bundle's host mounts
	// by it, and restores the bundle under no other.
	Name string `json:"name,omitempty"`
	// ImageDigest is the digest of the image the sandbox ran, when the
	// app knew it: the bundle restores over that image's layers only.
	ImageDigest string `json:"imageDigest,omitempty"`
	// Rungvx is the version of the rungvx that ran the sandbox, and so
	// wrote the bundle, "" when not known. Another version restores the
	// bundle only when its saved state has the same types.
	Rungvx string `json:"rungvx,omitempty"`
}

// versionRe is what a version of rungvx looks like, "(devel)" included. A
// note and a head may be someone else's, and theirs is shown.
var versionRe = regexp.MustCompile(`^[0-9A-Za-z.+()-]{1,64}$`)

func versionOrNone(v string) string {
	if versionRe.MatchString(v) {
		return v
	}
	return ""
}

// RunName is the name rungvx restores the bundle under.
func (n SnapshotNote) RunName() string {
	if nameRe.MatchString(n.Name) {
		return n.Name
	}
	return n.Spec.Name
}

// WriteSnapshotNote writes note in the bundle at dir.
func WriteSnapshotNote(dir string, note SnapshotNote) error {
	data, err := json.MarshalIndent(note, "", "  ")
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
	note.Rungvx = versionOrNone(note.Rungvx)
	return note, true
}

// SnapshotHead says what a snapshot file holds, and where it restores.
type SnapshotHead struct {
	Format   int       `json:"format"`
	App      string    `json:"app,omitempty"` // the version of the app that wrote the file
	Exported time.Time `json:"exported"`
	Name     string    `json:"name"`  // the bundle's name
	Taken    time.Time `json:"taken"` // when the snapshot was taken
	// RunName is what rungvx ran the sandbox as when the bundle was taken,
	// the only name the bundle restores under. Empty is Spec.Name.
	RunName string `json:"runName,omitempty"`
	// GOOS, GOARCH and Platform are where the bundle was taken, from its
	// manifest: rungvx restores it only on the same.
	GOOS     string `json:"goos"`
	GOARCH   string `json:"goarch"`
	Platform string `json:"platform,omitempty"`
	// ImageDigest is the digest of the image the sandbox ran, when the
	// app knew it: the bundle restores over that image's layers only.
	ImageDigest string `json:"imageDigest,omitempty"`
	// Rungvx is the version of the rungvx that wrote the bundle, "" when
	// not known.
	Rungvx  string   `json:"rungvx,omitempty"`
	Spec    Spec     `json:"spec"`
	Volumes []string `json:"volumes,omitempty"`
	Bytes   int64    `json:"bytes"` // what the bundle and the volumes take, unpacked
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
		// What a file manager leaves in a folder it showed is no part of
		// the bundle, and an import refuses it.
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() || f.Name() == snapshotNoteName || strings.HasPrefix(f.Name(), ".") {
			continue
		}
		if !nameRe.MatchString(f.Name()) {
			return fmt.Errorf("the snapshot holds a file that cannot be exported: %s", f.Name())
		}
		entries = append(entries, entry{snapshotBundleDir + f.Name(), filepath.Join(bundleDir, f.Name()), info.Size()})
	}
	// The manifest goes first, so that a reader knows what the bundle
	// reaches of a computer before it unpacks anything.
	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Compare(b2i(a.name != snapshotManifest), b2i(b.name != snapshotManifest))
	})
	if len(entries) == 0 || entries[0].name != snapshotManifest {
		return errors.New("the snapshot has no manifest, and cannot be exported")
	}
	if len(entries) > snapshotMaxBundleFiles {
		return fmt.Errorf("the snapshot holds more files than a snapshot file takes (%d)", snapshotMaxBundleFiles)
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

	// A file of its own beside dest, which no other export writes and
	// which was no one's before.
	out, err := os.CreateTemp(filepath.Dir(dest), filepath.Base(dest)+".*.part")
	if err != nil {
		return err
	}
	part := out.Name()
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
		// A file that is another size by the time it is read was written
		// meanwhile, and what was copied of it is no snapshot.
		n, err := io.Copy(tw, ctxReader{ctx, io.LimitReader(in, e.size)})
		if info, serr := in.Stat(); err == nil && (serr != nil || n != e.size || info.Size() != e.size) {
			err = fmt.Errorf("%s changed while it was written: nothing may use the sandbox's volumes during an export", filepath.Base(e.file))
		}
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

// ReadSnapshotHead reads what the snapshot file at file holds, and the
// host paths a restore of its bundle attaches by itself (BundleAttaches).
func ReadSnapshotHead(file string) (head SnapshotHead, attaches []string, err error) {
	in, err := os.Open(file)
	if err != nil {
		return SnapshotHead{}, nil, err
	}
	defer in.Close()
	tr, _, err := snapshotReader(in)
	if err != nil {
		return SnapshotHead{}, nil, err
	}
	if head, err = readSnapshotHead(tr); err != nil {
		return SnapshotHead{}, nil, err
	}
	// The manifest is the entry after the head.
	h, err := tr.Next()
	if err != nil || path.Clean(h.Name) != snapshotManifest || h.Typeflag != tar.TypeReg || h.Size > maxRestoreManifestBytes {
		return SnapshotHead{}, nil, errNotSnapshot
	}
	data, err := io.ReadAll(tr)
	if err != nil {
		return SnapshotHead{}, nil, errNotSnapshot
	}
	head.Rungvx = versionOrNone(head.Rungvx)
	return head, manifestAttaches(data), nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func snapshotReader(in io.Reader) (*tar.Reader, *gzip.Reader, error) {
	zr, err := gzip.NewReader(in)
	if err != nil {
		return nil, nil, errNotSnapshot
	}
	return tar.NewReader(zr), zr, nil
}

// snapshotMaxBundleFiles is more files than a bundle of rungvx's holds,
// which are four in v0.34: a file with more is not a snapshot.
const snapshotMaxBundleFiles = 64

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
	if head.Spec.Image == "" || head.Bytes < 0 || (head.RunName != "" && !nameRe.MatchString(head.RunName)) {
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
// gives for its name, where nothing may be yet, and writes note in the
// bundle. The file must still be the one ReadSnapshotHead read want and
// attaches of, and hold what its head says and no more: a file from
// someone else is believed in nothing. What was written is taken away
// again when it fails.
func ImportSnapshot(ctx context.Context, file string, want SnapshotHead, attaches []string, bundleDir string, volumePath func(name string) string, note SnapshotNote) (err error) {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	tr, zr, err := snapshotReader(in)
	if err != nil {
		return err
	}
	head, err := readSnapshotHead(tr)
	if err != nil {
		return err
	}
	if a, _ := json.Marshal(head); !slices.Equal(a, mustJSON(want)) {
		return errors.New("the snapshot file changed since it was read: choose it again")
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
			_ = os.Remove(filepath.Dir(bundleDir)) // when the bundle was all it held
			for _, f := range wrote {
				_ = os.Remove(f)
			}
		}
	}()
	errTooMuch := errors.New("the snapshot file holds more than it says, and is not imported")
	left := head.Bytes // what the file may still unpack to
	got := map[string]bool{}
	bundled := 0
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
			if !nameRe.MatchString(base) || base == snapshotNoteName {
				return errNotSnapshot
			}
			if bundled++; bundled > snapshotMaxBundleFiles {
				return errTooMuch
			}
			if (bundled == 1) != (name == snapshotManifest) || (bundled == 1 && len(got) > 0) {
				return errNotSnapshot // the manifest is first, and there is one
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
		if h.Size < 0 || h.Size > left {
			return errTooMuch
		}
		left -= h.Size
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
	// The end of the compressed stream is where its checksum is, which
	// says whether what was unpacked is what was packed.
	if _, err := io.Copy(io.Discard, ctxReader{ctx, zr}); err != nil {
		return fmt.Errorf("the snapshot file is damaged: %w", err)
	}
	if len(got) != len(head.Volumes) {
		return errors.New("the snapshot file is damaged: it ends before its last part")
	}
	if !bundleComplete(bundleDir) {
		return errors.New("the snapshot file is not whole: it has no manifest")
	}
	if !slices.Equal(BundleAttaches(bundleDir), attaches) {
		return errors.New("the snapshot file changed since it was read: choose it again")
	}
	// The manifest is the newest of an import, as it is of a snapshot: a
	// volume written later than it is one the bundle no longer restores over.
	now := time.Now()
	_ = os.Chtimes(filepath.Join(bundleDir, "manifest.json"), now, now)
	return WriteSnapshotNote(bundleDir, note)
}

func mustJSON(v any) []byte {
	data, _ := json.Marshal(v)
	return data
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
