package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/ext4lite"
	gvxext4 "z.gfire.dev/gvx/pkg/sentry/fsimpl/ext4lite"
)

func buildTestTar(t *testing.T, entries []struct {
	hdr  tar.Header
	body string
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		h := e.hdr
		if h.Typeflag == 0 || h.Typeflag == tar.TypeReg {
			h.Typeflag = tar.TypeReg
			h.Size = int64(len(e.body))
		}
		if h.Mode == 0 {
			if h.Typeflag == tar.TypeDir {
				h.Mode = 0o755
			} else {
				h.Mode = 0o644
			}
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatalf("WriteHeader %s: %v", h.Name, err)
		}
		if h.Typeflag == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("Write %s: %v", h.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	return buf.Bytes()
}

func readUpperTestTar(t *testing.T, data []byte) map[string]struct {
	hdr  tar.Header
	body string
} {
	t.Helper()
	out := map[string]struct {
		hdr  tar.Header
		body string
	}{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar Next: %v", err)
		}
		var b []byte
		if hdr.Typeflag == tar.TypeReg {
			b, err = io.ReadAll(tr)
			if err != nil {
				t.Fatalf("tar Read %s: %v", hdr.Name, err)
			}
		}
		out[hdr.Name] = struct {
			hdr  tar.Header
			body string
		}{hdr: *hdr, body: string(b)}
	}
	return out
}

func TestStoppedArchivePutExt4LiteRoundTrip(t *testing.T) {
	te, _ := newFixtureEngine(t)

	// 1. Fresh StatusCreated container (no .ext4 file yet) -> PUT /archive formats
	// RootfsVolume on-demand and writes directly to /upper.
	c := createFixture(t, te, "cp-created", false)
	if _, err := os.Stat(c.Spec.RootfsVolume); !os.IsNotExist(err) {
		t.Fatalf("expected fresh created container to have no rootfs file yet, err=%v", err)
	}

	mtime := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	tar1 := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "app/", Typeflag: tar.TypeDir, Mode: 0o750, Uid: 1000, Gid: 1000, ModTime: mtime}},
		{
			hdr: tar.Header{
				Name:       "app/start.sh",
				Typeflag:   tar.TypeReg,
				Mode:       0o755,
				Uid:        1000,
				Gid:        1000,
				ModTime:    mtime,
				Format:     tar.FormatPAX,
				PAXRecords: map[string]string{"SCHILY.xattr.user.greeting": "hello"},
			},
			body: "#!/bin/sh\necho ready\n",
		},
		{hdr: tar.Header{Name: "app/current", Typeflag: tar.TypeSymlink, Linkname: "start.sh"}},
	})

	// Test gzip-compressed PUT on created container.
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(tar1)
	_ = zw.Close()

	if st, b := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/&copyUIDGID=1", gz.Bytes()); st != http.StatusOK {
		t.Fatalf("PUT /archive on created = %d %s", st, b)
	}

	// Sequential PUT into the newly created /app directory must succeed immediately.
	tar2 := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "config.txt", Typeflag: tar.TypeReg, Mode: 0o640}, body: "port=8080\n"},
	})
	if st, b := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/app", tar2); st != http.StatusOK {
		t.Fatalf("second PUT into /app = %d %s", st, b)
	}

	// Immediate consistency with HEAD/GET /archive, /changes, and /export without starting container.
	if st, b := te.do(t, http.MethodHead, "/containers/"+c.ID+"/archive?path=/app/start.sh", nil); st != http.StatusOK {
		t.Fatalf("HEAD /app/start.sh = %d %s", st, b)
	}
	st, body := te.do(t, http.MethodGet, "/containers/"+c.ID+"/archive?path=/app", nil)
	if st != http.StatusOK {
		t.Fatalf("GET /app = %d %s", st, body)
	}
	ents := readUpperTestTar(t, body)
	if got := ents["app/start.sh"]; got.body != "#!/bin/sh\necho ready\n" || got.hdr.Uid != 1000 || got.hdr.Gid != 1000 || got.hdr.Mode&0o777 != 0o755 {
		t.Fatalf("GET /app/start.sh = %+v", got)
	}
	if got := ents["app/start.sh"].hdr.PAXRecords["SCHILY.xattr.user.greeting"]; got != "hello" {
		t.Fatalf("xattr user.greeting = %q, want hello", got)
	}
	if got := ents["app/config.txt"]; got.body != "port=8080\n" || got.hdr.Uid != 0 {
		t.Fatalf("GET /app/config.txt = %+v", got)
	}
	if got := ents["app/current"]; got.hdr.Typeflag != tar.TypeSymlink || got.hdr.Linkname != "start.sh" {
		t.Fatalf("GET /app/current = %+v", got)
	}

	// /changes reflects added /app files.
	st, body = te.do(t, http.MethodGet, "/containers/"+c.ID+"/changes", nil)
	if st != http.StatusOK {
		t.Fatalf("GET /changes = %d %s", st, body)
	}
	var changes []change
	if err := json.Unmarshal(body, &changes); err != nil {
		t.Fatal(err)
	}
	foundStart := false
	for _, ch := range changes {
		if ch.Path == "/app/start.sh" && ch.Kind == changeAdded {
			foundStart = true
		}
	}
	if !foundStart {
		t.Fatalf("changes missing /app/start.sh: %+v", changes)
	}

	// Volume must be cleanly unmounted (ReadOnly open succeeds -> stateValid & clean journal).
	f, err := os.Open(c.Spec.RootfsVolume)
	if err != nil {
		t.Fatal(err)
	}
	roVol, err := gvxext4.OpenVolume(f, gvxext4.VolumeOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("ReadOnly reopen after PUT failed (dirty volume?): %v", err)
	}
	_ = roVol.Close()

	// 2. Whiteout clearing, opaque directory creation, and lower-layer hardlink copy-up.
	cVol := createFixture(t, te, "cp-whiteout", true)

	// layer.ext4.gz has whiteouts on etc/issue and usr/share/apk.
	tarWh := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "etc/issue", Typeflag: tar.TypeReg}, body: "restored-issue\n"},
		{hdr: tar.Header{Name: "usr/share/apk/", Typeflag: tar.TypeDir}},
		{hdr: tar.Header{Name: "usr/share/apk/fresh.txt", Typeflag: tar.TypeReg}, body: "fresh\n"},
		// Hardlink to lower-only EROFS regular file etc/hl (copy-up from lower layer).
		{hdr: tar.Header{Name: "etc/hl_copy", Typeflag: tar.TypeLink, Linkname: "etc/hl"}},
	})
	if st, b := te.do(t, http.MethodPut, "/containers/"+cVol.ID+"/archive?path=/", tarWh); st != http.StatusOK {
		t.Fatalf("PUT whiteout+hardlink = %d %s", st, b)
	}

	// Restored etc/issue is readable via GET /archive.
	st, body = te.do(t, http.MethodGet, "/containers/"+cVol.ID+"/archive?path=/etc/issue", nil)
	if st != http.StatusOK {
		t.Fatalf("GET restored /etc/issue = %d %s", st, body)
	}
	if got := readUpperTestTar(t, body)["issue"].body; got != "restored-issue\n" {
		t.Fatalf("restored etc/issue = %q, want restored-issue\\n", got)
	}

	// Verify usr/share/apk got trusted.overlay.opaque=y and etc/hl + etc/hl_copy share upper inode.
	v, err := ext4lite.Open(cVol.Spec.RootfsVolume)
	if err != nil {
		t.Fatalf("ext4lite.Open: %v", err)
	}
	defer v.Close()

	apkIno, err := v.Lookup("/upper/usr/share/apk")
	if err != nil {
		t.Fatalf("Lookup /upper/usr/share/apk: %v", err)
	}
	xattrs, err := v.Xattrs(apkIno)
	if err != nil {
		t.Fatalf("Xattrs: %v", err)
	}
	opaqueOK := false
	for _, x := range xattrs {
		if x.Name == "trusted.overlay.opaque" && string(x.Value) == "y" {
			opaqueOK = true
		}
	}
	if !opaqueOK {
		t.Fatalf("expected trusted.overlay.opaque=y on recreated whiteout dir, got %+v", xattrs)
	}

	hl1, err := v.Lookup("/upper/etc/hl")
	if err != nil {
		t.Fatalf("Lookup copied-up /upper/etc/hl: %v", err)
	}
	hl2, err := v.Lookup("/upper/etc/hl_copy")
	if err != nil {
		t.Fatalf("Lookup /upper/etc/hl_copy: %v", err)
	}
	if hl1.Ino != hl2.Ino || hl1.Links != 2 {
		t.Fatalf("hardlink inodes mismatch: hl1=(ino=%d,links=%d) hl2=(ino=%d,links=%d)", hl1.Ino, hl1.Links, hl2.Ino, hl2.Links)
	}
	_ = v.Close()

	// 3. Conflict & security checks: noOverwriteDirNonDir, dir-overwritten-by-file,
	// forged 0:0 whiteout, path traversal, ErrVolumeInUse -> 409, ReadonlyRootfs -> 403.
	tarDirOverFile := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "config.txt/", Typeflag: tar.TypeDir}},
	})
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/app&noOverwriteDirNonDir=1", tarDirOverFile); st != http.StatusBadRequest {
		t.Fatalf("dir over file with noOverwriteDirNonDir=1 = %d, want 400", st)
	}
	if st, b := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/app&noOverwriteDirNonDir=0", tarDirOverFile); st != http.StatusOK {
		t.Fatalf("dir over file with noOverwriteDirNonDir=0 = %d %s, want 200", st, b)
	}

	tarFileOverDir := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "app", Typeflag: tar.TypeReg}, body: "nope"},
	})
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/", tarFileOverDir); st != http.StatusBadRequest {
		t.Fatalf("file over dir = %d, want 400", st)
	}

	tarWhiteoutForge := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "forged", Typeflag: tar.TypeChar, Devmajor: 0, Devminor: 0}},
	})
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/app", tarWhiteoutForge); st != http.StatusBadRequest {
		t.Fatalf("forged 0:0 char device = %d, want 400", st)
	}

	tarEscape := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "../escape.txt", Typeflag: tar.TypeReg}, body: "x"},
	})
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/app", tarEscape); st != http.StatusBadRequest {
		t.Fatalf("tar path escape = %d, want 400", st)
	}

	// Exclusive lock contention returns 409 Conflict without blocking.
	lf, err := os.OpenFile(c.Spec.RootfsVolume, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	lockVol, err := gvxext4.OpenVolume(lf, gvxext4.VolumeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st, b := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/app", tar2); st != http.StatusConflict {
		_ = lockVol.Close()
		t.Fatalf("locked volume PUT = %d %s, want 409", st, b)
	}
	_ = lockVol.Close()

	// ReadonlyRootfs returns 403 Forbidden.
	st, crRO, rawRO := createTestContainer(t, te, "cp-ro", map[string]any{
		"Image":      "gvxd-fixture:1",
		"HostConfig": map[string]any{"ReadonlyRootfs": true},
	})
	if st != http.StatusCreated {
		t.Fatalf("create ro = %d %s", st, rawRO)
	}
	if st, b := te.do(t, http.MethodPut, "/containers/"+crRO.ID+"/archive?path=/etc", tar2); st != http.StatusForbidden || !strings.Contains(string(b), "read-only") {
		t.Fatalf("readonly PUT = %d %s, want 403", st, b)
	}
}

