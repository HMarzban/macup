package automate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// RollbackPin is a formula that an automatic rollback in macup 6.4.0 or earlier
// pinned and that is still pinned.
type RollbackPin struct {
	Name    string
	Version string // the version Homebrew holds it at
	Failed  string // the version that was rolled back
}

// Alert describes the pin and the command that releases it.
func (p RollbackPin) Alert() state.Alert {
	return state.Alert{
		Kind:    "formula",
		Name:    p.Name,
		Message: "pinned at " + p.Version + " by an automatic rollback, so it gets no updates",
		Fix:     "brew unpin " + p.Name,
	}
}

// RollbackPinFor reports whether an automatic rollback pinned name at version.
func RollbackPinFor(store *state.Store, name, version string) (RollbackPin, bool) {
	token := RollbackFormulaToken(name)
	if store == nil || token == "" || version == "" {
		return RollbackPin{}, false
	}
	daemon, err := store.LoadDaemonState()
	if err != nil {
		daemon = nil
	}
	return rollbackPin(store.ListRollbacks(), daemon, token, version)
}

// RollbackPins lists those pins, sorted by name. It only reads files.
func RollbackPins(store *state.Store, brewPrefix string) []RollbackPin {
	if store == nil || brewPrefix == "" {
		return nil
	}
	dir := filepath.Join(brewPrefix, "var", "homebrew", "pinned")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return nil
	}
	records := store.ListRollbacks()
	daemon, err := store.LoadDaemonState()
	if err != nil {
		daemon = nil
	}
	var out []RollbackPin
	for _, e := range entries {
		name := e.Name()
		target, err := os.Readlink(filepath.Join(dir, name))
		if err != nil || !isSafePathComponent(name) || !isSafePathComponent(filepath.Base(target)) {
			continue
		}
		if pin, ok := rollbackPin(records, daemon, name, filepath.Base(target)); ok {
			out = append(out, pin)
		}
	}
	return out
}

func rollbackPin(records []*state.RollbackRecord, daemon *state.DaemonState, name, version string) (RollbackPin, bool) {
	pin := RollbackPin{Name: name, Version: version}
	// An automatic rollback records why; one the user asked for does not.
	for _, rec := range records {
		if rec.Kind == "formula" && rec.Status == "rolled_back" && rec.Error != "" &&
			rec.OldVer == version && RollbackFormulaToken(rec.Name) == name {
			pin.Failed = rec.NewVer
			return pin, true
		}
	}
	// The record expires after a week; the quarantine entry stays. 6.4.0 wrote
	// it at the first failure without the health-check mark that later releases,
	// which do not pin, always set.
	if daemon == nil {
		return pin, false
	}
	for key, q := range daemon.Quarantine {
		formula, ok := strings.CutPrefix(key, "formula:")
		if ok && RollbackFormulaToken(formula) == name && q.Quarantined && !q.HealthCheck &&
			q.FailCount < 3 && q.BadVersion != version {
			pin.Failed = q.BadVersion
			return pin, true
		}
	}
	return pin, false
}

// PinsMacupMade splits the pinned formulae into those a rollback record shows
// macup pinned and the rest, which may be the user's own holds.
func PinsMacupMade(store *state.Store, brewPrefix string) (ours, others []string) {
	dir := filepath.Join(brewPrefix, "var", "homebrew", "pinned")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	var records []*state.RollbackRecord
	var daemon *state.DaemonState
	if store != nil {
		records = store.ListRollbacks()
		if daemon, err = store.LoadDaemonState(); err != nil {
			daemon = nil
		}
	}
	for _, e := range entries {
		name := e.Name()
		if !isSafePathComponent(name) || strings.HasPrefix(name, "-") {
			continue
		}
		target, err := os.Readlink(filepath.Join(dir, name))
		version := filepath.Base(target)
		_, automatic := rollbackPin(records, daemon, name, version)
		manual := slices.ContainsFunc(records, func(r *state.RollbackRecord) bool {
			return r.Kind == "formula" && r.Status == "rolled_back" && RollbackFormulaToken(r.Name) == name && r.OldVer == version
		})
		if err == nil && (automatic || manual) {
			ours = append(ours, name)
		} else {
			others = append(others, name)
		}
	}
	return ours, others
}
