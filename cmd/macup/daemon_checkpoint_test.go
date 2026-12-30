package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestSmartApplyLogFailurePreservesPriorScan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.NotifyPolicy = "off"
	cfg.AutoDiscoverEcosystems = false
	cfg.LogDir = t.TempDir() + "/not-a-directory"
	if err := os.WriteFile(cfg.LogDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	last := now.Add(-10 * time.Hour)
	if err := store.SavePending(&state.PendingStatus{CheckedAt: last, OutdatedFormulae: []string{"jq"}}); err != nil {
		t.Fatal(err)
	}
	r := runner.NewExecRunner(os.Environ())
	res := automate.RunTick(t.Context(), automate.TickDeps{
		Config: cfg, Store: store, Now: func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) automate.GuardResult {
			return automate.GuardResult{Allowed: true, Online: true, ApplyAllowed: true}
		},
		RunSmartApply: func(ctx context.Context, rules *state.RuleSet, ds *state.DaemonState, guard automate.GuardResult, evicted map[string]bool, now time.Time) automate.TickSmartApplyResult {
			return runDaemonSmartApply(ctx, cfg, store, r, nil, rules, ds, guard, nil, evicted, now, &daemonHooks{cfg: cfg, store: store, runner: r})
		},
	})
	ds, err := store.LoadDaemonState()
	p, perr := store.LoadPending()
	if err != nil || perr != nil || res.ExitCode != 1 || !res.RanSmartApply || !ds.LastScanAt.IsZero() || !ds.LastApplyAt.IsZero() || !ds.NextEligibleAt.After(now) || !p.CheckedAt.Equal(last) || len(p.OutdatedFormulae) != 1 {
		t.Fatalf("log failure lost scan: tick=%+v state=%+v pending=%+v errors=%v, %v", res, ds, p, err, perr)
	}
}
