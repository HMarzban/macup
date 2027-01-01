package main

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestStoppedRunNamesTheWrapUpItSkipped(t *testing.T) {
	cfg := config.Default()
	cfg.AutoSnapshot = true
	cfg.Hooks.PostRun = "true"
	full := &state.RunRecord{Result: "interrupted", TotalSteps: 3, SelectedSteps: 3}
	markSkippedWrapUp(cfg, full)
	if got := strings.Join(full.NotRun, ", "); got != "snapshot, post_run hook" {
		t.Errorf("NotRun = %q", got)
	}
	finished := &state.RunRecord{Result: "ok", TotalSteps: 3, SelectedSteps: 3}
	markSkippedWrapUp(cfg, finished)
	partial := &state.RunRecord{Result: "interrupted", TotalSteps: 3, SelectedSteps: 1}
	markSkippedWrapUp(cfg, partial)
	if len(finished.NotRun) != 0 || strings.Join(partial.NotRun, ", ") != "post_run hook" {
		t.Errorf("finished=%v partial=%v", finished.NotRun, partial.NotRun)
	}
}
