package engine

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/gvx-desktop/internal/imagefs"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"z.gfire.dev/gvx/pkg/abi/linux"
	gvcontext "z.gfire.dev/gvx/pkg/context"
	"z.gfire.dev/gvx/pkg/errors/linuxerr"
	"z.gfire.dev/gvx/pkg/fspath"
	gvxext4 "z.gfire.dev/gvx/pkg/sentry/fsimpl/ext4lite"
	"z.gfire.dev/gvx/pkg/sentry/kernel/auth"
	"z.gfire.dev/gvx/pkg/sentry/limits"
	"z.gfire.dev/gvx/pkg/sentry/uniqueid"
	"z.gfire.dev/gvx/pkg/sentry/vfs"
	"z.gfire.dev/gvx/pkg/usermem"
)

const (
	overlayOpaqueXattr = "trusted.overlay.opaque"
	maxUpperScanDepth  = 512
)

type upperVFSContext struct {
	gvcontext.Context
	creds *auth.Credentials
	lims  *limits.LimitSet
}

func (c *upperVFSContext) Value(key any) any {
	switch key {
	case auth.CtxCredentials:
		return c.creds
	case limits.CtxLimits:
		return c.lims
	case uniqueid.CtxInotifyCookie:
		return uint32(1)
	default:
		return c.Context.Value(key)
	}
}

type rwUpperSession struct {
	ctx    *upperVFSContext
	creds  *auth.Credentials
	vfsObj *vfs.VirtualFilesystem
	mntns  *vfs.MountNamespace
	root   vfs.VirtualDentry
	upper  vfs.VirtualDentry
	closed bool
}

