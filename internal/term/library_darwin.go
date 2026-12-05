//go:build darwin

package term

import (
	"os"
	"path/filepath"

	"github.com/ironpark/gostty"
)

// bundledLibrary is gostty's native library as the app's bundle carries it,
// in Contents/Frameworks.
const bundledLibrary = "libgostty_zigo.dylib"

// gostty unpacks its library into the user's cache and opens it from
// there. That copy is signed ad hoc, and an app signed with a Developer ID
// runs under the hardened runtime, which opens only what Apple or the
// app's own team signed. A release therefore carries a copy in its bundle,
// signed with the rest of it, and that one is opened when the unpacked one
// was refused. A build that is not a bundle, or one signed ad hoc, never
// comes here: its unpacked copy opens.
func init() {
	if gostty.LoadError() == nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if path := bundledLibraryPath(exe); path != "" {
		_ = gostty.LoadLibrary(path)
	}
}

// bundledLibraryPath is where the bundle exe is the executable of keeps
// gostty's library, or "" when there is none there.
func bundledLibraryPath(exe string) string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	path := filepath.Join(filepath.Dir(filepath.Dir(exe)), "Frameworks", bundledLibrary)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}
