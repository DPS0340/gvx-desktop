package engine

// Owner: W2 (sandbox engine, docs/design/gvx-v020.md §5.3).

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

const archivePathStatHeader = "X-Docker-Container-Path-Stat"

type archivePathStat struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	Mode       uint32    `json:"mode"`
	Mtime      time.Time `json:"mtime"`
	LinkTarget string    `json:"linkTarget"`
}

func encodePathStatHeader(st rungv.PathStat) string {
	b, _ := json.Marshal(archivePathStat{
		Name:       st.Name,
		Size:       st.Size,
		Mode:       st.Mode,
		Mtime:      st.Mtime,
		LinkTarget: st.LinkTarget,
	})
	return base64.StdEncoding.EncodeToString(b)
}

func normalizeArchivePath(raw string) string {
	if !strings.HasPrefix(raw, "/") {
		return "/" + raw
	}
	return raw
}

func (e *Engine) archiveLookup(r *http.Request) (Container, string, string, error) {
	if !e.hasControlFor(r.PathValue("id")) {
		return Container{}, "", "", errNotSupported("Copying files to and from a container")
	}
	c, err := e.lookup(r.PathValue("id"))
	if err != nil {
		return Container{}, "", "", err
	}
	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		return Container{}, "", "", errInvalid("path query parameter is required")
	}
	return c, rawPath, normalizeArchivePath(rawPath), nil
}

func (e *Engine) archivePrepareRunning(r *http.Request, stoppedWhat string) (Container, sandbox.Control, string, string, error) {
	c, rawPath, guestPath, err := e.archiveLookup(r)
	if err != nil {
		return Container{}, nil, "", "", err
	}
	if c.State.Status != StatusRunning {
		return Container{}, nil, "", "", errNotSupported(stoppedWhat)
	}
	ctl := e.ctrControl(c)
	if ctl == nil {
		return Container{}, nil, "", "", errConflict("Container %s was started without a control socket; restart it to use cp", c.ID)
	}
	return c, ctl, rawPath, guestPath, nil
}

func mapArchiveError(c Container, rawPath string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sandbox.ErrPaused) || controlCode(err) == rungv.CodeAlreadyPaused {
		return errConflict("Container %s is paused", c.ID)
	}
	switch controlCode(err) {
	case rungv.CodeNotFound:
		return errNotFound("Could not find the file %s in container %s", rawPath, c.Name)
	case rungv.CodeInvalidArgument, rungv.CodeAlreadyExists:
		return errInvalid("%s", execErrorMessage(err))
	}
	msg := strings.ToLower(execErrorMessage(err))
	if strings.Contains(msg, "read-only file system") {
		return &apiError{http.StatusForbidden, "container rootfs is marked read-only"}
	}
	return err
}