// openRWUpperSession opens or formats volPath with an exclusive OS lock (same
// lock protocol as rungv), mounts it on an in-memory Sentry VFS, and ensures
// /upper and /work directories exist.
func openRWUpperSession(volPath string) (*rwUpperSession, error) {
	if err := os.MkdirAll(filepath.Dir(volPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(volPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	vol, err := gvxext4.OpenVolume(f, gvxext4.VolumeOptions{})
	if err != nil {
		// OpenVolume closes f on error.
		return nil, err
	}

	baseCtx := gvcontext.Background()
	creds := auth.NewRootCredentials(auth.NewRootUserNamespace())
	vfsObj := &vfs.VirtualFilesystem{}
	if err := vfsObj.Init(baseCtx); err != nil {
		_ = vol.Close()
		return nil, err
	}
	vfsObj.MustRegisterFilesystemType(gvxext4.Name, gvxext4.FilesystemType{}, &vfs.RegisterFilesystemTypeOptions{
		AllowUserMount: true,
	})
	mopts := vfs.MountOptions{
		GetFilesystemOptions: vfs.GetFilesystemOptions{
			InternalData: gvxext4.InternalFilesystemOptions{Volume: vol},
		},
	}
	mntns, err := vfsObj.NewMountNamespace(baseCtx, creds, "", gvxext4.Name, &mopts, nil)
	if err != nil {
		vfsObj.Release(baseCtx)
		_ = vol.Close()
		return nil, err
	}
	root := mntns.Root(baseCtx)
	vctx := &upperVFSContext{
		Context: vfs.WithMountNamespace(baseCtx, mntns),
		creds:   creds,
		lims:    limits.NewLimitSet(),
	}
	s := &rwUpperSession{
		ctx:    vctx,
		creds:  creds,
		vfsObj: vfsObj,
		mntns:  mntns,
		root:   root,
	}

	for _, dir := range []string{"/upper", "/work"} {
		err := s.vfsObj.MkdirAt(s.ctx, s.creds, &vfs.PathOperation{
			Root:  s.root,
			Start: s.root,
			Path:  fspath.Parse(dir),
		}, &vfs.MkdirOptions{Mode: 0o755})
		if err != nil && !errors.Is(err, linuxerr.EEXIST) {
			s.Close()
			return nil, fmt.Errorf("create %s in ext4lite volume: %w", dir, err)
		}
	}

	upper, err := s.vfsObj.GetDentryAt(s.ctx, s.creds, &vfs.PathOperation{
		Root:  s.root,
		Start: s.root,
		Path:  fspath.Parse("/upper"),
	}, &vfs.GetDentryOptions{})
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("open /upper in ext4lite volume: %w", err)
	}
	s.upper = upper
	return s, nil
}

func (s *rwUpperSession) Close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.upper.Ok() {
		s.upper.DecRef(s.ctx)
	}
	if s.root.Ok() {
		s.root.DecRef(s.ctx)
	}
	if s.mntns != nil {
		// Releases the filesystem, flushes dirty metadata, marks superblock valid,
		// closes the host file, and releases the OS lock.
		s.mntns.DecRef(s.ctx)
	}
	if s.vfsObj != nil {
		s.vfsObj.Release(s.ctx)
	}
}

func (s *rwUpperSession) pop(rel string) *vfs.PathOperation {
	p := "/" + strings.TrimPrefix(rel, "/")
	return &vfs.PathOperation{
		Root:               s.upper,
		Start:              s.upper,
		Path:               fspath.Parse(p),
		FollowFinalSymlink: false,
	}
}

func (s *rwUpperSession) lstat(rel string) (linux.Statx, error) {
	return s.vfsObj.StatAt(s.ctx, s.creds, s.pop(rel), &vfs.StatOptions{
		Mask: linux.STATX_BASIC_STATS,
	})
}

func isOverlayWhiteoutStat(st linux.Statx) bool {
	return (st.Mode&linux.S_IFMT) == linux.S_IFCHR && st.RdevMajor == 0 && st.RdevMinor == 0
}

func statxTypeflag(st linux.Statx) byte {
	switch st.Mode & linux.S_IFMT {
	case linux.S_IFDIR:
		return tar.TypeDir
	case linux.S_IFLNK:
		return tar.TypeSymlink
	case linux.S_IFCHR:
		return tar.TypeChar
	case linux.S_IFBLK:
		return tar.TypeBlock
	case linux.S_IFIFO:
		return tar.TypeFifo
	default:
		return tar.TypeReg
	}
}

// scanUpperIntoTree walks /upper under the exclusive volume lock and merges it
// onto tree at layer index top, avoiding any TOCTOU window between reading the
// merged view and mutating /upper.
func (s *rwUpperSession) scanUpperIntoTree(tree *layerTree, top int) (whiteouts map[string]bool, err error) {
	whiteouts = map[string]bool{}
	err = s.scanDir(tree, top, "", 0, whiteouts)
	return whiteouts, err
}

func (s *rwUpperSession) scanDir(tree *layerTree, top int, dirRel string, depth int, whiteouts map[string]bool) error {
	if depth > maxUpperScanDepth {
		return fmt.Errorf("upper directory tree exceeds max depth %d", maxUpperScanDepth)
	}
	if dirRel != "" {
		if val, err := s.vfsObj.GetXattrAt(s.ctx, s.creds, s.pop(dirRel), &vfs.GetXattrOptions{
			Name: overlayOpaqueXattr,
			Size: 16,
		}); err == nil && val == "y" {
			tree.lookup(dirRel, true).hideChildrenBelow(top)
		}
	}
	fd, err := s.vfsObj.OpenAt(s.ctx, s.creds, s.pop(dirRel), &vfs.OpenOptions{
		Flags: linux.O_RDONLY | linux.O_DIRECTORY,
	})
	if err != nil {
		return err
	}
	var names []string
	iterErr := fd.IterDirents(s.ctx, vfs.IterDirentsCallbackFunc(func(d vfs.Dirent) error {
		if d.Name != "." && d.Name != ".." {
			names = append(names, d.Name)
		}
		return nil
	}))
	fd.DecRef(s.ctx)
	if iterErr != nil {
		return iterErr
	}
	slices.Sort(names)

	for _, name := range names {
		rel := name
		if dirRel != "" {
			rel = dirRel + "/" + name
		}
		st, err := s.lstat(rel)
		if err != nil {
			return err
		}
		if isOverlayWhiteoutStat(st) {
			whiteouts[rel] = true
			if parent := tree.lookup(dirRel, false); parent != nil {
				if c := parent.children[name]; c != nil && !c.hideBelow(top) {
					delete(parent.children, name)
				}
			}
			continue
		}
		tf := statxTypeflag(st)
		var linkname string
		if tf == tar.TypeSymlink {
			linkname, err = s.vfsObj.ReadlinkAt(s.ctx, s.creds, s.pop(rel))
			if err != nil {
				return err
			}
		}
		n := tree.lookup(rel, true)
		n.owner = top
		n.meta = nodeMeta{
			typeflag: tf,
			mode:     int64(st.Mode & 0o7777),
			uid:      int(st.UID),
			gid:      int(st.GID),
			modTime:  time.Unix(st.Mtime.Sec, int64(st.Mtime.Nsec)).UTC(),
			linkname: linkname,
		}
		if tf != tar.TypeDir {
			n.hideChildrenBelow(top)
			continue
		}
		if err := s.scanDir(tree, top, rel, depth+1, whiteouts); err != nil {
			return err
		}
	}
	return nil
}

// cleanTarRelativePath validates a tar header path so it stays strictly within
// the extraction target (no NUL bytes, no ".." escape). Returns "" for "." or "/".
func cleanTarRelativePath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", errInvalid("invalid archive path: contains NUL byte")
	}
	s := strings.TrimLeft(raw, "/")
	var parts []string
	for seg := range strings.SplitSeq(s, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(parts) == 0 {
				return "", errInvalid("archive path %q escapes destination", raw)
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, "/"), nil
}

