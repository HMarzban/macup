package automate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/HMarzban/macup/internal/state"
)

// Reconciled reports what became of an interrupted transaction.
type Reconciled struct {
	Kind, Name string
	OldVer     string
	NewVer     string
	Message    string
	RolledBack bool
	Problem    bool   // needs the user's attention
	Fix        string // command that repairs it, when known
}

// brewLockHeld reports whether a live brew process holds the named lock.
func brewLockHeld(brewPrefix, name, kind string) bool {
	path := filepath.Join(brewPrefix, "var", "homebrew", "locks", name+"."+kind+".lock")
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// Reconcile checks every upgrade that ended before macup could verify it: a
// record still marked "intent", or one an interrupt left unverified. A cask
// found broken stays "failed" and is checked again every run until the app is
// healthy or rolled back. The caller must hold the macup run lock.
func (tm *TxManager) Reconcile(ctx context.Context) []Reconciled {
	if tm == nil || tm.Store == nil || tm.Runner == nil || tm.BrewPrefix == "" {
		return nil
	}
	var out []Reconciled
	checked := make(map[string]bool) // casks: the newest record speaks for the app
	for _, rec := range tm.Store.ListRollbacks() {
		if ctx.Err() != nil {
			break
		}
		if rec.Status != "intent" && !rec.Unverified() && (rec.Kind != "cask" || rec.Status != "failed") {
			continue
		}
		if rec.Kind == "cask" {
			if checked[rec.Name] {
				continue
			}
			checked[rec.Name] = true
		}
		var got *Reconciled
		switch rec.Kind {
		case "formula":
			got = tm.reconcileFormula(ctx, rec)
		case "cask":
			got = tm.reconcileCask(ctx, rec)
		}
		if got != nil {
			got.Kind, got.Name, got.OldVer, got.NewVer = rec.Kind, rec.Name, rec.OldVer, rec.NewVer
			out = append(out, *got)
		}
	}
	return out
}

func (tm *TxManager) reconcileFormula(ctx context.Context, rec *state.RollbackRecord) *Reconciled {
	token := RollbackFormulaToken(rec.Name)
	if token == "" || brewLockHeld(tm.BrewPrefix, token, "formula") {
		return nil
	}
	current := DetectCurrentFormulaVersion(tm.BrewPrefix, token)
	// An unverified record may be the only way back: keep it unless the new
	// version is the one installed.
	if rec.Status == "failed" && (current != rec.NewVer || current == rec.OldVer) {
		return nil
	}
	switch current {
	case rec.OldVer:
		tm.cleanupRollbackRecord(rec) // brew changed nothing
		return nil
	case "":
		return nil
	default:
		if current != rec.NewVer {
			return nil // something else has changed it since
		}
	}
	o := tm.verifyUpgradedFormula(ctx, FormulaTarget{Name: rec.Name, OldVer: rec.OldVer, NewVer: rec.NewVer}, formulaIntent{record: rec})
	switch {
	case o.Upgraded:
		return &Reconciled{Message: fmt.Sprintf("Checked the interrupted upgrade of %s to %s: healthy", rec.Name, rec.NewVer)}
	case o.RollbackNote != "":
		return &Reconciled{Message: fmt.Sprintf("%s after an interrupted upgrade: %s", rec.Name, o.RollbackNote), RolledBack: o.RolledBack, Problem: true}
	}
	return nil
}

func (tm *TxManager) reconcileCask(ctx context.Context, rec *state.RollbackRecord) *Reconciled {
	if rec.AppDir == "" || !isSafePathComponent(rec.AppName) || protectedUserPath(rec.AppDir) ||
		brewLockHeld(tm.BrewPrefix, rec.Name, "cask") || (rec.Status == "failed" && caskUninstalled(tm.BrewPrefix, rec)) {
		return nil
	}
	wasBroken := rec.Status == "failed"
	app := filepath.Join(rec.AppDir, rec.AppName)
	broken := func(why string) *Reconciled {
		rec.Status, rec.Error = "failed", why
		if err := tm.Store.SaveRollback(rec); err != nil {
			why += "; " + err.Error()
		}
		fix := caskRepair(rec)
		return &Reconciled{Message: fmt.Sprintf("%s: %s; restore it with: %s", rec.Name, why, fix), Problem: true, Fix: fix}
	}
	if !IsAppBundleIntact(app) {
		return broken("the app was left missing or damaged by an interrupted upgrade")
	}
	before := AppSigInfo{TeamID: rec.TeamIDBefore, BundleID: rec.BundleIDBefore}
	if tm.TrustTeamID {
		before.TeamID = ""
	}
	v := VerifyCaskWithIdentity(ctx, tm.Runner, app, before)
	if ctx.Err() != nil {
		return nil
	}
	if v.HardFailure {
		return broken(v.FailureReason)
	}
	// Version and build both: a cask can ship a new build under the same version.
	if current := bundleVersions(app); current != "" && current == bundleVersions(filepath.Join(rec.BackupPath, rec.AppName)) {
		tm.cleanupRollbackRecord(rec)
		return nil
	}
	if err := MarkRollbackActive(tm.Store, rec); err != nil {
		return nil
	}
	if wasBroken {
		return &Reconciled{Message: fmt.Sprintf("Checked %s again: the app is healthy", rec.Name)}
	}
	return &Reconciled{Message: fmt.Sprintf("Checked the interrupted upgrade of %s: healthy", rec.Name)}
}
