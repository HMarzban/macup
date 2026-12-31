package main

import (
	"context"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/state"
)

// The agent launchd starts is a plain "macup daemon", which exits quietly when
// no scan is due. run-now has to ask for one.
func TestRunNowMakesTheAgentScanAfterARecentOne(t *testing.T) {
	now := time.Now()
	for name, hour := range map[string]int{"interval": -1, "daily time": (now.Hour() + 1) % 24} {
		t.Run(name, func(t *testing.T) {
			cfg, store := scheduleFixture(t)
			cfg.Schedule.Hour = hour
			if err := store.UpdateDaemonState(func(ds *state.DaemonState) {
				ds.LastScanAt = now.Add(-time.Minute)
				ds.RecordBackoff(now, "offline", true)
			}); err != nil {
				t.Fatal(err)
			}
			fake := &launchctlFake{}
			code := cmdSchedule(context.Background(), cfg, store, fake, cliFlags{subcmd: "schedule", subArgs: []string{"run-now"}, plain: true})
			if code != 0 || !fake.did("kickstart") {
				t.Fatalf("code=%d calls=%v", code, fake.calls)
			}
			ds, err := store.LoadDaemonState()
			if err != nil {
				t.Fatal(err)
			}
			if due, _, reason := automate.ShouldRunScan(time.Now(), cfg.Schedule, ds, false); !due {
				t.Fatalf("the started agent would do nothing: %s", reason)
			}
		})
	}
}

func TestRunNowWithAutopilotOffSaysSo(t *testing.T) {
	cfg, store := scheduleFixture(t)
	cfg.Schedule.Mode = "off"
	fake := &launchctlFake{}
	code, stderr := captureStderr(t, func() int {
		return cmdSchedule(context.Background(), cfg, store, fake, cliFlags{subcmd: "schedule", subArgs: []string{"run-now"}, plain: true})
	})
	if code == 0 || fake.did("kickstart") || stderr == "" {
		t.Fatalf("code=%d calls=%v stderr=%q", code, fake.calls, stderr)
	}
}
