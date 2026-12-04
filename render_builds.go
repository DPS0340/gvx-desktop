package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ironpark/gvx-desktop/internal/buildhist"
)

// The builds the rendered screens show: made up, in the shapes the
// builder's own records have.

const demoDockerfile = `# syntax=docker/dockerfile:1
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -o /out/api ./cmd/api

FROM gcr.io/distroless/base-debian12
COPY --from=build /out/api /api
ENTRYPOINT ["/api"]
`

const demoWorkerfile = `FROM node:24-slim AS deps
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev

FROM node:24-slim
WORKDIR /app
COPY --from=deps /app/node_modules ./node_modules
COPY . .
CMD ["node", "worker.js"]
`

type demoStep struct {
	name      string
	from, to  int // milliseconds into the build; to < 0 is still running
	cached    bool
	log, fail string
	item      string
	itemBytes int64
	line      int
}

func demoRecord(ref, tag, target string, start time.Time, took time.Duration, steps, cached int) buildhist.Record {
	r := buildhist.Record{
		Ref: ref, Frontend: "dockerfile.v0", Generation: 1,
		FrontendAttrs: map[string]string{
			"filename": "Dockerfile", "vcs:source": "https://git.example.com/acme/shop.git", "vcs:revision": "4f2a9c1d7be05a6e3c8f1b2d9a0e7c6b5d4f3a21",
			"build-arg:GO_VERSION": "1.26", "build-arg:VERSION": "2.8.0", "label:org.opencontainers.image.source": "https://git.example.com/acme/shop",
		},
		Exporters:        []buildhist.Exporter{{Type: "docker", Attrs: map[string]string{"name": tag}}},
		ExporterResponse: map[string]string{"refs.platforms": `{"Platforms":[{"ID":"linux/arm64"}]}`, "containerimage.digest": "sha256:9d1c7e0b54a2f6c8e3b1a7d5f2c4e6a8b0d2f4c6e8a0b2d4f6c8e0a2b4d6f8c0"},
		CreatedAt:        start, TotalSteps: steps, CompletedSteps: steps, CachedSteps: cached,
	}
	if target != "" {
		r.FrontendAttrs["target"] = target
	}
	if took > 0 {
		r.CompletedAt = start.Add(took)
	}
	return r
}

func demoProgress(start time.Time, steps []demoStep) (buildhist.Progress, map[string][]int) {
	var p buildhist.Progress
	lines := map[string][]int{}
	for i, s := range steps {
		st := buildhist.Step{
			Digest: fmt.Sprintf("sha256:%02d5c3a9e1f", i+1), Name: s.name, Cached: s.cached,
			Started: start.Add(time.Duration(s.from) * time.Millisecond), Log: []byte(s.log), Error: s.fail,
		}
		if s.to >= 0 {
			st.Completed = start.Add(time.Duration(s.to) * time.Millisecond)
			st.Elapsed = time.Duration(s.to-s.from) * time.Millisecond
		}
		if s.item != "" {
			st.Items = []buildhist.VertexStatus{{ID: s.item, Vertex: st.Digest, Current: s.itemBytes, Total: s.itemBytes, Completed: st.Completed}}
		}
		if s.line > 0 {
			lines[st.Digest] = []int{s.line}
		}
		p.Steps = append(p.Steps, st)
	}
	// What a step does is told from its name, as when its progress is read.
	var f buildhist.Folder
	for _, s := range p.Steps {
		f.Add(buildhist.Status{Vertexes: []buildhist.Vertex{{Digest: s.Digest, Name: s.Name, Started: s.Started}}})
	}
	for _, s := range f.Progress().Steps {
		for j := range p.Steps {
			if p.Steps[j].Digest == s.Digest {
				p.Steps[j].Kind = s.Kind
			}
		}
	}
	return p, lines
}

