package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/gvx-desktop/internal/imagefs"
	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// What stands between a container and its image, as GET /containers/json
// says in ImageState (the app's own field; Docker has none). Empty: nothing
// that the engine knows of.
const (
	// ImagePulling: the image was gone and is being downloaded again.
	ImagePulling = "pulling"
	// ImageGone: the image is gone and no registry gives it, as with one
	// that was built here. A start does not help until it is built again.
	ImageGone = "gone"
	// ImageMoved: the image is gone and its tag names another one now, which
	// the engine does not put in its place unasked.
	ImageMoved = "moved"
	// ImagePullFailed: the image is gone and the download failed for a
	// reason that may pass, such as no network.
	ImagePullFailed = "failed"
)

// ImageOrigin is where a container's image came from.
type ImageOrigin struct {
	// Digest is the reference a registry gives the very same image by
	// (repo@sha256:...); empty for an image that was built or loaded here.
	Digest string `json:"digest,omitempty"`
}

// imageMissingError is a start that failed because the container's image is
// not in the layer cache and could not be brought back.
type imageMissingError struct {
	state string // ImageGone, ImageMoved or ImagePullFailed
	msg   string
}

func (e *imageMissingError) Error() string { return e.msg }

// Unwrap gives the API's answer: 404, as Docker's for a missing image.
func (e *imageMissingError) Unwrap() error { return errNotFound("%s", e.msg) }

// imageLost reports whether err is a missing image that trying again does
// not bring back, so a restart policy has nothing to retry.
func imageLost(err error) bool {
	e, ok := errors.AsType[*imageMissingError](err)
	return ok && e.state != ImagePullFailed
}

// imageOriginOf is the origin of img, which a container names ref.
func imageOriginOf(img ImageInspect, ref string) *ImageOrigin {
	repo, _, _ := strings.Cut(normalizeImageRef(ref), "@")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	o := &ImageOrigin{}
	for _, d := range img.RepoDigests {
		r, sum, ok := strings.Cut(d, "@")
		if !ok || !strings.HasPrefix(sum, "sha256:") {
			continue
		}
		if stripDefaultRegistry(r) == repo {
			return &ImageOrigin{Digest: d}
		}
		if o.Digest == "" {
			o.Digest = d
		}
	}
	return o
}

// containerImageArch is the architecture whose images c's is one of.
func containerImageArch(c *Container) string {
	if arch := parsePlatformArch(c.Platform); arch != "" {
		return arch
	}
	return hostImageArch
}

// findContainerImage looks for the image c starts from: for a micro-VM the
// one it was made with, and for a sandbox the one its reference names, as
// rungv run takes no ID. known is false when the cache could not be asked.
func (e *Engine) findContainerImage(ctx context.Context, c *Container) (img ImageInspect, found, known bool) {
	arch := containerImageArch(c)
	ref := c.Spec.Image
	if c.isMicroVM() || ref == "" {
		ref = c.ImageID
	}
	img, err := e.lookupImageInArch(ctx, arch, ref)
	if err != nil {
		// The lookup says "no such image" of any failure. Take its word only
		// when the cache answers and does not list the image either.
		rows, err := e.imagesInArch(ctx, arch)
		if err != nil {
			return ImageInspect{}, false, false
		}
		if c.isMicroVM() && slices.ContainsFunc(rows, func(row rungv.Image) bool { return strings.EqualFold(row.ID, c.ImageID) }) {
			return ImageInspect{}, false, false
		}
		return ImageInspect{}, false, true
	}
	return img, !e.imageLacksLayers(ctx, img.ID), true
}

// imageLacksLayers reports whether a layer file of the cached image id is
// gone while its record is still there: what empties a cache folder may take
// the files one by one, and rungv inspect reads only the record.
func (e *Engine) imageLacksLayers(ctx context.Context, id string) bool {
	info, err := e.runner.Info(ctx)
	if err != nil || info.LayerCacheDir == "" {
		return false
	}
	_, err = imagefs.ResolveGVXLayers(info.LayerCacheDir, id)
	return errors.Is(err, fs.ErrNotExist)
}

