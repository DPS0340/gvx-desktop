package ext

import (
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	// labelMountDockerSock records that an extension child sandbox requested
	// MountDockerSock so start/restore can dynamically re-inject the latest
	// scoped Docker proxy socket or ephemeral loopback TCP port and enforce
	// PermDocker revocation.
	labelMountDockerSock = "io.gvx.mount_docker_sock"

	hostGatewayIPv4  = "10.0.2.2"
	hostLoopbackIPv4 = "127.0.0.1"
)

// formatScopedDockerEndpoint returns the canonical scoped Docker endpoint
// scheme: "unix://<sockPath>" on Unix and "tcp://<addr>" on Windows/TCP.
func formatScopedDockerEndpoint(sockPath string, addr net.Addr) string {
	if sockPath != "" {
		return "unix://" + sockPath
	}
	if addr == nil {
		return ""
	}
	return "tcp://" + addr.String()
}

// parseLoopbackTCPPort extracts the TCP port from a loopback endpoint such as
// "tcp://127.0.0.1:12345" (also accepting legacy "http://127.0.0.1:12345").
func parseLoopbackTCPPort(endpoint string) (int, bool) {
	ep := strings.TrimSpace(endpoint)
	var hostPort string
	switch {
	case strings.HasPrefix(ep, "tcp://"):
		hostPort = strings.TrimPrefix(ep, "tcp://")
	case strings.HasPrefix(ep, "http://"):
		hostPort = strings.TrimPrefix(ep, "http://")
	default:
		return 0, false
	}
	host, portStr, err := net.SplitHostPort(hostPort)
	if err != nil {
		return 0, false
	}
	if host != hostLoopbackIPv4 {
		return 0, false
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return 0, false
	}
	return p, true
}

// guestGatewayDockerEndpoint translates a host loopback TCP Docker endpoint
// ("tcp://127.0.0.1:<port>") to the guest NAT gateway endpoint
// ("tcp://10.0.2.2:<port>") and returns its TCP port.
func guestGatewayDockerEndpoint(endpoint string) (guestEndpoint string, port int, ok bool) {
	p, valid := parseLoopbackTCPPort(endpoint)
	if !valid {
		return "", 0, false
	}
	return fmt.Sprintf("tcp://%s:%d", hostGatewayIPv4, p), p, true
}

type natPolicyDoc struct {
	Egress  natPolicyDir `json:"egress"`
	Ingress natPolicyDir `json:"ingress"`
}

type natPolicyDir struct {
	Default string          `json:"default"`
	Rules   []natPolicyRule `json:"rules,omitempty"`
}

type natPolicyRule struct {
	Action   string `json:"action"`
	CIDR     string `json:"cidr,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Ports    string `json:"ports,omitempty"`
}

// buildHostGatewayOnlyNATPolicy builds a gvx NAT firewall policy JSON that
// denies all egress by default (blocking LAN, internet, UDP/DNS, and all other
// host ports) and allows only TCP traffic to the host gateway (10.0.2.2/32)
// and its post-NAT loopback alias (127.0.0.1/32) on allowedTCPPorts.
//
// Ingress also defaults to "deny": when allowLoopbackIngress is true (for the
// parent extension runtime publishing its own 127.0.0.1 Extension/WebUI ports),
// only TCP from host loopback 127.0.0.1/32 is allowed; child sandboxes pass
// allowLoopbackIngress=false so no inbound connections are accepted at all.
//
// Per z.gfire.dev/gvx/pkg/netbackend/nat_policy.go, NATPolicyEgress evaluates
// both flow.Remote (10.0.2.2) and flow.RemoteAlias (127.0.0.1), so both CIDRs
// must be explicitly permitted for each port, and IsolateLAN must be false when
// allowedTCPPorts is non-empty.
func buildHostGatewayOnlyNATPolicy(allowedTCPPorts []int, allowLoopbackIngress bool) []byte {
	ports := make([]int, 0, len(allowedTCPPorts))
	for _, p := range allowedTCPPorts {
		if p > 0 && p <= 65535 && !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}
	slices.Sort(ports)

	doc := natPolicyDoc{
		Egress:  natPolicyDir{Default: "deny"},
		Ingress: natPolicyDir{Default: "deny"},
	}
	for _, p := range ports {
		ps := strconv.Itoa(p)
		doc.Egress.Rules = append(doc.Egress.Rules,
			natPolicyRule{Action: "allow", CIDR: hostGatewayIPv4 + "/32", Protocol: "tcp", Ports: ps},
			natPolicyRule{Action: "allow", CIDR: hostLoopbackIPv4 + "/32", Protocol: "tcp", Ports: ps},
		)
	}
	if allowLoopbackIngress {
		doc.Ingress.Rules = append(doc.Ingress.Rules,
			natPolicyRule{Action: "allow", CIDR: hostLoopbackIPv4 + "/32", Protocol: "tcp"},
		)
	}
	raw, _ := json.Marshal(doc)
	return append(raw, '\n')
}

func managedSandboxNATPolicyPath(dataDir, extID, sbxID string) string {
	return filepath.Join(ExtensionDataDir(dataDir, extID), "sbx-"+sbxID+"-nat-policy.json")
}

func isManagedSandboxNATPolicyPath(dataDir, extID, sbxID, curPath string) bool {
	if curPath == "" || dataDir == "" || extID == "" || sbxID == "" {
		return false
	}
	return filepath.Clean(curPath) == filepath.Clean(managedSandboxNATPolicyPath(dataDir, extID, sbxID))
}

func writeHostGatewayOnlyNATPolicy(dataDir, extID, fileName string, allowedTCPPorts []int, allowLoopbackIngress bool) (string, error) {
	polPath := filepath.Join(ExtensionDataDir(dataDir, extID), fileName)
	data := buildHostGatewayOnlyNATPolicy(allowedTCPPorts, allowLoopbackIngress)
	if err := WriteFileAtomicWithin(dataDir, polPath, data, 0o600); err != nil {
		return "", fmt.Errorf("write NAT policy %s: %w", fileName, err)
	}
	return polPath, nil
}
