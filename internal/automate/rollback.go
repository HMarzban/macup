package automate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const lsRegisterBin = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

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
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}

// CaptureFormulaIntent records a formula's pre-upgrade Cellar version and link state into an
// atomic intent manifest BEFORE running `brew upgrade --formula` (with HOMEBREW_NO_INSTALL_CLEANUP=1).
func CaptureFormulaIntent(store *state.Store, brewPrefix, name, newVer string, retentionDays int, now time.Time) (*state.RollbackRecord, error) {
	if store == nil || brewPrefix == "" || !isSafePathComponent(name) || (newVer != "" && !isSafePathComponent(newVer)) {
		return nil, fmt.Errorf("invalid formula intent arguments")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if retentionDays < 1 {
		retentionDays = 7
	}

	oldVer := DetectCurrentFormulaVersion(brewPrefix, name)
	if !isSafePathComponent(oldVer) {
		return nil, fmt.Errorf("could not detect valid installed Cellar version for %s", name)
	}
	wasLinked := isFormulaLinked(brewPrefix, name)
	rec := &state.RollbackRecord{
		Timestamp: now,
		Kind:      "formula",
		Name:      name,
		OldVer:    oldVer,
		NewVer:    newVer,
		WasLinked: wasLinked,
		KegOnly:   !wasLinked,
		Status:    "intent",
		ExpiresAt: now.Add(time.Duration(retentionDays) * 24 * time.Hour),
	}
	if err := store.SaveRollback(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// DetectCurrentFormulaVersion reads `/opt/homebrew/opt/<name>` symlink (zero subprocesses),
// falling back to the most recently modified directory inside Cellar/<name>/.
func DetectCurrentFormulaVersion(brewPrefix, name string) string {
	optLink := filepath.Join(brewPrefix, "opt", name)
	if target, err := os.Readlink(optLink); err == nil && target != "" {
		return filepath.Base(filepath.Clean(target))
	}
	rack := filepath.Join(brewPrefix, "Cellar", name)
	entries, err := os.ReadDir(rack)
	if err != nil {
		return ""
	}
	type verEntry struct {
		name string
		mod  time.Time
	}
	var vers []verEntry
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if info, ierr := e.Info(); ierr == nil {
			vers = append(vers, verEntry{name: e.Name(), mod: info.ModTime()})
		}
	}
	sort.Slice(vers, func(i, j int) bool { return vers[i].mod.After(vers[j].mod) })
	if len(vers) > 0 {
		return vers[0].name
	}
	return ""
}

func isFormulaLinked(brewPrefix, name string) bool {
	linkRec := filepath.Join(brewPrefix, "var", "homebrew", "linked", name)
	_, err := os.Lstat(linkRec)
	return err == nil
}

// MarkRollbackActive transitions an intent rollback manifest to "active" after upgrade + verification pass.
func MarkRollbackActive(store *state.Store, rec *state.RollbackRecord) error {
	if store == nil || rec == nil {
		return nil
	}
	rec.Status = "active"
	rec.Error = ""
	return store.SaveRollback(rec)
}

// RollbackFormula performs a 100% offline Homebrew 7 Cellar rollback.
// Because Homebrew 7 removed `brew switch` and `brew link <formula>` ALWAYS selects `latest_kegs`,
// this procedure:
//  1. Verifies Cellar/<name>/<oldVer> still exists on disk
//  2. Runs `brew unlink <name>`
//  3. Moves broken Cellar/<name>/<newVer> into rollbacks/quarantined-kegs/<name>/<newVer>
//  4. If originally linked: runs `brew link --overwrite <name>` (links oldVer offline)
//     If keg-only: atomically relinks <brewPrefix>/opt/<name> -> ../Cellar/<name>/<oldVer>
//  5. Optionally runs `brew pin <name>` so subsequent upgrades don't reinstall the broken version
func RollbackFormula(ctx context.Context, r runner.Runner, store *state.Store, brewPrefix, brewBin string, rec *state.RollbackRecord, pinAfter bool) error {
	if store == nil || rec == nil {
		return fmt.Errorf("rollback record is nil")
	}
	if rec.Kind != "formula" {
		return fmt.Errorf("expected formula rollback record, got %q", rec.Kind)
	}
	if !isSafePathComponent(rec.Name) || !isSafePathComponent(rec.OldVer) || (rec.NewVer != "" && !isSafePathComponent(rec.NewVer)) {
		return fmt.Errorf("invalid rollback path component in manifest (%q, %q -> %q)", rec.Name, rec.OldVer, rec.NewVer)
	}
	oldKeg := filepath.Join(brewPrefix, "Cellar", rec.Name, rec.OldVer)
	if info, err := os.Lstat(oldKeg); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("prior keg %s no longer exists in Cellar (may have been pruned)", oldKeg)
	}

	if r != nil && brewBin != "" && rec.WasLinked && !rec.KegOnly {
		_ = r.Run(ctx, runner.CmdSpec{
			Name:    brewBin,
			Args:    []string{"unlink", "--", rec.Name},
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 30 * time.Second,
		})
	}

	// Move broken new keg out of Cellar so oldVer becomes the sole/latest keg for `brew link`.
	var movedNewKegSrc, movedNewKegDst string
	if rec.NewVer != "" && rec.NewVer != rec.OldVer {
		newKeg := filepath.Join(brewPrefix, "Cellar", rec.Name, rec.NewVer)
		if info, err := os.Lstat(newKeg); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			qDst := filepath.Join(store.RollbacksDir(), "quarantined-kegs", rec.Name, rec.NewVer)
			if err := os.MkdirAll(filepath.Dir(qDst), 0o700); err != nil {
				return fmt.Errorf("prepare quarantine keg dir: %w", err)
			}
			_ = os.RemoveAll(qDst)
			if err := moveDirCrossFS(ctx, r, newKeg, qDst); err != nil {
				return fmt.Errorf("quarantine broken keg %s: %w", newKeg, err)
			}
			movedNewKegSrc = newKeg
			movedNewKegDst = qDst
		}
	}

	if rec.WasLinked && !rec.KegOnly {
		if r == nil || brewBin == "" {
			if movedNewKegDst != "" {
				_ = moveDirCrossFS(ctx, r, movedNewKegDst, movedNewKegSrc)
			}
			return fmt.Errorf("Homebrew runner required to relink %s", rec.Name)
		}
		res := r.Run(ctx, runner.CmdSpec{
			Name:    brewBin,
			Args:    []string{"link", "--overwrite", "--", rec.Name},
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 30 * time.Second,
		})
		if res.ExitCode != 0 {
			if movedNewKegDst != "" {
				_ = moveDirCrossFS(ctx, r, movedNewKegDst, movedNewKegSrc)
			}
			rec.Status = "failed"
			rec.Error = firstLineShort(res.Output)
			_ = store.SaveRollback(rec)
			return fmt.Errorf("brew link --overwrite %s failed: %s", rec.Name, firstLineShort(res.Output))
		}
	} else {
		// Keg-only formula: atomically update <brewPrefix>/opt/<name> -> ../Cellar/<name>/<oldVer>.
		if err := atomicRelinkOpt(brewPrefix, rec.Name, rec.OldVer); err != nil {
			if movedNewKegDst != "" {
				_ = moveDirCrossFS(ctx, r, movedNewKegDst, movedNewKegSrc)
			}
			rec.Status = "failed"
			rec.Error = err.Error()
			_ = store.SaveRollback(rec)
			return err
		}
	}

	if pinAfter && r != nil && brewBin != "" {
		_ = r.Run(ctx, runner.CmdSpec{
			Name:    brewBin,
			Args:    []string{"pin", "--", rec.Name},
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 15 * time.Second,
		})
	}

	rec.Status = "rolled_back"
	rec.Error = ""
	return store.SaveRollback(rec)
}

