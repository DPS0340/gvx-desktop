package kubeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ApplyResult identifies one resource applied via Server-Side Apply.
type ApplyResult struct {
	APIVersion string
	Kind       string
	Namespace  string
	Name       string
}

type resourceSpec struct {
	prefix     string // "/api/v1" or "/apis/apps/v1"
	plural     string // e.g. "deployments"
	namespaced bool
}

// builtinResources maps (apiVersion + "/" + kind) or canonical kind to its
// REST path metadata for fast, discovery-free lookups.
var builtinResources = map[string]resourceSpec{
	"v1/Pod":                       {prefix: "/api/v1", plural: "pods", namespaced: true},
	"v1/Service":                   {prefix: "/api/v1", plural: "services", namespaced: true},
	"v1/ConfigMap":                 {prefix: "/api/v1", plural: "configmaps", namespaced: true},
	"v1/Secret":                    {prefix: "/api/v1", plural: "secrets", namespaced: true},
	"v1/PersistentVolumeClaim":     {prefix: "/api/v1", plural: "persistentvolumeclaims", namespaced: true},
	"v1/PersistentVolume":          {prefix: "/api/v1", plural: "persistentvolumes", namespaced: false},
	"v1/ServiceAccount":            {prefix: "/api/v1", plural: "serviceaccounts", namespaced: true},
	"v1/Namespace":                 {prefix: "/api/v1", plural: "namespaces", namespaced: false},
	"v1/Node":                      {prefix: "/api/v1", plural: "nodes", namespaced: false},
	"v1/Endpoints":                 {prefix: "/api/v1", plural: "endpoints", namespaced: true},
	"v1/Event":                     {prefix: "/api/v1", plural: "events", namespaced: true},
	"apps/v1/Deployment":           {prefix: "/apis/apps/v1", plural: "deployments", namespaced: true},
	"apps/v1/StatefulSet":          {prefix: "/apis/apps/v1", plural: "statefulsets", namespaced: true},
	"apps/v1/DaemonSet":            {prefix: "/apis/apps/v1", plural: "daemonsets", namespaced: true},
	"apps/v1/ReplicaSet":           {prefix: "/apis/apps/v1", plural: "replicasets", namespaced: true},
	"batch/v1/Job":                 {prefix: "/apis/batch/v1", plural: "jobs", namespaced: true},
	"batch/v1/CronJob":             {prefix: "/apis/batch/v1", plural: "cronjobs", namespaced: true},
	"networking.k8s.io/v1/Ingress": {prefix: "/apis/networking.k8s.io/v1", plural: "ingresses", namespaced: true},
	"networking.k8s.io/v1/NetworkPolicy": {
		prefix: "/apis/networking.k8s.io/v1", plural: "networkpolicies", namespaced: true,
	},
	"rbac.authorization.k8s.io/v1/Role":               {prefix: "/apis/rbac.authorization.k8s.io/v1", plural: "roles", namespaced: true},
	"rbac.authorization.k8s.io/v1/RoleBinding":        {prefix: "/apis/rbac.authorization.k8s.io/v1", plural: "rolebindings", namespaced: true},
	"rbac.authorization.k8s.io/v1/ClusterRole":        {prefix: "/apis/rbac.authorization.k8s.io/v1", plural: "clusterroles", namespaced: false},
	"rbac.authorization.k8s.io/v1/ClusterRoleBinding": {prefix: "/apis/rbac.authorization.k8s.io/v1", plural: "clusterrolebindings", namespaced: false},
	"storage.k8s.io/v1/StorageClass":                  {prefix: "/apis/storage.k8s.io/v1", plural: "storageclasses", namespaced: false},
	"autoscaling/v2/HorizontalPodAutoscaler":          {prefix: "/apis/autoscaling/v2", plural: "horizontalpodautoscalers", namespaced: true},
	"policy/v1/PodDisruptionBudget":                   {prefix: "/apis/policy/v1", plural: "poddisruptionbudgets", namespaced: true},
	"helm.cattle.io/v1/HelmChart":                     {prefix: "/apis/helm.cattle.io/v1", plural: "helmcharts", namespaced: true},
}

