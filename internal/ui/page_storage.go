package ui

import (
	"cmp"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/engine"
	"github.com/ironpark/gvx-desktop/internal/localreg"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// Column sort keys for the Images and Volumes tables.
const (
	ImageSortRepo     = "repo"
	ImageSortTag      = "tag"
	ImageSortID       = "id"
	ImageSortPlatform = "platform"
	ImageSortCreated  = "created"
	ImageSortSize     = "size"

	VolumeSortName    = "name"
	VolumeSortDriver  = "driver"
	VolumeSortStatus  = "status"
	VolumeSortSize    = "size"
	VolumeSortCreated = "created"

	VolumeScopeAll    = "all"
	VolumeScopeInUse  = "inuse"
	VolumeScopeUnused = "unused"
)

func imageSortDefaultDesc(key string) bool {
	return key == ImageSortCreated || key == ImageSortSize
}

func volumeSortDefaultDesc(key string) bool {
	return key == VolumeSortSize || key == VolumeSortCreated
}

// ToggleImageSort cycles column sorting for the Images tables.
func (m *Model) ToggleImageSort(key string) {
	m.ImageSort.Set(nextTableSort(ggui.Peek(m.ImageSort), key, imageSortDefaultDesc(key)))
}

// ToggleLocalRegistrySort cycles column sorting for the Local Registry table.
func (m *Model) ToggleLocalRegistrySort(key string) {
	m.LocalRegistrySort.Set(nextTableSort(ggui.Peek(m.LocalRegistrySort), key, imageSortDefaultDesc(key)))
}

// ToggleVolumeSort cycles column sorting for the Volumes table.
func (m *Model) ToggleVolumeSort(key string) {
	m.VolumeSort.Set(nextTableSort(ggui.Peek(m.VolumeSort), key, volumeSortDefaultDesc(key)))
}

// parseSizeBytes parses a human-formatted size such as "142.2 MB", "1.28 GB",
// or "64MB" into bytes for numeric column sorting.
func parseSizeBytes(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "—" {
		return 0, false
	}
	// Strip any trailing percentage like "637.4 MB (5%)".
	if i := strings.IndexByte(s, '('); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	val, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || val < 0 {
		return 0, false
	}
	unit := strings.ToLower(strings.TrimSpace(s[i:]))
	var mult float64
	switch unit {
	case "", "b":
		mult = 1
	case "k", "kb":
		mult = 1e3
	case "ki", "kib":
		mult = 1 << 10
	case "m", "mb":
		mult = 1e6
	case "mi", "mib":
		mult = 1 << 20
	case "g", "gb":
		mult = 1e9
	case "gi", "gib":
		mult = 1 << 30
	case "t", "tb":
		mult = 1e12
	case "ti", "tib":
		mult = 1 << 40
	default:
		return 0, false
	}
	return int64(val * mult), true
}

// parseStorageTime parses timestamps written by rungv or RFC 3339.
func parseStorageTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func storageTabHeader(label string, count ggui.Readable[string]) ggui.Widget {
	return tabHead(label, count)
}

func storageActionGroup(buttons ...ggui.Widget) ggui.Widget {
	return widget.Row(buttons...).Gap(6).Align(widget.AlignCenter)
}

// ---- Images -------------------------------------------------------------

var imageCols = []listCol{
	{flex: 2.2}, {flex: 0.9}, {width: 112}, {width: 112}, {width: 96, right: true}, {width: 100},
}

var localRegCols = []listCol{
	{flex: 1.8}, {flex: 0.8}, {width: 112}, {width: 120}, {width: 108}, {width: 92, right: true}, {width: 100},
}

func cachedImageRowsFromModel(m *Model) []cachedImageRow {
	open := m.ContainersOpen.Get()
	dl := m.DockerImages.Get()
	gl := m.Images.Get()
	if useDockerForCachedImages(open, dl, gl) {
		drows := dockerImageRows(dl.Items)
		out := make([]cachedImageRow, len(drows))
		for i, d := range drows {
			out[i] = cachedImageRow{docker: d, sizeText: formatBytes(d.Size)}
		}
		return out
	}
	out := make([]cachedImageRow, len(gl.Items))
	for i, g := range gl.Items {
		out[i] = gvxToCachedRow(g)
	}
	return out
}

func imagesPage(m *Model) ggui.Widget {
	registry := ggui.Map(m.ImageView, func(v int) bool { return v == ImagesRegistry })

	cachedCount := ggui.Derived(func() string { return itoa(len(cachedImageRowsFromModel(m))) })
	regCount := ggui.Map(m.LocalRegistryImages, func(l Listing[localreg.ImageEntry]) string { return itoa(len(l.Items)) })

	// The engine's images and gvx's own cache are one list: they share the
	// layer cache, and an image is in both.
	tab := ggui.Bind(func() int {
		if m.ImageView.Get() == ImagesRegistry {
			return 1
		}
		return 0
	}, func(i int) {
		if i == 1 {
			m.ImageView.Set(ImagesRegistry)
		} else {
			m.ImageView.Set(ImagesGVX)
		}
	})
	tabs := ui.Tabs(tab,
		ui.Tab(tr("Cached Images"), nil).Header(storageTabHeader(tr("Cached Images"), cachedCount)),
		ui.Tab(tr("Local Registry"), nil).Header(storageTabHeader(tr("Local Registry"), regCount)),
	).Line().Name(tr("Image sources"))

	actions := ggui.View(registry, func(registry bool) ggui.Widget {
		if registry {
			return storageActionGroup(
				tip(iconButton(lucide.RefreshCw, tr("Refresh local registry"), m.LoadLocalRegistry), tr("Refresh")),
				ui.Button(tr("Prune"), m.AskPruneLocalRegistry).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Eraser, 14)).BindDisabled(ggui.Derived(func() bool {
					return m.BusyOps.Get()["lreg:prune"] || m.LocalRegistry.Get().ReclaimableBytes == 0
				})),
				ui.Button(tr("Copy address"), func() { m.Copy(recipes.RegistryLocal(), recipes.RegistryLocal()) }).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Copy, 14)),
			)
		}
		return storageActionGroup(
			tip(iconButton(lucide.RefreshCw, tr("Refresh images"), func() {
				m.LoadImages()
				m.LoadDockerImages()
				m.LoadDisk()
			}), tr("Refresh")),
			ui.Button(tr("Prune"), m.AskPruneCachedImages).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Eraser, 14)).BindDisabled(ggui.Map(m.BusyOps, func(b map[string]bool) bool {
				return b["img:prune"] || b["dimg:prune"]
			})),
			ui.Button(tr("Pull image"), func() {
				if ggui.Peek(m.ContainersOpen) {
					m.OpenDockerPull("")
				} else {
					m.OpenPull("")
				}
			}).Size(ui.ButtonSmall).Icon(glyph(lucide.Download, 14)),
		)
	})

	tools := ggui.View(registry, func(registry bool) ggui.Widget {
		if registry {
			return quietFilter(m.LocalRegistryQuery, tr("Filter"), tr("Filter local registry images"))
		}
		return widget.Row(
			quietSwitch(m.ImageUnusedOnly, tr("Unused only")),
			quietFilter(m.ImageQuery, tr("Filter"), tr("Filter images")),
		).Gap(16).Align(widget.AlignCenter)
	})

	body := ggui.View(registry, func(registry bool) ggui.Widget {
		if registry {
			return localRegistryImagesView(m)
		}
		return cachedImagesView(m)
	})

	summary := ggui.Map(m.Disk, func(d []rungv.DiskUsage) string { return diskSummary(d, "Images") })
	return widget.Column(
		pageTitleBar(tr("Images"), summary, actions),
		tabBar(tabs, tools),
		widget.Expanded(body),
	).Stretch()
}

