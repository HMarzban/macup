package triage

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// status and plan say what the CVE check could not cover once, as check does.
func TestCoverageIsOneLine(t *testing.T) {
	p := &Projection{Sources: map[string]state.SourceStatus{
		state.SourceHomebrewSecurity: {State: state.SourceOK, Skipped: 3, Uncovered: []string{"node@24", "sqlite"}},
	}}
	want := "5 formulae are not covered by the CVE check: node@24, sqlite, and 3 from taps or third parties"
	got := p.CoverageNotes()
	if len(got) != 1 || got[0] != want {
		t.Fatalf("notes = %q", got)
	}
}
