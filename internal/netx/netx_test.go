package netx

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWaitPeerCloseNoFDLeakToChildProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("kqueue/epoll peer-close detection is darwin/linux only")
	}

	sockDir, err := os.MkdirTemp("/tmp", "netx-pc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "peer.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srvConnCh := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			srvConnCh <- c
		}
	}()

	cliConn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	srvConn := <-srvConnCh
	defer srvConn.Close()

	// Client half-closes write side, then server starts WaitPeerClose.
	CloseWrite(cliConn)

	done := make(chan struct{})
	resCh := make(chan bool, 1)
	go func() {
		resCh <- WaitPeerClose(srvConn, done)
	}()

	// Give WaitPeerClose a moment to register FDs, then spawn a long-lived child
	// process. If dupFD or wakeup FD lacked FD_CLOEXEC, the child would inherit
	// them and prevent EOF / cause Kevent to deadlock.
	time.Sleep(40 * time.Millisecond)
	cmd := exec.Command("sleep", "10")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child sleep: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	// Close done while child is still running: WaitPeerClose must unblock immediately!
	close(done)
	select {
	case got := <-resCh:
		if got {
			t.Fatalf("WaitPeerClose = true on done cancel, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WaitPeerClose deadlocked while child process was alive (FD_CLOEXEC leak!)")
	}

	// Verify the child did NOT inherit dupFD: closing srvConn now must deliver
	// immediate EOF to cliConn while sleep is still running.
	_ = srvConn.Close()
	eofCh := make(chan error, 1)
	go func() {
		var buf [1]byte
		_, err := cliConn.Read(buf[:])
		eofCh <- err
	}()
	select {
	case err := <-eofCh:
		if err != io.EOF {
			t.Fatalf("cliConn.Read after srvConn.Close = %v, want io.EOF", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cliConn did not receive EOF while child sleep was alive (child inherited dupFD!)")
	}
}

func TestHijackTrackerCloseAllWakesWaitPeerClose(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("kqueue/epoll peer-close detection is darwin/linux only")
	}

	sockDir, err := os.MkdirTemp("/tmp", "netx-hj-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "hj.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srvConnCh := make(chan net.Conn, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			srvConnCh <- c
		}
	}()

	cliConn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.Close()
	srvConn := <-srvConnCh

	tracker := NewHijackTracker()
	tc, ok := tracker.Track(srvConn)
	if !ok {
		t.Fatal("Track failed")
	}

	done := make(chan struct{})
	defer close(done)
	waitRes := make(chan bool, 1)
	go func() {
		waitRes <- WaitPeerClose(tc, done)
	}()
	// Let WaitPeerClose dup the socket FD and register with kqueue/epoll.
	time.Sleep(40 * time.Millisecond)

	cliEOF := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(cliConn)
		cliEOF <- err
	}()

	tracker.CloseAll()

	select {
	case got := <-waitRes:
		if !got {
			t.Fatal("WaitPeerClose returned false after tracker.CloseAll(), want true")
		}
	case <-time.After(time.Second):
		t.Fatal("WaitPeerClose blocked after tracker.CloseAll() (dupFD kept socket alive)")
	}
	select {
	case err := <-cliEOF:
		if err != nil {
			t.Fatalf("cliConn ReadAll err = %v, want nil EOF", err)
		}
	case <-time.After(time.Second):
		t.Fatal("client did not receive EOF after tracker.CloseAll() while WaitPeerClose held dupFD")
	}
}

func TestHijackTrackerClosesWrappedLocalHijacks(t *testing.T) {
	tracker := NewHijackTracker()
	hijackedReady := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := tracker.Wrap(w)
		conn, _, err := http.NewResponseController(tw).Hijack()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"))
		close(hijackedReady)
		// Hold connection open until CloseAll() closes conn.
		_, _ = io.Copy(io.Discard, conn)
	}))
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("POST /attach HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade resp = %v err=%v", resp, err)
	}
	<-hijackedReady
	if got := tracker.Active(); got != 1 {
		t.Fatalf("tracker.Active() = %d, want 1", got)
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(br)
		readDone <- err
	}()

	tracker.CloseAll()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("hijacked client connection was not terminated by HijackTracker.CloseAll()")
	}
	if got := tracker.Active(); got != 0 {
		t.Fatalf("tracker.Active() after CloseAll = %d, want 0", got)
	}
}

func TestValidateUnixSocketListenPathMargin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sun_path margin is Unix-only")
	}
	// A path whose directory leaves fewer than atomicStagingMargin (15B) bytes
	// before MaxSunPathLen must be rejected even when sockPath itself fits.
	longDir := "/" + strings.Repeat("a", MaxSunPathLen-atomicStagingMargin+2)
	sockPath := filepath.Join(longDir, "d.sock")
	if len(sockPath) > MaxSunPathLen {
		t.Fatalf("test setup error: len(sockPath)=%d > %d", len(sockPath), MaxSunPathLen)
	}
	if err := ValidateUnixSocketListenPath(sockPath); err == nil {
		t.Fatalf("expected ValidateUnixSocketListenPath to reject %d-byte dir staging overflow", len(longDir))
	}

	// Custom 16-byte staging margin (e.g. vmhelper "/.vh0123456789/s").
	dir16 := "/" + strings.Repeat("b", MaxSunPathLen-16)
	if err := ValidateUnixSocketPathMargin(filepath.Join(dir16, "s.sock"), 16); err == nil {
		t.Fatalf("expected ValidateUnixSocketPathMargin(..., 16) to reject %d-byte dir", len(dir16))
	}

	// Normal short path works, binds atomically with 0600 permissions, and
	// refuses to clobber a live listener.
	shortDir, err := os.MkdirTemp("/tmp", "netx-bind-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
	shortSock := filepath.Join(shortDir, "test.sock")
	ln, err := ListenUnixSocket(shortSock, 0o600)
	if err != nil {
		t.Fatalf("ListenUnixSocket: %v", err)
	}
	defer ln.Close()
	fi, err := os.Lstat(shortSock)
	if err != nil {
		t.Fatal(err)
	}
	if !IsSocketMode(fi.Mode()) || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v, want socket 0600", fi.Mode())
	}
	if ln2, err := ListenUnixSocket(shortSock, 0o600); err == nil {
		_ = ln2.Close()
		t.Fatal("ListenUnixSocket clobbered an existing live socket")
	}
}
