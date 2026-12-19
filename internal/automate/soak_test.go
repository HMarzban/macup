package automate

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// Simulate 72 hours of independent launchd invocations. Each tick reopens
// the same files. Only the clock, host probes and external work are simulated.
func TestAutopilot72HourSoak(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.Hour = -1
	cfg.Schedule.IntervalHours = 6
	cfg.Schedule.NotifyPolicy = "actionable"
	cfg.Schedule.QuietStart, cfg.Schedule.QuietEnd = "", ""

	openStore := func() *state.Store { return state.NewStore(cfg.StateDir, cfg.LogDir, 20, 15) }
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	initial := state.NewDaemonState()
	initial.RecordStrike("cask:editor", "2.1", "rollback", true, start.Add(-time.Hour))
	initial.PreferredTerminal = "iTerm.app"
	initial.LastGreetingHash = "already-seen"
	initial.CustomStepLastRun["local"] = start.Add(-time.Hour)
	if err := openStore().SaveDaemonState(initial); err != nil {
		t.Fatal(err)
	}
	rules := state.NewRuleSet()
	rules.Snoozes["formula:jq"] = state.SnoozeRule{Key: "formula:jq", CreatedAt: start, Until: start.Add(24 * time.Hour)}
	rules.Policies["cask:editor"] = state.PolicyManualOnly
	if err := openStore().SaveRules(rules); err != nil {
		t.Fatal(err)
	}

	var guards, smart, prefetch, hygiene, notified []int
	var tick int
	now := func() time.Time { return start.Add(time.Duration(tick) * 15 * time.Minute) }
	pending := func() *state.PendingStatus {
		return &state.PendingStatus{
			CheckedAt: now(), Mode: "smart-apply", TotalPending: 2,
			Entries: []state.PendingEntry{
				{Kind: "formula", Name: "jq", Version: "1.8", Installable: true},
				{Kind: "cask", Name: "editor", Version: "2.1", Installable: true},
			},
		}
	}
	deps := TickDeps{
		Config: cfg, AcquireLock: true, Now: now,
		Runner: &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
			t.Fatalf("tick %d attempted external command %q", tick, spec.Name)
			return runner.Result{}
		}},
		EvalGuards: func(_ context.Context, _ runner.Runner, sc config.ScheduleConfig) GuardResult {
			guards = append(guards, tick)
			if tick >= 24 && tick <= 26 {
				return GuardResult{Reason: "offline"}
			}
			if cfg.Team.PrefetchOnly && sc.Mode != "prefetch" {
				t.Fatalf("tick %d ignored team restriction", tick)
			}
			return GuardResult{Allowed: true, Online: true, IsIdleWindow: true, ApplyAllowed: tick != 52}
		},
		RunSmartApply: func(_ context.Context, r *state.RuleSet, ds *state.DaemonState,
			_ GuardResult, _ map[string]bool, at time.Time) TickSmartApplyResult {
			smart = append(smart, tick)
			if cfg.Team.PrefetchOnly || !at.Equal(now()) || r.PolicyFor("cask:editor") != state.PolicyManualOnly ||
				!ds.IsQuarantined("cask:editor", "2.1") {
				t.Fatalf("tick %d smart-apply lost its clock or protections", tick)
			}
			if tick == 172 {
				return TickSmartApplyResult{NetworkAbort: true, CaptivePortal: true}
			}
			return TickSmartApplyResult{
				Pending:       pending(),
				DeferredCasks: []state.DeferredCask{{Cask: "editor", AppName: "Editor", New: "2.1", Old: "2.0", Cached: true, SafeAutoApply: true}},
			}
		},
		RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
			prefetch = append(prefetch, tick)
			return TickPrefetchResult{Pending: pending(), Plan: &state.PrefetchPlan{GeneratedAt: now()}}
		},
		SendNotify: func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) {
			notified = append(notified, tick)
			return true, nil
		},
	}

	var lastCheck, lastTick time.Time
	for tick = 0; tick < 72*4; tick++ {
		// Team policy covers two scheduled scans. Off covers two more.
		cfg.Team.PrefetchOnly = tick >= 76 && tick < 124
		cfg.Schedule.Mode = "smart-apply"
		off := tick >= 124 && tick < 172
		if off {
			cfg.Schedule.Mode = "off"
		}
		deps.Store = openStore()
		result := RunTick(t.Context(), deps)
		if result.ExitCode != 0 || result.NetworkAborted != (tick == 172) || len(result.StagedApplied) != 0 {
			t.Fatalf("tick %d: %+v", tick, result)
		}
		if off {
			if result.SkippedReason != "mode is off" {
				t.Fatalf("off tick %d: %+v", tick, result)
			}
		} else {
			lastTick = now()
		}
		if result.RanHygiene {
			hygiene = append(hygiene, tick)
		}
		if (result.RanSmartApply || result.RanPrefetch) && !result.NetworkAborted {
			lastCheck = now()
		}

		ds, err := openStore().LoadDaemonState()
		if err != nil {
			t.Fatal(err)
		}
		if !ds.LastTickAt.Equal(lastTick) || !ds.LastScanAt.Equal(lastCheck) || len(ds.StagedCasks) != 0 ||
			ds.PreferredTerminal != "iTerm.app" || ds.LastGreetingHash != "already-seen" || !ds.CustomStepLastRun["local"].Equal(start.Add(-time.Hour)) {
			t.Fatalf("tick %d damaged persisted state: %+v", tick, ds)
		}
		// The third failed probe delays the next guard check for 30 minutes.
		offline := tick >= 24 && tick < 28 || tick == 172
		if ds.WasOffline != offline || (ds.BackoffLevel > 0) != offline || ds.NextEligibleAt.IsZero() == offline {
			t.Fatalf("tick %d: incorrect backoff: %+v", tick, ds)
		}
		p, err := openStore().LoadPending()
		wantSnoozed := 0
		if lastCheck.Before(start.Add(24 * time.Hour)) {
			wantSnoozed = 1
		}
		if err != nil || !p.CheckedAt.Equal(lastCheck) || len(p.Entries) != 2 || p.SnoozedCount != wantSnoozed {
			t.Fatalf("tick %d: lost pending data: %+v, %v", tick, p, err)
		}
	}
	for _, check := range []struct {
		name      string
		got, want []int
	}{
		{"guards", guards, []int{0, 24, 25, 26, 28, 52, 76, 100, 172, 173, 197, 221, 245, 269}},
		{"smart", smart, []int{0, 28, 172, 173, 197, 221, 245, 269}},
		{"prefetch", prefetch, []int{52, 76, 100}},
		{"hygiene", hygiene, []int{0}},
		{"notifications", notified, []int{0, 100}}, // snooze expired after the first day
	} {
		if !slices.Equal(check.got, check.want) {
			t.Errorf("%s ticks = %v, want %v", check.name, check.got, check.want)
		}
	}
}
