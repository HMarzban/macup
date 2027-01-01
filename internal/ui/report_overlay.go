package ui

import (
	"strconv"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// activeOverlay is the single closed mutually-exclusive modal/overlay state for ReportModel,
// replacing 8 independent overlay booleans and 4 eight-branch dispatch ladders.
type activeOverlay uint8

const (
	overlayNone activeOverlay = iota
	overlayHelp
	overlayPalette
	overlayDoctor
	overlaySettings
	overlayAutopilot
	overlayRollback
	overlayNotes
	overlayArcade
	overlayProviders
)

// setOverlay transitions ReportModel cleanly into ov, guaranteeing strict mutual exclusion
// and canceling any in-flight release-notes fetch when leaving overlayNotes.
func (m *ReportModel) setOverlay(ov activeOverlay) {
	if m.overlay == overlayNotes && ov != overlayNotes {
		m.resetNotesModalState()
	}
	m.searching = false
	m.searchIn.Blur()
	m.overlay = ov
}

// closeOverlay dismisses any active overlay and returns to the active report tab.
func (m *ReportModel) closeOverlay() {
	m.setOverlay(overlayNone)
}

func (m ReportModel) renderActiveOverlay(w, bodyH int) (string, bool) {
	switch m.overlay {
	case overlayArcade:
		return m.arcade.Render(w, bodyH, m.theme), true
	case overlaySettings:
		return m.settingsMod.RenderOverlay(w, bodyH), true
	case overlayAutopilot:
		return m.autopilotMod.RenderOverlay(w, bodyH), true
	case overlayNotes:
		return m.renderNotesOverlay(w, bodyH), true
	case overlayRollback:
		return m.renderRollbackOverlay(w, bodyH), true
	case overlayPalette:
		return m.renderPaletteOverlay(w, bodyH), true
	case overlayDoctor:
		return m.renderDoctorOverlay(w, bodyH), true
	case overlayProviders:
		return m.providersOv.Render(w, bodyH, m.theme), true
	case overlayHelp:
		return m.renderHelpOverlay(w, bodyH), true
	default:
		return "", false
	}
}

func (m ReportModel) renderOverlayFooter(w int) (string, bool) {
	kh := func(k, l string) string { return m.theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return m.theme.RenderKeyHint(k, l, true) }

	switch m.overlay {
	case overlayArcade:
		return m.arcade.RenderFooter(m.theme, "back to report", w), true
	case overlaySettings:
		right := kh("Esc", "close")
		hints := []string{kh("↑/↓", "nav")}
		if m.settingsMod.cursor >= 0 && m.settingsMod.cursor < len(m.settingsMod.rows) && m.settingsMod.rows[m.settingsMod.cursor].id != "font_info" {
			hints = append(hints, kh("←/→ Space", "change"))
		}
		if m.settingsMod.dirty {
			hints = append(hints, kha("s", "save config.toml"))
		} else {
			hints = append(hints, kh("s", "save"))
		}
		hints = append(hints, kh("r", "defaults"))
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w), true
	case overlayAutopilot:
		if hints, asking := m.autopilotMod.questionHints(); asking {
			return RenderShellFooter(m.theme, hints, "", w), true
		}
		right := kh("Esc", "close")
		snap := m.autopilotMod.Snapshot()
		pauseLbl := "pause"
		if snap.Paused {
			pauseLbl = "resume"
		}
		hints := []string{kha("m/←→", "mode")}
		if m.autopilotMod.modeCursor != "" {
			hints = append(hints, kha("Enter", "apply"))
		} else if m.autopilotMod.agentMissing() != "" && config.NormalizeScheduleMode(snap.Mode) != "off" {
			hints = append(hints, kha("Enter", "install"))
		}
		if config.NormalizeScheduleMode(snap.Mode) != "off" && m.autopilotMod.agentMissing() == "" {
			hints = append(hints, kh("p", pauseLbl))
			if m.actions.Autopilot.RunNow != nil {
				hints = append(hints, kh("r", "run now"))
			}
		}
		hints = append(hints, kh("g", "guards"))
		if m.actions.StartTask != nil && len(m.collectCachedTargets()) > 0 {
			hints = append(hints, kha("U", "apply"))
		}
		hints = append(hints, kh("S", "settings"))
		if m.actions.LoadRollbacks != nil {
			hints = append(hints, kh("b", "rollbacks"))
		}
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w), true
	case overlayNotes:
		return m.renderNotesFooter(w), true
	case overlayRollback:
		right := kh("Esc", "close")
		recs := m.filteredRollbacks()
		var hints []string
		if len(recs) > 1 {
			hints = append(hints, kh("↑/↓", "select"))
		}
		if len(recs) > 0 {
			hints = append(hints, kha("Enter", "rollback"))
			if m.actions.ClearQuarantine != nil && m.rollbackCur >= 0 && m.rollbackCur < len(recs) {
				if _, isQ := m.isRollbackQuarantined(recs[m.rollbackCur]); isQ {
					hints = append(hints, kh("u", "un-quarantine"))
				}
			}
		}
		if m.rollbackFilter != "" {
			hints = append(hints, kh("a", "show all"))
		}
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w), true
	case overlayPalette:
		right := kh("Esc", "close")
		left := FitKeyHints([]string{kh("↑/↓", "select"), kha("Enter", "run command"), kh("type", "fuzzy filter")}, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w), true
	case overlayDoctor:
		right := kh("Esc", "return")
		var hints []string
		if m.doctorMaxScroll() > 0 {
			hints = append(hints, kh("↑/↓", "scroll"))
		}
		if m.actions.RunDoctor != nil {
			hints = append(hints, kh("r", "re-run"))
		}
		for _, c := range m.doctorRep.Checks {
			if c.Fix != "" && c.Status != state.StatusOK {
				hints = append(hints, kh("y", "copy fix"))
				break
			}
		}
		left := FitKeyHints(hints, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w), true
	case overlayProviders:
		return m.providersOv.RenderFooter(m.theme, w), true
	case overlayHelp:
		right := kh("Esc", "close")
		hints := []string{kh("?", "toggle")}
		if m.helpMaxScroll() > 0 {
			hints = append([]string{kh("↑/↓", "scroll")}, hints...)
		}
		left := FitKeyHints(hints, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w), true
	default:
		return "", false
	}
}