// resolveParentInDest validates parent components under baseRel against tree.
// Matches rungv's control_fs.go by rejecting symlinks in tar entry parent
// components so an archive extracted into destRel cannot escape destRel via a
// symlink inside the container.
func resolveParentInDest(tree *layerTree, baseRel, relParent string) (string, error) {
	var cur []string
	if baseRel != "" {
		cur = append(cur, strings.Split(baseRel, "/")...)
	}
	for seg := range strings.SplitSeq(relParent, "/") {
		if seg == "" || seg == "." {
			continue
		}
		parent := tree.lookup(strings.Join(cur, "/"), false)
		if parent != nil && !parent.isDir() {
			return "", errInvalid("parent path %q is not a directory", "/"+strings.Join(cur, "/"))
		}
		var child *treeNode
		if parent != nil {
			child = parent.children[seg]
		}
		if child != nil {
			if child.meta.typeflag == tar.TypeSymlink {
				return "", errInvalid("parent path %q is a symbolic link", "/"+strings.Join(append(cur, seg), "/"))
			}
			if !child.isDir() {
				return "", errInvalid("parent path %q is not a directory", "/"+strings.Join(append(cur, seg), "/"))
			}
		}
		cur = append(cur, seg)
	}
	return strings.Join(cur, "/"), nil
}

func containerMountPrefixes(c Container) []string {
	var out []string
	add := func(dst string) {
		rel := strings.TrimPrefix(path.Clean("/"+dst), "/")
		if rel != "" && !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	for _, m := range c.Mounts {
		add(m.Destination)
	}
	for dst := range c.HostConfig.Tmpfs {
		add(dst)
	}
	return out
}

func mountedPrefixFor(rel string, mounts []string) string {
	for _, m := range mounts {
		if rel == m || strings.HasPrefix(rel, m+"/") {
			return "/" + m
		}
	}
	return ""
}

func (e *Engine) writeStoppedArchive(ctx context.Context, c Container, rawPath, guestPath string, r io.Reader, opts rungv.CopyOptions) error {
	unlockRootfs := e.lockContainerRootfs(c.ID)
	defer unlockRootfs()

	// Re-check container state under the per-container rootfs lock so a
	// concurrent DELETE or START cannot race with O_CREATE on RootfsVolume.
	cur, err := e.lookup(c.ID)
	if err != nil {
		return err
	}
	c = cur
	if c.HostConfig.ReadonlyRootfs {
		return &apiError{http.StatusForbidden, "container rootfs is marked read-only"}
	}
	if c.State.Status == StatusRunning {
		return errConflict("Container %s started while copying archive; try again", c.Name)
	}
	if c.State.Status == StatusRestarting {
		return errConflict("Container %s is restarting, wait until the container is running", c.ID)
	}
	if c.State.Status == StatusRemoving {
		return errConflict("container %s is being removed", c.ID)
	}
	if c.isMicroVM() {
		return errConflict("Container %s is a stopped micro-VM container; start it to copy files to it", c.Name)
	}
	if !e.ownsRootfs(c.ID, c.Spec.RootfsVolume) {
		return errNoRootfs(c, "copy files to it")
	}

	img, err := e.openImage(ctx, c.ImageID)
	if err != nil {
		return err
	}
	defer img.Close()

	tree := newLayerTree()
	if err := applyImage(tree, img); err != nil {
		return err
	}
	top := img.Layers()

	sess, err := openRWUpperSession(c.Spec.RootfsVolume)
	if err != nil {
		if errors.Is(err, gvxext4.ErrVolumeInUse) {
			return errConflict("Container %s is starting or stopping; try again", c.Name)
		}
		return err
	}
	defer sess.Close()

	whiteouts, err := sess.scanUpperIntoTree(tree, top)
	if err != nil {
		return err
	}

	// Destination must exist and resolve to a directory (following symlinks).
	destRel, destNode, err := tree.resolvePath(guestPath, true)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errNotFound("Could not find the file %s in container %s", rawPath, c.Name)
		}
		if errors.Is(err, errNotDirectory) {
			return errInvalid("extraction point is not a directory")
		}
		if errors.Is(err, errTooManySymlinks) {
			return errInvalid("%s: %v", rawPath, err)
		}
		return err
	}
	if !destNode.isDir() {
		return errInvalid("extraction point is not a directory")
	}

	mounts := containerMountPrefixes(c)
	if m := mountedPrefixFor(destRel, mounts); m != "" {
		return errConflict("cannot copy into mounted path %s while container %s is stopped; start the container first", m, c.Name)
	}

	u := &upperExtractor{
		ctx:       ctx,
		img:       img,
		sess:      sess,
		tree:      tree,
		top:       top,
		whiteouts: whiteouts,
		mounts:    mounts,
		ctrName:   c.Name,
		opts:      opts,
		destRel:   destRel,
	}
	if err := u.extractTar(r); err != nil {
		return mapUpperWriteError(err)
	}
	// Explicitly sync before Close so any host flush/ENOSPC error is surfaced
	// rather than swallowed by filesystem.Release.
	if err := sess.vfsObj.SyncAllFilesystems(sess.ctx); err != nil {
		return err
	}
	return nil
}

