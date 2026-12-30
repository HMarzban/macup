package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// An empty list means "all managed" only if something was looked at.
func TestAppsTabSaysWhenNothingWasScanned(t *testing.T) {
	rm := NewReportModel(&state.RunRecord{}, NewTheme(ModeASCII), 110, 34, ReportActions{})
	rm.activeTab = tabApps
	rm.ensureAppsLoadedCmd(false)
	view := stripANSI(rm.View())
	if strings.Contains(view, "are managed") || !strings.Contains(view, "Not scanned") {
		t.Fatalf("an unscanned list reads as all managed:\n%s", view)
	}
	next, _ := rm.Update(appsLoadedMsg{})
	if view := stripANSI(next.View()); !strings.Contains(view, "are managed by Homebrew") {
		t.Errorf("a finished scan with nothing left should say so:\n%s", view)
	}
}

// The switch turns off feed checks, not the audit, so it must not claim the audit.
func TestAppFeedSwitchIsNotCalledTheAudit(t *testing.T) {
	for _, f := range settingsSchema() {
		if f.id == "sparkle" {
			if f.label != "App update feeds" || !strings.Contains(f.desc, "audit_unmanaged_apps") {
				t.Errorf("label %q, desc %q", f.label, f.desc)
			}
			return
		}
	}
	t.Fatal("no sparkle setting")
}
