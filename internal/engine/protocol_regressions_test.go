package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

type pullAuthCapturingRunner struct {
	*fakeRunner
	mu            sync.Mutex
	pullAuthCalls []struct{ ref, platform, auth string }
	loadArchCalls []string
	tagArchCalls  []struct{ arch, src, target string }
}

func (r *pullAuthCapturingRunner) PullWithAuth(ctx context.Context, ref, platform, authPayload string, line func(string)) error {
	r.mu.Lock()
	r.pullAuthCalls = append(r.pullAuthCalls, struct{ ref, platform, auth string }{ref, platform, authPayload})
	r.mu.Unlock()
	return r.fakeRunner.Pull(ctx, ref, platform, line)
}

func (r *pullAuthCapturingRunner) LoadImagesArch(ctx context.Context, arch string, archive io.Reader, line func(string)) error {
	r.mu.Lock()
	r.loadArchCalls = append(r.loadArchCalls, arch)
	r.mu.Unlock()
	return r.fakeRunner.LoadImages(ctx, archive, line)
}

func (r *pullAuthCapturingRunner) TagImageArch(ctx context.Context, arch, source, target string) error {
	r.mu.Lock()
	r.tagArchCalls = append(r.tagArchCalls, struct{ arch, src, target string }{arch, source, target})
	r.mu.Unlock()
	return r.fakeRunner.TagImage(ctx, source, target)
}

func TestProtocolBurstAttachAndFollowLogsNoDrop(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})

	st, body := te.do(t, http.MethodPost, "/containers/create?name=burst-ctr", map[string]any{"Image": "alpine:3.20"})
	if st != http.StatusCreated {
		t.Fatalf("create = %d %s", st, body)
	}
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	if st, body := te.do(t, http.MethodPost, "/containers/"+cr.ID+"/start", nil); st != http.StatusNoContent {
		t.Fatalf("start = %d %s", st, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, te.srv.URL+"/v1.52/containers/"+cr.ID+"/logs?stdout=1&follow=1", nil)
	res, err := te.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("logs follow: %v", err)
	}
	defer res.Body.Close()

	// Emit a single burst of 600 lines (> old 256 buffer) and then stop container.
	const totalLines = 600
	var sb strings.Builder
	for i := range totalLines {
		fmt.Fprintf(&sb, "line-%04d\n", i)
	}
	te.onRunnerOutput(cr.ID, sandbox.Output{Stream: sandbox.Stdout, Data: []byte(sb.String())})
	if st, b := te.do(t, http.MethodPost, "/containers/"+cr.ID+"/stop?t=0", nil); st != http.StatusNoContent {
		t.Fatalf("stop = %d %s", st, b)
	}

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read follow body: %v", err)
	}
	gotOut, _ := streamDecodeMuxFrames(t, raw)
	lines := strings.Split(strings.TrimSuffix(gotOut, "\n"), "\n")
	if len(lines) != totalLines {
		t.Fatalf("follow burst received %d lines, want %d", len(lines), totalLines)
	}
	if lines[0] != "line-0000" || lines[totalLines-1] != fmt.Sprintf("line-%04d", totalLines-1) {
		t.Fatalf("unexpected first/last lines: %q .. %q", lines[0], lines[totalLines-1])
	}
}

