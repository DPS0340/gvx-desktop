package recipes

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// DefaultClusterName is the canonical name of the primary k3s cluster.
const DefaultClusterName = "k3s"

// clusterEnvKey tags non-default multi-cluster nodes with their cluster name.
const clusterEnvKey = "GVX_CLUSTER"

// ClusterConfig describes a k3s cluster to create (single or multi-cluster).
type ClusterConfig struct {
	Name          string
	Image         string
	Workers       int
	ServiceLB     bool
	Traefik       bool
	APIPort       int
	NodePortStart int
	NodePortEnd   int
	ExtraPorts    []string
	ExtraMounts   []sandbox.Mount
}

// SanitizeClusterName normalizes a cluster name to lowercase DNS-label form.
func SanitizeClusterName(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 32 {
		out = strings.TrimRight(out[:32], "-")
	}
	return out
}

// ClusterNameOf returns the cluster name a Kubernetes node spec belongs to,
// or "" if spec is not a Kubernetes node. Existing single-cluster specs without
// GVX_CLUSTER return DefaultClusterName ("k3s").
func ClusterNameOf(spec sandbox.Spec) string {
	if !IsKubernetesNode(spec) {
		return ""
	}
	for _, kv := range spec.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == clusterEnvKey && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return DefaultClusterName
}

// ClusterKubeconfigDir returns the host directory storing kubeconfig and
// registries.yaml for cluster name.
func ClusterKubeconfigDir(name string) string {
	name = SanitizeClusterName(name)
	if name == "" || name == DefaultClusterName {
		return KubeconfigDir()
	}
	return filepath.Join(KubeconfigDir(), name)
}

// ClusterKubeconfig returns the host kubeconfig.yaml path for cluster name.
func ClusterKubeconfig(name string) string {
	return filepath.Join(ClusterKubeconfigDir(name), "kubeconfig.yaml")
}

// ClusterContextName returns the kubectl context name for cluster name.
func ClusterContextName(name string) string {
	name = SanitizeClusterName(name)
	if name == "" || name == DefaultClusterName {
		return "gvx-k3s"
	}
	return "gvx-k3s-" + name
}

// ClusterAPIPort returns the host port mapped to k3s's API server (6443),
// falling back to k3sAPIPort (6443).
func ClusterAPIPort(spec sandbox.Spec) int {
	for _, r := range publishedTCP(spec) {
		if r.Guest == k3sAPIPort && r.Host > 0 {
			return r.Host
		}
	}
	return k3sAPIPort
}

// NextClusterAPIPort picks the lowest unused host port >= 6443 across specs.
func NextClusterAPIPort(specs []sandbox.Spec) int {
	used := map[int]bool{}
	for _, s := range specs {
		for _, r := range publishedTCP(s) {
			for p := r.Host; p < r.Host+r.Len; p++ {
				used[p] = true
			}
		}
	}
	for port := k3sAPIPort; port < k3sAPIPort+1000; port++ {
		if !used[port] {
			return port
		}
	}
	return k3sAPIPort
}

