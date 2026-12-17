package ui

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"

	"github.com/ironpark/gvx-desktop/internal/store"
)

// HiddenFlag names the flag, without its dash, that a start at login
// passes the app, which then starts in the tray without showing its window.
const HiddenFlag = "hidden"

var (
	loginExecutableFunc = currentLoginExecutable
	loginAppIDFunc      = ggui.AppID
	setOpenAtLoginFunc  = platform.SetOpenAtLogin
)

// The registration of a start at login is ggui's, named for the app's id:
// the bundle identifier, the id ggui build links in, or the one main gives
// SingleInstance, which are all io.github.ironpark.gvx-desktop. A binary
// built otherwise has the last only once SingleInstance has run, so the
// registration is read no sooner than Start.

func currentLoginExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

// loginCommand is what a start at login runs, the program running now and
// its flag, as the settings remember it.
func loginCommand() string {
	exe, err := loginExecutableFunc()
	if err != nil {
		return ""
	}
	return loginCommandFor(goruntime.GOOS, exe)
}

func loginCommandFor(goos, exe string) string {
	if goos == "darwin" {
		if bundle := appBundleForExecutable(exe); bundle != "" {
			return "/usr/bin/open -g -a " + bundle + " --args -" + HiddenFlag
		}
	}
	return exe + " -" + HiddenFlag
}

// appBundleForExecutable returns the enclosing .app bundle path when exe is
// <bundle>.app/Contents/MacOS/<binary>, or "" otherwise.
func appBundleForExecutable(exe string) string {
	if exe == "" {
		return ""
	}
	macOSDir := filepath.Dir(exe)
	if filepath.Base(macOSDir) != "MacOS" {
		return ""
	}
	contentsDir := filepath.Dir(macOSDir)
	if filepath.Base(contentsDir) != "Contents" {
		return ""
	}
	bundle := filepath.Dir(contentsDir)
	if !strings.EqualFold(filepath.Ext(bundle), ".app") {
		return ""
	}
	return bundle
}

// sanitizeLaunchAgentID matches ggui/platform's sanitizeLoginID filename
// sanitization so the LaunchAgent filename and Label always agree with
// platform.OpenAtLogin and platform.SetOpenAtLogin(id, false).
func sanitizeLaunchAgentID(id string) (string, error) {
	name := strings.Map(func(r rune) rune {
		switch {
		case r < ' ', strings.ContainsRune(`/\:*?"<>|`, r):
			return '_'
		}
		return r
	}, id)
	name = strings.Trim(name, ". ")
	if name == "" {
		return "", errors.New("platform: login item id is empty")
	}
	return name, nil
}

