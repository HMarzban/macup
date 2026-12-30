package ui

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// A task can add or undo an update in a saved run, so History is read again.
func TestHistoryIsReadAgainAfterATask(t *testing.T) {
	saved := 3
	m := NewReportModel(&state.RunRecord{Result: "ok"}, NewTheme(ModeASCII), 100, 30, ReportActions{
		LoadHistory: func() []*state.RunRecord { return []*state.RunRecord{{TotalChanges: saved}} },
	})
	m.histLoaded, m.histRuns = true, []*state.RunRecord{{TotalChanges: saved}}
	saved = 4
	_, cmd := deliverTaskOutcome(m, TaskRequest{Kind: TaskRollback}, &TaskOutcome{Kind: TaskRollback})
	for _, msg := range runCmdBatchForMsg(cmd) {
		if loaded, ok := msg.(historyLoadedMsg); ok && loaded.runs[0].TotalChanges == 4 {
			return
		}
	}
	t.Fatal("history was not read again")
}
