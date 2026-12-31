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
