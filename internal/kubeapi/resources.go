package kubeapi

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
)

// ---- Ingresses ----------------------------------------------------------

// Ingress is a networking.k8s.io/v1 Ingress resource.
type Ingress struct {
	Metadata Meta        `json:"metadata"`
	Spec     IngressSpec `json:"spec"`
	Status   struct {
		LoadBalancer struct {
			Ingress []struct {
				IP       string `json:"ip,omitempty"`
				Hostname string `json:"hostname,omitempty"`
			} `json:"ingress,omitempty"`
		} `json:"loadBalancer,omitempty"`
	} `json:"status"`
}

type IngressSpec struct {
	IngressClassName *string       `json:"ingressClassName,omitempty"`
	Rules            []IngressRule `json:"rules,omitempty"`
	TLS              []struct {
		Hosts      []string `json:"hosts,omitempty"`
		SecretName string   `json:"secretName,omitempty"`
	} `json:"tls,omitempty"`
}

type IngressRule struct {
	Host string `json:"host,omitempty"`
	HTTP *struct {
		Paths []IngressPath `json:"paths,omitempty"`
	} `json:"http,omitempty"`
}

type IngressPath struct {
	Path     string `json:"path,omitempty"`
	PathType string `json:"pathType,omitempty"`
	Backend  struct {
		Service *struct {
			Name string `json:"name,omitempty"`
			Port struct {
				Name   string `json:"name,omitempty"`
				Number int    `json:"number,omitempty"`
			} `json:"port,omitempty"`
		} `json:"service,omitempty"`
	} `json:"backend,omitempty"`
}

func (i Ingress) Name() string         { return i.Metadata.Name }
func (i Ingress) Namespace() string    { return i.Metadata.Namespace }
func (i Ingress) Key() string          { return i.Metadata.Namespace + "/" + i.Metadata.Name }
func (i Ingress) Equal(o Ingress) bool { return reflect.DeepEqual(i, o) }
func (i Ingress) ClassName() string {
	if i.Spec.IngressClassName != nil {
		return *i.Spec.IngressClassName
	}
	return ""
}

// Hosts returns unique hosts configured across all rules.
func (i Ingress) Hosts() []string {
	var out []string
	for _, r := range i.Spec.Rules {
		if r.Host != "" && !slices.Contains(out, r.Host) {
			out = append(out, r.Host)
		}
	}
	return out
}

// Backends returns compact "path -> service:port" summaries.
func (i Ingress) Backends() []string {
	var out []string
	for _, r := range i.Spec.Rules {
		if r.HTTP == nil {
			continue
		}
		for _, p := range r.HTTP.Paths {
			if p.Backend.Service == nil {
				continue
			}
			svc := p.Backend.Service.Name
			port := p.Backend.Service.Port.Name
			if port == "" && p.Backend.Service.Port.Number > 0 {
				port = fmt.Sprintf("%d", p.Backend.Service.Port.Number)
			}
			target := svc
			if port != "" {
				target += ":" + port
			}
			if p.Path != "" && p.Path != "/" {
				out = append(out, p.Path+" → "+target)
			} else {
				out = append(out, target)
			}
		}
	}
	return out
}

// Addresses returns assigned LoadBalancer IPs/hostnames.
func (i Ingress) Addresses() []string {
	var out []string
	for _, a := range i.Status.LoadBalancer.Ingress {
		if a.IP != "" {
			out = append(out, a.IP)
		} else if a.Hostname != "" {
			out = append(out, a.Hostname)
		}
	}
	return out
}

// Ingresses lists all networking.k8s.io/v1 Ingresses across all namespaces.
func (c *Client) Ingresses(ctx context.Context) ([]Ingress, error) {
	return list[Ingress](ctx, c, "/apis/networking.k8s.io/v1/ingresses")
}

// DeleteIngress deletes an Ingress.
func (c *Client) DeleteIngress(ctx context.Context, namespace, name string) error {
	path := "/apis/networking.k8s.io/v1/namespaces/" + url.PathEscape(namespace) + "/ingresses/" + url.PathEscape(name)
	return c.do(ctx, http.MethodDelete, path, nil)
}

// ---- ConfigMaps ---------------------------------------------------------

// ConfigMap is a v1 ConfigMap resource.
type ConfigMap struct {
	Metadata   Meta              `json:"metadata"`
	Data       map[string]string `json:"data,omitempty"`
	BinaryData map[string]string `json:"binaryData,omitempty"`
}

func (m ConfigMap) Name() string           { return m.Metadata.Name }
func (m ConfigMap) Namespace() string      { return m.Metadata.Namespace }
func (m ConfigMap) Key() string            { return m.Metadata.Namespace + "/" + m.Metadata.Name }
func (m ConfigMap) Equal(o ConfigMap) bool { return reflect.DeepEqual(m, o) }
func (m ConfigMap) KeyCount() int          { return len(m.Data) + len(m.BinaryData) }

