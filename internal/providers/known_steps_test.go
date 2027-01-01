package providers

import (
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/config"
)

func TestKnownStepIDsIncludeUndetectedAndCustomSteps(t *testing.T) {
	cfg := config.Default()
	cfg.AutoDiscoverEcosystems = false
	cfg.CustomSteps = []config.CustomStep{{ID: "mine", UpdateCmd: "true"}}
	ids := KnownStepIDs(cfg)
	for _, want := range []string{
		"brew-update", "brew-upgrade", "brew-cleanup", "bun", "poetry",
		"orbstack", "supabase-containers", "macports", "mine", "housekeeping", "final-check",
	} {
		if !slices.Contains(ids, want) {
			t.Errorf("KnownStepIDs misses %q: %v", want, ids)
		}
	}
}
