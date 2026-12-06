package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// A snapshot file is as large as the memory and the volumes it holds, and
// is written and read for as long as that takes.
const snapshotFileTimeout = 2 * time.Hour

// snapshotSpec is the sandbox a snapshot restores as: what the app noted
// in its bundle when it was taken, or, of a bundle with no note, the
// sandbox as it is now.
func (m *Model) snapshotSpec(snap sandbox.Snapshot) (sandbox.Spec, bool) {
	if note, ok := sandbox.ReadSnapshotNote(snap.Dir); ok {
		return note.Spec, true
	}
	return m.spec(snap.SandboxID)
}

// SnapshotFileName is the name the app proposes for a snapshot's file.
func (m *Model) SnapshotFileName(snap sandbox.Snapshot) string {
	name := "snapshot"
	if spec, ok := m.snapshotSpec(snap); ok {
		name = spec.Name
	}
	return name + "-" + snap.Name + sandbox.SnapshotFileExt
}

// ExportSnapshot writes a snapshot as one file at dest, with the volumes
// its sandbox mounts as they are now: what another computer needs to
// restore it, the image apart.
func (m *Model) ExportSnapshot(snap sandbox.Snapshot, dest string) {
	spec, ok := m.snapshotSpec(snap)
	if !ok {
		m.toastError(tr("Cannot export"), errors.New(tr("the sandbox of this snapshot was deleted")))
		return
	}
	names := spec.Volumes()
	if len(names) > 0 && m.sup.State(snap.SandboxID).Status.Active() {
		m.toastError(tr("Cannot export"), errors.New(tr("stop %s first: its volumes are written with the snapshot, and it has them open", spec.Name)))
		return
	}
	if !strings.HasSuffix(dest, sandbox.SnapshotFileExt) {
		dest += sandbox.SnapshotFileExt
	}
	client := m.Client()
	toast := m.Toasts.Push(ui.Toast(tr("Exporting snapshot"), tr("Writing %s…", filepath.Base(dest))).Loading())
	var head sandbox.SnapshotHead
	m.asyncFor(snapshotFileTimeout, func(ctx context.Context) error {
		goos, goarch, platform, err := sandbox.BundleHost(snap.Dir)
		if err != nil {
			return err
		}
		head = sandbox.SnapshotHead{App: AppVersion, Name: snap.Name, Taken: snap.Time, GOOS: goos, GOARCH: goarch, Platform: platform, Spec: spec}
		volumes := map[string]string{}
		if len(names) > 0 {
			have, err := client.Volumes(ctx)
			if err != nil {
				return err
			}
			for _, name := range names {
				i := slices.IndexFunc(have, func(v rungv.Volume) bool { return v.Name == name })
				if i < 0 {
					return errors.New(tr("the volume %s is not here", name))
				}
				volumes[name] = have[i].Mountpoint
			}
		}
		if images, err := client.ImagesFull(ctx); err == nil {
			head.ImageDigest = imageDigest(images, spec.Image)
		}
		return sandbox.ExportSnapshot(ctx, dest, head, snap.Dir, volumes)
	}, func(err error) {
		if err != nil {
			m.Toasts.Update(toast, ui.Toast(tr("Could not export the snapshot"), err.Error()).Error())
			return
		}
		text := tr("It restores on %s/%s, on a CPU with the features the guest saw.", head.GOOS, head.GOARCH)
		if spec.UsesCPUProfile() {
			text = tr("It restores on %s/%s, on any CPU of the profile %s.", head.GOOS, head.GOARCH, spec.CPUProfile)
		}
		text += " " + tr("The file holds the sandbox's memory and its settings, environment values among them.")
		m.Toasts.Update(toast, ui.Toast(tr("Snapshot exported"), text).Success().Duration(10*time.Second).
			Action(tr("Reveal"), func() { m.Open(filepath.Dir(dest)) }))
	})
}

// imageDigest is the digest of the image ref names among images, "" when
// the app does not know it.
func imageDigest(images []rungv.Image, ref string) string {
	ref = strings.TrimSpace(ref)
	for _, img := range images {
		if r := img.Ref(); r == ref || r == ref+":latest" || strings.HasSuffix(ref, "/"+r) {
			return img.Digest
		}
	}
	return ""
}

var digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// byDigest is the reference that pulls the image ref names at digest.
func byDigest(ref, digest string) string {
	name := ref
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	return name + "@" + digest
}

// SnapshotImport is a snapshot file the user chose, read and checked,
// before it is imported.
type SnapshotImport struct {
	File    string
	Head    sandbox.SnapshotHead
	Name    string   // what the sandbox is called here
	Missing []string // host folders the sandbox mounts that are not here
}

// ReadSnapshotFile reads the snapshot file at file and checks that this
// computer can take it: that it was taken on this kind of computer, and
// that none of its volumes is here already.
func (m *Model) ReadSnapshotFile(file string) (SnapshotImport, error) {
	head, err := sandbox.ReadSnapshotHead(file)
	if err != nil {
		return SnapshotImport{}, err
	}
	if head.GOOS != runtime.GOOS || head.GOARCH != runtime.GOARCH {
		return SnapshotImport{}, errors.New(tr("This snapshot was taken on %s/%s, and restores only there: this computer is %s/%s.", head.GOOS, head.GOARCH, runtime.GOOS, runtime.GOARCH))
	}
	dir := m.volumeDir()
	if dir == "" && len(head.Volumes) > 0 {
		return SnapshotImport{}, errors.New(tr("The folder of the volumes is not known yet: wait for rungvx to answer."))
	}
	for _, v := range head.Volumes {
		if _, err := os.Stat(volumeImage(dir, v)); err == nil {
			return SnapshotImport{}, errors.New(tr("A volume called %s is here already, and the snapshot restores only over its own. Remove that volume first, if it is not needed.", v))
		}
	}
	imp := SnapshotImport{File: file, Head: head, Name: uniqueName(ggui.Peek(m.Specs), head.Spec.Name)}
	for _, p := range hostPaths(head.Spec) {
		if _, err := os.Stat(rungv.ExpandHome(p)); err != nil {
			imp.Missing = append(imp.Missing, p)
		}
	}
	return imp, nil
}

