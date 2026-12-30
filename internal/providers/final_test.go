package providers

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const twoOutdatedJSON = `{"formulae":[{"name":"gh","installed_versions":["2.62.0"],"current_version":"2.63.2"}],` +
	`"casks":[{"name":"firefox","installed_versions":["133.0"],"current_version":"134.0"}]}`

func runFinalCheck(t *testing.T, dryRun bool, res runner.Result) state.StepRecord {
	t.Helper()
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	mr := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
			return res
		}
		return runner.Result{ExitCode: 1}
	}}
	st := finalCheckStep(&BrewEnv{Bin: "/nonexistent/brew", Prefix: t.TempDir()})
	st.DependsOn = nil
	rec := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{st}, DryRun: dryRun, Config: cfg, Runner: mr,
	})
	return rec.Steps[0]
}

func TestFinalCheckDryRunIsNotAWarning(t *testing.T) {
	sr := runFinalCheck(t, true, runner.Result{Output: twoOutdatedJSON})
	if sr.Status != state.StatusOK || len(sr.Problems) != 0 {
		t.Errorf("status = %v, problems = %+v, want a clean OK", sr.Status, sr.Problems)
	}
	if len(sr.FixHints) != 0 {
		t.Errorf("a dry run must not suggest a command, got %v", sr.FixHints)
	}
	if !strings.Contains(sr.Summary, "2 outdated") {
		t.Errorf("summary = %q, want the count", sr.Summary)
	}
}

func TestFinalCheckNeverSuggestsRawBrewUpgrade(t *testing.T) {
	sr := runFinalCheck(t, false, runner.Result{Output: twoOutdatedJSON})
	if sr.Status != state.StatusWarn {
		t.Errorf("status = %v, want warn for packages left behind by a live run", sr.Status)
	}
	if len(sr.FixHints) == 0 {
		t.Fatal("want a next step")
	}
	for _, h := range sr.FixHints {
		if strings.Contains(h, "brew upgrade") {
			t.Errorf("fix line must not be a raw brew command: %q", h)
		}
	}
}

func TestFinalCheckFailedQueryIsNotZeroOutdated(t *testing.T) {
	sr := runFinalCheck(t, false, runner.Result{ExitCode: 1, Output: "Error: boom"})
	if strings.Contains(sr.Summary, "0 outdated") {
		t.Errorf("summary = %q claims nothing outdated after a failed query", sr.Summary)
	}
	if sr.Status != state.StatusWarn || !sr.Incomplete {
		t.Errorf("status = %v incomplete = %v, want an incomplete warning", sr.Status, sr.Incomplete)
	}
}
