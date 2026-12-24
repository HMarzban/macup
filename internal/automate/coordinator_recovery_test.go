package automate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestTickNotificationUsesDeliveryTime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		startHour int
		want      bool
	}{{21, false}, {7, true}} {
		cfg := config.Default()
		cfg.Schedule.Mode = "prefetch"
		cfg.Schedule.QuietStart, cfg.Schedule.QuietEnd = "22:00", "08:00"
		cfg.Schedule.NotifyPolicy = "actionable"
		store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
		now := time.Date(2026, 12, 12, tc.startHour, 59, 0, 0, time.UTC)
		count := 0
		res := RunTick(t.Context(), TickDeps{
			Config: cfg, Store: store, Now: func() time.Time { return now },
			EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
				return GuardResult{Allowed: true, Online: true}
			},
			RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
				now = now.Add(2 * time.Minute)
				return TickPrefetchResult{Pending: &state.PendingStatus{CheckedAt: now, OutdatedFormulae: []string{"jq"}}}
			},
			SendNotify: func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) {
				count++
				return true, nil
			},
		})
		ds, err := store.LoadDaemonState()
		if err != nil || res.ExitCode != 0 || res.Notified != tc.want ||
			(tc.want && (count != 1 || !ds.LastNotifyAt.Equal(now))) ||
			(!tc.want && (count != 0 || !ds.LastNotifyAt.IsZero() || ds.LastNotifyHash != "")) {
			t.Errorf("finished at %v: result=%+v, deliveries=%d, last=%v, err=%v", now, res, count, ds.LastNotifyAt, err)
		}
	}
}

func TestTickNotificationRetryAfterError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, sent := range []bool{false, true} {
		cfg := config.Default()
		cfg.Schedule.Mode = "prefetch"
		cfg.Schedule.NotifyPolicy = "actionable"
		now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)
		count := 0
		deps := TickDeps{
			Config: cfg, Store: state.NewStore(t.TempDir(), t.TempDir(), 10, 10),
			Force: true, Now: func() time.Time { return now },
			EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
				return GuardResult{Allowed: true, Online: true}
			},
			RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
				return TickPrefetchResult{Pending: &state.PendingStatus{CheckedAt: now, OutdatedFormulae: []string{"jq"}}}
			},
			SendNotify: func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) {
				count++
				return sent, os.ErrPermission
			},
		}
		first := RunTick(t.Context(), deps)
		now = now.Add(time.Hour)
		second := RunTick(t.Context(), deps)
		if first.ExitCode != 0 || second.ExitCode != 0 || first.Notified != sent || second.Notified ||
			(sent && count != 1) || (!sent && count != 2) {
			t.Fatalf("sent=%v attempts=%d first=%+v second=%+v", sent, count, first, second)
		}
	}
}

func TestTickFailedCacheWriteRetries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, file := range []string{"plan.json", "pending.json"} {
		t.Run(file, func(t *testing.T) {
			cfg := config.Default()
			cfg.Schedule.Mode = "prefetch"
			cfg.Schedule.QuietStart, cfg.Schedule.QuietEnd = "", ""
			cfg.Schedule.NotifyPolicy = "actionable"
			store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
			path := store.PlanPath()
			if file == "pending.json" {
				path = store.PendingPath()
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
			var log bytes.Buffer
			deps := TickDeps{
				Config: cfg, Store: store, Log: &log, Now: func() time.Time { return now },
				EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
					return GuardResult{Allowed: true, Online: true}
				},
				RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
					return TickPrefetchResult{
						Pending: &state.PendingStatus{CheckedAt: now, OutdatedFormulae: []string{"jq"}, TotalPending: 1},
						Plan:    &state.PrefetchPlan{GeneratedAt: now},
					}
				},
				SendNotify: func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) { return true, nil },
			}
			res := RunTick(t.Context(), deps)
			ds, err := store.LoadDaemonState()
			if err != nil || res.ExitCode != 1 || !strings.Contains(log.String(), "cannot save") || !ds.LastScanAt.IsZero() || !ds.NextEligibleAt.After(now) || res.Notified {
				t.Fatalf("cache failure lost: result=%+v, state=%+v, err=%v, log=%q", res, ds, err, log.String())
			}
			now = now.Add(time.Minute)
			if RunTick(t.Context(), deps).RanPrefetch {
				t.Fatal("prefetch retried during backoff")
			}
			now = ds.NextEligibleAt
			if retry := RunTick(t.Context(), deps); !retry.RanPrefetch || retry.ExitCode != 1 {
				t.Fatalf("retry during persistent failure: %+v", retry)
			}
			ds, err = store.LoadDaemonState()
			if err != nil || ds.BackoffLevel != 2 || !ds.NextEligibleAt.Equal(now.Add(15*time.Minute)) {
				t.Fatalf("persistent failure did not increase backoff: %+v, err=%v", ds, err)
			}
			now = ds.NextEligibleAt
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			res = RunTick(t.Context(), deps)
			ds, err = store.LoadDaemonState()
			if err != nil || res.ExitCode != 0 || !res.RanPrefetch || !res.Notified || !ds.LastScanAt.Equal(now) || !ds.NextEligibleAt.IsZero() {
				t.Fatalf("cache retry failed: result=%+v, state=%+v, err=%v", res, ds, err)
			}
		})
	}
}

