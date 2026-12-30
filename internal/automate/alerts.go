package automate

import (
	"os"
	"path/filepath"

	"github.com/HMarzban/macup/internal/state"
)

// unsettledCask is a cask record whose upgrade was never shown to be healthy.
func unsettledCask(rec *state.RollbackRecord) bool {
	return rec.Kind == "cask" && (rec.Status == "intent" || rec.Status == "failed") &&
		rec.AppDir != "" && isSafePathComponent(rec.AppName) && isSafePathComponent(rec.Name) &&
		!protectedUserPath(rec.AppDir)
}

// caskUninstalled reports an app the user has removed, together with its cask.
// brewPrefix is "" when it is not known, which never counts as removed; a prefix
// saved with the record is preferred.
func caskUninstalled(brewPrefix string, rec *state.RollbackRecord) bool {
	if rec.BrewPrefix != "" {
		brewPrefix = rec.BrewPrefix
	}
	gone := func(path string) bool {
		_, err := os.Lstat(path)
		return os.IsNotExist(err)
	}
	return brewPrefix != "" && gone(filepath.Join(rec.AppDir, rec.AppName)) &&
		gone(filepath.Join(brewPrefix, "Caskroom", rec.Name))
}

// caskRepair is the command that brings the app back.
func caskRepair(rec *state.RollbackRecord) string {
	if _, err := os.Lstat(filepath.Join(rec.BackupPath, rec.AppName)); err != nil || rec.BackupPath == "" {
		return "brew reinstall --cask " + rec.Name
	}
	return "macup rollback " + rec.Name
}

// UnsettledCasks lists the apps an earlier upgrade left damaged or unverified.
// It only reads files. runActive says a run holds the lock, so its own
// unverified records are not leftovers.
func UnsettledCasks(store *state.Store, brewPrefix string, runActive bool) []state.Alert {
	if store == nil {
		return nil
	}
	var out []state.Alert
	seen := make(map[string]bool)
	for _, rec := range store.ListRollbacks() {
		if !unsettledCask(rec) || seen[rec.Name] || (rec.Status == "intent" && runActive) || caskUninstalled(brewPrefix, rec) {
			continue
		}
		seen[rec.Name] = true
		alert := state.Alert{Kind: "cask", Name: rec.Name}
		switch {
		case !IsAppBundleIntact(filepath.Join(rec.AppDir, rec.AppName)):
			alert.Critical = true
			alert.Message = rec.AppName + " is missing or damaged after an upgrade"
			alert.Fix = caskRepair(rec)
		case !rec.Rechecks():
			alert.Message = "the rollback of " + rec.AppName + " did not finish"
			alert.Fix = caskRepair(rec)
		default:
			alert.Message = "the upgrade of " + rec.AppName + " has not been verified"
			alert.Fix = "macup --only brew-upgrade"
		}
		out = append(out, alert)
	}
	return out
}
