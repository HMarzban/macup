package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// A narrow row may shorten the name, but never the version you would get.
func TestDeferredRowsKeepTheNewVersion(t *testing.T) {
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
		ID: "brew-upgrade", ShortName: "Brew", Status: state.StatusWarn,
		DeferredCasks: []state.DeferredCask{{
			Cask: "microsoft-visual-studio-code-insiders", AppName: "Visual Studio Code Insiders Edition",
			Old: "1.96.1", New: "1.97.0", Reason: "app is running",
		}},
	}}}
	for _, width := range []int{80, 120} {
		rm := NewReportModel(rec, NewTheme(ModeColor), width, 40, ReportActions{StartTask: noopStartTask})
		for name, tab := range map[string]reportTab{"overview": tabOverview, "attention": tabAttention} {
			rm.activeTab = tab
			if view := stripANSI(rm.View()); !strings.Contains(view, "1.97.0") {
				t.Errorf("%s at %d columns cut the new version:\n%s", name, width, view)
			}
		}
	}
}
