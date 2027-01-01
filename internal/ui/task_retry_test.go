package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

func TestRetryThatEndsWithAWarningShowsNoSuccessMark(t *testing.T) {
	warned := state.StepRecord{ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusWarn, Summary: "nothing was upgraded"}
	fine := state.StepRecord{ID: "npm", ShortName: "npm", Status: state.StatusOK, Summary: "up to date"}
	theme := NewTheme(ModeColor)
	for _, tc := range []struct {
		records []state.StepRecord
		want    string
	}{
		{[]state.StepRecord{warned}, "Homebrew upgrade retried: nothing was upgraded"},
		{[]state.StepRecord{fine, warned}, "1 of 2 steps finished with warnings"},
	} {
		modal := &taskModalState{
			req:   TaskRequest{Kind: TaskRetry, StepIDs: []string{"brew-upgrade"}},
			phase: PhaseDone, startedAt: time.Now(),
			done: &TaskOutcome{Kind: TaskRetry, Summary: "Retried brew-upgrade", Retry: &RetryExecResult{Records: tc.records}},
		}
		for _, expanded := range []bool{false, true} {
			modal.expanded = expanded
			box, _ := RenderTaskModal(modal, theme, 100, 30)
			plain := ansi.Strip(box)
			if !strings.Contains(plain, tc.want) || strings.Contains(plain, "✔") {
				t.Errorf("expanded=%v: want %q and no success mark:\n%s", expanded, tc.want, plain)
			}
		}

		m := NewReportModel(&state.RunRecord{Version: "6.5.0"}, theme, 100, 30, ReportActions{StartTask: noopStartTask})
		_ = m.startTask(TaskRequest{Kind: TaskRetry, StepIDs: []string{"brew-upgrade"}})
		next, _ := m.Update(taskEventMsg{taskID: m.taskModal.id, ev: TaskEvent{Phase: PhaseDone, Done: modal.done}})
		rm := next.(ReportModel)
		if strings.HasPrefix(rm.toastText, "✔") || !rm.toastWarn {
			t.Errorf("toast reports success: %q warn=%v", rm.toastText, rm.toastWarn)
		}
	}
}
