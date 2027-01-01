package providers

import (
	"context"
	"fmt"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
)

// knownStepIDs lists every ID a custom step may depend on, including steps that
// aren't active on this Mac, so only real typos are reported.
func knownStepIDs(cfg *config.Config, catalog []ProviderInfo, brew *BrewEnv) map[string]bool {
	known := make(map[string]bool)
	for _, id := range []string{"brew-update", "brew-upgrade", "brew-cleanup", "brew-npm", "supabase-cli"} {
		known[id] = true
	}
	for _, p := range catalog {
		known[p.ID] = true
	}
	for _, st := range optionalEcosystemSteps(brew) {
		known[st.ID] = true
	}
	for _, cs := range cfg.CustomSteps {
		known[cs.ID] = true
	}
	return known
}

// checkCustomDeps drops depends_on entries that can't be honoured and makes the
// step report each one.
func checkCustomDeps(st *engine.Step, known map[string]bool) {
	var kept, problems []string
	for _, dep := range st.DependsOn {
		switch {
		case dep == "housekeeping" || dep == "final-check":
			problems = append(problems, fmt.Sprintf("%s: depends_on %q ignored, it runs after every other step", st.ShortName, dep))
		case !known[dep]:
			problems = append(problems, fmt.Sprintf("%s: depends_on %q ignored, no step has that ID", st.ShortName, dep))
		default:
			kept = append(kept, dep)
		}
	}
	if len(problems) == 0 {
		return
	}
	st.DependsOn = kept
	run := st.Run
	st.Run = func(ctx context.Context, sc *engine.StepContext) {
		for _, p := range problems {
			sc.Warn(p)
		}
		run(ctx, sc)
	}
}
