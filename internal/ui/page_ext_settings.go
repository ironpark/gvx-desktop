package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/ext"
)

// The kinds of source an extension is installed from.
const (
	ExtFromGit    = "git"
	ExtFromFolder = "folder"
	ExtFromImage  = "image"
)

// OpenExtInstall shows the dialog that installs an extension.
func (m *Model) OpenExtInstall(u ggui.UI) { u.Set(m.ExtInstallOpen, true) }

// extensionsPage lists the installed extensions, each with what it may do
// and what it is set to. One is installed from the dialog its button opens.
func extensionsPage(m *Model) ggui.Widget {
	off := ggui.Map(m.Settings, func(s storeSettings) bool { return !s.Extensions && m.extMgrPtr.Load() == nil })
	disabledNotice := ggui.View(off, func(off bool) ggui.Widget {
		if !off {
			return ggui.Empty()
		}
		return widget.Padding(ui.Alert(tr("Extensions are disabled"), tr("Turn on Extensions in Labs to install and run extensions.")).
			Icon(icons.Alert).
			Action(ui.Button(tr("Open Labs"), func(u ggui.UI) { m.Go(u, PageLabs) }).Outline().Size(ui.ButtonSmall)), 16, 0, 0, 0)
	})
	keychainNotice := ggui.View(m.ExtensionSecrets, func(sec ext.SecretStoreStatus) ggui.Widget {
		if sec.Store != "file" && sec.Detail == "" {
			return ggui.Empty()
		}
		detail := tr("Secrets are stored in a 0600 file fallback because the OS keychain is unavailable.")
		if sec.Detail != "" {
			detail = tr("File keychain fallback active: %s", sec.Detail)
		}
		return ui.Alert(tr("Keychain fallback"), detail).Icon(icons.Alert)
	})
	install := func() *ui.ButtonWidget {
		return ui.Button(tr("Install extension…"), m.OpenExtInstall).Leading(glyph(lucide.Plus, 14)).BindDisabled(off)
	}

	devMode := ggui.Bind(
		func(r ggui.Read) bool { return r.Get(m.Settings).DeveloperMode },
		func(u ggui.UI, on bool) { m.UpdateSettings(u, func(s *storeSettings) { s.DeveloperMode = on }) },
	)
	devRow := widget.Column(
		settingRow(tr("Developer Mode"),
			tr("Allows running local binary extensions directly on the host without sandboxing (unsandboxed)."),
			ui.Switch(devMode, "").Name(tr("Developer Mode"))),
		ggui.If(ggui.Map(m.Settings, func(s storeSettings) bool { return s.DeveloperMode }), func() ggui.Widget {
			return ui.Alert(tr("Developer Mode enabled"),
				tr("Binary extensions run unsandboxed with your user permissions. Only allow extensions you trust.")).
				Icon(icons.Alert)
		}),
	).Gap(8).Stretch()

	cardStates := map[string]*extSettingsCardState{}
	extList := ggui.View(m.Extensions, func(list []ext.ExtensionInfo) ggui.Widget {
		if len(list) == 0 {
			clear(cardStates)
			return ui.Card(widget.Padding(widget.Center(
				ui.EmptyState(tr("No extensions installed."), tr("An extension is built from a Git repository or a folder, or pulled as an image. It asks for what it may do before it is built.")).
					Media(glyph(lucide.Puzzle, 30).Color(colorGray)).
					Action(install().Outline()),
			), 20, 0))
		}
		active := make(map[string]bool, len(list))
		cards := make([]ggui.Widget, 0, len(list))
		for _, info := range list {
			active[info.ID] = true
			st := cardStates[info.ID]
			if st == nil {
				st = &extSettingsCardState{
					showLogs:     ggui.State(false),
					secretDrafts: map[string]*ggui.StateValue[string]{},
					textDrafts:   map[string]*extTextDraft{},
				}
				cardStates[info.ID] = st
			}
			cards = append(cards, extensionSettingsCard(m, info, st))
		}
		for id := range cardStates {
			if !active[id] {
				delete(cardStates, id)
			}
		}
		return widget.Column(cards...).Gap(12).Stretch()
	})

	return page(
		headed(pageHeader(tr("Extensions"), ui.Caption(tr("Install and manage sandboxed extensions, permissions, and settings.")), install()), disabledNotice),
		keychainNotice,
		extList,
		settingsGroup(lucide.Wrench, tr("Advanced"), devRow),
	)
}

// extFromName is what the dialog calls a kind of source.
func extFromName(kind string) string {
	switch kind {
	case ExtFromFolder:
		return tr("Local folder")
	case ExtFromImage:
		return tr("OCI image")
	}
	return tr("Git repository")
}

