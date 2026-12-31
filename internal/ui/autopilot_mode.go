package ui

import (
	"strings"

	"github.com/HMarzban/macup/internal/config"
)

// Choosing a mode takes two steps: arrows highlight, Enter applies. Turning on
// unattended upgrades or installing the background agent also needs y.

func (a AutopilotModel) highlightedMode() string {
	if a.modeCursor == "" {
		return a.snap.Mode
	}
	return a.modeCursor
}

func (a *AutopilotModel) highlightMode(mode string) {
	a.modeCursor = mode
	if strings.EqualFold(mode, a.snap.Mode) && a.snap.Installed {
		a.modeCursor = ""
	}
}

// modeQuestion is what has to be agreed before mode can be turned on, or "".
func (a AutopilotModel) modeQuestion(mode string) string {
	install := !a.snap.Installed && !a.snap.Loaded && mode != "off"
	switch {
	case mode == "smart-apply" && install:
		return "Install the background agent and let it upgrade unattended?"
	case mode == "smart-apply":
		return "Turn on smart-apply? It upgrades packages unattended."
	case install:
		return "Install the background agent for " + mode + "?"
	}
	return ""
}

func (a *AutopilotModel) chooseMode(mode string) {
	mode = config.NormalizeScheduleMode(mode)
	a.modeCursor = ""
	if strings.EqualFold(mode, a.snap.Mode) && (a.snap.Installed || mode == "off") {
		return
	}
	if a.modeQuestion(mode) != "" {
		a.confirmMode = mode
		return
	}
	a.applyMode(mode)
}

// handleModeKey serves the mode selector. It reports whether key was used.
func (a *AutopilotModel) handleModeKey(key string) bool {
	if a.confirmMode != "" {
		switch key {
		case "y", "Y":
			mode := a.confirmMode
			a.confirmMode = ""
			a.applyMode(mode)
		case "esc", "n", "N", "q":
			a.confirmMode = ""
		case "ctrl+c":
			return false
		}
		return true
	}
	switch key {
	case "m", "right", "l":
		a.highlightMode(cycleSlice(autopilotModes, a.highlightedMode(), 1))
	case "left", "h":
		a.highlightMode(cycleSlice(autopilotModes, a.highlightedMode(), -1))
	case "1", "2", "3":
		a.highlightMode(autopilotModes[key[0]-'1'])
	case "enter":
		if a.modeCursor == "" {
			// Enter on the current mode installs the agent if it is missing.
			a.chooseMode(a.snap.Mode)
			return true
		}
		a.chooseMode(a.modeCursor)
	default:
		return false
	}
	return true
}

// agentMissing says why pause and run-now cannot act yet, or "".
func (a AutopilotModel) agentMissing() string {
	switch {
	case a.snap.Installed || a.snap.Loaded || a.snap.Paused:
		return ""
	case config.NormalizeScheduleMode(a.snap.Mode) == "off":
		return "Autopilot is off: choose a mode with ←/→, then Enter"
	}
	return "Agent not installed: press Enter to install it"
}

// questionHints is the footer while a mode change waits for y: no other key acts.
func (a AutopilotModel) questionHints() (string, bool) {
	if a.confirmMode == "" {
		return "", false
	}
	return a.theme.RenderKeyHint("y", "yes", true) + "   " + a.theme.RenderKeyHint("Esc", "no", false), true
}

// modeHelpLine describes the highlighted mode, or asks the pending question.
func (a AutopilotModel) modeHelpLine() (string, bool) {
	if a.confirmMode != "" {
		return a.modeQuestion(a.confirmMode) + "  y yes · Esc no", true
	}
	if a.modeCursor != "" {
		return "Enter applies " + a.modeCursor + ": " + autopilotModeDesc(a.modeCursor), false
	}
	return autopilotModeDesc(a.snap.Mode), false
}