func mapUpperWriteError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*apiError](err); ok {
		return err
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errInvalid("invalid tar archive: %v", err)
	}
	switch {
	case errors.Is(err, linuxerr.ENAMETOOLONG),
		errors.Is(err, linuxerr.EINVAL),
		errors.Is(err, linuxerr.ELOOP),
		errors.Is(err, linuxerr.ENOTDIR),
		errors.Is(err, linuxerr.EISDIR):
		return errInvalid("%v", err)
	}
	return err
}

type upperExtractor struct {
	ctx       context.Context
	img       *imagefs.GVXImage
	sess      *rwUpperSession
	tree      *layerTree
	top       int
	whiteouts map[string]bool
	mounts    []string
	ctrName   string
	opts      rungv.CopyOptions
	destRel   string
}

func (u *upperExtractor) extractTar(r io.Reader) error {
	tr := tar.NewReader(r)
	type pendingDirMeta struct {
		rel     string
		mode    uint16
		hasMode bool
		modTime time.Time
	}
	var dirPending []pendingDirMeta

	for {
		if err := u.ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errInvalid("invalid tar archive: %v", err)
		}
		switch hdr.Typeflag {
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		}
		if u.opts.Archive && (hdr.Uid < 0 || hdr.Gid < 0) {
			return errInvalid("invalid uid/gid (%d/%d) for %s", hdr.Uid, hdr.Gid, hdr.Name)
		}
		rel, err := cleanTarRelativePath(hdr.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			if hdr.Typeflag == tar.TypeDir && u.destRel != "" {
				if err := u.ensureUpperDir(u.destRel); err != nil {
					return err
				}
				dirPending = append(dirPending, pendingDirMeta{
					rel:     u.destRel,
					mode:    uint16(hdr.Mode & 0o7777),
					hasMode: true,
					modTime: hdr.ModTime,
				})
			}
			continue
		}

		parentPart, base := path.Split(rel)
		parentPart = strings.TrimSuffix(parentPart, "/")
		resolvedParent, err := resolveParentInDest(u.tree, u.destRel, parentPart)
		if err != nil {
			return err
		}
		targetRel := base
		if resolvedParent != "" {
			targetRel = resolvedParent + "/" + base
		}
		if strings.Count(targetRel, "/")+1 > maxUpperScanDepth {
			return errInvalid("archive path %q exceeds maximum directory depth", hdr.Name)
		}
		if m := mountedPrefixFor(targetRel, u.mounts); m != "" {
			return errConflict("cannot copy into mounted path %s while container %s is stopped; start the container first", m, u.ctrName)
		}
		if err := u.ensureUpperDir(resolvedParent); err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := u.extractDir(targetRel, hdr); err != nil {
				return err
			}
			dirPending = append(dirPending, pendingDirMeta{
				rel:     targetRel,
				mode:    uint16(hdr.Mode & 0o7777),
				hasMode: true,
				modTime: hdr.ModTime,
			})
		case tar.TypeReg, tar.TypeRegA, tar.TypeCont:
			if err := u.extractRegular(targetRel, hdr, tr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := u.extractSymlink(targetRel, hdr); err != nil {
				return err
			}
		case tar.TypeLink:
			if err := u.extractHardlink(targetRel, hdr); err != nil {
				return err
			}
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			if err := u.extractSpecial(targetRel, hdr); err != nil {
				return err
			}
		default:
			return errInvalid("unsupported tar entry type %q for %s", hdr.Typeflag, hdr.Name)
		}
	}

	// Re-apply directory modes (including restrictive modes like 0000/0500) and
	// mtimes in reverse order so creating children neither fails nor clobbers
	// parent directory timestamps.
	for i := len(dirPending) - 1; i >= 0; i-- {
		dp := dirPending[i]
		var stx linux.Statx
		if dp.hasMode {
			stx.Mask |= linux.STATX_MODE
			stx.Mode = dp.mode
		}
		if !dp.modTime.IsZero() {
			stx.Mask |= linux.STATX_MTIME
			stx.Mtime = toStatxTime(dp.modTime)
		}
		if stx.Mask != 0 {
			if err := u.sess.vfsObj.SetStatAt(u.sess.ctx, u.sess.creds, u.sess.pop(dp.rel), &vfs.SetStatOptions{
				Stat: stx,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ensureUpperDir materializes every component of dirRel under /upper, copying
// lower-layer directory metadata on first creation and clearing any whiteout.
func (u *upperExtractor) ensureUpperDir(dirRel string) error {
	if dirRel == "" {
		return nil
	}
	var built string
	for seg := range strings.SplitSeq(dirRel, "/") {
		if built == "" {
			built = seg
		} else {
			built += "/" + seg
		}
		st, err := u.sess.lstat(built)
		if err == nil {
			if isOverlayWhiteoutStat(st) {
				if err := u.sess.vfsObj.UnlinkAt(u.sess.ctx, u.sess.creds, u.sess.pop(built)); err != nil {
					return err
				}
				delete(u.whiteouts, built)
				if err := u.mkdirWithOpaque(built, 0o755, true); err != nil {
					return err
				}
				u.recordTreeNode(built, nodeMeta{typeflag: tar.TypeDir, mode: 0o755}, true)
				continue
			}
			if (st.Mode & linux.S_IFMT) != linux.S_IFDIR {
				return errInvalid("parent path %q is not a directory", "/"+built)
			}
			continue
		}
		if !errors.Is(err, linuxerr.ENOENT) {
			return err
		}
		existing := u.tree.lookup(built, false)
		mode := linux.FileMode(0o755)
		var copyMeta *nodeMeta
		if existing != nil {
			if !existing.isDir() {
				return errInvalid("parent path %q is not a directory", "/"+built)
			}
			if existing.owner != implicitOwner {
				mode = linux.FileMode(existing.meta.mode & 0o7777)
				if mode == 0 {
					mode = 0o755
				}
				m := existing.meta
				copyMeta = &m
			}
		}
		if err := u.sess.vfsObj.MkdirAt(u.sess.ctx, u.sess.creds, u.sess.pop(built), &vfs.MkdirOptions{
			Mode: mode,
		}); err != nil && !errors.Is(err, linuxerr.EEXIST) {
			return err
		}
		if copyMeta != nil {
			stx := linux.Statx{
				Mask: linux.STATX_MODE | linux.STATX_UID | linux.STATX_GID,
				Mode: uint16(copyMeta.mode & 0o7777),
				UID:  uint32(copyMeta.uid),
				GID:  uint32(copyMeta.gid),
			}
			if !copyMeta.modTime.IsZero() {
				stx.Mask |= linux.STATX_MTIME
				stx.Mtime = toStatxTime(copyMeta.modTime)
			}
			_ = u.sess.vfsObj.SetStatAt(u.sess.ctx, u.sess.creds, u.sess.pop(built), &vfs.SetStatOptions{Stat: stx})
		}
		if existing == nil {
			u.recordTreeNode(built, nodeMeta{typeflag: tar.TypeDir, mode: int64(mode)}, false)
		}
	}
	return nil
}

func (u *upperExtractor) mkdirWithOpaque(rel string, mode linux.FileMode, opaque bool) error {
	if err := u.sess.vfsObj.MkdirAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.MkdirOptions{
		Mode: mode,
	}); err != nil && !errors.Is(err, linuxerr.EEXIST) {
		return err
	}
	if opaque {
		if err := u.sess.vfsObj.SetXattrAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.SetXattrOptions{
			Name:  overlayOpaqueXattr,
			Value: "y",
		}); err != nil {
			return err
		}
	}
	return nil
}

func (u *upperExtractor) extractDir(rel string, hdr *tar.Header) error {
	existing := u.tree.lookup(rel, false)
	wasWh := u.whiteouts[rel]
	needOpaque := wasWh
	_, upperErr := u.sess.lstat(rel)
	existsInUpper := upperErr == nil

	if existing != nil && !existing.isDir() {
		if u.opts.NoOverwriteDir {
			return errInvalid("cannot overwrite non-directory %q with directory", "/"+rel)
		}
		if existsInUpper {
			if err := u.sess.vfsObj.UnlinkAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel)); err != nil {
				return err
			}
			existsInUpper = false
		}
		if existsBelow, _ := u.img.Exists(rel); existsBelow {
			needOpaque = true
		}
	}
	if wasWh {
		if err := u.sess.vfsObj.UnlinkAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel)); err != nil && !errors.Is(err, linuxerr.ENOENT) {
			return err
		}
		delete(u.whiteouts, rel)
		existsInUpper = false
	}

	// Create with permissive temporary mode 0755 so subsequent children in the
	// same tar can be created; exact hdr.Mode (including 0000/0500) is applied
	// at the end of extractTar.
	if err := u.mkdirWithOpaque(rel, 0o755, needOpaque); err != nil {
		return err
	}
	// If this directory already existed in a lower layer and is being copied up
	// without copyUIDGID, preserve the lower directory's original UID/GID.
	if !existsInUpper && !u.opts.Archive && existing != nil && existing.isDir() && existing.owner >= 0 && existing.owner < u.top {
		_ = u.sess.vfsObj.SetStatAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.SetStatOptions{
			Stat: linux.Statx{
				Mask: linux.STATX_UID | linux.STATX_GID,
				UID:  uint32(existing.meta.uid),
				GID:  uint32(existing.meta.gid),
			},
		})
	}
	if err := u.applyMetaAndXattrs(rel, hdr, false, true); err != nil {
		return err
	}
	u.recordTreeNode(rel, headerMeta(hdr, tar.TypeDir), needOpaque)
	return nil
}

