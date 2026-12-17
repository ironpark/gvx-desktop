package ui

import (
	"runtime"
	"slices"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// mountKindLabel is a kind of mount in words.
func mountKindLabel(t sandbox.MountType) string {
	switch t {
	case sandbox.MountVolume:
		return tr("Volume")
	case sandbox.MountBind:
		return tr("Folder or file")
	case sandbox.MountOverlay:
		return tr("Copy-on-write")
	}
	return tr("Memory")
}

// mountKindHelp says what a kind of mount is.
func mountKindHelp(t sandbox.MountType) string {
	switch t {
	case sandbox.MountVolume:
		return tr("A named disk the app keeps between runs: made at the first start, and listed under Volumes.")
	case sandbox.MountBind:
		return tr("A folder or one file of this computer, shared with the sandbox: what either side writes, the other sees.")
	case sandbox.MountOverlay:
		return tr("A folder of this computer or a volume as a read-only base: what the guest writes is kept apart, and the base is left as it was. A folder needs rungvx v0.32+.")
	}
	return tr("Memory, empty at each start and gone at exit.")
}

// mountSummary says in a few words what a mount's options are.
func mountSummary(mt sandbox.Mount) string {
	var parts []string
	if mt.ReadOnly {
		parts = append(parts, tr("read-only"))
	}
	if mt.Ephemeral {
		parts = append(parts, tr("discarded at exit"))
	}
	if mt.NoAtime {
		parts = append(parts, tr("no access times"))
	}
	// With the host's permissions a folder's links are the host's too,
	// said or not; an overlay makes none in its base.
	if mt.Symlinks == sandbox.SymlinksContained || mt.Perms == sandbox.PermsHost && mt.Type == sandbox.MountBind {
		parts = append(parts, tr("host symbolic links"))
	}
	if mt.Perms == sandbox.PermsHost {
		parts = append(parts, tr("host permissions"))
	}
	if mt.Type == sandbox.MountOverlay {
		if mt.Upper != "" {
			parts = append(parts, tr("changes kept in volume %s", mt.Upper))
		} else {
			parts = append(parts, tr("changes kept in memory"))
		}
		if mt.Scratch {
			parts = append(parts, tr("any user can write"))
		}
	}
	if mt.Size != "" {
		parts = append(parts, tr("up to %s", mt.Size))
	}
	return strings.Join(parts, " · ")
}

// mountsEditor is the editor's mounts: one row a mount with the form to
// add or change one, or the lines themselves, which asText builds, for
// whoever would rather write them.
func mountsEditor(m *Model, d *ggui.StateValue[Draft], asText func() ggui.Widget) ggui.Widget {
	rows := ggui.Map(d, mountRows).WithEqual(slices.Equal[[]MountRow])
	head := widget.Row(
		widget.Text(tr("Mounts")).Size(13).Weight(ggui.WeightMedium),
		widget.Spacer(),
		ggui.View(m.MountsAsText, func(text bool) ggui.Widget {
			label := tr("Edit as text")
			if text {
				label = tr("Edit as a list")
			}
			return ui.Button(label, func(u ggui.UI) {
				m.CloseMountForm(u)
				u.Set(m.MountsAsText, !text)
			}).Ghost().Size(ui.ButtonExtraSmall)
		}),
	).Align(widget.AlignCenter)
	list := func() ggui.Widget {
		return widget.Column(
			ggui.View(rows, func(list []MountRow) ggui.Widget {
				if len(list) == 0 {
					return widget.Box(dimText(tr("Nothing is mounted: the sandbox reaches only what its image holds.")).Size(12.5)).Pad(6, 0)
				}
				out := make([]ggui.Widget, 0, 2*len(list))
				for i, r := range list {
					if i > 0 {
						out = append(out, hairline())
					}
					out = append(out, mountRowView(m, r))
				}
				return widget.Column(out...).Stretch()
			}),
			ggui.View(ggui.Map(m.MountForm, func(f MountForm) bool { return f.Open }), func(open bool) ggui.Widget {
				if open {
					return mountFormView(m)
				}
				return widget.Row(ui.ButtonWith(widget.Row(glyph(lucide.Plus, 14), widget.Text(tr("Add mount")).Size(12.5)).Gap(6).Align(widget.AlignCenter),
					func(u ggui.UI) { m.AddMount(u, sandbox.MountBind) }).Outline().Size(ui.ButtonSmall).Name(tr("Add mount")))
			}),
		).Gap(8).Stretch()
	}
	return widget.Column(
		head,
		ggui.View(m.MountsAsText, func(text bool) ggui.Widget {
			if text {
				return asText()
			}
			return list()
		}),
	).Gap(8).Stretch()
}

// mountRowView is one mount: its kind, where it comes from and goes, what
// its options are, and the ways to change it and to take it out. A line
// that does not read is shown as written, with the way to its text.
func mountRowView(m *Model, r MountRow) ggui.Widget {
	where := r.Line
	note := widget.Text(r.Err).Size(12).Color(colorRed)
	edit := func(u ggui.UI) { m.CloseMountForm(u); u.Set(m.MountsAsText, true) }
	if r.Err == "" {
		where = r.Mount.Target
		if r.Mount.Source != "" {
			where = r.Mount.Source + "  →  " + r.Mount.Target
		}
		note = widget.Text(mountSummary(r.Mount)).Size(12).Color(colorDim)
		edit = func(u ggui.UI) { m.EditMount(u, r) }
	}
	lines := []ggui.Widget{ui.OverflowTooltip(ui.Mono(where).Size(12).NoWrap().Ellipsis())}
	if r.Err != "" || mountSummary(r.Mount) != "" {
		lines = append(lines, note)
	}
	return widget.Box(widget.Row(
		widget.Box(widget.Row(ui.Badge(mountKindLabel(r.Type)).Outline())).Width(118),
		widget.Expanded(widget.Column(lines...).Gap(2).Stretch()),
		tip(iconButton(lucide.Pencil, tr("Edit mount %s", r.Mount.Target), edit), tr("Edit")),
		tip(iconButton(lucide.Trash, tr("Remove mount %s", r.Mount.Target), func(u ggui.UI) { m.RemoveMount(u, r) }), tr("Remove")),
	).Gap(8).Align(widget.AlignCenter)).Pad(5, 0)
}

// mountFormView is the form of one mount: its kind, then what that kind
// takes, and nothing of what it does not.
func mountFormView(m *Model) ggui.Widget {
	f := m.MountForm
	str := func(sel func(*MountForm) *string) ggui.Binding[string] { return f.Field(sel) }
	flag := func(sel func(*MountForm) *bool) ggui.Binding[bool] { return f.Field(sel) }
	kind := ggui.Map(f, func(x MountForm) sandbox.MountType { return x.Type })
	source := str(func(x *MountForm) *string { return &x.Source })
	target := ui.Field(tr("Path in the sandbox"), ui.TextField(str(func(x *MountForm) *string { return &x.Target })).
		Placeholder("/data").Name(tr("Path in the sandbox")))
	size := func(label string) ggui.Widget {
		return ui.Field(label, ui.TextField(str(func(x *MountForm) *string { return &x.Size })).Placeholder("2g").Name(label))
	}
	readOnly := ui.Switch(flag(func(x *MountForm) *bool { return &x.ReadOnly }), tr("Read-only")).Small()
	browse := func(placeholder, name string) ggui.Widget {
		return widget.Row(
			widget.Expanded(ui.TextField(source).Placeholder(placeholder).Name(name)),
			ui.Button(tr("Browse…"), func(u ggui.UI) { browseFolder(u, m, source, nil) }).Outline(),
		).Gap(8)
	}
	fields := ggui.View(kind, func(t sandbox.MountType) ggui.Widget {
		switch t {
		case sandbox.MountVolume:
			scratch := ggui.Map(f, func(x MountForm) bool { return x.Ephemeral })
			return widget.Column(
				ui.Field(tr("Volume name"), ui.TextField(source).Placeholder("pgdata").Name(tr("Volume name"))),
				target,
				size(tr("Size limit")),
				ui.Switch(flag(func(x *MountForm) *bool { return &x.Ephemeral }), tr("Discard at exit: a scratch volume, which needs no name (rungvx v0.22+)")).Small(),
				ui.Switch(flag(func(x *MountForm) *bool { return &x.NoAtime }), tr("Don't record access times (noatime): reads write nothing to the volume (rungvx v0.38+)")).Small(),
				ggui.If(ggui.Map(scratch, func(v bool) bool { return !v }), func() ggui.Widget { return readOnly }),
			).Gap(12).Stretch()
		case sandbox.MountBind:
			col := []ggui.Widget{
				ui.Field(tr("Folder or file on this computer"), browse("~/src", tr("Folder or file on this computer"))),
				target,
				readOnly,
				ui.Switch(flag(func(x *MountForm) *bool { return &x.Symlinks }), tr("Create host symbolic links (rungvx v0.26+)")).Small(),
			}
			if runtime.GOOS != "windows" {
				col = append(col, ui.Switch(flag(func(x *MountForm) *bool { return &x.HostPerms }), tr("Keep modes and groups in the host's own files (rungvx v0.32+)")).Small())
			}
			return widget.Column(col...).Gap(12).Stretch()
		case sandbox.MountOverlay:
			inMemory := ggui.Map(f, func(x MountForm) bool { return strings.TrimSpace(x.Upper) == "" })
			// A folder has modes and owners of its own, which a volume's
			// files have in the guest already.
			folder := ggui.Map(f, func(x MountForm) bool {
				return runtime.GOOS != "windows" && sandbox.Mount{Type: sandbox.MountOverlay, Source: strings.TrimSpace(x.Source)}.HostBase()
			})
			return widget.Column(
				ui.Field(tr("Base: a folder, or a volume's name"), browse("~/project", tr("Base: a folder, or a volume's name"))),
				target,
				ui.Field(tr("Volume that keeps the changes"), ui.TextField(str(func(x *MountForm) *string { return &x.Upper })).
					Placeholder(tr("Empty keeps them in memory until the sandbox stops")).Name(tr("Volume that keeps the changes"))),
				ggui.If(inMemory, func() ggui.Widget { return size(tr("Memory limit for the changes")) }),
				ui.Switch(flag(func(x *MountForm) *bool { return &x.Scratch }), tr("Let every user of the guest write here, whatever the base's permissions (rungvx v0.35+)")).Small(),
				ggui.If(folder, func() ggui.Widget {
					return ui.Switch(flag(func(x *MountForm) *bool { return &x.HostPerms }), tr("Show the folder's own modes and owners (rungvx v0.35+)")).Small()
				}),
			).Gap(12).Stretch()
		}
		return widget.Column(target, size(tr("Size limit")), readOnly).Gap(12).Stretch()
	})
	// What is wrong is said once there is something to be wrong about.
	problem := ggui.Map(f, func(x MountForm) string {
		if strings.TrimSpace(x.Source) == "" && strings.TrimSpace(x.Target) == "" {
			return ""
		}
		return x.Problem()
	})
	invalid := ggui.Map(f, func(x MountForm) bool { return x.Problem() != "" })
	return widget.Box(widget.Column(
		ui.ToggleGroup(f.Field(func(x *MountForm) *sandbox.MountType { return &x.Type })).Options(mountKinds).Format(mountKindLabel).Name(tr("Kind of mount")),
		ggui.View(kind, func(t sandbox.MountType) ggui.Widget { return ui.Caption(mountKindHelp(t)).Size(12) }),
		fields,
		ggui.View(problem, func(msg string) ggui.Widget {
			if msg == "" {
				return ggui.Empty()
			}
			return widget.Text(msg).Size(12).Color(colorRed)
		}),
		widget.Row(
			widget.Spacer(),
			ui.Button(tr("Cancel"), m.CloseMountForm).Ghost().Size(ui.ButtonSmall),
			ggui.View(ggui.Map(f, func(x MountForm) bool { return x.Edit }), func(edit bool) ggui.Widget {
				label := tr("Add")
				if edit {
					label = tr("Done")
				}
				return ui.Button(label, m.SaveMount).Size(ui.ButtonSmall).BindDisabled(invalid)
			}),
		).Gap(8).Align(widget.AlignCenter),
	).Gap(12).Stretch()).Pad(12).Radius(8).Outline(1, colorBorder)
}
