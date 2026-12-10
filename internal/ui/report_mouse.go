package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// handleMouse adds responsive trackpad/mouse wheel scrolling (including overlays),
// 1-click tab switching across the underline rail, Settings/Autopilot click controls,
// and exact click-to-focus / toggle across all 7 tabs (including narrow accordion Attention).
func (m ReportModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.showArcade {
		m.arcade.HandleMouse(msg, ShellWidth(m.width), m.bodyHeight(), ShellMarginCols(m.width))
		return m, nil
	}
	if m.notes.open {
		return m.handleNotesMouse(msg)
	}
	if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
		keyType := tea.KeyUp
		wheelKey := "up"
		if msg.Button == tea.MouseButtonWheelDown {
			keyType = tea.KeyDown
			wheelKey = "down"
		}
		if m.showSettings {
			m.settingsMod.HandleKey(tea.KeyMsg{Type: keyType})
			m.theme = m.settingsMod.Theme()
			return m, nil
		}
		if m.showAutopilot {
			return m, nil
		}
		if m.showRollback {
			return m.handleRollbackKey(tea.KeyMsg{Type: keyType})
		}
		if m.showPalette {
			return m.handlePaletteKey(tea.KeyMsg{Type: keyType})
		}
		if m.showDoctor {
			scrollOffset(&m.docScroll, m.doctorMaxScroll(), 8, wheelKey)
			return m, nil
		}
		if m.showHelp {
			scrollOffset(&m.helpScroll, m.helpMaxScroll(), 8, wheelKey)
			return m, nil
		}
		if m.activeTab == tabLogs {
			w := ShellWidth(m.width)
			relX := msg.X - ShellMarginCols(m.width)
			if w >= BPStandard && relX >= 0 && relX < 32 {
				viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
				scrollOffset(&m.logSideScroll, maxInt(0, len(m.logStepList)-viewH), 8, wheelKey)
				return m, nil
			}
		}
		return m.handleKey(tea.KeyMsg{Type: keyType})
	}

	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return m, nil
	}

	w := ShellWidth(m.width)
	relX := msg.X - ShellMarginCols(m.width)
	bodyTopY := 4 // 3 top chrome rows + 1 breathing row
	bodyH := m.bodyHeight()

	if m.showSettings {
		m.settingsMod.width = m.width
		m.settingsMod.height = m.height
		if m.settingsMod.HandleMouse(msg.X, msg.Y, bodyTopY, w, bodyH) {
			m.theme = m.settingsMod.Theme()
			m.paletteIn = newPaletteInput(m.theme)
		}
		return m, nil
	}
	if m.showAutopilot {
		m.autopilotMod.width = m.width
		m.autopilotMod.height = m.height
		intent, status := m.autopilotMod.HandleMouse(msg.X, msg.Y, bodyTopY, w, bodyH)
		snap := m.autopilotMod.Snapshot()
		m.autopilotSnap = &snap
		if intent == AutopilotClose {
			m.showAutopilot = false
		}
		if status != "" {
			return m, m.setToast(status, false)
		}
		return m, nil
	}
	if m.showRollback {
		recs := m.filteredRollbacks()
		mw := autopilotModalWidth(w)
		padLeft := 0
		if mw < w {
			padLeft = (w - mw) / 2
		}
		// 2 header rows inside card (column header + hairline)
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
		return m, nil
	}

	// Command Palette modal click-to-run
	if m.showPalette {
		cmds := m.filteredPaletteCmds()
		mw := w
		if w >= 86 {
			mw = minInt(80, w-8)
		}
		padLeft := 0
		if mw < w {
			padLeft = (w - mw) / 2
		}
		chromeH := CardChromeRows(m.theme)
		maxRows := maxInt(4, bodyH-chromeH-4)
		scroll := keepCursorVisible(m.paletteCur, m.paletteScroll, maxRows)
		unfiltered := strings.TrimSpace(m.paletteIn.Value()) == ""
		itemLines := minInt(len(cmds), scroll+maxRows) - scroll
		hasDivider := unfiltered && scroll < 7 && len(cmds) > 7
		if hasDivider && itemLines < maxRows {
			itemLines++
		}
		if len(cmds) == 0 {
			itemLines = 1
		}
		cardH := chromeH + 2 + itemLines
		topPad := 0
		if cardH < bodyH {
			topPad = (bodyH - cardH) / 2
			if topPad > 4 {
				topPad = 3
			}
		}
		firstItemY := bodyTopY + topPad + CardHeaderRows(m.theme) + 2
		if relX >= padLeft && relX < padLeft+mw && msg.Y >= firstItemY {
			rowOff := msg.Y - firstItemY
			visIdx := 0
			for i := scroll; i < minInt(len(cmds), scroll+maxRows); i++ {
				if unfiltered && i == 7 && i > scroll {
					if rowOff == visIdx {
						return m, nil
					}
					visIdx++
				}
				if rowOff == visIdx {
					m.paletteCur = i
					m.showPalette = false
					m.paletteIn.SetValue("")
					return m.executePaletteCmd(cmds[i].id)
				}
				visIdx++
			}
		}
		return m, nil
	}

	if m.showDoctor || m.showHelp || m.confirm.kind != confirmNone {
		return m, nil
	}

	// Row 0 left custom Brand Icon click Easter Egg (5 taps unlocks NEON DAG // SECRET ARCADE!)
	if msg.Y == 0 && relX >= 0 && relX < 15 {
		if time.Since(m.lastBrandTap) > 4*time.Second {
			m.brandClicks = 0
		}
		m.brandClicks++
		m.lastBrandTap = time.Now()
		g := fallbackStr(m.theme.Icons.Brand, "*")
		switch m.brandClicks {
		case 1:
			return m, m.setToast(g+"  macup · tap the emblem again… (1/5)", false)
		case 2:
			return m, m.setToast(g+"  warm neon hums… (2/5)", false)
		case 3:
			return m, m.setToast(g+"  signal detected behind the DAG… (3/5)", false)
		case 4:
			return m, m.setToast(g+"  one more click to jack into NEON DAG… (4/5)", false)
		default:
			return m, m.launchArcade()
		}
	}

	// Row 1 (0-indexed) is the Tab Bar; Row 2 is its underline rail.
	if msg.Y == 1 || msg.Y == 2 {
		tb := m.computeTabBar(w)
		for _, sp := range tb.spans {
			if relX >= sp.startCol && relX < sp.endCol {
				return m, m.switchTab(sp.id)
			}
		}
		if tb.relaunchStart >= 0 && relX >= tb.relaunchStart && relX < tb.relaunchEnd {
			m.openRelaunchConfirm()
			return m, nil
		}
		return m, nil
	}

	// Body row click-to-focus & toggle across interactive tabs!
	cardHeaderRows := CardHeaderRows(m.theme)
	contentY := msg.Y - bodyTopY - cardHeaderRows
	if contentY < 0 || msg.Y >= bodyTopY+bodyH || relX < 0 || relX >= w {
		return m, nil
	}

	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
	if contentY >= viewH {
		return m, nil
	}
	switch m.activeTab {
	case tabChanges:
		if m.digest.TotalChanges > 0 && len(m.chgRows) > 0 {
			scroll := keepCursorVisible(m.chgCursor, m.chgScroll, maxInt(1, viewH-1))
			idx := scroll + contentY
			if idx >= 0 && idx < len(m.chgRows) {
				wasCur := m.chgCursor == idx
				m.chgCursor = idx
				m.chgScroll = scroll
				if wasCur && m.chgRows[idx].isGroup {
					m.chgCollapsed[m.chgRows[idx].group] = !m.chgCollapsed[m.chgRows[idx].group]
					m.rebuildChangeRows()
				}
			}
		}
	case tabAttention:
		items := m.visibleAttentionItems()
		listH, _ := m.attentionListHeight(viewH)
		if len(items) > 0 && contentY < listH {
			if w >= BPStandard {
				leftW := (w - BentoGap) * 55 / 100
				if relX < leftW {
					scroll := keepCursorVisible(m.attnCursor, m.attnScroll, maxInt(1, listH-1))
					idx := scroll + contentY
					if idx >= 0 && idx < len(items) {
						m.attnCursor = idx
						m.attnScroll = scroll
					}
				}
			} else {
				// Narrow accordion (< 94 cols): map displayed line back to exact item via shared lineToItem builder!
				_, curLineIdx, lineToItem := m.buildNarrowAttentionLines(items, w)
				scroll := keepCursorVisible(curLineIdx, m.attnScroll, maxInt(1, listH-2))
				lineIdx := scroll + contentY
				if lineIdx >= 0 && lineIdx < len(lineToItem) {
					m.attnCursor = lineToItem[lineIdx]
					m.attnScroll = scroll
				}
			}
		}
	case tabSteps:
		steps := m.filteredSteps()
		if len(steps) == 0 {
			return m, nil
		}
		wfH, listH := m.stepsListHeight(w, bodyH)
		listContentY := msg.Y - bodyTopY - wfH - cardHeaderRows
		if listContentY < 0 || listContentY >= listH {
			return m, nil
		}
		var lineToStep []int
		curLine := 0
		for i, s := range steps {
			if i == m.stepCursor {
				curLine = len(lineToStep)
			}
			for n := 0; n < 1+m.stepExpandedLineCount(s); n++ {
				lineToStep = append(lineToStep, i)
			}
		}
		scroll := clampScroll(keepCursorVisible(curLine, m.stepScroll, listH), len(lineToStep), listH)
		lineIdx := scroll + listContentY
		if lineIdx >= 0 && lineIdx < len(lineToStep) {
			idx := lineToStep[lineIdx]
			wasCur := m.stepCursor == idx
			m.stepCursor = idx
			m.stepScroll = scroll
			if wasCur {
				m.stepExpanded[steps[idx].ID] = !m.stepExpanded[steps[idx].ID]
			}
			m.syncStepScroll(steps)
		}
	case tabLogs:
		if w >= BPStandard && relX < 32 && len(m.logStepList) > 0 {
			lScroll := clampScroll(m.logSideScroll, len(m.logStepList), viewH)
			idx := lScroll + contentY
			if idx >= 0 && idx < len(m.logStepList) {
				m.logStepIdx = idx
				m.logSideScroll = keepCursorVisible(idx, lScroll, viewH)
				m.logScroll = 0
				m.recomputeLogMatches()
			}
		}
	case tabApps:
		apps := m.filteredApps()
		if !m.appsLoading && contentY == 0 {
			tb := m.appsToolbarLayout(w)
			if tb.ctaStart >= 0 && relX >= tb.ctaStart && relX < tb.ctaEnd {
				return m.buildAppsApproveConfirm(apps)
			}
			if relX >= tb.filterStart && relX < tb.filterEnd {
				m.appsFilter = (m.appsFilter + 1) % 3
				m.appsCursor = 0
				m.appsScroll = 0
			}
			return m, nil
		}
		rowY := contentY - 4
		availRows := m.appsTableAvailRows(viewH, len(apps))
		if rowY >= 0 && rowY < availRows && len(apps) > 0 {
			scroll := keepCursorVisible(m.appsCursor, m.appsScroll, availRows)
			idx := scroll + rowY
			if idx >= 0 && idx < len(apps) {
				wasCur := m.appsCursor == idx
				m.appsCursor = idx
				m.appsScroll = scroll
				a := apps[idx]
				if relX <= 10 || wasCur {
					if msg, warn := m.nonAdoptableToast(a); msg != "" {
						if warn {
							return m, m.setToastFor(msg, true, 5*time.Second)
						}
						return m, m.setToast(msg, false)
					}
					if m.isAppAdoptable(a) {
						m.setAppSelected(a.HomebrewCask, !m.appsSelected[a.HomebrewCask])
					}
				}
			}
		}
	case tabHistory:
		rowY := contentY - 2
		if rowY >= 0 && len(m.histRuns) > 0 {
			listInnerH := m.historyListInnerHeight(w, bodyH)
			maxRows := maxInt(1, listInnerH-2)
			if rowY < maxRows {
				scroll := keepCursorVisible(m.histCursor, m.histScroll, maxRows)
				idx := scroll + rowY
				if idx >= 0 && idx < len(m.histRuns) {
					wasCur := m.histCursor == idx
					m.histCursor = idx
					m.histScroll = scroll
					if wasCur {
						chosen := m.histRuns[idx]
						m.loadRunIntoReport(chosen, idx == 0, idx+1)
						m.activeTab = tabOverview
						return m, m.setToast(fmt.Sprintf("Loaded Run #%d (%s)", idx+1, chosen.Start.Format("Mon 02 Jan 15:04")), false)
					}
				}
			}
		}
	}
	return m, nil
}
