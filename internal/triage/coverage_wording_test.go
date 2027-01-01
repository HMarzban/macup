package triage

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestAnIncompleteListIsNotCalledAFailedCheck(t *testing.T) {
	gap := state.SourceStatus{State: state.SourceFailed, Reason: "Homebrew reported a problem; the list may be incomplete"}
	if got := FailedSourceNote(state.SourceHomebrew, gap); got != "Homebrew reported a problem; the list may be incomplete" {
		t.Errorf("note = %q", got)
	}
	failed := state.SourceStatus{State: state.SourceFailed, Reason: "brew outdated timed out"}
	if got := FailedSourceNote(state.SourceHomebrew, failed); got != "Homebrew check failed: brew outdated timed out" {
		t.Errorf("note = %q", got)
	}
	if got := FailedSourceNote(state.SourceMAS, state.SourceStatus{State: state.SourceFailed}); got != "App Store check failed" {
		t.Errorf("note = %q", got)
	}
}
