package ext

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/keychain"
)

// An extension is allowed before it is built. One whose build was cut short
// by the manager closing is built when it is next started, not run without
// an image.
func TestManager_StartBuildsAnAllowedExtensionThatWasNeverBuilt(t *testing.T) {
	dataDir := t.TempDir()
	localDir := filepath.Join(t.TempDir(), "ext")
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `schema_version = 1
id = "cut-short"
version = "0.1.0"
publisher = "acme"
name = "Cut Short"
permissions = ["storage"]

[runtime]
type = "sandbox"
dockerfile = "Dockerfile"
`
	if err := os.WriteFile(filepath.Join(localDir, ManifestName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "Dockerfile"), []byte("FROM alpine:3.20\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The first manager closes while the build runs.
	building := make(chan struct{})
	first, err := NewManager(Config{
		DataDir:  dataDir,
		Keychain: keychain.NewMemory(),
		ImageBuilder: fakeImageBuilder{buildFn: func(ctx context.Context, _ BuildRequest, _ func(string)) (string, error) {
			close(building)
			<-ctx.Done()
			return "", ctx.Err()
		}},
		UIHost: &fakeUIHost{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := first.InstallLocal(localDir); err != nil {
		t.Fatalf("InstallLocal: %v", err)
	}
	allowed := make(chan error, 1)
	go func() { allowed <- first.AllowAndBuild("cut-short") }()
	select {
	case <-building:
	case <-time.After(5 * time.Second):
		t.Fatal("the build did not start")
	}
	_ = first.Close(3 * time.Second)
	if err := <-allowed; err == nil {
		t.Fatal("AllowAndBuild returned no error from a build that was cut short")
	}

	// The second finds it allowed and without an image.
	var builds atomic.Int32
	second, err := NewManager(Config{
		DataDir:  dataDir,
		Keychain: keychain.NewMemory(),
		ImageBuilder: fakeImageBuilder{buildFn: func(_ context.Context, req BuildRequest, _ func(string)) (string, error) {
			builds.Add(1)
			return "sha256:built-" + req.Tags[0], nil
		}},
		UIHost: &fakeUIHost{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close(3 * time.Second) }()
	if err := second.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	find := func() ExtensionInfo {
		for _, info := range second.List() {
			if info.ID == "cut-short" {
				return info
			}
		}
		return ExtensionInfo{}
	}
	deadline := time.Now().Add(5 * time.Second)
	for find().State != StateFailed && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// There is no supervisor to run it, which is what the start fails of,
	// after the build.
	info := find()
	if builds.Load() != 1 {
		t.Fatalf("the extension was built %d times before its start, want 1 (state %s: %s)", builds.Load(), info.State, info.Error)
	}
	if info.State != StateFailed || !strings.Contains(info.Error, "supervisor") {
		t.Fatalf("state = %s (%s), want the start to fail of the missing supervisor", info.State, info.Error)
	}
	if info.Source.ImageRef == "" {
		t.Fatal("the image that was built is not on record")
	}

	// It is not built again by a start that follows.
	if err := second.Enable("cut-short"); err == nil || !strings.Contains(err.Error(), "supervisor") {
		t.Fatalf("Enable = %v, want the missing supervisor", err)
	}
	if builds.Load() != 1 {
		t.Fatalf("an extension with its image on record was built again: %d builds", builds.Load())
	}
}

func TestLastOutputLine(t *testing.T) {
	lines := []string{
		"── Starting ext-demo · 2026-01-01 00:00:00",
		"$ rungvx run --name ext-demo img",
		`rungvx run: init sandbox: image "img" is not in the local cache`,
		"",
		"── Failed with code 1",
	}
	if got, want := lastOutputLine(lines), `rungvx run: init sandbox: image "img" is not in the local cache`; got != want {
		t.Fatalf("lastOutputLine = %q, want %q", got, want)
	}
	if got := lastOutputLine(lines[:2]); got != "" {
		t.Fatalf("lastOutputLine of the supervisor's lines alone = %q, want none", got)
	}
}
