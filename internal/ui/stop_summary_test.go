package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

func stoppedRecord() *state.RunRecord {
	return &state.RunRecord{
		Version: "6.5.0", Result: "interrupted", TotalSteps: 3, SelectedSteps: 3,
		InterruptedIn: []string{"Homebrew upgrade"}, NotRun: []string{"snapshot", "post_run hook"}, TotalChanges: 2,
		Steps: []state.StepRecord{
			{Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusFail, Summary: "interrupted",
				Changes: []state.Change{
					{Group: "Formulae", Name: "gh", Old: "1.0", New: "2.0", Display: "gh 1.0 -> 2.0"},
					{Group: "Formulae", Name: "jq", Old: "1.0", New: "2.0", Display: "jq 1.0 -> 2.0"},
				},
				Unknown: []string{"node"}, NotStarted: []string{"yq", "fd"}},
			{Index: 2, ID: "rust", ShortName: "Rust toolchain", Status: state.StatusSkip, Summary: "cancelled"},
			{Index: 3, ID: "npm", ShortName: "npm globals", Status: state.StatusOK},
		},
	}
}

func TestStoppedRunSaysWhatChanged(t *testing.T) {
	want := []string{"STOPPED", "Upgraded (2)", "gh 1.0 -> 2.0", "jq 1.0 -> 2.0", "State unknown", "node",
		"installing when", "Not started", "yq, fd", "Rust toolchain", "Not run", "snapshot", "macup rollback --list", "macup check"}
	for _, width := range []int{80, 120} {
		out := ansi.Strip(RenderReport(stoppedRecord(), ReportOptions{Width: width, Mode: ModeASCII, Icons: IconASCII}))
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("width %d: stopped report lacks %q:\n%s", width, w, out)
			}
		}
		for _, bad := range []string{"no updates applied", "No updates recorded"} {
			if strings.Contains(out, bad) {
				t.Errorf("width %d: stopped report says %q", width, bad)
			}
		}
	}
	tui := ansi.Strip(NewReportModel(stoppedRecord(), NewThemeWithIcons(ModeColor, IconUnicode), 80, 30, ReportActions{}).View())
	for _, w := range []string{"STOPPED", "State unknown", "node"} {
		if !strings.Contains(tui, w) {
			t.Errorf("TUI overview lacks %q:\n%s", w, tui)
		}
	}
	if md := renderMarkdown(stoppedRecord(), nil); !strings.Contains(md, "State unknown") || !strings.Contains(md, "macup rollback --list") {
		t.Errorf("markdown lacks the stop summary:\n%s", md)
	}
}

func TestStoppedRunWithNothingFinishedDoesNotClaimNoChange(t *testing.T) {
	rec := stoppedRecord()
	rec.TotalChanges, rec.Steps[0].Changes = 0, nil
	out := ansi.Strip(RenderReport(rec, ReportOptions{Width: 80, Mode: ModeASCII, Icons: IconASCII}))
	if !strings.Contains(out, "State unknown") || strings.Contains(out, "no updates applied") || strings.Contains(out, "No updates recorded") {
		t.Fatalf("unfinished step must not read as no change:\n%s", out)
	}
}

func TestStoppedBatchWindowSaysWhatIsLeft(t *testing.T) {
	var started []TaskRequest
	m := reviewModel(t, &started)
	_ = m.startTask(TaskRequest{Kind: TaskUpgrade, CachedTargets: []CachedUpgradeTarget{{Name: "gh"}, {Name: "node"}, {Name: "yq"}}})
	mod, _ := m.Update(taskEventMsg{taskID: m.taskModal.id, ev: TaskEvent{Phase: PhaseCancelled, Done: &TaskOutcome{
		Kind: TaskUpgrade, Summary: "Stopped. Upgraded: gh. State unknown: node. Not started: yq.",
		BatchCached: &BatchCachedExecResult{Upgraded: []CachedUpgradeTarget{{Name: "gh"}}, Unknown: []string{"node"}, NotStarted: []string{"yq"}},
	}}})
	out := ansi.Strip(mod.(ReportModel).View())
	for _, w := range []string{"Upgraded: gh", "State unknown: node", "Not started: yq", "macup rollback --list"} {
		if !strings.Contains(out, w) {
			t.Errorf("stopped batch window lacks %q:\n%s", w, out)
		}
	}
}