func TestTickCancellationPreservesInventoryAndRecoveries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, mode := range []string{"prefetch", "smart-apply"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.Default()
			cfg.Schedule.Mode = mode
			store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
			now := time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC)
			last := now.Add(-10 * time.Hour)
			if err := store.SavePending(&state.PendingStatus{CheckedAt: last, OutdatedFormulae: []string{"jq"}}); err != nil {
				t.Fatal(err)
			}
			if err := store.SavePlan(&state.PrefetchPlan{GeneratedAt: last}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res := RunTick(ctx, TickDeps{
				Config: cfg, Store: store, Now: func() time.Time { return now },
				EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
					return GuardResult{Allowed: true, Online: true, ApplyAllowed: true, IsIdleWindow: true}
				},
				RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
					cancel()
					return TickPrefetchResult{Pending: &state.PendingStatus{CheckedAt: now, Incomplete: true}, Plan: &state.PrefetchPlan{GeneratedAt: now}}
				},
				RunSmartApply: func(_ context.Context, _ *state.RuleSet, ds *state.DaemonState, _ GuardResult, _ map[string]bool, _ time.Time) TickSmartApplyResult {
					ds.RecordStrike("cask:editor", "2", "rolled back", true, now)
					cancel()
					return TickSmartApplyResult{
						Record:     &state.RunRecord{Result: "interrupted", TotalChanges: 1},
						Pending:    &state.PendingStatus{CheckedAt: now, Incomplete: true, AutoAppliedRecent: []state.Change{{Name: "curl"}}},
						RolledBack: []string{"editor"},
					}
				},
				SendNotify: func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) { return true, nil },
			})
			ds, err := store.LoadDaemonState()
			p, perr := store.LoadPending()
			plan, plerr := store.LoadPlan()
			if err != nil || perr != nil || plerr != nil {
				t.Fatalf("loading state: %v, %v, %v", err, perr, plerr)
			}
			if res.ExitCode == 0 || res.Notified || res.RanHygiene || !ds.LastScanAt.IsZero() || !p.CheckedAt.Equal(last) || len(p.OutdatedFormulae) != 1 || !plan.GeneratedAt.Equal(last) {
				t.Fatalf("cancelled scan lost prior results: tick=%+v state=%+v pending=%+v plan=%+v", res, ds, p, plan)
			}
			if mode == "smart-apply" && (!p.Incomplete || len(p.AutoAppliedRecent) != 1 || p.AutoAppliedRecent[0].Name != "curl" || p.LastRollbackNote == "" || !ds.IsQuarantined("cask:editor", "2") || !ds.LastApplyAt.Equal(now)) {
				t.Fatalf("cancelled scan lost actual changes: tick=%+v state=%+v pending=%+v", res, ds, p)
			}
		})
	}
}

func TestDailySlotFollowsLocalClockAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	sc := config.ScheduleConfig{Mode: "prefetch", Hour: 9, Minute: 15}
	for _, date := range []string{"2026-03-07", "2026-10-31"} {
		now, err := time.ParseInLocation("2006-01-02 15:04", date+" 09:15", loc)
		if err != nil {
			t.Fatal(err)
		}
		want := now.AddDate(0, 0, 1)
		ds := state.NewDaemonState()
		if due, next, _ := ShouldRunScan(now, sc, ds, false); !due || !next.Equal(want) {
			t.Errorf("tick %s due=%v next=%v want %v", date, due, next, want)
		}
		ds.LastScanAt = now
		if next := NextScheduledRun(now, sc, ds); !next.Equal(want) {
			t.Errorf("status %s next=%v want %v", date, next, want)
		}
	}
}

