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

	// Second check: peer actually closes while child is alive -> WaitPeerClose returns true promptly.
	done2 := make(chan struct{})
	defer close(done2)
	resCh2 := make(chan bool, 1)
	go func() {
		resCh2 <- WaitPeerClose(srvConn, done2)
	}()
	time.Sleep(40 * time.Millisecond)
	_ = cliConn.Close()
	select {
	case got := <-resCh2:
		if !got {
			t.Fatalf("WaitPeerClose = false after peer close, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WaitPeerClose did not detect peer close promptly")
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
	// A path of length 100 whose directory is 95 bytes exceeds 103B when staging
	// "/.s0123456789/s" (+15 bytes) is appended.
	longDir := "/" + strings.Repeat("a", 94)
	sockPath := filepath.Join(longDir, "d.sock")
	if len(sockPath) > MaxSunPathLen {
		t.Fatalf("test setup error: len(sockPath)=%d", len(sockPath))
	}
	if err := ValidateUnixSocketListenPath(sockPath); err == nil {
		t.Fatalf("expected ValidateUnixSocketListenPath to reject %d-byte dir staging overflow", len(longDir))
	}

	// Normal short path works and binds atomically with 0600 permissions.
	shortDir := t.TempDir()
	shortSock := filepath.Join(shortDir, "test.sock")
	if len(shortDir)+atomicStagingMargin <= MaxSunPathLen {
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
	}
}