func (m ReportModel) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	if m.confirm.kind != confirmNone {
		return m, nil, false
	}
	switch m.overlay {
	case overlayNone:
		return m, nil, false

	case overlayArcade:
		closed, quitApp := m.arcade.HandleKey(msg)
		if quitApp {
			m.quitting = true
			return m, tea.Quit, true
		}
		if closed {
			m.closeOverlay()
		}
		return m, nil, true

	case overlaySettings:
		if msg.String() == "ctrl+c" {
			if m.settingsMod.dirty {
				m.settingsMod.revertPreview()
			}
			m.theme = m.settingsMod.Theme()
			m.paletteIn = newPaletteInput(m.theme)
			m.closeOverlay()
			m.quitting = true
			return m, tea.Quit, true
		}
		closed, savedNow := m.settingsMod.HandleKey(msg)
		m.theme = m.settingsMod.Theme()
		m.paletteIn = newPaletteInput(m.theme)
		if closed {
			m.closeOverlay()
			return m, nil, true
		}
		if savedNow {
			if m.actions.Autopilot.Refresh != nil {
				snap := m.actions.Autopilot.Refresh()
				m.autopilotSnap = &snap
			}
			notice := m.settingsMod.StatusMsg()
			if strings.TrimSpace(notice) == "" {
				notice = "✔ Preferences saved to config.toml"
			}
			return m, m.setToast(notice, false), true
		}
		return m, nil, true

	case overlayAutopilot:
		if msg.String() == "ctrl+c" {
			m.closeOverlay()
			m.quitting = true
			return m, tea.Quit, true
		}
		intent, status := m.autopilotMod.HandleKey(msg)
		snap := m.autopilotMod.Snapshot()
		m.autopilotSnap = &snap
		switch intent {
		case AutopilotClose:
			m.closeOverlay()
			return m, nil, true
		case AutopilotOpenSettings:
			m.openSettings()
			return m, nil, true
		case AutopilotOpenRollback:
			m.openRollbackInspector("")
			return m, nil, true
		case AutopilotFlushCached:
			m.closeOverlay()
			return m, m.triggerBatchCachedConfirm(), true
		}
		if status != "" {
			return m, m.setToast(status, m.autopilotMod.statusWarn), true
		}
		return m, nil, true

	case overlayNotes:
		model, cmd := m.handleNotesKey(msg)
		return model, cmd, true

	case overlayRollback:
		model, cmd := m.handleRollbackKey(msg)
		return model, cmd, true

	case overlayPalette:
		model, cmd := m.handlePaletteKey(msg)
		return model, cmd, true

	case overlayDoctor:
		key := msg.String()
		if scrollOffset(&m.docScroll, m.doctorMaxScroll(), 8, key) {
			return m, nil, true
		}
		switch key {
		case "esc", "q", "enter":
			m.closeOverlay()
			m.docScroll = 0
		case "r":
			if m.actions.RunDoctor != nil {
				m.doctorLoading = true
				m.docScroll = 0
				return m, func() tea.Msg {
					return doctorLoadedMsg{report: m.actions.RunDoctor()}
				}, true
			}
		case "y":
			for _, c := range m.doctorRep.Checks {
				if c.Fix != "" && c.Status != state.StatusOK {
					return m, copyToClipboardCmd(c.Fix, "✔ Copied doctor fix: "+c.Fix), true
				}
			}
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit, true
		}
		return m, nil, true

	case overlayProviders:
		if msg.String() == "ctrl+c" && !m.providersOv.Searching() {
			m.quitting = true
			return m, tea.Quit, true
		}
		if m.providersOv.HandleKey(msg, m.bodyHeight()) {
			m.closeOverlay()
		}
		return m, nil, true

	case overlayHelp:
		key := msg.String()
		if scrollOffset(&m.helpScroll, m.helpMaxScroll(), 8, key) {
			return m, nil, true
		}
		switch key {
		case "?", "esc", "q", "enter":
			m.closeOverlay()
			m.helpScroll = 0
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit, true
		}
		return m, nil, true
	}
	return m, nil, false
}

