package automate

import (
	"context"
	"encoding/json"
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
// across explicit appDir, HOMEBREW_CASK_OPTS --appdir, /Applications, and ~/Applications
// (including depth-2 non-symlink subdirectories such as /Applications/Utilities/).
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
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(strings.ToLower(e.Name()), ".app") {
				continue
			}
			subDir := filepath.Join(d, e.Name())
			subCand := filepath.Join(subDir, appName)
			if info, serr := os.Lstat(subCand); serr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
				return subDir, subCand
			}
		}
	}
	if len(dirs) > 0 {
		return dirs[0], filepath.Join(dirs[0], appName)
	}
	return "/Applications", filepath.Join("/Applications", appName)
}

// ResolveInstalledCaskPath resolves an installed Homebrew cask's actual on-disk .app bundle
// using Homebrew's authoritative Caskroom symlink and `.metadata/config.json` (`explicit.appdir` /
// `default.appdir`) before falling back to ResolveCaskAppPath.
func ResolveInstalledCaskPath(brewPrefix, token, appName, explicitAppDir string) (appDir, appPath string) {
	if brewPrefix != "" && isSafePathComponent(token) && isSafePathComponent(appName) {
		caskRoot := filepath.Join(brewPrefix, "Caskroom", token)
		// 1. Authoritative Caskroom/<token>/<ver>/<appName> symlink -> actual .app path.
		if matches, _ := filepath.Glob(filepath.Join(caskRoot, "*", appName)); len(matches) > 0 {
			for _, m := range matches {
				if target, err := os.Readlink(m); err == nil && target != "" {
					if !filepath.IsAbs(target) {
						target = filepath.Clean(filepath.Join(filepath.Dir(m), target))
					} else {
						target = filepath.Clean(target)
					}
					if info, serr := os.Lstat(target); serr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
						return filepath.Dir(target), target
					}
				}
			}
		}
		// 2. Per-cask persisted appdir in Caskroom/<token>/.metadata/config.json.
		if explicitAppDir == "" {
			if cfgDir := readCaskMetadataAppDir(filepath.Join(caskRoot, ".metadata", "config.json")); cfgDir != "" {
				explicitAppDir = cfgDir
			}
		}
	}
	return ResolveCaskAppPath(appName, explicitAppDir)
}

