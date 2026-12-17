package ui

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/imagefs"
	"github.com/ironpark/gvx-desktop/internal/rungv"
)

// The tabs of the image explorer dialog.
const (
	ExploreFiles = iota
	ExploreLayers
	ExploreInspect
)

const (
	previewMaxBytes = 256 * 1024 // 256 KiB text preview cap
	hexPreviewBytes = 4096       // 4 KiB hex dump cap for binary files
)

// FilePreview is the state of the preview pane in the image explorer.
type FilePreview struct {
	Entry     imagefs.Entry
	HasEntry  bool
	Loading   bool
	Err       string
	Body      string
	Language  string
	TotalSize int64
	Truncated bool
	Binary    bool
}

// Equal makes FilePreview comparable for signals.
func (p FilePreview) Equal(o FilePreview) bool {
	return p.HasEntry == o.HasEntry && p.Loading == o.Loading && p.Err == o.Err &&
		p.Body == o.Body && p.Language == o.Language && p.TotalSize == o.TotalSize &&
		p.Truncated == o.Truncated && p.Binary == o.Binary && p.Entry.Equal(o.Entry)
}

type explorerSession struct {
	mu         sync.Mutex
	fs         imagefs.FS
	gen        int
	cancel     context.CancelFunc
	fileGen    int
	fileCancel context.CancelFunc
}

func (s *explorerSession) reset() (gen int, ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fileCancel != nil {
		s.fileCancel()
		s.fileCancel = nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.fs != nil {
		_ = s.fs.Close()
		s.fs = nil
	}
	s.gen++
	s.fileGen++
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	return s.gen, ctx
}

func (s *explorerSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fileCancel != nil {
		s.fileCancel()
		s.fileCancel = nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.fs != nil {
		_ = s.fs.Close()
		s.fs = nil
	}
	s.gen++
	s.fileGen++
}

func (s *explorerSession) setFS(gen int, fs imagefs.FS) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		if fs != nil {
			_ = fs.Close()
		}
		return false
	}
	s.fs = fs
	return true
}

func (s *explorerSession) getFS() (int, imagefs.FS) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen, s.fs
}

func (s *explorerSession) nextFileCtx() (gen, fileGen int, ctx context.Context, fs imagefs.FS) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fileCancel != nil {
		s.fileCancel()
	}
	s.fileGen++
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	s.fileCancel = cancel
	return s.gen, s.fileGen, ctx, s.fs
}

// CloseExplorer cancels any in-flight explorer work and releases open layer
// files.
func (m *Model) CloseExplorer(u ggui.UI) {
	m.explorer.close()
	if u.Peek(m.ExploreOpen) {
		u.Set(m.ExploreOpen, false)
	}
}

func (m *Model) beginExplore(u ggui.UI, title, source string, tab int) (int, context.Context) {
	gen, ctx := m.explorer.reset()
	u.Set(m.ExploreTitle, title)
	u.Set(m.ExploreSource, source)
	u.Set(m.ExploreTab, tab)
	u.Set(m.ExploreLoading, true)
	u.Set(m.ExploreProgress, "")
	u.Set(m.ExploreErr, "")
	u.Set(m.ExploreDirErr, "")
	u.Set(m.ExploreFilesNote, "")
	u.Set(m.ExploreLayers, nil)
	u.Set(m.ExploreLayer, 0)
	u.Set(m.ExplorePath, "/")
	u.Set(m.ExploreQuery, "")
	u.Set(m.ExploreEntries, nil)
	u.Set(m.ExploreSelected, "")
	u.Set(m.ExplorePreview, FilePreview{})
	u.Set(m.ExploreInspect, tr("Loading…"))
	u.Set(m.ExploreOpen, true)
	return gen, ctx
}

