// Package helmchart fetches a Helm chart and renders it with a release's
// values, as helm does when it installs: what a chart refuses of its
// values is known before anything is asked of a cluster.
package helmchart

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/ironpark/gvx-desktop/internal/thirdparty/helm/pkg/chart/common"
	"github.com/ironpark/gvx-desktop/internal/thirdparty/helm/pkg/chart/common/util"
	chart "github.com/ironpark/gvx-desktop/internal/thirdparty/helm/pkg/chart/v2"
	"github.com/ironpark/gvx-desktop/internal/thirdparty/helm/pkg/chart/v2/loader"
	chartutil "github.com/ironpark/gvx-desktop/internal/thirdparty/helm/pkg/chart/v2/util"
	"github.com/ironpark/gvx-desktop/internal/thirdparty/helm/pkg/engine"
)

// Release is what a chart is rendered as.
type Release struct {
	Name      string
	Namespace string
	Values    string // YAML over the chart's own values
	Upgrade   bool   // an upgrade of a release there is
	// KubeVersion is the cluster's Kubernetes, as "v1.33.1+k3s1": "" for
	// one that is not known, which no chart is held to.
	KubeVersion string
	// APIVersions are what the cluster serves, as "apps/v1" and
	// "apps/v1/Deployment": a chart may make what it renders depend on
	// them.
	APIVersions []string
}

// Info is what a chart says of itself.
type Info struct {
	Name, Version, AppVersion string
	// KubeVersion is the range of Kubernetes versions it takes, "" for any.
	KubeVersion string
}

// Load reads a packaged chart.
func Load(archive []byte) (*chart.Chart, error) {
	c, err := loader.LoadArchive(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("load chart: %w", err)
	}
	return c, nil
}

// Describe is what a packaged chart says of itself.
func Describe(archive []byte) (Info, error) {
	c, err := Load(archive)
	if err != nil {
		return Info{}, err
	}
	return Info{Name: c.Name(), Version: c.Metadata.Version, AppVersion: c.Metadata.AppVersion, KubeVersion: c.Metadata.KubeVersion}, nil
}

// Check renders a packaged chart as a release, and returns what helm
// would fail with when it installs it: values its schema does not take, a
// value a template requires, a Kubernetes it does not run on, or
// manifests that are no YAML. The error's text is helm's own. Nothing of
// a cluster is read: lookup finds nothing, as in helm template.
func Check(archive []byte, rel Release) error {
	c, err := Load(archive)
	if err != nil {
		return err
	}
	if t := c.Metadata.Type; t != "" && t != "application" {
		return fmt.Errorf("%s charts are not installable", t)
	}
	vals, err := loader.LoadValues(strings.NewReader(rel.Values))
	if err != nil {
		return fmt.Errorf("values: %w", err)
	}
	caps := common.DefaultCapabilities.Copy()
	if rel.KubeVersion != "" {
		kv, err := common.ParseKubeVersion(rel.KubeVersion)
		if err != nil {
			return fmt.Errorf("the cluster's version %q: %w", rel.KubeVersion, err)
		}
		caps.KubeVersion = *kv
		if want := c.Metadata.KubeVersion; want != "" && !chartutil.IsCompatibleRange(want, kv.String()) {
			return fmt.Errorf("chart requires kubeVersion: %s which is incompatible with Kubernetes %s", want, kv.String())
		}
	}
	if len(rel.APIVersions) > 0 {
		caps.APIVersions = common.VersionSet(rel.APIVersions)
	}
	if err := chartutil.ProcessDependencies(c, vals); err != nil {
		return err
	}
	ns := rel.Namespace
	if ns == "" {
		ns = "default"
	}
	opts := common.ReleaseOptions{Name: rel.Name, Namespace: ns, Revision: 1, IsInstall: !rel.Upgrade, IsUpgrade: rel.Upgrade}
	render, err := util.ToRenderValuesWithSchemaValidation(c, vals, opts, caps, false)
	if err != nil {
		return err
	}
	files, err := engine.Render(c, render)
	if err != nil {
		return err
	}
	return manifestsParse(files)
}

// manifestsParse reports the first rendered file that is no YAML, as helm
// does before it sends any of them.
func manifestsParse(files map[string]string) error {
	var errs []error
	for name, text := range files {
		base := path.Base(name)
		if base == "NOTES.txt" || strings.HasPrefix(base, "_") || strings.TrimSpace(text) == "" {
			continue
		}
		for _, doc := range strings.Split("\n"+text, "\n---") {
			// What follows the dashes on their line is no part of it.
			if i := strings.IndexByte(doc, '\n'); i >= 0 {
				doc = doc[i:]
			} else {
				doc = ""
			}
			if strings.TrimSpace(doc) == "" {
				continue
			}
			var out any
			if err := yaml.Unmarshal([]byte(doc), &out); err != nil {
				errs = append(errs, fmt.Errorf("YAML parse error on %s: %w", name, err))
				break
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	// One is enough to say, and the same one each time.
	first := errs[0]
	for _, e := range errs[1:] {
		if e.Error() < first.Error() {
			first = e
		}
	}
	return errors.Join(first)
}