func (u *upperExtractor) prepareNonDirTarget(rel string) error {
	if existing := u.tree.lookup(rel, false); existing != nil && existing.isDir() {
		return errInvalid("cannot overwrite directory %q with non-directory", "/"+rel)
	}
	if st, err := u.sess.lstat(rel); err == nil {
		if (st.Mode & linux.S_IFMT) == linux.S_IFDIR {
			return errInvalid("cannot overwrite directory %q with non-directory", "/"+rel)
		}
		if err := u.sess.vfsObj.UnlinkAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel)); err != nil {
			return err
		}
		delete(u.whiteouts, rel)
	} else if !errors.Is(err, linuxerr.ENOENT) {
		return err
	}
	return nil
}

func (u *upperExtractor) extractRegular(rel string, hdr *tar.Header, tr io.Reader) error {
	if err := u.prepareNonDirTarget(rel); err != nil {
		return err
	}
	// Create with temporary owner-writable mode 0600 so writing and SetXattr
	// succeed even when hdr.Mode is 0000; applyMetaAndXattrs sets the exact
	// requested mode (including 0000 and setuid/setgid) afterward.
	fd, err := u.sess.vfsObj.OpenAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.OpenOptions{
		Flags: linux.O_WRONLY | linux.O_CREAT | linux.O_TRUNC | linux.O_NOFOLLOW,
		Mode:  0o600,
	})
	if err != nil {
		return err
	}
	writeErr := u.copyIntoFD(fd, tr)
	fd.DecRef(u.sess.ctx)
	if writeErr != nil {
		return writeErr
	}
	if err := u.applyMetaAndXattrs(rel, hdr, false, false); err != nil {
		return err
	}
	u.recordTreeNode(rel, headerMeta(hdr, tar.TypeReg), true)
	return nil
}

