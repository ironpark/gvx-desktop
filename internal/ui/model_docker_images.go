package ui

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// The views of the Images page: the cached images, which are gvx's own EROFS
// layer cache and the Docker engine's images in one list (ImagesGVX and
// ImagesDocker both open it), and the built-in local OCI registry.
const (
	ImagesGVX = iota
	ImagesDocker
	ImagesRegistry
)

// The targets of the pull dialog: gvx's image cache, or the Docker Engine.
const (
	PullTargetGVX = iota
	PullTargetDocker
)

// DockerImageRow is one row in the Docker images table: a single tag of an
// image, or one dangling/untagged image.
type DockerImageRow struct {
	ID         string
	ShortID    string
	Repository string
	Tag        string
	Digest     string
	Arch       string
	Created    int64
	Size       int64
	Dangling   bool
}

// Key identifies a row uniquely even when one image carries several tags or
// when two architectures share a tag.
func (r DockerImageRow) Key() string {
	if r.Arch != "" {
		return r.ID + "|" + r.Repository + "|" + r.Tag + "|" + r.Arch
	}
	return r.ID + "|" + r.Repository + "|" + r.Tag
}

// ForeignArch reports whether the image's architecture differs from this host's
// native sandbox architecture.
func (r DockerImageRow) ForeignArch() bool {
	return r.Arch != "" && r.Arch != runtime.GOARCH
}

// EffectiveArch returns the image's CPU architecture, falling back to the host
// architecture when manifest metadata was not present.
func (r DockerImageRow) EffectiveArch() string {
	if r.Arch != "" {
		return r.Arch
	}
	return runtime.GOARCH
}

// Platform returns "linux/<arch>" for foreign-arch rows and "" otherwise.
// Passing it to platform-scoped engine endpoints ensures name-based actions
// (delete, tag, inspect) target the foreign namespace even when the same
// repo:tag also exists for the host architecture.
func (r DockerImageRow) Platform() string {
	if r.ForeignArch() {
		return "linux/" + r.Arch
	}
	return ""
}

// Ref is how the image is named for display and copying: repo:tag when tagged,
// repo@digest when untagged with a digest, or the short ID for a dangling one.
func (r DockerImageRow) Ref() string {
	if r.Pullable() {
		return r.Repository + ":" + r.Tag
	}
	if r.Repository != "" && r.Repository != "<none>" && r.Digest != "" {
		return r.Repository + "@" + r.Digest
	}
	return r.ShortID
}

// Target is what Docker Engine API image endpoints expect: repo:tag so
// removing untags only that tag when an image has several, or the full ID
// for an untagged or dangling image.
func (r DockerImageRow) Target() string {
	if r.Pullable() {
		return r.Repository + ":" + r.Tag
	}
	return r.ID
}

// Pullable reports whether the row has a repository and tag that can be pulled.
func (r DockerImageRow) Pullable() bool {
	return !r.Dangling && r.Repository != "" && r.Repository != "<none>" && r.Tag != "" && r.Tag != "<none>"
}

func splitRepoTag(s string) (repo, tag string) {
	if i := strings.LastIndex(s, ":"); i > strings.LastIndex(s, "/") {
		return s[:i], s[i+1:]
	}
	return s, "<none>"
}

// dockerImageRows expands the engine's images into one row per tag, as
// docker images prints them, keeping dangling and untagged images as one row.
func dockerImageRows(images []dockerapi.Image) []DockerImageRow {
	var out []DockerImageRow
	for _, img := range images {
		short := img.ShortID()
		arch := img.Architecture()
		var tags []string
		for _, rt := range img.RepoTags {
			if rt != "" && rt != "<none>:<none>" {
				tags = append(tags, rt)
			}
		}
		if len(tags) > 0 {
			for _, rt := range tags {
				repo, tag := splitRepoTag(rt)
				out = append(out, DockerImageRow{
					ID:         img.ID,
					ShortID:    short,
					Repository: repo,
					Tag:        tag,
					Arch:       arch,
					Created:    img.Created,
					Size:       img.Size,
				})
			}
			continue
		}
		repo, digest := "<none>", ""
		for _, rd := range img.RepoDigests {
			if r, d, ok := strings.Cut(rd, "@"); ok && r != "" && r != "<none>" {
				repo, digest = r, d
				break
			}
		}
		out = append(out, DockerImageRow{
			ID:         img.ID,
			ShortID:    short,
			Repository: repo,
			Tag:        "<none>",
			Digest:     digest,
			Arch:       arch,
			Created:    img.Created,
			Size:       img.Size,
			Dangling:   true,
		})
	}
	return out
}

