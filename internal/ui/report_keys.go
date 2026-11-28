package ui

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/state"
)

func moveCursor(cur *int, count int, key string) bool {
	if count <= 0 {
		*cur = 0
		return false
	}
	switch key {
	case "up", "k":
		if *cur > 0 {
			*cur--
		}
		return true
	case "down", "j":
		if *cur < count-1 {
			*cur++
		}
		return true
	case "pgup", "ctrl+u":
		*cur = maxInt(0, *cur-10)
		return true
	case "pgdown", "ctrl+d":
		*cur = minInt(count-1, *cur+10)
		return true
	case "g", "home":
		*cur = 0
		return true
	case "G", "end":
		*cur = count - 1
		return true
	}
	return false
}

// handleMouse adds responsive trackpad/mouse wheel scrolling (including overlays),
// 1-click tab switching across the underline rail, and click-to-focus / toggle rows.
func (m ReportModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
		keyType := tea.KeyUp
		if msg.Button == tea.MouseButtonWheelDown {
			keyType = tea.KeyDown
		}
		if m.showArcade {
			if keyType == tea.KeyUp {
				m.arcade.moveShip(-3)
			} else {
				m.arcade.moveShip(3)
			}
			return m, nil
		}
		if m.showSettings {
			m.settingsMod.HandleKey(tea.KeyMsg{Type: keyType})
			m.theme = m.settingsMod.Theme()
			return m, nil
		}
		if m.showPalette {
			return m.handlePaletteKey(tea.KeyMsg{Type: keyType})
		}
		if m.showDoctor {
			if keyType == tea.KeyUp && m.docScroll > 0 {
				m.docScroll--
			} else if keyType == tea.KeyDown {
				m.docScroll++
			}
			return m, nil
		}
		if m.showHelp {
			if keyType == tea.KeyUp && m.helpScroll > 0 {
				m.helpScroll--
			} else if keyType == tea.KeyDown {
				m.helpScroll++
			}
			return m, nil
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

	if m.showArcade {
		if relX < w/2 {
			m.arcade.moveShip(-4)
		} else {
			m.arcade.moveShip(4)
		}
		return m, nil
	}
	if m.showSettings {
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
		// Estimate card height matching renderPaletteOverlay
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
		hdrRows := 3
		if m.theme.IsASCII() {
			hdrRows = 1
		}
		firstItemY := bodyTopY + topPad + hdrRows + 2 // input + hairline
		if relX >= padLeft && relX < padLeft+mw && msg.Y >= firstItemY {
			rowOff := msg.Y - firstItemY
			visIdx := 0
			for i := scroll; i < minInt(len(cmds), scroll+maxRows); i++ {
				if unfiltered && i == 7 && i > scroll {
					if rowOff == visIdx {
						return m, nil // clicked divider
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
		return m, nil
	}

	// Body row click-to-focus & toggle across interactive tabs!
	cardHeaderRows := 3 // top border + inner title + hairline
	if m.theme.IsASCII() {
		cardHeaderRows = 1
	}
	contentY := msg.Y - bodyTopY - cardHeaderRows
	if contentY < 0 || msg.Y >= bodyTopY+bodyH || relX < 0 || relX >= w {
		return m, nil
	}

	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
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
		items := m.digest.AttentionItems
		if len(items) > 0 {
			leftW := w
			if w >= BPStandard {
				leftW = (w - BentoGap) * 55 / 100
			}
			if relX < leftW {
				scroll := keepCursorVisible(m.attnCursor, m.attnScroll, maxInt(1, viewH-1))
				idx := scroll + contentY
				if idx >= 0 && idx < len(items) {
					m.attnCursor = idx
					m.attnScroll = scroll
				}
			}
		}
	case tabSteps:
		steps := m.filteredSteps()
		if len(steps) > 0 {
			wfH := 0
			if len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0 && bodyH >= 18 {
				wfLines := BuildWaterfallLines(m.rec, CardInnerWidth(w, m.theme), "", m.theme)
				wfH = len(wfLines) + CardChromeRows(m.theme)
			}
			listContentY := msg.Y - bodyTopY - wfH - cardHeaderRows
			listH := maxInt(5, bodyH-wfH-CardChromeRows(m.theme))
			if listContentY >= 0 && listContentY < listH {
				// Map displayed line index back to step index (accounting for expanded drawers).
				var lineToStep []int
				curLine := 0
				for i, s := range steps {
					if i == m.stepCursor {
						curLine = len(lineToStep)
					}
					lineToStep = append(lineToStep, i)
					if m.stepExpanded[s.ID] {
						if len(s.Changes) > 0 {
							lineToStep = append(lineToStep, i)
						}
						for range s.Problems {
							lineToStep = append(lineToStep, i)
						}
						for range s.Details {
							lineToStep = append(lineToStep, i)
						}
					}
				}
				scroll := keepCursorVisible(curLine, m.stepScroll, maxInt(1, listH-1))
				lineIdx := scroll + listContentY
				if lineIdx >= 0 && lineIdx < len(lineToStep) {
					idx := lineToStep[lineIdx]
					wasCur := m.stepCursor == idx
					m.stepCursor = idx
					m.stepScroll = scroll
					if wasCur {
						m.stepExpanded[steps[idx].ID] = !m.stepExpanded[steps[idx].ID]
					}
				}
			}
		}
	case tabLogs:
		// Left step sidebar click switches active step log stream!
		if w >= BPStandard && relX < 32 && len(m.logStepList) > 0 {
			lScroll := keepCursorVisible(m.logStepIdx, 0, maxInt(1, viewH-1))
			idx := lScroll + contentY
			if idx >= 0 && idx < len(m.logStepList) {
				m.logStepIdx = idx
				m.logScroll = 0
				m.recomputeLogMatches()
			}
		}
	case tabApps:
		apps := m.filteredApps()
		// Toolbar (1) + blank (1) + header (1) + hairline (1) = 4 rows above app list!
		rowY := contentY - 4
		availRows := maxInt(4, viewH-4)
		if rowY >= 0 && rowY < availRows && len(apps) > 0 {
			scroll := keepCursorVisible(m.appsCursor, m.appsScroll, availRows)
			idx := scroll + rowY
			if idx >= 0 && idx < len(apps) {
				wasCur := m.appsCursor == idx
				m.appsCursor = idx
				m.appsScroll = scroll
				a := apps[idx]
				// Clicking checkbox region (left 10 cols) OR clicking the already-focused row toggles selection!
				if (relX <= 10 || wasCur) && a.HomebrewCask != "" && !m.appsAdopted[a.HomebrewCask] {
					m.appsSelected[a.HomebrewCask] = !m.appsSelected[a.HomebrewCask]
				}
			}
		}
	case tabHistory:
		// Header (1) + hairline (1) = 2 rows above run list!
		rowY := contentY - 2
		if rowY >= 0 && len(m.histRuns) > 0 {
			scroll := keepCursorVisible(m.histCursor, m.histScroll, maxInt(4, m.bodyHeight()-12))
			idx := scroll + rowY
			if idx >= 0 && idx < len(m.histRuns) {
				m.histCursor = idx
				m.histScroll = scroll
			}
		}
	}
	return m, nil
}

func (m ReportModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "esc":
		// Layered non-destructive Esc: clear search -> clear Apps multi-select -> return to Overview.
		if m.query != "" {
			m.query = ""
			m.searchIn.SetValue("")
			m.rebuildChangeRows()
			m.recomputeLogMatches()
			return m, nil
		}
		if m.activeTab == tabApps && len(m.appsSelected) > 0 {
			m.appsSelected = make(map[string]bool)
			return m, m.setToast("Cleared app selection", false)
		}
		if m.activeTab != tabOverview {
			return m, m.switchTab(tabOverview)
		}
		return m, nil
	case "?":
		m.showHelp = true
		m.helpScroll = 0
		return m, nil
	case "S":
		m.openSettings()
		return m, nil
	case ":":
		m.showPalette = true
		m.paletteCur = 0
		m.paletteScroll = 0
		m.paletteIn.SetValue("")
		m.paletteIn.Focus()
		return m, textinput.Blink

	// Direct tab jumps (1-7)
	case "1":
		return m, m.switchTab(tabOverview)
	case "2":
		return m, m.switchTab(tabChanges)
	case "3":
		return m, m.switchTab(tabAttention)
	case "4":
		return m, m.switchTab(tabSteps)
	case "5":
		return m, m.switchTab(tabLogs)
	case "6":
		return m, m.switchTab(tabApps)
	case "7":
		return m, m.switchTab(tabHistory)
	case "tab", "right":
		return m, m.switchTab((m.activeTab + 1) % tabCount)
	case "shift+tab", "left":
		return m, m.switchTab((m.activeTab + tabCount - 1) % tabCount)

	// Global actions
	case "/":
		if m.activeTab == tabChanges || m.activeTab == tabSteps || m.activeTab == tabLogs || m.activeTab == tabApps {
			m.searching = true
			m.searchIn.Focus()
			return m, textinput.Blink
		}
		return m, nil
	case "c":
		md := RenderReport(m.rec, ReportOptions{Mode: ModeMD, Full: true})
		return m, copyToClipboardCmd(md, "✔ Copied Markdown report to clipboard")
	case "o":
		return m, m.openExternalCmd()
	case "e":
		if m.rec.LogPath != "" {
			pager := os.Getenv("PAGER")
			if pager == "" {
				pager = "less"
			}
			args := []string{m.rec.LogPath}
			if strings.HasSuffix(pager, "less") {
				args = []string{"-R", "+G", m.rec.LogPath}
			}
			return m, tea.ExecProcess(exec.Command(pager, args...), func(err error) tea.Msg {
				return pagerDoneMsg{err: err}
			})
		}
		return m, nil
	}

	// Tab-specific navigation & contextual actions
	switch m.activeTab {
	case tabOverview:
		return m.handleOverviewKey(msg)
	case tabChanges:
		return m.handleChangesKey(msg)
	case tabAttention:
		return m.handleAttentionKey(msg)
	case tabSteps:
		return m.handleStepsKey(msg)
	case tabLogs:
		return m.handleLogsKey(msg)
	case tabApps:
		return m.handleAppsKey(msg)
	case tabHistory:
		return m.handleHistoryKey(msg)
	}
	return m, nil
}

func (m ReportModel) handleOverviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	bodyH := m.bodyHeight()
	totalLines := len(m.overviewLines(ShellWidth(m.width), bodyH))
	maxOff := maxInt(0, totalLines-bodyH)

	switch msg.String() {
	case "up", "k":
		if m.overScroll > 0 {
			m.overScroll--
		}
	case "down", "j":
		if m.overScroll < maxOff {
			m.overScroll++
		}
	case "pgup", "ctrl+u":
		m.overScroll = maxInt(0, m.overScroll-8)
	case "pgdown", "ctrl+d":
		m.overScroll = minInt(maxOff, m.overScroll+8)
	case "g", "home":
		m.overScroll = 0
	case "G", "end":
		m.overScroll = maxOff
	case "enter", " ":
		if m.digest.UnresolvedAttn > 0 {
			return m, m.switchTab(tabAttention)
		} else if m.digest.TotalChanges > 0 {
			return m, m.switchTab(tabChanges)
		} else {
			return m, m.switchTab(tabSteps)
		}
	case "u":
		// Direct 1-keystroke deferred cask upgrade from Overview!
		for i, it := range m.digest.AttentionItems {
			if it.Kind == AttnDeferred && !it.Resolved && it.HomebrewCask != "" {
				m.attnCursor = i
				if m.actions.BuildDeferredUpgradeExec == nil {
					return m, m.switchTab(tabAttention)
				}
				m.confirm = confirmState{
					kind:    confirmDeferredUpgrade,
					appName: fallbackStr(it.AppName, it.HomebrewCask),
					cask:    it.HomebrewCask,
					prompt:  fmt.Sprintf("Quit %s, upgrade cached cask '%s' & reopen?  [y] run now  [n/Esc] cancel", fallbackStr(it.AppName, it.HomebrewCask), it.HomebrewCask),
				}
				return m, nil
			}
		}
	case "R":
		ids := m.retryableStepIDs()
		if len(ids) > 0 && m.actions.BuildRetryExec != nil {
			m.confirm = confirmState{
				kind:    confirmRetryAll,
				prompt:  fmt.Sprintf("Retry %d steps (%s)?  [y] run now  [n/Esc] cancel", len(ids), strings.Join(ids, ", ")),
				stepIDs: ids,
			}
		}
	}
	return m, nil
}

func (m ReportModel) handleChangesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	viewH := maxInt(1, m.bodyHeight()-3)
	if m.digest.TotalChanges == 0 {
		switch key {
		case "up", "k":
			m.chgScroll = maxInt(0, m.chgScroll-1)
		case "down", "j":
			m.chgScroll++
		case "pgup", "ctrl+u":
			m.chgScroll = maxInt(0, m.chgScroll-8)
		case "pgdown", "ctrl+d":
			m.chgScroll += 8
		case "g", "home":
			m.chgScroll = 0
		}
		return m, nil
	}
	if moveCursor(&m.chgCursor, len(m.chgRows), key) {
		m.chgScroll = keepCursorVisible(m.chgCursor, m.chgScroll, viewH)
		return m, nil
	}
	switch key {
	case "enter", " ":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) {
			r := m.chgRows[m.chgCursor]
			if r.isGroup {
				m.chgCollapsed[r.group] = !m.chgCollapsed[r.group]
				m.rebuildChangeRows()
				m.chgScroll = keepCursorVisible(m.chgCursor, m.chgScroll, viewH)
			}
		}
	case "E":
		anyCollapsed := false
		for _, g := range m.digest.Groups {
			if m.chgCollapsed[g] {
				anyCollapsed = true
				break
			}
		}
		for _, g := range m.digest.Groups {
			m.chgCollapsed[g] = !anyCollapsed
		}
		m.rebuildChangeRows()
		m.chgScroll = keepCursorVisible(m.chgCursor, m.chgScroll, viewH)
	case "l":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && m.chgRows[m.chgCursor].stepID != "" {
			m.jumpToStepLogs(m.chgRows[m.chgCursor].stepID)
		}
	case "p":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			r := m.chgRows[m.chgCursor]
			pkg := r.change.Name
			isBrew := r.group == "Formulae" || r.group == "Casks" || r.group == "Greedy casks"
			if !isBrew || pkg == "" {
				return m, m.setToast("Pin is available on Homebrew formulae and casks", true)
			}
			if m.actions.PinPackage == nil {
				return m, m.setToast("Run 'macup pin "+pkg+"' from your shell to pin", false)
			}
			kind := "formula (brew pin)"
			if r.group != "Formulae" {
				kind = "cask (add to ignore_casks)"
			}
			m.confirm = confirmState{
				kind:     confirmPin,
				pinGroup: r.group,
				pinPkg:   pkg,
				prompt:   fmt.Sprintf("Pin %s as %s?  [y] pin now  [n/Esc] cancel", pkg, kind),
			}
		}
	case "y":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			return m, copyToClipboardCmd(m.chgRows[m.chgCursor].change.Display, "✔ Copied change to clipboard")
		}
	}
	return m, nil
}