func (u *upperExtractor) copyIntoFD(fd *vfs.FileDescription, r io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		if err := u.ctx.Err(); err != nil {
			return err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			for len(chunk) > 0 {
				nw, werr := fd.Write(u.sess.ctx, usermem.BytesIOSequence(chunk), vfs.WriteOptions{})
				if werr != nil {
					return werr
				}
				if nw <= 0 {
					return io.ErrShortWrite
				}
				chunk = chunk[nw:]
			}
		}
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

func (u *upperExtractor) extractSymlink(rel string, hdr *tar.Header) error {
	if err := u.prepareNonDirTarget(rel); err != nil {
		return err
	}
	if err := u.sess.vfsObj.SymlinkAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), hdr.Linkname); err != nil {
		return err
	}
	if err := u.applyMetaAndXattrs(rel, hdr, true, false); err != nil {
		return err
	}
	u.recordTreeNode(rel, headerMeta(hdr, tar.TypeSymlink), true)
	return nil
}

func (u *upperExtractor) extractHardlink(rel string, hdr *tar.Header) error {
	linkRel, err := cleanTarRelativePath(hdr.Linkname)
	if err != nil || linkRel == "" {
		return errInvalid("invalid hardlink target %q", hdr.Linkname)
	}
	parentPart, base := path.Split(linkRel)
	parentPart = strings.TrimSuffix(parentPart, "/")
	resolvedParent, err := resolveParentInDest(u.tree, u.destRel, parentPart)
	if err != nil {
		return err
	}
	targetRel := base
	if resolvedParent != "" {
		targetRel = resolvedParent + "/" + base
	}
	targetNode := u.tree.lookup(targetRel, false)
	if targetNode == nil {
		return errInvalid("hardlink target %q does not exist", hdr.Linkname)
	}
	if targetNode.isDir() {
		return errInvalid("cannot create hardlink to directory %q", hdr.Linkname)
	}
	// Self-referential hardlink (e.g. "a" -> "a") is a no-op once present;
	// never unlink the target before linking to itself.
	if targetRel == rel {
		return nil
	}
	// If the hardlink target only exists in a lower EROFS layer, copy it up to
	// /upper BEFORE unlinking rel so a copy-up failure cannot lose rel.
	if _, err := u.sess.lstat(targetRel); errors.Is(err, linuxerr.ENOENT) {
		if targetNode.owner < 0 || targetNode.owner >= u.top {
			return errInvalid("hardlink target %q is missing from upper layer", hdr.Linkname)
		}
		if err := u.copyUpLowerEntry(targetRel, targetNode); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := u.prepareNonDirTarget(rel); err != nil {
		return err
	}
	if err := u.sess.vfsObj.LinkAt(u.sess.ctx, u.sess.creds, u.sess.pop(targetRel), u.sess.pop(rel)); err != nil {
		return err
	}
	u.recordTreeNode(rel, targetNode.meta, true)
	return nil
}

func (u *upperExtractor) copyUpLowerEntry(targetRel string, node *treeNode) error {
	parent := path.Dir(targetRel)
	if parent == "." {
		parent = ""
	}
	if err := u.ensureUpperDir(parent); err != nil {
		return err
	}
	rc := tarPipe(func(tw *tar.Writer) error {
		return u.img.WriteEntry(node.owner, targetRel, "entry", tw)
	})
	defer rc.Close()
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		return err
	}
	savedArchive := u.opts.Archive
	u.opts.Archive = true // preserve lower file's exact uid/gid on copy-up
	defer func() { u.opts.Archive = savedArchive }()

	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeRegA:
		return u.extractRegular(targetRel, hdr, tr)
	case tar.TypeSymlink:
		return u.extractSymlink(targetRel, hdr)
	case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
		return u.extractSpecial(targetRel, hdr)
	default:
		return errInvalid("cannot copy up lower entry %q of type %q", targetRel, hdr.Typeflag)
	}
}