func readCaskMetadataAppDir(configPath string) string {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	var parsed struct {
		Explicit map[string]string `json:"explicit"`
		Default  map[string]string `json:"default"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	if v := strings.TrimSpace(parsed.Explicit["appdir"]); v != "" {
		return expandHomePath(v)
	}
	if v := strings.TrimSpace(parsed.Default["appdir"]); v != "" {
		return expandHomePath(v)
	}
	return ""
}

// RefreshLaunchServices re-registers an updated or restored .app bundle with macOS
// LaunchServices (`lsregister -f`) so Finder, Spotlight, and open(1) see the new bundle cleanly.
func RefreshLaunchServices(ctx context.Context, r runner.Runner, appPath string) {
	appPath = filepath.Clean(strings.TrimSpace(appPath))
	if r == nil || !filepath.IsAbs(appPath) || strings.HasPrefix(appPath, "-") || !strings.HasSuffix(strings.ToLower(appPath), ".app") {
		return
	}
	info, err := os.Lstat(appPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return
	}
	if _, err := os.Stat(lsRegisterBin); err != nil {
		return
	}
	_ = r.Run(ctx, runner.CmdSpec{
		Name:    lsRegisterBin,
		Args:    []string{"-f", appPath},
		Timeout: 5 * time.Second,
	})
}

// IsCaskSafeForCoWBackup verifies (read-only) that appPath is a real (non-symlink),
// user-writable .app bundle living on the same writable local APFS volume as rollbacksDir
// so `/bin/cp -cRp` clones via clonefile(2) with zero disk blocks.
func IsCaskSafeForCoWBackup(appPath, rollbacksDir string) (bool, string) {
	appPath = filepath.Clean(strings.TrimSpace(appPath))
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
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/cp",
		Args:    []string{"-cRp", "--", appPath, appDst},
		Timeout: 30 * time.Second,
	})
	if res.ExitCode != 0 {
		_ = os.RemoveAll(backupDir)
		msg := firstLineShort(res.Output)
		if msg == "" {
			if res.TimedOut {
				msg = "timed out"
			} else {
				msg = fmt.Sprintf("exit %d", res.ExitCode)
			}
		}
		if isCloneUnsupportedOutput(res.Output) {
			return nil, fmt.Errorf("APFS CoW clone of %s %w: %s", appBase, ErrCoWUnavailable, msg)
		}
		return nil, fmt.Errorf("APFS CoW clone of %s failed: %s", appBase, msg)
	}

	// Clone or copy Caskroom/<token> alongside the .app so Homebrew metadata stays consistent on restore.
	caskroomSrc := filepath.Join(brewPrefix, "Caskroom", token)
	if info, err := os.Lstat(caskroomSrc); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
		crParent := filepath.Join(backupDir, "Caskroom")
		if err := os.MkdirAll(crParent, 0o700); err == nil {
			cpFlag := "-cRp"
			if ok, _ := CheckCoWVolumes(caskroomSrc, crParent); !ok {
				cpFlag = "-Rp"
			}
			crRes := r.Run(ctx, runner.CmdSpec{
				Name:    "/bin/cp",
				Args:    []string{cpFlag, "--", caskroomSrc, filepath.Join(crParent, token)},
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
	stamp := time.Now().UnixNano()
	stageRestore := filepath.Join(absAppDir, fmt.Sprintf(".%s.macup-restore-%d", rec.AppName, stamp))
	stageBroken := filepath.Join(absAppDir, fmt.Sprintf(".%s.macup-broken-%d", rec.AppName, stamp))

	// Materialize the restored bundle into a hidden sibling FIRST so any copy failure
	// leaves targetApp untouched (prevents ENOTEMPTY partial-directory recovery bugs).
	var restoreErr error
	if r != nil {
		restoreErr = copyDirForRestore(ctx, r, backupApp, stageRestore, absAppDir)
	} else {
		restoreErr = os.Rename(backupApp, stageRestore)
	}
	if restoreErr != nil {
		_ = os.RemoveAll(stageRestore)
		rec.Status = "failed"
		rec.Error = restoreErr.Error()
		_ = store.SaveRollback(rec)
		return fmt.Errorf("restore %s: %w", rec.AppName, restoreErr)
	}

	hadExisting := false
	if _, err := os.Lstat(targetApp); err == nil {
		if err := renameFn(targetApp, stageBroken); err != nil {
			if r == nil {
				_ = renameFn(stageRestore, backupApp)
			} else {
				_ = os.RemoveAll(stageRestore)
			}
			return fmt.Errorf("stage existing %s: %w", targetApp, err)
		}
		hadExisting = true
	}
	if err := renameFn(stageRestore, targetApp); err != nil {
		if hadExisting {
			_ = renameFn(stageBroken, targetApp)
		}
		if r == nil {
			_ = renameFn(stageRestore, backupApp)
		} else {
			_ = os.RemoveAll(stageRestore)
		}
		rec.Status = "failed"
		rec.Error = err.Error()
		_ = store.SaveRollback(rec)
		return fmt.Errorf("swap restored %s: %w", rec.AppName, err)
	}
	if hadExisting {
		_ = os.RemoveAll(stageBroken)
	}

	// Restore Caskroom/<token> metadata if captured (stage-first to avoid partial overwrites).
	backupCR := filepath.Join(rec.BackupPath, "Caskroom", rec.Name)
	if info, err := os.Lstat(backupCR); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() && brewPrefix != "" {
		crBase := filepath.Join(brewPrefix, "Caskroom")
		dstCR := filepath.Join(crBase, rec.Name)
		stageCRRestore := filepath.Join(crBase, fmt.Sprintf(".%s.macup-restore-%d", rec.Name, stamp))
		stageCRBroken := filepath.Join(crBase, fmt.Sprintf(".%s.macup-broken-%d", rec.Name, stamp))
		var crErr error
		if r != nil {
			crErr = copyDirForRestore(ctx, r, backupCR, stageCRRestore, crBase)
		} else {
			crErr = os.Rename(backupCR, stageCRRestore)
		}
		if crErr != nil {
			_ = os.RemoveAll(stageCRRestore)
		} else {
			hadCR := false
			canSwap := true
			if _, err := os.Lstat(dstCR); err == nil {
				if os.Rename(dstCR, stageCRBroken) == nil {
					hadCR = true
				} else {
					canSwap = false
				}
			}
			if !canSwap {
				if r == nil {
					_ = os.Rename(stageCRRestore, backupCR)
				} else {
					_ = os.RemoveAll(stageCRRestore)
				}
			} else if err := os.Rename(stageCRRestore, dstCR); err != nil {
				if hadCR {
					_ = os.Rename(stageCRBroken, dstCR)
				}
				if r == nil {
					_ = os.Rename(stageCRRestore, backupCR)
				} else {
					_ = os.RemoveAll(stageCRRestore)
				}
			} else if hadCR {
				_ = os.RemoveAll(stageCRBroken)
			}
		}
	}

	// Best-effort LaunchServices registration refresh so Finder/Spotlight sees restored version cleanly.
	RefreshLaunchServices(ctx, r, targetApp)

	rec.Status = "rolled_back"
	rec.Error = ""
	return store.SaveRollback(rec)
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

func formatCPFailure(res runner.Result) error {
	if msg := firstLineShort(res.Output); msg != "" {
		return errors.New(msg)
	}
	if res.TimedOut {
		return errors.New("cp timed out")
	}
	if res.Err != nil {
		return res.Err
	}
	return fmt.Errorf("cp exited %d", res.ExitCode)
}

func copyDirForRestore(ctx context.Context, r runner.Runner, src, dst, dstParent string) error {
	if ok, _ := CheckCoWVolumes(src, dstParent); ok {
		res := r.Run(ctx, runner.CmdSpec{
			Name:    "/bin/cp",
			Args:    []string{"-cRp", "--", src, dst},
			Timeout: 30 * time.Second,
		})
		if res.ExitCode == 0 {
			return nil
		}
		_ = os.RemoveAll(dst)
		if ctx.Err() != nil || strings.Contains(strings.ToLower(res.Output), "no space left on device") {
			return formatCPFailure(res)
		}
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/cp",
		Args:    []string{"-Rp", "--", src, dst},
		Timeout: 120 * time.Second,
	})
	if res.ExitCode != 0 {
		_ = os.RemoveAll(dst)
		return formatCPFailure(res)
	}
	return nil
}

func moveDirCrossFS(ctx context.Context, r runner.Runner, src, dst string) error {
	renameErr := renameFn(src, dst)
	if renameErr == nil {
		return nil
	}
	if !errors.Is(renameErr, syscall.EXDEV) {
		return renameErr
	}
	if r == nil {
		return fmt.Errorf("cross-volume move failed for %s: %w", src, renameErr)
	}
	tmpDst := filepath.Join(filepath.Dir(dst), fmt.Sprintf(".%s.macup-move-%d", filepath.Base(dst), time.Now().UnixNano()))
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/cp",
		Args:    []string{"-Rp", "--", src, tmpDst},
		Timeout: 120 * time.Second,
	})
	if res.ExitCode != 0 {
		_ = os.RemoveAll(tmpDst)
		return fmt.Errorf("cp fallback failed: %s", firstLineShort(res.Output))
	}
	if err := renameFn(tmpDst, dst); err != nil {
		_ = os.RemoveAll(tmpDst)
		return fmt.Errorf("finalize cross-volume move: %w", err)
	}
	return os.RemoveAll(src)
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
