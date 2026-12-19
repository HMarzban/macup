package automate

import (
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// ActionableFromProjection converts unsnoozed triage items into ActionableItems
// (preserving the schema_version=2 PascalCase JSON contract and never returning nil).
func ActionableFromProjection(pr *triage.Projection) ([]ActionableItem, int) {
	if pr == nil {
		return []ActionableItem{}, 0
	}
	act := pr.Actionable()
	out := make([]ActionableItem, 0, len(act))
	for _, it := range act {
		out = append(out, ActionableItem{
			Kind:     it.Kind,
			Name:     it.Name,
			Version:  it.NewVer,
			Reason:   it.Reason,
			Critical: it.Critical,
		})
	}
	return out, len(pr.Snoozed())
}

// SyncPendingFromRun projects rec through internal/triage and atomically updates pending.json.
func SyncPendingFromRun(
	store *state.Store,
	rec *state.RunRecord,
	rules *state.RuleSet,
	mode string,
	preserveAutonomous bool,
	now time.Time,
) (*state.PendingStatus, *triage.Projection, error) {
	if now.IsZero() {
		now = time.Now()
	}
	var prev *state.PendingStatus
	if store != nil {
		prev, _ = store.LoadPending()
		if rules == nil {
			var err error
			rules, err = store.LoadRules()
			if err != nil {
				return nil, nil, err
			}
		}
	}
	if mode == "" && (prev == nil || prev.Mode == "") {
		mode = "manual"
	}
	proj := triage.FromRun(rec, rules, now)
	fresh := proj.ToPendingStatus(triage.PendingOpts{
		Mode:               mode,
		CheckedAt:          now,
		Prev:               prev,
		PreserveAutonomous: preserveAutonomous,
	})
	if store != nil {
		return fresh, proj, store.SavePending(fresh)
	}
	return fresh, proj, nil
}

// SyncPendingRules re-evaluates pending.json counts after rules.json changes (snooze/unsnooze).
func SyncPendingRules(store *state.Store, rules *state.RuleSet, now time.Time) error {
	if store == nil {
		return nil
	}
	p, err := store.LoadPending()
	if err != nil || p == nil || p.CheckedAt.IsZero() {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	proj := triage.FromPending(p, rules, now)
	snoozedN := len(proj.Snoozed())
	pendingN := len(proj.Actionable())
	if p.SnoozedCount == snoozedN && p.TotalPending == pendingN {
		return nil
	}
	p.SnoozedCount = snoozedN
	p.TotalPending = pendingN
	return store.SavePending(p)
}

// RecordRollbackPending updates LastRollbackNote and refreshes snoozed/pending counts
// in pending.json after either a CLI or interactive TUI rollback.
func RecordRollbackPending(store *state.Store, rules *state.RuleSet, note string, now time.Time) error {
	if store == nil {
		return nil
	}
	p, err := store.LoadPending()
	if err != nil || p == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if rules == nil {
		rules, _ = store.LoadRules()
	}
	p.LastRollbackNote = state.ToASCIIPlain(note)
	proj := triage.FromPending(p, rules, now)
	p.SnoozedCount = len(proj.Snoozed())
	p.TotalPending = len(proj.Actionable())
	return store.SavePending(p)
}

// RecordGuardSkipPending persists guard-deferral telemetry without clobbering CheckedAt.
func RecordGuardSkipPending(store *state.Store, prev *state.PendingStatus, mode, reason string, at time.Time) error {
	if store == nil {
		return nil
	}
	p := prev
	if p == nil {
		p = &state.PendingStatus{}
	}
	p.RecordGuardSkip(mode, reason, at)
	return store.SavePending(p)
}

// SyncDaemonPending finalizes autonomous activity, staged tokens, and triage counts
// into pending.json in a single atomic write at the end of a daemon tick.
func SyncDaemonPending(
	store *state.Store,
	pending *state.PendingStatus,
	rules *state.RuleSet,
	ds *state.DaemonState,
	stagedApplied []state.Change,
	rolledBack []string,
	now time.Time,
) (*state.PendingStatus, *triage.Projection, error) {
	if pending == nil {
		return nil, nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if len(stagedApplied) > 0 {
		pending.AutoAppliedRecent = append(stagedApplied, pending.AutoAppliedRecent...)
		pending.LastAutonomousAt = now
	}
	if len(rolledBack) > 0 {
		pending.LastRollbackNote = state.ToASCIIPlain(strings.Join(rolledBack, ", ") + " rolled back & quarantined")
	}
	pending.StagedReady = stagedTokensFromDaemon(ds)
	proj := triage.FromPending(pending, rules, now)
	if proj.RemoveAppliedCasks(stagedApplied) {
		// Rebuild both structured rows and legacy counts. A staged apply does
		// not advance the last scan or clear an earlier guard decision.
		fresh := proj.ToPendingStatus(triage.PendingOpts{Prev: pending, PreserveAutonomous: true, CheckedAt: pending.CheckedAt})
		fresh.CheckedAt = pending.CheckedAt
		fresh.SkippedReason, fresh.LastGuardAt = pending.SkippedReason, pending.LastGuardAt
		pending = fresh
	}
	pending.SnoozedCount = len(proj.Snoozed())
	pending.TotalPending = len(proj.Actionable())
	pending.Incomplete = proj.Incomplete
	if store != nil {
		return pending, proj, store.SavePending(pending)
	}
	return pending, proj, nil
}

func stagedTokensFromDaemon(ds *state.DaemonState) []string {
	if ds == nil || len(ds.StagedCasks) == 0 {
		return nil
	}
	out := make([]string, 0, len(ds.StagedCasks))
	for tok := range ds.StagedCasks {
		out = append(out, tok)
	}
	sort.Strings(out)
	return out
}