func (u *upperExtractor) extractSpecial(rel string, hdr *tar.Header) error {
	if hdr.Typeflag == tar.TypeChar || hdr.Typeflag == tar.TypeBlock {
		// Linux/ext4 device numbers: 12-bit major (0..4095), 20-bit minor (0..1048575).
		// Validate in int64 before narrowing to uint32 so overflow cannot wrap to 0:0.
		if hdr.Devmajor < 0 || hdr.Devmajor > 0xfff || hdr.Devminor < 0 || hdr.Devminor > 0xfffff {
			return errInvalid("device number %d:%d out of range for %s", hdr.Devmajor, hdr.Devminor, hdr.Name)
		}
		if hdr.Typeflag == tar.TypeChar && hdr.Devmajor == 0 && hdr.Devminor == 0 {
			return errInvalid("cannot create overlay whiteout character device 0:0 via archive")
		}
	}
	if err := u.prepareNonDirTarget(rel); err != nil {
		return err
	}
	var fileType linux.FileMode
	switch hdr.Typeflag {
	case tar.TypeChar:
		fileType = linux.S_IFCHR
	case tar.TypeBlock:
		fileType = linux.S_IFBLK
	case tar.TypeFifo:
		fileType = linux.S_IFIFO
	}
	mode := fileType | linux.FileMode(hdr.Mode&0o7777)
	if err := u.sess.vfsObj.MknodAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.MknodOptions{
		Mode:     mode,
		DevMajor: uint32(hdr.Devmajor),
		DevMinor: uint32(hdr.Devminor),
	}); err != nil {
		return err
	}
	if err := u.applyMetaAndXattrs(rel, hdr, false, false); err != nil {
		return err
	}
	u.recordTreeNode(rel, headerMeta(hdr, hdr.Typeflag), true)
	return nil
}