func (m ReportModel) handleAttentionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.digest.AttentionItems
	key := msg.String()
	viewH := maxInt(1, m.bodyHeight()-3)
	if moveCursor(&m.attnCursor, len(items), key) {
		m.attnScroll = keepCursorVisible(m.attnCursor, m.attnScroll, viewH)
		return m, nil
	}
	// Enter / Space dispatches the selected item's primary action!
	if (key == "enter" || key == " ") && m.attnCursor >= 0 && m.attnCursor < len(items) {
		it := items[m.attnCursor]
		if !it.Resolved {
			switch {
			case it.Kind == AttnDeferred && it.HomebrewCask != "":
				key = "u"
			case it.Kind == AttnSparkle && it.HomebrewCask != "":
				key = "a"
			case it.Kind == AttnMacOS || (it.Kind == AttnSparkle && it.DownloadURL != ""):
				return m, m.openExternalCmd()
			case it.StepID != "" && m.actions.BuildRetryExec != nil:
				key = "r"
			case it.StepID != "":
				key = "l"
			}
		} else if it.StepID != "" {
			key = "l"
		}
	}
	switch key {
	case "a":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved {
				m.confirm = confirmState{
					kind:    confirmAdopt,
					appName: it.AppName,
					cask:    it.HomebrewCask,
					prompt:  fmt.Sprintf("Adopt %s (%s)?  [y] --adopt  [f] --force (upgrade)  [n/Esc] cancel", it.AppName, it.HomebrewCask),
				}
			}
		}
	case "u":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.Kind == AttnDeferred && it.HomebrewCask != "" && !it.Resolved {
				if m.actions.BuildDeferredUpgradeExec == nil {
					return m, m.setToast("Run: brew upgrade --cask "+it.HomebrewCask, false)
				}
				prompt := fmt.Sprintf("Upgrade cached '%s' now?  [y] upgrade now  [n/Esc] cancel", it.HomebrewCask)
				if it.AppName != "" {
					prompt = fmt.Sprintf("Quit %s, upgrade cached '%s' & reopen?  [y] upgrade now  [n/Esc] cancel", it.AppName, it.HomebrewCask)
				}
				m.confirm = confirmState{
					kind:    confirmDeferredUpgrade,
					appName: it.AppName,
					cask:    it.HomebrewCask,
					prompt:  prompt,
				}
			}
		}
	case "r":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.StepID != "" && m.actions.BuildRetryExec != nil {
				m.confirm = confirmState{
					kind:    confirmRetry,
					stepIDs: []string{it.StepID},
					prompt:  fmt.Sprintf("Retry step '%s'?  [y] run now  [n/Esc] cancel", it.StepID),
				}
			}
		}
	case "R":
		ids := m.retryableStepIDs()
		if len(ids) > 0 && m.actions.BuildRetryExec != nil {
			m.confirm = confirmState{
				kind:    confirmRetryAll,
				stepIDs: ids,
				prompt:  fmt.Sprintf("Retry %d steps (%s)?  [y] run now  [n/Esc] cancel", len(ids), strings.Join(ids, ", ")),
			}
		}
	case "l":
		if m.attnCursor >= 0 && m.attnCursor < len(items) && items[m.attnCursor].StepID != "" {
			m.jumpToStepLogs(items[m.attnCursor].StepID)
		}
	case "y":
		if m.attnCursor >= 0 && m.attnCursor < len(items) && len(items[m.attnCursor].FixCommands) > 0 {
			cmd := items[m.attnCursor].FixCommands[0]
			return m, copyToClipboardCmd(cmd, "✔ Copied fix command: "+cmd)
		}
	}
	return m, nil
}

