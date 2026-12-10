package automate

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestCoordinatorFastTickNoOpAndGuardBackoff(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	cfg := config.Default()
	cfg.LogDir = ""
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.IntervalHours = 6

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. Recently scanned & no staged casks -> <1ms no-op without invoking EvalGuards or bridges.
	ds := state.NewDaemonState()
	ds.LastScanAt = now.Add(-1 * time.Hour)
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	evalCalled := false
	res := RunTick(context.Background(), TickDeps{
		Config: cfg,
		Store:  store,
		Now:    func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			evalCalled = true
			return GuardResult{Allowed: true, Online: true}
		},
	})
	if evalCalled || res.RanPrefetch || res.RanSmartApply {
		t.Fatalf("expected fast-tick no-op without EvalGuards, evalCalled=%v res=%+v", evalCalled, res)
	}

	// 2. Scan due, but guard blocks (on battery) -> records backoff + guard skip in pending.json.
	ds.LastScanAt = now.Add(-8 * time.Hour)
	_ = store.SaveDaemonState(ds)
	res2 := RunTick(context.Background(), TickDeps{
		Config: cfg,
		Store:  store,
		Now:    func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Allowed: false, Online: true, Reason: "on battery power"}
		},
	})
	if res2.SkippedReason != "on battery power" || res2.RanSmartApply || res2.RanPrefetch {
		t.Fatalf("expected guard deferral, got %+v", res2)
	}
	dsAfter, _ := store.LoadDaemonState()
	if dsAfter.NextEligibleAt.IsZero() || dsAfter.LastGuardReason != "on battery power" {
		t.Fatalf("expected backoff persisted in DaemonState, got %+v", dsAfter)
	}
	pf, _ := store.LoadPending()
	if pf == nil || pf.SkippedReason != "on battery power" {
		t.Fatalf("expected guard skip recorded in pending.json, got %+v", pf)
	}
}

func TestCoordinatorEvictedThisTickPreventsSameTickRestaging(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	cfg := config.Default()
	cfg.LogDir = ""
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.AppQuitGraceMin = 5

	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	ds := state.NewDaemonState()
	ds.LastScanAt = now.Add(-12 * time.Hour) // scan is due on the same tick!
	ds.StagedCasks["badapp"] = state.StagedCask{
		Token:       "badapp",
		AppName:     "BadApp.app",
		OldVer:      "1.0.0",
		NewVer:      "2.0.0",
		SafeAuto:    true,
		ClosedSince: now.Add(-10 * time.Minute), // ready immediately!
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	var sawEvictedInSmartApply bool
	res := RunTick(context.Background(), TickDeps{
		Config:  cfg,
		Store:   store,
		BrewBin: "/fake/brew",
		Log:     &logBuf,
		Now:     func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Allowed: true, Online: true, ApplyAllowed: true}
		},
		ValidateStaged: func(_ context.Context, sc state.StagedCask, _ *state.RuleSet, _ *state.DaemonState, _ time.Time) (bool, string) {
			if sc.Token == "badapp" {
				return false, "bundle ID mismatch"
			}
			return true, ""
		},
		IsCoWEligible: func(tok, _ string) (bool, string) { return true, "" },
		RunSmartApply: func(_ context.Context, _ *state.RuleSet, _ *state.DaemonState, _ GuardResult, evicted map[string]bool, ts time.Time) TickSmartApplyResult {
			sawEvictedInSmartApply = evicted["badapp"]
			return TickSmartApplyResult{
				Pending: &state.PendingStatus{CheckedAt: ts, Mode: "smart-apply"},
				DeferredCasks: []state.DeferredCask{
					// Same cask evicted in Phase 1 MUST NOT be re-staged on this tick!
					{Cask: "badapp", Kind: "cask", AppName: "BadApp", Old: "1.0.0", New: "2.0.0", Cached: true, SafeAutoApply: true},
					// Another healthy cask CAN still be staged normally!
					{Cask: "goodapp", Kind: "cask", AppName: "GoodApp", Old: "1.0.0", New: "1.1.0", Cached: true, SafeAutoApply: true},
				},
			}
		},
	})
	if !res.RanSmartApply || !sawEvictedInSmartApply || !slices.Contains(res.EvictedStaged, "badapp") {
		t.Fatalf("expected badapp evicted and passed to smart-apply, sawEvicted=%v res=%+v", sawEvictedInSmartApply, res)
	}
	dsAfter, _ := store.LoadDaemonState()
	if _, restaged := dsAfter.StagedCasks["badapp"]; restaged {
		t.Fatal("evicted cask badapp must NOT be re-staged on the same tick")
	}
	if _, ok := dsAfter.StagedCasks["goodapp"]; !ok {
		t.Fatal("expected unrelated healthy cask goodapp to be staged")
	}
}