func atomicRelinkOpt(brewPrefix, name, ver string) error {
	optDir := filepath.Join(brewPrefix, "opt")
	if err := os.MkdirAll(optDir, 0o755); err != nil {
		return err
	}
	target := filepath.Join("..", "Cellar", name, ver)
	tmpLink := filepath.Join(optDir, fmt.Sprintf(".%s.macup-relink-%d", name, time.Now().UnixNano()))
	_ = os.Remove(tmpLink)
	if err := os.Symlink(target, tmpLink); err != nil {
		return fmt.Errorf("create opt symlink for %s: %w", name, err)
	}
	finalLink := filepath.Join(optDir, name)
	if err := os.Rename(tmpLink, finalLink); err != nil {
		_ = os.Remove(tmpLink)
		return fmt.Errorf("atomic swap opt symlink for %s: %w", name, err)
	}
	return nil
}

// ParseHomebrewCaskAppDir extracts an explicit --appdir value from HOMEBREW_CASK_OPTS,
// properly honoring single- and double-quoted paths containing spaces.
func ParseHomebrewCaskAppDir(caskOpts string) string {
	fields := splitShellWords(caskOpts)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if v, ok := strings.CutPrefix(f, "--appdir="); ok {
			return expandHomePath(strings.Trim(v, `"'`))
		}
		if f == "--appdir" && i+1 < len(fields) {
			return expandHomePath(strings.Trim(fields[i+1], `"'`))
		}
	}
	return ""
}

func splitShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inTok := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inTok = true
		case r == ' ' || r == '\t' || r == '\n':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}

func expandHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// ResolveCaskAppPath finds the actual installation directory and path for a cask's .app bundle
// across explicit appDir, HOMEBREW_CASK_OPTS --appdir, /Applications, and ~/Applications.
func ResolveCaskAppPath(appName, explicitAppDir string) (appDir, appPath string) {
	appName = strings.TrimSpace(appName)
	if !isSafePathComponent(appName) {
		return "", ""
	}
	var dirs []string
	addDir := func(d string) {
		d = expandHomePath(d)
		if d == "" {
			return
		}
		for _, ex := range dirs {
			if ex == d {
				return
			}
		}
		dirs = append(dirs, d)
	}
	addDir(explicitAppDir)
	addDir(ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")))
	addDir("/Applications")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addDir(filepath.Join(home, "Applications"))
	}
	for _, d := range dirs {
		cand := filepath.Join(d, appName)
		if info, err := os.Lstat(cand); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			return d, cand
		}
	}
	if len(dirs) > 0 {
		return dirs[0], filepath.Join(dirs[0], appName)
	}
	return "/Applications", filepath.Join("/Applications", appName)
}

// IsCaskSafeForCoWBackup verifies that appPath is a real (non-symlink), user-writable .app bundle
// living on the same filesystem (APFS volume) as rollbacksDir so `/bin/cp -cRp` clones with zero disk blocks.
func IsCaskSafeForCoWBackup(appPath, rollbacksDir string) (bool, string) {
	if !strings.HasSuffix(strings.ToLower(appPath), ".app") {
		return false, "not an .app bundle"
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
	if err := os.MkdirAll(rollbacksDir, 0o700); err != nil {
		return false, "cannot access rollbacks directory"
	}
	var appFS, rbFS syscall.Statfs_t
	if err := syscall.Statfs(appPath, &appFS); err != nil {
		return false, "statfs failed on app"
	}
	if err := syscall.Statfs(rollbacksDir, &rbFS); err != nil {
		return false, "statfs failed on rollbacks dir"
	}
	if appFS.Fsid != rbFS.Fsid {
		return false, "app and rollbacks live on different volumes (CoW unavailable)"
	}
	return true, "ok"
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
		return nil, fmt.Errorf("cask %s not eligible for CoW backup: %s", token, reason)
	}

	id := fmt.Sprintf("%s-%s", now.UTC().Format("20060102-150405.000"), strings.ReplaceAll(strings.ToLower(token), "/", "_"))
	backupDir, err := os.MkdirTemp(store.RollbacksDir(), "cow-"+id+"-*")
	if err != nil {
		return nil, err
	}

	appBase := filepath.Base(appPath)
	appDst := filepath.Join(backupDir, appBase)
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/cp",
		Args:    []string{"-cRp", "--", appPath, appDst},
		Timeout: 30 * time.Second,
	})
	if res.ExitCode != 0 {
		_ = os.RemoveAll(backupDir)
		return nil, fmt.Errorf("APFS CoW clone of %s failed: %s", appBase, firstLineShort(res.Output))
	}

	// Clone Caskroom/<token> alongside the .app so Homebrew metadata stays consistent on restore.
	caskroomSrc := filepath.Join(brewPrefix, "Caskroom", token)
	if info, err := os.Lstat(caskroomSrc); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
		crParent := filepath.Join(backupDir, "Caskroom")
		if err := os.MkdirAll(crParent, 0o700); err == nil {
			crRes := r.Run(ctx, runner.CmdSpec{
				Name:    "/bin/cp",
				Args:    []string{"-cRp", "--", caskroomSrc, filepath.Join(crParent, token)},
				Timeout: 15 * time.Second,
			})
			if crRes.ExitCode != 0 {
				_ = os.RemoveAll(crParent)
			}
		}
	}

	rec := &state.RollbackRecord{
		ID:         id,
		Timestamp:  now,
		Kind:       "cask",
		Name:       token,
		AppName:    appBase,
		AppDir:     filepath.Dir(appPath),
		OldVer:     oldVer,
		NewVer:     newVer,
		BackupPath: backupDir,
		Status:     "intent",
		ExpiresAt:  now.Add(time.Duration(retentionDays) * 24 * time.Hour),
	}
	if err := store.SaveRollback(rec); err != nil {
		_ = os.RemoveAll(backupDir)
		return nil, err
	}
	return rec, nil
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

	if !forceIfRunning && r != nil {
		ps := r.Run(ctx, runner.CmdSpec{Name: "/bin/ps", Args: []string{"-axo", "comm="}, Timeout: 3 * time.Second})
		running := ParseRunningAppNames(ps.Output)
		if running[strings.ToLower(rec.AppName)] {
			return fmt.Errorf("%s is currently running; quit it before rolling back", rec.AppName)
		}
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
	targetApp := filepath.Join(absAppDir, rec.AppName)
	stageBroken := filepath.Join(absAppDir, fmt.Sprintf(".%s.macup-broken-%d", rec.AppName, time.Now().UnixNano()))

	hadExisting := false
	if _, err := os.Lstat(targetApp); err == nil {
		if err := os.Rename(targetApp, stageBroken); err != nil {
			return fmt.Errorf("stage existing %s: %w", targetApp, err)
		}
		hadExisting = true
	}

	// Copy backup back via CoW (preserving backup until swap succeeds), or rename if same dir.
	var restoreErr error
	if r != nil {
		cpRes := r.Run(ctx, runner.CmdSpec{
			Name:    "/bin/cp",
			Args:    []string{"-cRp", "--", backupApp, targetApp},
			Timeout: 30 * time.Second,
		})
		if cpRes.ExitCode != 0 {
			restoreErr = fmt.Errorf("restore %s: %s", rec.AppName, firstLineShort(cpRes.Output))
		}
	} else {
		restoreErr = os.Rename(backupApp, targetApp)
	}

	if restoreErr != nil {
		if hadExisting {
			_ = os.Rename(stageBroken, targetApp)
		}
		rec.Status = "failed"
		rec.Error = restoreErr.Error()
		_ = store.SaveRollback(rec)
		return restoreErr
	}
	if hadExisting {
		_ = os.RemoveAll(stageBroken)
	}

	// Restore Caskroom/<token> metadata if captured.
	backupCR := filepath.Join(rec.BackupPath, "Caskroom", rec.Name)
	if info, err := os.Lstat(backupCR); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() && brewPrefix != "" {
		dstCR := filepath.Join(brewPrefix, "Caskroom", rec.Name)
		stageCR := dstCR + fmt.Sprintf(".macup-broken-%d", time.Now().UnixNano())
		hadCR := false
		canRestoreCR := true
		if _, err := os.Lstat(dstCR); err == nil {
			if os.Rename(dstCR, stageCR) == nil {
				hadCR = true
			} else {
				canRestoreCR = false
			}
		}
		if canRestoreCR {
			var crErr error
			if r != nil {
				res := r.Run(ctx, runner.CmdSpec{Name: "/bin/cp", Args: []string{"-cRp", "--", backupCR, dstCR}, Timeout: 15 * time.Second})
				if res.ExitCode != 0 {
					crErr = errors.New(firstLineShort(res.Output))
				}
			} else {
				crErr = os.Rename(backupCR, dstCR)
			}
			if crErr != nil && hadCR {
				_ = os.Rename(stageCR, dstCR)
			} else if hadCR {
				_ = os.RemoveAll(stageCR)
			}
		}
	}

	// Best-effort LaunchServices registration refresh so Finder/Spotlight sees restored version cleanly.
	if r != nil && filepath.IsAbs(targetApp) {
		if _, err := os.Stat(lsRegisterBin); err == nil {
			_ = r.Run(ctx, runner.CmdSpec{
				Name:    lsRegisterBin,
				Args:    []string{"-f", targetApp},
				Timeout: 5 * time.Second,
			})
		}
	}

	rec.Status = "rolled_back"
	rec.Error = ""
	return store.SaveRollback(rec)
}