func (m ReportModel) filteredSteps() []state.StepRecord {
	q := strings.ToLower(strings.TrimSpace(m.query))
	var out []state.StepRecord
	for _, s := range m.rec.Steps {
		switch m.stepFilter {
		case filterActiveChanged:
			if len(s.Changes) == 0 && len(s.Problems) == 0 {
				continue
			}
		case filterProblems:
			if len(s.Problems) == 0 && s.Status != state.StatusWarn && s.Status != state.StatusFail {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(s.ShortName+" "+s.ID+" "+s.Summary), q) {
			continue
		}
		out = append(out, s)
	}
	switch m.stepSort {
	case sortSlowest:
		sort.SliceStable(out, func(i, j int) bool { return out[i].DurationSec > out[j].DurationSec })
	case sortStatus:
		sort.SliceStable(out, func(i, j int) bool { return out[i].Status.Rank() > out[j].Status.Rank() })
	}
	return out
}

func (m ReportModel) handleStepsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	steps := m.filteredSteps()
	key := msg.String()
	listH := maxInt(5, m.bodyHeight()-11)
	if moveCursor(&m.stepCursor, len(steps), key) {
		m.stepScroll = keepCursorVisible(m.stepCursor, m.stepScroll, listH)
		return m, nil
	}
	switch key {
	case "s":
		m.stepSort = (m.stepSort + 1) % 3
		m.stepCursor = 0
		m.stepScroll = 0
	case "f":
		m.stepFilter = (m.stepFilter + 1) % 3
		m.stepCursor = 0
		m.stepScroll = 0
	case "enter", " ":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) {
			id := steps[m.stepCursor].ID
			m.stepExpanded[id] = !m.stepExpanded[id]
		}
	case "l":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) {
			m.jumpToStepLogs(steps[m.stepCursor].ID)
		}
	case "r":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) && m.actions.BuildRetryExec != nil {
			st := steps[m.stepCursor]
			m.confirm = confirmState{
				kind:    confirmRetry,
				stepIDs: []string{st.ID},
				prompt:  fmt.Sprintf("Retry step '%s'?  [y] run now  [n/Esc] cancel", st.ID),
			}
		}
	}
	return m, nil
}

