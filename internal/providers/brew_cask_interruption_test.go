package providers

import (
	"context"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

func TestCaskUpgradeNeverRepeatsInterruptedMutation(t *testing.T) {
	for _, mode := range []string{"timeout", "stall", "process failure"} {
		t.Run(mode, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("HOME", tmp)
			t.Setenv("HOMEBREW_CASK_OPTS", "")
			cfg := config.Default()
			cfg.DeferRunningApps = true
			cfg.AutoRetryTransient = true
			cfg.StateDir = tmp
			brew := &BrewEnv{Bin: "/fake/brew", Prefix: tmp}
			cat := &Brew7Catalog{Casks: map[string]Brew7CaskMeta{"demo": {Token: "demo", AppNames: []string{"MacupProbeFixture.app"}, PureAppSafe: true}}}
			attempts := 0
			r := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "/bin/ps" && mode == "process failure" {
					return runner.Result{ExitCode: 1}
				}
				if spec.Name == brew.Bin && len(spec.Args) > 0 && spec.Args[0] == "upgrade" {
					attempts++
					return runner.Result{ExitCode: 1, TimedOut: mode == "timeout", Stalled: mode == "stall", Output: "HTTP 503 Service Unavailable"}
				}
				return runner.Result{}
			}}
			tr := &brewUpgradeTracker{total: 1}
			step := &engine.Step{ID: "brew-upgrade", Run: func(ctx context.Context, sc *engine.StepContext) {
				sc.RetrySleep = func(context.Context, time.Duration) error { return nil }
				upgradeBrewCasks(ctx, sc, brew, []brewPkg{{Kind: "cask", Name: "demo", Installed: []string{"1.0"}, Current: "1.1"}}, cat, nil, tr)
			}}
			rec := engine.Execute(context.Background(), engine.Options{Steps: []*engine.Step{step}, Config: cfg, Runner: r, Shared: engine.NewSharedState()})
			if tr.doneInstall != 1 {
				t.Fatalf("expected one completed item, got %d", tr.doneInstall)
			}
			if mode == "process failure" {
				if attempts != 0 || len(rec.Steps[0].DeferredCasks) != 1 {
					t.Fatalf("expected deferral with no mutation; attempts=%d", attempts)
				}
			} else if attempts != 1 {
				t.Fatalf("expected one mutation attempt; got %d", attempts)
			}
		})
	}
}