// dockerImageUsers returns the names of containers referencing row. A
// foreign-arch row never matches containers by repo:tag because the same tag
// may also exist for the host architecture that containers actually run.
func dockerImageUsers(containers []dockerapi.Container, row DockerImageRow) []string {
	var names []string
	ref := row.Ref()
	for _, c := range containers {
		if c.ImageID != "" && row.ID != "" {
			if c.ImageID == row.ID {
				names = append(names, c.Name())
			}
			continue
		}
		if c.Image == row.ID || c.Image == row.ShortID {
			names = append(names, c.Name())
			continue
		}
		if row.ForeignArch() {
			continue
		}
		if c.Image == ref || (row.Tag == "latest" && row.Repository != "<none>" && c.Image == row.Repository) {
			names = append(names, c.Name())
		}
	}
	return names
}

// dockerImageRunningUsers returns the names of running containers referencing row.
func dockerImageRunningUsers(containers []dockerapi.Container, row DockerImageRow) []string {
	var running []dockerapi.Container
	for _, c := range containers {
		if strings.EqualFold(c.State, "running") {
			running = append(running, c)
		}
	}
	return dockerImageUsers(running, row)
}

// sandboxImageUsers returns the names of user sandboxes referencing row.
// Sandboxes run only native host-architecture images, so foreign-arch rows
// never match.
func sandboxImageUsers(rows []Row, row DockerImageRow) []string {
	if row.ForeignArch() {
		return nil
	}
	var names []string
	ref := row.Ref()
	for _, r := range rows {
		if sandboxUsesImage(r.Spec.Image, row, ref) {
			names = append(names, r.Spec.Name)
		}
	}
	return names
}

func sandboxUsesImage(img string, row DockerImageRow, ref string) bool {
	if img == "" {
		return false
	}
	if img == ref || img == row.ID || img == row.ShortID {
		return true
	}
	if row.Tag == "latest" && row.Repository != "<none>" && img == row.Repository {
		return true
	}
	norm := func(s string) string {
		s = strings.TrimPrefix(s, "docker.io/")
		s = strings.TrimPrefix(s, "library/")
		return s
	}
	nImg := norm(img)
	if nImg == norm(ref) {
		return true
	}
	return row.Tag == "latest" && row.Repository != "<none>" && nImg == norm(row.Repository)
}

// dockerImageAllUsers returns container users of row, plus the user's
// sandboxes that use it: they share the rungv image cache with the engine.
func dockerImageAllUsers(containers []dockerapi.Container, rows []Row, row DockerImageRow) []string {
	users := dockerImageUsers(containers, row)
	for _, sb := range sandboxImageUsers(rows, row) {
		if !slices.Contains(users, sb) {
			users = append(users, sb)
		}
	}
	return users
}

// dockerImagesTotalSize sums the sizes of unique Docker images.
func dockerImagesTotalSize(images []dockerapi.Image) int64 {
	var total int64
	for _, img := range images {
		total += img.Size
	}
	return total
}

// GoImages opens the Images page on a view (ImagesGVX, ImagesDocker, or ImagesRegistry).
func (m *Model) GoImages(u ggui.UI, view int) {
	u.Set(m.ImageView, view)
	m.Go(u, PageImages)
}