func (m ReportModel) currentLogLines() []string {
	if m.logStepIdx <= 0 || m.logStepIdx >= len(m.logStepList) {
		return m.allLogs
	}
	return m.logsByStep[m.logStepList[m.logStepIdx]]
}

func (m *ReportModel) recomputeLogMatches() {
	m.logMatchIdx = nil
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return
	}
	for i, ln := range m.currentLogLines() {
		if strings.Contains(strings.ToLower(ln), q) {
			m.logMatchIdx = append(m.logMatchIdx, i)
		}
	}
}

func (m ReportModel) handleLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	lines := m.currentLogLines()
	viewH := maxInt(1, m.bodyHeight()-2)
	maxOff := maxInt(0, len(lines)-viewH)
	switch msg.String() {
	case "up", "k":
		if m.logScroll > 0 {
			m.logScroll--
		}
	case "down", "j":
		if m.logScroll < maxOff {
			m.logScroll++
		}
	case "pgup", "ctrl+u":
		m.logScroll = maxInt(0, m.logScroll-12)
	case "pgdown", "ctrl+d":
		m.logScroll = minInt(maxOff, m.logScroll+12)
	case "g", "home":
		m.logScroll = 0
	case "G", "end":
		m.logScroll = maxOff
	case "[":
		if m.logStepIdx > 0 {
			m.logStepIdx--
		} else {
			m.logStepIdx = len(m.logStepList) - 1
		}
		m.logScroll = 0
		m.recomputeLogMatches()
	case "]":
		m.logStepIdx = (m.logStepIdx + 1) % len(m.logStepList)
		m.logScroll = 0
		m.recomputeLogMatches()
	case "w":
		m.logWrap = !m.logWrap
	case "n":
		if len(m.logMatchIdx) > 0 {
			m.logCurMatch = (m.logCurMatch + 1) % len(m.logMatchIdx)
			m.logScroll = minInt(maxOff, m.logMatchIdx[m.logCurMatch])
		}
	case "N":
		if len(m.logMatchIdx) > 0 {
			m.logCurMatch = (m.logCurMatch + len(m.logMatchIdx) - 1) % len(m.logMatchIdx)
			m.logScroll = minInt(maxOff, m.logMatchIdx[m.logCurMatch])
		}
	}
	return m, nil
}