func moveDirCrossFS(ctx context.Context, r runner.Runner, src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if r != nil {
		res := r.Run(ctx, runner.CmdSpec{Name: "/bin/cp", Args: []string{"-cRp", "--", src, dst}, Timeout: 30 * time.Second})
		if res.ExitCode != 0 {
			return fmt.Errorf("cp fallback failed: %s", firstLineShort(res.Output))
		}
		return os.RemoveAll(src)
	}
	return fmt.Errorf("cross-volume move failed for %s", src)
}

// HealStaleBrewLocks safely removes orphan Homebrew lock files ONLY after probing kernel
// flock(LOCK_EX|LOCK_NB) and verifying inode identity + minimum age (default 30m).
// Never deletes a lock held by an active Homebrew process or follows symlinks!
func HealStaleBrewLocks(brewPrefix string, minAge time.Duration, now time.Time) []string {
	if brewPrefix == "" {
		return nil
	}
	if minAge <= 0 {
		minAge = 30 * time.Minute
	}
	if now.IsZero() {
		now = time.Now()
	}
	locksDir := filepath.Join(brewPrefix, "var", "homebrew", "locks")
	entries, err := os.ReadDir(locksDir)
	if err != nil {
		return nil
	}
	var healed []string
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".lock") {
			continue
		}
		full := filepath.Join(locksDir, e.Name())
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < minAge {
			continue
		}
		f, err := os.OpenFile(full, os.O_RDWR|syscall.O_NOFOLLOW, 0)
		if err != nil {
			continue
		}
		// Non-blocking exclusive flock: EWOULDBLOCK means a live brew process holds this lock!
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			continue
		}
		// Confirm inode still matches the directory entry before unlinking (prevents Homebrew's 9-step race).
		if fdInfo, ferr := f.Stat(); ferr == nil {
			if pathInfo, perr := os.Lstat(full); perr == nil && os.SameFile(fdInfo, pathInfo) {
				if os.Remove(full) == nil {
					healed = append(healed, e.Name())
				}
			}
		}
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
	return healed
}
