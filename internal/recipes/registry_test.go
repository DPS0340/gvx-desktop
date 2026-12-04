package recipes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestImageRegistry(t *testing.T) {
	r := ImageRegistry()
	if err := r.Validate(); err != nil {
		t.Errorf("legacy registry spec invalid: %v", err)
	}
	if r.Ports[0] != "127.0.0.1:5001:5000" || r.Volumes()[0] != "gvx-registry" || r.Recipe != Registry {
		t.Errorf("registry %+v", r)
	}
	if RegistryPort != 5001 || RegistryHost() != "host.docker.internal:5001" || RegistryLocal() != "localhost:5001" {
		t.Errorf("registry coords: port=%d host=%q local=%q", RegistryPort, RegistryHost(), RegistryLocal())
	}
	if addr, ok := HostAddress(r, 5000); !ok || addr != "127.0.0.1:5001" {
		t.Errorf("reached at %q", addr)
	}
	if got := KubernetesNode().Command; !strings.HasSuffix(got, " --private-registry=/output/registries.yaml") {
		t.Errorf("k3s %q", got)
	}
	want := `# Written by GVX Desktop at each start of the cluster: the local image
# registry, as the cluster's nodes reach it.
mirrors:
  "localhost:5001":
    endpoint:
      - "http://host.docker.internal:5001"
  "host.docker.internal:5001":
    endpoint:
      - "http://host.docker.internal:5001"
`
	if got := RegistriesYAML(); got != want {
		t.Errorf("registries.yaml\n%s", got)
	}
	if _, changed := Upgrade(r); changed {
		t.Error("legacy registry spec was unexpectedly changed by Upgrade")
	}
}

// A sandbox saved before the registry is brought to it, once, and keeps
// everything else of it.
func TestUpgrade(t *testing.T) {
	// The Docker Engine recipe is no more: its sandbox becomes one of the
	// user's own, with everything it had, once.
	old := sandbox.Spec{
		ID: "e", Name: "docker-engine", Image: "docker:dind", Command: "--tls=false --debug", Memory: "4g",
		Ports:  []string{"unix:~/.gvx/engine/dockerd.sock:2375", "127.0.0.1:9000-9019:9000-9019"},
		Mounts: []sandbox.Mount{{Type: sandbox.MountVolume, Source: "gvx-docker", Target: "/var/lib/docker"}},
		Recipe: Docker, ExtraArgs: "-auto-publish",
	}
	up, changed := Upgrade(old)
	if !changed || up.Recipe != "" {
		t.Fatalf("engine: changed %v, recipe %q", changed, up.Recipe)
	}
	want := old.Clone()
	want.Recipe = ""
	if !up.Equal(want) {
		t.Errorf("engine: more than its recipe changed:\n got %+v\nwant %+v", up, want)
	}
	if old.Recipe != Docker {
		t.Error("the sandbox given was changed")
	}
	if _, changed := Upgrade(up); changed {
		t.Error("upgraded twice")
	}
	if grace, ok := StopGrace(up, 15); ok || grace != 0 {
		t.Errorf("it stops as a recipe's sandbox still: %v %v", grace, ok)
	}

	k3s := WithServiceLB(KubernetesNode(), true)
	k3s.Command = "server --disable=traefik --write-kubeconfig=/output/kubeconfig.yaml --write-kubeconfig-mode=644"
	up, changed = Upgrade(k3s)
	if !changed || up.Command != k3s.Command+" --private-registry=/output/registries.yaml" || !ServiceLBOf(up) || len(up.Ports) != 4 {
		t.Errorf("cluster: %v %q", changed, up.Command)
	}
	if _, changed := Upgrade(up); changed {
		t.Error("upgraded twice")
	}
	mine := k3s
	mine.Command += " --private-registry=/etc/mine.yaml"
	if _, changed := Upgrade(mine); changed {
		t.Error("the user's own registries.yaml was replaced")
	}
	noOutput := k3s.Clone()
	noOutput.Mounts = noOutput.Mounts[:1]
	if _, changed := Upgrade(noOutput); changed {
		t.Error("a cluster without the /output folder was upgraded")
	}
	if _, changed := Upgrade(sandbox.Spec{Command: "sh", Image: "alpine"}); changed {
		t.Error("a sandbox of no recipe was upgraded")
	}
}

// The cluster's registries.yaml is written into the folder of this
// computer that /output is, and only for the file the recipe names.
func TestPrepare(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "k3s")
	k3s := KubernetesNode()
	k3s.Mounts[1].Source = dir
	if err := Prepare(k3s); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "registries.yaml"))
	if err != nil || string(got) != RegistriesYAML() {
		t.Fatalf("written %q, %v", got, err)
	}
	// Written again as the recipe has it, over what was changed.
	os.WriteFile(filepath.Join(dir, "registries.yaml"), []byte("x"), 0o644)
	Prepare(k3s)
	if got, _ := os.ReadFile(filepath.Join(dir, "registries.yaml")); string(got) != RegistriesYAML() {
		t.Errorf("not written again: %q", got)
	}

	other := filepath.Join(t.TempDir(), "other")
	mine := k3s.Clone()
	mine.Mounts[1].Source = other
	mine.Command = "server --private-registry=/etc/rancher/k3s/registries.yaml"
	Prepare(mine)
	old := mine.Clone()
	old.Command = "server"
	Prepare(old)
	plain := sandbox.Spec{Image: "alpine", Mounts: []sandbox.Mount{{Type: sandbox.MountBind, Source: other, Target: "/output"}}}
	Prepare(plain)
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("a file was written where none is asked for: %v", err)
	}
}
