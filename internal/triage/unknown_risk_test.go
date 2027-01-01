package triage

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// A Homebrew package is normally assessed, so one with unknown risk is not
// called routine. Other sources are never assessed and are not all flagged.
func TestUnknownRiskPriority(t *testing.T) {
	want := map[string]string{KindFormula: "review", KindCask: "review",
		KindApp: "routine", KindMAS: "routine", KindOther: "routine", KindCLT: "routine"}
	for kind, priority := range want {
		got := Recommend(Item{Kind: kind, Name: "x", Installable: true}, nil)
		if got.Risk != "unknown" || got.Priority != priority {
			t.Errorf("%s: risk %s, priority %s, want %s", kind, got.Risk, got.Priority, priority)
		}
	}
}

// A plain app cask outside the catalogue is unverified, not known to be unusual.
func TestUnverifiedCaskReasonClaimsNothingAboutItsContents(t *testing.T) {
	got := state.AssessRisk(state.RiskInput{Name: "x", Kind: "cask", OldVer: "1.0", NewVer: "1.1"})
	if got.SafeForAuto || strings.Contains(got.Reason, "non-pure") || got.Reason != "not verified as an app-only cask (pre-fetched only)" {
		t.Errorf("assessment = %+v", got)
	}
}