// LoadDockerImages reads the images stored inside the Docker Engine sandbox
// or served by the sandbox engine. Asked for while a listing
// runs, it lists them again after it.
func (m *Model) LoadDockerImages(u ggui.UI) {
	if m.Offline {
		return
	}
	if u.Peek(m.ContainersAccess) != ContainersOpen {
		u.Set(m.DockerImages, Listing[dockerapi.Image]{})
		return
	}
	if pe := u.Peek(m.DockerProxyErr); pe != "" {
		u.Set(m.DockerImages, Listing[dockerapi.Image]{Loaded: true, Err: pe})
		return
	}
	if seErr := u.Peek(m.SandboxEngineStatus).Err; seErr != "" {
		u.Set(m.DockerImages, Listing[dockerapi.Image]{Loaded: true, Err: seErr})
		return
	}
	if m.dockerImagesLoading {
		m.dockerImagesAgain = true
		return
	}
	m.dockerImagesLoading = true
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	var items []dockerapi.Image
	u.Update(m.DockerImages, func(l Listing[dockerapi.Image]) Listing[dockerapi.Image] { l.Loading = true; return l })
	m.async(func(ctx context.Context) error {
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		items, err = c.Images(ctx)
		return err
	}, func(u ggui.UI, err error) {
		m.dockerImagesLoading = false
		if m.dockerImagesAgain {
			m.dockerImagesAgain = false
			m.LoadDockerImages(u)
			return
		}
		if u.Peek(m.ContainersAccess) != ContainersOpen {
			return
		}
		l := Listing[dockerapi.Image]{Items: items, Loaded: true}
		if err != nil {
			l.Err = err.Error()
		}
		u.Set(m.DockerImages, l)
	})
}

// OpenDockerPull shows the pull dialog targeting the Docker Engine.
func (m *Model) OpenDockerPull(u ggui.UI, ref string) {
	if u.Peek(m.Pulling) {
		u.Set(m.PullOpen, true)
		return
	}
	u.Set(m.PullTarget, PullTargetDocker)
	u.Set(m.PullRef, ref)
	u.Set(m.PullLog, "")
	u.Set(m.PullOpen, true)
}

// InspectDockerImage opens the image explorer on the Inspect tab for a Docker image.
func (m *Model) InspectDockerImage(u ggui.UI, img DockerImageRow) {
	m.ExploreDockerImage(u, img, ExploreInspect)
}