// ConfigMaps lists all ConfigMaps across all namespaces.
func (c *Client) ConfigMaps(ctx context.Context) ([]ConfigMap, error) {
	return list[ConfigMap](ctx, c, "/api/v1/configmaps")
}

// DeleteConfigMap deletes a ConfigMap.
func (c *Client) DeleteConfigMap(ctx context.Context, namespace, name string) error {
	path := "/api/v1/namespaces/" + url.PathEscape(namespace) + "/configmaps/" + url.PathEscape(name)
	return c.do(ctx, http.MethodDelete, path, nil)
}

// ---- Secrets ------------------------------------------------------------

// Secret is a v1 Secret resource (Data values are base64-encoded).
type Secret struct {
	Metadata Meta              `json:"metadata"`
	Type     string            `json:"type,omitempty"`
	Data     map[string]string `json:"data,omitempty"`
}

func (s Secret) Name() string        { return s.Metadata.Name }
func (s Secret) Namespace() string   { return s.Metadata.Namespace }
func (s Secret) Key() string         { return s.Metadata.Namespace + "/" + s.Metadata.Name }
func (s Secret) Equal(o Secret) bool { return reflect.DeepEqual(s, o) }
func (s Secret) KeyCount() int       { return len(s.Data) }

// Decoded returns the base64-decoded value for key, falling back to the raw
// string if decoding fails.
func (s Secret) Decoded(key string) string {
	raw, ok := s.Data[key]
	if !ok {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return raw
	}
	return string(b)
}

// Secrets lists all Secrets across all namespaces.
func (c *Client) Secrets(ctx context.Context) ([]Secret, error) {
	return list[Secret](ctx, c, "/api/v1/secrets")
}

// DeleteSecret deletes a Secret.
func (c *Client) DeleteSecret(ctx context.Context, namespace, name string) error {
	path := "/api/v1/namespaces/" + url.PathEscape(namespace) + "/secrets/" + url.PathEscape(name)
	return c.do(ctx, http.MethodDelete, path, nil)
}

// ---- PersistentVolumeClaims ---------------------------------------------

// PersistentVolumeClaim is a v1 PersistentVolumeClaim resource.
type PersistentVolumeClaim struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		AccessModes      []string `json:"accessModes,omitempty"`
		VolumeName       string   `json:"volumeName,omitempty"`
		StorageClassName *string  `json:"storageClassName,omitempty"`
		Resources        struct {
			Requests map[string]string `json:"requests,omitempty"`
		} `json:"resources,omitempty"`
	} `json:"spec"`
	Status struct {
		Phase       string            `json:"phase,omitempty"`
		AccessModes []string          `json:"accessModes,omitempty"`
		Capacity    map[string]string `json:"capacity,omitempty"`
	} `json:"status"`
}

func (p PersistentVolumeClaim) Name() string      { return p.Metadata.Name }
func (p PersistentVolumeClaim) Namespace() string { return p.Metadata.Namespace }
func (p PersistentVolumeClaim) Key() string       { return p.Metadata.Namespace + "/" + p.Metadata.Name }
func (p PersistentVolumeClaim) Equal(o PersistentVolumeClaim) bool {
	return reflect.DeepEqual(p, o)
}

func (p PersistentVolumeClaim) StorageClass() string {
	if p.Spec.StorageClassName != nil {
		return *p.Spec.StorageClassName
	}
	return ""
}

func (p PersistentVolumeClaim) Capacity() string {
	if s := p.Status.Capacity["storage"]; s != "" {
		return s
	}
	return p.Spec.Resources.Requests["storage"]
}

func (p PersistentVolumeClaim) AccessModesText() string {
	modes := p.Status.AccessModes
	if len(modes) == 0 {
		modes = p.Spec.AccessModes
	}
	short := make([]string, 0, len(modes))
	for _, m := range modes {
		switch m {
		case "ReadWriteOnce":
			short = append(short, "RWO")
		case "ReadOnlyMany":
			short = append(short, "ROX")
		case "ReadWriteMany":
			short = append(short, "RWX")
		case "ReadWriteOncePod":
			short = append(short, "RWOP")
		default:
			short = append(short, m)
		}
	}
	return strings.Join(short, ", ")
}

// PVCs lists all PersistentVolumeClaims across all namespaces.
func (c *Client) PVCs(ctx context.Context) ([]PersistentVolumeClaim, error) {
	return list[PersistentVolumeClaim](ctx, c, "/api/v1/persistentvolumeclaims")
}

// DeletePVC deletes a PersistentVolumeClaim.
func (c *Client) DeletePVC(ctx context.Context, namespace, name string) error {
	path := "/api/v1/namespaces/" + url.PathEscape(namespace) + "/persistentvolumeclaims/" + url.PathEscape(name)
	return c.do(ctx, http.MethodDelete, path, nil)
}