func TestCoordinatorResetsBackoffWithoutPendingStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.LogDir = ""
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.IntervalHours = 6
	store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)

	ds := state.NewDaemonState()
	ds.LastScanAt = now.Add(-1 * time.Hour) // scan not due yet
	ds.BackoffLevel = 2
	ds.LastGuardReason = "on battery power"
	ds.NextEligibleAt = now
	ds.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0", SafeAuto: true}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}

	res := RunTick(t.Context(), TickDeps{
		Config:  cfg,
		Store:   store,
		BrewBin: "/fake/brew",
		Now:     func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{
				Allowed: true, Online: true, ApplyAllowed: true,
				Context: SystemContext{RunningApps: NewRunningSet("Demo")},
			}
		},
	})
	if res.ExitCode != 0 {
		t.Fatalf("unexpected tick failure: %+v", res)
	}
	after, err := store.LoadDaemonState()
	if err != nil {
		t.Fatal(err)
	}
	if after.BackoffLevel != 0 || !after.NextEligibleAt.IsZero() || after.LastGuardReason != "" {
		t.Fatalf("expected backoff cleared when tick succeeded without pending.json, got %+v", after)
	}
}

func TestCoordinatorPrunesExpiredRollbacksOnScanTickNotNoOp(t *testing.T) {
	for _, mode := range []string{"prefetch", "smart-apply"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			cfg := config.Default()
			cfg.LogDir = ""
			cfg.Schedule.Mode = mode
			cfg.Schedule.IntervalHours = 6
			cfg.Schedule.NotifyPolicy = "off"
			store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
			now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)

			// Recent scan & recent weekly hygiene -> scan not due, weekly hygiene not due for ~7d.
			ds := state.NewDaemonState()
			ds.LastScanAt = now.Add(-1 * time.Hour)
			ds.LastHygieneAt = now.Add(-1 * time.Hour)
			if err := store.SaveDaemonState(ds); err != nil {
				t.Fatal(err)
			}

			expiredDir := filepath.Join(store.RollbacksDir(), "cow-expired-active")
			if err := os.MkdirAll(filepath.Join(expiredDir, "Old.app"), 0o700); err != nil {
				t.Fatal(err)
			}
			failedDir := filepath.Join(store.RollbacksDir(), "cow-expired-failed")
			if err := os.MkdirAll(filepath.Join(failedDir, "Keep.app"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, rec := range []*state.RollbackRecord{
				{ID: "expired-active", Kind: "cask", Name: "old", AppName: "Old.app", BackupPath: expiredDir, Status: "active", ExpiresAt: now.Add(-2 * time.Hour)},
				{ID: "expired-failed", Kind: "cask", Name: "keep", AppName: "Keep.app", BackupPath: failedDir, Status: "failed", ExpiresAt: now.Add(-2 * time.Hour)},
				{ID: "fresh-active", Kind: "formula", Name: "jq", Status: "active", ExpiresAt: now.Add(48 * time.Hour)},
			} {
				if err := store.SaveRollback(rec); err != nil {
					t.Fatal(err)
				}
			}

			curNow := now
			deps := TickDeps{
				Config: cfg,
				Store:  store,
				Now:    func() time.Time { return curNow },
				EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
					return GuardResult{Allowed: true, Online: true, ApplyAllowed: true, IsIdleWindow: false}
				},
				RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
					return TickPrefetchResult{
						Pending: &state.PendingStatus{CheckedAt: curNow},
						Plan:    &state.PrefetchPlan{GeneratedAt: curNow},
					}
				},
				RunSmartApply: func(context.Context, *state.RuleSet, *state.DaemonState, GuardResult, map[string]bool, time.Time) TickSmartApplyResult {
					return TickSmartApplyResult{
						Record:  &state.RunRecord{Result: "ok"},
						Pending: &state.PendingStatus{CheckedAt: curNow},
					}
				},
			}

			// 1. Fast no-op tick must NOT prune rollbacks.
			noOp := RunTick(t.Context(), deps)
			if noOp.RanPrefetch || noOp.RanSmartApply || noOp.RanHygiene || len(store.ListRollbacks()) != 3 {
				t.Fatalf("no-op tick touched rollbacks: res=%+v count=%d", noOp, len(store.ListRollbacks()))
			}
			if _, err := os.Stat(expiredDir); err != nil {
				t.Fatalf("no-op tick removed expired backup dir: %v", err)
			}

			// 2. Next scan tick (+7h, still ~6.7d before weekly hygiene) prunes expired active backup
			// while preserving intact "failed" and unexpired rollbacks.
			curNow = now.Add(7 * time.Hour)
			scan := RunTick(t.Context(), deps)
			if scan.ExitCode != 0 || scan.RanHygiene || (!scan.RanPrefetch && !scan.RanSmartApply) {
				t.Fatalf("scan tick unexpected result: %+v", scan)
			}
			if _, err := os.Stat(expiredDir); !os.IsNotExist(err) {
				t.Fatalf("expected expired active backup dir pruned on scan tick, stat err=%v", err)
			}
			if _, err := os.Stat(filepath.Join(failedDir, "Keep.app")); err != nil {
				t.Fatalf("intact failed backup must be preserved on scan tick: %v", err)
			}
			rem := store.ListRollbacks()
			if len(rem) != 2 {
				t.Fatalf("expected 2 remaining rollbacks (failed + fresh), got %d: %+v", len(rem), rem)
			}
		})
	}
}

