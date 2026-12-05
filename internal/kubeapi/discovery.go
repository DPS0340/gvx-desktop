package kubeapi

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// APIVersions lists what the cluster serves, as Helm's Capabilities name
// it to a chart: each group and version as "apps/v1", and each kind of it
// as "apps/v1/Deployment". A group whose kinds cannot be read, as one of
// an aggregated API that is down, is listed by its version alone.
func (c *Client) APIVersions(ctx context.Context) ([]string, error) {
	var core struct {
		Versions []string `json:"versions"`
	}
	if err := c.do(ctx, http.MethodGet, "/api", &core); err != nil {
		return nil, err
	}
	var groups struct {
		Groups []struct {
			Versions []struct {
				GroupVersion string `json:"groupVersion"`
			} `json:"versions"`
		} `json:"groups"`
	}
	if err := c.do(ctx, http.MethodGet, "/apis", &groups); err != nil {
		return nil, err
	}
	all := append([]string{}, core.Versions...)
	for _, g := range groups.Groups {
		for _, v := range g.Versions {
			all = append(all, v.GroupVersion)
		}
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  = append([]string{}, all...)
		gate = make(chan struct{}, 8)
	)
	for _, gv := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			prefix := "/apis/" + gv
			if !strings.Contains(gv, "/") {
				prefix = "/api/" + gv
			}
			var list struct {
				Resources []struct {
					Name string `json:"name"`
					Kind string `json:"kind"`
				} `json:"resources"`
			}
			if err := c.do(ctx, http.MethodGet, prefix, &list); err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, r := range list.Resources {
				// A subresource, as pods/log, is no kind of its own.
				if r.Kind != "" && !strings.Contains(r.Name, "/") {
					out = append(out, gv+"/"+r.Kind)
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}