type cachedImageRow struct {
	docker   DockerImageRow
	gvx      rungv.Image
	fromGVX  bool
	sizeText string
}

func (r cachedImageRow) Key() string {
	if r.fromGVX {
		return r.gvx.Key()
	}
	return r.docker.Key()
}

func (r cachedImageRow) Ref() string {
	if r.fromGVX {
		return r.gvx.Ref()
	}
	return r.docker.Ref()
}

func (r cachedImageRow) sizeBytes() (int64, bool) {
	if !r.fromGVX {
		return r.docker.Size, true
	}
	return parseSizeBytes(r.gvx.Size)
}

func (r cachedImageRow) createdUnix() (int64, bool) {
	if !r.fromGVX {
		if r.docker.Created == 0 {
			return 0, false
		}
		return r.docker.Created, true
	}
	if t, ok := parseStorageTime(r.gvx.CreatedAt); ok {
		return t.Unix(), true
	}
	return 0, false
}

func useDockerForCachedImages(open bool, dl Listing[dockerapi.Image], gl Listing[rungv.Image]) bool {
	return open && dl.Loaded && dl.Err == "" && (len(dl.Items) > 0 || !gl.Loaded || len(gl.Items) == 0)
}

func gvxToCachedRow(img rungv.Image) cachedImageRow {
	dangling := img.Repository == "" || img.Repository == "<none>" || img.Tag == "" || img.Tag == "<none>"
	shortID := strings.TrimPrefix(img.ID, "sha256:")
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	return cachedImageRow{
		docker: DockerImageRow{
			ID:         img.ID,
			ShortID:    shortID,
			Repository: img.Repository,
			Tag:        img.Tag,
			Digest:     img.Digest,
			Dangling:   dangling,
		},
		gvx:      img,
		fromGVX:  true,
		sizeText: formatSize(img.Size),
	}
}

func filterCachedImages(rows []cachedImageRow, q string) []cachedImageRow {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return rows
	}
	var out []cachedImageRow
	for _, r := range rows {
		d := r.docker
		if strings.Contains(strings.ToLower(d.Repository+":"+d.Tag+" "+d.Arch+" "+d.ShortID+" "+d.ID), q) {
			out = append(out, r)
		}
	}
	return out
}

func isNoneLabel(s string) bool {
	return s == "" || s == "<none>"
}

func sortCachedImages(rows []cachedImageRow, sort TableSort) []cachedImageRow {
	if sort.Key == "" || len(rows) < 2 {
		return rows
	}
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(a, b cachedImageRow) int {
		var c int
		switch sort.Key {
		case ImageSortRepo:
			ar, br := strings.ToLower(a.docker.Repository), strings.ToLower(b.docker.Repository)
			c = cmpOptional(ar, !isNoneLabel(a.docker.Repository), br, !isNoneLabel(b.docker.Repository), sort.Desc)
		case ImageSortTag:
			at, bt := strings.ToLower(a.docker.Tag), strings.ToLower(b.docker.Tag)
			c = cmpOptional(at, !isNoneLabel(a.docker.Tag), bt, !isNoneLabel(b.docker.Tag), sort.Desc)
		case ImageSortID:
			c = cmpDirection(strings.Compare(strings.ToLower(a.docker.ShortID), strings.ToLower(b.docker.ShortID)), sort.Desc)
		case ImageSortCreated:
			ac, aOK := a.createdUnix()
			bc, bOK := b.createdUnix()
			c = cmpOptional(ac, aOK, bc, bOK, sort.Desc)
		case ImageSortSize:
			as, aOK := a.sizeBytes()
			bs, bOK := b.sizeBytes()
			c = cmpOptional(as, aOK, bs, bOK, sort.Desc)
		}
		if c != 0 {
			return c
		}
		if c = strings.Compare(strings.ToLower(a.Ref()), strings.ToLower(b.Ref())); c != 0 {
			return c
		}
		return strings.Compare(a.Key(), b.Key())
	})
	return out
}

func sortLocalRegistryImages(rows []localreg.ImageEntry, sort TableSort) []localreg.ImageEntry {
	if sort.Key == "" || len(rows) < 2 {
		return rows
	}
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(a, b localreg.ImageEntry) int {
		var c int
		switch sort.Key {
		case ImageSortRepo:
			c = cmpDirection(strings.Compare(strings.ToLower(a.Repository), strings.ToLower(b.Repository)), sort.Desc)
		case ImageSortTag:
			c = cmpDirection(strings.Compare(strings.ToLower(a.Tag), strings.ToLower(b.Tag)), sort.Desc)
		case ImageSortID:
			c = cmpDirection(strings.Compare(strings.ToLower(a.ShortDigest()), strings.ToLower(b.ShortDigest())), sort.Desc)
		case ImageSortPlatform:
			ap, bp := strings.ToLower(strings.Join(a.Platforms, ", ")), strings.ToLower(strings.Join(b.Platforms, ", "))
			c = cmpOptional(ap, ap != "", bp, bp != "", sort.Desc)
		case ImageSortCreated:
			c = cmpOptional(a.UpdatedAt.Unix(), !a.UpdatedAt.IsZero(), b.UpdatedAt.Unix(), !b.UpdatedAt.IsZero(), sort.Desc)
		case ImageSortSize:
			c = cmpDirection(cmp.Compare(a.Size, b.Size), sort.Desc)
		}
		if c != 0 {
			return c
		}
		return strings.Compare(a.Key(), b.Key())
	})
	return out
}

func imageHeads(m *Model, selectAll ggui.Widget) ggui.Widget {
	head := func(title, key string, right bool) ggui.Widget {
		return sortHead(title, key, right, m.ImageSort, func() { m.ToggleImageSort(key) })
	}
	return listHeadWidgets(listGutter, imageCols, selectAll,
		head(tr("Repository"), ImageSortRepo, false),
		head(tr("Tag"), ImageSortTag, false),
		head(tr("Image ID"), ImageSortID, false),
		head(tr("Created"), ImageSortCreated, false),
		head(tr("Size"), ImageSortSize, true),
		dimText(""),
	)
}

func imageTagCell(tag ggui.Readable[string]) ggui.Widget {
	return ggui.View(tag, func(t string) ggui.Widget {
		w := ui.Mono(t).Size(12).NoWrap().Ellipsis()
		if isNoneLabel(t) {
			return w.Color(colorDim)
		}
		return w.Color(colorGray)
	})
}

func imageIDCell(id ggui.Readable[string]) ggui.Widget {
	return ui.MonoOf(id).Size(12).Color(colorDim).NoWrap().Ellipsis()
}

func imageSizeCell(sz ggui.Readable[string]) ggui.Widget {
	return widget.TextOf(sz).Size(13).NoWrap()
}

