package ui

import (
	"cmp"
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

// volumeSlack is how much later than its bundle's manifest a volume may
// have been written and still be as the snapshot left it: a snapshot that
// stops the sandbox closes its volumes as it writes the manifest.
const volumeSlack = 3 * time.Second

// snapshotNote is what a snapshot leaves the computer as: what the app
// noted in its bundle when it was taken, or, of a bundle with no note, the
// sandbox as it is now.
func (m *Model) snapshotNote(snap sandbox.Snapshot) (sandbox.SnapshotNote, bool) {
	if note, ok := sandbox.ReadSnapshotNote(snap.Dir); ok {
		return note, true
	}
	spec, ok := m.spec(snap.SandboxID)
	return sandbox.SnapshotNote{Spec: spec}, ok
}

// snapshotOwner is what the sandbox of a snapshot is called now, which is
// what its note says only until the sandbox is renamed.
func (m *Model) snapshotOwner(snap sandbox.Snapshot, note sandbox.SnapshotNote) string {
	if spec, ok := m.spec(snap.SandboxID); ok {
		return spec.Name
	}
	return note.Spec.Name
}

// otherRungvx reports whether taken, the version of rungvx that wrote a
// snapshot, is known to be another than the one a restore would run now.
func (m *Model) otherRungvx(taken string) (now string, other bool) {
	if taken == "" {
		return "", false
	}
	now = m.Client().BinaryVersion(context.Background())
	return now, now != "" && now != taken
}

// SnapshotFileName is the name the app proposes for a snapshot's file.
func (m *Model) SnapshotFileName(snap sandbox.Snapshot) string {
	name := "snapshot"
	if note, ok := m.snapshotNote(snap); ok {
		name = m.snapshotOwner(snap, note)
	}
	return name + "-" + snap.Name + sandbox.SnapshotFileExt
}

// ExportSnapshot writes a snapshot as one file at dest, with the volumes
// its sandbox mounts: what another computer needs to restore it, the image
// apart. The volumes must be as the snapshot left them, and are kept from
// every sandbox while they are copied.
func (m *Model) ExportSnapshot(u ggui.UI, snap sandbox.Snapshot, dest string) {
	note, ok := m.snapshotNote(snap)
	if !ok {
		m.toastError(u, tr("Cannot export"), errors.New(tr("the sandbox of this snapshot was deleted")))
		return
	}
	spec := note.Spec
	spec.Name = m.snapshotOwner(snap, note)
	names := spec.Volumes()
	if len(names) > 0 && m.sup.State(snap.SandboxID).Status.Active() {
		m.toastError(u, tr("Cannot export"), errors.New(tr("stop %s first: its volumes are written with the snapshot, and it has them open", spec.Name)))
		return
	}
	release, err := m.sup.HoldVolumes(names)
	if err != nil {
		m.toastError(u, tr("Cannot export"), err)
		return
	}
	if !strings.HasSuffix(dest, sandbox.SnapshotFileExt) {
		// The file dialog asked about the name as it was given, not this one.
		dest += sandbox.SnapshotFileExt
		if _, err := os.Lstat(dest); err == nil {
			release()
			m.toastError(u, tr("Cannot export"), errors.New(tr("%s is there already", filepath.Base(dest))))
			return
		}
	}
	client := m.Client()
	toast := m.Toasts.Push(u, ui.Toast(tr("Exporting snapshot"), tr("Writing %s…", filepath.Base(dest))).Loading())
	var head sandbox.SnapshotHead
	m.asyncFor(snapshotFileTimeout, func(ctx context.Context) error {
		goos, goarch, platform, err := sandbox.BundleHost(snap.Dir)
		if err != nil {
			return err
		}
		head = sandbox.SnapshotHead{App: AppVersion, Name: snap.Name, Taken: snap.Time, GOOS: goos, GOARCH: goarch, Platform: platform,
			Spec: spec, RunName: note.RunName(), ImageDigest: note.ImageDigest, Rungvx: note.Rungvx}
		volumes := map[string]string{}
		if len(names) > 0 {
			have, err := client.Volumes(ctx)
			if err != nil {
				return err
			}
			taken, err := os.Stat(filepath.Join(snap.Dir, "manifest.json"))
			if err != nil {
				return err
			}
			for _, name := range names {
				i := slices.IndexFunc(have, func(v rungv.Volume) bool { return v.Name == name })
				if i < 0 {
					return errors.New(tr("the volume %s is not here", name))
				}
				if have[i].InUse {
					return errors.New(tr("the volume %s is in use: stop what has it open first", name))
				}
				if info, err := os.Stat(have[i].Mountpoint); err == nil && info.ModTime().After(taken.ModTime().Add(volumeSlack)) {
					return errors.New(tr("the volume %s was written after this snapshot was taken, and the snapshot restores only over its volumes as they were then", name))
				}
				volumes[name] = have[i].Mountpoint
			}
		}
		if head.ImageDigest == "" {
			// A snapshot from before the app noted the digest: the image
			// the name leads to now is the best there is.
			if images, err := client.ImagesFull(ctx); err == nil {
				head.ImageDigest = imageDigest(images, spec.Image)
			}
		}
		return sandbox.ExportSnapshot(ctx, dest, head, snap.Dir, volumes)
	}, func(u ggui.UI, err error) {
		release()
		if err != nil {
			m.Toasts.Update(u, toast, ui.Toast(tr("Could not export the snapshot"), err.Error()).Error())
			return
		}
		text := tr("It restores on %s/%s, on a CPU with the features the guest saw.", head.GOOS, head.GOARCH)
		if spec.UsesCPUProfile() {
			text = tr("It restores on %s/%s, on any CPU of the profile %s.", head.GOOS, head.GOARCH, spec.CPUProfile)
		}
		text += " " + tr("The file holds the sandbox's memory and its settings, environment values among them.")
		m.Toasts.Update(u, toast, ui.Toast(tr("Snapshot exported"), text).Success().Duration(10*time.Second).
			Action(tr("Reveal"), func(u ggui.UI) { m.Open(u, filepath.Dir(dest)) }))
	})
}

// noteImageDigest adds to the note of the bundle at dir the digest of the
// image its sandbox ran, while the name still leads to that image.
func noteImageDigest(ctx context.Context, client *rungv.Client, dir string) {
	note, ok := sandbox.ReadSnapshotNote(dir)
	if !ok || client == nil {
		return
	}
	images, err := client.ImagesFull(ctx)
	if err != nil {
		return
	}
	if note.ImageDigest = imageDigest(images, note.Spec.Image); note.ImageDigest != "" {
		_ = sandbox.WriteSnapshotNote(dir, note)
	}
}

// imageDigest is the digest of the image ref names among images, "" when
// the app does not know it.
func imageDigest(images []rungv.Image, ref string) string {
	ref = normalRef(ref)
	for _, img := range images {
		if normalRef(img.Ref()) == ref {
			return img.Digest
		}
	}
	return ""
}

// normalRef is an image reference as Docker Hub's short names and the
// default tag leave it, so that two spellings of one image compare equal
// and two images of one name in different registries do not.
func normalRef(ref string) string {
	ref = strings.TrimSpace(ref)
	for _, hub := range []string{"index.docker.io/", "docker.io/"} {
		if rest, ok := strings.CutPrefix(ref, hub); ok {
			ref = strings.TrimPrefix(rest, "library/")
			break
		}
	}
	if !strings.Contains(ref, "@") && strings.LastIndex(ref, ":") <= strings.LastIndex(ref, "/") {
		ref += ":latest"
	}
	return ref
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
	File     string
	Head     sandbox.SnapshotHead
	Attaches []string     // host paths a restore attaches on the bundle's word
	Spec     sandbox.Spec // the sandbox it is imported as
	Reach    []string     // what of this computer that sandbox reaches
	Missing  []string     // host folders it mounts that are not here
}

// importedSpec is the sandbox a snapshot file is imported as: the one it
// holds, without what only this app may say of a sandbox (that a recipe
// or an extension owns it) and without what starts it unasked.
func importedSpec(specs []sandbox.Spec, head sandbox.SnapshotHead) sandbox.Spec {
	spec := head.Spec.Clone()
	spec.ID, spec.CreatedAt = sandbox.NewID(), time.Now()
	spec.Name = uniqueName(specs, spec.Name)
	spec.AutoStart, spec.Restart = false, ""
	spec.Recipe, spec.ContainerID, spec.Labels = "", "", nil
	return spec
}

// ReadSnapshotFile reads the snapshot file at file and checks that this
// computer can take it: that it was taken on this kind of computer, that
// the sandbox it holds is one the app would make, and that none of its
// volumes is here already.
func (m *Model) ReadSnapshotFile(file string) (SnapshotImport, error) {
	head, attaches, err := sandbox.ReadSnapshotHead(file)
	if err != nil {
		return SnapshotImport{}, err
	}
	if head.GOOS != runtime.GOOS || head.GOARCH != runtime.GOARCH {
		return SnapshotImport{}, errors.New(tr("This snapshot was taken on %s/%s, and restores only there: this computer is %s/%s.", head.GOOS, head.GOARCH, runtime.GOOS, runtime.GOARCH))
	}
	if backends := snapshot(m.Engine).Info.AvailableBackends; head.Platform != "" && len(backends) > 0 && !slices.Contains(backends, head.Platform) {
		return SnapshotImport{}, errors.New(tr("This snapshot was taken on the backend %s, and restores only on it: this computer has %s.", head.Platform, strings.Join(backends, ", ")))
	}
	spec := importedSpec(snapshot(m.Specs), head)
	if err := spec.Validate(); err != nil {
		return SnapshotImport{}, errors.New(tr("The sandbox in this snapshot file is not one the app can make: %s", err.Error()))
	}
	// The volumes it mounts are the ones it brings, each of them: one it
	// did not bring would be a volume of this computer's.
	wants := spec.Volumes()
	slices.Sort(wants)
	if !slices.Equal(slices.Compact(wants), head.Volumes) {
		return SnapshotImport{}, errors.New(tr("This snapshot file does not hold the volumes its sandbox mounts."))
	}
	dir := m.volumeDir()
	if dir == "" && len(head.Volumes) > 0 {
		return SnapshotImport{}, errors.New(tr("The folder of the volumes is not known yet: wait for rungvx to answer."))
	}
	have := snapshot(m.Volumes).Items
	for _, v := range head.Volumes {
		_, errImage := os.Lstat(volumeImage(dir, v))
		_, errDir := os.Lstat(filepath.Join(dir, v))
		if errImage == nil || errDir == nil || slices.ContainsFunc(have, func(h rungv.Volume) bool { return h.Name == v }) {
			return SnapshotImport{}, errors.New(tr("A volume called %s is here already, and the snapshot restores only over its own. Remove that volume first, if it is not needed.", v))
		}
	}
	imp := SnapshotImport{File: file, Head: head, Attaches: attaches, Spec: spec, Reach: hostReach(spec, attaches)}
	for _, p := range append(hostPaths(spec), attaches...) {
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

// hostReach is what of this computer a sandbox reaches once it runs, and a
// restore of its bundle besides (attaches), a line each as the person who
// is asked to import it reads it: the folders it mounts, the files and the
// variables it reads, the sockets and the ports it opens, and the flags it
// passes to rungvx, which may be any of these.
func hostReach(spec sandbox.Spec, attaches []string) []string {
	var out []string
	mount := func(src, dst string, readOnly bool) {
		line := src + " → " + dst
		if readOnly {
			line += " (" + tr("read-only") + ")"
		}
		out = append(out, line)
	}
	if spec.Workspace != "" {
		mount(spec.Workspace, "/workspace", spec.WorkspaceRO || spec.WorkspaceOverlay)
	}
	for _, mt := range spec.Mounts {
		switch {
		case mt.Type == sandbox.MountBind:
			mount(mt.Source, mt.Target, mt.ReadOnly)
		case mt.HostBase():
			mount(mt.Source, mt.Target, true)
		case mt.Type == sandbox.MountVolume && strings.ContainsAny(mt.Source, `/\`):
			mount(mt.Source, mt.Target, mt.ReadOnly)
		}
	}
	for _, p := range attaches {
		out = append(out, p)
	}
	for _, f := range spec.EnvFiles {
		out = append(out, "--env-file "+f)
	}
	for _, e := range spec.Env {
		if !strings.Contains(e, "=") {
			out = append(out, "$"+e)
		}
	}
	for _, f := range []string{spec.NATPolicyFile, spec.WGConf} {
		if strings.TrimSpace(f) != "" {
			out = append(out, f)
		}
	}
	for _, u := range spec.UnixForwards {
		out = append(out, "--unix-forward "+u)
	}
	for _, p := range spec.Ports {
		out = append(out, "-p "+p)
	}
	if extra := strings.TrimSpace(spec.ExtraArgs); extra != "" {
		out = append(out, extra)
	}
	return out
}

// volumeDir is where rungvx keeps named volumes, "" before it has said.
func (m *Model) volumeDir() string { return snapshot(m.Engine).Info.VolumeDir }

// volumeImage is the file of a named volume in the volume folder dir, as
// rungvx names it.
func volumeImage(dir, name string) string { return filepath.Join(dir, name+".ext4") }

// AskImportSnapshot reads the snapshot file at file and, when this
// computer can take it, asks before importing it, saying all the sandbox
// reaches of this computer: the file may be someone else's.
func (m *Model) AskImportSnapshot(u ggui.UI, file string) {
	imp, err := m.ReadSnapshotFile(file)
	if err != nil {
		m.toastError(u, tr("Cannot import the snapshot"), err)
		return
	}
	head := imp.Head
	text := tr("Makes the sandbox %s with its snapshot of %s (%s).", imp.Spec.Name, head.Taken.Local().Format(tr("Jan 2, 15:04:05")), formatBytes(head.Bytes))
	if len(head.Volumes) > 0 {
		text += " " + tr("Its volumes come with it: %s.", strings.Join(head.Volumes, ", "))
	}
	text += " " + tr("The image %s is pulled if it is not here.", head.Spec.Image)
	if !head.Spec.UsesCPUProfile() {
		text += "\n" + tr("It was taken with its own computer's CPU features, and restores only on a CPU that has them all.")
	}
	if now, other := m.otherRungvx(head.Rungvx); other {
		text += "\n" + tr("It was taken with rungvx %s, and this computer has %s: the restore may fail.", shortVersion(head.Rungvx), shortVersion(now))
	}
	if len(imp.Reach) > 0 {
		text += "\n" + tr("Once it runs, it reaches these of this computer. Import it only from someone you trust with them:") + "\n" + strings.Join(imp.Reach, "\n")
	}
	if len(imp.Missing) > 0 {
		text += "\n" + tr("It mounts folders that are not on this computer: %s. Make them, or change the sandbox's mounts, before restoring.", strings.Join(imp.Missing, ", "))
	}
	m.Confirm(u, tr("Import snapshot?"), text, tr("Import"), func(u ggui.UI) { m.ImportSnapshot(u, imp) })
}

// ImportSnapshot makes the sandbox of a snapshot file with its snapshot
// and its volumes, and then pulls its image.
func (m *Model) ImportSnapshot(u ggui.UI, imp SnapshotImport) {
	head, spec := imp.Head, imp.Spec
	bundle := head.Name
	if bundle == "" || bundle != filepath.Base(bundle) || strings.HasPrefix(bundle, ".") {
		bundle = time.Now().Format("20060102-150405")
	}
	volDir := m.volumeDir()
	if volDir == "" && len(head.Volumes) > 0 {
		m.toastError(u, tr("Cannot import the snapshot"), errors.New(tr("The folder of the volumes is not known yet: wait for rungvx to answer.")))
		return
	}
	bundleDir := filepath.Join(m.sup.SnapshotRoot(spec.ID), bundle)
	// The bundle restores under the name it was taken with, whatever the
	// sandbox is called here.
	note := sandbox.SnapshotNote{Spec: spec, Name: cmp.Or(head.RunName, head.Spec.Name), ImageDigest: head.ImageDigest, Rungvx: head.Rungvx}
	client := m.Client()
	toast := m.Toasts.Push(u, ui.Toast(tr("Importing snapshot"), tr("Reading %s…", filepath.Base(imp.File))).Loading())
	m.asyncFor(snapshotFileTimeout, func(ctx context.Context) error {
		return sandbox.ImportSnapshot(ctx, imp.File, head, imp.Attaches, bundleDir, func(name string) string { return volumeImage(volDir, name) }, note)
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.Toasts.Update(u, toast, ui.Toast(tr("Could not import the snapshot"), err.Error()).Error())
			return
		}
		// The sandbox is made before its image is pulled: its volumes are
		// here, and are no one's until it is.
		spec.Name = uniqueName(u.Peek(m.Specs), spec.Name)
		m.saveSpecs(u, append(slices.Clone(u.Peek(m.Specs)), spec))
		m.LoadSnapshots(u)
		m.LoadVolumes(u)
		m.Toasts.Update(u, toast, ui.Toast(tr("Importing snapshot"), tr("Pulling %s…", spec.Image)).Loading())
		m.asyncFor(snapshotFileTimeout, func(ctx context.Context) error {
			return pullSnapshotImage(ctx, client, spec.Image, head.ImageDigest)
		}, func(u ggui.UI, err error) {
			m.LoadImages(u)
			if err != nil {
				m.Toasts.Update(u, toast, ui.Toast(tr("Snapshot imported, without its image"),
					tr("%s could not be pulled, and the snapshot restores only over that image's layers: %s", spec.Image, err.Error())).Warning().Duration(12*time.Second))
				return
			}
			m.Toasts.Update(u, toast, ui.Toast(tr("Snapshot imported"), tr("%s is made with its snapshot: restore it from the Snapshots page.", spec.Name)).Success())
		})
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
func (m *Model) asyncFor(limit time.Duration, work func(ctx context.Context) error, done func(ggui.UI, error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		err := work(ctx)
		m.post(func(u ggui.UI) { done(u, err) })
	}()
}
