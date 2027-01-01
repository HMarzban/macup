package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// stateDoctorCheck reports on macup's own files: state, the run lock and the
// rollback snapshots. It changes nothing.
func stateDoctorCheck(cfg *config.Config, store *state.Store, brewPrefix string) ui.DoctorCheck {
	if bad := store.CheckStateFiles(); len(bad) > 0 {
		causes := make([]string, len(bad))
		for i, err := range bad {
			causes[i] = err.Error()
		}
		return ui.DoctorCheck{
			Name:   "State & snapshot",
			Status: state.StatusFail,
			Detail: strings.Join(causes, "; "),
			Fix:    "Repair the named file, or move it aside to start it fresh",
		}
	}
	runs := store.ListRunFiles()
	snapAge := "not generated yet"
	if info, err := os.Stat(store.SnapshotPath()); err == nil {
		snapAge = fmt.Sprintf("updated %s ago", ui.HumanAge(time.Since(info.ModTime())))
	}
	appDir := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS"))
	if appDir == "" {
		appDir = "/Applications"
	}
	cowOK, cowReason := automate.CheckCoWPathReadiness(appDir, store.RollbacksDir())
	cowNote := "APFS CoW ready"
	cowFix := ""
	if !cowOK {
		cowNote = fmt.Sprintf("cask CoW off (%s)", cowReason)
		cowFix = "Use the same APFS volume for Applications & MACUP_STATE_DIR"
	}
	// Probe kernel flock directly (never recommend `rm macup.lock`, which would break inode-level flock exclusion).
	holder, locked := runLockState(store.LockPath())
	// Records and files of a run in progress are not leftovers.
	rollbacks, problems, fix := rollbackHealth(store, brewPrefix, appDir, locked)
	lockNote := "no active lock"
	if locked {
		lockNote = "macup.lock active (" + holder + ")"
	}
	detail := []string{countOf(len(runs), "saved run", "saved runs"), "snapshot.json " + snapAge, lockNote, cowNote, rollbacks}
	check := ui.DoctorCheck{Name: "State & snapshot", Status: state.StatusOK, Detail: strings.Join(append(problems, detail...), " · "), Fix: fix}
	if locked || !cowOK || len(problems) > 0 {
		check.Status = state.StatusWarn
	}
	if check.Fix == "" {
		check.Fix = cowFix
	}
	return check
}

// runLockState reports whether the run lock is taken and by whom.
func runLockState(path string) (string, bool) {
	lf, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", false
	}
	defer lf.Close()
	if syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "active", true
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	switch {
	case err != nil || pid <= 0:
		return "active", true
	case errors.Is(syscall.Kill(pid, 0), syscall.ESRCH):
		return "held by a brew command left by an earlier run", true
	}
	return fmt.Sprintf("PID %d running", pid), true
}

// rollbackHealth summarises the snapshots, and names upgrades that were never
// verified, rollbacks that failed and files a stopped restore left behind.
func rollbackHealth(store *state.Store, brewPrefix, appDir string, busy bool) (note string, problems []string, fix string) {
	records, err := store.LoadRollbacks()
	if err != nil {
		problems = append(problems, "some rollback records could not be read")
	}
	appDirs := []string{appDir}
	if home, herr := os.UserHomeDir(); herr == nil {
		appDirs = append(appDirs, filepath.Join(home, "Applications"))
	}
	var restorable, unavailable int
	var unchecked, failed []string
	for _, rec := range records {
		if rec.AppDir != "" && !slices.Contains(appDirs, rec.AppDir) {
			appDirs = append(appDirs, rec.AppDir)
		}
		if !rec.CanRestore() {
			continue
		}
		if automate.SnapshotUnavailableReason(brewPrefix, rec) != "" {
			unavailable++
		} else {
			restorable++
		}
		if rec.Kind == "cask" && automate.CaskUninstalled(brewPrefix, rec) {
			continue // the record only keeps the saved copy
		}
		switch rec.Status {
		case "intent":
			unchecked = append(unchecked, rec.Name)
		case "failed":
			failed = append(failed, rec.Name)
		}
	}
	note = fmt.Sprintf("%s (backups %s)", countOf(restorable, "rollback snapshot", "rollback snapshots"), providers.FormatKiB(automate.TreeKiB(store.RollbacksDir())))
	if unavailable > 0 {
		note += fmt.Sprintf(", %d more cannot be restored", unavailable)
	}
	if !busy {
		if len(unchecked) > 0 {
			problems = append(problems, "upgrade interrupted and never checked: "+strings.Join(unchecked, ", "))
			fix = "macup"
		}
		if left := automate.SwapLeftovers(brewPrefix, store.RollbacksDir(), appDirs); len(left) > 0 {
			problems = append(problems, fmt.Sprintf("%d file(s) left by a stopped restore, check then delete: %s", len(left), strings.Join(shortPaths(left, 3), ", ")))
		}
	}
	for _, pin := range automate.RollbackPins(store, brewPrefix) {
		problems = append(problems, pin.Name+" is "+pin.Alert().Message)
		if fix == "" {
			fix = pin.Alert().Fix
		}
	}
	if len(failed) > 0 {
		problems = append(problems, "rollback needs attention: "+strings.Join(failed, ", "))
		fix = "macup rollback " + failed[0]
		// For a cask, say what status says: a sound app only needs its check.
		for _, a := range automate.UnsettledCasks(store, brewPrefix, busy) {
			if a.Name == failed[0] {
				fix = a.Fix
			}
		}
	}
	return note, problems, fix
}

func shortPaths(paths []string, limit int) []string {
	out := make([]string, 0, limit+1)
	for i, p := range paths {
		if i == limit {
			return append(out, fmt.Sprintf("+%d more", len(paths)-limit))
		}
		out = append(out, state.ShortPath(p))
	}
	return out
}
