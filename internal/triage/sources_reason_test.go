package triage

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// An untrusted tap leaves the list incomplete without "brew update" having
// failed (a check never runs it).
func TestHomebrewSourceReasonNamesWhatReallyHappened(t *testing.T) {
	run := func(update state.StepRecord) string {
		rec := &state.RunRecord{DryRun: true, Steps: []state.StepRecord{
			update,
			{ID: "brew-upgrade", Status: state.StatusOK},
		}}
		return FromRun(rec, nil, time.Now()).Sources[state.SourceHomebrew].Reason
	}
	partial := run(state.StepRecord{ID: "brew-update", Status: state.StatusWarn, Incomplete: true,
		Problems: []state.Problem{{Message: "Homebrew ignores packages from untrusted taps"}}})
	if strings.Contains(partial, "brew update failed") || !strings.Contains(partial, "incomplete") {
		t.Errorf("reason = %q", partial)
	}
	for _, failed := range []state.StepRecord{
		{ID: "brew-update", Status: state.StatusFail},
		{ID: "brew-update", Status: state.StatusWarn, Incomplete: true, FailedPackages: []state.FailedPackage{{Name: "brew update"}}},
	} {
		if got := run(failed); !strings.Contains(got, "brew update failed") {
			t.Errorf("reason = %q", got)
		}
	}
}