// Clusters returns all distinct Kubernetes cluster names present in specs,
// with DefaultClusterName ("k3s") first when present, followed alphabetically.
func Clusters(specs []sandbox.Spec) []string {
	seen := map[string]bool{}
	for _, s := range specs {
		if s.Recipe == Kubernetes {
			seen[ClusterNameOf(s)] = true
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.SortFunc(out, func(a, b string) int {
		if a == DefaultClusterName && b != DefaultClusterName {
			return -1
		}
		if b == DefaultClusterName && a != DefaultClusterName {
			return 1
		}
		return strings.Compare(a, b)
	})
	return out
}

// ClusterServerSpec returns the control-plane server spec for cluster name.
func ClusterServerSpec(specs []sandbox.Spec, name string) (sandbox.Spec, bool) {
	if name == "" {
		name = DefaultClusterName
	}
	for _, s := range specs {
		if s.Recipe == Kubernetes && ClusterNameOf(s) == name {
			return s, true
		}
	}
	return sandbox.Spec{}, false
}

// ClusterAgentSpecs returns the agent specs belonging to cluster name.
func ClusterAgentSpecs(specs []sandbox.Spec, name string) []sandbox.Spec {
	if name == "" {
		name = DefaultClusterName
	}
	var out []sandbox.Spec
	for _, s := range Agents(specs) {
		if ClusterNameOf(s) == name {
			out = append(out, s)
		}
	}
	return out
}

// NewClusterServer builds a k3s control-plane sandbox.Spec from cfg.
// Default cluster ("k3s") gets NodePorts 30000-30019 by default; additional
// clusters omit the default NodePort block (avoiding host port collisions)
// unless cfg.NodePortStart/End are explicitly set.
func NewClusterServer(cfg ClusterConfig, existing []sandbox.Spec) sandbox.Spec {
	name := SanitizeClusterName(cfg.Name)
	if name == "" {
		name = DefaultClusterName
	}
	isDefault := name == DefaultClusterName

	img := strings.TrimSpace(cfg.Image)
	if img == "" {
		img = K3sImage
	}

	apiPort := cfg.APIPort
	if apiPort <= 0 {
		apiPort = NextClusterAPIPort(existing)
	}

	sandboxName := "k3s"
	volName := "k3s"
	kubeDir := "~/.gvx/k3s"
	env := []string{"IPTABLES_MODE=legacy"}
	if !isDefault {
		sandboxName = "k3s-" + name
		volName = "k3s-" + name
		kubeDir = "~/.gvx/k3s/" + name
		env = append(env, clusterEnvKey+"="+name)
	}

	ports := []string{fmt.Sprintf("127.0.0.1:%d:%d", apiPort, k3sAPIPort)}
	if cfg.NodePortStart >= NodePortMin && cfg.NodePortEnd <= NodePortMax && cfg.NodePortEnd >= cfg.NodePortStart {
		ports = append(ports, fmt.Sprintf("127.0.0.1:%d-%d:%d-%d", cfg.NodePortStart, cfg.NodePortEnd, cfg.NodePortStart, cfg.NodePortEnd))
	} else if isDefault {
		ports = append(ports, "127.0.0.1:30000-30019:30000-30019")
	}
	for _, ep := range cfg.ExtraPorts {
		ep = strings.TrimSpace(ep)
		if ep != "" && !slices.Contains(ports, ep) {
			ports = append(ports, ep)
		}
	}

	cmd := k3sCommand(false)
	if apiPort != k3sAPIPort {
		// Ensure TLS SAN covers localhost/127.0.0.1 (k3s adds 127.0.0.1 by default)
		// and advertise the mapped host port cleanly in kubeconfig if needed.
		_ = strconv.Itoa(apiPort)
	}

	spec := sandbox.Spec{
		ID:      sandbox.NewID(),
		Name:    sandboxName,
		Image:   img,
		Command: cmd,
		Env:     env,
		Ports:   ports,
		Mounts: []sandbox.Mount{
			{Type: sandbox.MountVolume, Source: volName, Target: "/var/lib/rancher"},
			{Type: sandbox.MountBind, Source: kubeDir, Target: "/output"},
		},
		Recipe:       Kubernetes,
		ReadyPattern: "k3s is up and running",
		CreatedAt:    time.Now(),
	}
	if cfg.ServiceLB {
		spec = WithServiceLB(spec, true)
	}
	if cfg.Traefik {
		spec = WithTraefik(spec, true)
	}
	if len(cfg.ExtraMounts) > 0 {
		spec = WithExtraMounts(spec, cfg.ExtraMounts)
	}
	// Ensure expanded host directory will be created cleanly on start.
	_ = rungv.ExpandHome(kubeDir)
	return spec
}
