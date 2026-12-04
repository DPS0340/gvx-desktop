package recipes

import (
	"strings"
	"testing"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestTraefikAndExtraMountsAndNodePortRange(t *testing.T) {
	k3s := KubernetesNode()
	if TraefikOf(k3s) {
		t.Fatalf("new cluster should have Traefik disabled: %q", k3s.Command)
	}
	withT := WithTraefik(k3s, true)
	if !TraefikOf(withT) || strings.Contains(withT.Command, "traefik") {
		t.Fatalf("WithTraefik(true) command = %q", withT.Command)
	}
	if len(LoadBalancerPorts(withT)) != 2 {
		t.Fatalf("WithTraefik(true) LoadBalancerPorts = %v, want [80 443]", LoadBalancerPorts(withT))
	}
	off := WithTraefik(withT, false)
	if TraefikOf(off) || len(LoadBalancerPorts(off)) != 0 {
		t.Fatalf("WithTraefik(false): traefik=%v ports=%v", TraefikOf(off), off.Ports)
	}

	// ExtraMounts preserves /var/lib/rancher and /output.
	withM := WithExtraMounts(k3s, []sandbox.Mount{{Source: "/tmp/code", Target: "/workspace", ReadOnly: true}})
	if got := ExtraMountsOf(withM); len(got) != 1 || got[0].Target != "/workspace" || got[0].Type != sandbox.MountBind {
		t.Fatalf("ExtraMountsOf = %+v", got)
	}
	if len(withM.Mounts) != 3 {
		t.Fatalf("total mounts = %d, want 3", len(withM.Mounts))
	}

	// NodePort range update.
	ranged := WithNodePortRange(k3s, 30020, 30039)
	if got := NodePortRanges(ranged); len(got) != 1 || got[0] != "30020–30039" {
		t.Fatalf("NodePortRanges = %v, want [30020–30039]", got)
	}
	none := WithNodePortRange(ranged, 0, -1)
	if got := NodePortRanges(none); len(got) != 0 {
		t.Fatalf("removed NodePortRanges = %v", got)
	}
}
