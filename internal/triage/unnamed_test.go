package triage

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// A step that only counts its updates is listed once, with the count.
func TestUnnamedUpdatesAreListedOnce(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	pr := FromRun(&state.RunRecord{DryRun: true, Steps: []state.StepRecord{
		{ID: "ruby-gems", ShortName: "RubyGems", Status: state.StatusOK, PendingUpdates: 57},
		{ID: "bun", ShortName: "Bun", Status: state.StatusOK, PendingUpdates: 1},
	}}, nil, now)
	for name, p := range map[string]*Projection{"run": pr, "cache": throughCache(t, pr, nil)} {
		if n := len(p.Actionable()); n != 58 {
			t.Fatalf("%s: counted %d, want 58", name, n)
		}
		recs := p.Recommendations(nil)
		if len(recs) != 2 || recs[0].Name != "RubyGems" || recs[0].Impact != "57 pending updates" || recs[1].Impact != "pending update" {
			t.Errorf("%s: %+v", name, recs)
		}
	}
}
