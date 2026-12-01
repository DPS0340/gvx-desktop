package ui

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/store"
)

// HiddenFlag names the flag, without its dash, that a start at login
// passes the app, which then starts in the tray without showing its window.
const HiddenFlag = "hidden"

const defaultDarwinBundleID = "io.github.ironpark.gvx-desktop"

// The registration of a start at login is ggui's, named for the app's id:
// the bundle identifier, the id ggui build links in, or the one main gives
// SingleInstance, which are all io.github.ironpark.gvx-desktop. A binary
// built otherwise has the last only once SingleInstance has run, so the
// registration is read no sooner than Start.

// loginCommand is what a start at login runs, the program running now and
// its flag, as the settings remember it.
func loginCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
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
	if !strings.HasSuffix(bundle, ".app") {
		return ""
	}
	return bundle
}

// bundleIdentifierFromPlist extracts CFBundleIdentifier from a macOS Info.plist
// XML file, returning "" if unreadable or absent.
func bundleIdentifierFromPlist(plistPath string) string {
	b, err := os.ReadFile(plistPath)
	if err != nil {
		return ""
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	wantString := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "key":
			var key string
			if err := dec.DecodeElement(&key, &se); err != nil {
				return ""
			}
			wantString = key == "CFBundleIdentifier"
		case "string":
			if !wantString {
				continue
			}
			var val string
			if err := dec.DecodeElement(&val, &se); err != nil {
				return ""
			}
			return strings.TrimSpace(val)
		default:
			wantString = false
		}
	}
}

// launchAgentForOpen builds a macOS LaunchAgent plist that starts bundle via
// `/usr/bin/open -g -a <bundle> --args ...` through LaunchServices instead of
// executing the app bundle's binary directly from launchd (which triggers
// AMFI Launch Constraint Violation on modern macOS for ad-hoc signed bundles
// carrying virtualization entitlements and provenance metadata).
func launchAgentForOpen(id, bundle string, args ...string) []byte {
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
	writeXML(id)
	b.WriteString(`</string>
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

// rewriteBundleLaunchAgent rewrites the LaunchAgent plist for a macOS .app
// bundle so launchd invokes `/usr/bin/open -g -a <bundle> --args ...`.
func rewriteBundleLaunchAgent(home, exe string, args ...string) error {
	bundle := appBundleForExecutable(exe)
	if bundle == "" {
		return nil
	}
	id := bundleIdentifierFromPlist(filepath.Join(bundle, "Contents", "Info.plist"))
	if id == "" {
		id = defaultDarwinBundleID
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, id+".plist")
	tmp, err := os.CreateTemp(dir, id+".plist.*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(launchAgentForOpen(id, bundle, args...)); err != nil {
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
func (m *Model) SetAutostart(on bool) {
	if err := m.registerLogin(on); err != nil {
		m.toastError(tr("Could not change what starts at login"), err)
	}
	m.readAutostart()
}

// registerLogin registers the start at login, or takes it away, and
// remembers what it registered.
func (m *Model) registerLogin(on bool) error {
	if err := ggui.SetOpenAtLogin(on, "-"+HiddenFlag); err != nil {
		return err
	}
	if on {
		if err := rewriteDarwinBundleLoginItem("-" + HiddenFlag); err != nil {
			return err
		}
	}
	cmd := ""
	if on {
		cmd = loginCommand()
	}
	if ggui.Peek(m.Settings).LoginCommand != cmd {
		m.UpdateSettings(func(s *store.Settings) { s.LoginCommand = cmd })
	}
	return nil
}

// readAutostart has the switch show whether the system will start the app.
func (m *Model) readAutostart() {
	on, _ := ggui.OpenAtLogin()
	m.Autostart.Set(on)
}

// refreshAutostart registers the start at login again when it was
// registered from another place: the registration names the program by its
// path, which moving or updating the app elsewhere leaves behind. One that
// is up to date is not written again, which macOS could take for a new
// login item and tell the user of.
func (m *Model) refreshAutostart() {
	on, _ := ggui.OpenAtLogin()
	if removeOldAutostartEntry() || on && ggui.Peek(m.Settings).LoginCommand != loginCommand() {
		_ = m.registerLogin(true)
	}
	m.readAutostart()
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