// cachedImagesView is the unified shared-cache image view shown in the default
// unified list, combining GVX sandbox actions and Docker/Kubernetes
// actions in one flat sortable table without requiring the Docker API to browse
// local cache.
func cachedImagesView(m *Model) ggui.Widget {
	all := ggui.Derived(func() []cachedImageRow {
		return cachedImageRowsFromModel(m)
	}).WithEqual(nil)
	visible := ggui.Derived(func() []cachedImageRow {
		rows := filterCachedImages(all.Get(), m.ImageQuery.Get())
		if m.ImageUnusedOnly.Get() {
			ctrs := m.DockerContainers.Get().Items
			sbs := m.Rows.Get()
			var unused []cachedImageRow
			for _, r := range rows {
				if len(dockerImageAllUsers(ctrs, sbs, r.docker)) == 0 {
					unused = append(unused, r)
				}
			}
			rows = unused
		}
		return sortCachedImages(rows, m.ImageSort.Get())
	}).WithEqual(nil)

	checked := newBulkSelection()
	checkedItems := ggui.Combine(visible, checked, func(rows []cachedImageRow, sel map[string]bool) []cachedImageRow {
		return selectedItems(rows, sel, cachedImageRow.Key, nil)
	}).WithEqual(nil)
	checkedCount := ggui.Map(checkedItems, func(rows []cachedImageRow) int { return len(rows) })
	ticks := selectCheckboxColumn(visible, checked, cachedImageRow.Key, cachedImageRow.Ref, nil)

	explore := func(row cachedImageRow, tab int) {
		if row.fromGVX {
			m.ExploreGVXImage(row.gvx, tab)
		} else {
			m.ExploreDockerImage(row.docker, tab)
		}
	}
	removeRow := func(row cachedImageRow) {
		if row.fromGVX {
			users := sandboxImageUsers(ggui.Peek(m.Rows), row.docker)
			m.AskRemoveImageWithUsers(row.gvx, users)
		} else {
			m.AskRemoveCachedImage(row.docker)
		}
	}

	bulkBar := ggui.If(ggui.Map(checkedCount, func(n int) bool { return n > 0 }), func() ggui.Widget {
		bulkRemove := ui.Button(tr("Remove…"), func() {
			m.AskRemoveCachedImages(ggui.Peek(checkedItems), func() { clearSelection(checked) })
		}).Destructive().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.Trash, 13)).BindDisabled(ggui.Map(m.BusyOps, func(b map[string]bool) bool {
			return b["dimg:bulk"]
		}))
		return widget.Box(bulkActionStrip(checkedCount, func() { clearSelection(checked) }, bulkRemove)).Pad(8, pageSide, 0, pageSide)
	})

	heads := imageHeads(m, ticks.Header)

	nav := &rowNav{}
	step := func(key string) func(int) {
		return func(by int) {
			rows := ggui.Peek(visible)
			at := slices.IndexFunc(rows, func(r cachedImageRow) bool { return r.Key() == key })
			if i := at + by; at >= 0 && i >= 0 && i < len(rows) {
				nav.claim = rows[i].Key()
			}
		}
	}

	list := widget.EachKeyed(visible, cachedImageRow.Key, func(it widget.EachItem[cachedImageRow]) ggui.Widget {
		r := it.Value
		init := it.Initial()
		key := init.Key()

		repoWidget := func() ggui.Widget {
			type repoCell struct {
				repo      string
				dangling  bool
				users     string
				arch      string
				foreign   bool
				microVM   bool
				vmMatched bool
			}
			return ggui.View(ggui.Derived(func() repoCell {
				row := r.Get()
				ctrs := m.DockerContainers.Get()
				set := m.Settings.Get()
				users := dockerImageAllUsers(ctrs.Items, m.Rows.Get(), row.docker)
				microVM := set.MicroVMContainers
				return repoCell{
					repo:      row.docker.Repository,
					dangling:  isNoneLabel(row.docker.Repository),
					users:     strings.Join(users, ", "),
					arch:      row.docker.Arch,
					foreign:   row.docker.ForeignArch(),
					microVM:   microVM,
					vmMatched: microVM && !row.docker.ForeignArch() && row.docker.Pullable() && engine.MatchMicroVMImage(set.MicroVMImages, row.Ref()),
				}
			}), func(info repoCell) ggui.Widget {
				iconColor := colorGray
				nameText := widget.Text(info.repo).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()
				if info.dangling {
					iconColor = colorDim
					nameText = widget.Text(info.repo).Size(13).Color(colorDim).NoWrap().Ellipsis()
				}
				parts := []ggui.Widget{
					glyph(lucide.Layers, 15).Color(iconColor),
					widget.Flexible(tip(nameText, info.repo)),
				}
				if info.foreign {
					badgeTip := tr("Built for linux/%s; cannot be run in a sandbox yet.", info.arch)
					if info.microVM && info.arch == "amd64" {
						badgeTip = tr("Built for linux/amd64; runs in a Rosetta micro-VM.")
					}
					parts = append(parts, tip(ui.Badge(info.arch).Outline(), badgeTip))
				}
				if info.vmMatched {
					parts = append(parts, tip(ui.Badge("micro-VM").Outline(), tr("Runs in a Linux micro-VM automatically.")))
				}
				if info.users != "" {
					parts = append(parts, tip(ui.Badge(tr("In use")).Outline(), tr("Used by %s", info.users)))
				}
				return widget.Row(parts...).Gap(8).Align(widget.AlignCenter)
			})
		}()

		createdWidget := quietText(ggui.Combine(r, m.Now, func(row cachedImageRow, now time.Time) string {
			if row.fromGVX {
				return imageAge(row.gvx, now)
			}
			if row.docker.Created == 0 {
				return "—"
			}
			return since(time.Unix(row.docker.Created, 0), now)
		}))

		actionsWidget := func() ggui.Widget {
			type actState struct {
				row            cachedImageRow
				busy           bool
				containersOpen bool
				microVM        bool
				vmExact        bool
			}
			return ggui.View(ggui.Derived(func() actState {
				row := r.Get()
				b := m.BusyOps.Get()
				set := m.Settings.Get()
				busy := b["dimg:"+row.docker.Key()]
				if row.fromGVX {
					busy = b["img:"+row.gvx.Key()]
				}
				normRef := engine.NormalizeMicroVMImagePattern(row.Ref())
				return actState{
					row:            row,
					busy:           busy,
					containersOpen: m.ContainersOpen.Get(),
					microVM:        set.MicroVMContainers,
					vmExact:        normRef != "" && slices.Contains(set.MicroVMImages, normRef),
				}
			}), func(st actState) ggui.Widget {
				row := st.row
				img := row.docker
				ref := row.Ref()
				canRun := img.Pullable() && !img.ForeignArch()
				entries := []ggui.Widget{
					ui.MenuItem(tr("Browse files"), func() { explore(row, ExploreFiles) }),
					ui.MenuItem(tr("Run…"), func() { m.NewSandbox(ref) }).Disabled(!canRun),
					ui.MenuItem(tr("Inspect"), func() { explore(row, ExploreInspect) }),
					ui.MenuItem(tr("Pull again"), func() {
						if row.fromGVX || !st.containersOpen {
							m.OpenPull(ref)
						} else {
							m.OpenDockerPull(ref)
						}
						m.Pull()
					}).Disabled(!img.Pullable()),
					ui.MenuSeparator(),
					ui.MenuItem(tr("Load into cluster"), func() { m.LoadIntoCluster(img) }).Disabled(!canRun || !st.containersOpen),
					ui.MenuItem(tr("Push to local registry"), func() { m.PushToRegistry(img) }).Disabled(!img.Pullable() || !st.containersOpen),
					ui.MenuSeparator(),
					ui.MenuItem(tr("Copy reference"), func() { m.Copy(ref, ref) }),
					ui.MenuItem(tr("Copy ID"), func() { m.Copy(img.ID, img.ShortID) }),
				}
				if !img.ForeignArch() {
					entries = append(entries, ui.MenuItem(tr("Copy docker run command"), func() { m.Copy("docker run --rm -it "+ref, "docker run") }))
					if st.microVM && img.EffectiveArch() == "arm64" {
						entries = append(entries, ui.MenuItem(tr("Copy docker run (--runtime=microvm)"), func() { m.Copy("docker run --rm -it --runtime=microvm "+ref, "docker run") }))
						if img.Pullable() {
							if st.vmExact {
								entries = append(entries, ui.MenuItem(tr("Stop running in micro-VM"), func() { m.RemoveMicroVMImage(ref) }))
							} else {
								entries = append(entries, ui.MenuItem(tr("Always run in micro-VM"), func() { m.AddMicroVMImage(ref) }))
							}
						}
					}
				} else if st.microVM && img.Arch == "amd64" {
					entries = append(entries, ui.MenuItem(tr("Copy docker run command"), func() { m.Copy("docker run --rm -it --platform linux/amd64 "+ref, "docker run") }))
				}
				entries = append(entries,
					ui.MenuSeparator(),
					ui.MenuItem(tr("Remove…"), func() { removeRow(row) }).Destructive().Disabled(st.busy),
				)
				return widget.Row(
					tip(iconButton(lucide.FolderSearch, tr("Browse files of %s", ref), func() { explore(row, ExploreFiles) }), tr("Browse files")),
					tip(iconButton(lucide.Play, tr("Run %s", ref), func() { m.NewSandbox(ref) }).Disabled(!canRun), tr("Run in a new sandbox")),
					moreMenu(tr("More actions for %s", ref), entries...),
				).Gap(2)
			})
		}()

		cells := listCells(imageCols,
			repoWidget,
			imageTagCell(ggui.Map(r, func(row cachedImageRow) string { return row.docker.Tag })),
			imageIDCell(ggui.Map(r, func(row cachedImageRow) string { return row.docker.ShortID })),
			createdWidget,
			imageSizeCell(ggui.Map(r, func(row cachedImageRow) string { return row.sizeText })),
		)
		return listRow(init.Ref(), cells, func() {
			row := ggui.Peek(r)
			m.SelectedImage.Set(row.Key())
			explore(row, ExploreFiles)
		}).
			Named(ggui.Map(r, cachedImageRow.Ref)).
			Selected(ggui.Map(m.SelectedImage, func(sel string) bool { return sel == key })).
			Lead(ticks.Cell(r)).
			Actions(actionsWidget).
			Nav(nav, key, step(key))
	}).Stretch()

	type cachedViewState struct {
		state int // 0: table, 1: empty, 2: error, 3: loading, 4: filtered
		err   string
	}
	state := ggui.Derived(func() cachedViewState {
		open := m.ContainersOpen.Get()
		dl := m.DockerImages.Get()
		gl := m.Images.Get()
		if useDockerForCachedImages(open, dl, gl) {
			if len(dl.Items) == 0 {
				return cachedViewState{state: 1}
			}
			if len(visible.Get()) == 0 {
				return cachedViewState{state: 4}
			}
			return cachedViewState{state: 0}
		}
		switch {
		case gl.Err != "":
			return cachedViewState{state: 2, err: gl.Err}
		case len(gl.Items) > 0:
			if len(visible.Get()) == 0 {
				return cachedViewState{state: 4}
			}
			return cachedViewState{state: 0}
		case gl.Loaded:
			if open && dl.Err != "" {
				return cachedViewState{state: 2, err: dl.Err}
			}
			return cachedViewState{state: 1}
		case open && dl.Err != "":
			return cachedViewState{state: 2, err: dl.Err}
		default:
			return cachedViewState{state: 3}
		}
	})
	return widget.Column(
		bulkBar,
		widget.Expanded(ggui.View(state, func(st cachedViewState) ggui.Widget {
			switch st.state {
			case 1:
				return widget.Center(ui.EmptyState(tr("No images cached"), tr("Pull an image, or start a sandbox: a missing image is pulled on first run.")).
					Media(glyph(lucide.Layers, 32).Color(colorGray)).
					Action(ui.Button(tr("Pull an image"), func() {
						if ggui.Peek(m.ContainersOpen) {
							m.OpenDockerPull("")
						} else {
							m.OpenPull("")
						}
					}).Icon(glyph(lucide.Download, 16))))
			case 2:
				return widget.Box(ui.Alert(tr("Could not list images"), st.err).Destructive().Icon(icons.Alert)).Pad(16, pageSide)
			case 3:
				return widget.Center(widget.Row(ui.Spinner(), ui.Caption(tr("Reading the image cache…"))).Gap(8))
			case 4:
				return widget.Center(widget.Column(
					ui.Caption(tr("No images match the current filter.")),
					ui.Button(tr("Clear filter"), func() {
						m.ImageQuery.Set("")
						m.ImageUnusedOnly.Set(false)
					}).Outline().Size(ui.ButtonExtraSmall),
				).Gap(10).Align(widget.AlignCenter))
			}
			return widget.Column(
				widget.Box(heads).Pad(0, pageSide),
				widget.Expanded(widget.Scroll(widget.Box(list).Pad(2, pageSide, 16, pageSide))),
			).Stretch()
		})),
	).Stretch()
}

