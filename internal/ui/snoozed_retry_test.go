package ui

import (
	"strings"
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

// "retry all" leaves out a step that only holds snoozed items.
func TestRetryAllSkipsSnoozedOnlyStep(t *testing.T) {
	failed := func(id string) state.StepRecord {
		return state.StepRecord{ID: id, ShortName: id, Status: state.StatusFail, Summary: "failed",
			FailedPackages: []state.FailedPackage{{Name: id + "-pkg", Reason: "build failed"}}}
	}
	rec := &state.RunRecord{Steps: []state.StepRecord{failed("gem"), failed("cargo"),
		{ID: "brew-upgrade", ShortName: "brew-upgrade", Status: state.StatusWarn, Summary: "1 deferred",
			DeferredCasks: []state.DeferredCask{{Cask: "jq", Reason: "snoozed by user rule"}}}}}
	out := stripANSI(RenderAttentionCardEx(rec, DigestRun(rec), 120, 0, 0, false, NewTheme(ModeASCII)))
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "retry all") {
			line = l
		}
	}
	if !strings.Contains(line, "gem") || !strings.Contains(line, "cargo") || strings.Contains(line, "brew-upgrade") {
		t.Fatalf("retry all line %q in:\n%s", line, out)
	}
}
