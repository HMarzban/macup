package ui

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// An adopted app must leave the step's count too, or it comes back unnamed.
func TestAdoptingAnAppRemovesItFromTheCount(t *testing.T) {
	rec := &state.RunRecord{Steps: []state.StepRecord{{
		ID: "apps-audit", ShortName: "Apps audit", Status: state.StatusOK, PendingUpdates: 2,
		SparkleUpdates: []state.SparkleUpdate{
			{AppName: "Demo", HomebrewCask: "demo", Current: "1", Latest: "2"},
			{AppName: "Other", HomebrewCask: "other", Current: "1", Latest: "2"},
		},
	}}}
	markCaskAdoptedOnRecord(rec, "demo")
	markCaskAdoptedOnRecord(rec, "not-listed")
	if act := triage.FromRun(rec, nil, time.Now()).Actionable(); len(act) != 1 || act[0].Name != "Other" {
		t.Fatalf("items = %+v", act)
	}
	markCaskAdoptedOnRecord(rec, "other")
	if act := triage.FromRun(rec, nil, time.Now()).Actionable(); len(act) != 0 || rec.Steps[0].PendingUpdates != 0 {
		t.Fatalf("count %d, items = %+v", rec.Steps[0].PendingUpdates, act)
	}
}