func (e *Engine) containerArchiveHead(w http.ResponseWriter, r *http.Request) {
	c, rawPath, guestPath, err := e.archiveLookup(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if c.State.Status != StatusRunning {
		e.containerArchiveStoppedHead(w, r, c, rawPath, guestPath)
		return
	}
	ctl := e.ctrControl(c)
	if ctl == nil {
		writeError(w, r, errConflict("Container %s was started without a control socket; restart it to use cp", c.ID))
		return
	}
	st, err := ctl.StatPath(r.Context(), guestPath)
	if err != nil {
		writeError(w, r, mapArchiveError(c, rawPath, err))
		return
	}
	w.Header().Set(archivePathStatHeader, encodePathStatHeader(st))
	w.WriteHeader(http.StatusOK)
}

func (e *Engine) containerArchiveGet(w http.ResponseWriter, r *http.Request) {
	c, rawPath, guestPath, err := e.archiveLookup(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if c.State.Status != StatusRunning {
		e.containerArchiveStoppedGet(w, r, c, rawPath, guestPath)
		return
	}
	ctl := e.ctrControl(c)
	if ctl == nil {
		writeError(w, r, errConflict("Container %s was started without a control socket; restart it to use cp", c.ID))
		return
	}
	st, err := ctl.StatPath(r.Context(), guestPath)
	if err != nil {
		writeError(w, r, mapArchiveError(c, rawPath, err))
		return
	}
	rc, err := ctl.CopyFrom(r.Context(), guestPath, rungv.CopyOptions{})
	if err != nil {
		writeError(w, r, mapArchiveError(c, rawPath, err))
		return
	}
	defer rc.Close()

	w.Header().Set(archivePathStatHeader, encodePathStatHeader(st))
	w.Header().Set("Content-Type", "application/x-tar")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil {
		e.logf("engine: archive get %s %s: %v", shortHex(c.ID), rawPath, err)
		panic(http.ErrAbortHandler)
	}
}

func decompressArchiveBody(body io.Reader) (io.Reader, *trackingReader, func(), error) {
	noop := func() {}
	br := bufio.NewReader(body)
	peek, _ := br.Peek(6)
	switch {
	case len(peek) >= 2 && peek[0] == 0x1f && peek[1] == 0x8b:
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, nil, noop, errInvalid("invalid gzip archive: %v", err)
		}
		tr := &trackingReader{r: gz}
		return tr, tr, func() { _ = gz.Close() }, nil
	case len(peek) >= 3 && peek[0] == 'B' && peek[1] == 'Z' && peek[2] == 'h':
		tr := &trackingReader{r: bzip2.NewReader(br)}
		bzBuf := bufio.NewReader(tr)
		if _, err := bzBuf.Peek(1); err != nil && !errors.Is(err, io.EOF) {
			return nil, nil, noop, errInvalid("invalid bzip2 archive: %v", err)
		}
		return bzBuf, tr, noop, nil
	case len(peek) >= 6 && bytes.Equal(peek[:6], []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}):
		return nil, nil, noop, errInvalid("xz-compressed archives are not supported")
	default:
		return br, nil, noop, nil
	}
}