// ExploreGVXImage opens the image explorer for a cached gvx sandbox image on tab.
func (m *Model) ExploreGVXImage(u ggui.UI, img rungv.Image, tab int) {
	ref := img.Ref()
	gen, ctx := m.beginExplore(u, ref, "GVX", tab)
	if m.Offline {
		u.Set(m.ExploreLoading, false)
		return
	}
	cacheDir := u.Peek(m.Engine).Info.LayerCacheDir
	if cacheDir == "" {
		cacheDir = rungv.ExpandHome(u.Peek(m.Settings).CacheDir)
	}
	c := m.Client()

	// Load inspect JSON in parallel.
	go func() {
		ictx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		body, err := c.InspectImage(ictx, ref)
		if err != nil {
			body = err.Error()
		}
		m.post(func(u ggui.UI) {
			curGen, _ := m.explorer.getFS()
			if curGen == gen {
				u.Set(m.ExploreInspect, body)
			}
		})
	}()

	// Open EROFS layers and read root directory.
	go func() {
		fs, err := imagefs.OpenGVX(cacheDir, img.ID, img.Digest)
		if err != nil {
			m.post(func(u ggui.UI) {
				curGen, _ := m.explorer.getFS()
				if curGen == gen {
					u.Set(m.ExploreLoading, false)
					u.Set(m.ExploreErr, err.Error())
				}
			})
			return
		}
		if !m.explorer.setFS(gen, fs) {
			return
		}
		entries, derr := fs.ReadDir(ctx, "/", 0)
		layers := fs.Layers()
		m.post(func(u ggui.UI) {
			curGen, _ := m.explorer.getFS()
			if curGen != gen {
				return
			}
			u.Set(m.ExploreLoading, false)
			if derr != nil {
				u.Set(m.ExploreErr, derr.Error())
				return
			}
			u.Set(m.ExploreLayers, layers)
			u.Set(m.ExploreEntries, entries)
		})
	}()
}

// ExploreDockerImage opens the image explorer for a Docker image on tab.
func (m *Model) ExploreDockerImage(u ggui.UI, img DockerImageRow, tab int) {
	ref := img.Ref()
	gen, ctx := m.beginExplore(u, ref, "Docker", tab)
	if m.Offline {
		u.Set(m.ExploreLoading, false)
		return
	}
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	cacheDir := u.Peek(m.Engine).Info.LayerCacheDir
	if cacheDir == "" {
		cacheDir = rungv.ExpandHome(u.Peek(m.Settings).CacheDir)
	}

	// Load inspect JSON in parallel.
	go func() {
		c, err := dockerapi.New(host)
		var body string
		if err != nil {
			body = err.Error()
		} else {
			defer c.Close()
			ictx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			body, err = c.InspectImagePlatform(ictx, img.ID, img.Platform())
			if err != nil {
				body = err.Error()
			}
		}
		m.post(func(u ggui.UI) {
			curGen, _ := m.explorer.getFS()
			if curGen == gen {
				u.Set(m.ExploreInspect, body)
			}
		})
	}()

	// Index image filesystem and layer history. Native
	// images share rungv's EROFS cache (fast per-layer browsing via OpenGVX),
	// with Docker API export fallback and history-only fallback for foreign
	// architectures.
	go func() {
		var (
			fs        imagefs.FS
			err       error
			filesNote string
		)
		if !img.ForeignArch() && cacheDir != "" {
			fs, err = imagefs.OpenGVX(cacheDir, img.ID, img.Digest)
		}
		if fs == nil && !img.ForeignArch() {
			var last time.Time
			fs, err = imagefs.OpenDocker(ctx, host, img.ID, func(n int) {
				if now := time.Now(); now.Sub(last) > 120*time.Millisecond {
					last = now
					msg := tr("Indexing image… %d entries", n)
					m.post(func(u ggui.UI) {
						curGen, _ := m.explorer.getFS()
						if curGen == gen {
							u.Set(m.ExploreProgress, msg)
						}
					})
				}
			})
		}
		if fs == nil {
			if ctx.Err() != nil {
				return
			}
			layers := fetchDockerImageLayers(ctx, host, img.ID)
			if img.ForeignArch() {
				filesNote = tr("Browsing files is not available for linux/%s images yet. Layer history and inspect JSON are available.", img.Arch)
			} else if len(layers) > 0 && err != nil {
				filesNote = err.Error()
			}
			m.post(func(u ggui.UI) {
				curGen, _ := m.explorer.getFS()
				if curGen != gen {
					return
				}
				u.Set(m.ExploreLoading, false)
				u.Set(m.ExploreProgress, "")
				if filesNote != "" {
					u.Set(m.ExploreLayers, layers)
					u.Set(m.ExploreFilesNote, filesNote)
					return
				}
				if err != nil {
					u.Set(m.ExploreErr, err.Error())
				}
			})
			return
		}
		if !m.explorer.setFS(gen, fs) {
			return
		}
		entries, derr := fs.ReadDir(ctx, "/", 0)
		layers := fs.Layers()
		m.post(func(u ggui.UI) {
			curGen, _ := m.explorer.getFS()
			if curGen != gen {
				return
			}
			u.Set(m.ExploreLoading, false)
			u.Set(m.ExploreProgress, "")
			u.Set(m.ExploreLayers, layers)
			if derr != nil {
				u.Set(m.ExploreDirErr, derr.Error())
				return
			}
			u.Set(m.ExploreEntries, entries)
		})
	}()
}

