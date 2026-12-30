package triage

import (
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// A version that did not install is named, not counted as an ordinary update.
func TestFailedAndQuarantinedVersionsAreNotOrdinaryUpdates(t *testing.T) {
	ds := state.NewDaemonState()
	for range 3 {
		ds.RecordStrike("formula:flaky", "2.0", "upgrade failed", false, time.Now())
	}
	pr := FromPending(&state.PendingStatus{CheckedAt: time.Now(), Entries: []state.PendingEntry{
		{Kind: "formula", Name: "broke", OldVer: "1.0", Version: "1.1", Installable: true, Failed: true},
		{Kind: "formula", Name: "flaky", OldVer: "1.0", Version: "2.0", Installable: true},
		{Kind: "formula", Name: "fine", OldVer: "1.0", Version: "1.0.1", Installable: true, RiskTier: state.RiskLow},
	}}, nil, time.Now())
	pr.ApplyQuarantine(ds)

	bd := pr.Breakdown()
	slices.Sort(bd.Failed)
	if bd.Total != 1 || bd.Formulae != 1 || !slices.Equal(bd.Failed, []string{"broke 1.1", "flaky 2.0"}) {
		t.Fatalf("breakdown = %+v", bd)
	}
	for _, r := range pr.Recommendations(ds) {
		failed := r.Name != "fine"
		if failed != (r.Priority == "review" && r.Risk == "high" && r.Advice == "Review the failed version before retrying") {
			t.Errorf("%s: %+v", r.Name, r)
		}
	}
}
