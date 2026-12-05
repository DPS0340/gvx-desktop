#!/usr/bin/env python3
"""Copies the packages of Helm that load a chart and render it into this
folder, and takes what needs a Kubernetes client out of them.

    python3 internal/thirdparty/helm/sync.py [version]

Run from the repository's root. The version is a tag of helm.sh/helm/v4,
by default the one this copy is of. Every step fails when the source no
longer has what it changes: a new version of Helm is then read again
for what moved.
"""
import json
import os
import re
import shutil
import subprocess
import sys

VERSION = sys.argv[1] if len(sys.argv) > 1 else "v4.3.2"
HERE = os.path.dirname(os.path.abspath(__file__))
OLD = "helm.sh/helm/v4/"
NEW = "github.com/ironpark/gvx-desktop/internal/thirdparty/helm/"

# What rendering a chart takes: its types, loading an archive, merging
# values, a chart's dependencies, and the template engine.
PACKAGES = [
    "internal/chart/v3",
    "internal/copystructure",
    "internal/sympath",
    "internal/version",
    "pkg/chart",
    "pkg/chart/common",
    "pkg/chart/common/util",
    "pkg/chart/loader/archive",
    "pkg/chart/v2",
    "pkg/chart/v2/loader",
    "pkg/chart/v2/util",
    "pkg/engine",
    "pkg/ignore",
]

# Files of those packages that nothing here calls.
DROPPED = [
    "pkg/chart/v2/util/create.go",  # helm create
    "pkg/chart/v2/util/save.go",  # helm package
    "pkg/chart/v2/util/expand.go",  # helm pull --untar
    "pkg/chart/v2/util/chartfile.go",  # reading and writing a Chart.yaml in a folder
    "pkg/engine/lookup_func.go",  # lookup, which reads a cluster
    "internal/version/clientgo.go",  # the version of client-go in the build
]


def source():
    out = subprocess.run(
        ["go", "mod", "download", "-json", "helm.sh/helm/v4@" + VERSION],
        check=True, capture_output=True, text=True, env={**os.environ, "GOWORK": "off", "GOFLAGS": "-mod=mod"},
    ).stdout
    return json.loads(out)["Dir"]


def edit(rel, what, change):
    """Changes a file, and says in it that it is changed."""
    path = os.path.join(HERE, rel)
    with open(path) as f:
        before = f.read()
    after = change(before)
    if after == before:
        sys.exit("%s: nothing to change, read %s again" % (rel, VERSION))
    head = "*/\n"
    if head not in after:
        sys.exit("%s: no license header" % rel)
    note = "\n// This file is changed from Helm's for gvx-desktop: %s\n" % what
    after = after.replace(head, head + note, 1)
    with open(path, "w") as f:
        f.write(after)


def swap(text, old, new, count=1):
    if text.count(old) < 1:
        sys.exit("not found: %r" % old[:60])
    return text.replace(old, new, count)


def engine(s):
    s = swap(s, '\t"k8s.io/client-go/rest"\n', "")
    s, n = re.subn(r"// New creates a new instance of Engine.*?\nfunc New\(config \*rest\.Config\) Engine \{.*?\n\}\n\n", "", s, flags=re.S)
    if n != 1:
        sys.exit("engine.New moved")
    s, n = re.subn(r"// RenderWithClient takes.*?\n\}\n\n// RenderWithClientProvider.*?\n\}\n\n", "", s, flags=re.S)
    if n != 1:
        sys.exit("engine.RenderWithClient moved")
    s = swap(s, "\tclientProvider *ClientProvider\n", "")
    s, n = re.subn(r"\tif !e\.LintMode && e\.clientProvider != nil \{\n.*?\n\t\}\n", "", s, flags=re.S)
    if n != 1:
        sys.exit("the engine's lookup moved")
    return s


