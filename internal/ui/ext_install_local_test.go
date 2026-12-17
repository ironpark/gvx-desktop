package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// A folder that is no extension is refused, said in a toast, and leaves the
// dialog to be used again.
func TestExtInstallFromLocalFolderFailure(t *testing.T) {
	dataDir := t.TempDir()
	bad := filepath.Join(t.TempDir(), "not-an-extension")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	m, p := extUINewProbe(t, dataDir, nil, ggui.Sz(1280, 860), func(mod *Model) {
		mod.Offline = false
		mod.sup = &sandbox.Supervisor{DataDir: dataDir}
		mod.followExtensions()
	})
	defer p.Close()
	defer m.CloseExtensions(2 * time.Second)
	ggui.RunAction(func(u ggui.UI) { m.SetExtensionsEnabled(u, true) })
	extUISettle(t, p, func() bool { return m.extMgrPtr.Load() != nil }, "manager")
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageExtensions) })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { m.OpenExtInstall(u) })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.ExtInstallFrom, ExtFromFolder) })
	extUISettle(t, p, func() bool { return extUISemHasText(p.Semantics(), "Install from local folder") }, "folder field")
	extUITapSem(t, p, ggui.RoleTextField, "Local extension folder")
	p.Text(bad)
	p.Frame()
	click := func(name string) {
		t.Helper()
		for _, n := range p.Semantics().All() {
			if n.Role == ggui.RoleButton && n.Name == name {
				p.Click(ggui.Pt(n.Rect.Origin.X+n.Rect.Size.W/2, n.Rect.Origin.Y+n.Rect.Size.H/2))
				return
			}
		}
		t.Fatalf("no %s button:\n%s", name, p.Semantics())
	}
	click("Install")
	extUISettle(t, p, func() bool { return extUISemHasText(p.Semantics(), "Install failed") }, "the failure is told")
	// The dialog can be left, and the page works again.
	click("Cancel")
	extUISettle(t, p, func() bool { return !snapshot(m.ExtInstallOpen) }, "the dialog closed")
	p.Settle(2 * time.Second)
	click("Install extension…")
	extUISettle(t, p, func() bool { return snapshot(m.ExtInstallOpen) }, "the dialog opens again")
}

// TestExtReinstallFromLocalFolderByHand walks what a person does, every
// step a click: install, uninstall from the card's menu and its
// confirmation, install again, and then use the window.
func TestExtReinstallFromLocalFolderByHand(t *testing.T) {
	dataDir := t.TempDir()
	src := filepath.Join(t.TempDir(), "my-ext")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "schema_version = 1\nid = \"local-demo\"\nversion = \"0.1.0\"\npublisher = \"acme\"\nname = \"Local Demo\"\npermissions = [\"storage\"]\n\n[runtime]\ntype = \"sandbox\"\ndockerfile = \"Dockerfile\"\ncontext = \".\"\nport = 18900\n\n[[contributes.view]]\nid = \"main\"\ntitle = \"Local Demo\"\n"
	if err := os.WriteFile(filepath.Join(src, "extension.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	setup := func(mod *Model) {
		mod.Offline = false
		mod.sup = &sandbox.Supervisor{DataDir: dataDir}
		mod.followExtensions()
	}
	m, p := extUINewProbe(t, dataDir, nil, ggui.Sz(1280, 860), setup)
	defer p.Close()
	defer m.CloseExtensions(2 * time.Second)
	ggui.RunAction(func(u ggui.UI) { m.SetExtensionsEnabled(u, true) })
	extUISettle(t, p, func() bool { return m.extMgrPtr.Load() != nil }, "manager")
	ggui.RunAction(func(u ggui.UI) { m.Go(u, PageExtensions) })
	p.Frame()

	// click presses the last node of the role with the name: what is on
	// top is last in the tree.
	click := func(role ggui.Role, name string) {
		t.Helper()
		var hit *ggui.SemNode
		extUISettle(t, p, func() bool {
			hit = nil
			for _, n := range p.Semantics().All() {
				if n.Role == role && n.Name == name && n.Rect.Size.W > 0 {
					hit = &n
				}
			}
			return hit != nil
		}, string(role)+" "+name)
		p.Click(ggui.Pt(hit.Rect.Origin.X+hit.Rect.Size.W/2, hit.Rect.Origin.Y+hit.Rect.Size.H/2))
	}
	install := func(round string) {
		t.Helper()
		click(ggui.RoleButton, "Install extension…")
		click(ggui.RoleRadio, "Local folder")
		click(ggui.RoleTextField, "Local extension folder")
		p.Text(src)
		p.Frame()
		click(ggui.RoleButton, "Install")
		extUISettle(t, p, func() bool {
			return !snapshot(m.ExtInstallOpen) && extUISemHasText(p.Semantics(), "Allow & Build")
		}, "installed, "+round)
		p.Settle(2 * time.Second)
	}
	install("first")
	click(ggui.RoleMenu, "More for Local Demo")
	click(ggui.RoleMenuItem, "Uninstall and delete its data…")
	click(ggui.RoleButton, "Uninstall and delete")
	extUISettle(t, p, func() bool {
		return extUISemHasText(p.Semantics(), "No extensions installed.")
	}, "uninstalled")
	p.Settle(2 * time.Second)
	install("again")

	// The window is used as before.
	click(ggui.RoleTab, "Labs")
	extUISettle(t, p, func() bool { return snapshot(m.Page) == PageLabs }, "the sidebar takes a click")
}
