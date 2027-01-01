package providers

import "github.com/HMarzban/macup/internal/config"

// KnownStepIDs lists every ID disable_steps can name, whether or not the tool
// is installed here. It runs no commands and probes nothing.
func KnownStepIDs(cfg *config.Config) []string {
	brew := &BrewEnv{}
	steps := append(builtinCoreSteps(cfg, nil, brew, true), optionalEcosystemSteps(brew)...)
	steps = append(steps, housekeepingStep(brew, nil), finalCheckStep(brew))
	// Older names that still switch off the Docker and container steps.
	ids := []string{"orbstack", "supabase-containers"}
	for _, st := range steps {
		ids = append(ids, st.ID)
	}
	if cfg != nil {
		for _, custom := range cfg.CustomSteps {
			if custom.ID != "" {
				ids = append(ids, custom.ID)
			}
		}
	}
	return ids
}
