//go:build darwin

package term

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundledLibraryPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "Demo.app", "Contents", "MacOS", "demo")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := bundledLibraryPath(exe); got != "" {
		t.Fatalf("a bundle without the library gave %q", got)
	}
	lib := filepath.Join(root, "Demo.app", "Contents", "Frameworks", bundledLibrary)
	if err := os.MkdirAll(filepath.Dir(lib), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := bundledLibraryPath(exe); got != lib {
		t.Fatalf("the bundle's library is at %q, want %q", got, lib)
	}
	// Started through a link, as a command on the PATH would be, it is
	// still the bundle's.
	link := filepath.Join(root, "demo-link")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	if got := bundledLibraryPath(link); got != lib {
		t.Fatalf("through a link the library is at %q, want %q", got, lib)
	}
}