// extInstallDialog installs an extension from a Git repository, a folder
// of this computer, or an image. It closes when the extension is there:
// what it asks to do is allowed on its card, before it is built.
func extInstallDialog(m *Model) ggui.Widget {
	repo, ref, dir, image := ggui.State(""), ggui.State(""), ggui.State(""), ggui.State("")
	busy := ggui.State(false)
	done := func(u ggui.UI, err error) {
		u.Set(busy, false)
		if err != nil {
			return
		}
		for _, f := range []*ggui.StateValue[string]{repo, ref, dir, image} {
			u.Set(f, "")
		}
		u.Set(m.ExtInstallOpen, false)
	}
	submit := func(u ggui.UI) {
		if u.Peek(busy) {
			return
		}
		switch u.Peek(m.ExtInstallFrom) {
		case ExtFromFolder:
			if v := strings.TrimSpace(u.Peek(dir)); v != "" {
				u.Set(busy, true)
				m.InstallLocalExtension(u, v, done)
			}
		case ExtFromImage:
			if v := strings.TrimSpace(u.Peek(image)); v != "" {
				u.Set(busy, true)
				m.InstallImageExtension(u, v, done)
			}
		default:
			if v := strings.TrimSpace(u.Peek(repo)); v != "" {
				u.Set(busy, true)
				m.InstallGitExtension(u, v, u.Peek(ref), done)
			}
		}
	}
	empty := ggui.Derived(func(r ggui.Read) bool {
		if r.Get(busy) {
			return true
		}
		switch r.Get(m.ExtInstallFrom) {
		case ExtFromFolder:
			return strings.TrimSpace(r.Get(dir)) == ""
		case ExtFromImage:
			return strings.TrimSpace(r.Get(image)) == ""
		}
		return strings.TrimSpace(r.Get(repo)) == ""
	})
	kinds := ui.ToggleGroup[string](m.ExtInstallFrom).Options([]string{ExtFromGit, ExtFromFolder, ExtFromImage}).
		Format(extFromName).Outline().Spacing(0).BindDisabled(busy).Name(tr("Install from"))
	fields := ggui.View(m.ExtInstallFrom, func(kind string) ggui.Widget {
		switch kind {
		case ExtFromFolder:
			return settingField(tr("Install from local folder"), tr("Load an extension checkout directory on this computer."),
				widget.Row(
					widget.Expanded(ui.TextField(dir).Placeholder("/path/to/extension").Name(tr("Local extension folder")).BindDisabled(busy).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { submit(u) }) })),
					ui.Button(tr("Browse…"), func(u ggui.UI) { browseFolder(u, m, dir, nil) }).Outline().BindDisabled(busy),
				).Gap(8))
		case ExtFromImage:
			return settingField(tr("Install prebuilt OCI image"), tr("Pull a prebuilt extension container image reference."),
				ui.TextField(image).Placeholder("ghcr.io/org/ext:0.1.0").Name(tr("OCI image reference")).BindDisabled(busy).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { submit(u) }) }))
		}
		return settingField(tr("Install from Git repository"), tr("Clone a Git repository containing extension.toml and a Dockerfile, and review permissions before building."),
			widget.Row(
				widget.Expanded(ui.TextField(repo).Placeholder("https://github.com/org/gvx-ext").Name(tr("Git repository URL")).BindDisabled(busy).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { submit(u) }) })),
				widget.Box(ui.TextField(ref).Placeholder(tr("Ref / branch")).Name(tr("Git ref")).BindDisabled(busy).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { submit(u) }) })).Width(130),
			).Gap(8))
	})
	return presented(m.ExtInstallOpen, ui.Dialog("", widget.Column(
		ui.Heading(tr("Install extension")).Size(16),
		kinds,
		fields,
	).Gap(14).Stretch()).Width(560).Name(tr("Install extension")).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.ExtInstallOpen, false) }).Ghost(),
		ggui.View(busy, func(busy bool) ggui.Widget {
			if busy {
				return ui.Button(tr("Installing…"), func(ggui.UI) {}).Disabled(true)
			}
			return ui.Button(tr("Install"), submit).BindDisabled(empty)
		}),
	))
}

type extTextDraft struct {
	val   *ggui.StateValue[string]
	given string
}

type extSettingsCardState struct {
	showLogs     *ggui.StateValue[bool]
	secretDrafts map[string]*ggui.StateValue[string]
	textDrafts   map[string]*extTextDraft
}

