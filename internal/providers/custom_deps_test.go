package providers

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// runCustomWithWrapup dry-runs one custom step together with housekeeping.
func runCustomWithWrapup(t *testing.T, deps ...string) (*engine.Step, state.StepRecord, string) {
	t.Helper()
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CustomSteps = []config.CustomStep{{ID: "mine", UpdateCmd: "true", DependsOn: deps}}
	mr := &mockStepRunner{fn: func(runner.CmdSpec) runner.Result { return runner.Result{} }}
	steps, _ := BuildSteps(context.Background(), cfg, mr, nil)
	var pick []*engine.Step
	var mine *engine.Step
	for _, st := range steps {
		if st.ID == "mine" {
			mine = st
		}
		if st.ID == "mine" || st.ID == "housekeeping" {
			pick = append(pick, st)
		}
	}
	rec := engine.Execute(context.Background(), engine.Options{Steps: pick, Config: cfg, Runner: mr, DryRun: true})
	i := slices.IndexFunc(rec.Steps, func(s state.StepRecord) bool { return s.ID == "mine" })
	if i < 0 {
		t.Fatalf("custom step did not run: %+v", rec.Steps)
	}
	return mine, rec.Steps[i], strings.Join(rec.Warnings, "\n")
}

func TestCustomStepDependingOnAWrapupStepStillRuns(t *testing.T) {
	for _, dep := range []string{"housekeeping", "final-check"} {
		st, rec, all := runCustomWithWrapup(t, dep)
		if rec.Status != state.StatusWarn || len(st.DependsOn) != 0 {
			t.Errorf("%s: status %v, depends_on %v, warnings %v", dep, rec.Status, st.DependsOn, all)
		}
		if !strings.Contains(all, dep) {
			t.Errorf("%s: the dropped dependency is not named: %v", dep, all)
		}
	}
}

func TestCustomStepNamesAnUnknownDependency(t *testing.T) {
	// brew-upgrade and ruby-gems are real steps that simply aren't active here.
	st, rec, all := runCustomWithWrapup(t, "brew-upgrad", "brew-upgrade", "ruby-gems")
	if want := []string{"brew-upgrade", "ruby-gems"}; !slices.Equal(st.DependsOn, want) {
		t.Errorf("depends_on = %v, want %v", st.DependsOn, want)
	}
	if rec.Status != state.StatusWarn || !strings.Contains(all, `"brew-upgrad"`) || strings.Contains(all, `"ruby-gems"`) {
		t.Errorf("status %v, warnings %v", rec.Status, all)
	}
}