func localRegistryImagesView(m *Model) ggui.Widget {
	type cardState struct {
		mode         string
		running      bool
		legacyActive bool
		legacyPaused bool
		err          string
	}
	cs := ggui.Derived(func() cardState {
		st := m.LocalRegistry.Get()
		return cardState{
			mode:         m.Settings.Get().LocalRegistryMode(),
			running:      st.Running,
			legacyActive: st.LegacyActive,
			legacyPaused: st.LegacyPaused,
			err:          st.Err,
		}
	})
	modeBind := ggui.Bind(func() string {
		return m.Settings.Get().LocalRegistryMode()
	}, m.SetLocalRegistryMode)

	endpointPill := func(label, addr string) ggui.Widget {
		return tip(
			ui.ButtonWith(widget.Row(
				ui.Caption(label).Size(11).NoWrap(),
				ui.Mono(addr).Size(12).NoWrap(),
				glyph(lucide.Copy, 12).Color(colorGray),
			).Gap(6).Align(widget.AlignCenter), func() {
				m.Copy(addr, addr)
			}).Outline().Size(ui.ButtonExtraSmall).Name(tr("Copy %s", addr)),
			tr("Copy %s", addr),
		)
	}

	statusStrip := ggui.View(cs, func(st cardState) ggui.Widget {
		var dotColor color.Color = colorGray
		statusTitle := tr("Stopped (starts automatically)")
		switch {
		case st.legacyActive:
			dotColor = colorAmber
			if st.legacyPaused {
				statusTitle = tr("Legacy registry sandbox (paused)")
			} else {
				statusTitle = tr("Served by legacy registry sandbox")
			}
		case st.err != "":
			dotColor = colorRed
			statusTitle = tr("Could not start local registry")
		case st.running:
			dotColor = colorGreen
			statusTitle = tr("Running on %s", recipes.RegistryLocal())
		case st.mode == store.LocalRegistryOff:
			dotColor = colorGray
			statusTitle = tr("Local registry is off")
		}

		var controls []ggui.Widget
		if st.err != "" {
			controls = append(controls, ui.Button(tr("Retry"), m.RetryLocalRegistry).Outline().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.RefreshCw, 13)))
		}
		if st.legacyActive {
			controls = append(controls, ui.Button(tr("Open sandbox"), func() {
				if r, ok := m.RecipeSandbox(ggui.Peek(m.Rows), recipes.Registry); ok {
					m.ShowSandbox(r.Spec.ID, connectTab)
				}
			}).Outline().Size(ui.ButtonExtraSmall))
		}
		controls = append(controls,
			endpointPill(tr("Host CLI"), recipes.RegistryLocal()),
			endpointPill(tr("Cluster / Docker"), recipes.RegistryHost()),
			ui.ToggleGroup(modeBind).
				Options([]string{store.LocalRegistryAuto, store.LocalRegistryOn, store.LocalRegistryOff}).
				Format(localRegistryShortModeName).
				Outline().Size(ui.ButtonExtraSmall).Spacing(0).
				Name(tr("Local registry mode")),
		)

		rows := []ggui.Widget{
			widget.Row(
				dot(dotColor, 7),
				widget.Expanded(widget.Text(statusTitle).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()),
				widget.Row(controls...).Gap(8).Align(widget.AlignCenter),
			).Gap(10).Align(widget.AlignCenter),
		}
		if st.err != "" {
			rows = append(rows, widget.Row(
				glyph(lucide.TriangleExclamationPoint, 13).Color(colorRed),
				widget.Expanded(ui.Caption(st.err).Size(12).Color(colorRed)),
			).Gap(8).Align(widget.AlignStart))
		} else if st.legacyActive {
			rows = append(rows, ui.Caption(tr("The built-in registry yields %s while the legacy registry sandbox is active.", recipes.RegistryLocal())).Size(12))
		}
		return widget.Box(widget.Column(
			widget.Box(widget.Column(rows...).Gap(8).Stretch()).Pad(10, 0),
			hairline(),
		).Stretch()).Pad(0, pageSide)
	})

	visible := ggui.Derived(func() []localreg.ImageEntry {
		rows := filterLocalRegistryImages(m.LocalRegistryImages.Get().Items, m.LocalRegistryQuery.Get())
		return sortLocalRegistryImages(rows, m.LocalRegistrySort.Get())
	}).WithEqual(nil)

	checked := newBulkSelection()
	checkedItems := ggui.Combine(visible, checked, func(rows []localreg.ImageEntry, sel map[string]bool) []localreg.ImageEntry {
		return selectedItems(rows, sel, localreg.ImageEntry.Key, nil)
	}).WithEqual(nil)
	checkedCount := ggui.Map(checkedItems, func(rows []localreg.ImageEntry) int { return len(rows) })
	ticks := selectCheckboxColumn(visible, checked, localreg.ImageEntry.Key, localreg.ImageEntry.Key, nil)

	bulkBar := ggui.If(ggui.Map(checkedCount, func(n int) bool { return n > 0 }), func() ggui.Widget {
		bulkDelete := ui.Button(tr("Delete…"), func() {
			m.AskDeleteLocalRegistryImages(ggui.Peek(checkedItems), func() { clearSelection(checked) })
		}).Destructive().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.Trash, 13)).BindDisabled(ggui.Map(m.BusyOps, func(b map[string]bool) bool {
			return b["lreg:bulk"]
		}))
		return widget.Box(bulkActionStrip(checkedCount, func() { clearSelection(checked) }, bulkDelete)).Pad(8, pageSide, 0, pageSide)
	})

	head := func(title, key string, right bool) ggui.Widget {
		return sortHead(title, key, right, m.LocalRegistrySort, func() { m.ToggleLocalRegistrySort(key) })
	}
	heads := listHeadWidgets(listGutter, localRegCols, ticks.Header,
		head(tr("Repository"), ImageSortRepo, false),
		head(tr("Tag"), ImageSortTag, false),
		head(tr("Digest"), ImageSortID, false),
		head(tr("Platform"), ImageSortPlatform, false),
		head(tr("Updated"), ImageSortCreated, false),
		head(tr("Size"), ImageSortSize, true),
		dimText(""),
	)

	list := widget.EachKeyed(visible, localreg.ImageEntry.Key, func(it widget.EachItem[localreg.ImageEntry]) ggui.Widget {
		r := it.Value
		init := it.Initial()
		key := init.Key()

		repoWidget := widget.Row(
			glyph(lucide.Layers, 15).Color(colorGray),
			widget.Flexible(widget.TextOf(ggui.Map(r, func(e localreg.ImageEntry) string { return e.Repository })).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis()),
		).Gap(8).Align(widget.AlignCenter)

		actionsWidget := func() ggui.Widget {
			type lregActState struct {
				img  localreg.ImageEntry
				busy bool
			}
			return ggui.View(ggui.Combine(r, m.BusyOps, func(img localreg.ImageEntry, b map[string]bool) lregActState {
				return lregActState{img: img, busy: b["lreg:"+img.Key()]}
			}), func(st lregActState) ggui.Widget {
				img := st.img
				k := img.Key()
				clusterRef := img.Ref(recipes.RegistryHost())
				localRef := img.Ref(recipes.RegistryLocal())
				return widget.Row(
					tip(iconButton(lucide.Copy, tr("Copy %s", clusterRef), func() { m.Copy(clusterRef, clusterRef) }), tr("Copy cluster reference")),
					tip(iconButton(lucide.Trash, tr("Delete %s", k), func() { m.AskDeleteLocalRegistryImage(img) }).Disabled(st.busy), tr("Delete")),
					moreMenu(tr("More actions for %s", k),
						ui.MenuItem(tr("Copy cluster reference"), func() { m.Copy(clusterRef, clusterRef) }),
						ui.MenuItem(tr("Copy local reference"), func() { m.Copy(localRef, localRef) }),
						ui.MenuItem(tr("Copy docker pull command"), func() { m.Copy("docker pull "+localRef, "docker pull") }),
						ui.MenuItem(tr("Copy digest"), func() { m.Copy(img.Digest, img.ShortDigest()) }),
						ui.MenuSeparator(),
						ui.MenuItem(tr("Delete…"), func() { m.AskDeleteLocalRegistryImage(img) }).Destructive().Disabled(st.busy),
					),
				).Gap(2)
			})
		}()

		cells := listCells(localRegCols,
			repoWidget,
			imageTagCell(ggui.Map(r, func(e localreg.ImageEntry) string { return e.Tag })),
			imageIDCell(ggui.Map(r, func(e localreg.ImageEntry) string { return e.ShortDigest() })),
			quietText(ggui.Map(r, func(e localreg.ImageEntry) string {
				if len(e.Platforms) == 0 {
					return "—"
				}
				return strings.Join(e.Platforms, ", ")
			})),
			quietText(ggui.Combine(r, m.Now, func(e localreg.ImageEntry, now time.Time) string {
				if e.UpdatedAt.IsZero() {
					return "—"
				}
				return since(e.UpdatedAt, now)
			})),
			imageSizeCell(ggui.Map(r, func(e localreg.ImageEntry) string { return formatBytes(e.Size) })),
		)
		return listRow(key, cells, func() { m.SelectedLocalRegistryImage.Set(key) }).
			Named(ggui.Map(r, localreg.ImageEntry.Key)).
			Selected(ggui.Map(m.SelectedLocalRegistryImage, func(sel string) bool { return sel == key })).
			Lead(ticks.Cell(r)).
			Actions(actionsWidget)
	}).Stretch()

	type lregBodyState struct {
		state int // 0: table, 1: empty, 2: error, 3: loading, 4: off-empty, 5: filtered
		err   string
	}
	bodyState := ggui.Derived(func() lregBodyState {
		l := m.LocalRegistryImages.Get()
		reg := m.LocalRegistry.Get()
		mode := m.Settings.Get().LocalRegistryMode()
		switch {
		case l.Err != "":
			return lregBodyState{state: 2, err: l.Err}
		case len(l.Items) > 0:
			if len(visible.Get()) == 0 {
				return lregBodyState{state: 5}
			}
			return lregBodyState{state: 0}
		case !l.Loaded && l.Loading:
			return lregBodyState{state: 3}
		case mode == store.LocalRegistryOff && !reg.LegacyActive:
			return lregBodyState{state: 4}
		default:
			return lregBodyState{state: 1}
		}
	})
	body := ggui.View(bodyState, func(st lregBodyState) ggui.Widget {
		switch st.state {
		case 1:
			pushCmd := "docker push " + recipes.RegistryLocal() + "/myapp:dev"
			return widget.Center(ui.EmptyState(
				tr("No images in the local registry"),
				tr("Push from Images → Push to local registry, or run docker push %s/myapp:dev. For one-off loads into k3s without tagging, use Load into cluster.", recipes.RegistryLocal()),
			).Media(glyph(lucide.Warehouse, 32).Color(colorGray)).
				Action(ui.Button(tr("Copy push command"), func() { m.Copy(pushCmd, pushCmd) }).Outline().Icon(glyph(lucide.Copy, 16))))
		case 2:
			return widget.Box(ui.Alert(tr("Could not list local registry images"), st.err).Destructive().Icon(icons.Alert)).Pad(16, pageSide)
		case 3:
			return widget.Center(widget.Row(ui.Spinner(), ui.Caption(tr("Reading local registry…"))).Gap(8))
		case 4:
			return widget.Center(ui.EmptyState(
				tr("Local registry is off"),
				tr("Enable it to push images with docker push %s/… and pull them from Kubernetes pods.", recipes.RegistryLocal()),
			).Media(glyph(lucide.Warehouse, 32).Color(colorGray)).
				Action(ui.Button(tr("Enable (Auto)"), func() { m.SetLocalRegistryMode(store.LocalRegistryAuto) })))
		case 5:
			return widget.Center(widget.Column(
				ui.Caption(tr("No images match the current filter.")),
				ui.Button(tr("Clear filter"), func() { m.LocalRegistryQuery.Set("") }).Outline().Size(ui.ButtonExtraSmall),
			).Gap(10).Align(widget.AlignCenter))
		}
		return widget.Column(
			widget.Box(heads).Pad(0, pageSide),
			widget.Expanded(widget.Scroll(widget.Box(list).Pad(2, pageSide, 16, pageSide))),
		).Stretch()
	})
	return widget.Column(statusStrip, bulkBar, widget.Expanded(body)).Stretch()
}

