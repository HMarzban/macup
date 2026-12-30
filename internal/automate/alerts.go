package automate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// unsettledCask is a cask record whose upgrade was never shown to be healthy.
func unsettledCask(rec *state.RollbackRecord) bool {
	return rec.Kind == "cask" && (rec.Status == "intent" || rec.Status == "failed") &&
		rec.AppDir != "" && isSafePathComponent(rec.AppName) && isSafePathComponent(rec.Name) &&
		!protectedUserPath(rec.AppDir)
}

// CaskUninstalled reports an app that is gone along with Homebrew's listing of
// its cask, usually because the user removed it. Without a Caskroom to ask,
// nothing is known; a prefix saved with the record is preferred to brewPrefix,
// which may be "".
func CaskUninstalled(brewPrefix string, rec *state.RollbackRecord) bool {
	if rec.BrewPrefix != "" {
		brewPrefix = rec.BrewPrefix
	}
	if brewPrefix == "" || rec.OwnRemoval {
		return false
	}
	gone := func(path string) bool {
		_, err := os.Lstat(path)
		return os.IsNotExist(err)
	}
	caskroom := filepath.Join(brewPrefix, "Caskroom")
	info, err := os.Stat(caskroom)
	return err == nil && info.IsDir() && gone(filepath.Join(rec.AppDir, rec.AppName)) &&
		gone(filepath.Join(caskroom, rec.Name))
}

// caskRepair is the command that brings the app back. records are newest first:
// `macup rollback` restores the first it can by that name, so it is offered only
// when that is rec and its copy is there.
func caskRepair(records []*state.RollbackRecord, rec *state.RollbackRecord) string {
	i := slices.IndexFunc(records, func(r *state.RollbackRecord) bool {
		return r.CanRestore() && strings.EqualFold(r.Name, rec.Name)
	})
	if i >= 0 && records[i].ID == rec.ID && rec.BackupPath != "" {
		if _, err := os.Lstat(filepath.Join(rec.BackupPath, rec.AppName)); err == nil {
			return "macup rollback " + rec.Name
		}
	}
	return "brew reinstall --cask " + rec.Name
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
	records := store.ListRollbacks()
	for _, rec := range records {
		if !unsettledCask(rec) || seen[rec.Name] || (rec.Status == "intent" && runActive) || CaskUninstalled(brewPrefix, rec) {
			continue
		}
		seen[rec.Name] = true
		alert := state.Alert{Kind: "cask", Name: rec.Name}
		if IsAppBundleIntact(filepath.Join(rec.AppDir, rec.AppName)) {
			alert.Message = "the upgrade of " + rec.AppName + " has not been verified"
			alert.Fix = "macup --only brew-upgrade"
		} else {
			alert.Critical = true
			alert.Message = rec.AppName + " is missing or damaged after an upgrade"
			alert.Fix = caskRepair(records, rec)
		}
		out = append(out, alert)
	}
	return out
}
