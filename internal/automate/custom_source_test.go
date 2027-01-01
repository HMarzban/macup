package automate

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// The background run never builds custom steps, so it must not read a custom
// step's cached failure as belonging to a step that was removed.
func TestBackgroundScanKeepsCustomStepFailure(t *testing.T) {
	now := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	cfg := config.Default()
	cfg.CustomSteps = []config.CustomStep{{ID: "dotfiles", UpdateCmd: "false"}}
	record := func(steps ...state.StepRecord) *state.RunRecord {
		return &state.RunRecord{Start: now, End: now, Steps: steps, TotalSteps: len(steps), SelectedSteps: len(steps)}
	}
	brew := state.StepRecord{ID: "brew-upgrade", Status: state.StatusOK}
	failed := state.StepRecord{ID: "dotfiles", Status: state.StatusFail, Summary: "exit 1",
		FailedPackages: []state.FailedPackage{{Kind: "other", Name: "Dotfiles", Reason: "exit 1"}}}
	prev := triage.Merge(nil,
		triage.FromRun(record(brew, failed), nil, now).ToPendingStatus(triage.PendingOpts{CheckedAt: now}),
		triage.MergeOpts{Now: now, FullRun: true})
	cached := func(p *state.PendingStatus) bool {
		for _, e := range p.Entries {
			if e.Source == "dotfiles" {
				return true
			}
		}
		return false
	}
	if !cached(prev) {
		t.Fatalf("setup: no cached failure: %+v", prev.Entries)
	}

	later := now.Add(time.Hour)
	rec := record(brew)
	rec.End = later
	fresh := triage.FromRun(rec, nil, later).ToPendingStatus(triage.PendingOpts{CheckedAt: later})
	te := &tickExec{cfg: cfg, now: later}
	if got := te.mergeScan(prev, fresh, rec); !cached(got) {
		t.Fatalf("the failure was dropped: %+v", got.Entries)
	}

	cfg.CustomSteps = nil // removed from the config: now it may go
	if got := te.mergeScan(prev, fresh, rec); cached(got) {
		t.Fatalf("a removed step kept its entry: %+v", got.Entries)
	}
}