// ---- Volumes ------------------------------------------------------------

var volumeCols = []listCol{
	{flex: 2.2}, {width: 84}, {flex: 1.0}, {width: 96, right: true}, {width: 112}, {width: 100},
}

var volumeScopes = []string{VolumeScopeAll, VolumeScopeInUse, VolumeScopeUnused}

func volumeScopeTitle(scope string) string {
	switch scope {
	case VolumeScopeInUse:
		return tr("In use")
	case VolumeScopeUnused:
		return tr("Unused")
	}
	return tr("All")
}

func volumeStatusRank(v rungv.Volume, users []string) (int, string) {
	switch {
	case v.InUse:
		return 0, strings.ToLower(strings.Join(users, ", "))
	case len(users) > 0:
		return 1, strings.ToLower(strings.Join(users, ", "))
	default:
		return 2, ""
	}
}

func sortVolumes(items []rungv.Volume, rows []Row, engUsers map[string][]string, sort TableSort) []rungv.Volume {
	if sort.Key == "" || len(items) < 2 {
		return items
	}
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b rungv.Volume) int {
		var c int
		switch sort.Key {
		case VolumeSortName:
			c = cmpDirection(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), sort.Desc)
		case VolumeSortDriver:
			c = cmpDirection(strings.Compare(strings.ToLower(a.Driver), strings.ToLower(b.Driver)), sort.Desc)
		case VolumeSortStatus:
			ar, au := volumeStatusRank(a, volumeUsersWithEngine(rows, engUsers, a.Name))
			br, bu := volumeStatusRank(b, volumeUsersWithEngine(rows, engUsers, b.Name))
			c = cmpDirection(cmp.Compare(ar, br), sort.Desc)
			if c == 0 {
				c = cmpDirection(strings.Compare(au, bu), sort.Desc)
			}
		case VolumeSortSize:
			as, aOK := parseSizeBytes(a.Size)
			bs, bOK := parseSizeBytes(b.Size)
			c = cmpOptional(as, aOK, bs, bOK, sort.Desc)
		case VolumeSortCreated:
			at, aOK := parseStorageTime(a.CreatedAt)
			bt, bOK := parseStorageTime(b.CreatedAt)
			c = cmpOptional(at.Unix(), aOK, bt.Unix(), bOK, sort.Desc)
		}
		if c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