// frameHeight returns the total line count of the rendered shell frame:
// 3 top chrome rows + 1 blank + bodyH + 1 blank + 2 bottom footer rows.
func (m ReportModel) frameHeight() int {
	return m.bodyHeight() + 7
}

// activeOverlayRect computes the shell-relative bounding ModalRect (with Y offset by bodyTopY=4)
// of the currently active Layer-1 overlay so View() and handleOverlayMouse() share exact geometry.
func (m ReportModel) activeOverlayRect(w, bodyH int) ModalRect {
	ovBody, ok := m.renderActiveOverlay(w, bodyH)
	if !ok {
		return ModalRect{}
	}
	_, x, y, fw, fh := extractOverlayBox(ovBody)
	if fw <= 0 || fh <= 0 {
		return ModalRect{}
	}
	if x+fw > w {
		if fw >= w {
			x = 0
			fw = w
		} else {
			x = maxInt(0, w-fw)
		}
	}
	if y >= bodyH {
		y = 0
	}
	if y+fh > bodyH {
		fh = bodyH - y
	}
	const bodyTopY = 4
	return ModalRect{X: x, Y: bodyTopY + y, W: fw, H: fh}
}

// activePromptRect computes the shell-relative bounding ModalRect and HitBoxes of the active Layer-2 modalPrompt.
func (m ReportModel) activePromptRect(w int) ModalRect {
	if m.confirm.kind == confirmNone {
		return ModalRect{}
	}
	totalH := m.frameHeight()
	fg, hits := RenderPromptModal(m.promptState(), m.theme, w)
	fgLines := strings.Split(fg, "\n")
	fgW := minInt(w, maxVisualWidth(fgLines))
	fgH := minInt(totalH, len(fgLines))
	x := maxInt(0, (w-fgW)/2)
	y := maxInt(0, (totalH-fgH)/2)
	shifted := make([]HitBox, len(hits))
	for i, hb := range hits {
		hb.X += x
		hb.Y += y
		shifted[i] = hb
	}
	return ModalRect{X: x, Y: y, W: fgW, H: fgH, HitBoxes: shifted}
}

