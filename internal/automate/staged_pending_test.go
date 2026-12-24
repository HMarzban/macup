package automate

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func TestStagedApplyReconcilesPending(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	path := filepath.Join(root, "Applications", "Lab.app")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+filepath.Dir(path))
	writeTxTestApp(t, path, "probe", "org.example.lab", "1.0.0")
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.NotifyPolicy = "off"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ds := state.NewDaemonState()
	ds.LastScanAt = now.Add(-15 * time.Minute)
	ds.StagedCasks["lab"] = state.StagedCask{
		Token: "lab", AppName: "Lab.app", SafeAuto: true,
		OldVer: "1.0.0", NewVer: "1.0.1", ClosedSince: now.Add(-6 * time.Minute),
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	deferred := state.DeferredCask{
		Kind: "cask", Cask: "lab", AppName: "Lab", Old: "1.0.0", New: "1.0.1",
		SafeAutoApply: true, Cached: true, Reason: "app running",
	}
	scan := &state.RunRecord{Steps: []state.StepRecord{{
		ID: "brew-upgrade", DeferredCasks: []state.DeferredCask{deferred},
	}}}
	cached := triage.FromRun(scan, nil, now).ToPendingStatus(triage.PendingOpts{Mode: "smart-apply", CheckedAt: ds.LastScanAt})
	if err := store.SavePending(cached); err != nil {
		t.Fatal(err)
	}
	r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/fake/brew" && slices.Contains(spec.Args, "upgrade") {
			writeTxTestApp(t, path, "probe", "org.example.lab", "1.0.1")
			return runner.Result{}, true
		}
		return runner.Result{}, false
	})
	res := RunTick(t.Context(), TickDeps{
		Store: store, Config: cfg, Runner: r, BrewBin: "/fake/brew", BrewPrefix: filepath.Join(root, "homebrew"),
		Now: func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Online: true, Allowed: true, ApplyAllowed: true}
		},
	})
	if res.ExitCode != 0 || res.RanSmartApply || len(res.StagedApplied) != 1 {
		t.Fatalf("unexpected tick: %+v", res)
	}
	p, err := store.LoadPending()
	if err != nil || p == nil || len(p.AutoAppliedRecent) != 1 || p.AutoAppliedRecent[0].New != "1.0.1" {
		t.Fatalf("no completed update: %v %+v", err, p)
	}
	proj := triage.FromPending(p, nil, now)
	if p.TotalPending != 0 || len(proj.Actionable()) != 0 || len(p.Entries) != 0 || len(p.OutdatedCasks) != 0 ||
		len(p.DeferredRunning) != 0 || p.PrefetchedCount != 0 || p.EstApplySec != 0 {
		t.Fatalf("the installed cask still appears pending: %+v", p)
	}
	if p.Incomplete || !p.CheckedAt.Equal(ds.LastScanAt) {
		t.Fatalf("healthy staged apply must keep prior complete scan intact without counting as new scan: incomplete=%v checkedAt=%v want=%v", p.Incomplete, p.CheckedAt, ds.LastScanAt)
	}
}

