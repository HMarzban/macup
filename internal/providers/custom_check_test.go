package providers

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// A check runs no custom update command, so it must not read as up to date or
// erase the failure the last live run cached.
func TestCustomStepIsNotCheckedByACheck(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	st := buildCustomStep(config.CustomStep{ID: "dotfiles", Name: "Dotfiles", UpdateCmd: "false"})
	fail := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "Error: nope"}
	}}
	now := time.Now()
	live := triage.FromRun(runSteps(t, cfg, fail, st), nil, now).ToPendingStatus(triage.PendingOpts{Mode: "manual", CheckedAt: now})
	prev := triage.Merge(nil, live, triage.MergeOpts{Now: now, FullRun: true})

	rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{st}, Config: cfg, Runner: fail, DryRun: true})
	if got := rec.Steps[0]; got.Status != state.StatusSkip || !got.NotChecked {
		t.Fatalf("status %q, not checked %v, summary %q", got.Status, got.NotChecked, got.Summary)
	}
	later := now.Add(time.Hour)
	fresh := triage.FromRun(rec, nil, later).ToPendingStatus(triage.PendingOpts{Mode: "check", CheckedAt: later})
	merged := triage.Merge(prev, fresh, triage.MergeOpts{Now: later, FullRun: true})
	if len(merged.Entries) != 1 || !merged.Entries[0].Failed {
		t.Fatalf("the cached failure was lost: %+v", merged.Entries)
	}
}
