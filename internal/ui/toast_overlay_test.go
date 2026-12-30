package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/state"
)

func TestMessagesShowWhileAnOverlayIsOpen(t *testing.T) {
	m := NewReportModel(&state.RunRecord{}, NewTheme(ModeColor), 100, 30, ReportActions{})
	m.setOverlay(overlayRollback)
	m.setToast("Quarantine cleared", false)
	if foot := ansi.Strip(m.renderBaseBottomBar(ShellWidth(m.width))); !strings.Contains(foot, "Quarantine cleared") {
		t.Fatalf("message hidden behind the overlay: %q", foot)
	}
}