func (m ReportModel) handlePromptMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd, bool) {
	if m.confirm.kind == confirmNone {
		return m, nil, false
	}
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return m, nil, true
	}
	w := ShellWidth(m.width)
	relX := msg.X - ShellMarginCols(m.width)
	rect := m.activePromptRect(w)
	id, inside := rect.HitTest(relX, msg.Y)
	if !inside {
		m.confirm = confirmState{}
		return m, nil, true
	}
	if row, ok := strings.CutPrefix(id, "review:"); ok && row != "toggle" {
		if n, err := strconv.Atoi(row); err == nil {
			m.confirm.reviewCur = n
			m.confirm.reviewKey("space")
		}
		return m, nil, true
	}
	switch id {
	case "review:toggle":
		m.confirm.reviewKey("space")
		return m, nil, true
	case "confirm:no":
		m.confirm = confirmState{}
		return m, nil, true
	case "confirm:yes":
		if m.confirm.kind == confirmRelaunch {
			return m, m.requestRelaunch(relaunchModeForIndex(m.confirm.runMenuCur)), true
		}
		mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
		return mod, cmd, true
	case "confirm:alt":
		if m.confirm.kind == confirmRetryAll {
			mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
			return mod, cmd, true
		}
		if m.confirm.adoptAltKey != "" {
			mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(m.confirm.adoptAltKey)})
			return mod, cmd, true
		}
		return m, nil, true
	case "run:update":
		return m, m.requestRelaunch(RelaunchUpdate), true
	case "run:check":
		return m, m.requestRelaunch(RelaunchCheck), true
	case "run:picker":
		return m, m.requestRelaunch(RelaunchPicker), true
	case "policy:auto", "policy:manual", "policy:default":
		for _, c := range policyChoices {
			if c.opt.id == id {
				mod, cmd := m.handlePolicyKey(m.confirm, c.opt.key)
				return mod, cmd, true
			}
		}
		return m, nil, true
	case "snooze:7d":
		mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
		return mod, cmd, true
	case "snooze:next":
		mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
		return mod, cmd, true
	case "snooze:1d":
		mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
		return mod, cmd, true
	case "snooze:30d":
		mod, cmd := m.handleConfirmKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
		return mod, cmd, true
	}
	return m, nil, true
}