// containerImageMissing reports whether c's image is known to be gone.
func (e *Engine) containerImageMissing(ctx context.Context, c *Container) bool {
	_, found, known := e.findContainerImage(ctx, c)
	return known && !found
}

// ensureContainerImage brings the image of the stopped container id back
// when it is gone from the layer cache, before a start that would fail on
// it. It holds no lock while it downloads.
func (e *Engine) ensureContainerImage(id string) error {
	e.ctr.mu.Lock()
	c := e.ctr.byID[id]
	if c == nil || c.State.Status == StatusRunning || c.State.Status == StatusRemoving {
		e.ctr.mu.Unlock()
		return nil // the start says so itself
	}
	snap := c.clone()
	ctx := e.ctr.imageCtx
	e.ctr.mu.Unlock()
	if snap.State.Status == StatusCreated && time.Since(snap.Created) < time.Minute {
		return nil // docker run: the create has just found the image
	}
	if ctx == nil {
		ctx = context.Background()
	}

	img, found, known := e.findContainerImage(ctx, &snap)
	if !known {
		return nil
	}
	if !found {
		unlock := e.ctr.imageLocks.lock(containerImageArch(&snap) + " " + snap.ImageID)
		defer unlock()
		// Another container of the same image may have brought it back.
		if img, found, _ = e.findContainerImage(ctx, &snap); !found {
			var err error
			if img, err = e.recoverContainerImage(ctx, &snap); err != nil {
				state := ImagePullFailed
				if m, ok := errors.AsType[*imageMissingError](err); ok {
					state = m.state
				}
				e.logf("engine: image %s of %s: %v", snap.Image, id[:min(12, len(id))], err)
				e.setImageState(id, state, err)
				return err
			}
			e.logf("engine: image %s of %s is back", snap.Image, id[:min(12, len(id))])
		}
	}

	e.ctr.mu.Lock()
	changed := false
	if c := e.ctr.byID[id]; c != nil {
		changed = c.imageState != ""
		c.imageState = ""
		// A record of an older version does not say where its image is from.
		// The start that follows saves it.
		if c.ImageOrigin == nil && strings.EqualFold(img.ID, c.ImageID) {
			c.ImageOrigin = imageOriginOf(img, c.Spec.Image)
		}
	}
	e.ctr.mu.Unlock()
	if changed {
		e.notify()
	}
	return nil
}

// setImageState records what stands between the container id and its image,
// and the error a client sees of it.
func (e *Engine) setImageState(id, state string, err error) {
	e.ctr.mu.Lock()
	if c := e.ctr.byID[id]; c != nil {
		c.imageState = state
		if err != nil {
			c.State.Error = err.Error()
			_ = e.saveContainersLocked()
		}
	}
	e.ctr.mu.Unlock()
	e.notify()
}

