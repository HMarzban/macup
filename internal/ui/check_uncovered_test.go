package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestCheckNamesFormulaeTheCVECheckCannotCover(t *testing.T) {
	rec := checkRecord()
	rec.SecurityChecksEnabled = true
	rec.Steps[0].Advisory = &state.SourceStatus{State: state.SourceOK, Uncovered: []string{"node@24", "sqlite"}}
	for _, mode := range []RenderMode{ModeASCII, ModeMD} {
		out := RenderReport(rec, ReportOptions{Width: 100, Mode: mode, Icons: IconASCII})
		if !strings.Contains(out, "2 formulae are not covered by the CVE check: node@24, sqlite") {
			t.Errorf("mode %v:\n%s", mode, out)
		}
	}
}

// One line covers both reasons a formula is left out, so the two counts cannot
// be read as contradicting each other.
func TestCheckSaysWhatTheCVECheckCannotCoverOnce(t *testing.T) {
	rec := checkRecord()
	rec.SecurityChecksEnabled = true
	for _, tc := range []struct {
		skipped   int
		uncovered []string
		want      string
	}{
		{3, []string{"node@24", "sqlite"}, "5 formulae are not covered by the CVE check: node@24, sqlite, and 3 from taps or third parties"},
		{1, []string{"sqlite"}, "2 formulae are not covered by the CVE check: sqlite, and 1 from a tap or third party"},
		{3, nil, "3 formulae are not covered by the CVE check (tap or third-party)"},
		{1, nil, "1 formula is not covered by the CVE check (tap or third-party)"},
	} {
		rec.Steps[0].Advisory = &state.SourceStatus{State: state.SourceOK, Skipped: tc.skipped, Uncovered: tc.uncovered}
		out := RenderReport(rec, ReportOptions{Width: 140, Mode: ModeASCII, Icons: IconASCII})
		if !strings.Contains(out, tc.want) || strings.Count(out, "covered by the CVE check") != 1 {
			t.Errorf("want one line %q:\n%s", tc.want, out)
		}
	}
}
