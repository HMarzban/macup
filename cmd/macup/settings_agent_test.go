package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/ui"
)

type launchctlRecorder struct{ calls *[]string }

func (l launchctlRecorder) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	*l.calls = append(*l.calls, strings.Join(spec.Args, " "))
	return runner.Result{}
}
func (launchctlRecorder) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (launchctlRecorder) BaseEnv() []string                    { return nil }

// N-M18: saving a cadence change must not install, enable or load the agent.
// The running agent reads the cadence from config.toml on each tick.
func TestSettingsCadenceChangeDoesNotTouchTheAgent(t *testing.T) {
	for _, mode := range []string{"off", "prefetch"} {
		t.Run(mode, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("HOME", tmp)
			t.Setenv("MACUP_LAUNCHAGENTS_DIR", filepath.Join(tmp, "LaunchAgents"))
			cfg := config.Default()
			cfg.ConfigPath = filepath.Join(tmp, "config.toml")
			cfg.StateDir = filepath.Join(tmp, "state")
			cfg.LogDir = filepath.Join(tmp, "logs")
			cfg.Schedule.Mode = mode

			var calls []string
			s := ui.AppSettingsFromConfig(cfg)
			s.ScheduleIntervalHours = 12
			notice, err := saveAppSettingsAndSync(context.Background(), launchctlRecorder{&calls}, cfg, s)
			if err != nil {
				t.Fatal(err)
			}
			if len(calls) != 0 {
				t.Fatalf("cadence change ran launchctl: %v", calls)
			}
			if _, err := os.Stat(automate.PlistPath()); !os.IsNotExist(err) {
				t.Fatalf("cadence change wrote a LaunchAgent plist (err=%v)", err)
			}
			if cfg.Schedule.IntervalHours != 12 || !strings.Contains(notice, "Saved") {
				t.Fatalf("interval=%d notice=%q", cfg.Schedule.IntervalHours, notice)
			}
		})
	}
}

// A loaded agent whose binary was deleted is reinstalled, not reported synced.
func TestSettingsModeChangeReinstallsAnAgentWithoutItsBinary(t *testing.T) {
	cfg, _ := scheduleFixture(t)
	var calls []string
	s := ui.AppSettingsFromConfig(cfg)
	s.ScheduleMode = "smart-apply"
	if _, err := saveAppSettingsAndSync(context.Background(), launchctlRecorder{&calls}, cfg, s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(calls, "\n"), "bootstrap ") {
		t.Fatalf("calls=%v", calls)
	}
}
