package providers

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/config"
)

// CustomStepWarnings reports [[custom_steps]] entries and values that BuildSteps
// skips or replaces. It runs no commands.
func CustomStepWarnings(cfg *config.Config) []config.Warning {
	if cfg == nil || len(cfg.CustomSteps) == 0 {
		return nil
	}
	brew := &BrewEnv{}
	steps := builtinCoreSteps(cfg, nil, brew, true)
	if cfg.AutoDiscoverEcosystems {
		steps = append(steps, optionalEcosystemSteps(brew)...)
	}
	seen := map[string]bool{"housekeeping": true, "final-check": true}
	for _, st := range steps {
		seen[st.ID] = true
	}
	var out []config.Warning
	for i, cs := range cfg.CustomSteps {
		name := fmt.Sprintf("[[custom_steps]] %+q", cs.ID)
		warn := func(value, problem string) {
			out = append(out, config.Warning{Setting: name + value, Problem: problem})
		}
		switch {
		case cs.ID == "":
			name = fmt.Sprintf("[[custom_steps]] number %d", i+1)
			warn("", "no id, so the step is skipped")
			continue
		case cs.UpdateCmd == "":
			warn("", "no update_cmd, so the step is skipped")
			continue
		case seen[cs.ID]:
			warn("", "another step already has this id, so this one is skipped")
			continue
		}
		seen[cs.ID] = true
		switch strings.ToLower(cs.Lane) {
		case "", "brew", "toolchains", "system", "services", "wrapup":
		default:
			warn(fmt.Sprintf(" lane = %+q", cs.Lane), "not a lane, using toolchains")
		}
		if _, ok := ParseHumanInterval(cs.Interval); !ok && strings.TrimSpace(cs.Interval) != "" {
			warn(fmt.Sprintf(" interval = %+q", cs.Interval), "not an interval such as 24h or 7d, so it has no effect")
		}
		if cs.TimeoutSec < 0 {
			warn(fmt.Sprintf(" timeout_sec = %d", cs.TimeoutSec), "out of range, using 180")
		}
	}
	return out
}
