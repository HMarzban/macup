package ui

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// Running the step again cannot help an item the user snoozed.
func TestNoRetryForOnlySnoozedItems(t *testing.T) {
	st := state.StepRecord{ID: "brew-upgrade", Status: state.StatusWarn,
		DeferredCasks: []state.DeferredCask{{Cask: "jq", Reason: "snoozed by user rule"}}}
	if got := retryCommand(st); got != "" {
		t.Errorf("only snoozed: %q", got)
	}
	st.DeferredCasks = append(st.DeferredCasks, state.DeferredCask{Cask: "vlc", Reason: "app is running"})
	if got := retryCommand(st); got != "macup --only brew-upgrade" {
		t.Errorf("a running app too: %q", got)
	}
	st.DeferredCasks = st.DeferredCasks[:1]
	st.FailedPackages = []state.FailedPackage{{Name: "wget", Reason: "build failed"}}
	if got := retryCommand(st); got != "macup --only brew-upgrade" {
		t.Errorf("a failure too: %q", got)
	}
}
