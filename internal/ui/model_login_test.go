//go:build !windows

package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/store"
)

// The start at login is registered to start the app hidden, the switch
// shows what the system holds, a registration from another place is
// written again and an up-to-date one is left alone, and the entry builds
// before ggui's registration wrote on Linux is replaced. The registration
// lives under the home directory, so a made-up home keeps the test out of
// the real one.
func TestStartAtLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	registrations := filepath.Join(home, ".config", "autostart", "*.desktop")
	if runtime.GOOS == "darwin" {
		registrations = filepath.Join(home, "Library", "LaunchAgents", "*.plist")
	}
	registration := func() (string, string) {
		t.Helper()
		found, _ := filepath.Glob(registrations)
		if len(found) != 1 {
			t.Fatalf("registrations %v, want one", found)
		}
		b, err := os.ReadFile(found[0])
		if err != nil {
			t.Fatal(err)
		}
		return found[0], string(b)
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

	ggui.RunAction(func(u ggui.UI) { m.refreshAutostart(u) })
	if snapshot(m.Autostart) {
		t.Fatal("on in an empty home")
	}
	ggui.RunAction(func(u ggui.UI) { m.SetAutostart(u, true) })
	if !snapshot(m.Autostart) {
		t.Fatal("off after it was turned on")
	}
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	path, data := registration()
	if !strings.Contains(data, exe) || !strings.Contains(data, "-"+HiddenFlag) {
		t.Errorf("registered\n%s\nwhich does not start %s hidden", data, exe)
	}
	if got := snapshot(m.Settings).LoginCommand; got != loginCommand() {
		t.Errorf("remembered %q", got)
	}

	// Up to date, it is not written again.
	os.WriteFile(path, []byte("left alone"), 0o644)
	ggui.RunAction(func(u ggui.UI) { m.refreshAutostart(u) })
	if _, data := registration(); data != "left alone" {
		t.Errorf("an up-to-date registration was written again: %s", data)
	}
	// Registered from another place, it is.
	ggui.RunAction(func(u ggui.UI) {
		m.UpdateSettings(u, func(s *store.Settings) { s.LoginCommand = "/old/place/gvx-desktop -hidden" })
	})
	ggui.RunAction(func(u ggui.UI) { m.refreshAutostart(u) })
	if _, data := registration(); !strings.Contains(data, exe) {
		t.Errorf("a registration from another place was left: %s", data)
	}
	if got := snapshot(m.Settings).LoginCommand; got != loginCommand() || !snapshot(m.Autostart) {
		t.Errorf("after registering again: remembered %q, on %v", got, snapshot(m.Autostart))
	}

	ggui.RunAction(func(u ggui.UI) { m.SetAutostart(u, false) })
	if snapshot(m.Autostart) || snapshot(m.Settings).LoginCommand != "" {
		t.Errorf("after turning it off: on %v, remembered %q", snapshot(m.Autostart), snapshot(m.Settings).LoginCommand)
	}
	if found, _ := filepath.Glob(registrations); len(found) != 0 {
		t.Errorf("left %v", found)
	}

	if runtime.GOOS == "darwin" {
		return
	}
	old := filepath.Join(home, ".config", "autostart", "gvx-desktop.desktop")
	os.WriteFile(old, []byte("[Desktop Entry]\nExec=/old/gvx-desktop -hidden\n"), 0o644)
	ggui.RunAction(func(u ggui.UI) { m.refreshAutostart(u) })
	if _, err := os.Stat(old); err == nil {
		t.Error("the entry of an older build was left")
	}
	if _, data := registration(); !strings.Contains(data, exe) || !snapshot(m.Autostart) {
		t.Errorf("the entry of an older build was not replaced: %s", data)
	}
}

func TestAppBundleLaunchAgentUsesOpen(t *testing.T) {
	home := t.TempDir()
	bundle := filepath.Join(home, "Applications", "GVX Desktop.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", "gvx-desktop")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate a binary Info.plist (bplist00): writeBundleLaunchAgent must use
	// the supplied ggui.AppID rather than XML-parsing Info.plist.
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte("bplist00\x00\x01"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := appBundleForExecutable(exe); got != bundle {
		t.Fatalf("appBundleForExecutable = %q, want %q", got, bundle)
	}
	upperBundle := filepath.Join(home, "Applications", "GVX Desktop.APP")
	upperExe := filepath.Join(upperBundle, "Contents", "MacOS", "gvx-desktop")
	if got := appBundleForExecutable(upperExe); got != upperBundle {
		t.Fatalf("appBundleForExecutable(.APP) = %q, want %q", got, upperBundle)
	}
	if got := appBundleForExecutable("/usr/local/bin/gvx-desktop"); got != "" {
		t.Fatalf("appBundleForExecutable(non-bundle) = %q, want empty", got)
	}
	wantCmd := "/usr/bin/open -g -a " + bundle + " --args -" + HiddenFlag
	if got := loginCommandFor("darwin", exe); got != wantCmd {
		t.Fatalf("loginCommandFor(darwin, bundle) = %q, want %q", got, wantCmd)
	}
	if got := loginCommandFor("linux", exe); got != exe+" -"+HiddenFlag {
		t.Fatalf("loginCommandFor(linux, bundle) = %q", got)
	}

	const customID = "com.example.custom/gvx:desktop"
	if got, err := sanitizeLaunchAgentID(customID); err != nil || got != "com.example.custom_gvx_desktop" {
		t.Fatalf("sanitizeLaunchAgentID = (%q, %v)", got, err)
	}
	if _, err := sanitizeLaunchAgentID(" . . "); err == nil {
		t.Fatal("sanitizeLaunchAgentID(blank) succeeded, want error")
	}

	if err := writeBundleLaunchAgent(home, customID, exe, "-"+HiddenFlag); err != nil {
		t.Fatalf("writeBundleLaunchAgent: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, "Library", "LaunchAgents", "com.example.custom_gvx_desktop.plist"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{
		"<key>Label</key>\n\t<string>com.example.custom_gvx_desktop</string>",
		"<key>AssociatedBundleIdentifiers</key>\n\t<string>com.example.custom/gvx:desktop</string>",
		"<string>/usr/bin/open</string>",
		"<string>-g</string>",
		"<string>-a</string>",
		"<string>" + bundle + "</string>",
		"<string>--args</string>",
		"<string>-" + HiddenFlag + "</string>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, exe) {
		t.Errorf("plist must not invoke bundle executable directly:\n%s", s)
	}

	if !isEphemeralDarwinBundlePath("/Volumes/GVX Desktop/GVX Desktop.app") {
		t.Error("DMG /Volumes path should be treated as ephemeral")
	}
	if !isEphemeralDarwinBundlePath("/private/var/folders/xx/yy/T/AppTranslocation/1234/d/GVX Desktop.app") {
		t.Error("AppTranslocation path should be treated as ephemeral")
	}
	if isEphemeralDarwinBundlePath("/Applications/GVX Desktop.app") {
		t.Error("/Applications bundle must not be treated as ephemeral")
	}
}