func TestCoordinatorSmartApplyDowngradesToPrefetchHygieneAndNotify(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	cfg := config.Default()
	cfg.LogDir = ""
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.NotifyPolicy = "always"
	cfg.Schedule.QuietStart = ""
	cfg.Schedule.QuietEnd = ""

	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)

	// Seed an expired active rollback to prove weekly idle hygiene prunes it.
	_ = store.SaveRollback(&state.RollbackRecord{
		ID:        "rb-expired",
		Timestamp: now.Add(-10 * 24 * time.Hour),
		ExpiresAt: now.Add(-24 * time.Hour),
		Kind:      "formula",
		Name:      "jq",
		Status:    "active",
	})

	notifyCount := 0
	res := RunTick(context.Background(), TickDeps{
		Config: cfg,
		Store:  store,
		Now:    func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			// Allowed for prefetch, NOT allowed for apply -> downgrades smart-apply to prefetch!
			return GuardResult{Allowed: true, Online: true, ApplyAllowed: false, ApplyReason: "on battery", IsIdleWindow: true}
		},
		RunPrefetch: func(_ context.Context, _ *state.RuleSet) TickPrefetchResult {
			return TickPrefetchResult{
				Pending: &state.PendingStatus{
					CheckedAt:        now,
					Mode:             "prefetch",
					OutdatedFormulae: []string{"jq"},
					TotalPending:     1,
					Entries:          []state.PendingEntry{{Kind: "formula", Name: "jq", OldVer: "1.7.1", Version: "1.7.2", Installable: true}},
				},
				Plan: &state.PrefetchPlan{SchemaVersion: 1, GeneratedAt: now},
			}
		},
		SendNotify: func(_ context.Context, _ runner.Runner, _ Notification, _ NotifierConfig) (bool, error) {
			notifyCount++
			return true, nil
		},
	})
	if !res.RanPrefetch || res.RanSmartApply || !res.RanHygiene || !res.Notified || notifyCount != 1 {
		t.Fatalf("expected prefetch downgrade + hygiene + 1 notification, got notifyCount=%d res=%+v", notifyCount, res)
	}
	if len(store.ListRollbacks()) != 0 {
		t.Fatalf("expected expired rollback pruned by weekly idle hygiene")
	}

	// Mid-run network abort on forced tick must record backoff and NOT advance LastScanAt.
	dsBeforeAbort, _ := store.LoadDaemonState()
	prevScanAt := dsBeforeAbort.LastScanAt
	abortRes := RunTick(context.Background(), TickDeps{
		Config: cfg,
		Store:  store,
		Force:  true,
		Now:    func() time.Time { return now.Add(time.Minute) },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Allowed: true, Online: true, ApplyAllowed: true}
		},
		RunSmartApply: func(context.Context, *state.RuleSet, *state.DaemonState, GuardResult, map[string]bool, time.Time) TickSmartApplyResult {
			return TickSmartApplyResult{NetworkAbort: true, CaptivePortal: true}
		},
	})
	if !abortRes.NetworkAborted {
		t.Fatalf("expected NetworkAborted=true, got %+v", abortRes)
	}
	dsAfterAbort, _ := store.LoadDaemonState()
	if !dsAfterAbort.LastScanAt.Equal(prevScanAt) || !dsAfterAbort.WasOffline {
		t.Fatalf("expected network abort to preserve LastScanAt and mark WasOffline, got %+v", dsAfterAbort)
	}
}
