package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// M33: an upgrade started from a report is a change, so history must keep it.
func TestUpgradeFromReportIsRecorded(t *testing.T) {
	for _, dry := range []bool{false, true} {
		rec, rules := reviewRecord()
		rec.DryRun = dry
		var persisted, recorded []*state.RunRecord
		m := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconUnicode), 100, 40, ReportActions{
			LoadRules:    func() *state.RuleSet { return rules },
			PersistRun:   func(r *state.RunRecord) { persisted = append(persisted, r) },
			RecordAction: func(r *state.RunRecord) { recorded = append(recorded, r) },
			StartTask: func(_ context.Context, _ TaskRequest) (*TaskHandle, error) {
				return doneHandle(), nil
			},
		})
		_ = m.startTask(TaskRequest{Kind: TaskUpgrade, Title: "Apply 1 update"})
		slack := CachedUpgradeTarget{Kind: "cask", Name: "slack", OldVer: "4.41.97", NewVer: "4.41.105"}
		mod, _ := m.Update(taskEventMsg{taskID: m.taskModal.id, ev: TaskEvent{Phase: PhaseDone, Done: &TaskOutcome{
			Kind: TaskUpgrade, BatchCached: &BatchCachedExecResult{Upgraded: []CachedUpgradeTarget{slack}},
		}}})
		got := mod.(ReportModel)

		saved := persisted
		if dry {
			saved = recorded // a check is not history, so the change gets its own entry
			if got.rec.TotalChanges != 0 {
				t.Errorf("dry: the check record gained a change")
			}
		}
		if len(saved) != 1 || saved[0].DryRun || saved[0].TotalChanges != 1 {
			t.Fatalf("dry=%v: saved %+v", dry, saved)
		}
		var line string
		for _, st := range saved[0].Steps {
			for _, c := range st.Changes {
				line = c.Display
			}
		}
		if line != "slack 4.41.97 -> 4.41.105" {
			t.Errorf("dry=%v: change = %q", dry, line)
		}
		got.taskModal = nil
		if !dry && !strings.Contains(ansi.Strip(press(t, got, "2").(ReportModel).View()), "4.41.105") {
			t.Errorf("Changes tab does not show the applied update")
		}
	}
}