func TestProtocolNetworksAndVolumesRegexFilterAndSlashes(t *testing.T) {
	te := newTestEngine(t)

	for _, name := range []string{"myproj_default", "myproj_default_extra", "org/net"} {
		if st, b := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": name}); st != http.StatusCreated {
			t.Fatalf("network create %s = %d %s", name, st, b)
		}
	}
	for _, name := range []string{"myproj_data", "myproj_data_extra"} {
		if st, b := te.do(t, http.MethodPost, "/volumes/create", map[string]any{"Name": name}); st != http.StatusCreated {
			t.Fatalf("volume create %s = %d %s", name, st, b)
		}
	}

	// Anchored regex name filter for networks (Compose v5 pattern).
	netFilter := url.QueryEscape(`{"name":{"^myproj_default$":true}}`)
	st, body := te.do(t, http.MethodGet, "/networks?filters="+netFilter, nil)
	if st != http.StatusOK {
		t.Fatalf("networks regex filter = %d %s", st, body)
	}
	var nets []struct {
		Name string `json:"Name"`
	}
	_ = json.Unmarshal(body, &nets)
	if len(nets) != 1 || nets[0].Name != "myproj_default" {
		t.Fatalf("networks regex filter = %+v, want [myproj_default]", nets)
	}

	// Scope filter on networks: swarm returns empty, local returns networks.
	swarmFilter := url.QueryEscape(`{"scope":{"swarm":true}}`)
	st, body = te.do(t, http.MethodGet, "/networks?filters="+swarmFilter, nil)
	if st != http.StatusOK || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("networks scope=swarm = %d %s, want []", st, body)
	}

	// Invalid regex -> 400.
	badFilter := url.QueryEscape(`{"name":{"[invalid":true}}`)
	if st, _ := te.do(t, http.MethodGet, "/networks?filters="+badFilter, nil); st != http.StatusBadRequest {
		t.Fatalf("networks invalid regex = %d, want 400", st)
	}

	// Slash-containing network name inspect & delete.
	if st, b := te.do(t, http.MethodGet, "/networks/org/net", nil); st != http.StatusOK {
		t.Fatalf("inspect slash network = %d %s", st, b)
	}
	if st, b := te.do(t, http.MethodDelete, "/networks/org/net", nil); st != http.StatusNoContent {
		t.Fatalf("delete slash network = %d %s", st, b)
	}

	// Anchored regex name filter for volumes.
	volFilter := url.QueryEscape(`{"name":{"^myproj_data$":true}}`)
	st, body = te.do(t, http.MethodGet, "/volumes?filters="+volFilter, nil)
	if st != http.StatusOK {
		t.Fatalf("volumes regex filter = %d %s", st, body)
	}
	var vols struct {
		Volumes []struct {
			Name string `json:"Name"`
		} `json:"Volumes"`
	}
	_ = json.Unmarshal(body, &vols)
	if len(vols.Volumes) != 1 || vols.Volumes[0].Name != "myproj_data" {
		t.Fatalf("volumes regex filter = %+v, want [myproj_data]", vols.Volumes)
	}
}

