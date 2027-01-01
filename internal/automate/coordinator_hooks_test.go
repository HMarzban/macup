package automate

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type hookTick struct {
	store   *state.Store
	deps    TickDeps
	now     time.Time
	calls   []string // "hook", "brew upgrade", "smart-apply", "prefetch"
	hookErr error
}

func newHookTick(t *testing.T, staged, scanDue bool) *hookTick {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	app := filepath.Join(root, "Applications", "Lab.app")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+filepath.Dir(app))
	if staged {
		writeTxTestApp(t, app, "probe", "org.example.lab", "1.0.0")
	}
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.NotifyPolicy = "off"
	h := &hookTick{
		store: state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10),
		now:   time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	}
	ds := state.NewDaemonState()
	ds.LastScanAt = h.now.Add(-15 * time.Minute)
	if scanDue {
		ds.LastScanAt = h.now.Add(-48 * time.Hour)
	}
	if staged {
		ds.StagedCasks["lab"] = state.StagedCask{
			Token: "lab", AppName: "Lab.app", SafeAuto: true,
			OldVer: "1.0.0", NewVer: "1.0.1", ClosedSince: h.now.Add(-6 * time.Minute),
		}
	}
	if err := h.store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/fake/brew" && slices.Contains(spec.Args, "upgrade") {
			h.calls = append(h.calls, "brew upgrade")
			writeTxTestApp(t, app, "probe", "org.example.lab", "1.0.1")
		}
		return runner.Result{}, spec.Name == "/fake/brew"
	})
	h.deps = TickDeps{
		Store: h.store, Config: cfg, Runner: r, BrewBin: "/fake/brew", BrewPrefix: root + "/homebrew",
		Now: func() time.Time { return h.now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Online: true, Allowed: true, ApplyAllowed: true}
		},
		BeforeApply: func(context.Context) error {
			h.calls = append(h.calls, "hook")
			return h.hookErr
		},
		RunPrefetch: func(context.Context, *state.RuleSet) TickPrefetchResult {
			h.calls = append(h.calls, "prefetch")
			return TickPrefetchResult{}
		},
		RunSmartApply: func(context.Context, *state.RuleSet, *state.DaemonState, GuardResult, map[string]bool, time.Time) TickSmartApplyResult {
			h.calls = append(h.calls, "smart-apply")
			return TickSmartApplyResult{Pending: &state.PendingStatus{CheckedAt: h.now}}
		},
	}
	return h
}

func TestFailedPreRunStopsEveryBackgroundChange(t *testing.T) {
	for _, tc := range []struct {
		name            string
		staged, scanDue bool
	}{
		{"staged app apply", true, false},
		{"smart-apply scan", false, true},
		{"both", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHookTick(t, tc.staged, tc.scanDue)
			h.hookErr = errors.New("hook exited 1: backup failed")
			res := RunTick(t.Context(), h.deps)
			if !slices.Equal(h.calls, []string{"hook"}) {
				t.Fatalf("calls = %v, want only the hook", h.calls)
			}
			if res.ExitCode != 1 || res.BlockedBy == nil || !strings.Contains(res.BlockedBy.Error(), "backup failed") {
				t.Fatalf("tick result: %+v", res)
			}
			ds, err := h.store.LoadDaemonState()
			if err != nil || !ds.NextEligibleAt.After(h.now) {
				t.Fatalf("a failing hook must back off: %v next=%v", err, ds.NextEligibleAt)
			}
			if tc.staged {
				if _, kept := ds.StagedCasks["lab"]; !kept {
					t.Fatal("the staged cask must stay queued")
				}
			}
			if ds.LastScanAt.Equal(h.now) || ds.LastApplyAt.Equal(h.now) {
				t.Fatalf("nothing ran, but the scan or apply was recorded: %+v", ds)
			}
			// The next 15-minute tick waits for the backoff instead of running the hook again.
			h.calls = nil
			h.now = h.now.Add(time.Minute)
			RunTick(t.Context(), h.deps)
			if len(h.calls) != 0 {
				t.Fatalf("hook retried during backoff: %v", h.calls)
			}
		})
	}
}

func TestPreRunRunsOncePerTickAndOnlyBeforeChanges(t *testing.T) {
	h := newHookTick(t, true, true)
	RunTick(t.Context(), h.deps)
	if !slices.Equal(h.calls, []string{"hook", "brew upgrade", "smart-apply"}) {
		t.Fatalf("calls = %v", h.calls)
	}
	for _, tc := range []struct {
		name  string
		setup func(*hookTick)
		want  []string
	}{
		{"prefetch mode", func(h *hookTick) { h.deps.Mode = "prefetch" }, []string{"prefetch"}},
		{"guard allows no apply", func(h *hookTick) {
			h.deps.EvalGuards = func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
				return GuardResult{Online: true, Allowed: true}
			}
		}, []string{"prefetch"}},
		{"nothing due", func(*hookTick) {}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHookTick(t, false, tc.want != nil)
			tc.setup(h)
			RunTick(t.Context(), h.deps)
			if !slices.Equal(h.calls, tc.want) {
				t.Fatalf("calls = %v, want %v", h.calls, tc.want)
			}
		})
	}
}

func TestFailedPreRunIsReportedWithoutACachedCheck(t *testing.T) {
	h := newHookTick(t, false, true)
	h.hookErr = errors.New("hook exited 1")
	h.deps.Config.Schedule.NotifyPolicy = config.Default().Schedule.NotifyPolicy
	sent := 0
	h.deps.SendNotify = func(context.Context, runner.Runner, Notification, NotifierConfig) (bool, error) {
		sent++
		return true, nil
	}
	if res := RunTick(t.Context(), h.deps); !res.Notified || sent != 1 {
		t.Fatalf("sent %d alerts, tick %+v", sent, res)
	}
	if pending, err := h.store.LoadPending(); err != nil || !pending.Incomplete {
		t.Fatalf("pending = %+v, %v; want an incomplete check", pending, err)
	}
}
