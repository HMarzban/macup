package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// pending.json records "manual" or "check" after a run or check. Every view must
// still report the Autopilot mode from the configuration.
func TestStatusViewsReportTheConfiguredMode(t *testing.T) {
	cases := []struct {
		name, mode, want string
		prefetchOnly     bool
	}{
		{name: "prefetch", mode: "prefetch", want: "prefetch"},
		{name: "off", mode: "off", want: "off"},
		{name: "team limit", mode: "smart-apply", want: "prefetch", prefetchOnly: true},
	}
	for _, c := range cases {
		for _, saved := range []string{"manual", "check"} {
			t.Run(c.name+" after "+saved, func(t *testing.T) {
				tmp := t.TempDir()
				t.Setenv("MACUP_LAUNCHAGENTS_DIR", tmp)
				if err := os.WriteFile(automate.PlistPath(), []byte("<plist/>"), 0o600); err != nil {
					t.Fatal(err)
				}
				cfg := config.Default()
				cfg.ConfigPath = filepath.Join(tmp, "config.toml")
				cfg.StateDir = filepath.Join(tmp, "state")
				cfg.LogDir = filepath.Join(tmp, "logs")
				cfg.Schedule.Mode = c.mode
				cfg.Team.PrefetchOnly = c.prefetchOnly
				store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
				if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now().Add(-time.Minute), Mode: saved}); err != nil {
					t.Fatal(err)
				}

				_, card := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", plain: true}) })
				title := ""
				for _, line := range strings.Split(card, "\n") {
					if strings.Contains(line, "macup status") {
						title = line
						break
					}
				}
				if !strings.Contains(title, " "+c.want+" ") {
					t.Errorf("card title = %q, want mode %q", title, c.want)
				}

				_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", jsonOut: true}) })
				var got struct {
					Mode    string
					Pending struct{ Mode string }
				}
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatal(err)
				}
				if got.Mode != c.want || got.Pending.Mode != c.want {
					t.Errorf("status --json mode = %q, pending.mode = %q, want %q", got.Mode, got.Pending.Mode, c.want)
				}

				_, out = captureStdout(t, func() int {
					return cmdSchedule(context.Background(), cfg, store, nil, cliFlags{subcmd: "schedule", jsonOut: true})
				})
				var sched struct{ Pending struct{ Mode string } }
				if err := json.Unmarshal([]byte(out), &sched); err != nil {
					t.Fatal(err)
				}
				// config.Load applies the team limit; this config was built by hand.
				want := cfg.Team.EffectiveMode(cfg.Schedule.Mode)
				if sched.Pending.Mode != want {
					t.Errorf("schedule status --json pending.mode = %q, want %q", sched.Pending.Mode, want)
				}
				if snap := buildAutopilotSnapshot(context.Background(), cfg, store, runner.NewExecRunner(nil)); snap.Pending.Mode != snap.Mode {
					t.Errorf("autopilot --json pending.mode = %q, mode = %q", snap.Pending.Mode, snap.Mode)
				}
			})
		}
	}
}
