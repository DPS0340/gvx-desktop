package kubeapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCronJobsAndTrigger(t *testing.T) {
	var createdJob map[string]any
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/cronjobs"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "nightly", "namespace": "default", "uid": "cj-1"},
					"spec": map[string]any{
						"schedule": "0 2 * * *",
						"jobTemplate": map[string]any{
							"spec": map[string]any{
								"template": map[string]any{
									"spec": map[string]any{"containers": []map[string]any{{"name": "run", "image": "alpine:3"}}},
								},
							},
						},
					},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/batch/v1/namespaces/default/cronjobs/nightly":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": "nightly", "namespace": "default", "uid": "cj-1"},
				"spec": map[string]any{
					"jobTemplate": map[string]any{
						"spec": map[string]any{
							"template": map[string]any{"spec": map[string]any{"restartPolicy": "Never"}},
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/apis/batch/v1/namespaces/default/jobs":
			_ = json.NewDecoder(r.Body).Decode(&createdJob)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		}
	})

	wls, err := c.Workloads(context.Background())
	if err != nil {
		t.Fatalf("Workloads: %v", err)
	}
	if len(wls) != 1 || wls[0].Kind != KindCronJob || wls[0].Schedule != "0 2 * * *" || !wls[0].Triggerable() {
		t.Fatalf("unexpected cronjob workload: %+v", wls)
	}
	jobName, err := c.TriggerCronJob(context.Background(), "default", "nightly")
	if err != nil {
		t.Fatalf("TriggerCronJob: %v", err)
	}
	if !strings.HasPrefix(jobName, "nightly-manual-") || createdJob["kind"] != KindJob {
		t.Fatalf("unexpected triggered job %q: %+v", jobName, createdJob)
	}
}

func TestResourcesAndNodeControl(t *testing.T) {
	var patchedUnsched bool
	var deletedPods []string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/networking.k8s.io/v1/ingresses":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "web", "namespace": "default"},
					"spec": map[string]any{
						"ingressClassName": "traefik",
						"rules": []map[string]any{{
							"host": "web.localhost",
							"http": map[string]any{
								"paths": []map[string]any{{
									"path": "/",
									"backend": map[string]any{
										"service": map[string]any{"name": "web-svc", "port": map[string]any{"number": 80}},
									},
								}},
							},
						}},
					},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/configmaps":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "app-cfg", "namespace": "default"},
					"data":     map[string]string{"ENV": "dev", "PORT": "8080"},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/secrets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "db-pass", "namespace": "default"},
					"type":     "Opaque",
					"data":     map[string]string{"password": base64.StdEncoding.EncodeToString([]byte("s3cr3t"))},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "pgdata", "namespace": "default"},
					"spec":     map[string]any{"storageClassName": "local-path", "accessModes": []string{"ReadWriteOnce"}},
					"status":   map[string]any{"phase": "Bound", "capacity": map[string]string{"storage": "1Gi"}},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/apis/metrics.k8s.io/v1beta1/nodes":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "k3s"},
					"usage":    map[string]string{"cpu": "250m", "memory": "512Mi"},
				}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/nodes/k3s-agent-1":
			var body map[string]map[string]bool
			_ = json.NewDecoder(r.Body).Decode(&body)
			patchedUnsched = body["spec"]["unschedulable"]
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pods":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"metadata": map[string]any{"name": "app-1", "namespace": "default"},
						"spec":     map[string]any{"nodeName": "k3s-agent-1"},
						"status":   map[string]any{"phase": "Running"},
					},
					{
						"metadata": map[string]any{
							"name":            "ds-1",
							"namespace":       "kube-system",
							"ownerReferences": []map[string]any{{"kind": "DaemonSet", "name": "svclb", "controller": true}},
						},
						"spec":   map[string]any{"nodeName": "k3s-agent-1"},
						"status": map[string]any{"phase": "Running"},
					},
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/"):
			deletedPods = append(deletedPods, r.URL.Path)
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})

	ings, err := c.Ingresses(context.Background())
	if err != nil || len(ings) != 1 || ings[0].ClassName() != "traefik" || len(ings[0].Hosts()) != 1 || ings[0].Backends()[0] != "web-svc:80" {
		t.Fatalf("Ingresses: %+v, err=%v", ings, err)
	}
	cms, err := c.ConfigMaps(context.Background())
	if err != nil || len(cms) != 1 || cms[0].KeyCount() != 2 {
		t.Fatalf("ConfigMaps: %+v, err=%v", cms, err)
	}
	secs, err := c.Secrets(context.Background())
	if err != nil || len(secs) != 1 || secs[0].Decoded("password") != "s3cr3t" {
		t.Fatalf("Secrets: %+v, err=%v", secs, err)
	}
	pvcs, err := c.PVCs(context.Background())
	if err != nil || len(pvcs) != 1 || pvcs[0].Capacity() != "1Gi" || pvcs[0].AccessModesText() != "RWO" {
		t.Fatalf("PVCs: %+v, err=%v", pvcs, err)
	}
	nm, err := c.NodeMetrics(context.Background())
	if err != nil || len(nm) != 1 || nm[0].Used().MilliCPU != 250 {
		t.Fatalf("NodeMetrics: %+v, err=%v", nm, err)
	}
	evicted, err := c.DrainNode(context.Background(), "k3s-agent-1")
	if err != nil || !patchedUnsched || evicted != 1 || len(deletedPods) != 1 {
		t.Fatalf("DrainNode: evicted=%d patched=%v deleted=%v err=%v", evicted, patchedUnsched, deletedPods, err)
	}
}
