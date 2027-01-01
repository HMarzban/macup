package automate

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

var mergeSeedAt = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

// seedFindings caches an App Store update, a brew cask and a rollback note.
func seedFindings(t *testing.T, store *state.Store) {
	t.Helper()
	rec := &state.RunRecord{DryRun: true, Result: "ok", End: mergeSeedAt, Steps: []state.StepRecord{
		{ID: "brew-upgrade", Status: state.StatusOK, Details: []string{"cask editor: 1.0 -> 2.0"}},
		{ID: "mas", Status: state.StatusOK, PendingUpdates: 1, Details: []string{"Keynote (14.1)"}},
	}}
	p := triage.FromRun(rec, nil, mergeSeedAt).ToPendingStatus(triage.PendingOpts{Mode: "check", CheckedAt: mergeSeedAt})
	p.LastRollbackNote = "jq rolled back & quarantined"
	if err := store.SavePending(p); err != nil {
		t.Fatal(err)
	}
}

func cachedNames(t *testing.T, store *state.Store) []string {
	t.Helper()
	p, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range p.Entries {
		names = append(names, e.Kind+":"+e.Name)
	}
	slices.Sort(names)
	return names
}

func TestDaemonTickKeepsWhatItDidNotScan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, mode := range []string{"prefetch", "smart-apply"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.Default()
			cfg.Schedule.Mode = mode
			store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
			seedFindings(t, store)
			now := mergeSeedAt.Add(26 * time.Hour)
			// The background pass lists brew only; the App Store step is interactive.
			scan := &state.RunRecord{Result: "ok", End: now, SelectedSteps: 1, TotalSteps: 2, Steps: []state.StepRecord{
				{ID: "brew-upgrade", Status: state.StatusOK},
				{ID: "mas", Status: state.StatusSkip, Summary: "skipped (safe-apply: interactive-only)"},
			}}
			fresh := func() *state.PendingStatus {
				return triage.FromRun(scan, nil, now).ToPendingStatus(triage.PendingOpts{Mode: mode, CheckedAt: now})
			}
			res := RunTick(t.Context(), TickDeps{
				Config: cfg, Store: store, Force: true, Now: func() time.Time { return now },
				EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
					return GuardResult{Allowed: true, Online: true, ApplyAllowed: true}
				},
				RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
					return TickPrefetchResult{Pending: fresh(), Plan: &state.PrefetchPlan{GeneratedAt: now}}
				},
				RunSmartApply: func(context.Context, *state.RuleSet, *state.DaemonState, GuardResult, map[string]bool, time.Time) TickSmartApplyResult {
					return TickSmartApplyResult{Record: scan, Pending: fresh()}
				},
				SendNotify: func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) { return true, nil },
			})
			if res.ExitCode != 0 {
				t.Fatalf("tick: %+v", res)
			}
			if got := cachedNames(t, store); !slices.Equal(got, []string{"mas:Keynote (14.1)"}) {
				t.Fatalf("entries = %v, want the App Store item only", got)
			}
			p, _ := store.LoadPending()
			if p.LastRollbackNote == "" {
				t.Fatal("the rollback note was dropped before anyone saw it")
			}
		})
	}
}

func TestSyncPendingFromRunMergesLiveRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := mergeSeedAt.Add(time.Hour)
	only := func() *state.RunRecord {
		return &state.RunRecord{Result: "ok", End: now, SelectedSteps: 1, TotalSteps: 2, Steps: []state.StepRecord{
			{ID: "brew-upgrade", Status: state.StatusSkip, Summary: "not selected"},
			{ID: "mas", Status: state.StatusSkip, Summary: "not selected"},
			{ID: "npm-global", Status: state.StatusOK},
		}}
	}
	t.Run("--only keeps the rest", func(t *testing.T) {
		store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
		seedFindings(t, store)
		if _, _, err := SyncPendingFromRun(store, only(), nil, "manual", false, now); err != nil {
			t.Fatal(err)
		}
		if got := cachedNames(t, store); !slices.Equal(got, []string{"cask:editor", "mas:Keynote (14.1)"}) {
			t.Fatalf("entries = %v", got)
		}
	})
	t.Run("network drop keeps everything but what was upgraded", func(t *testing.T) {
		store := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
		seedFindings(t, store)
		rec := only()
		rec.Steps = []state.StepRecord{
			{ID: "brew-upgrade", Status: state.StatusWarn, Changes: []state.Change{{Group: "Casks", Name: "editor", Old: "1.0", New: "2.0"}}},
			{ID: "mas", Status: state.StatusOK},
		}
		if _, _, err := SyncPendingFromRun(store, rec, nil, "manual", false, now, SyncOpts{NetworkAborted: true}); err != nil {
			t.Fatal(err)
		}
		if got := cachedNames(t, store); !slices.Equal(got, []string{"mas:Keynote (14.1)"}) {
			t.Fatalf("entries = %v", got)
		}
		p, _ := store.LoadPending()
		if !p.Incomplete || !p.CheckedAt.Equal(mergeSeedAt) || p.Sources[state.SourceMAS].State != state.SourceFailed {
			t.Fatalf("aborted run read as a clean check: %+v", p)
		}
	})
}

func TestGreetingSaysWhenTheCacheCannotBeTrusted(t *testing.T) {
	t.Parallel()
	ds := state.NewDaemonState()
	p := &state.PendingStatus{CheckedAt: mergeSeedAt}
	now := mergeSeedAt.Add(time.Hour)
	if line, _ := BuildGreetingLine(p, nil, ds, now, true); line != "" {
		t.Fatalf("clean cache greeted: %q", line)
	}
	line, hash := BuildGreetingLine(p, nil, ds, now, true, "stale check")
	if line != "macup: stale check - run macup check" || hash == "" {
		t.Fatalf("greeting = %q (hash %q)", line, hash)
	}
	ds.LastGreetingHash = hash
	if again, _ := BuildGreetingLine(p, nil, ds, now, true, "stale check"); again != "" {
		t.Fatalf("greeting repeated: %q", again)
	}
}