// fetchDockerImageLayers reads layer history from the Docker Engine API in
// oldest-first order for images whose filesystem cannot be indexed directly.
func fetchDockerImageLayers(ctx context.Context, host, imageID string) []imagefs.Layer {
	c, err := dockerapi.New(host)
	if err != nil {
		return nil
	}
	defer c.Close()
	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	hist, err := c.ImageHistory(hctx, imageID)
	if err != nil {
		return nil
	}
	layers := make([]imagefs.Layer, 0, len(hist))
	for _, h := range slices.Backward(hist) {
		var created time.Time
		if h.Created > 0 {
			created = time.Unix(h.Created, 0)
		}
		layers = append(layers, imagefs.Layer{
			Index:   len(layers) + 1,
			Digest:  h.ID,
			Size:    h.Size,
			Created: created,
			Command: imagefs.CleanCommand(h.CreatedBy),
			Empty:   h.Size == 0,
		})
	}
	return layers
}

// ExploreOpenDir navigates to dir in the active image filesystem.
func (m *Model) ExploreOpenDir(u ggui.UI, dir string) {
	dir = imagefs.CleanPath(dir)
	gen, fs := m.explorer.getFS()
	if fs == nil {
		return
	}
	layer := u.Peek(m.ExploreLayer)
	u.Set(m.ExplorePath, dir)
	u.Set(m.ExploreQuery, "")
	u.Set(m.ExploreDirErr, "")
	u.Set(m.ExploreSelected, "")
	u.Set(m.ExplorePreview, FilePreview{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		entries, err := fs.ReadDir(ctx, dir, layer)
		m.post(func(u ggui.UI) {
			curGen, _ := m.explorer.getFS()
			if curGen != gen || u.Peek(m.ExplorePath) != dir || u.Peek(m.ExploreLayer) != layer {
				return
			}
			if err != nil {
				u.Set(m.ExploreDirErr, err.Error())
				u.Set(m.ExploreEntries, nil)
				return
			}
			u.Set(m.ExploreDirErr, "")
			u.Set(m.ExploreEntries, entries)
		})
	}()
}

// ExploreUp moves to the parent directory.
func (m *Model) ExploreUp(u ggui.UI) {
	cur := u.Peek(m.ExplorePath)
	if cur == "" || cur == "/" {
		return
	}
	m.ExploreOpenDir(u, path.Dir(cur))
}

// ExploreSetLayer filters the Files view to layer (0 for merged all-layers)
// and reloads the current directory.
func (m *Model) ExploreSetLayer(u ggui.UI, layer int) {
	u.Set(m.ExploreLayer, layer)
	m.ExploreOpenDir(u, u.Peek(m.ExplorePath))
}

// ExploreBrowseLayer jumps from the Layers tab to the Files tab filtered to layer.
func (m *Model) ExploreBrowseLayer(u ggui.UI, layer int) {
	u.Set(m.ExploreLayer, layer)
	u.Set(m.ExploreTab, ExploreFiles)
	m.ExploreOpenDir(u, "/")
}

// ExploreSelectEntry opens a directory or previews a file/symlink.
func (m *Model) ExploreSelectEntry(u ggui.UI, e imagefs.Entry) {
	if e.Kind == imagefs.KindDir {
		m.ExploreOpenDir(u, e.Path)
		return
	}
	u.Set(m.ExploreSelected, e.Path)
	if e.Kind != imagefs.KindFile {
		u.Set(m.ExplorePreview, FilePreview{HasEntry: true, Entry: e})
		return
	}
	gen, fileGen, ctx, fs := m.explorer.nextFileCtx()
	if fs == nil {
		return
	}
	layer := u.Peek(m.ExploreLayer)
	u.Set(m.ExplorePreview, FilePreview{HasEntry: true, Entry: e, Loading: true, TotalSize: e.Size})
	go func() {
		fc, err := fs.ReadFile(ctx, e.Path, layer, previewMaxBytes)
		var prev FilePreview
		prev.HasEntry = true
		prev.Entry = e
		if err != nil {
			prev.Err = err.Error()
		} else {
			prev.TotalSize = fc.TotalSize
			prev.Binary = fc.Binary
			prev.Truncated = fc.Truncated
			if fc.Binary {
				prev.Body = imagefs.HexDump(fc.Data, hexPreviewBytes)
				prev.Language = "hex"
				if int64(len(fc.Data)) > hexPreviewBytes || fc.TotalSize > hexPreviewBytes {
					prev.Truncated = true
				}
			} else {
				prev.Body = string(fc.Data)
				prev.Language = imagefs.DetectLanguage(e.Name)
			}
		}
		m.post(func(u ggui.UI) {
			m.explorer.mu.Lock()
			ok := m.explorer.gen == gen && m.explorer.fileGen == fileGen
			m.explorer.mu.Unlock()
			if ok {
				u.Set(m.ExplorePreview, prev)
			}
		})
	}()
}

// ExploreFollowSymlink navigates to the resolved target of a symlink entry.
func (m *Model) ExploreFollowSymlink(u ggui.UI, e imagefs.Entry) {
	if e.Kind != imagefs.KindSymlink || e.Target == "" {
		return
	}
	target := imagefs.ResolveSymlink(e.Path, e.Target)
	gen, fs := m.explorer.getFS()
	if fs == nil {
		return
	}
	layer := u.Peek(m.ExploreLayer)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// Look up target in its parent directory to know whether it is a dir or file.
		parent := path.Dir(target)
		base := path.Base(target)
		if target == "/" {
			m.post(func(u ggui.UI) {
				curGen, _ := m.explorer.getFS()
				if curGen == gen {
					m.ExploreOpenDir(u, "/")
				}
			})
			return
		}
		siblings, err := fs.ReadDir(ctx, parent, layer)
		if err != nil {
			m.post(func(u ggui.UI) {
				curGen, _ := m.explorer.getFS()
				if curGen == gen {
					m.toastError(u, tr("Could not open %s", target), err)
				}
			})
			return
		}
		var found *imagefs.Entry
		for i := range siblings {
			if siblings[i].Name == base {
				found = &siblings[i]
				break
			}
		}
		m.post(func(u ggui.UI) {
			curGen, _ := m.explorer.getFS()
			if curGen != gen {
				return
			}
			if found == nil {
				m.toastError(u, tr("Could not open %s", target), fmt.Errorf("%s", tr("Target not found in image.")))
				return
			}
			if found.Kind == imagefs.KindDir {
				m.ExploreOpenDir(u, found.Path)
				return
			}
			u.Set(m.ExplorePath, parent)
			u.Set(m.ExploreQuery, "")
			u.Set(m.ExploreEntries, siblings)
			m.ExploreSelectEntry(u, *found)
		})
	}()
}

// filterExploreEntries filters entries by substring match on name.
func filterExploreEntries(entries []imagefs.Entry, q string) []imagefs.Entry {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return entries
	}
	var out []imagefs.Entry
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Name), q) {
			out = append(out, e)
		}
	}
	return out
}