// extensionSettingsCard is one installed extension: what it is and how it
// is doing, the one or two things to do with it now, and under them what
// it may do, the folders it was given and its own settings. The rest of
// what is done with it is in its menu.
func extensionSettingsCard(m *Model, info ext.ExtensionInfo, st *extSettingsCardState) ggui.Widget {
	id := info.ID
	showLogs := st.showLogs

	lang := snapshot(m.Lang)
	title := info.LocalizedName(lang)
	iconName := info.Icon
	if iconName == "" {
		iconName = "package"
	}

	headLeft := []ggui.Widget{
		extIcon(iconName).Size(16).Color(colorGray),
		widget.Text(title).Size(14).Weight(ggui.WeightSemibold),
		ui.Badge(info.Version).Outline(),
		extStatusChip(info.State),
	}
	if info.Unsandboxed {
		headLeft = append(headLeft, ui.Badge(tr("Dev · Unsandboxed")).Outline())
	}

	busy := info.State == ext.StateWaiting || info.State == ext.StateBuilding
	var actions []ggui.Widget
	if len(info.Views) > 0 && canStreamExtension(info) {
		viewID := info.Views[0].ID
		actions = append(actions, ui.Button(tr("Open"), func(u ggui.UI) { m.Go(u, ExtensionPage(id, viewID)) }).Size(ui.ButtonSmall))
	}
	rebuild := false
	switch info.State {
	case ext.StateWaiting:
		actions = append(actions,
			ui.Button(tr("Deny"), func(ggui.UI) { m.DenyExtension(id) }).Outline().Size(ui.ButtonSmall),
			ui.Button(tr("Allow & Build"), func(ggui.UI) { m.AllowExtension(id) }).Size(ui.ButtonSmall),
		)
	case ext.StateDisabled:
		actions = append(actions, ui.Button(tr("Enable"), func(ggui.UI) { m.EnableExtension(id) }).Size(ui.ButtonSmall))
	case ext.StateRunning, ext.StateStarting, ext.StateDegraded:
		rebuild = true
		actions = append(actions, ui.Button(tr("Disable"), func(ggui.UI) { m.DisableExtension(id) }).Outline().Size(ui.ButtonSmall))
	case ext.StateFailed, ext.StateCrashed, ext.StateDiscovered:
		rebuild = true
		actions = append(actions, ui.Button(tr("Enable"), func(ggui.UI) { m.EnableExtension(id) }).Size(ui.ButtonSmall))
	case ext.StateInvalid:
		rebuild = true
	}
	actions = append(actions, compactToggle(showLogs, true, tr("Logs"), tr("Logs"), func(active bool) ggui.Widget {
		c := colorGray
		if active {
			c = uitheme.Fg
		}
		return glyph(lucide.ScrollText, 14).Color(c)
	}))

	var more []ui.MenuEntry
	if info.Source.Kind == ext.SourceGit && !busy {
		more = append(more, ui.MenuItem(tr("Update"), func(ggui.UI) { m.UpdateExtension(id) }))
	}
	if rebuild {
		more = append(more, ui.MenuItem(tr("Rebuild"), func(ggui.UI) { m.RebuildExtension(id) }))
	}
	if len(info.Granted) > 0 {
		more = append(more, ui.MenuItem(tr("Revoke permissions"), func(ggui.UI) { m.RevokeExtensionPermissions(id) }))
	}
	if len(more) > 0 {
		more = append(more, ui.MenuSeparator())
	}
	more = append(more,
		ui.MenuItem(tr("Uninstall…"), func(u ggui.UI) {
			m.Confirm(u, tr("Uninstall %s?", title), tr("The extension is stopped and removed. What it stored is kept, for when it is installed again."), tr("Uninstall"), func(u ggui.UI) { m.UninstallExtension(u, id, false) })
		}).Destructive(),
		ui.MenuItem(tr("Uninstall and delete its data…"), func(u ggui.UI) {
			m.Confirm(u, tr("Uninstall %s and delete its data?", title), tr("The extension is stopped and removed, with what it stored and its secrets. This is not undone."), tr("Uninstall and delete"), func(u ggui.UI) { m.UninstallExtension(u, id, true) })
		}).Destructive(),
	)
	actions = append(actions, moreMenu(tr("More for %s", title), more...))

	headerRow := widget.Row(
		widget.Expanded(widget.Column(
			widget.Row(headLeft...).Gap(8).Align(widget.AlignCenter),
			ui.Caption(fmt.Sprintf("%s · %s · %s", info.ID, info.Publisher, info.Source.Kind)),
		).Gap(2)),
		widget.Row(actions...).Gap(6).Align(widget.AlignCenter),
	).Gap(12).Align(widget.AlignCenter)

	rows := []ggui.Widget{headerRow}
	if desc := info.LocalizedDescription(lang); desc != "" {
		rows = append(rows, ui.Caption(desc))
	}
	if info.Error != "" {
		rows = append(rows, ui.Alert(tr("Error"), info.Error).Destructive().Icon(icons.Alert))
	}

	// Expandable logs, under what they are about.
	rows = append(rows, ggui.If(showLogs, func() ggui.Widget {
		if info.State == ext.StateBuilding {
			return ggui.View(m.ExtBuildLogsTick, func(int) ggui.Widget {
				return extensionCardLogsView(m, id)
			})
		}
		return extensionCardLogsView(m, id)
	}))

	// Permissions: each with what it lets the extension do. One that is
	// allowed says nothing more, so the ones that are not stand out.
	if len(info.Permissions) > 0 || len(info.Granted) > 0 {
		granted := 0
		for _, p := range info.Permissions {
			if slices.Contains(info.Granted, p) {
				granted++
			}
		}
		permRows := []ggui.Widget{
			widget.Row(
				ui.Heading(tr("Permissions")).Size(13),
				ui.Caption(tr("%d of %d allowed", granted, len(info.Permissions))).Size(12),
			).Gap(8).Align(widget.AlignCenter),
		}
		for _, p := range info.Permissions {
			cells := []ggui.Widget{widget.Expanded(widget.Text(extPermissionDescription(p)).Size(12.5))}
			if ext.PermissionRisk(p) == "high" {
				cells = append(cells, tip(widget.Row(
					dot(colorAmber, 6),
					widget.Text(tr("High")).Size(12).Color(colorAmber).NoWrap(),
				).Gap(5).Align(widget.AlignCenter), tr("Risk: %s", extPermissionRisk(p))))
			}
			switch {
			case slices.Contains(info.Granted, p):
			case slices.Contains(info.Denied, p):
				cells = append(cells, ui.Badge(tr("Denied")).Outline())
			default:
				cells = append(cells, ui.Badge(tr("Requested")).Outline())
			}
			cells = append(cells, widget.Box(widget.Row(widget.Spacer(), extChip(p))).Width(108))
			permRows = append(permRows, widget.Row(cells...).Gap(10).Align(widget.AlignCenter))
		}
		rows = append(rows, ui.Divider(), widget.Column(permRows...).Gap(6).Stretch())
	}

	// Allowed folders
	if len(info.AllowedFolders) > 0 {
		folderRows := []ggui.Widget{ui.Heading(tr("Allowed folders")).Size(13)}
		for _, dir := range info.AllowedFolders {
			d := dir
			folderRows = append(folderRows, widget.Row(
				extIcon("folder").Size(14).Color(colorGray),
				widget.Expanded(ui.OverflowTooltip(ui.Mono(tildePath(d)).Size(12).NoWrap().Ellipsis())),
				tip(iconButton(lucide.X, tr("Remove %s", d), func(ggui.UI) { m.RemoveExtensionFolder(id, d) }), tr("Remove")),
			).Gap(8).Align(widget.AlignCenter))
		}
		rows = append(rows, ui.Divider(), widget.Column(folderRows...).Gap(4).Stretch())
	}

	// Auto-generated settings form
	if len(info.Settings) > 0 {
		setRows := []ggui.Widget{ui.Heading(tr("Settings")).Size(13)}
		for _, s := range info.Settings {
			s.Label = info.LocalizedSettingLabel(s.Key, lang)
			s.Description = info.LocalizedSettingDescription(s.Key, lang)
			setRows = append(setRows, extSettingRow(m, id, s, st))
		}
		rows = append(rows, ui.Divider(), widget.Column(setRows...).Gap(10).Stretch())
	}

	if info.StorageQuota > 0 {
		rows = append(rows, ui.Divider(),
			ui.Caption(tr("Storage: %s of %s", formatBytes(int64(info.StorageUsed)), formatBytes(int64(info.StorageQuota)))).Size(12))
	}

	return ui.Card(widget.Column(rows...).Gap(10).Stretch())
}

