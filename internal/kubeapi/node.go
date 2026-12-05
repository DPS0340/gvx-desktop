package kubeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Node is a node of the cluster, as far as the app reads one.
type Node struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Unschedulable bool `json:"unschedulable,omitempty"`
	} `json:"spec"`
	Status struct {
		Conditions []Condition `json:"conditions"`
		Addresses  []struct {
			Type    string `json:"type"`
			Address string `json:"address"`
		} `json:"addresses"`
		NodeInfo struct {
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
		// Allocatable is what the node has for pods, by resource: "cpu" in
		// cores or millicores ("8", "7500m").
		Allocatable map[string]string `json:"allocatable,omitempty"`
	} `json:"status"`
}

// Name is the node's name.
func (n Node) Name() string { return n.Metadata.Name }

// Ready reports whether the node's kubelet says it is ready.
func (n Node) Ready() bool { return condition(n.Status.Conditions, "Ready") }

// NoCPU reports whether the node says it has no CPU for pods at all, as
// one whose kubelet could not count its CPUs does: the scheduler then puts
// no pod that asks for any on it. A node that has not said is not one.
func (n Node) NoCPU() bool {
	cpu, ok := n.Status.Allocatable["cpu"]
	if !ok {
		return false
	}
	return strings.Trim(cpu, "0m.") == ""
}

// Unschedulable reports whether the node is cordoned.
func (n Node) Unschedulable() bool { return n.Spec.Unschedulable }

// InternalIP is the address the cluster reaches the node at.
func (n Node) InternalIP() string {
	for _, a := range n.Status.Addresses {
		if a.Type == "InternalIP" {
			return a.Address
		}
	}
	return ""
}

// Nodes lists the cluster's nodes.
func (c *Client) Nodes(ctx context.Context) ([]Node, error) {
	var list struct {
		Items []Node `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/nodes", &list); err != nil {
		return nil, err
	}
	return list.Items, nil
}

// SetNodeSchedulable cordons (schedulable=false) or uncordons (schedulable=true) a node.
func (c *Client) SetNodeSchedulable(ctx context.Context, name string, schedulable bool) error {
	body, _ := json.Marshal(map[string]any{"spec": map[string]bool{"unschedulable": !schedulable}})
	return c.doBody(ctx, http.MethodPatch, "/api/v1/nodes/"+url.PathEscape(name), mergePatch, body, nil)
}

// DrainNode cordons name and deletes non-DaemonSet pods running on it,
// returning the number of pods deleted.
func (c *Client) DrainNode(ctx context.Context, name string) (int, error) {
	if err := c.SetNodeSchedulable(ctx, name, false); err != nil {
		return 0, err
	}
	pods, err := c.Pods(ctx)
	if err != nil {
		return 0, err
	}
	evicted := 0
	for _, p := range pods {
		if p.Spec.Node != name {
			continue
		}
		// Skip DaemonSet-managed and mirror pods, as kubectl drain --ignore-daemonsets does.
		if owner, ok := p.Workload(); ok && owner.Kind == KindDaemonSet {
			continue
		}
		if p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
			continue
		}
		if err := c.DeletePod(ctx, p.Namespace(), p.Name()); err != nil {
			return evicted, err
		}
		evicted++
	}
	return evicted, nil
}

// DeleteNode deletes a node's object, as kubectl delete node does: its
// pods are left to their controllers to make again elsewhere.
func (c *Client) DeleteNode(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/nodes/"+url.PathEscape(name), nil)
}

// ForgetNodePassword makes a k3s server forget the password a node of name
// joined with, which it keeps in kube-system as <name>.node-password.k3s
// and holds every later join of that name to: the node's next join sets
// it anew. It is for a node whose own copy is gone, which the server
// otherwise turns away for good. A server that keeps none is no error.
func (c *Client) ForgetNodePassword(ctx context.Context, name string) error {
	err := c.do(ctx, http.MethodDelete, "/api/v1/namespaces/kube-system/secrets/"+url.PathEscape(name+".node-password.k3s"), nil)
	if api := (*APIError)(nil); errors.As(err, &api) && api.Code == http.StatusNotFound {
		return nil
	}
	return err
}