def capabilities(s):
    s = swap(s, '\t"k8s.io/client-go/kubernetes/scheme"\n', "")
    s = swap(s, '\tapiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"\n', "")
    s = swap(s, '\tapiextensionsv1beta1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1beta1"\n', "")
    s = swap(s, '\tk8sversion "k8s.io/apimachinery/pkg/util/version"\n', "")
    s, n = re.subn(r"func allKnownVersions\(\) VersionSet \{.*?\n\}\n", 'func allKnownVersions() VersionSet { return VersionSet{"v1"} }\n', s, flags=re.S)
    if n != 1:
        sys.exit("allKnownVersions moved")
    s = swap(s, "\tsv, err := k8sversion.ParseGeneric(version)\n", '\tsv, err := semver.NewVersion(strings.TrimPrefix(version, "v"))\n')
    s = swap(s, 'normalizedVer := "v" + sv.String()', 'normalizedVer := fmt.Sprintf("v%d.%d.%d", sv.Major(), sv.Minor(), sv.Patch())')
    s = swap(s, "strconv.FormatUint(uint64(sv.Major()), 10)", "strconv.FormatUint(sv.Major(), 10)")
    s = swap(s, "strconv.FormatUint(uint64(sv.Minor()), 10)", "strconv.FormatUint(sv.Minor(), 10)")
    return s


def loader(s):
    s = swap(s, '\tutilyaml "k8s.io/apimachinery/pkg/util/yaml"\n', "")
    s = swap(s, '\t"bufio"\n', "")
    a = s.index("\treader := utilyaml.NewYAMLReader(")
    b = s.index("\treturn values, nil\n}\n\n// MergeMaps")
    return s[:a] + '''	// The documents of the text, parted where a line starts with "---".
	for _, raw := range bytes.Split(append([]byte("\\n"), b...), []byte("\\n---")) {
		if i := bytes.IndexByte(raw, '\\n'); i >= 0 {
			raw = raw[i:]
		} else {
			raw = nil
		}
		currentMap := map[string]any{}
		if err := yaml.Unmarshal(raw, &currentMap); err != nil {
			return nil, fmt.Errorf("cannot unmarshal yaml document: %w", err)
		}
		values = MergeMaps(values, currentMap)
	}
''' + s[b:]


CLIENTGO = '''/*
Copyright The Helm Authors.
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// This file is changed from Helm's for gvx-desktop: the build has no
// client-go to tell a Kubernetes version by. The cluster's own version is
// given where a chart is rendered.

package version

// K8sIOClientGoModVersion is the version the default capabilities are of.
func K8sIOClientGoModVersion() (string, error) { return "v0.33.0", nil }
'''


def main():
    src = source()
    for entry in os.listdir(HERE):
        if entry in ("internal", "pkg"):
            shutil.rmtree(os.path.join(HERE, entry))
    for pkg in PACKAGES:
        os.makedirs(os.path.join(HERE, pkg), exist_ok=True)
        for name in sorted(os.listdir(os.path.join(src, pkg))):
            if not name.endswith(".go") or name.endswith("_test.go") or pkg + "/" + name in DROPPED:
                continue
            with open(os.path.join(src, pkg, name)) as f:
                text = f.read()
            with open(os.path.join(HERE, pkg, name), "w") as f:
                f.write(text.replace('"' + OLD, '"' + NEW))
    shutil.copyfile(os.path.join(src, "LICENSE"), os.path.join(HERE, "LICENSE"))
    edit("pkg/engine/engine.go", "lookup stays the placeholder it is without a cluster, and nothing takes a client.", engine)
    edit("pkg/chart/common/capabilities.go", "the API versions a chart may ask for are given by the caller, not read from client-go's scheme, and a version is parsed as a semantic one.", capabilities)
    edit("pkg/chart/v2/loader/load.go", "the documents of a values file are parted here, not by apimachinery.", loader)
    with open(os.path.join(HERE, "internal/version/clientgo.go"), "w") as f:
        f.write(CLIENTGO)
    subprocess.run(["gofmt", "-w", HERE], check=True)
    print("helm", VERSION, "copied to", os.path.relpath(HERE))


main()