// hostPaths are the folders and files of the computer a sandbox mounts.
func hostPaths(spec sandbox.Spec) []string {
	var out []string
	if spec.Workspace != "" {
		out = append(out, spec.Workspace)
	}
	for _, mt := range spec.Mounts {
		if mt.Type == sandbox.MountBind || mt.HostBase() {
			out = append(out, mt.Source)
		}
	}
	return out
}

// volumeDir is where rungvx keeps named volumes, "" before it has said.
func (m *Model) volumeDir() string { return ggui.Peek(m.Engine).Info.VolumeDir }

// volumeImage is the file of a named volume in the volume folder dir, as
// rungvx names it.
func volumeImage(dir, name string) string { return filepath.Join(dir, name+".ext4") }

// AskImportSnapshot reads the snapshot file at file and, when this
// computer can take it, asks before importing it.
func (m *Model) AskImportSnapshot(file string) {
	imp, err := m.ReadSnapshotFile(file)
	if err != nil {
		m.toastError(tr("Cannot import the snapshot"), err)
		return
	}
	head := imp.Head
	text := tr("Makes the sandbox %s with its snapshot of %s (%s).", imp.Name, head.Taken.Local().Format(tr("Jan 2, 15:04:05")), formatBytes(head.Bytes))
	if len(head.Volumes) > 0 {
		text += " " + tr("Its volumes come with it: %s.", strings.Join(head.Volumes, ", "))
	}
	text += " " + tr("The image %s is pulled if it is not here.", head.Spec.Image)
	if !head.Spec.UsesCPUProfile() {
		text += "\n" + tr("It was taken with its own computer's CPU features, and restores only on a CPU that has them all.")
	}
	if len(imp.Missing) > 0 {
		text += "\n" + tr("It mounts folders that are not on this computer: %s. Make them, or change the sandbox's mounts, before restoring.", strings.Join(imp.Missing, ", "))
	}
	m.Confirm(tr("Import snapshot?"), text, tr("Import"), func() { m.ImportSnapshot(imp) })
}

// ImportSnapshot makes the sandbox of a snapshot file with its snapshot
// and its volumes, and pulls its image.
func (m *Model) ImportSnapshot(imp SnapshotImport) {
	head := imp.Head
	spec := head.Spec
	spec.ID, spec.Name, spec.CreatedAt, spec.AutoStart = sandbox.NewID(), imp.Name, time.Now(), false
	bundle := head.Name
	if bundle == "" || bundle != filepath.Base(bundle) || strings.HasPrefix(bundle, ".") {
		bundle = time.Now().Format("20060102-150405")
	}
	bundleDir := filepath.Join(m.sup.SnapshotRoot(spec.ID), bundle)
	volDir := m.volumeDir()
	client := m.Client()
	toast := m.Toasts.Push(ui.Toast(tr("Importing snapshot"), tr("Reading %s…", filepath.Base(imp.File))).Loading())
	var pullErr error
	m.asyncFor(snapshotFileTimeout, func(ctx context.Context) error {
		if err := sandbox.ImportSnapshot(ctx, imp.File, bundleDir, func(name string) string { return volumeImage(volDir, name) }); err != nil {
			return err
		}
		pullErr = pullSnapshotImage(ctx, client, spec.Image, head.ImageDigest)
		return nil
	}, func(err error) {
		if err != nil {
			m.Toasts.Update(toast, ui.Toast(tr("Could not import the snapshot"), err.Error()).Error())
			return
		}
		m.saveSpecs(append(slices.Clone(ggui.Peek(m.Specs)), spec))
		m.LoadSnapshots()
		m.LoadVolumes()
		m.LoadImages()
		if pullErr != nil {
			m.Toasts.Update(toast, ui.Toast(tr("Snapshot imported, without its image"),
				tr("%s could not be pulled, and the snapshot restores only over that image's layers: %s", spec.Image, pullErr.Error())).Warning().Duration(12*time.Second))
			return
		}
		m.Toasts.Update(toast, ui.Toast(tr("Snapshot imported"), tr("%s is made with its snapshot: restore it from the Snapshots page.", spec.Name)).Success())
	})
}

// pullSnapshotImage brings the layers a snapshot restores over: nothing
// when the image of digest is here, else the image by its name and, if
// that is another build by now, by its digest. With no digest known, the
// image by its name is the best there is.
func pullSnapshotImage(ctx context.Context, client *rungv.Client, ref, digest string) error {
	here := func() bool {
		images, err := client.ImagesFull(ctx)
		return err == nil && slices.ContainsFunc(images, func(i rungv.Image) bool { return i.Digest == digest })
	}
	known := digestRe.MatchString(digest)
	if known && here() {
		return nil
	}
	err := client.PullPlatform(ctx, ref, "", func(string) {})
	if !known || (err == nil && here()) {
		return err
	}
	return client.PullPlatform(ctx, byDigest(ref, digest), "", func(string) {})
}

// asyncFor is async with its own limit on how long work may take.
func (m *Model) asyncFor(limit time.Duration, work func(ctx context.Context) error, done func(error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		err := work(ctx)
		m.post(func() { done(err) })
	}()
}
