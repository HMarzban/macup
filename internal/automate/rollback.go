package automate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const (
	lsRegisterBin = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	mntReadOnly   = 0x00000001 // MNT_RDONLY (<sys/mount.h>)
	mntLocal      = 0x00001000 // MNT_LOCAL  (<sys/mount.h>)
)

var (
	statfsFn = syscall.Statfs
	renameFn = os.Rename
)

// ErrCoWUnavailable indicates that APFS Copy-on-Write snapshotting cannot run on the
// target app or rollback volume (cross-volume, non-APFS, read-only, remote, symlink, or permissions).
var ErrCoWUnavailable = errors.New("APFS CoW unavailable")

func fsTypeName(raw [16]int8) string {
	b := make([]byte, 0, len(raw))
	for _, c := range raw {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return strings.ToLower(strings.TrimSpace(string(b)))
}

func evalCoWVolumeStats(appFS, rbFS syscall.Statfs_t) (bool, string) {
	if appFS.Fsid != rbFS.Fsid {
		return false, "apps and rollbacks live on different volumes"
	}
	if fsType := fsTypeName(appFS.Fstypename); fsType != "apfs" {
		if fsType == "" {
			fsType = "unknown"
		}
		return false, fmt.Sprintf("%s volume is not APFS", fsType)
	}
	if appFS.Flags&mntLocal == 0 || rbFS.Flags&mntLocal == 0 {
		return false, "remote filesystem does not support local APFS cloning"
	}
	if appFS.Flags&mntReadOnly != 0 || rbFS.Flags&mntReadOnly != 0 {
		return false, "volume is mounted read-only"
	}
	return true, "ok"
}

func existingAncestorPath(p string) string {
	cur := filepath.Clean(strings.TrimSpace(p))
	for {
		if cur == "" {
			return ""
		}
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// CheckCoWVolumes verifies (read-only) that appPath and rollbackPath reside on the
// same writable local APFS volume so `/bin/cp -c` uses clonefile(2) instead of
// silently falling back to a full copyfile(2).
func CheckCoWVolumes(appPath, rollbackPath string) (bool, string) {
	var appFS, rbFS syscall.Statfs_t
	if err := statfsFn(filepath.Clean(appPath), &appFS); err != nil {
		return false, "cannot inspect app volume"
	}
	rbProbe := existingAncestorPath(rollbackPath)
	if rbProbe == "" {
		return false, "cannot inspect rollbacks volume"
	}
	if err := statfsFn(rbProbe, &rbFS); err != nil {
		return false, "cannot inspect rollbacks volume"
	}
	return evalCoWVolumeStats(appFS, rbFS)
}

// CheckCoWPathReadiness inspects appDir and rollbacksDir read-only for `macup doctor`.
// Unlike rollbacksDir (which may not exist on a fresh install), a missing appDir is
// NOT walked upward so an unmounted external `/Volumes/...` `--appdir` never reports
// a false-positive APFS OK.
func CheckCoWPathReadiness(appDir, rollbacksDir string) (bool, string) {
	appDir = filepath.Clean(strings.TrimSpace(appDir))
	if appDir == "" || appDir == "." {
		appDir = "/Applications"
	}
	if protectedUserPath(appDir) {
		return false, "application directory is in a protected folder"
	}
	info, err := os.Stat(appDir)
	if err != nil {
		return false, fmt.Sprintf("%s is missing or unmounted", appDir)
	}
	if !info.IsDir() {
		return false, fmt.Sprintf("%s is not a directory", appDir)
	}
	return CheckCoWVolumes(appDir, rollbacksDir)
}

// isSafePathComponent rejects path traversal, separator, leading-dash option, or control characters
// before joining into Cellar/ or appDir or passing to brew/cp/codesign.
func isSafePathComponent(s string) bool {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// isPathInsideDir verifies that path is strictly nested inside baseDir using real symlink-resolved
// paths (rejecting intermediate symlinks, symlinked targets, and sibling prefix collisions).
func isPathInsideDir(path, baseDir string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(baseDir) == "" {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	realBase, err1 := filepath.EvalSymlinks(baseDir)
	realPath, err2 := filepath.EvalSymlinks(path)
	if err1 != nil || err2 != nil {
		return false
	}
	absBase, err1 := filepath.Abs(realBase)
	absPath, err2 := filepath.Abs(realPath)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absPath)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// MarkRollbackActive transitions an intent rollback manifest to "active" after upgrade + verification pass.
func MarkRollbackActive(store *state.Store, rec *state.RollbackRecord) error {
	if store == nil || rec == nil {
		return nil
	}
	rec.Status = "active"
	rec.Error = ""
	if rec.Kind == "cask" && rec.AppDir != "" {
		rec.Installed = bundleVersions(filepath.Join(rec.AppDir, rec.AppName))
	}
	return store.SaveRollback(rec)
}

// IsCaskSafeForCoWBackup verifies (read-only) that appPath is a real (non-symlink),
// user-writable .app bundle living on the same writable local APFS volume as rollbacksDir
// so `/bin/cp -cRp` clones via clonefile(2) with zero disk blocks.
func IsCaskSafeForCoWBackup(appPath, rollbacksDir string) (bool, string) {
	appPath = filepath.Clean(strings.TrimSpace(appPath))
	if !strings.HasSuffix(strings.ToLower(appPath), ".app") {
		return false, "not an .app bundle"
	}
	if protectedUserPath(filepath.Dir(appPath)) {
		return false, "application directory is in a protected folder"
	}
	info, err := os.Lstat(appPath)
	if err != nil {
		return false, "app bundle not found"
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, "app bundle is a symlink (CoW unsafe)"
	}
	if !info.IsDir() {
		return false, "app bundle not found"
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, "could not inspect app ownership"
	}
	if int(st.Uid) != os.Getuid() {
		return false, fmt.Sprintf("app owned by uid %d (requires admin)", st.Uid)
	}
	return CheckCoWVolumes(appPath, rollbacksDir)
}

// BackupCaskCoW creates an instant APFS Copy-on-Write (`/bin/cp -cRp`) snapshot of a pure-.app
// bundle plus its Caskroom/<token> metadata before autonomous upgrade.
func BackupCaskCoW(ctx context.Context, r runner.Runner, store *state.Store, brewPrefix, token, appPath, oldVer, newVer string, retentionDays int, now time.Time) (*state.RollbackRecord, error) {
	if store == nil || r == nil {
		return nil, fmt.Errorf("store and runner are required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if retentionDays < 1 {
		retentionDays = 7
	}
	if !isSafePathComponent(token) {
		return nil, fmt.Errorf("invalid cask token %q", token)
	}
	if ok, reason := IsCaskSafeForCoWBackup(appPath, store.RollbacksDir()); !ok {
		return nil, fmt.Errorf("cask %s %w: %s", token, ErrCoWUnavailable, reason)
	}
	if err := os.MkdirAll(store.RollbacksDir(), 0o700); err != nil {
		return nil, fmt.Errorf("prepare rollbacks dir: %w", err)
	}

	idPrefix := fmt.Sprintf("%s-%s", now.UTC().Format("20060102-150405.000"), strings.ReplaceAll(strings.ToLower(token), "/", "_"))
	backupDir, err := os.MkdirTemp(store.RollbacksDir(), "cow-"+idPrefix+"-*")
	if err != nil {
		return nil, err
	}
	id := strings.TrimPrefix(filepath.Base(backupDir), "cow-")

	appBase := filepath.Base(appPath)
	appDst := filepath.Join(backupDir, appBase)
	bundleID := InspectAppSignature(ctx, nil, appPath).BundleID
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/cp",
		Args:    []string{"-cRp", "--", appPath, appDst},
		Timeout: 30 * time.Second,
	})
	if err := checkDirectoryCopy(res, appDst); err != nil {
		_ = os.RemoveAll(backupDir)
		if res.ExitCode != 0 && !res.TimedOut && !res.Stalled && ctx.Err() == nil && isCloneUnsupportedOutput(res.Output) {
			return nil, fmt.Errorf("APFS CoW clone of %s %w: %v", appBase, ErrCoWUnavailable, err)
		}
		return nil, fmt.Errorf("APFS CoW clone of %s failed: %w", appBase, err)
	}
	if err := checkCaskCopy(ctx, appDst, bundleID); err != nil {
		_ = os.RemoveAll(backupDir)
		return nil, fmt.Errorf("back up %s: %w", appBase, err)
	}

	// An unmanaged app may have no Caskroom entry. If present, it must be backed up too.
	if brewPrefix != "" {
		if err := backupCaskroom(ctx, r, brewPrefix, token, backupDir); err != nil {
			_ = os.RemoveAll(backupDir)
			return nil, fmt.Errorf("back up Caskroom/%s: %w", token, err)
		}
	}

	rec := &state.RollbackRecord{
		ID:             id,
		Timestamp:      now,
		Kind:           "cask",
		Name:           token,
		AppName:        appBase,
		AppDir:         filepath.Dir(appPath),
		OldVer:         oldVer,
		NewVer:         newVer,
		BackupPath:     backupDir,
		BrewPrefix:     brewPrefix,
		BundleIDBefore: bundleID,
		Status:         "intent",
		ExpiresAt:      now.Add(time.Duration(retentionDays) * 24 * time.Hour),
	}
	if err := store.SaveRollback(rec); err != nil {
		_ = os.RemoveAll(backupDir)
		return nil, err
	}
	return rec, nil
}

func backupCaskroom(ctx context.Context, r runner.Runner, brewPrefix, token, backupDir string) error {
	src := filepath.Join(brewPrefix, "Caskroom", token)
	info, err := os.Lstat(src)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("expected a non-symlink directory")
	}
	parent := filepath.Join(backupDir, "Caskroom")
	if err := os.Mkdir(parent, 0o700); err != nil {
		return err
	}
	flag := "-cRp"
	if ok, _ := CheckCoWVolumes(src, parent); !ok {
		flag = "-Rp"
	}
	dst := filepath.Join(parent, token)
	res := r.Run(ctx, runner.CmdSpec{
		Name: "/bin/cp", Args: []string{flag, "--", src, dst},
		Timeout: 15 * time.Second,
	})
	return checkDirectoryCopy(res, dst)
}

// otherAppAt refuses to replace an app that is not the one the copy was taken
// from. A missing or damaged app still needs to be recoverable.
func otherAppAt(ctx context.Context, rec *state.RollbackRecord, copyPath, targetApp string) error {
	info, err := os.Lstat(targetApp)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("refusing to replace a non-directory at %s", rec.AppName)
	}
	expected := rec.BundleIDBefore
	if expected == "" {
		expected = InspectAppSignature(ctx, nil, copyPath).BundleID
	}
	current := InspectAppSignature(ctx, nil, targetApp).BundleID
	if expected != "" && current != "" && !strings.EqualFold(current, expected) && !strings.EqualFold(current, rec.BundleIDAfter) {
		return fmt.Errorf("a different application now occupies %s", rec.AppName)
	}
	return nil
}

func checkCaskCopy(ctx context.Context, path, bundleID string) error {
	if !IsAppBundleIntact(path) {
		return errors.New("incomplete app bundle")
	}
	if bundleID != "" && InspectAppSignature(ctx, nil, path).BundleID != bundleID {
		return errors.New("app bundle identifier changed")
	}
	return nil
}

// RunningRefusal is why a cask cannot be restored while its app is open. The
// preview and the restore both ask it.
func RunningRefusal(ctx context.Context, r runner.Runner, rec *state.RollbackRecord, force bool) error {
	if force || r == nil || rec.Kind != "cask" {
		return nil
	}
	running, err := checkCaskRunning(ctx, r, rec.AppName)
	if running {
		return fmt.Errorf("%s is currently running; quit it before rolling back", rec.AppName)
	}
	return err
}

// RollbackCask atomically restores a pure-.app bundle and its Caskroom metadata from an APFS
// CoW backup, refusing if the app is currently running (unless forceIfRunning is true), and
// refreshes LaunchServices via `lsregister -f`.
func RollbackCask(ctx context.Context, r runner.Runner, store *state.Store, brewPrefix, appDir string, rec *state.RollbackRecord, forceIfRunning bool) error {
	if store == nil || rec == nil {
		return fmt.Errorf("rollback record is nil")
	}
	if rec.Kind != "cask" {
		return fmt.Errorf("expected cask rollback record, got %q", rec.Kind)
	}
	if !isSafePathComponent(rec.Name) || !isSafePathComponent(rec.AppName) || !strings.HasSuffix(strings.ToLower(rec.AppName), ".app") {
		return fmt.Errorf("invalid cask rollback path component (%q / %q)", rec.Name, rec.AppName)
	}
	if rec.BackupPath == "" || !isPathInsideDir(rec.BackupPath, store.RollbacksDir()) {
		return fmt.Errorf("cask rollback %s has invalid or out-of-bounds backup path", rec.Name)
	}
	backupApp := filepath.Join(rec.BackupPath, rec.AppName)
	if info, err := os.Lstat(backupApp); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("CoW backup missing or invalid: %s", backupApp)
	}

	checkClosed := func() error { return RunningRefusal(ctx, r, rec, forceIfRunning) }
	if err := checkClosed(); err != nil {
		return err
	}

	if appDir == "" {
		if cand := strings.TrimSpace(rec.AppDir); cand != "" && filepath.IsAbs(cand) {
			appDir = filepath.Clean(cand)
		} else {
			appDir = "/Applications"
		}
	}
	absAppDir, err := filepath.Abs(appDir)
	if err != nil {
		return err
	}
	if protectedUserPath(absAppDir) {
		return errors.New("cannot restore an app in a protected folder")
	}
	targetApp := filepath.Join(absAppDir, rec.AppName)
	if err := restoreCaskFiles(ctx, r, brewPrefix, rec, targetApp, checkClosed); err != nil {
		// A refusal or failure that leaves the app usable records nothing. A
		// damaged app must keep this copy until a check or a rollback.
		if !IsAppBundleIntact(targetApp) {
			rec.Status, rec.Error = "failed", err.Error()
			_ = store.SaveRollback(rec)
		}
		return err
	}

	// Best-effort LaunchServices registration refresh so Finder/Spotlight sees restored version cleanly.
	RefreshLaunchServices(ctx, r, targetApp)

	rec.Status = "rolled_back"
	rec.Error = ""
	if rec.NewReceipt {
		rec.Error = removeAdoptionReceipt(brewPrefix, rec)
	}
	return store.SaveRollback(rec)
}

// Stage every replacement before moving either live directory. Keep the displaced
// originals until both swaps commit so a failed second swap can undo the first.
func restoreCaskFiles(ctx context.Context, r runner.Runner, brewPrefix string, rec *state.RollbackRecord, targetApp string, checkClosed func() error) (err error) {
	type replacement struct {
		source, target, staged, previous string
		displaced, installed             bool
	}
	paths := []*replacement{{source: filepath.Join(rec.BackupPath, rec.AppName), target: targetApp}}
	metadata := filepath.Join(rec.BackupPath, "Caskroom", rec.Name)
	if parent, statErr := os.Lstat(filepath.Dir(metadata)); statErr == nil {
		if brewPrefix == "" || !parent.IsDir() {
			return fmt.Errorf("invalid Caskroom restore paths for %s", rec.Name)
		}
		if info, err := os.Lstat(metadata); err != nil || !info.IsDir() {
			return fmt.Errorf("missing or invalid Caskroom backup for %s", rec.Name)
		}
		paths = append(paths, &replacement{source: metadata, target: filepath.Join(brewPrefix, "Caskroom", rec.Name)})
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("inspect Caskroom backup: %w", statErr)
	}

	stamp := time.Now().UnixNano()
	for _, p := range paths {
		dir, name := filepath.Split(p.target)
		p.staged = filepath.Join(dir, fmt.Sprintf(".%s.macup-restore-%d", name, stamp))
		p.previous = filepath.Join(dir, fmt.Sprintf(".%s.macup-broken-%d", name, stamp))
		if r == nil {
			err = os.Rename(p.source, p.staged)
		} else {
			err = copyDirForRestore(ctx, r, p.source, p.staged, dir)
		}
		if err != nil {
			return fmt.Errorf("restore %s: %w", name, err)
		}
		// Defers unwind in reverse order. With no runner, the staged directory
		// is the original backup, so move it back instead of discarding it.
		defer func() {
			if err == nil {
				if p.displaced {
					_ = os.RemoveAll(p.previous)
				}
				return
			}
			if p.installed {
				if moveErr := renameFn(p.target, p.staged); moveErr != nil {
					err = errors.Join(err, fmt.Errorf("undo restore of %s: %w", p.target, moveErr))
					return
				}
			}
			if p.displaced {
				err = errors.Join(err, renameFn(p.previous, p.target))
			}
			if r == nil {
				err = errors.Join(err, os.Rename(p.staged, p.source))
			} else {
				err = errors.Join(err, os.RemoveAll(p.staged))
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkCaskCopy(ctx, paths[0].staged, rec.BundleIDBefore); err != nil {
		return fmt.Errorf("restore %s: %w", rec.AppName, err)
	}
	if err := checkClosed(); err != nil {
		return err
	}
	// An old snapshot can outlive the original installation. Check the live
	// identity after staging, even when --force bypasses the running-app check.
	if err := otherAppAt(ctx, rec, paths[0].staged, targetApp); err != nil {
		return err
	}
	for _, p := range paths {
		if _, statErr := os.Lstat(p.target); statErr == nil {
			if err := renameFn(p.target, p.previous); err != nil {
				return fmt.Errorf("stage existing %s: %w", p.target, err)
			}
			p.displaced = true
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
		if err := renameFn(p.staged, p.target); err != nil {
			return fmt.Errorf("swap restored %s: %w", p.target, err)
		}
		p.installed = true
	}
	return nil
}

func isCloneUnsupportedOutput(out string) bool {
	low := strings.ToLower(out)
	for _, nonStructural := range []string{
		"no space left on device",
		"enospc",
		"disk quota",
		"edquot",
		"permission denied",
		"eacces",
		"operation not permitted",
		"eperm",
		"input/output error",
		"timed out",
	} {
		if strings.Contains(low, nonStructural) {
			return false
		}
	}
	return strings.Contains(low, "operation not supported") ||
		strings.Contains(low, "not supported") ||
		strings.Contains(low, "enotsup") ||
		strings.Contains(low, "cross-device") ||
		strings.Contains(low, "exdev")
}

// A child can exit successfully after receiving a timeout or stall signal.
func checkDirectoryCopy(res runner.Result, dst string) error {
	if res.TimedOut {
		return errors.New("cp timed out")
	}
	if res.Stalled {
		return errors.New("cp stalled")
	}
	if res.ExitCode != 0 || res.Err != nil {
		if msg := firstLineShort(res.Output); msg != "" {
			return errors.New(msg)
		}
		if res.Err != nil {
			return res.Err
		}
		return fmt.Errorf("cp exited %d", res.ExitCode)
	}
	if info, err := os.Lstat(dst); err != nil || !info.IsDir() {
		return errors.New("cp did not create a directory")
	}
	return nil
}

func copyDirForRestore(ctx context.Context, r runner.Runner, src, dst, dstParent string) error {
	if ok, _ := CheckCoWVolumes(src, dstParent); ok {
		res := r.Run(ctx, runner.CmdSpec{
			Name:    "/bin/cp",
			Args:    []string{"-cRp", "--", src, dst},
			Timeout: 30 * time.Second,
		})
		err := checkDirectoryCopy(res, dst)
		if err == nil {
			return nil
		}
		if cleanupErr := os.RemoveAll(dst); cleanupErr != nil {
			return errors.Join(err, cleanupErr)
		}
		if ctx.Err() != nil || strings.Contains(strings.ToLower(res.Output), "no space left on device") {
			return err
		}
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/cp",
		Args:    []string{"-Rp", "--", src, dst},
		Timeout: 120 * time.Second,
	})
	if err := checkDirectoryCopy(res, dst); err != nil {
		return errors.Join(err, os.RemoveAll(dst))
	}
	return nil
}
