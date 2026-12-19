package automate

import (
	"context"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestStagedTickRefreshesExpiredSnooze(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.NotifyPolicy = "off"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	checked := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ds := state.NewDaemonState()
	ds.LastScanAt = checked
	ds.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", SafeAuto: true}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	rules := state.NewRuleSet()
	expires := checked.Add(15 * time.Minute)
	rules.SetSnooze(state.SnoozeRule{Key: "cask:demo", Until: expires})
	if err := store.SaveRules(rules); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt: checked, SnoozedCount: 1,
		Entries: []state.PendingEntry{{Kind: "cask", Name: "demo", Version: "2", Installable: true}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{expires.Add(-time.Second), expires} {
		tick := RunTick(t.Context(), TickDeps{
			Config: cfg, Store: store, BrewBin: "/fixture/brew",
			Now: func() time.Time { return now },
			EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
				return GuardResult{Allowed: true, ApplyAllowed: true, Online: true, Context: SystemContext{RunningApps: NewRunningSet("Demo.app")}}
			},
		})
		p, err := store.LoadPending()
		if err != nil || p == nil || tick.ExitCode != 0 || tick.RanSmartApply || tick.RanPrefetch || !p.CheckedAt.Equal(checked) {
			t.Fatal("unexpected scan or missing prior state")
		}
		want := 0
		if !now.Before(expires) {
			want = 1
		}
		if p.TotalPending != want || p.SnoozedCount != 1-want {
			t.Fatalf("got %d pending, %d snoozed; want %d pending", p.TotalPending, p.SnoozedCount, want)
		}
	}
}
