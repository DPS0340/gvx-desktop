package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var errNoKubeBackend = errors.New("mcpserver: Kubernetes backend is not available")

// KubePodInfo summarizes a Kubernetes Pod for MCP tool responses.
type KubePodInfo struct {
	Name       string   `json:"name"`
	Namespace  string   `json:"namespace"`
	Status     string   `json:"status"`
	Ready      string   `json:"ready"`
	Restarts   int      `json:"restarts"`
	Node       string   `json:"node,omitempty"`
	PodIP      string   `json:"pod_ip,omitempty"`
	Containers []string `json:"containers,omitempty"`
}

// KubeEventInfo summarizes a Kubernetes Event for MCP tool responses.
type KubeEventInfo struct {
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Namespace string `json:"namespace"`
	Object    string `json:"object"`
	Count     int    `json:"count,omitempty"`
	Time      string `json:"time,omitempty"`
}

// KubeWorkloadInfo summarizes a Kubernetes Workload for MCP tool responses.
type KubeWorkloadInfo struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Ready     string   `json:"ready"`
	Images    []string `json:"images,omitempty"`
}

// KubeApplyItem identifies one resource applied via k8s_apply_yaml.
type KubeApplyItem struct {
	APIVersion string `json:"api_version"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

// KubeChartInfo summarizes a Helm chart found on Artifact Hub.
type KubeChartInfo struct {
	Name        string `json:"name"`
	Repository  string `json:"repository"`
	RepoURL     string `json:"repo_url,omitempty"`
	Chart       string `json:"chart"`
	Version     string `json:"version"`
	AppVersion  string `json:"app_version,omitempty"`
	Description string `json:"description,omitempty"`
	Verified    bool   `json:"verified,omitempty"`
	Stars       int    `json:"stars,omitempty"`
	URL         string `json:"url,omitempty"`
}

// KubeHelmReleaseInfo summarizes an installed Helm release in the cluster.
type KubeHelmReleaseInfo struct {
	Name           string `json:"name"`
	Namespace      string `json:"namespace"`
	Chart          string `json:"chart,omitempty"`
	Repo           string `json:"repo,omitempty"`
	Version        string `json:"version,omitempty"`
	Status         string `json:"status,omitempty"`
	Revision       int    `json:"revision,omitempty"`
	ManagedByK3s   bool   `json:"managed_by_k3s"`
	ChartNamespace string `json:"chart_namespace,omitempty"`
}

// KubeHelmInstallRequest configures a Helm chart install or upgrade via k3s.
type KubeHelmInstallRequest struct {
	ReleaseName string
	Namespace   string
	Repo        string
	Chart       string
	Version     string
	ValuesYAML  string
}

// KubeBackend is an optional extension interface that Backend implementations
// may satisfy to expose Kubernetes cluster inspection and control via MCP.
type KubeBackend interface {
	ListKubePods(ctx context.Context, namespace string, includeSystem bool) ([]KubePodInfo, error)
	KubePodLogs(ctx context.Context, namespace, pod, container string, tail int, previous bool) (string, error)
	ListKubeEvents(ctx context.Context, namespace string, warningsOnly bool) ([]KubeEventInfo, error)
	ListKubeWorkloads(ctx context.Context, namespace string, includeSystem bool) ([]KubeWorkloadInfo, error)
	ScaleKubeWorkload(ctx context.Context, kind, namespace, name string, replicas int) error
	RestartKubeWorkload(ctx context.Context, kind, namespace, name string) error
	ApplyKubeYAML(ctx context.Context, rawYAML string) ([]KubeApplyItem, error)
	SearchHelmCharts(ctx context.Context, query string, verifiedOnly bool, limit int) ([]KubeChartInfo, error)
	ListHelmReleases(ctx context.Context, namespace string, includeSystem bool) ([]KubeHelmReleaseInfo, error)
	InstallHelmChart(ctx context.Context, req KubeHelmInstallRequest) error
	UninstallHelmChart(ctx context.Context, chartNamespace, releaseName string) error
}

var kubeToolCatalog = []ToolSummary{
	{
		Name:        "k8s_list_pods",
		Description: "List pods in the active GVX Kubernetes (k3s) cluster with status, readiness, restarts, node, and IP.",
		ReadOnly:    true,
	},
	{
		Name:        "k8s_pod_logs",
		Description: "Fetch logs from a Kubernetes pod container (supports previous=true for crashed containers).",
		ReadOnly:    true,
	},
	{
		Name:        "k8s_list_events",
		Description: "List recent Kubernetes events (scheduling, image pulls, probe failures, OOMKills), newest first.",
		ReadOnly:    true,
	},
	{
		Name:        "k8s_list_workloads",
		Description: "List Kubernetes Deployments, StatefulSets, DaemonSets, Jobs, and CronJobs.",
		ReadOnly:    true,
	},
	{
		Name:        "k8s_scale_workload",
		Description: "Scale a Kubernetes Deployment or StatefulSet to the desired replica count.",
	},
	{
		Name:        "k8s_rollout_restart",
		Description: "Perform a rollout restart of a Kubernetes Deployment, StatefulSet, or DaemonSet.",
	},
	{
		Name:        "k8s_apply_yaml",
		Description: "Apply one or more Kubernetes YAML manifests using Server-Side Apply.",
		Destructive: true,
	},
	{
		Name:        "k8s_search_charts",
		Description: "Search Artifact Hub for Helm charts (returns repo URL, chart name/OCI ref, latest version, and verification status).",
		ReadOnly:    true,
	},
	{
		Name:        "k8s_list_helm_releases",
		Description: "List installed Helm releases (k3s HelmChart CRDs and Helm v3 releases) in the active cluster.",
		ReadOnly:    true,
	},
	{
		Name:        "k8s_install_chart",
		Description: "Install or upgrade a Helm chart in the active k3s cluster via k3s's built-in helm-controller.",
	},
	{
		Name:        "k8s_uninstall_chart",
		Description: "Uninstall a k3s-managed HelmChart release from the active cluster.",
		Destructive: true,
	},
}

func (s *Server) kubeBackend() (KubeBackend, error) {
	b, err := s.requireBackend()
	if err != nil {
		return nil, err
	}
	kb, ok := b.(KubeBackend)
	if !ok {
		return nil, errNoKubeBackend
	}
	return kb, nil
}

func (s *Server) registerKubeTools(srv *mcp.Server) {
	type listPodsIn struct {
		Namespace     string `json:"namespace,omitempty" jsonschema:"Optional namespace filter (empty = all namespaces)."`
		IncludeSystem bool   `json:"include_system,omitempty" jsonschema:"Include kube-* system namespaces (default: false)."`
	}
	type listPodsOut struct {
		Pods  []KubePodInfo `json:"pods"`
		Count int           `json:"count"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_list_pods",
		Description: "List pods in the active GVX Kubernetes (k3s) cluster with status, readiness, restarts, node, and IP.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listPodsIn) (*mcp.CallToolResult, listPodsOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_list_pods", err)
			return nil, listPodsOut{}, err
		}
		pods, err := kb.ListKubePods(ctx, in.Namespace, in.IncludeSystem)
		s.recordCall("k8s_list_pods", err)
		if err != nil {
			return nil, listPodsOut{}, err
		}
		if pods == nil {
			pods = []KubePodInfo{}
		}
		return nil, listPodsOut{Pods: pods, Count: len(pods)}, nil
	})

	type podLogsIn struct {
		Namespace string `json:"namespace,omitempty" jsonschema:"Pod namespace (defaults to 'default')."`
		Pod       string `json:"pod" jsonschema:"Pod name."`
		Container string `json:"container,omitempty" jsonschema:"Optional container name (defaults to first container)."`
		Tail      int    `json:"tail,omitempty" jsonschema:"Trailing log lines to fetch (default 100, max 2000)."`
		Previous  bool   `json:"previous,omitempty" jsonschema:"Return logs from the previous terminated container instance."`
	}
	type podLogsOut struct {
		Namespace string `json:"namespace"`
		Pod       string `json:"pod"`
		Container string `json:"container,omitempty"`
		Logs      string `json:"logs"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_pod_logs",
		Description: "Fetch logs from a Kubernetes pod container (supports previous=true for crashed containers).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in podLogsIn) (*mcp.CallToolResult, podLogsOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_pod_logs", err)
			return nil, podLogsOut{}, err
		}
		ns := strings.TrimSpace(in.Namespace)
		if ns == "" {
			ns = "default"
		}
		tail := normalizeTail(in.Tail)
		logs, err := kb.KubePodLogs(ctx, ns, strings.TrimSpace(in.Pod), strings.TrimSpace(in.Container), tail, in.Previous)
		s.recordCall("k8s_pod_logs", err)
		if err != nil {
			return nil, podLogsOut{}, err
		}
		truncLogs, _ := truncateOutput(logs, MaxOutputBytes)
		return nil, podLogsOut{Namespace: ns, Pod: in.Pod, Container: in.Container, Logs: truncLogs}, nil
	})

	type listEventsIn struct {
		Namespace    string `json:"namespace,omitempty" jsonschema:"Optional namespace filter (empty = all namespaces)."`
		WarningsOnly bool   `json:"warnings_only,omitempty" jsonschema:"Return only Warning events."`
	}
	type listEventsOut struct {
		Events []KubeEventInfo `json:"events"`
		Count  int             `json:"count"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_list_events",
		Description: "List recent Kubernetes events (scheduling, image pulls, probe failures, OOMKills), newest first.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listEventsIn) (*mcp.CallToolResult, listEventsOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_list_events", err)
			return nil, listEventsOut{}, err
		}
		evs, err := kb.ListKubeEvents(ctx, strings.TrimSpace(in.Namespace), in.WarningsOnly)
		s.recordCall("k8s_list_events", err)
		if err != nil {
			return nil, listEventsOut{}, err
		}
		if evs == nil {
			evs = []KubeEventInfo{}
		}
		return nil, listEventsOut{Events: evs, Count: len(evs)}, nil
	})

	type listWorkloadsIn struct {
		Namespace     string `json:"namespace,omitempty" jsonschema:"Optional namespace filter."`
		IncludeSystem bool   `json:"include_system,omitempty" jsonschema:"Include kube-* system namespaces."`
	}
	type listWorkloadsOut struct {
		Workloads []KubeWorkloadInfo `json:"workloads"`
		Count     int                `json:"count"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_list_workloads",
		Description: "List Kubernetes Deployments, StatefulSets, DaemonSets, Jobs, and CronJobs.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listWorkloadsIn) (*mcp.CallToolResult, listWorkloadsOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_list_workloads", err)
			return nil, listWorkloadsOut{}, err
		}
		wls, err := kb.ListKubeWorkloads(ctx, strings.TrimSpace(in.Namespace), in.IncludeSystem)
		s.recordCall("k8s_list_workloads", err)
		if err != nil {
			return nil, listWorkloadsOut{}, err
		}
		if wls == nil {
			wls = []KubeWorkloadInfo{}
		}
		return nil, listWorkloadsOut{Workloads: wls, Count: len(wls)}, nil
	})

	type scaleIn struct {
		Kind      string `json:"kind,omitempty" jsonschema:"Workload kind: Deployment (default) or StatefulSet."`
		Namespace string `json:"namespace,omitempty" jsonschema:"Namespace (defaults to 'default')."`
		Name      string `json:"name" jsonschema:"Workload name."`
		Replicas  int    `json:"replicas" jsonschema:"Desired replica count (>= 0)."`
	}
	type msgOut struct {
		Message string `json:"message"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_scale_workload",
		Description: "Scale a Kubernetes Deployment or StatefulSet to the desired replica count.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in scaleIn) (*mcp.CallToolResult, msgOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_scale_workload", err)
			return nil, msgOut{}, err
		}
		kind := strings.TrimSpace(in.Kind)
		if kind == "" {
			kind = "Deployment"
		}
		ns := strings.TrimSpace(in.Namespace)
		if ns == "" {
			ns = "default"
		}
		err = kb.ScaleKubeWorkload(ctx, kind, ns, strings.TrimSpace(in.Name), in.Replicas)
		s.recordCall("k8s_scale_workload", err)
		if err != nil {
			return nil, msgOut{}, err
		}
		return nil, msgOut{Message: fmt.Sprintf("Scaled %s %s/%s to %d replicas", kind, ns, in.Name, in.Replicas)}, nil
	})

	type restartIn struct {
		Kind      string `json:"kind,omitempty" jsonschema:"Workload kind: Deployment (default), StatefulSet, or DaemonSet."`
		Namespace string `json:"namespace,omitempty" jsonschema:"Namespace (defaults to 'default')."`
		Name      string `json:"name" jsonschema:"Workload name."`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_rollout_restart",
		Description: "Perform a rollout restart of a Kubernetes Deployment, StatefulSet, or DaemonSet.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in restartIn) (*mcp.CallToolResult, msgOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_rollout_restart", err)
			return nil, msgOut{}, err
		}
		kind := strings.TrimSpace(in.Kind)
		if kind == "" {
			kind = "Deployment"
		}
		ns := strings.TrimSpace(in.Namespace)
		if ns == "" {
			ns = "default"
		}
		err = kb.RestartKubeWorkload(ctx, kind, ns, strings.TrimSpace(in.Name))
		s.recordCall("k8s_rollout_restart", err)
		if err != nil {
			return nil, msgOut{}, err
		}
		return nil, msgOut{Message: fmt.Sprintf("Restarted %s %s/%s", kind, ns, in.Name)}, nil
	})

	type applyIn struct {
		YAML string `json:"yaml" jsonschema:"One or more Kubernetes YAML documents (separated by ---)."`
	}
	type applyOut struct {
		Applied []KubeApplyItem `json:"applied"`
		Count   int             `json:"count"`
	}
	destructive := true
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_apply_yaml",
		Description: "Apply one or more Kubernetes YAML manifests using Server-Side Apply.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyIn) (*mcp.CallToolResult, applyOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_apply_yaml", err)
			return nil, applyOut{}, err
		}
		items, err := kb.ApplyKubeYAML(ctx, in.YAML)
		s.recordCall("k8s_apply_yaml", err)
		if err != nil {
			return nil, applyOut{}, err
		}
		if items == nil {
			items = []KubeApplyItem{}
		}
		return nil, applyOut{Applied: items, Count: len(items)}, nil
	})

	type searchChartsIn struct {
		Query        string `json:"query,omitempty" jsonschema:"Search query (e.g. 'redis', 'cert-manager', 'postgres'). Leave empty for popular charts."`
		VerifiedOnly bool   `json:"verified_only,omitempty" jsonschema:"Only return charts from verified publishers."`
		Limit        int    `json:"limit,omitempty" jsonschema:"Maximum results to return (default 15, max 50)."`
	}
	type searchChartsOut struct {
		Charts []KubeChartInfo `json:"charts"`
		Count  int             `json:"count"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_search_charts",
		Description: "Search Artifact Hub for Helm charts (returns repo URL, chart name/OCI ref, latest version, and verification status).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in searchChartsIn) (*mcp.CallToolResult, searchChartsOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_search_charts", err)
			return nil, searchChartsOut{}, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 15
		} else if limit > 50 {
			limit = 50
		}
		charts, err := kb.SearchHelmCharts(ctx, strings.TrimSpace(in.Query), in.VerifiedOnly, limit)
		s.recordCall("k8s_search_charts", err)
		if err != nil {
			return nil, searchChartsOut{}, err
		}
		if charts == nil {
			charts = []KubeChartInfo{}
		}
		return nil, searchChartsOut{Charts: charts, Count: len(charts)}, nil
	})

	type listHelmIn struct {
		Namespace     string `json:"namespace,omitempty" jsonschema:"Optional target namespace filter."`
		IncludeSystem bool   `json:"include_system,omitempty" jsonschema:"Include kube-* system namespaces (default: false)."`
	}
	type listHelmOut struct {
		Releases []KubeHelmReleaseInfo `json:"releases"`
		Count    int                   `json:"count"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_list_helm_releases",
		Description: "List installed Helm releases (k3s HelmChart CRDs and Helm v3 releases) in the active cluster.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listHelmIn) (*mcp.CallToolResult, listHelmOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_list_helm_releases", err)
			return nil, listHelmOut{}, err
		}
		rels, err := kb.ListHelmReleases(ctx, strings.TrimSpace(in.Namespace), in.IncludeSystem)
		s.recordCall("k8s_list_helm_releases", err)
		if err != nil {
			return nil, listHelmOut{}, err
		}
		if rels == nil {
			rels = []KubeHelmReleaseInfo{}
		}
		return nil, listHelmOut{Releases: rels, Count: len(rels)}, nil
	})

	type installChartIn struct {
		ReleaseName string `json:"release_name" jsonschema:"Helm release name (Kubernetes DNS label, e.g. 'redis')."`
		Namespace   string `json:"namespace,omitempty" jsonschema:"Target namespace (created automatically; defaults to 'default')."`
		Chart       string `json:"chart" jsonschema:"Chart name (for HTTPS repos) or full oci:// reference."`
		Repo        string `json:"repo,omitempty" jsonschema:"Helm repository HTTPS URL (leave empty for oci:// charts)."`
		Version     string `json:"version,omitempty" jsonschema:"Optional chart version (empty = latest)."`
		ValuesYAML  string `json:"values_yaml,omitempty" jsonschema:"Optional values.yaml overrides."`
	}
	openWorld := true
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_install_chart",
		Description: "Install or upgrade a Helm chart in the active k3s cluster via k3s's built-in helm-controller.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: &openWorld},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in installChartIn) (*mcp.CallToolResult, msgOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_install_chart", err)
			return nil, msgOut{}, err
		}
		ns := strings.TrimSpace(in.Namespace)
		if ns == "" {
			ns = "default"
		}
		err = kb.InstallHelmChart(ctx, KubeHelmInstallRequest{
			ReleaseName: strings.TrimSpace(in.ReleaseName),
			Namespace:   ns,
			Repo:        strings.TrimSpace(in.Repo),
			Chart:       strings.TrimSpace(in.Chart),
			Version:     strings.TrimSpace(in.Version),
			ValuesYAML:  in.ValuesYAML,
		})
		s.recordCall("k8s_install_chart", err)
		if err != nil {
			return nil, msgOut{}, err
		}
		return nil, msgOut{Message: fmt.Sprintf("Applied HelmChart %s for namespace %s", in.ReleaseName, ns)}, nil
	})

	type uninstallChartIn struct {
		ReleaseName    string `json:"release_name" jsonschema:"Name of the k3s HelmChart release to uninstall."`
		ChartNamespace string `json:"chart_namespace,omitempty" jsonschema:"Namespace containing the HelmChart CRD (defaults to 'kube-system')."`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "k8s_uninstall_chart",
		Description: "Uninstall a k3s-managed HelmChart release from the active cluster.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in uninstallChartIn) (*mcp.CallToolResult, msgOut, error) {
		kb, err := s.kubeBackend()
		if err != nil {
			s.recordCall("k8s_uninstall_chart", err)
			return nil, msgOut{}, err
		}
		err = kb.UninstallHelmChart(ctx, strings.TrimSpace(in.ChartNamespace), strings.TrimSpace(in.ReleaseName))
		s.recordCall("k8s_uninstall_chart", err)
		if err != nil {
			return nil, msgOut{}, err
		}
		return nil, msgOut{Message: fmt.Sprintf("Uninstalling HelmChart %s", in.ReleaseName)}, nil
	})
}