// AskRemoveDockerImage confirms and removes a Docker image (or untags one tag).
// The engine and the sandboxes share rungv's image cache, so images referenced by user
// sandboxes are refused rather than force-deleted.
func (m *Model) AskRemoveDockerImage(u ggui.UI, img DockerImageRow) {
	ref := img.Ref()
	busyKey := "dimg:" + img.Key()
	if m.isBusy(busyKey) {
		return
	}
	if sbs := sandboxImageUsers(u.Peek(m.Rows), img); len(sbs) > 0 {
		m.Toasts.Push(u, ui.Toast(
			tr("Cannot remove %s", ref),
			tr("Used by sandbox %s. Remove it from Cached Images if you want to re-pull it later.", strings.Join(sbs, ", ")),
		).Warning().Duration(8*time.Second))
		return
	}
	users := dockerImageUsers(u.Peek(m.DockerContainers).Items, img)
	text := tr("The image is removed from the Docker Engine (%s).", formatBytes(img.Size))
	if len(users) > 0 {
		text = tr("Used by %s. Force removing untags or deletes the image from the Docker Engine (%s).", strings.Join(users, ", "), formatBytes(img.Size))
	}
	m.Confirm(u, tr("Remove %s?", ref), text, tr("Remove image"), func(u ggui.UI) {
		if m.isBusy(busyKey) {
			return
		}
		m.setBusy(u, busyKey, true)
		host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
		m.async(func(ctx context.Context) error {
			c, err := dockerapi.New(host)
			if err != nil {
				return err
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return c.RemoveImagePlatform(ctx, img.Target(), true, img.Platform())
		}, func(u ggui.UI, err error) {
			m.setBusy(u, busyKey, false)
			if err != nil {
				m.toastError(u, tr("Could not remove %s", ref), err)
			} else {
				m.toastOK(u, tr("Removed %s", ref), "")
			}
			m.LoadDockerImages(u)
			m.LoadDocker(u)
			m.LoadImages(u)
			m.LoadDisk()
		})
	})
}

// AskRemoveCachedImage confirms and removes an image from the unified shared
// image cache. Images referenced only by containers or
// foreign-arch namespaces go through the Docker API; images also referenced by
// GVX sandboxes warn explicitly and remove via rungv's cache (unless a running
// Docker container currently uses them).
func (m *Model) AskRemoveCachedImage(u ggui.UI, img DockerImageRow) {
	sbs := sandboxImageUsers(u.Peek(m.Rows), img)
	if len(sbs) == 0 {
		m.AskRemoveDockerImage(u, img)
		return
	}
	ref := img.Ref()
	busyKey := "dimg:" + img.Key()
	if m.isBusy(busyKey) {
		return
	}
	ctrs := u.Peek(m.DockerContainers).Items
	if running := dockerImageRunningUsers(ctrs, img); len(running) > 0 {
		m.Toasts.Push(u, ui.Toast(
			tr("Cannot remove %s", ref),
			tr("Used by running container %s. Stop it first before removing this image.", strings.Join(running, ", ")),
		).Warning().Duration(8*time.Second))
		return
	}
	ctrUsers := dockerImageUsers(ctrs, img)
	var text string
	if len(ctrUsers) > 0 {
		allUsers := slices.Clone(sbs)
		for _, cu := range ctrUsers {
			if !slices.Contains(allUsers, cu) {
				allUsers = append(allUsers, cu)
			}
		}
		text = tr("Used by %s. Sandboxes pull it again at their next start; force removing untags or deletes the image from the cache (%s).", strings.Join(allUsers, ", "), formatBytes(img.Size))
	} else {
		text = tr("Used by %s. They pull it again at their next start.", strings.Join(sbs, ", ")) + " " +
			tr("The image record is removed and layers no other image uses are deleted (%s).", formatBytes(img.Size))
	}
	m.Confirm(u, tr("Remove %s?", ref), text, tr("Remove image"), func(u ggui.UI) {
		if m.isBusy(busyKey) {
			return
		}
		m.setBusy(u, busyKey, true)
		c := m.Client()
		m.async(func(ctx context.Context) error {
			return c.RemoveImage(ctx, img.Target(), true)
		}, func(u ggui.UI, err error) {
			m.setBusy(u, busyKey, false)
			if err != nil {
				m.toastError(u, tr("Could not remove %s", ref), err)
			} else {
				m.toastOK(u, tr("Removed %s", ref), "")
			}
			m.LoadImages(u)
			m.LoadDockerImages(u)
			m.LoadDocker(u)
			m.LoadDisk()
		})
	})
}

// AskPruneCachedImages prunes dangling images from the unified shared image
// cache, preferring the Sandbox Engine's prune endpoint
// (which protects user sandboxes, containers, and builder images) when open.
func (m *Model) AskPruneCachedImages(u ggui.UI) {
	if !u.Peek(m.ContainersOpen) {
		m.AskPruneImages(u)
		return
	}
	const busyKey = "dimg:prune"
	if m.isBusy(busyKey) {
		return
	}
	m.Confirm(u, tr("Remove unused images?"),
		tr("Dangling images and orphaned layer files are deleted."),
		tr("Prune images"), func(u ggui.UI) {
			if m.isBusy(busyKey) {
				return
			}
			m.setBusy(u, busyKey, true)
			host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
			var res dockerapi.PruneResult
			m.async(func(ctx context.Context) error {
				c, err := dockerapi.New(host)
				if err != nil {
					return err
				}
				defer c.Close()
				ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
				defer cancel()
				res, err = c.PruneImages(ctx, false)
				return err
			}, func(u ggui.UI, err error) {
				m.setBusy(u, busyKey, false)
				if err != nil {
					m.toastError(u, tr("Prune failed"), err)
				} else {
					m.toastOK(u, tr("Images pruned"), tr("Reclaimed %s.", formatBytes(res.SpaceReclaimed)))
				}
				m.LoadDockerImages(u)
				m.LoadImages(u)
				m.LoadDisk()
			})
		})
}

// registryPath is an image's repository without the registry it names, if
// it names one: the first part of a path names a registry when it has a
// dot or a port in it, or is localhost, as docker reads references.
func registryPath(repo string) string {
	first, rest, ok := strings.Cut(repo, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return rest
	}
	return repo
}

// RegistryRef is the reference an image is pushed to the image registry
// recipe as, which the cluster's pods pull it by: its repository and tag
// under the registry as sandboxes name it.
func RegistryRef(img DockerImageRow) string {
	return recipes.RegistryHost() + "/" + registryPath(img.Repository) + ":" + img.Tag
}

// PushToRegistry tags an image of the Docker Engine for the local registry
// (or an active legacy registry:2 sandbox) and pushes it there for the cluster
// and local tools. When the built-in local registry is turned off, it offers a
// one-click confirmation to enable it and push immediately.
func (m *Model) PushToRegistry(u ggui.UI, img DockerImageRow) {
	if !img.Pullable() {
		return
	}
	if row, ok := m.RecipeSandbox(u.Peek(m.Rows), recipes.Registry); ok && row.State.Status.Active() {
		switch {
		case row.State.Status == sandbox.Starting:
			m.Toasts.Push(u, ui.Toast(tr("The image registry is starting"), tr("Push again once it is ready.")).Info())
			return
		case row.State.Paused:
			m.Offer(u, tr("Resume the image registry?"),
				tr("Images reach the cluster through the registry, which is paused. Resume it, then push again."),
				tr("Resume"), func(u ggui.UI) { m.ResumeSandbox(u, row.Spec.ID) })
			return
		case row.State.Status == sandbox.Running:
			m.pushImageToRegistry(u, img, false)
			return
		}
		return
	}

	st := u.Peek(m.LocalRegistry)
	mode := u.Peek(m.Settings).LocalRegistryMode()
	if mode == store.LocalRegistryOff && !st.Running {
		m.Offer(u,
			tr("Enable local registry?"),
			tr("The built-in local registry is turned off. Enable it on %s and push %s now?", recipes.RegistryLocal(), img.Ref()),
			tr("Enable and push"),
			func(u ggui.UI) {
				m.SetLocalRegistryMode(u, store.LocalRegistryAuto)
				m.pushImageToLocalRegistry(u, img)
			},
		)
		return
	}
	m.pushImageToLocalRegistry(u, img)
}

func (m *Model) pushImageToLocalRegistry(u ggui.UI, img DockerImageRow) {
	m.pushImageToRegistry(u, img, true)
}

func (m *Model) pushImageToRegistry(u ggui.UI, img DockerImageRow, builtin bool) {
	ref := RegistryRef(img)
	repo, tag := splitRepoTag(ref)
	title := tr("Pushing %s", img.Ref())
	toast := m.Toasts.Push(u, ui.Toast(title, tr("To %s, through the Docker Engine…", recipes.RegistryHost())).Loading())
	offline := m.Offline
	if offline && m.dockerBackend == "" {
		return
	}
	// The last line of the push's progress shows in its toast.
	var mu sync.Mutex
	var last string
	posted := false
	show := func(u ggui.UI) {
		mu.Lock()
		line := last
		posted = false
		mu.Unlock()
		m.Toasts.Update(u, toast, ui.Toast(title, line).Loading())
	}
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	m.async(func(ctx context.Context) error {
		if builtin && !offline {
			if err := m.ensureLocalRegistryStarted(); err != nil {
				return errors.New(tr("Could not start on %s: %s", recipes.RegistryLocal(), err.Error()))
			}
		}
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		if err := c.TagPlatform(ctx, img.Target(), repo, tag, img.Platform()); err != nil {
			return err
		}
		return c.PushImage(ctx, ref, func(line string) {
			mu.Lock()
			last = line
			again := !posted
			posted = true
			mu.Unlock()
			if again {
				m.post(show)
			}
		})
	}, func(u ggui.UI, err error) {
		if err != nil {
			m.Toasts.Update(u, toast, ui.Toast(tr("Could not push %s", img.Ref()), err.Error()).Error().Duration(10*time.Second))
		} else {
			done := ui.Toast(tr("Pushed %s", img.Ref()), tr("Pods run it as %s.", ref)).Success().Duration(12 * time.Second)
			if builtin {
				done = done.Action(tr("Open Local Registry"), m.OpenRegistry)
			} else {
				done = done.Action(tr("Copy reference"), func(u ggui.UI) { m.Copy(u, ref, ref) })
			}
			m.Toasts.Update(u, toast, done)
		}
		m.LoadDockerImages(u)
		if builtin {
			m.LoadLocalRegistry(u)
		}
	})
}