func TestStoppedArchivePutSecurityAndEdgeCases(t *testing.T) {
	te, _ := newFixtureEngine(t)
	c := createFixture(t, te, "cp-sec", false)

	// 1. Mode 0000 file (e.g. /etc/shadow) must stay 0000, not 0644; unsupported
	// macOS/SELinux xattrs must be skipped without aborting; self-hardlink must not delete file.
	var rawBuf bytes.Buffer
	tw := tar.NewWriter(&rawBuf)
	shadowBody := []byte("root:!:0:0:99999:7:::\n")
	_ = tw.WriteHeader(&tar.Header{
		Name:     "shadow",
		Typeflag: tar.TypeReg,
		Mode:     0o000,
		Size:     int64(len(shadowBody)),
		Format:   tar.FormatPAX,
		PAXRecords: map[string]string{
			"SCHILY.xattr.com.apple.provenance": "mac-meta",
			"SCHILY.xattr.security.selinux":     "system_u:object_r:shadow_t:s0",
			"SCHILY.xattr.user.ok":              "kept",
		},
	})
	_, _ = tw.Write(shadowBody)
	// Self-referential hardlink must not unlink shadow.
	_ = tw.WriteHeader(&tar.Header{
		Name:     "shadow",
		Typeflag: tar.TypeLink,
		Linkname: "shadow",
	})
	_ = tw.Close()

	if st, b := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/etc", rawBuf.Bytes()); st != http.StatusOK {
		t.Fatalf("PUT shadow with mode 0000 + macOS/SELinux xattrs = %d %s", st, b)
	}
	v, err := ext4lite.Open(c.Spec.RootfsVolume)
	if err != nil {
		t.Fatal(err)
	}
	ino, err := v.Lookup("/upper/etc/shadow")
	if err != nil {
		_ = v.Close()
		t.Fatalf("Lookup /upper/etc/shadow: %v", err)
	}
	if ino.Mode&0o7777 != 0o000 {
		_ = v.Close()
		t.Fatalf("shadow mode = %#o, want 0000", ino.Mode&0o7777)
	}
	_ = v.Close()

	// 2. Parent symlink inside destination must be rejected (matches rungv control_fs.go).
	tarParentSym := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: "/etc"}},
		{hdr: tar.Header{Name: "escape/pwned", Typeflag: tar.TypeReg}, body: "nope"},
	})
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/opt", tarParentSym); st != http.StatusBadRequest {
		t.Fatalf("parent symlink escape = %d, want 400", st)
	}

	// 3. Out-of-range device number (wrapping to 0:0 if cast blindly to uint32) -> 400.
	tarBadDev := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{
		{hdr: tar.Header{Name: "baddev", Typeflag: tar.TypeChar, Devmajor: 1 << 32, Devminor: 0}},
	})
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/opt", tarBadDev); st != http.StatusBadRequest {
		t.Fatalf("overflow device number = %d, want 400", st)
	}

	// 4. Truncated tar payload -> 400 (not 500).
	var truncBuf bytes.Buffer
	ttw := tar.NewWriter(&truncBuf)
	_ = ttw.WriteHeader(&tar.Header{Name: "half.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 100})
	_, _ = ttw.Write([]byte("only-10-by"))
	if st, _ := te.do(t, http.MethodPut, "/containers/"+c.ID+"/archive?path=/opt", truncBuf.Bytes()); st != http.StatusBadRequest {
		t.Fatalf("truncated tar = %d, want 400", st)
	}

	// 5. Mounted volume path on stopped container returns 409 Conflict (never silently shadowed).
	if st, b := te.do(t, http.MethodPost, "/volumes/create", map[string]any{"Name": "cp-vol"}); st != http.StatusCreated {
		t.Fatalf("create vol = %d %s", st, b)
	}
	st, crVol, rawVol := createTestContainer(t, te, "cp-mounted", map[string]any{
		"Image": "gvxd-fixture:1",
		"HostConfig": map[string]any{
			"Binds": []string{"cp-vol:/data"},
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("create mounted = %d %s", st, rawVol)
	}
	smallTar := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{{hdr: tar.Header{Name: "a.txt", Typeflag: tar.TypeReg}, body: "x"}})
	if st, b := te.do(t, http.MethodPut, "/containers/"+crVol.ID+"/archive?path=/data", smallTar); st != http.StatusConflict {
		t.Fatalf("PUT into mounted volume on stopped container = %d %s, want 409", st, b)
	}
	nestedTar := buildTestTar(t, []struct {
		hdr  tar.Header
		body string
	}{{hdr: tar.Header{Name: "data/a.txt", Typeflag: tar.TypeReg}, body: "x"}})
	if st, b := te.do(t, http.MethodPut, "/containers/"+crVol.ID+"/archive?path=/", nestedTar); st != http.StatusConflict {
		t.Fatalf("PUT targeting nested mounted volume on stopped container = %d %s, want 409", st, b)
	}
}
