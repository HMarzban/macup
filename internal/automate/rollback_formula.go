package automate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var rollbackFormulaName = regexp.MustCompile(`^(?:[a-zA-Z0-9][a-zA-Z0-9_.-]*/[a-zA-Z0-9][a-zA-Z0-9_.-]*/)?[a-zA-Z0-9][a-zA-Z0-9_.@+-]*$`)

// RollbackFormulaToken validates the complete manifest name before resolving
// legacy owner/tap/formula names to their single Cellar directory.
func RollbackFormulaToken(name string) string {
	if strings.Contains(name, "..") || !rollbackFormulaName.MatchString(name) {
		return ""
	}
	return BrewShortToken(name)
}

// CaptureFormulaIntent records a formula's pre-upgrade Cellar version and link state into an
// atomic intent manifest BEFORE running `brew upgrade --formula` (with HOMEBREW_NO_INSTALL_CLEANUP=1).
func CaptureFormulaIntent(store *state.Store, brewPrefix, name, newVer string, retentionDays int, now time.Time) (*state.RollbackRecord, error) {
	token := RollbackFormulaToken(name)
	if store == nil || brewPrefix == "" || token == "" || (newVer != "" && !isSafePathComponent(newVer)) {
		return nil, fmt.Errorf("invalid formula intent arguments")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if retentionDays < 1 {
		retentionDays = 7
	}

	oldVer := DetectCurrentFormulaVersion(brewPrefix, token)
	if !isSafePathComponent(oldVer) {
		return nil, fmt.Errorf("could not detect valid installed Cellar version for %s", name)
	}
	wasLinked := isFormulaLinked(brewPrefix, token)
	rec := &state.RollbackRecord{
		Timestamp:  now,
		Kind:       "formula",
		Name:       name,
		OldVer:     oldVer,
		NewVer:     newVer,
		WasLinked:  wasLinked,
		KegOnly:    !wasLinked,
		BrewPrefix: brewPrefix,
		Status:     "intent",
		ExpiresAt:  now.Add(time.Duration(retentionDays) * 24 * time.Hour),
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

func prepareKegQuarantine(store *state.Store, token, version string) (string, error) {
	dir := store.RollbacksDir()
	for _, segment := range []string{"", "quarantined-kegs", token} {
		dir = filepath.Join(dir, segment)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return "", fmt.Errorf("unsafe quarantine directory %s", dir)
		}
	}
	dst := filepath.Join(dir, version)
	if _, err := os.Lstat(dst); err == nil {
		// Never delete a previous recovery copy to make room for another attempt.
		dst += fmt.Sprintf("-%d", time.Now().UnixNano())
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return dst, nil
}

// RollbackFormula moves the new keg out of the Cellar so Homebrew links the
// prior version. Restore the displaced keg and links if the operation fails.
func RollbackFormula(ctx context.Context, r runner.Runner, store *state.Store, brewPrefix, brewBin string, rec *state.RollbackRecord, pinAfter bool) error {
	if store == nil || rec == nil {
		return fmt.Errorf("rollback record is nil")
	}
	if rec.Kind != "formula" {
		return fmt.Errorf("expected formula rollback record, got %q", rec.Kind)
	}
	token := RollbackFormulaToken(rec.Name)
	if token == "" || !isSafePathComponent(rec.OldVer) || (rec.NewVer != "" && !isSafePathComponent(rec.NewVer)) {
		return fmt.Errorf("invalid rollback path component in manifest (%q, %q -> %q)", rec.Name, rec.OldVer, rec.NewVer)
	}
	rack := filepath.Join(brewPrefix, "Cellar", token)
	if st, err := os.Lstat(rack); err != nil || !st.IsDir() {
		return fmt.Errorf("missing or invalid formula directory %s", rack)
	}
	oldKeg := filepath.Join(rack, rec.OldVer)
	old, err := os.Lstat(oldKeg)
	if err != nil || !old.IsDir() {
		return fmt.Errorf("prior keg %s no longer exists in Cellar (`brew cleanup` or a later `brew upgrade` removes old versions)", oldKeg)
	}
	// Refuse before touching anything: `brew link` would select the newer keg.
	if current := DetectCurrentFormulaVersion(brewPrefix, token); rec.NewVer != "" && current != "" && current != rec.OldVer && current != rec.NewVer {
		return fmt.Errorf("%s is now at %s, not the %s this snapshot covers; nothing was changed", rec.Name, current, rec.NewVer)
	}
	fail := func(cause error) error {
		rec.Status, rec.Error = "failed", cause.Error()
		if err := store.SaveRollback(rec); err != nil {
			return errors.Join(cause, fmt.Errorf("save rollback failure: %w", err))
		}
		return cause
	}
	linked := rec.WasLinked && !rec.KegOnly
	if linked && (r == nil || brewBin == "") {
		return fail(fmt.Errorf("Homebrew runner required to relink %s", rec.Name))
	}
	var newKeg, quarantine string
	if rec.NewVer != "" && rec.NewVer != rec.OldVer {
		newKeg = filepath.Join(rack, rec.NewVer)
		if st, err := os.Lstat(newKeg); err == nil {
			if !st.IsDir() {
				return fail(fmt.Errorf("invalid replacement keg %s", newKeg))
			}
			quarantine, err = prepareKegQuarantine(store, token, rec.NewVer)
			if err != nil {
				return fail(fmt.Errorf("prepare quarantine keg dir: %w", err))
			}
		} else if !os.IsNotExist(err) {
			return fail(err)
		}
	}

	runBrew := func(c context.Context, args ...string) error {
		res := r.Run(c, runner.CmdSpec{
			Name:    brewBin,
			Args:    append(args, "--", rec.Name),
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 30 * time.Second,
		})
		if res.TimedOut || res.Stalled {
			return fmt.Errorf("brew %s %s timed out", args[0], rec.Name)
		}
		if res.ExitCode != 0 || res.Err != nil {
			return fmt.Errorf("brew %s %s failed (exit %d): %s", args[0], rec.Name, res.ExitCode, FirstErrorLine(res.Output, res.ExitCode))
		}
		return nil
	}
	opt := filepath.Join(brewPrefix, "opt", token)
	previousOpt, err := os.Readlink(opt)
	if err != nil && !os.IsNotExist(err) {
		return fail(fmt.Errorf("inspect opt link for %s: %w", rec.Name, err))
	}
	hadLink := linked && isFormulaLinked(brewPrefix, token)
	moved := false
	restore := func(cause error) error {
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		if moved {
			if err := moveDirCrossFS(recovery, r, quarantine, newKeg); err != nil {
				return fail(errors.Join(cause, fmt.Errorf("restore keg from %s: %w", quarantine, err)))
			}
		}
		currentOpt, _ := os.Readlink(opt)
		if hadLink && (!isFormulaLinked(brewPrefix, token) || currentOpt != previousOpt) {
			if isFormulaLinked(brewPrefix, token) {
				if err := runBrew(recovery, "unlink"); err != nil {
					cause = errors.Join(cause, fmt.Errorf("unlink intermediate keg: %w", err))
				}
			}
			if err := runBrew(recovery, "link", "--overwrite"); err != nil {
				cause = errors.Join(cause, fmt.Errorf("restore previous links: %w", err))
			}
		}
		return fail(cause)
	}

	// Even an unsuccessful unlink can change the active installation.
	if err := store.InvalidatePlan(); err != nil {
		return fail(fmt.Errorf("invalidate cached Homebrew plan: %w", err))
	}
	if hadLink {
		if err := runBrew(ctx, "unlink"); err != nil {
			return restore(err)
		}
	}
	if quarantine != "" {
		if err := moveDirCrossFS(ctx, r, newKeg, quarantine); err != nil {
			return restore(fmt.Errorf("quarantine broken keg %s: %w", newKeg, err))
		}
		moved = true
		// Pruning ages the quarantine by mtime, which a rename keeps from install.
		now := time.Now()
		_ = os.Chtimes(quarantine, now, now)
	}
	if linked {
		if err := runBrew(ctx, "link", "--overwrite"); err != nil {
			return restore(err)
		}
		for _, path := range []string{opt, filepath.Join(brewPrefix, "var", "homebrew", "linked", token)} {
			if selected, err := os.Stat(path); err != nil || !os.SameFile(selected, old) {
				return restore(fmt.Errorf("brew link did not select %s %s", rec.Name, rec.OldVer))
			}
		}
	} else if err := atomicRelinkOpt(brewPrefix, token, rec.OldVer); err != nil {
		return restore(err)
	}

	rec.Status = "rolled_back"
	rec.Error = ""
	// A failed pin must not undo a completed restore or invite a second one.
	if pinAfter && (r == nil || brewBin == "" || runBrew(ctx, "pin") != nil) {
		rec.Error = "Homebrew could not pin the restored version. A later upgrade may replace it."
	}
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
	if err := checkDirectoryCopy(res, tmpDst); err != nil {
		_ = os.RemoveAll(tmpDst)
		return fmt.Errorf("cp fallback failed: %w", err)
	}
	if err := renameFn(tmpDst, dst); err != nil {
		_ = os.RemoveAll(tmpDst)
		return fmt.Errorf("finalize cross-volume move: %w", err)
	}
	trashSrc := filepath.Join(filepath.Dir(src), fmt.Sprintf(".%s.macup-trash-%d", filepath.Base(src), time.Now().UnixNano()))
	if err := renameFn(src, trashSrc); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("hide moved source %s: %w", src, err)
	}
	_ = os.RemoveAll(trashSrc)
	return nil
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