func TestProtocolExecSyncNoAttachAndDetachedTTY(t *testing.T) {
	te, ctl := newControlTestEngine(t)
	cid := createAndStartContainer(t, te, "exec-sync-ctr", nil)

	// 1. Exec with Attach* all false and Detach: false must block until exit.
	release := make(chan struct{})
	ctl.execFn = func(ctx context.Context, opts sandbox.ExecOptions) (sandbox.ExecProcess, error) {
		return newFakeExecProc(101, func(p *fakeExecProc) (int, error) {
			<-release
			return 0, nil
		}), nil
	}
	st, body := te.do(t, http.MethodPost, "/v1.52/containers/"+cid+"/exec", map[string]any{
		"Cmd": []string{"echo", "sync"},
	})
	if st != http.StatusCreated {
		t.Fatalf("exec create = %d %s", st, body)
	}
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	doneCh := make(chan int, 1)
	go func() {
		s, _ := te.do(t, http.MethodPost, "/v1.52/exec/"+cr.ID+"/start", map[string]any{"Detach": false})
		doneCh <- s
	}()
	select {
	case s := <-doneCh:
		t.Fatalf("sync exec with Attach*=false returned early with status %d", s)
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	if s := <-doneCh; s != http.StatusOK {
		t.Fatalf("sync exec status = %d, want 200", s)
	}
	st, body = te.do(t, http.MethodGet, "/v1.52/exec/"+cr.ID+"/json", nil)
	if st != http.StatusOK {
		t.Fatalf("exec inspect = %d %s", st, body)
	}
	var ins struct {
		Running  bool `json:"Running"`
		ExitCode *int `json:"ExitCode"`
	}
	_ = json.Unmarshal(body, &ins)
	if ins.Running || ins.ExitCode == nil || *ins.ExitCode != 0 {
		t.Fatalf("post-sync exec inspect = %+v, want Running=false ExitCode=0", ins)
	}

	// 2. Detached exec with Tty: true preserves TTY option and ProcessConfig.tty.
	var gotOpts sandbox.ExecOptions
	ctl.execFn = func(ctx context.Context, opts sandbox.ExecOptions) (sandbox.ExecProcess, error) {
		gotOpts = opts
		return newFakeExecProc(102, func(p *fakeExecProc) (int, error) {
			return 0, nil
		}), nil
	}
	st, body = te.do(t, http.MethodPost, "/v1.52/containers/"+cid+"/exec", map[string]any{
		"Cmd": []string{"sh"},
		"Tty": true,
	})
	if st != http.StatusCreated {
		t.Fatalf("exec -dt create = %d %s", st, body)
	}
	_ = json.Unmarshal(body, &cr)
	if st, b := te.do(t, http.MethodPost, "/v1.52/exec/"+cr.ID+"/start", map[string]any{"Detach": true, "Tty": true}); st != http.StatusOK {
		t.Fatalf("exec -dt start = %d %s", st, b)
	}
	if !gotOpts.TTY {
		t.Fatal("detached exec -dt did not preserve TTY=true")
	}
	st, body = te.do(t, http.MethodGet, "/v1.52/exec/"+cr.ID+"/json", nil)
	var insDT struct {
		ProcessConfig struct {
			Tty bool `json:"tty"`
		} `json:"ProcessConfig"`
	}
	_ = json.Unmarshal(body, &insDT)
	if !insDT.ProcessConfig.Tty {
		t.Fatalf("exec -dt ProcessConfig.tty = false, want true")
	}
}

func TestProtocolBindCreateMountpointLogConfigAndNetDedup(t *testing.T) {
	te := newTestEngine(t)
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})

	st, body := te.do(t, http.MethodPost, "/networks/create", map[string]any{"Name": "dedup-net"})
	if st != http.StatusCreated {
		t.Fatalf("network create = %d %s", st, body)
	}
	var netRes struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &netRes)

	missingBind := filepath.Join(t.TempDir(), "new-mountpoint")
	st, body = te.do(t, http.MethodPost, "/containers/create?name=bind-create-ctr", map[string]any{
		"Image": "alpine:3.20",
		"HostConfig": map[string]any{
			"NetworkMode": netRes.ID,
			"Mounts": []map[string]any{{
				"Type":        "bind",
				"Source":      missingBind,
				"Target":      "/app/data",
				"BindOptions": map[string]any{"CreateMountpoint": true},
			}},
		},
		"NetworkingConfig": map[string]any{
			"EndpointsConfig": map[string]any{
				"dedup-net": map[string]any{
					"Aliases": []string{"web"},
				},
			},
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("create with CreateMountpoint = %d %s", st, body)
	}
	if info, err := os.Stat(missingBind); err != nil || !info.IsDir() {
		t.Fatalf("expected bind mountpoint directory to be created, err=%v", err)
	}

	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)

	// Inspect includes HostConfig.LogConfig and deduplicated network with merged alias.
	st, body = te.do(t, http.MethodGet, "/containers/"+cr.ID+"/json", nil)
	if st != http.StatusOK {
		t.Fatalf("inspect = %d %s", st, body)
	}
	var ins struct {
		HostConfig struct {
			LogConfig struct {
				Type   string            `json:"Type"`
				Config map[string]string `json:"Config"`
			} `json:"LogConfig"`
		} `json:"HostConfig"`
		NetworkSettings struct {
			Networks map[string]struct {
				Aliases []string `json:"Aliases"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	_ = json.Unmarshal(body, &ins)
	if ins.HostConfig.LogConfig.Type != "json-file" || ins.HostConfig.LogConfig.Config == nil {
		t.Fatalf("HostConfig.LogConfig = %+v, want json-file with non-nil Config", ins.HostConfig.LogConfig)
	}
	ep, ok := ins.NetworkSettings.Networks["dedup-net"]
	if !ok || !slices.Contains(ep.Aliases, "web") {
		t.Fatalf("expected merged network alias web on dedup-net, got %+v", ins.NetworkSettings.Networks)
	}

	// Ancestor filter matches 12-char short image ID without sha256: prefix.
	c, _ := te.lookup(cr.ID)
	shortID := strings.TrimPrefix(c.ImageID, "sha256:")[:12]
	ancFilter := url.QueryEscape(fmt.Sprintf(`{"ancestor":{%q:true}}`, shortID))
	st, body = te.do(t, http.MethodGet, "/containers/json?all=1&filters="+ancFilter, nil)
	if st != http.StatusOK || !strings.Contains(string(body), cr.ID) {
		t.Fatalf("ancestor short ID filter = %d %s, want %s", st, body, cr.ID)
	}
}

func TestProtocolLinuxSignalsAndNonStopReloadPreservesRestart(t *testing.T) {
	// Canonical Linux signal numbers independent of macOS host constants.
	cases := []struct {
		in   string
		want string
	}{
		{"19", "SIGSTOP"},
		{"17", "SIGCHLD"},
		{"18", "SIGCONT"},
		{"10", "SIGUSR1"},
		{"12", "SIGUSR2"},
		{"SIGWINCH", "SIGWINCH"},
		{"SIGABRT", "SIGABRT"},
		{"SIGRTMIN+3", "SIGRTMIN+3"},
	}
	for _, tc := range cases {
		sig, err := parseSignal(tc.in)
		if err != nil {
			t.Fatalf("parseSignal(%q) error: %v", tc.in, err)
		}
		if got := signalName(sig); got != tc.want {
			t.Errorf("signalName(parseSignal(%q)) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Sending SIGHUP (non-stop signal) to a RestartPolicy=always container must
	// NOT mark StoppedByUser=true.
	te, _ := newControlTestEngine(t)
	cid := createAndStartContainer(t, te, "sighup-restart", map[string]any{
		"HostConfig": map[string]any{
			"RestartPolicy": map[string]any{"Name": "always"},
		},
	})
	if st, b := te.do(t, http.MethodPost, "/containers/"+cid+"/kill?signal=SIGHUP", nil); st != http.StatusNoContent {
		t.Fatalf("kill SIGHUP = %d %s", st, b)
	}
	c, _ := te.lookup(cid)
	if c.State.StoppedByUser {
		t.Fatal("SIGHUP unexpectedly set StoppedByUser=true")
	}
}

func TestProtocolRouterHeadersVersionAndMethodNotAllowed(t *testing.T) {
	te := newTestEngine(t)

	// Common Docker headers present on non-ping responses.
	res, err := te.srv.Client().Get(te.srv.URL + "/v1.52/version")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("Api-Version") != APIVersion || res.Header.Get("Ostype") != "linux" || res.Header.Get("Docker-Experimental") != "true" {
		t.Fatalf("missing common headers: %v", res.Header)
	}

	// Version out of range -> 400 (except /_ping).
	if st, _ := te.do(t, http.MethodGet, "/v1.10/version", nil); st != http.StatusBadRequest {
		t.Fatalf("too old version = %d, want 400", st)
	}
	if st, _ := te.do(t, http.MethodGet, "/v1.99/version", nil); st != http.StatusBadRequest {
		t.Fatalf("too new version = %d, want 400", st)
	}
	if st, _ := te.do(t, http.MethodGet, "/v1.99/_ping", nil); st != http.StatusOK {
		t.Fatalf("/_ping with newer version = %d, want 200", st)
	}

	// Wrong HTTP method on valid route -> 405.
	if st, _ := te.do(t, http.MethodDelete, "/v1.52/version", nil); st != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method = %d, want 405", st)
	}

	// stats?stream=1&one-shot=1 -> 400.
	te.fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})
	_, body := te.do(t, http.MethodPost, "/containers/create?name=stats-err", map[string]any{"Image": "alpine:3.20"})
	var cr struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(body, &cr)
	if st, _ := te.do(t, http.MethodGet, "/containers/"+cr.ID+"/stats?stream=1&one-shot=1", nil); st != http.StatusBadRequest {
		t.Fatalf("stats stream+one-shot = %d, want 400", st)
	}

	// logs?since=10m relative duration accepted.
	if st, _ := te.do(t, http.MethodGet, "/containers/"+cr.ID+"/logs?stdout=1&since=10m", nil); st != http.StatusOK {
		t.Fatalf("logs since=10m = %d, want 200", st)
	}
}

func TestProtocolEventsUntilZeroAndLeadingSlashContainerFilter(t *testing.T) {
	te := newTestEngine(t)

	// until=0 means no upper bound (stays live rather than exiting at 1970-01-01).
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f := url.QueryEscape(`{"container":{"/ev-ctr":true}}`)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, te.srv.URL+"/v1.52/events?until=0&filters="+f, nil)
	res, err := te.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	defer res.Body.Close()

	go func() {
		time.Sleep(50 * time.Millisecond)
		te.emit(Event{
			Type:       "container",
			Action:     "start",
			ID:         "111122223333",
			Attributes: map[string]string{"name": "ev-ctr"},
		})
	}()

	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("expected live event with until=0 and /ev-ctr filter, got err=%v", err)
	}
	if !strings.Contains(line, `"ev-ctr"`) {
		t.Fatalf("unexpected event line: %s", line)
	}
}

func TestProtocolPullAuthBuildOptionsAndTarStreamZeroWrite(t *testing.T) {
	fake := newFakeRunner()
	fake.addImage("alpine:3.20", ImageConfig{Cmd: []string{"/bin/sh"}})
	runner := &pullAuthCapturingRunner{fakeRunner: fake}
	e := New(Config{Dir: t.TempDir(), Runner: runner, Version: "0.0.0-test"})
	if err := e.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close(time.Second) })
	srv := httptest.NewServer(e.Handler())
	defer srv.Close()

	// 1. POST /images/create with valid X-Registry-Auth forwards to PullWithAuth.
	authHdr := base64.URLEncoding.EncodeToString([]byte(`{"username":"alice","password":"secret","serveraddress":"ghcr.io"}`))
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1.52/images/create?fromImage=ghcr.io/org/priv&tag=1", nil)
	req.Header.Set("X-Registry-Auth", authHdr)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("pull with auth = %d, want 200", res.StatusCode)
	}
	if len(runner.pullAuthCalls) != 1 || !strings.Contains(runner.pullAuthCalls[0].auth, `"alice"`) {
		t.Fatalf("PullWithAuth calls = %+v, want 1 call with alice", runner.pullAuthCalls)
	}

	// Malformed X-Registry-Auth -> 400.
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1.52/images/create?fromImage=alpine&tag=3.20", nil)
	badReq.Header.Set("X-Registry-Auth", "!!!not-base64!!!")
	badRes, err := srv.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("pull bad auth = %d, want 400", badRes.StatusCode)
	}

	// 2. POST /build?version=2 or session=... -> 501 immediately.
	for _, q := range []string{"version=2", "session=abc123"} {
		r, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1.52/build?"+q, nil)
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotImplemented {
			t.Fatalf("build?%s = %d, want 501", q, resp.StatusCode)
		}
	}

	// 3. parseBuildRequest networkmode & X-Registry-Config parsing.
	regCfg := base64.StdEncoding.EncodeToString([]byte(`{"ghcr.io":{"username":"bob","password":"pw"}}`))
	breq := httptest.NewRequest(http.MethodPost, "/v1.52/build?networkmode=none", nil)
	breq.Header.Set("X-Registry-Config", regCfg)
	opts, err := parseBuildRequest(breq)
	if err != nil {
		t.Fatalf("parseBuildRequest: %v", err)
	}
	if opts.NetworkMode != "none" || !bytes.Contains(opts.RegistryConfig, []byte(`"ghcr.io"`)) {
		t.Fatalf("parsed build opts = %+v", opts)
	}
	args := buildctlArgs("unix:///sock", opts)
	if !slices.Contains(args, "force-network-mode=none") {
		t.Fatalf("buildctlArgs missing force-network-mode=none: %v", args)
	}
	badNetReq := httptest.NewRequest(http.MethodPost, "/v1.52/build?networkmode=customnet", nil)
	if _, err := parseBuildRequest(badNetReq); statusOf(err) != http.StatusNotImplemented {
		t.Fatalf("unsupported networkmode err = %v, want 501", err)
	}

	// 4. tarStreamWriter.Write(nil) followed by data sets Content-Type: application/x-tar cleanly.
	rec := httptest.NewRecorder()
	tw := &tarStreamWriter{w: rec}
	if n, err := tw.Write(nil); err != nil || n != 0 {
		t.Fatalf("zero write = %d %v", n, err)
	}
	if tw.started {
		t.Fatal("zero write must not mark tarStreamWriter started")
	}
	if _, err := tw.Write([]byte("tar-bytes")); err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/x-tar" {
		t.Fatalf("tarStreamWriter Content-Type = %q, want application/x-tar", got)
	}
}