// recoverContainerImage downloads the image c was made with and returns it.
// It never leaves another image in its place: what it downloads by a tag
// must have the ID the container was made with.
func (e *Engine) recoverContainerImage(ctx context.Context, c *Container) (ImageInspect, error) {
	arch := containerImageArch(c)
	ref := c.Spec.Image
	if ref == "" {
		ref = c.Image
	}
	gone := func(why string) error {
		return &imageMissingError{ImageGone, fmt.Sprintf(
			"No such image: %s (it is gone from the layer cache%s; build or load it again)", c.Image, why)}
	}
	// Only the name may be gone.
	if img, err := e.lookupImageInArch(ctx, arch, c.ImageID); err == nil && !c.isMicroVM() && !e.imageLacksLayers(ctx, img.ID) {
		if _, err := e.lookupImageInArch(ctx, arch, ref); err != nil && e.tagImageInArch(ctx, arch, c.ImageID, ref) == nil {
			return img, nil
		}
	}
	if c.ImageOrigin != nil && c.ImageOrigin.Digest == "" {
		return ImageInspect{}, gone(" and was built or loaded here")
	}
	if isImageIDRef(ref, c.ImageID) || strings.HasPrefix(ref, "sha256:") {
		return ImageInspect{}, gone(" and has no name to download it by")
	}

	source := ref
	if c.ImageOrigin != nil && c.ImageOrigin.Digest != "" {
		source = c.ImageOrigin.Digest
	}
	tagged := false // ref names an image in the cache already
	if img, err := e.lookupImageInArch(ctx, arch, ref); err == nil {
		tagged = true
		if source == ref && !strings.EqualFold(img.ID, c.ImageID) {
			return ImageInspect{}, &imageMissingError{ImageMoved, fmt.Sprintf(
				"No such image: %s (the image the container was made with is gone, and the tag names another one now; recreate the container to use it)", c.Image)}
		}
	}

	e.setImageState(c.ID, ImagePulling, nil)
	e.logf("engine: image %s is gone from the layer cache; pulling %s", c.Image, source)
	platform := ""
	if arch != hostImageArch {
		platform = "linux/" + arch
	}
	if err := e.runner.Pull(ctx, source, platform, func(line string) { e.logf("engine: pull %s: %s", source, line) }); err != nil {
		if ctx.Err() == nil && isImageRefusedErr(err.Error()) {
			return ImageInspect{}, gone(" and cannot be downloaded: " + err.Error())
		}
		return ImageInspect{}, &imageMissingError{ImagePullFailed, fmt.Sprintf(
			"image %s is gone from the layer cache and its download failed: %v", c.Image, err)}
	}
	if arch != hostImageArch {
		e.markForeignImagesPossible()
	}

	img, err := e.lookupImageInArch(ctx, arch, source)
	if err != nil {
		return ImageInspect{}, &imageMissingError{ImagePullFailed, fmt.Sprintf(
			"image %s was downloaded but is not in the layer cache: %v", c.Image, err)}
	}
	if !strings.EqualFold(img.ID, c.ImageID) {
		// Nothing named source before, so nothing else wants it: left in the
		// cache, the next start would run it.
		if !tagged {
			if err := e.removeImageInArch(ctx, arch, source, false); err != nil {
				e.logf("engine: remove %s: %v", source, err)
			}
		}
		return ImageInspect{}, &imageMissingError{ImageMoved, fmt.Sprintf(
			"No such image: %s (the image the container was made with is gone, and the registry has another one under its tag now; recreate the container to use it)", c.Image)}
	}
	if source != ref && !tagged && !strings.Contains(ref, "@") {
		// rungv run looks for the container's own reference.
		if err := e.tagImageInArch(ctx, arch, source, ref); err != nil {
			return ImageInspect{}, &imageMissingError{ImagePullFailed, fmt.Sprintf(
				"image %s was downloaded but could not be tagged: %v", c.Image, err)}
		}
	}
	e.emit(Event{Type: "image", Action: "pull", ID: c.Image, Attributes: map[string]string{"name": c.Image}})
	return img, nil
}

// isImageRefusedErr reports whether a registry answered that it does not
// have the image, or does not give it to this user. Docker Hub answers 401
// for a repository that does not exist.
func isImageRefusedErr(msg string) bool {
	m := strings.ToLower(msg)
	for _, s := range []string{"http 401", "http 403", "http 404", "manifest unknown", "name unknown"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// keyedLocks are mutexes by name. The zero value is ready to use.
type keyedLocks struct {
	mu sync.Mutex
	m  map[string]*keyedLock
}

type keyedLock struct {
	mu   sync.Mutex
	refs int
}

// lock locks the mutex of key and returns what unlocks it.
func (k *keyedLocks) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyedLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyedLock{}
		k.m[key] = l
	}
	l.refs++
	k.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		k.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}