// defaultVersionByKind maps a bare Kind to its default apiVersion for ObjectYAML.
var defaultVersionByKind = map[string]string{
	"Pod":                   "v1",
	"Service":               "v1",
	"ConfigMap":             "v1",
	"Secret":                "v1",
	"PersistentVolumeClaim": "v1",
	"Namespace":             "v1",
	"Node":                  "v1",
	"Deployment":            "apps/v1",
	"StatefulSet":           "apps/v1",
	"DaemonSet":             "apps/v1",
	"ReplicaSet":            "apps/v1",
	"Job":                   "batch/v1",
	"CronJob":               "batch/v1",
	"Ingress":               "networking.k8s.io/v1",
	"HelmChart":             "helm.cattle.io/v1",
}

func (c *Client) resolveResource(ctx context.Context, apiVersion, kind string) (resourceSpec, error) {
	if apiVersion == "" {
		apiVersion = defaultVersionByKind[kind]
	}
	if spec, ok := builtinResources[apiVersion+"/"+kind]; ok {
		return spec, nil
	}
	if apiVersion == "" || kind == "" {
		return resourceSpec{}, fmt.Errorf("missing apiVersion (%q) or kind (%q)", apiVersion, kind)
	}
	prefix := "/api/" + apiVersion
	if strings.Contains(apiVersion, "/") {
		prefix = "/apis/" + apiVersion
	}
	var list struct {
		Resources []struct {
			Name       string `json:"name"`
			Kind       string `json:"kind"`
			Namespaced bool   `json:"namespaced"`
		} `json:"resources"`
	}
	if err := c.do(ctx, http.MethodGet, prefix, &list); err != nil {
		return resourceSpec{}, fmt.Errorf("discover %s/%s: %w", apiVersion, kind, err)
	}
	for _, r := range list.Resources {
		if r.Kind == kind && !strings.Contains(r.Name, "/") {
			return resourceSpec{prefix: prefix, plural: r.Name, namespaced: r.Namespaced}, nil
		}
	}
	return resourceSpec{}, fmt.Errorf("unknown resource %s %s", apiVersion, kind)
}

func resourcePath(spec resourceSpec, namespace, name string) string {
	if spec.namespaced {
		if namespace == "" {
			namespace = "default"
		}
		return spec.prefix + "/namespaces/" + url.PathEscape(namespace) + "/" + spec.plural + "/" + url.PathEscape(name)
	}
	return spec.prefix + "/" + spec.plural + "/" + url.PathEscape(name)
}

// ObjectYAML fetches a Kubernetes resource as clean YAML (with noisy
// metadata.managedFields removed).
func (c *Client) ObjectYAML(ctx context.Context, kind, namespace, name string) (string, error) {
	spec, err := c.resolveResource(ctx, "", kind)
	if err != nil {
		return "", err
	}
	var obj map[string]any
	if err := c.do(ctx, http.MethodGet, resourcePath(spec, namespace, name), &obj); err != nil {
		return "", err
	}
	if meta, ok := obj["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
	}
	return MarshalYAML(obj), nil
}

// ApplyYAML applies one or more YAML documents (separated by ---) using
// Kubernetes Server-Side Apply (application/apply-patch+yaml).
func (c *Client) ApplyYAML(ctx context.Context, rawYAML string) ([]ApplyResult, error) {
	docs := splitYAMLDocs(rawYAML)
	if len(docs) == 0 {
		return nil, errors.New("no YAML documents found")
	}
	var results []ApplyResult
	for i, doc := range docs {
		apiVersion, kind, namespace, name, err := extractManifestHeader(doc)
		if err != nil {
			return results, fmt.Errorf("document %d: %w", i+1, err)
		}
		if apiVersion == "" || kind == "" {
			return results, fmt.Errorf("document %d: missing apiVersion or kind", i+1)
		}
		if name == "" {
			return results, fmt.Errorf("document %d (%s): missing metadata.name", i+1, kind)
		}
		spec, err := c.resolveResource(ctx, apiVersion, kind)
		if err != nil {
			return results, fmt.Errorf("document %d: %w", i+1, err)
		}
		effNS := namespace
		if spec.namespaced && effNS == "" {
			effNS = "default"
		} else if !spec.namespaced {
			effNS = ""
		}
		path := resourcePath(spec, effNS, name) + "?fieldManager=gvx-desktop&force=true"
		if err := c.doBody(ctx, http.MethodPatch, path, "application/apply-patch+yaml", []byte(doc), nil); err != nil {
			return results, fmt.Errorf("apply %s/%s: %w", kind, name, err)
		}
		results = append(results, ApplyResult{
			APIVersion: apiVersion,
			Kind:       kind,
			Namespace:  effNS,
			Name:       name,
		})
	}
	return results, nil
}