func TestStagedApplyWithoutPriorScanMarksIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name        string
		seedPending *state.PendingStatus
	}{
		{name: "nil pending", seedPending: nil},
		{name: "zero CheckedAt", seedPending: &state.PendingStatus{Mode: "smart-apply"}},
		{name: "already incomplete prior scan", seedPending: &state.PendingStatus{Mode: "smart-apply", CheckedAt: time.Date(2026, 12, 13, 11, 45, 0, 0, time.UTC), Incomplete: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			path := filepath.Join(root, "Applications", "Lab.app")
			t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+filepath.Dir(path))
			writeTxTestApp(t, path, "probe", "org.example.lab", "1.0.0")
			cfg := config.Default()
			cfg.Schedule.Mode = "smart-apply"
			cfg.Schedule.NotifyPolicy = "off"
			store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
			now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
			ds := state.NewDaemonState()
			ds.LastScanAt = now.Add(-15 * time.Minute)
			ds.StagedCasks["lab"] = state.StagedCask{
				Token: "lab", AppName: "Lab.app", SafeAuto: true,
				OldVer: "1.0.0", NewVer: "1.0.1", ClosedSince: now.Add(-6 * time.Minute),
			}
			if err := store.SaveDaemonState(ds); err != nil {
				t.Fatal(err)
			}
			if tc.seedPending != nil {
				if err := store.SavePending(tc.seedPending); err != nil {
					t.Fatal(err)
				}
			}
			r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
				if spec.Name == "/fake/brew" && slices.Contains(spec.Args, "upgrade") {
					writeTxTestApp(t, path, "probe", "org.example.lab", "1.0.1")
					return runner.Result{}, true
				}
				return runner.Result{}, false
			})
			res := RunTick(t.Context(), TickDeps{
				Store: store, Config: cfg, Runner: r, BrewBin: "/fake/brew", BrewPrefix: filepath.Join(root, "homebrew"),
				Now: func() time.Time { return now },
				EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
					return GuardResult{Online: true, Allowed: true, ApplyAllowed: true}
				},
			})
			if res.ExitCode != 0 || res.RanSmartApply || len(res.StagedApplied) != 1 {
				t.Fatalf("unexpected tick: %+v", res)
			}
			p, err := store.LoadPending()
			if err != nil || p == nil || !p.Incomplete {
				t.Fatalf("expected Incomplete=true for %s, got err=%v pending=%+v", tc.name, err, p)
			}
		})
	}
}

func TestStagedApplyPreservesOtherResults(t *testing.T) {
	now := time.Now()
	checked := now.Add(-time.Hour)
	applied := []state.Change{{Group: "Casks", Name: "demo", New: "2.0", AutoApplied: true}}
	cache := &state.PendingStatus{
		CheckedAt: checked, LastGuardAt: checked, SkippedReason: "offline", Mode: "smart-apply",
		Incomplete: true, PrefetchedCount: 2, TotalPending: 4, LastRollbackNote: "previous recovery",
		Entries: []state.PendingEntry{
			{Kind: "cask", Name: "demo", Version: "2.0", Cached: true, Running: true},
			{Kind: "formula", Name: "demo", Version: "2.0", Cached: true, HighCVE: true},
			{Kind: "cask", Name: "demo", Version: "2.1"},
			{Kind: "cask", Name: "another", Version: "2.0"},
		},
	}
	got, proj, err := SyncDaemonPending(nil, cache, nil, nil, applied, nil, now)
	if err != nil || got.TotalPending != 3 || len(proj.Actionable()) != 3 || len(got.Entries) != 3 || got.PrefetchedCount != 1 {
		t.Fatalf("pending count mismatch: %v %+v", err, got)
	}
	if got.Entries[0].Kind != "formula" || got.Entries[1].Version != "2.1" || got.Entries[2].Name != "another" ||
		got.Security == nil || !got.Incomplete || got.Mode != cache.Mode || got.LastRollbackNote != "previous recovery" ||
		!got.CheckedAt.Equal(checked) || !got.LastGuardAt.Equal(checked) || got.SkippedReason != "offline" {
		t.Fatalf("unrelated status data lost: %+v", got)
	}
}

func TestStagedApplyLegacyAndNoScan(t *testing.T) {
	now := time.Now()
	cache := &state.PendingStatus{TotalPending: 2, OutdatedCasks: []string{"demo"}, PrefetchedCount: 1, Incomplete: true}
	got, _, err := SyncDaemonPending(nil, cache, nil, nil, []state.Change{{Name: "demo", New: "2.0"}}, nil, now)
	if err != nil || got.TotalPending != 1 || len(got.OutdatedCasks) != 0 || got.PrefetchedCount != 0 ||
		!got.CheckedAt.IsZero() || len(triage.FromPending(got, nil, now).Actionable()) != 1 {
		t.Fatalf("legacy residual count or missing timestamp lost: %v %+v", err, got)
	}
}
