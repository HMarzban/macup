package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

func TestChangesTabListsARunThatOnlyRolledBack(t *testing.T) {
	rec := rolledBackRecord()
	rec.TotalChanges, rec.Steps[0].Changes = 0, rec.Steps[0].Changes[:1]
	m := NewReportModel(rec, NewTheme(ModeASCII), 100, 30, ReportActions{})
	if got := press(t, m, "enter").(ReportModel); got.activeTab != tabChanges {
		t.Errorf("Enter on Overview opened tab %v, want Changes", got.activeTab)
	}
	out := ansi.Strip(press(t, m, "2").(ReportModel).View())
	if !strings.Contains(out, "toyecho 1.0 -> 1.1 (rolled back)") || strings.Contains(out, emptyChangesText(false)) {
		t.Errorf("Changes tab hides the rolled back change:\n%s", out)
	}
}

func TestRetryIsNotOfferedForAFailedHook(t *testing.T) {
	message := "pre_run hook failed"
	rec := &state.RunRecord{Result: "failed", Failures: []string{message}, Steps: []state.StepRecord{{
		ID: "pre-run", ShortName: "pre_run", Status: state.StatusFail,
		Problems: []state.Problem{{Severity: state.StatusFail, StepID: "pre-run", Message: message}},
	}}}
	m := NewReportModel(rec, NewTheme(ModeASCII), 100, 30, ReportActions{
		StartTask: func(context.Context, TaskRequest) (*TaskHandle, error) { return doneHandle(), nil },
	})
	if primary, all, _ := m.retryTargets(); len(primary)+len(all) != 0 {
		t.Errorf("retry targets = %v %v, want none", primary, all)
	}
	m.activeTab = tabSteps
	if out := ansi.Strip(m.View()); strings.Contains(out, "r retry") {
		t.Errorf("footer offers retry for a hook:\n%s", out)
	}
	if got := press(t, m, "r").(ReportModel); got.confirm.kind != confirmNone {
		t.Errorf("r asked to retry a hook: %q", got.confirm.prompt)
	}
	if canRetryStep(reportStepID) {
		t.Error("the report's own record is not a step to retry")
	}
}

func TestChoosingAnotherModeDropsThePendingQuestion(t *testing.T) {
	var applied []string
	a := NewAutopilotModel(AutopilotSnapshot{Mode: "prefetch", Installed: true}, NewTheme(ModeASCII), false, AutopilotActions{
		SetMode: func(mode string) (string, error) { applied = append(applied, mode); return "", nil },
	})
	a.chooseMode("smart-apply")
	a.chooseMode("off")
	a.handleModeKey("y")
	if strings.Join(applied, ",") != "off" {
		t.Errorf("applied modes = %v, want only off", applied)
	}
}

func TestStoppedRunWithoutChangesHasNoEmptyChangesHeading(t *testing.T) {
	rec := stoppedRecord()
	rec.TotalChanges, rec.Steps[0].Changes = 0, nil
	if md := renderMarkdown(rec, nil); strings.Contains(md, "## What changed") {
		t.Errorf("empty heading:\n%s", md)
	}
}
