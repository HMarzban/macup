package providers

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// A brew_bin that cannot be run leaves Homebrew unchecked, and the run has to
// say so instead of reading as all good.
func TestUnusableBrewBinIsRecordedAsNotChecked(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AutoDiscoverEcosystems = false
	cfg.BrewBin = "/nonexistent/bin/brew"
	brewStepsOnly := func() []*engine.Step {
		steps, _ := BuildSteps(t.Context(), cfg, &ecoMockRunner{}, nil)
		return slices.DeleteFunc(steps, func(s *engine.Step) bool { return s.ID != "brew-upgrade" })
	}

	steps := brewStepsOnly()
	if len(steps) != 1 {
		t.Fatalf("got %d Homebrew steps, want one that reports the problem", len(steps))
	}
	for _, dryRun := range []bool{true, false} {
		rec := engine.Execute(t.Context(), engine.Options{Steps: steps, Config: cfg, DryRun: dryRun, Runner: &ecoMockRunner{}})
		if !strings.Contains(strings.Join(rec.Warnings, "\n"), `brew_bin "/nonexistent/bin/brew" is not an executable file`) {
			t.Errorf("dry run %v: warnings = %q", dryRun, rec.Warnings)
		}
		if !triage.CheckIncomplete(rec) {
			t.Errorf("dry run %v: the run reads as complete", dryRun)
		}
		src := triage.FromRun(rec, nil, rec.End).ToPendingStatus(triage.PendingOpts{}).Sources[state.SourceHomebrew]
		if src.State != state.SourceFailed {
			t.Errorf("dry run %v: homebrew source = %+v", dryRun, src)
		}
	}

	// A Mac with no Homebrew and no setting has nothing to report.
	cfg.BrewBin = ""
	if steps := brewStepsOnly(); len(steps) != 0 {
		t.Errorf("got %d Homebrew steps without Homebrew", len(steps))
	}
}