func volumesPage(m *Model) ggui.Widget {
	type volCounts struct{ all, inUse, unused int }
	counts := ggui.Derived(func() volCounts {
		items := m.Volumes.Get().Items
		rows := m.Rows.Get()
		engUsers := m.EngineVolumeUsers.Get()
		c := volCounts{all: len(items)}
		for _, v := range items {
			if v.InUse || len(volumeUsersWithEngine(rows, engUsers, v.Name)) > 0 {
				c.inUse++
			} else {
				c.unused++
			}
		}
		return c
	})

	visible := ggui.Derived(func() []rungv.Volume {
		items := m.Volumes.Get().Items
		rows := m.Rows.Get()
		engUsers := m.EngineVolumeUsers.Get()
		scope := m.VolumeScope.Get()
		q := strings.ToLower(strings.TrimSpace(m.VolumeQuery.Get()))

		var out []rungv.Volume
		for _, v := range items {
			users := volumeUsersWithEngine(rows, engUsers, v.Name)
			inUse := v.InUse || len(users) > 0
			switch scope {
			case VolumeScopeInUse:
				if !inUse {
					continue
				}
			case VolumeScopeUnused:
				if inUse {
					continue
				}
			}
			if q != "" {
				hay := v.Name + " " + v.Driver + " " + strings.Join(users, " ")
				if !strings.Contains(strings.ToLower(hay), q) {
					continue
				}
			}
			out = append(out, v)
		}
		return sortVolumes(out, rows, engUsers, m.VolumeSort.Get())
	}).WithEqual(nil)

	tabs := make([]ui.TabPage, len(volumeScopes))
	for i, sc := range volumeScopes {
		scope := sc
		countText := ggui.Map(counts, func(c volCounts) string {
			switch scope {
			case VolumeScopeInUse:
				return itoa(c.inUse)
			case VolumeScopeUnused:
				return itoa(c.unused)
			}
			return itoa(c.all)
		})
		tabs[i] = ui.Tab(volumeScopeTitle(scope), nil).Header(storageTabHeader(volumeScopeTitle(scope), countText))
	}
	scopeBind := ggui.Bind(
		func() int { return max(slices.Index(volumeScopes, m.VolumeScope.Get()), 0) },
		func(i int) { m.VolumeScope.Set(volumeScopes[i]) },
	)

	volSummary := ggui.Map(m.Disk, func(d []rungv.DiskUsage) string { return diskSize(d, "Local Volumes") })
	volTitleBar := pageTitleBar(tr("Volumes"), volSummary,
		storageActionGroup(
			tip(iconButton(lucide.RefreshCw, tr("Refresh volumes"), m.LoadVolumes), tr("Refresh")),
			ui.Button(tr("Prune"), m.AskPruneVolumes).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Eraser, 14)).BindDisabled(ggui.Map(m.BusyOps, func(b map[string]bool) bool { return b["vol:prune"] })),
			ui.Button(tr("Create volume"), m.OpenVolumeDialog).Size(ui.ButtonSmall).Icon(glyph(lucide.Plus, 14)),
		),
	)
	bar := widget.Column(
		volTitleBar,
		tabBar(
			ui.Tabs(scopeBind, tabs...).Line().Name(tr("Volume status")),
			quietFilter(m.VolumeQuery, tr("Filter"), tr("Filter by name, driver or sandbox")),
		),
	).Stretch()

	volKey := func(v rungv.Volume) string { return v.Name }
	volCanSelect := func(v rungv.Volume) (bool, string) {
		if v.InUse {
			return false, tr("In use — stop the sandbox or container first.")
		}
		return true, ""
	}
	checked := newBulkSelection()
	checkedItems := ggui.Combine(visible, checked, func(rows []rungv.Volume, sel map[string]bool) []rungv.Volume {
		return selectedItems(rows, sel, volKey, volCanSelect)
	}).WithEqual(nil)
	checkedCount := ggui.Map(checkedItems, func(rows []rungv.Volume) int { return len(rows) })
	ticks := selectCheckboxColumn(visible, checked, volKey, volKey, volCanSelect)

	bulkBar := ggui.If(ggui.Map(checkedCount, func(n int) bool { return n > 0 }), func() ggui.Widget {
		bulkDelete := ui.Button(tr("Delete…"), func() {
			m.AskRemoveVolumes(ggui.Peek(checkedItems), func() { clearSelection(checked) })
		}).Destructive().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.Trash, 13)).BindDisabled(ggui.Map(m.BusyOps, func(b map[string]bool) bool {
			return b["vol:bulk"]
		}))
		return widget.Box(bulkActionStrip(checkedCount, func() { clearSelection(checked) }, bulkDelete)).Pad(8, pageSide, 0, pageSide)
	})

	head := func(title, key string, right bool) ggui.Widget {
		return sortHead(title, key, right, m.VolumeSort, func() { m.ToggleVolumeSort(key) })
	}
	heads := listHeadWidgets(listGutter, volumeCols, ticks.Header,
		head(tr("Name"), VolumeSortName, false),
		head(tr("Driver"), VolumeSortDriver, false),
		head(tr("Status"), VolumeSortStatus, false),
		head(tr("Size"), VolumeSortSize, true),
		head(tr("Created"), VolumeSortCreated, false),
		dimText(""),
	)

	nav := &rowNav{}
	step := func(key string) func(int) {
		return func(by int) {
			rows := ggui.Peek(visible)
			at := slices.IndexFunc(rows, func(v rungv.Volume) bool { return v.Name == key })
			if i := at + by; at >= 0 && i >= 0 && i < len(rows) {
				nav.claim = rows[i].Name
			}
		}
	}

	type volStatus struct {
		inUse bool
		users string
	}

	list := widget.EachKeyed(visible, volKey, func(it widget.EachItem[rungv.Volume]) ggui.Widget {
		r := it.Value
		init := it.Initial()
		key := init.Name

		nameWidget := ggui.View(ggui.Map(r, volKey), func(name string) ggui.Widget {
			return widget.Row(
				glyph(lucide.HardDrive, 15).Color(colorGray),
				widget.Flexible(ui.OverflowTooltip(widget.Text(name).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis())),
			).Gap(8).Align(widget.AlignCenter)
		})

		statusWidget := ggui.View(ggui.Derived(func() volStatus {
			v := r.Get()
			users := volumeUsersWithEngine(m.Rows.Get(), m.EngineVolumeUsers.Get(), v.Name)
			return volStatus{inUse: v.InUse, users: strings.Join(users, ", ")}
		}), func(st volStatus) ggui.Widget {
			switch {
			case st.inUse && st.users != "":
				row := widget.Row(
					dot(colorGreen, 7),
					widget.Text(tr("In use")).Size(12).Weight(ggui.WeightMedium).Color(uitheme.Fg).NoWrap(),
					widget.Flexible(ui.Caption("· "+st.users).Size(12).NoWrap().Ellipsis()),
				).Gap(6).Align(widget.AlignCenter)
				return tip(row, tr("Used by %s", st.users))
			case st.inUse:
				return widget.Row(dot(colorGreen, 7), widget.Text(tr("In use")).Size(12).Weight(ggui.WeightMedium).Color(uitheme.Fg).NoWrap()).Gap(6).Align(widget.AlignCenter)
			case st.users != "":
				row := widget.Row(
					dot(colorDim, 6),
					widget.Flexible(ui.Caption(tr("used by %s", st.users)).Size(12).NoWrap().Ellipsis()),
				).Gap(6).Align(widget.AlignCenter)
				return tip(row, tr("Used by %s", st.users))
			}
			return ui.Caption(tr("unused")).Size(12).Color(colorDim)
		})

		createdWidget := ggui.View(ggui.Combine(r, m.Now, func(v rungv.Volume, now time.Time) [2]string {
			full := shortDate(v.CreatedAt)
			if t, ok := parseStorageTime(v.CreatedAt); ok {
				return [2]string{since(t, now), full}
			}
			if full == "" {
				return [2]string{"—", ""}
			}
			return [2]string{full, ""}
		}), func(pair [2]string) ggui.Widget {
			txt := widget.Text(pair[0]).Size(13).Color(colorGray).NoWrap().Ellipsis()
			if pair[1] != "" {
				return tip(txt, pair[1])
			}
			return txt
		})

		actionsWidget := func() ggui.Widget {
			type volActState struct {
				v    rungv.Volume
				busy bool
			}
			return ggui.View(ggui.Combine(r, m.BusyOps, func(v rungv.Volume, b map[string]bool) volActState {
				return volActState{v: v, busy: b["vol:"+v.Name]}
			}), func(st volActState) ggui.Widget {
				v := st.v
				menuItems := []ggui.Widget{
					ui.MenuItem(tr("Reveal in file manager"), func() { m.Open(v.Mountpoint) }).Disabled(v.Mountpoint == ""),
					ui.MenuItem(tr("Copy name"), func() { m.Copy(v.Name, v.Name) }),
				}
				if v.Mountpoint != "" {
					menuItems = append(menuItems, ui.MenuItem(tr("Copy path"), func() { m.Copy(v.Mountpoint, v.Mountpoint) }))
				}
				menuItems = append(menuItems,
					ui.MenuSeparator(),
					ui.MenuItem(tr("Delete…"), func() { m.AskRemoveVolume(v) }).Destructive().Disabled(v.InUse || st.busy),
				)
				delTip := tr("Delete")
				if v.InUse {
					delTip = tr("In use — stop the sandbox or container first.")
				}
				return widget.Row(
					tip(iconButton(lucide.FolderOpen, tr("Reveal %s", v.Name), func() { m.Open(v.Mountpoint) }).Disabled(v.Mountpoint == ""), tr("Reveal in file manager")),
					tip(iconButton(lucide.Trash, tr("Delete %s", v.Name), func() { m.AskRemoveVolume(v) }).Disabled(v.InUse || st.busy), delTip),
					moreMenu(tr("More actions for %s", v.Name), menuItems...),
				).Gap(2)
			})
		}()

		cells := listCells(volumeCols,
			nameWidget,
			quietText(ggui.Map(r, func(v rungv.Volume) string { return v.Driver })),
			statusWidget,
			imageSizeCell(ggui.Map(r, func(v rungv.Volume) string { return formatSize(v.Size) })),
			createdWidget,
		)
		return listRow(key, cells, func() { m.SelectedVolume.Set(key) }).
			Named(ggui.Map(r, volKey)).
			Selected(ggui.Map(m.SelectedVolume, func(sel string) bool { return sel == key })).
			Lead(ticks.Cell(r)).
			Actions(actionsWidget).
			Nav(nav, key, step(key))
	}).Stretch()

	type volViewState struct {
		state int // 0: list, 1: empty, 2: error, 3: loading, 4: filtered
		err   string
	}
	body := ggui.View(ggui.Derived(func() volViewState {
		l := m.Volumes.Get()
		switch {
		case l.Err != "":
			return volViewState{state: 2, err: l.Err}
		case l.Loaded && len(l.Items) == 0:
			return volViewState{state: 1}
		case !l.Loaded:
			return volViewState{state: 3}
		case len(visible.Get()) == 0:
			return volViewState{state: 4}
		}
		return volViewState{}
	}), func(st volViewState) ggui.Widget {
		switch st.state {
		case 1:
			return widget.Center(ui.EmptyState(tr("No volumes"), tr("A sandbox creates a named volume the first time it mounts one, or create one here.")).
				Media(glyph(lucide.HardDrive, 32).Color(colorGray)).
				Action(ui.Button(tr("Create volume"), m.OpenVolumeDialog).Icon(glyph(lucide.Plus, 16))))
		case 2:
			return widget.Box(ui.Alert(tr("Could not list volumes"), st.err).Destructive().Icon(icons.Alert)).Pad(16, pageSide)
		case 3:
			return widget.Center(widget.Row(ui.Spinner(), ui.Caption(tr("Reading volumes…"))).Gap(8))
		case 4:
			return widget.Center(widget.Column(
				ui.Caption(tr("No volumes match the current filter.")),
				ui.Button(tr("Clear filter"), func() {
					m.VolumeQuery.Set("")
					m.VolumeScope.Set(VolumeScopeAll)
				}).Outline().Size(ui.ButtonExtraSmall),
			).Gap(10).Align(widget.AlignCenter))
		}
		return widget.Column(
			widget.Box(heads).Pad(0, pageSide),
			widget.Expanded(widget.Scroll(widget.Box(list).Pad(2, pageSide, 16, pageSide))),
		).Stretch()
	})
	return widget.Column(bar, bulkBar, widget.Expanded(body)).Stretch()
}