func (m ReportModel) handleOverlayMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd, bool) {
	if m.overlay == overlayNone {
		return m, nil, false
	}
	if m.overlay == overlayArcade {
		m.arcade.HandleMouse(msg, ShellWidth(m.width), m.bodyHeight(), ShellMarginCols(m.width))
		return m, nil, true
	}
	if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
		if m.overlay == overlayNotes {
			model, cmd := m.handleNotesMouse(msg)
			return model, cmd, true
		}
		keyType := tea.KeyUp
		wheelKey := "up"
		if msg.Button == tea.MouseButtonWheelDown {
			keyType = tea.KeyDown
			wheelKey = "down"
		}
		switch m.overlay {
		case overlaySettings:
			m.settingsMod.HandleKey(tea.KeyMsg{Type: keyType})
			m.theme = m.settingsMod.Theme()
		case overlayAutopilot:
			// no wheel scroll
		case overlayRollback:
			model, cmd := m.handleRollbackKey(tea.KeyMsg{Type: keyType})
			return model, cmd, true
		case overlayPalette:
			model, cmd := m.handlePaletteKey(tea.KeyMsg{Type: keyType})
			return model, cmd, true
		case overlayDoctor:
			scrollOffset(&m.docScroll, m.doctorMaxScroll(), 8, wheelKey)
		case overlayProviders:
			m.providersOv.HandleKey(tea.KeyMsg{Type: keyType}, m.bodyHeight())
		case overlayHelp:
			scrollOffset(&m.helpScroll, m.helpMaxScroll(), 8, wheelKey)
		}
		return m, nil, true
	}
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return m, nil, true
	}

	w := ShellWidth(m.width)
	relX := msg.X - ShellMarginCols(m.width)
	bodyTopY := 4 // 3 top chrome rows + 1 breathing row
	bodyH := m.bodyHeight()

	// Click outside Layer-1 overlay bounding rect dismisses cleanly without leaking to underlying tab.
	ovRect := m.activeOverlayRect(w, bodyH)
	if ovRect.W > 0 && !ovRect.Contains(relX, msg.Y) {
		if m.overlay == overlaySettings {
			if m.settingsMod.dirty {
				m.settingsMod.revertPreview()
			}
			m.theme = m.settingsMod.Theme()
			m.paletteIn = newPaletteInput(m.theme)
		}
		m.closeOverlay()
		return m, nil, true
	}
	if m.overlay == overlayNotes {
		model, cmd := m.handleNotesMouse(msg)
		return model, cmd, true
	}

	switch m.overlay {
	case overlaySettings:
		m.settingsMod.width = m.width
		m.settingsMod.height = m.height
		if m.settingsMod.HandleMouse(msg.X, msg.Y, bodyTopY, w, bodyH) {
			m.theme = m.settingsMod.Theme()
			m.paletteIn = newPaletteInput(m.theme)
		}
		return m, nil, true
	case overlayAutopilot:
		m.autopilotMod.width = m.width
		m.autopilotMod.height = m.height
		intent, status := m.autopilotMod.HandleMouse(msg.X, msg.Y, bodyTopY, w, bodyH)
		snap := m.autopilotMod.Snapshot()
		m.autopilotSnap = &snap
		if intent == AutopilotClose {
			m.closeOverlay()
		}
		if status != "" {
			return m, m.setToast(status, m.autopilotMod.statusWarn), true
		}
		return m, nil, true
	case overlayRollback:
		recs := m.filteredRollbacks()
		mw := autopilotModalWidth(w)
		padLeft := 0
		if mw < w {
			padLeft = (w - mw) / 2
		}
		rowY := msg.Y - bodyTopY - CardHeaderRows(m.theme) - 2
		viewH := maxInt(5, bodyH-CardChromeRows(m.theme)-4)
		listRows := maxInt(3, viewH-2)
		if relX >= padLeft && relX < padLeft+mw && rowY >= 0 && rowY < listRows && len(recs) > 0 {
			scroll := keepCursorVisible(m.rollbackCur, m.rollbackScroll, listRows)
			idx := scroll + rowY
			if idx >= 0 && idx < len(recs) {
				m.rollbackCur = idx
				m.rollbackScroll = scroll
			}
		}
		return m, nil, true
	case overlayPalette:
		cmds := m.filteredPaletteCmds()
		mw := paletteModalWidth(w)
		padLeft := 0
		if mw < w {
			padLeft = (w - mw) / 2
		}
		iw := CardInnerWidth(mw, m.theme)
		viewRows := m.paletteViewRows(bodyH)
		rows, curLine := m.paletteDisplayRows(cmds, iw)
		scroll := m.paletteScrollForCursor(rows, curLine, viewRows)
		end := minInt(len(rows), scroll+viewRows)
		vis := rows[scroll:end]

		cardH := CardChromeRows(m.theme) + 2 + len(vis)
		topPad := paletteTopPad(cardH, bodyH)
		firstItemY := bodyTopY + topPad + CardHeaderRows(m.theme) + 2
		if relX < padLeft || relX >= padLeft+mw || msg.Y < firstItemY {
			return m, nil, true
		}
		rowOff := msg.Y - firstItemY
		if rowOff >= 0 && rowOff < len(vis) {
			cmdIdx := vis[rowOff].cmdIdx
			if cmdIdx >= 0 && cmdIdx < len(cmds) {
				m.paletteCur = cmdIdx
				m.closeOverlay()
				m.paletteIn.SetValue("")
				model, cmd := m.executePaletteCmd(cmds[cmdIdx].id)
				return model, cmd, true
			}
		}
		return m, nil, true
	case overlayDoctor, overlayHelp, overlayProviders:
		return m, nil, true
	}
	return m, nil, true
}