func TestCoordinatorPreservesBackoffWhenStagedApplyFailsWithoutEviction(t *testing.T) {
	for _, withPending := range []bool{false, true} {
		name := "no-pending"
		if withPending {
			name = "with-pending"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			appPath := filepath.Join(root, "Applications", "Demo.app")
			t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+filepath.Dir(appPath))
			writeTxTestApp(t, appPath, "Demo", "com.example.demo", "1.0")

			cfg := config.Default()
			cfg.LogDir = ""
			cfg.Schedule.Mode = "smart-apply"
			cfg.Schedule.IntervalHours = 6
			cfg.Schedule.NotifyPolicy = "off"
			store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
			now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)

			ds := state.NewDaemonState()
			ds.LastScanAt = now.Add(-1 * time.Hour)
			ds.BackoffLevel = 2
			ds.LastGuardReason = "prior backoff"
			ds.NextEligibleAt = now
			ds.StagedCasks["demo"] = state.StagedCask{
				Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0",
				SafeAuto: true, ClosedSince: now.Add(-10 * time.Minute),
			}
			if err := store.SaveDaemonState(ds); err != nil {
				t.Fatal(err)
			}
			if withPending {
				if err := store.SavePending(&state.PendingStatus{
					Mode: "smart-apply", CheckedAt: ds.LastScanAt,
				}); err != nil {
					t.Fatal(err)
				}
			}

			// /bin/ps fails during staged pre-apply check -> fails/defers without evicting staged cask.
			failingPS := &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
				if spec.Name == "/bin/ps" {
					return runner.Result{ExitCode: 1}
				}
				return runner.Result{ExitCode: 0}
			}}
			res := RunTick(t.Context(), TickDeps{
				Config: cfg, Store: store,
				Tx: &TxManager{
					Store: store, Runner: failingPS, BrewPrefix: filepath.Join(root, "brew"), BrewBin: "/fake/brew",
				},
				Now: func() time.Time { return now },
				EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
					return GuardResult{Allowed: true, Online: true, ApplyAllowed: true}
				},
			})
			if res.ExitCode != 0 || len(res.StagedApplied) != 0 {
				t.Fatalf("unexpected tick result: %+v", res)
			}
			after, err := store.LoadDaemonState()
			if err != nil {
				t.Fatal(err)
			}
			if _, stillStaged := after.StagedCasks["demo"]; !stillStaged {
				t.Fatalf("expected staged cask retained on process probe failure")
			}
			if after.BackoffLevel != 2 || !after.NextEligibleAt.Equal(now) {
				t.Fatalf("backoff must NOT be reset when staged apply failed without eviction: %+v", after)
			}
		})
	}
}