func extensionCardLogsView(m *Model, id string) ggui.Widget {
	var buildLines []string
	var rtLines []string
	if mgr := m.extMgrPtr.Load(); mgr != nil {
		for _, e := range mgr.BuildLogs(id) {
			buildLines = append(buildLines, e.Line)
		}
		rtLines = mgr.Logs(id)
	}
	parts := []ggui.Widget{ui.Divider()}
	if len(buildLines) > 0 {
		parts = append(parts, ui.Caption(tr("Build logs")), ui.CodeBlock(strings.Join(buildLines, "\n")).Small().Height(120))
	}
	if len(rtLines) > 0 {
		parts = append(parts, ui.Caption(tr("Runtime logs")), ui.CodeBlock(strings.Join(rtLines, "\n")).Small().Height(160))
	}
	if len(buildLines) == 0 && len(rtLines) == 0 {
		parts = append(parts, ui.Caption(tr("No logs recorded yet.")))
	}
	return widget.Column(parts...).Gap(6).Stretch()
}

func extSettingRow(m *Model, extID string, s ext.SettingSummary, st *extSettingsCardState) ggui.Widget {
	label := s.Label
	if label == "" {
		label = s.Key
	}
	effectiveVal := s.Value
	if !s.Set && effectiveVal == "" && s.Default != nil {
		effectiveVal = fmt.Sprint(s.Default)
	}

	var control ggui.Widget
	switch s.Type {
	case ext.SettingBoolean:
		on := effectiveVal == "true"
		control = ui.Switch(ggui.Controlled(on, func(v bool) {
			m.SetExtensionSetting(extID, s.Key, v)
		}), "").Name(label)
	case ext.SettingNumber:
		n, _ := strconv.ParseFloat(effectiveVal, 64)
		control = widget.Box(ui.NumberInput(ggui.Controlled(n, func(v float64) {
			m.SetExtensionSetting(extID, s.Key, v)
		})).Name(label)).Width(140)
	case ext.SettingSelect:
		cur := effectiveVal
		control = widget.Box(ui.Select(ggui.Controlled(cur, func(x string) {
			m.SetExtensionSetting(extID, s.Key, x)
		})).Options(s.Options).Name(label)).Width(200)
	case ext.SettingSecret:
		// Secret inputs are NEVER pre-filled with plaintext values.
		draft := st.secretDrafts[s.Key]
		if draft == nil {
			draft = ggui.State("")
			st.secretDrafts[s.Key] = draft
		}
		placeholder := tr("Not set")
		if s.Set {
			placeholder = tr("Set; type to replace it")
		}
		justSubmitted := false
		save := func(u ggui.UI, v string) {
			if v != "" {
				m.SetExtensionSetting(extID, s.Key, v)
				u.Set(draft, "")
			}
		}
		field := ui.TextField(draft).Key("ext-secret:" + extID + ":" + s.Key).Password().Placeholder(placeholder).Name(label).
			OnSubmit(func(v string) {
				justSubmitted = true
				ggui.RunAction(func(u ggui.UI) { save(u, v) })
			}).
			OnCommit(func(v string) {
				if justSubmitted {
					justSubmitted = false
					return
				}
				ggui.RunAction(func(u ggui.UI) { save(u, v) })
			})
		parts := []ggui.Widget{widget.Box(field).Width(220)}
		if s.Set {
			parts = append(parts, ui.Button(tr("Clear"), func(u ggui.UI) {
				u.Set(draft, "")
				m.SetExtensionSetting(extID, s.Key, "")
			}).Outline().Size(ui.ButtonSmall))
		}
		control = widget.Row(parts...).Gap(8).Align(widget.AlignCenter)
	default:
		d := st.textDrafts[s.Key]
		if d == nil {
			d = &extTextDraft{
				val:   ggui.State(effectiveVal),
				given: effectiveVal,
			}
			st.textDrafts[s.Key] = d
		} else if d.given != effectiveVal {
			d.given = effectiveVal
			ggui.RunAction(func(u ggui.UI) { u.Set(d.val, effectiveVal) })
		}
		draft := d.val
		justSubmitted := false
		save := func(v string) {
			if v != effectiveVal {
				m.SetExtensionSetting(extID, s.Key, v)
			}
		}
		field := ui.TextField(draft).Key("ext-setting:" + extID + ":" + s.Key).Name(label).
			OnSubmit(func(v string) {
				justSubmitted = true
				save(v)
			}).
			OnCommit(func(v string) {
				if justSubmitted {
					justSubmitted = false
					return
				}
				save(v)
			})
		control = widget.Box(field).Width(220)
	}

	text := []ggui.Widget{widget.Text(label).Size(13).Weight(ggui.WeightMedium)}
	if s.Description != "" {
		text = append(text, ui.Caption(s.Description).Size(12))
	}
	return widget.Row(
		widget.Expanded(widget.Column(text...).Gap(2)),
		control,
	).Gap(16).Align(widget.AlignCenter)
}
