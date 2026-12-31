package triage

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// An update whose risk is unknown is not called routine.
func TestUnknownRiskIsNotRoutine(t *testing.T) {
	for _, kind := range []string{KindFormula, KindCask, KindApp, KindMAS, KindOther, KindCLT} {
		got := Recommend(Item{Kind: kind, Name: "x", Installable: true}, nil)
		if got.Risk != "unknown" || got.Priority != "review" {
			t.Errorf("%s: risk %s, priority %s", kind, got.Risk, got.Priority)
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