func demoSpans(start time.Time) []buildhist.Span {
	var out []buildhist.Span
	n := 0
	add := func(parent, name, service string, kind, from, to int, attrs ...string) string {
		n++
		id := fmt.Sprintf("%016x", n)
		s := buildhist.Span{ID: id, Parent: parent, Name: name, Service: service, Kind: kind,
			Start: start.Add(time.Duration(from) * time.Millisecond), End: start.Add(time.Duration(to) * time.Millisecond)}
		for i := 0; i+1 < len(attrs); i += 2 {
			s.Attrs = append(s.Attrs, buildhist.KV{Key: attrs[i], Value: attrs[i+1]})
		}
		out = append(out, s)
		return id
	}
	rpc := func(parent, method string, from, to int) string {
		c := add(parent, "moby.buildkit.v1."+method, "buildx", 3, from, to, "rpc.system", "grpc", "rpc.service", "moby.buildkit.v1."+strings.Split(method, "/")[0], "rpc.method", strings.Split(method, "/")[1])
		return add(c, "moby.buildkit.v1."+method, "buildkitd", 2, from+2, to-2, "rpc.system", "grpc", "rpc.grpc.status_code", "0")
	}
	root := add("", "build", "buildx", 1, 0, 61400, "command", "docker buildx build", "target", "api")
	rpc(root, "Control/ListWorkers", 10, 46)
	caps := add(root, "load buildkit capabilities", "buildx", 1, 50, 190)
	rpc(caps, "Control/Solve", 54, 180)
	rpc(caps, "Control/Session", 54, 186)
	rpc(root, "Control/Session", 200, 61300)
	rpc(root, "Control/Status", 204, 61350)
	solve := rpc(root, "Control/Solve", 210, 61200)
	def := add(solve, "[internal] load build definition from Dockerfile", "buildkitd", 1, 230, 270)
	add(def, "moby.filesync.v1.FileSync/DiffCopy", "buildkitd", 3, 236, 262, "rpc.system", "grpc")
	front := add(solve, "frontend dockerfile.v0", "buildkitd", 1, 280, 61100)
	meta := add(front, "[internal] load metadata for docker.io/library/golang:1.26-bookworm", "buildkitd", 1, 300, 1100)
	add(meta, "HTTP HEAD", "buildkitd", 3, 310, 720, "http.url", "https://registry-1.docker.io/v2/library/golang/manifests/1.26-bookworm", "http.status_code", "200")
	add(meta, "HTTP GET", "buildkitd", 3, 730, 1080, "http.url", "https://registry-1.docker.io/v2/library/golang/manifests/sha256:6c1d…", "http.status_code", "200")
	meta2 := add(front, "[internal] load metadata for gcr.io/distroless/base-debian12", "buildkitd", 1, 300, 1300)
	add(meta2, "HTTP HEAD", "buildkitd", 3, 312, 1260, "http.url", "https://gcr.io/v2/distroless/base-debian12/manifests/latest", "http.status_code", "200")
	ctx := add(front, "[internal] load build context", "buildkitd", 1, 1350, 2800)
	add(ctx, "moby.filesync.v1.FileSync/DiffCopy", "buildkitd", 3, 1360, 2780, "rpc.system", "grpc")
	add(front, "cache request: [build 4/6] RUN go mod download", "buildkitd", 1, 2810, 2830)
	copyAll := add(front, "[build 5/6] COPY . .", "buildkitd", 1, 2840, 3300)
	add(copyAll, "FileOp", "buildkitd", 1, 2850, 3290)
	run := add(front, "[build 6/6] RUN go build -trimpath -o /out/api ./cmd/api", "buildkitd", 1, 3310, 58200, "vertex", "sha256:125c3a9e1f")
	exec := add(run, "ExecOp", "buildkitd", 1, 3320, 58180)
	add(exec, "runc run", "runc", 1, 3400, 58100, "container.id", "k3v9x0q2m1")
	add(front, "[stage-1 2/2] COPY --from=build /out/api /api", "buildkitd", 1, 58210, 58600)
	exp := add(front, "exporting to image", "buildkitd", 1, 58620, 61050)
	add(exp, "exporting layers", "buildkitd", 1, 58630, 60400)
	add(exp, "writing image", "buildkitd", 1, 60410, 61000)
	return out
}