// splitYAMLDocs divides multi-document YAML on lines containing only "---".
func splitYAMLDocs(src string) []string {
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	var docs []string
	var cur []string
	flush := func() {
		body := strings.TrimSpace(strings.Join(cur, "\n"))
		cur = nil
		if body == "" {
			return
		}
		// Skip comment-only blocks.
		for line := range strings.SplitSeq(body, "\n") {
			t := strings.TrimSpace(line)
			if t != "" && !strings.HasPrefix(t, "#") && t != "..." {
				docs = append(docs, body+"\n")
				return
			}
		}
	}
	for line := range strings.SplitSeq(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || strings.HasPrefix(trimmed, "--- ") {
			flush()
			continue
		}
		if trimmed == "..." {
			flush()
			continue
		}
		cur = append(cur, line)
	}
	flush()
	return docs
}

// extractManifestHeader reads top-level apiVersion, kind, metadata.name, and
// metadata.namespace from either JSON or YAML without failing on YAML features
// (like multiline block scalars or flow collections) further down the document.
func extractManifestHeader(doc string) (apiVersion, kind, namespace, name string, err error) {
	trimmed := strings.TrimSpace(doc)
	if strings.HasPrefix(trimmed, "{") {
		var m struct {
			APIVersion string `json:"apiVersion"`
			Kind       string `json:"kind"`
			Metadata   struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
			return "", "", "", "", err
		}
		return m.APIVersion, m.Kind, m.Metadata.Namespace, m.Metadata.Name, nil
	}

	inMeta := false
	metaIndent := -1
	for _, raw := range strings.Split(strings.ReplaceAll(doc, "\r\n", "\n"), "\n") {
		body := strings.TrimLeft(raw, " ")
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		indent := len(raw) - len(body)
		clean := strings.TrimRight(stripComment(body), " \t")
		if clean == "" {
			continue
		}
		if indent == 0 {
			inMeta = false
			metaIndent = -1
			k, v, ok := splitKey(clean)
			if !ok {
				continue
			}
			ks, _ := scalar(k, 0)
			key, _ := ks.(string)
			switch key {
			case "apiVersion":
				if vs, e := scalar(v, 0); e == nil {
					apiVersion, _ = vs.(string)
				}
			case "kind":
				if vs, e := scalar(v, 0); e == nil {
					kind, _ = vs.(string)
				}
			case "metadata":
				if v == "" {
					inMeta = true
				}
			}
			continue
		}
		if inMeta {
			if metaIndent < 0 {
				metaIndent = indent
			}
			if indent != metaIndent {
				continue
			}
			k, v, ok := splitKey(clean)
			if !ok || v == "" {
				continue
			}
			ks, _ := scalar(k, 0)
			key, _ := ks.(string)
			switch key {
			case "name":
				if vs, e := scalar(v, 0); e == nil {
					name, _ = vs.(string)
				}
			case "namespace":
				if vs, e := scalar(v, 0); e == nil {
					namespace, _ = vs.(string)
				}
			}
		}
	}
	return apiVersion, kind, namespace, name, nil
}

// MarshalYAML encodes decoded JSON/Go values (maps, slices, scalars) into
// clean, deterministic YAML with canonical Kubernetes key ordering.
func MarshalYAML(v any) string {
	var b strings.Builder
	writeYAML(&b, v, 0)
	return b.String()
}

var preferredYAMLKeys = []string{
	"apiVersion", "kind", "metadata", "name", "namespace", "uid",
	"creationTimestamp", "labels", "annotations", "ownerReferences",
	"spec", "type", "selector", "replicas", "template",
	"containers", "initContainers", "image", "command", "args", "ports", "env", "volumeMounts",
	"data", "stringData", "status", "phase", "conditions",
}

func sortYAMLKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	rank := func(k string) int {
		if i := slices.Index(preferredYAMLKeys, k); i >= 0 {
			return i
		}
		return len(preferredYAMLKeys)
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, rj := rank(keys[i]), rank(keys[j])
		if ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	return keys
}

func writeYAML(b *strings.Builder, v any, indent int) {
	pad := strings.Repeat(" ", indent)
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			b.WriteString("{}\n")
			return
		}
		for _, k := range sortYAMLKeys(x) {
			val := x[k]
			b.WriteString(pad)
			b.WriteString(formatYAMLKey(k))
			b.WriteByte(':')
			switch child := val.(type) {
			case map[string]any:
				if len(child) == 0 {
					b.WriteString(" {}\n")
				} else {
					b.WriteByte('\n')
					writeYAML(b, child, indent+2)
				}
			case []any:
				if len(child) == 0 {
					b.WriteString(" []\n")
				} else {
					b.WriteByte('\n')
					writeYAML(b, child, indent)
				}
			default:
				writeYAMLScalarField(b, child, indent+2)
			}
		}
	case []any:
		if len(x) == 0 {
			b.WriteString("[]\n")
			return
		}
		for _, item := range x {
			switch child := item.(type) {
			case map[string]any:
				if len(child) == 0 {
					b.WriteString(pad)
					b.WriteString("- {}\n")
					continue
				}
				keys := sortYAMLKeys(child)
				for idx, k := range keys {
					if idx == 0 {
						b.WriteString(pad)
						b.WriteString("- ")
					} else {
						b.WriteString(pad)
						b.WriteString("  ")
					}
					b.WriteString(formatYAMLKey(k))
					b.WriteByte(':')
					val := child[k]
					switch grand := val.(type) {
					case map[string]any:
						if len(grand) == 0 {
							b.WriteString(" {}\n")
						} else {
							b.WriteByte('\n')
							writeYAML(b, grand, indent+4)
						}
					case []any:
						if len(grand) == 0 {
							b.WriteString(" []\n")
						} else {
							b.WriteByte('\n')
							writeYAML(b, grand, indent+2)
						}
					default:
						writeYAMLScalarField(b, grand, indent+4)
					}
				}
			case []any:
				b.WriteString(pad)
				b.WriteString("-\n")
				writeYAML(b, child, indent+2)
			default:
				b.WriteString(pad)
				b.WriteString("-")
				writeYAMLScalarField(b, child, indent+2)
			}
		}
	default:
		b.WriteString(pad)
		b.WriteString(formatYAMLScalar(x))
		b.WriteByte('\n')
	}
}

func writeYAMLScalarField(b *strings.Builder, v any, blockIndent int) {
	if s, ok := v.(string); ok && strings.Contains(s, "\n") {
		if strings.HasSuffix(s, "\n") {
			b.WriteString(" |\n")
			s = strings.TrimSuffix(s, "\n")
		} else {
			b.WriteString(" |-\n")
		}
		pad := strings.Repeat(" ", blockIndent)
		for line := range strings.SplitSeq(s, "\n") {
			if line != "" {
				b.WriteString(pad)
				b.WriteString(line)
			}
			b.WriteByte('\n')
		}
		return
	}
	b.WriteByte(' ')
	b.WriteString(formatYAMLScalar(v))
	b.WriteByte('\n')
}

func formatYAMLKey(k string) string {
	if needsYAMLQuotes(k) {
		return strconv.Quote(k)
	}
	return k
}

func formatYAMLScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case string:
		if needsYAMLQuotes(x) {
			return strconv.Quote(x)
		}
		return x
	default:
		return strconv.Quote(fmt.Sprint(x))
	}
}

func needsYAMLQuotes(s string) bool {
	if s == "" {
		return true
	}
	switch strings.ToLower(s) {
	case "true", "false", "null", "~", "yes", "no", "on", "off":
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	if strings.TrimSpace(s) != s {
		return true
	}
	first := s[0]
	if strings.ContainsRune("-?:,[]{}#&*!|>'\"%@`", rune(first)) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ':' || r == '#' {
			return true
		}
	}
	return false
}