// launchAgentForOpen builds a macOS LaunchAgent plist that starts bundle via
// `/usr/bin/open -g -a <bundle> --args ...` through LaunchServices instead of
// executing the app bundle's binary directly from launchd (which triggers
// AMFI Launch Constraint Violation on modern macOS for ad-hoc signed bundles
// carrying virtualization entitlements and provenance metadata).
func launchAgentForOpen(label, bundleID, bundle string, args ...string) []byte {
	var b bytes.Buffer
	writeXML := func(s string) {
		_ = xml.EscapeText(&b, []byte(s))
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>`)
	writeXML(label)
	b.WriteString(`</string>`)
	if bundleID != "" {
		b.WriteString(`
	<key>AssociatedBundleIdentifiers</key>
	<string>`)
		writeXML(bundleID)
		b.WriteString(`</string>`)
	}
	b.WriteString(`
	<key>ProgramArguments</key>
	<array>
		<string>/usr/bin/open</string>
		<string>-g</string>
		<string>-a</string>
		<string>`)
	writeXML(bundle)
	b.WriteString(`</string>`)
	if len(args) > 0 {
		b.WriteString("\n\t\t<string>--args</string>")
		for _, a := range args {
			b.WriteString("\n\t\t<string>")
			writeXML(a)
			b.WriteString("</string>")
		}
	}
	b.WriteString(`
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`)
	return b.Bytes()
}

// writeBundleLaunchAgent atomically writes the LaunchAgent plist for a macOS
// .app bundle under the sanitized appID so launchd invokes
// `/usr/bin/open -g -a <bundle> --args ...` and ggui.OpenAtLogin /
// ggui.SetOpenAtLogin(false) manage the exact same plist file.
func writeBundleLaunchAgent(home, appID, exe string, args ...string) error {
	bundle := appBundleForExecutable(exe)
	if bundle == "" {
		return nil
	}
	plistID, err := sanitizeLaunchAgentID(appID)
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, plistID+".plist")
	tmp, err := os.CreateTemp(dir, "."+plistID+".plist-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(launchAgentForOpen(plistID, strings.TrimSpace(appID), bundle, args...)); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// SetAutostart registers the app to start when the user logs in, or takes
// the registration away. The system's record is what is true, so the
// switch follows it rather than the settings.
func (m *Model) SetAutostart(u ggui.UI, on bool) {
	if err := m.registerLogin(u, on); err != nil {
		m.toastError(u, tr("Could not change what starts at login"), err)
	}
	m.readAutostart(u)
}

// registerLogin registers the start at login, or takes it away, and
// remembers what it registered.
func (m *Model) registerLogin(u ggui.UI, on bool) error {
	if on {
		handled, err := setDarwinBundleLoginItem("-" + HiddenFlag)
		if err != nil {
			return err
		}
		if !handled {
			if err := setOpenAtLoginFunc(loginAppIDFunc(), true, "-"+HiddenFlag); err != nil {
				return err
			}
		}
	} else {
		if err := setOpenAtLoginFunc(loginAppIDFunc(), false, "-"+HiddenFlag); err != nil {
			return err
		}
	}
	cmd := ""
	if on {
		cmd = loginCommand()
	}
	if u.Peek(m.Settings).LoginCommand != cmd {
		m.UpdateSettings(u, func(s *store.Settings) { s.LoginCommand = cmd })
	}
	return nil
}

// readAutostart has the switch show whether the system will start the app.
func (m *Model) readAutostart(u ggui.UI) {
	on, _ := platform.OpenAtLogin(loginAppIDFunc())
	u.Set(m.Autostart, on)
}

// isEphemeralDarwinBundlePath reports whether bundle lives under a macOS
// Gatekeeper App Translocation path or a mounted disk image (/Volumes/...),
// which must not overwrite an existing LaunchAgent registration.
func isEphemeralDarwinBundlePath(bundle string) bool {
	if bundle == "" {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(bundle))
	return strings.Contains(clean, "/AppTranslocation/") || strings.HasPrefix(clean, "/Volumes/")
}

// refreshAutostart registers the start at login again when it was
// registered from another place: the registration names the program by its
// path, which moving or updating the app elsewhere leaves behind. One that
// is up to date is not written again, which macOS could take for a new
// login item and tell the user of.
func (m *Model) refreshAutostart(u ggui.UI) {
	on, _ := platform.OpenAtLogin(loginAppIDFunc())
	ephemeral := false
	if goruntime.GOOS == "darwin" {
		if exe, err := loginExecutableFunc(); err == nil {
			ephemeral = isEphemeralDarwinBundlePath(appBundleForExecutable(exe))
		}
	}
	if removeOldAutostartEntry() || (on && !ephemeral && u.Peek(m.Settings).LoginCommand != loginCommand()) {
		_ = m.registerLogin(u, true)
	}
	m.readAutostart(u)
}

// removeOldAutostartEntry removes the XDG autostart entry that builds of
// the app before it used ggui's registration wrote, which was named for the
// program, gvx-desktop.desktop, where ggui names it for the app's id, and
// reports whether there was one. The launch agent and the Run value were
// named for the id already, so ggui finds those and writes them over.
func removeOldAutostartEntry() bool {
	if goruntime.GOOS == "darwin" || goruntime.GOOS == "windows" {
		return false
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return false
	}
	return os.Remove(filepath.Join(dir, "autostart", "gvx-desktop.desktop")) == nil
}
