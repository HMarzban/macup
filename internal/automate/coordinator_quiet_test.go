package automate

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestAlertsRaisedInQuietHoursAreSentAfterwards(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Date(2026, 12, 10, 23, 0, 0, 0, time.Local)
	var sent []Notification
	rolledBack := []string{"editor"}
	deps := TickDeps{
		Config: cfg, Store: store, Now: func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Allowed: true, ApplyAllowed: true, Online: true}
		},
		RunSmartApply: func(context.Context, *state.RuleSet, *state.DaemonState, GuardResult, map[string]bool, time.Time) TickSmartApplyResult {
			return TickSmartApplyResult{Pending: &state.PendingStatus{CheckedAt: now}, RolledBack: rolledBack}
		},
		SendNotify: func(_ context.Context, _ runner.Runner, n Notification, _ NotifierConfig) (bool, error) {
			sent = append(sent, n)
			return true, nil
		},
	}
	tick := func(at time.Time) {
		t.Helper()
		now = at
		if res := RunTick(t.Context(), deps); res.ExitCode != 0 {
			t.Fatalf("tick at %v: %+v", at, res)
		}
	}

	tick(now)
	rolledBack = nil
	tick(now.Add(time.Hour)) // still quiet
	if len(sent) != 0 {
		t.Fatalf("sent during quiet hours: %+v", sent)
	}
	// 08:30 next morning: no scan is due, but the held alert goes out once.
	tick(time.Date(2026, 12, 11, 8, 30, 0, 0, time.Local))
	if len(sent) != 1 || !strings.Contains(sent[0].Title+sent[0].Subtitle+sent[0].Body, "editor") {
		t.Fatalf("held alert: %+v", sent)
	}
	tick(now.Add(15 * time.Minute))
	tick(now.Add(8 * time.Hour))
	if len(sent) != 1 {
		t.Fatalf("held alert repeated: %+v", sent)
	}
}
