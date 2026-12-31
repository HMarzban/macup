package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestAutopilotWithoutAgentSaysWhatToDo(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"prefetch", "not installed: press Enter"},
		{"off", "Autopilot is off"},
	} {
		called := false
		actions := AutopilotActions{
			TogglePause: func(bool) (string, error) { called = true; return "", errors.New("schedule not installed") },
			RunNow:      func() (string, error) { called = true; return "", errors.New("launchctl kickstart failed") },
		}
		snap := AutopilotSnapshot{Mode: tc.mode, Cadence: "every 6h", GuardsClear: true}
		for _, k := range []string{"p", " ", "r"} {
			m := NewAutopilotModel(snap, NewTheme(ModeColor), true, actions)
			m.HandleKey(runeKey(k))
			if called || !m.statusWarn || !strings.Contains(m.statusMsg, tc.want) {
				t.Errorf("mode %s key %q: called=%v status=%q, want %q", tc.mode, k, called, m.statusMsg, tc.want)
			}
		}

		standalone, _ := NewAutopilotModel(snap, NewTheme(ModeASCII), true, actions).Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		rm := NewReportModel(&state.RunRecord{Version: "6.5.0", Result: "ok"}, NewTheme(ModeASCII), 100, 30,
			ReportActions{PreloadedAutopilot: &snap, Autopilot: actions})
		rm.openAutopilot()
		overlayFoot, _ := rm.renderOverlayFooter(100)
		view := strings.Split(strings.TrimRight(ansi.Strip(standalone.(AutopilotModel).View()), "\n "), "\n")
		for _, foot := range []string{view[len(view)-1], ansi.Strip(overlayFoot)} {
			if strings.Contains(foot, "pause") || strings.Contains(foot, "run now") {
				t.Errorf("mode %s: footer offers keys that need the agent: %q", tc.mode, foot)
			}
			if got := strings.Contains(foot, "[Enter] install"); got != (tc.mode != "off") {
				t.Errorf("mode %s: install hint shown=%v: %q", tc.mode, got, foot)
			}
		}
	}
}
