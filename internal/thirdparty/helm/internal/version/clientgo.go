/*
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
