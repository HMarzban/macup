package automate

import (
	"os"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// masBinaries are where Homebrew and MacPorts install mas.
var masBinaries = []string{"/opt/homebrew/bin/mas", "/usr/local/bin/mas", "/opt/local/bin/mas"}

// unreachableSources names the sources whose tool is installed. A full run that
// built no step for one did not find it, so its findings still stand.
func unreachableSources() []string {
	for _, path := range masBinaries {
		if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return []string{state.SourceMAS}
		}
	}
	return nil
}

// ActionableFromProjection converts unsnoozed triage items into ActionableItems
// (preserving the schema_version=2 PascalCase JSON contract and never returning nil).
func ActionableFromProjection(pr *triage.Projection) ([]ActionableItem, int) {
	if pr == nil {
		return []ActionableItem{}, 0
	}
	return ActionableItems(pr.Actionable()), len(pr.Snoozed())
}

// ActionableItems is the schema_version=2 form of items, never nil.
func ActionableItems(items []triage.Item) []ActionableItem {
	out := make([]ActionableItem, 0, len(items))
	for _, it := range items {
		out = append(out, ActionableItem{
			Kind:     it.Kind,
			Name:     it.Name,
			Version:  it.NewVer,
			Reason:   it.Reason,
			Critical: it.Critical,
		})
	}
	return out
}

// SyncOpts adds what the run record cannot say about itself.
type SyncOpts struct {
	Disabled       []string // sources turned off in config
	NetworkAborted bool
}

// SyncPendingFromRun projects rec through internal/triage and merges it into
// pending.json. A check (dry run) never acknowledges unattended history.
func SyncPendingFromRun(
	store *state.Store,
	rec *state.RunRecord,
	rules *state.RuleSet,
	mode string,
	preserveAutonomous bool,
	now time.Time,
	opts ...SyncOpts,
) (*state.PendingStatus, *triage.Projection, error) {
	if now.IsZero() {
		now = time.Now()
	}
	var o SyncOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if store != nil && rules == nil {
		var err error
		if rules, err = store.LoadRules(); err != nil {
			return nil, nil, err
		}
	}
	proj := triage.FromRun(rec, rules, now)
	fresh := proj.ToPendingStatus(triage.PendingOpts{Mode: mode, CheckedAt: now})
	if o.NetworkAborted {
		triage.MarkScanAborted(fresh, "network dropped during the run")
	}
	merge := func(prev *state.PendingStatus) *state.PendingStatus {
		if fresh.Mode == "" && (prev == nil || prev.Mode == "") {
			fresh.Mode = "manual"
		}
		mopts := triage.MergeOpts{
			Rules: rules, Now: now, Disabled: o.Disabled,
			KeepHistory: preserveAutonomous || (rec != nil && rec.DryRun),
			Unreachable: unreachableSources(),
		}
		if rec != nil {
			// A change saved from a report is a run of its own that scanned nothing.
			mopts.FullRun = rec.SelectedSteps == rec.TotalSteps && rec.Trigger != "report"
			mopts.Resolved = ResolvedChanges(rec)
		}
		return triage.Merge(prev, fresh, mopts)
	}
	if store == nil {
		return merge(nil), proj, nil
	}
	var saved *state.PendingStatus
	err := store.UpdatePending(func(prev *state.PendingStatus) *state.PendingStatus {
		saved = merge(prev)
		return saved
	})
	return saved, proj, err
}

// ResolvedChanges lists what a live run installed. A dry run installs nothing.
func ResolvedChanges(rec *state.RunRecord) []state.Change {
	if rec == nil || rec.DryRun {
		return nil
	}
	var out []state.Change
	for _, st := range rec.Steps {
		out = append(out, st.Changes...)
	}
	return out
}

// DisabledSources names the update sources this configuration never scans, so
// their cached findings are dropped instead of aging forever.
func DisabledSources(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	var out []string
	off := func(id string) {
		switch id {
		case "brew-upgrade":
			out = append(out, state.SourceHomebrew, state.SourceHomebrewSecurity, state.SourceHomebrewDeprecated)
		case "macos-updates":
			out = append(out, state.SourceMacOS, state.SourceMacOSSecurity)
		default:
			out = append(out, triage.SourceForStep(id))
		}
	}
	for _, id := range cfg.DisableSteps {
		off(strings.ToLower(strings.TrimSpace(id)))
	}
	for _, id := range config.SwitchedStepIDs {
		if cfg.StepOff(id) && !cfg.IsStepDisabled(id) {
			off(id)
		}
	}
	if !cfg.CheckSecurityAdvisories {
		out = append(out, state.SourceHomebrewSecurity, state.SourceMacOSSecurity)
	}
	return out
}

// customSources names the sources of the custom steps still in the config.
func customSources(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	var out []string
	for _, cs := range cfg.CustomSteps {
		out = append(out, triage.SourceForStep(cs.ID))
	}
	return out
}

// SyncPendingRules re-evaluates pending.json counts after rules.json changes (snooze/unsnooze).
func SyncPendingRules(store *state.Store, rules *state.RuleSet, now time.Time) error {
	if store == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	return store.UpdatePending(func(p *state.PendingStatus) *state.PendingStatus {
		if p == nil || p.CheckedAt.IsZero() {
			return nil
		}
		proj := triage.FromPending(p, rules, now)
		snoozedN := len(proj.Snoozed())
		pendingN := len(proj.Actionable())
		if p.SnoozedCount == snoozedN && p.TotalPending == pendingN {
			return nil
		}
		p.SnoozedCount = snoozedN
		p.TotalPending = pendingN
		return p
	})
}

// RecordRollbackPending updates LastRollbackNote and refreshes snoozed/pending counts
// in pending.json after either a CLI or interactive TUI rollback.
func RecordRollbackPending(store *state.Store, rules *state.RuleSet, note string, now time.Time) error {
	if store == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if rules == nil {
		rules, _ = store.LoadRules()
	}
	return store.UpdatePending(func(p *state.PendingStatus) *state.PendingStatus {
		if p == nil {
			return nil
		}
		p.LastRollbackNote = state.ToASCIIPlain(note)
		proj := triage.FromPending(p, rules, now)
		p.SnoozedCount = len(proj.Snoozed())
		p.TotalPending = len(proj.Actionable())
		return p
	})
}

// RecordGuardSkipPending persists guard-deferral telemetry without clobbering CheckedAt.
func RecordGuardSkipPending(store *state.Store, prev *state.PendingStatus, mode, reason string, at time.Time) error {
	if store == nil {
		return nil
	}
	return store.UpdatePending(func(p *state.PendingStatus) *state.PendingStatus {
		if p == nil {
			p = prev
		}
		if p == nil {
			p = &state.PendingStatus{}
		}
		p.RecordGuardSkip(mode, reason, at)
		return p
	})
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
		return pending, proj, store.UpdatePending(func(*state.PendingStatus) *state.PendingStatus { return pending })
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
