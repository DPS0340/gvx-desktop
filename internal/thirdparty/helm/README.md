# Helm, the part that renders a chart

A copy of the packages of [Helm](https://github.com/helm/helm) v4.3.2 that
load a packaged chart, merge its values and render its templates, under
Helm's license (`LICENSE`, Apache-2.0).

It is a copy and not a dependency because every one of these packages, as
Helm ships them, brings in `k8s.io/client-go` and the API types of all of
Kubernetes. Here they do not:

- `pkg/engine`: `lookup` stays the placeholder it is without a cluster, and
  nothing takes a client.
- `pkg/chart/common`: the API versions a chart may ask for are given by the
  caller, and a Kubernetes version is parsed as a semantic version.
- `pkg/chart/v2/loader`: the documents of a values file are parted here.
- `internal/version`: the default Kubernetes version is a constant.
- What `helm create`, `helm package` and `helm pull --untar` use is left out.

Each changed file says so under its license header. `sync.py` makes the
copy again, of this version or another:

    python3 internal/thirdparty/helm/sync.py v4.3.2