func (m ReportModel) retryableStepIDs() []string {
	seen := make(map[string]bool)
	var ids []string
	for _, it := range m.digest.AttentionItems {
		if it.Resolved || it.StepID == "" || it.StepID == "macos-updates" || it.StepID == "apps-audit" {
			continue
		}
		if !seen[it.StepID] {
			seen[it.StepID] = true
			ids = append(ids, it.StepID)
		}
	}
	return ids
}

func (m ReportModel) openSoftwareUpdateCmd() tea.Cmd {
	return func() tea.Msg {
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension").Start()
		return toastMsg{text: "Opened macOS Software Update"}
	}
}

func (m ReportModel) openExternalCmd() tea.Cmd {
	// Tab 3 Attention: open Sparkle download URL when focused on a Sparkle item.
	if m.activeTab == tabAttention && m.attnCursor >= 0 && m.attnCursor < len(m.digest.AttentionItems) {
		it := m.digest.AttentionItems[m.attnCursor]
		if it.Kind == AttnSparkle && it.DownloadURL != "" {
			return func() tea.Msg {
				_ = exec.Command("open", it.DownloadURL).Start()
				return toastMsg{text: "Opened download link for " + it.AppName}
			}
		}
	}
	// Tab 6 Apps: reveal the .app in Finder!
	if m.activeTab == tabApps {
		apps := m.filteredApps()
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if a.Path != "" {
				p := a.Path
				name := a.Name
				return func() tea.Msg {
					_ = exec.Command("open", "-R", p).Start()
					return toastMsg{text: "Revealed " + name + " in Finder"}
				}
			}
		}
	}
	return m.openSoftwareUpdateCmd()
}

func copyToClipboardCmd(content, okMsg string) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("pbcopy")
		cmd.Stdin = strings.NewReader(content)
		if err := cmd.Run(); err != nil {
			return toastMsg{text: "Couldn't copy to clipboard", warn: true}
		}
		return toastMsg{text: okMsg}
	}
}