func shortDate(s string) string {
	// rungv writes RFC 3339 or "2006-01-02 15:04:05 -0700 MST".
	if len(s) >= 16 {
		return strings.Replace(s[:16], "T", " ", 1)
	}
	return s
}

// ---- Snapshots ----------------------------------------------------------

// snapshotsPage lists the checkpoints of every sandbox, as the other
// resources' pages list theirs: the page's title over the whole width, a
// line that says where snapshots come from, and the list, or in its place
// the one thing to do while there is none.
func snapshotsPage(m *Model) ggui.Widget {
	summary := ggui.Map(m.Snapshots, func(s []sandbox.Snapshot) string {
		var total int64
		for _, x := range s {
			total += x.Size
		}
		if total == 0 {
			return ""
		}
		return formatBytes(total)
	})
	enabled := ggui.Map(m.Specs, func(specs []sandbox.Spec) []string {
		var out []string
		for _, s := range specs {
			if s.Checkpoint {
				out = append(out, s.Name)
			}
		}
		return out
	}).WithEqual(slices.Equal[[]string])
	hint := ui.CaptionOf(ggui.Map(enabled, func(names []string) string {
		if len(names) > 0 {
			return tr("Snapshots are on for: %s. Take one from the sandbox's Snapshots tab.", strings.Join(names, ", "))
		}
		return tr("Checkpoint a running sandbox and resume it later, in milliseconds.")
	})).Size(13).NoWrap().Ellipsis()
	visible := ggui.Derived(func() []sandbox.Snapshot {
		all := m.Snapshots.Get()
		specs := m.Specs.Get()
		q := strings.ToLower(strings.TrimSpace(m.SnapshotQuery.Get()))
		if q == "" {
			return all
		}
		names := make(map[string]string, len(specs))
		for _, sp := range specs {
			names[sp.ID] = sp.Name
		}
		var out []sandbox.Snapshot
		for _, s := range all {
			sbName := names[s.SandboxID]
			if strings.Contains(strings.ToLower(sbName+" "+s.Name+" "+s.Dir), q) {
				out = append(out, s)
			}
		}
		return out
	}).WithEqual(nil)
	count := ggui.Combine(visible, m.Snapshots, func(v, all []sandbox.Snapshot) string { return showing(len(v), len(all)) })
	emptyText := ggui.Map(m.SnapshotQuery, func(q string) string {
		if strings.TrimSpace(q) != "" {
			return tr("No matching snapshots.")
		}
		return tr("No snapshots yet.")
	})
	// Whether there is anything to list, and whether a sandbox could make
	// one as it is.
	type snapState struct {
		stage int // 0: reading, 1: none, 2: the list
		on    bool
	}
	state := ggui.Derived(func() snapState {
		s := m.Snapshots.Get()
		st := snapState{stage: 2, on: len(enabled.Get()) > 0}
		switch {
		case !m.SnapshotsLoaded.Get() && len(s) == 0:
			st.stage = 0
		case len(s) == 0:
			st.stage = 1
		}
		return st
	})
	body := ggui.View(state, func(st snapState) ggui.Widget {
		switch st.stage {
		case 0:
			return widget.Center(widget.Row(ui.Spinner(), ui.Caption(tr("Reading snapshots…"))).Gap(8))
		case 1:
			// What stands between the user and a first snapshot is said
			// once, here, with the way to it.
			text := tr("Checkpoint a running sandbox from its Snapshots tab to resume it later in milliseconds.")
			if !st.on {
				text = tr("No sandbox has snapshots turned on yet. Turn on \"Allow snapshots\" in a sandbox's settings, then take one from its Snapshots tab.")
			}
			return widget.Center(ui.EmptyState(tr("No snapshots yet"), text).
				Media(glyph(lucide.Camera, 32).Color(colorGray)).
				Action(ui.Button(tr("Open Sandboxes"), func() { m.Go(PageSandboxes) }).Outline().Icon(glyph(lucide.Box, 14))))
		}
		checked := newBulkSelection()
		snapKey := func(s sandbox.Snapshot) string { return s.Dir }
		checkedItems := ggui.Combine(visible, checked, func(rows []sandbox.Snapshot, sel map[string]bool) []sandbox.Snapshot {
			return selectedItems(rows, sel, snapKey, nil)
		}).WithEqual(nil)
		checkedCount := ggui.Map(checkedItems, func(rows []sandbox.Snapshot) int { return len(rows) })
		allSelected := ggui.Bind(
			func() bool {
				v := visible.Get()
				c := checkedCount.Get()
				return len(v) > 0 && c == len(v)
			},
			func(on bool) {
				v := ggui.Peek(visible)
				keys := make([]string, len(v))
				for i, s := range v {
					keys[i] = s.Dir
				}
				setSelectionKeys(checked, keys, on)
			},
		)
		someSelected := ggui.Combine(visible, checkedCount, func(v []sandbox.Snapshot, c int) bool {
			return c > 0 && c < len(v)
		})
		selectAllBox := quietTableCheckbox(
			ui.Checkbox(allSelected, "").
				BindIndeterminate(someSelected).
				BindDisabled(ggui.Map(visible, func(v []sandbox.Snapshot) bool { return len(v) == 0 })).
				Name(tr("Select all")),
		)
		filterRow := widget.Row(
			selectAllBox,
			widget.Expanded(filterBar(m.SnapshotQuery, tr("Filter snapshots"), count)),
		).Gap(8).Align(widget.AlignCenter)
		bulkDelete := ui.Button(tr("Delete…"), func() {
			m.AskDeleteSnapshots(ggui.Peek(checkedItems), func() { clearSelection(checked) })
		}).Destructive().Size(ui.ButtonExtraSmall).Icon(glyph(lucide.Trash, 13))
		toolbar := bulkToolbar(filterRow, checkedCount, func() { clearSelection(checked) }, bulkDelete)
		return widget.Scroll(widget.Box(widget.Column(
			ui.Card(toolbar).Pad(6, 10),
			snapshotListWithSelection(m, visible, true, emptyText, checked),
		).Gap(12).Stretch()).Pad(14, pageSide, 24, pageSide))
	})
	head := widget.Column(
		pageTitleBar(tr("Snapshots"), summary,
			storageActionGroup(
				ui.Button(tr("Import…"), func() { importSnapshot(m) }).Outline().Size(ui.ButtonSmall).Icon(glyph(lucide.Download, 14)).Name(tr("Import snapshot")),
				tip(iconButton(lucide.RefreshCw, tr("Refresh snapshots"), m.LoadSnapshots), tr("Refresh")),
			),
		),
		widget.Box(widget.Column(
			widget.Box(widget.Row(widget.Expanded(hint)).Align(widget.AlignCenter)).Height(40),
			hairline(),
		).Stretch()).Pad(4, pageSide, 0, pageSide),
	).Stretch()
	return widget.Column(head, widget.Expanded(body)).Stretch()
}

// imageAge says how long ago an image was made, in the app's language;
// rungv's own words for it are English.
func imageAge(i rungv.Image, now time.Time) string {
	t, err := time.Parse("2006-01-02 15:04:05 -0700 MST", i.CreatedAt)
	if err != nil {
		return i.CreatedSince
	}
	return since(t, now)
}
