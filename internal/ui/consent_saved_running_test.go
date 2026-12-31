package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// "Running" comes from the saved run; the app may have been quit since.
func TestDialogsDoNotClaimASavedRunningStateIsCurrent(t *testing.T) {
	m := NewReportModel(&state.RunRecord{Version: "6.5.0"}, NewTheme(ModeColor), 100, 30, ReportActions{})
	cs, ok := m.buildDeferredConfirm(AttentionItem{PackageKind: "cask", PackageName: "slack", AppName: "Slack",
		Detail: "Slack is running"})
	if !ok || cs.openWarning != "Slack will quit and reopen if it is running" || !cs.needsExplicitYes() {
		t.Errorf("deferred dialog: ok=%v warning=%q", ok, cs.openWarning)
	}
	notes := strings.Join(changeNotes(CachedUpgradeTarget{Kind: "cask", AppName: "Slack", Running: true}, true), " · ")
	if !strings.Contains(notes, "will quit and reopen if running") {
		t.Errorf("batch dialog note: %q", notes)
	}
}
