//go:build darwin

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"

	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestDarwinBundleRegisterLoginRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bundle1 := filepath.Join(home, "Applications", "GVX Desktop.app")
	exe1 := filepath.Join(bundle1, "Contents", "MacOS", "gvx-desktop")
	bundle2 := filepath.Join(home, "Other", "GVX Desktop.app")
	exe2 := filepath.Join(bundle2, "Contents", "MacOS", "gvx-desktop")

	origExe := loginExecutableFunc
	origSet := setOpenAtLoginFunc
	t.Cleanup(func() {
		loginExecutableFunc = origExe
		setOpenAtLoginFunc = origSet
	})

	currentExe := exe1
	var exeErr error
	loginExecutableFunc = func() (string, error) {
		if exeErr != nil {
			return "", exeErr
		}
		return currentExe, nil
	}

	var setTrueCalls, setFalseCalls int
	setOpenAtLoginFunc = func(id string, enabled bool, args ...string) error {
		if enabled {
			setTrueCalls++
		} else {
			setFalseCalls++
		}
		return platform.SetOpenAtLogin(id, enabled, args...)
	}

	dir := t.TempDir()
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(store.Store{Dir: dir}, dir)
		m.Offline = true
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()

	plistGlob := filepath.Join(home, "Library", "LaunchAgents", "*.plist")
	readSinglePlist := func() (string, string) {
		t.Helper()
		found, err := filepath.Glob(plistGlob)
		if err != nil {
			t.Fatal(err)
		}
		if len(found) != 1 {
			t.Fatalf("LaunchAgents plists = %v, want 1", found)
		}
		b, err := os.ReadFile(found[0])
		if err != nil {
			t.Fatal(err)
		}
		return found[0], string(b)
	}

	// Enable autostart for a .app bundle: must skip ggui.SetOpenAtLogin(true)
	// and perform a single atomic write under ggui.AppID()'s sanitized name.
	ggui.RunAction(func(u ggui.UI) { m.SetAutostart(u, true) })
	if setTrueCalls != 0 {
		t.Fatalf("ggui.SetOpenAtLogin(true) called %d times for .app bundle, want 0", setTrueCalls)
	}
	if !snapshot(m.Autostart) {
		t.Fatal("Autostart is false after enabling for .app bundle")
	}
	wantCmd1 := "/usr/bin/open -g -a " + bundle1 + " --args -" + HiddenFlag
	if got := snapshot(m.Settings).LoginCommand; got != wantCmd1 {
		t.Fatalf("Settings.LoginCommand = %q, want %q", got, wantCmd1)
	}
	path, data := readSinglePlist()
	wantID, err := sanitizeLaunchAgentID(ggui.AppID())
	if err != nil {
		t.Fatalf("sanitizeLaunchAgentID(ggui.AppID()): %v", err)
	}
	wantFile := wantID + ".plist"
	if filepath.Base(path) != wantFile {
		t.Fatalf("plist filename = %q, want %q", filepath.Base(path), wantFile)
	}
	for _, want := range []string{
		"<key>AssociatedBundleIdentifiers</key>\n\t<string>" + ggui.AppID() + "</string>",
		"<string>/usr/bin/open</string>",
		"<string>" + bundle1 + "</string>",
		"<string>-" + HiddenFlag + "</string>",
	} {
		if !strings.Contains(data, want) {
			t.Errorf("plist missing %q:\n%s", want, data)
		}
	}
	if strings.Contains(data, exe1) {
		t.Errorf("plist must not directly invoke bundle executable:\n%s", data)
	}

	// Up-to-date registration is left untouched by refreshAutostart.
	if err := os.WriteFile(path, []byte("left alone"), 0o644); err != nil {
		t.Fatal(err)
	}
	ggui.RunAction(func(u ggui.UI) { m.refreshAutostart(u) })
	if _, data := readSinglePlist(); data != "left alone" {
		t.Fatalf("up-to-date bundle plist was rewritten:\n%s", data)
	}

	// Moving the .app bundle triggers an atomic rewrite to the new bundle path,
	// still without invoking ggui.SetOpenAtLogin(true).
	currentExe = exe2
	ggui.RunAction(func(u ggui.UI) { m.refreshAutostart(u) })
	if setTrueCalls != 0 {
		t.Fatalf("ggui.SetOpenAtLogin(true) called %d times on bundle move, want 0", setTrueCalls)
	}
	if _, data := readSinglePlist(); !strings.Contains(data, "<string>"+bundle2+"</string>") {
		t.Fatalf("moved bundle plist not updated:\n%s", data)
	}

	// Disabling autostart delegates to ggui.SetOpenAtLogin(false) and removes
	// the exact same plist file, leaving zero plists behind.
	ggui.RunAction(func(u ggui.UI) { m.SetAutostart(u, false) })
	if setFalseCalls != 1 {
		t.Fatalf("ggui.SetOpenAtLogin(false) called %d times, want 1", setFalseCalls)
	}
	if snapshot(m.Autostart) || snapshot(m.Settings).LoginCommand != "" {
		t.Fatalf("after disable: Autostart=%v LoginCommand=%q", snapshot(m.Autostart), snapshot(m.Settings).LoginCommand)
	}
	if found, _ := filepath.Glob(plistGlob); len(found) != 0 {
		t.Fatalf("disable left behind plists: %v", found)
	}

	// os.Executable() errors must propagate rather than being swallowed or
	// falling back to a direct-exec plist.
	wantErr := errors.New("executable path unavailable")
	exeErr = wantErr
	if err := call(func(u ggui.UI) error { return m.registerLogin(u, true) }); !errors.Is(err, wantErr) {
		t.Fatalf("registerLogin(true) with os.Executable error = %v, want %v", err, wantErr)
	}
	if setTrueCalls != 0 {
		t.Fatalf("ggui.SetOpenAtLogin(true) called %d times on executable error, want 0", setTrueCalls)
	}
	if found, _ := filepath.Glob(plistGlob); len(found) != 0 {
		t.Fatalf("failed registerLogin left behind plists: %v", found)
	}
}