func (e *Engine) containerArchivePut(w http.ResponseWriter, r *http.Request) {
	c, rawPath, guestPath, err := e.archiveLookup(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	guestPath = path.Clean(guestPath)
	if c.State.Status != StatusRunning {
		e.containerArchiveStoppedPut(w, r, c, rawPath, guestPath)
		return
	}
	ctl := e.ctrControl(c)
	if ctl == nil {
		writeError(w, r, errConflict("Container %s was started without a control socket; restart it to use cp", c.ID))
		return
	}
	st, err := ctl.StatPath(r.Context(), guestPath)
	if err != nil {
		writeError(w, r, mapArchiveError(c, rawPath, err))
		return
	}
	mode := os.FileMode(st.Mode)
	if !mode.IsDir() && mode&os.ModeSymlink == 0 {
		writeError(w, r, errInvalid("extraction point is not a directory"))
		return
	}

	bodyReader, decompressTrack, cleanup, err := decompressArchiveBody(r.Body)
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer cleanup()

	opts := rungv.CopyOptions{
		Archive:        queryBool(r, "copyUIDGID"),
		NoOverwriteDir: queryBool(r, "noOverwriteDirNonDir"),
	}
	if err := ctl.CopyTo(r.Context(), guestPath, bodyReader, opts); err != nil {
		if decompressTrack != nil && decompressTrack.err != nil {
			writeError(w, r, errInvalid("invalid compressed archive: %v", decompressTrack.err))
			return
		}
		writeError(w, r, mapArchiveError(c, rawPath, err))
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (e *Engine) containerArchiveStoppedPut(w http.ResponseWriter, r *http.Request, c Container, rawPath, guestPath string) {
	if c.State.Status == StatusRestarting {
		writeError(w, r, errConflict("Container %s is restarting, wait until the container is running", c.ID))
		return
	}
	if c.State.Status == StatusRemoving {
		writeError(w, r, errConflict("container %s is being removed", c.ID))
		return
	}
	if c.HostConfig.ReadonlyRootfs {
		writeError(w, r, &apiError{http.StatusForbidden, "container rootfs is marked read-only"})
		return
	}

	// Best-effort validation against the stopped container's merged rootfs
	// when the image is inspectable on disk.
	if fs, err := e.openStoppedFS(r.Context(), c); err == nil {
		_, _, st, statErr := fs.resolveAndStat(c, rawPath, guestPath)
		fs.Close()
		if statErr != nil {
			writeError(w, r, statErr)
			return
		}
		mode := os.FileMode(st.Mode)
		if !mode.IsDir() && mode&os.ModeSymlink == 0 {
			writeError(w, r, errInvalid("extraction point is not a directory"))
			return
		}
	}

	bodyReader, decompressTrack, cleanup, err := decompressArchiveBody(r.Body)
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer cleanup()

	sa := StagedArchive{
		Path:           guestPath,
		CopyUIDGID:     queryBool(r, "copyUIDGID"),
		NoOverwriteDir: queryBool(r, "noOverwriteDirNonDir"),
	}

	if e.cfg.Dir != "" {
		stageDir := e.path("staged-cp", c.ID)
		if err := os.MkdirAll(stageDir, 0o700); err != nil {
			writeError(w, r, err)
			return
		}
		f, err := os.CreateTemp(stageDir, "cp-*.tar")
		if err != nil {
			writeError(w, r, err)
			return
		}
		stageFile := f.Name()
		_, copyErr := io.Copy(f, bodyReader)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(stageFile)
			if decompressTrack != nil && decompressTrack.err != nil {
				writeError(w, r, errInvalid("invalid compressed archive: %v", decompressTrack.err))
				return
			}
			if copyErr != nil {
				writeError(w, r, errInvalid("invalid archive: %v", copyErr))
			} else {
				writeError(w, r, closeErr)
			}
			return
		}
		sa.File = stageFile
	} else {
		data, err := io.ReadAll(bodyReader)
		if err != nil {
			if decompressTrack != nil && decompressTrack.err != nil {
				writeError(w, r, errInvalid("invalid compressed archive: %v", decompressTrack.err))
				return
			}
			writeError(w, r, errInvalid("invalid archive: %v", err))
			return
		}
		sa.Data = data
	}

	e.ctr.mu.Lock()
	cur := e.ctr.byID[c.ID]
	if cur == nil || cur.State.Status == StatusRemoving {
		e.ctr.mu.Unlock()
		if sa.File != "" {
			_ = os.Remove(sa.File)
		}
		writeError(w, r, errNotFound("No such container: %s", c.ID))
		return
	}
	cur.StagedArchives = append(cur.StagedArchives, sa)
	_ = e.saveContainersLocked()
	e.ctr.mu.Unlock()

	w.WriteHeader(http.StatusOK)
}

func (e *Engine) applyStagedArchives(c Container) {
	if len(c.StagedArchives) == 0 {
		return
	}
	ctl := e.ctrControl(c)
	if ctl == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	applied := 0
	for _, sa := range c.StagedArchives {
		var (
			r   io.Reader
			f   *os.File
			err error
		)
		if sa.File != "" {
			f, err = os.Open(sa.File)
			if err != nil {
				e.logf("engine: staged cp open %s (%s): %v", shortHex(c.ID), sa.Path, err)
				break
			}
			r = f
		} else {
			r = bytes.NewReader(sa.Data)
		}
		opts := rungv.CopyOptions{
			Archive:        sa.CopyUIDGID,
			NoOverwriteDir: sa.NoOverwriteDir,
		}
		err = ctl.CopyTo(ctx, sa.Path, r, opts)
		if f != nil {
			_ = f.Close()
		}
		if err != nil {
			e.logf("engine: staged cp apply %s (%s): %v", shortHex(c.ID), sa.Path, err)
			break
		}
		if sa.File != "" {
			_ = os.Remove(sa.File)
		}
		applied++
	}
	if applied == 0 {
		return
	}
	e.ctr.mu.Lock()
	if cur := e.ctr.byID[c.ID]; cur != nil && len(cur.StagedArchives) >= applied {
		cur.StagedArchives = append([]StagedArchive(nil), cur.StagedArchives[applied:]...)
		_ = e.saveContainersLocked()
	}
	e.ctr.mu.Unlock()
	if applied == len(c.StagedArchives) && e.cfg.Dir != "" {
		_ = os.Remove(filepath.Join(e.cfg.Dir, "staged-cp", c.ID))
	}
}

func (e *Engine) dropStagedArchives(id string) {
	if e.cfg.Dir == "" {
		return
	}
	if err := os.RemoveAll(e.path("staged-cp", id)); err != nil {
		e.logf("engine: cleanup staged-cp %s: %v", shortHex(id), fmt.Errorf("%w", err))
	}
}

type trackingReader struct {
	r   io.Reader
	err error
}

func (tr *trackingReader) Read(p []byte) (int, error) {
	n, err := tr.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && tr.err == nil {
		tr.err = err
	}
	return n, err
}
