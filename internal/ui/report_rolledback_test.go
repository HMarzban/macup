package ui

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// A rolled back update stays listed, with its mark, but is not counted.
func TestDigestDoesNotCountRolledBackUpdates(t *testing.T) {
	d := DigestRun(&state.RunRecord{Steps: []state.StepRecord{{ID: "brew-upgrade", Status: state.StatusOK, Changes: []state.Change{
		{Group: "Casks", Name: "editor", Display: "editor 1.0 -> 1.2 (rolled back)", RolledBack: true},
		{Group: "Casks", Name: "player", Display: "player 2.0 -> 2.1"},
	}}}})
	if d.TotalChanges != 1 || len(d.ByGroup["Casks"]) != 2 {
		t.Fatalf("digest = %d updates, %d listed; want 1 counted and both listed", d.TotalChanges, len(d.ByGroup["Casks"]))
	}
}
