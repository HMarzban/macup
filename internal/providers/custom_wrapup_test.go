package providers

import (
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
)

func TestCustomWrapupStepRunsAfterTheUpdates(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AutoDiscoverEcosystems = false
	cfg.CustomSteps = []config.CustomStep{
		{ID: "backup", Lane: "wrapup", UpdateCmd: "true"},
		{ID: "after-cleanup", Lane: "wrapup", UpdateCmd: "true", DependsOn: []string{"housekeeping"}},
	}
	steps, _ := BuildStepsForMode(t.Context(), cfg, emptyRunner(), nil, false)
	byID := map[string]*engine.Step{}
	for _, st := range steps {
		byID[st.ID] = st
	}
	backup := byID["backup"]
	if backup == nil {
		t.Fatal("a wrapup custom step listed as active is not run")
	}
	if !slices.Contains(backup.DependsOn, "rust") && len(backup.DependsOn) == 0 {
		t.Errorf("wrapup step must wait for the updates: %v", backup.DependsOn)
	}
	hk := byID["housekeeping"]
	if !slices.Contains(hk.DependsOn, "backup") {
		t.Errorf("housekeeping should follow it: %v", hk.DependsOn)
	}
	if slices.Contains(hk.DependsOn, "after-cleanup") {
		t.Error("a step that waits for housekeeping must not also block it")
	}
	if byID["after-cleanup"] == nil {
		t.Error("after-cleanup dropped")
	}
}