func (u *upperExtractor) applyMetaAndXattrs(rel string, hdr *tar.Header, isSymlink, deferMode bool) error {
	if !isSymlink {
		for k, v := range hdr.PAXRecords {
			name, ok := strings.CutPrefix(k, "SCHILY.xattr.")
			if !ok || name == "" {
				continue
			}
			if strings.HasPrefix(name, "trusted.") || strings.HasPrefix(name, "system.") {
				continue
			}
			if err := u.sess.vfsObj.SetXattrAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.SetXattrOptions{
				Name:  name,
				Value: v,
			}); err != nil {
				// Match Docker/moby createTarFile: skip unsupported xattr
				// namespaces (e.g. macOS com.apple.*, SELinux security.selinux,
				// or user.* on device/fifo nodes) instead of aborting extraction.
				if errors.Is(err, linuxerr.EOPNOTSUPP) || errors.Is(err, linuxerr.EPERM) {
					continue
				}
				return err
			}
		}
	}
	var stx linux.Statx
	if !isSymlink && !deferMode {
		// Always apply exact mode (including 0000 for /etc/shadow and setuid/setgid).
		stx.Mask |= linux.STATX_MODE
		stx.Mode = uint16(hdr.Mode & 0o7777)
	}
	if u.opts.Archive {
		stx.Mask |= linux.STATX_UID | linux.STATX_GID
		stx.UID = uint32(hdr.Uid)
		stx.GID = uint32(hdr.Gid)
	}
	if !hdr.ModTime.IsZero() {
		stx.Mask |= linux.STATX_MTIME
		stx.Mtime = toStatxTime(hdr.ModTime)
	}
	if stx.Mask != 0 {
		if err := u.sess.vfsObj.SetStatAt(u.sess.ctx, u.sess.creds, u.sess.pop(rel), &vfs.SetStatOptions{
			Stat: stx,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (u *upperExtractor) recordTreeNode(rel string, meta nodeMeta, hideBelow bool) {
	n := u.tree.lookup(rel, true)
	n.owner = u.top
	n.meta = meta
	if hideBelow {
		n.hideChildrenBelow(u.top)
	}
}

func headerMeta(hdr *tar.Header, tf byte) nodeMeta {
	return nodeMeta{
		typeflag: tf,
		mode:     hdr.Mode & 0o7777,
		uid:      hdr.Uid,
		gid:      hdr.Gid,
		modTime:  hdr.ModTime,
		linkname: hdr.Linkname,
	}
}

func toStatxTime(t time.Time) linux.StatxTimestamp {
	return linux.StatxTimestamp{
		Sec:  t.Unix(),
		Nsec: uint32(t.Nanosecond()),
	}
}
