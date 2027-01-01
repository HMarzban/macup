package providers

import (
	"context"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestFormulaProviderDoesNotReplayInterruptedMutations(t *testing.T) {
	isolateEcosystemEnv(t)
	for _, tc := range []struct {
		name    string
		batch   bool
		failure runner.Result
	}{
		{"single interrupt", false, runner.Result{ExitCode: 130, Output: testCurlResetErr}},
		{"single stall", false, runner.Result{ExitCode: 1, Stalled: true, Output: testCurlResetErr}},
		{"confirmed retry timed out", true, runner.Result{ExitCode: 1, TimedOut: true, Output: testCurlResetErr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testFetchCfg(t, 1)
			cfg.BatchBrewFormulae = tc.batch
			cfg.CheckSecurityAdvisories = false
			brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
			singles, batches := 0, 0
			r := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
				if len(spec.Args) == 0 {
					return runner.Result{}
				}
				switch spec.Args[0] {
				case "outdated":
					if tc.batch && batches == 0 {
						return runner.Result{Output: `{"formulae":[{"name":"alpha","installed_versions":["1.0"],"current_version":"2.0"},{"name":"beta","installed_versions":["1.0"],"current_version":"2.0"}],"casks":[]}`}
					}
					return runner.Result{Output: `{"formulae":[{"name":"alpha","installed_versions":["1.0"],"current_version":"2.0"}],"casks":[]}`}
				case "upgrade":
					if res, ok := dryRunPlanReply(spec, nil); ok {
						return res
					}
					if len(spec.Args) == 5 {
						batches++
						return runner.Result{ExitCode: 1, Output: "partial failure"}
					}
					singles++
					if singles == 1 {
						return tc.failure
					}
				}
				return runner.Result{}
			}}
			step := brewUpgradeStep(brew)
			run := step.Run
			step.Run = func(ctx context.Context, sc *engine.StepContext) {
				sc.RetrySleep = func(context.Context, time.Duration) error { return nil }
				run(ctx, sc)
			}
			ds := state.NewDaemonState()
			rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{step}, Config: cfg, Runner: r, DaemonState: ds, CheckRoute: func(context.Context) (bool, string) { return true, "online" }})
			got := rec.Steps[0]
			if singles != 1 || (batches == 1) != tc.batch || !got.Incomplete || got.Status != state.StatusWarn || len(ds.Quarantine) != 0 {
				t.Fatalf("single calls=%d batches=%d incomplete=%t status=%s strikes=%+v", singles, batches, got.Incomplete, got.Status, ds.Quarantine)
			}
			for _, ch := range got.Changes {
				if ch.Name == "alpha" {
					t.Fatalf("reported unconfirmed mutation as successful: %+v", ch)
				}
			}
		})
	}
}
