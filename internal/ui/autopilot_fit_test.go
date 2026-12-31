package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func autopilotFitSnap() AutopilotSnapshot {
	return AutopilotSnapshot{
		Mode: "prefetch", Installed: true, Loaded: true, Cadence: "every 6h", NextRun: "in 5h", LastRun: "14m ago",
		NotifyPolicy: "actionable", GuardsClear: true,
		Guards: []GuardRow{
			{ID: "power", Label: "Power", Value: "AC power", OK: true},
			{ID: "thermal", Label: "Thermal", Value: "OK", OK: true},
			{ID: "network", Label: "Network", Value: "online", OK: true},
			{ID: "calls", Label: "Calls/Idle", Value: "clear (active)", OK: true},
			{ID: "disk", Label: "Disk", Value: "123.4 GB free", OK: true},
			{ID: "load", Label: "Load", Value: "normal", OK: true},
		},
		Rollbacks: []*state.RollbackRecord{{Status: "active"}},
	}
}

func autopilotFitView(snap AutopilotSnapshot, theme Theme, w, h int, ask, status string) string {
	m := NewAutopilotModel(snap, theme, true, AutopilotActions{})
	x, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = x.(AutopilotModel)
	m.confirmMode = ask
	if status != "" {
		m.setStatus(status, false)
	}
	return ansi.Strip(m.View())
}

func TestAutopilotPanelKeepsItsBorderAndMessagesAtSmallSizes(t *testing.T) {
	const status = "Re-probed macOS guards."
	deferred := autopilotFitSnap()
	deferred.GuardsClear, deferred.GuardReason = false, "battery 12% (<30%)"
	deferred.Guards[0] = GuardRow{ID: "power", Label: "Power", Value: "battery 12% (<30%)"}
	deferred.Staged = []state.StagedCask{{Token: "a"}, {Token: "b"}, {Token: "c"}}

	for _, mode := range []RenderMode{ModeColor, ModeASCII} {
		theme := NewTheme(mode)
		corner := "╰"
		if mode == ModeASCII {
			corner = "+--"
		}
		for _, size := range [][2]int{{80, 24}, {80, 20}, {60, 20}} {
			for _, snap := range []AutopilotSnapshot{autopilotFitSnap(), deferred} {
				for _, ask := range []string{"", "smart-apply"} {
					s := snap
					if ask != "" {
						s.Installed, s.Loaded = false, false
					}
					out := autopilotFitView(s, theme, size[0], size[1], ask, status)
					lines := strings.Split(out, "\n")
					bottom := false
					for _, l := range lines {
						if strings.HasPrefix(strings.TrimSpace(l), corner) && !strings.Contains(l, "Autopilot Control") {
							bottom = true
						}
					}
					if !bottom {
						t.Errorf("mode %d %v ask=%q: no bottom border:\n%s", mode, size, ask, out)
					}
					if !strings.Contains(out, status) {
						t.Errorf("mode %d %v ask=%q: status message clipped:\n%s", mode, size, ask, out)
					}
					if ask != "" && !strings.Contains(out, "y yes · Esc no") && !strings.Contains(out, "y yes | Esc no") {
						t.Errorf("mode %d %v: the question's keys are split:\n%s", mode, size, out)
					}
					if !s.GuardsClear && !strings.Contains(out, "battery 12% (<30%)") {
						t.Errorf("mode %d %v ask=%q: the guard that defers runs is missing:\n%s", mode, size, ask, out)
					}
				}
			}
		}
	}
}

func TestAutopilotPanelDoesNotCutWords(t *testing.T) {
	snap := autopilotFitSnap()
	snap.GuardsClear, snap.GuardReason = false, "low power"
	snap.Guards[0] = GuardRow{ID: "power", Label: "Power", Value: "Low Power Mode (87%)"}
	out := autopilotFitView(snap, NewTheme(ModeColor), 80, 24, "", "")
	if strings.Contains(out, "self-mana…") {
		t.Errorf("rollback note cut mid-word:\n%s", out)
	}
	if !strings.Contains(out, "Low Power Mode (87%)") {
		t.Errorf("guard value cut although the line has room for it:\n%s", out)
	}
}