func demoBuilds(now time.Time) ([]buildhist.Record, map[string]buildhist.Detail) {
	details := map[string]buildhist.Detail{}

	apiStart := now.Add(-9 * time.Minute)
	api := demoRecord("k9x2m4q7v1b8n3c5", "shop/api:latest", "api", apiStart, 61400*time.Millisecond, 14, 5)
	api.Warnings = 1
	apiSteps := []demoStep{
		{name: "[internal] load build definition from Dockerfile", from: 230, to: 270, item: "transferring dockerfile:", itemBytes: 412},
		{name: "[internal] load metadata for docker.io/library/golang:1.26-bookworm", from: 300, to: 1100},
		{name: "[internal] load metadata for gcr.io/distroless/base-debian12:latest", from: 300, to: 1300},
		{name: "[internal] load .dockerignore", from: 1310, to: 1340, item: "transferring context:", itemBytes: 2},
		{name: "[internal] load build context", from: 1350, to: 2800, item: "transferring context:", itemBytes: 18_400_000},
		{name: "[build 1/6] FROM docker.io/library/golang:1.26-bookworm@sha256:6c1d0f2e", from: 1350, to: 1360, cached: true, line: 2},
		{name: "[stage-1 1/2] FROM gcr.io/distroless/base-debian12:latest@sha256:b7e2a4c1", from: 1350, to: 1362, cached: true, line: 9},
		{name: "[build 2/6] WORKDIR /src", from: 2805, to: 2806, cached: true, line: 3},
		{name: "[build 3/6] COPY go.mod go.sum ./", from: 2806, to: 2808, cached: true, line: 4},
		{name: "[build 4/6] RUN go mod download", from: 2810, to: 2830, cached: true, line: 5},
		{name: "[build 5/6] COPY . .", from: 2840, to: 3300, line: 6},
		{name: "[build 6/6] RUN go build -trimpath -o /out/api ./cmd/api", from: 3310, to: 58200, line: 7,
			log: "go: downloading modules from the cache\ninternal/config\ninternal/store\ninternal/httpx\ninternal/orders\ninternal/payments\ncmd/api\n"},
		{name: "[stage-1 2/2] COPY --from=build /out/api /api", from: 58210, to: 58600, line: 10},
		{name: "exporting to image", from: 58620, to: 61050, item: "exporting layers", itemBytes: 0},
	}
	p, lines := demoProgress(apiStart, apiSteps)
	p.Warnings = []buildhist.VertexWarning{{Short: "FromAsCasing: 'as' and 'FROM' keywords' casing do not match (line 2)", Detail: []string{"The AS keyword should match the case of the FROM keyword."}, URL: "https://docs.docker.com/go/dockerfile/rule/from-as-casing/"}}
	details[api.Ref] = buildhist.Detail{Ref: api.Ref, Generation: 1, Progress: p, Spans: demoSpans(apiStart),
		Provenance: &buildhist.Provenance{
			Frontend: "docker/dockerfile:1", Dockerfile: "Dockerfile", Source: demoDockerfile, Platform: "linux/arm64", Lines: lines,
			Secrets: []string{"goproxy_token"}, Locals: []string{"context", "dockerfile"},
			Dependencies: []buildhist.Dependency{
				{URI: "pkg:docker/docker/dockerfile@1", Digest: "sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183"},
				{URI: "pkg:docker/golang@1.26-bookworm?platform=linux%2Farm64", Digest: "sha256:6c1d0f2e4a8b6c0d2e4f6a8c0b2d4e6f8a0c2e4b6d8f0a2c4e6b8d0f2a4c6e8b"},
				{URI: "pkg:docker/gcr.io/distroless/base-debian12@latest?platform=linux%2Farm64", Digest: "sha256:b7e2a4c16d8f0a2c4e6b8d0f2a4c6e8b0d2f4a6c8e0b2d4f6a8c0e2b4d6f8a0c"},
			},
		}}

	webStart := now.Add(-38 * time.Second)
	web := demoRecord("a1s2d3f4g5h6j7k8", "shop/web:dev", "", webStart, 0, 0, 0)
	web.TotalSteps, web.CompletedSteps, web.CachedSteps = 11, 7, 3
	wp, _ := demoProgress(webStart, []demoStep{
		{name: "[internal] load build definition from Dockerfile", from: 120, to: 160},
		{name: "[internal] load metadata for docker.io/library/node:24-slim", from: 200, to: 940},
		{name: "[internal] load build context", from: 960, to: 2300, item: "transferring context:", itemBytes: 6_200_000},
		{name: "[deps 1/4] FROM docker.io/library/node:24-slim@sha256:0e4c2a6b", from: 960, to: 970, cached: true},
		{name: "[deps 2/4] WORKDIR /app", from: 2310, to: 2311, cached: true},
		{name: "[deps 3/4] COPY package.json package-lock.json ./", from: 2312, to: 2314, cached: true},
		{name: "[deps 4/4] RUN npm ci", from: 2320, to: 21800, log: "added 412 packages in 19s\n"},
		{name: "[build 2/3] COPY . .", from: 21810, to: 22400},
		{name: "[build 3/3] RUN npm run build", from: 22410, to: -1, log: "> web@2.8.0 build\n> vite build\n\nvite v7.1.0 building for production...\ntransforming...\n"},
	})
	details[web.Ref] = buildhist.Detail{Ref: web.Ref, Generation: 1, Progress: wp}

	workerStart := now.Add(-47 * time.Minute)
	worker := demoRecord("z9y8x7w6v5u4t3s2", "shop/worker:dev", "", workerStart, 14200*time.Millisecond, 9, 2)
	worker.CompletedSteps = 6
	worker.ErrorCode = 2
	worker.Error = `process "/bin/sh -c npm ci --omit=dev" did not complete successfully: exit code: 1`
	delete(worker.ExporterResponse, "containerimage.digest")
	kp, _ := demoProgress(workerStart, []demoStep{
		{name: "[internal] load build definition from Dockerfile", from: 110, to: 150},
		{name: "[internal] load metadata for docker.io/library/node:24-slim", from: 190, to: 880},
		{name: "[internal] load build context", from: 900, to: 1500, item: "transferring context:", itemBytes: 1_240_000},
		{name: "[deps 1/4] FROM docker.io/library/node:24-slim@sha256:0e4c2a6b", from: 900, to: 910, cached: true},
		{name: "[deps 2/4] WORKDIR /app", from: 1510, to: 1511, cached: true},
		{name: "[deps 3/4] COPY package.json package-lock.json ./", from: 1512, to: 1700},
		{name: "[deps 4/4] RUN npm ci --omit=dev", from: 1710, to: 14100, fail: worker.Error,
			log: "npm error code EUSAGE\nnpm error\nnpm error `npm ci` can only install packages when your package.json and package-lock.json are in sync.\nnpm error Missing: bullmq@5.34.2 from lock file\nnpm error Missing: msgpackr@1.11.2 from lock file\nnpm error\nnpm error Clean install a project\nnpm error A complete log of this run can be found in: /root/.npm/_logs/debug-0.log\n"},
	})
	details[worker.Ref] = buildhist.Detail{Ref: worker.Ref, Generation: 1, Progress: kp,
		Failure: &buildhist.Failure{Message: worker.Error, File: "Dockerfile", Source: demoWorkerfile, Lines: []int{4}, Step: kp.Steps[len(kp.Steps)-1].Digest}}

	docs := demoRecord("q1w2e3r4t5y6u7i8", "docs-site:preview", "", now.Add(-3*time.Hour), 8300*time.Millisecond, 12, 0)
	docs.CompletedSteps, docs.ErrorCode, docs.Error = 4, 1, "context canceled"

	recs := []buildhist.Record{web, api, worker, docs}
	// What the same image took before, for its history.
	for i, took := range []int{74, 212, 58, 66, 187} {
		r := demoRecord(fmt.Sprintf("p%015d", i), "shop/api:latest", "api", now.Add(-time.Duration(i+1)*5*time.Hour-10*time.Minute), time.Duration(took)*time.Second, 14, []int{5, 0, 9, 8, 1}[i])
		if i == 3 {
			r.ErrorCode, r.Error, r.CompletedSteps = 2, "exit code: 1", 11
		}
		recs = append(recs, r)
		// Some of them were runs of Compose, which built the web service
		// with it.
		if i == 0 || i == 3 {
			compose := func(r *buildhist.Record, service string) {
				r.FrontendAttrs["label:com.docker.compose.project"] = "shop"
				r.FrontendAttrs["label:com.docker.compose.service"] = service
			}
			w := demoRecord(fmt.Sprintf("w%015d", i), "shop/web:latest", "", r.CreatedAt.Add(3*time.Millisecond), time.Duration(took-21)*time.Second, 11, 4)
			compose(&recs[len(recs)-1], "api")
			compose(&w, "web")
			recs = append(recs, w)
		}
	}
	recs = append(recs,
		demoRecord("m5n6b7v8c9x0z1l2", "shop/gateway:2.8.0", "", now.Add(-26*time.Hour), 23600*time.Millisecond, 18, 15),
		demoRecord("h3j4k5l6g7f8d9s0", "tools/migrate:latest", "migrate", now.Add(-50*time.Hour), 96*time.Second, 9, 2),
	)
	return recs, details
}
