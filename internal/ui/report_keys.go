package ui

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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

func scrollOffset(scroll *int, maxOff, pageStep int, key string) bool {
	if maxOff < 0 {
		maxOff = 0
	}
	switch key {
	case "up", "k":
		*scroll = maxInt(0, minInt(*scroll, maxOff)-1)
		return true
	case "down", "j":
		*scroll = minInt(maxOff, maxInt(0, *scroll)+1)
		return true
	case "pgup", "ctrl+u":
		*scroll = maxInt(0, minInt(*scroll, maxOff)-pageStep)
		return true
	case "pgdown", "ctrl+d":
		*scroll = minInt(maxOff, maxInt(0, *scroll)+pageStep)
		return true
	case "g", "home":
		*scroll = 0
		return true
	case "G", "end":
		*scroll = maxOff
		return true
	}
	return false
}

func (m ReportModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.closeNotesModal()
		m.quitting = true
		return m, tea.Quit
	case "esc":
		if m.query != "" {
			m.query = ""
			m.searchIn.SetValue("")
			m.rebuildChangeRows()
			m.recomputeLogMatches()
			m.clampAppsCursor()
			m.syncStepScroll(m.filteredSteps())
			return m, nil
		}
		if m.activeTab == tabHistory && m.histDiffMode {
			m.histDiffMode = false
			m.syncHistoryScroll()
			return m, nil
		}
		if m.activeTab == tabApps && len(m.selectedAppTargets()) > 0 {
			m.appsSelected = make(map[string]bool)
			return m, m.setToast("Cleared app selection", false)
		}
		if m.activeTab != tabOverview {
			return m, m.switchTab(tabOverview)
		}
		return m, nil
	case "?":
		m.setOverlay(overlayHelp)
		m.helpScroll = 0
		return m, nil
	case "S":
		m.openSettings()
		return m, nil
	case "P":
		m.openAutopilot()
		return m, nil
	case "D":
		return m, m.openDoctor()
	case ":":
		m.setOverlay(overlayPalette)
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
		if m.activeTab != tabAttention {
			return m, m.openExternalCmd()
		}
	case "e":
		m.jumpToFullLogBottom()
		return m, nil
	case "x", "X":
		if m.actions.CanRelaunch {
			m.openRelaunchConfirm()
			return m, nil
		}
		return m, nil
	}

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

func (m ReportModel) buildDeferredConfirm(it AttentionItem) (confirmState, bool) {
	pkg := fallbackStr(it.PackageName, it.HomebrewCask)
	if pkg == "" {
		return confirmState{}, false
	}
	kind := fallbackStr(it.PackageKind, "cask")
	cmd := "brew upgrade --cask " + pkg
	if kind == "formula" {
		cmd = "brew upgrade " + pkg
	}
	target := targetFromAttention(it)
	openWarn := ""
	if kind == "cask" && it.AppName != "" {
		openWarn = it.AppName + " will quit and reopen if it is running"
		if target.Running {
			openWarn = it.AppName + " is running: it will quit and reopen"
		}
	}
	return confirmState{
		kind:          confirmDeferredUpgrade,
		cachedTargets: []CachedUpgradeTarget{target},
		appName:       it.AppName,
		cask:          pkg,
		pkgKind:       kind,
		openWarning:   openWarn,
		cmdPreview:    cmd,
		prompt:        it.upgradeLabel() + "?  [y] upgrade now  [n/Esc] cancel",
	}, true
}

func (m ReportModel) handleOverviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	bodyH := m.bodyHeight()
	maxOff := maxInt(0, len(m.overviewLines(ShellWidth(m.width), bodyH))-bodyH)
	key := msg.String()
	if scrollOffset(&m.overScroll, maxOff, 8, key) {
		return m, nil
	}

	switch key {
	case "enter", " ":
		if m.digest.UnresolvedAttn > 0 {
			return m, m.switchTab(tabAttention)
		}
		if m.digest.TotalChanges > 0 {
			return m, m.switchTab(tabChanges)
		}
		return m, m.switchTab(tabSteps)
	case "u":
		for i, it := range m.visibleAttentionItems() {
			if !it.canDirectUpgrade() || it.Snoozed {
				continue
			}
			m.attnCursor = i
			if m.actions.StartTask == nil {
				return m, m.switchTab(tabAttention)
			}
			if cs, ok := m.buildDeferredConfirm(it); ok {
				m.confirm = cs
			}
			return m, nil
		}
	case "U":
		return m, m.triggerBatchCachedConfirm()
	case "R":
		return m, m.triggerRetryAllConfirm(false)
	}
	return m, nil
}

func changeKindForGroup(group string) string {
	switch group {
	case "Formulae", "Homebrew formulae":
		return "formula"
	case "Casks", "Greedy casks", "Homebrew casks":
		return "cask"
	default:
		return ""
	}
}

func (m ReportModel) handleChangesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	bodyH := m.bodyHeight()
	if m.digest.TotalChanges == 0 {
		viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
		totalLines := 2
		if n := len(m.digest.AllCurrent); n > 0 {
			cols := changesZeroCols(ShellWidth(m.width))
			totalLines = 3 + (n+cols-1)/cols
		}
		maxOff := maxInt(0, totalLines-viewH)
		if scrollOffset(&m.chgScroll, maxOff, 8, key) {
			return m, nil
		}
		if key == "b" {
			m.openRollbackInspector("")
		}
		return m, nil
	}
	listViewH := m.changesListViewH(bodyH)
	if moveCursor(&m.chgCursor, len(m.chgRows), key) {
		m.chgScroll = keepCursorVisible(m.chgCursor, m.chgScroll, maxInt(1, listViewH))
		return m, nil
	}
	switch key {
	case "enter", " ":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) {
			r := m.chgRows[m.chgCursor]
			if r.isGroup {
				m.chgCollapsed[r.group] = !m.chgCollapsed[r.group]
				m.rebuildChangeRows()
				m.chgScroll = keepCursorVisible(m.chgCursor, m.chgScroll, maxInt(1, m.changesListViewH(bodyH)))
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
		m.chgScroll = keepCursorVisible(m.chgCursor, m.chgScroll, maxInt(1, m.changesListViewH(bodyH)))
	case "l":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && m.chgRows[m.chgCursor].stepID != "" {
			m.jumpToStepLogs(m.chgRows[m.chgCursor].stepID)
		}
	case "p":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			r := m.chgRows[m.chgCursor]
			kind := changeKindForGroup(r.group)
			if kind == "" || r.change.Name == "" {
				return m, m.setToast("Pin is available on Homebrew formulae and casks", true)
			}
			return m, m.startUnifiedPinPrompt(kind, r.group, r.change.Name)
		}
	case "t":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			r := m.chgRows[m.chgCursor]
			kind := changeKindForGroup(r.group)
			if kind == "" || r.change.Name == "" {
				return m, m.setToast("Auto-policy is available on Homebrew formulae and casks", true)
			}
			return m, m.cyclePolicyAction(kind, r.change.Name, r.change.Name)
		}
	case "b":
		filterPkg := ""
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) {
			r := m.chgRows[m.chgCursor]
			if changeKindForGroup(r.group) == "" {
				return m, m.setToast("Offline rollback covers Homebrew formulae & pure-.app casks only", true)
			}
			if !r.isGroup {
				filterPkg = r.change.Name
			}
		}
		m.openRollbackInspector(filterPkg)
	case "n":
		if cmd := m.openSelectedReleaseNotes(); cmd != nil {
			return m, cmd
		}
	case "y":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			return m, copyToClipboardCmd(m.chgRows[m.chgCursor].change.Display, "✔ Copied change to clipboard")
		}
	}
	return m, nil
}

func (m ReportModel) handleAttentionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.visibleAttentionItems()
	key := msg.String()
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	listH, _ := m.attentionListHeight(viewH)
	if moveCursor(&m.attnCursor, len(items), key) {
		m.attnScroll = keepCursorVisible(m.attnCursor, m.attnScroll, maxInt(1, listH-1))
		return m, nil
	}
	// Z toggles showing snoozed items dimmed (works even when all active items are snoozed!).
	if key == "Z" {
		m.showSnoozed = !m.showSnoozed
		m.attnCursor = 0
		m.attnScroll = 0
		if m.showSnoozed {
			return m, m.setToast(fmt.Sprintf("Showing snoozed items (%d snoozed)", m.digest.SnoozedAttn), false)
		}
		return m, m.setToast("Hiding snoozed items", false)
	}
	if key == "U" {
		return m, m.triggerBatchCachedConfirm()
	}
	if key == "R" {
		return m, m.triggerRetryAllConfirm(false)
	}
	if m.attnCursor < 0 || m.attnCursor >= len(items) {
		return m, nil
	}
	it := items[m.attnCursor]
	plan := m.planForAttentionItem(it)

	if key == "enter" || key == " " {
		if pri, ok := plan.Primary(); ok {
			key = pri.Key
		} else {
			return m, nil
		}
	}

	if act, ok := plan.Find(key); ok && act.DisabledMsg != "" {
		return m, m.setToast(act.DisabledMsg, false)
	}

	switch key {
	case "b":
		if _, ok := plan.Find("b"); ok {
			m.openRollbackInspector(fallbackStr(it.PackageName, it.HomebrewCask))
		}
	case "f":
		if _, ok := plan.Find("f"); ok {
			return m, m.triggerAttentionQuickFix(it)
		}
	case "a":
		if _, ok := plan.Find("a"); ok {
			if len(m.appsRunning) == 0 {
				if running := m.detectRunningApps(); running != nil {
					m.appsRunning = running
				}
			}
			m.confirm = m.buildSingleAdoptConfirm(AdoptTarget{
				AppName:  it.AppName,
				Cask:     it.HomebrewCask,
				Path:     m.appPathFor(it.HomebrewCask, it.AppName),
				Outdated: true,
			})
		}
	case "u":
		if _, ok := plan.Find("u"); ok {
			pkg := fallbackStr(it.PackageName, it.HomebrewCask)
			if m.actions.StartTask == nil {
				if it.PackageKind == "formula" {
					return m, m.setToast("Run: brew upgrade "+pkg, false)
				}
				return m, m.setToast("Run: brew upgrade --cask "+pkg, false)
			}
			if cs, ok := m.buildDeferredConfirm(it); ok {
				m.confirm = cs
			}
		}
	case "m":
		if _, ok := plan.Find("m"); ok {
			return m, m.triggerMigrateConfirm(it)
		}
	case "o":
		if _, ok := plan.Find("o"); ok {
			return m, m.openExternalCmd()
		}
	case "z":
		if it.RuleKey == "" {
			return m, m.setToast("This item cannot be snoozed", true)
		}
		pkg := fallbackStr(it.PackageName, fallbackStr(it.HomebrewCask, it.AppName))
		kind := fallbackStr(it.PackageKind, "pkg")
		return m, m.startSnoozeAction(kind, pkg, it.NewVer, fallbackStr(it.AppName, pkg))
	case "t":
		if _, ok := plan.Find("t"); !ok {
			return m, m.setToast("Auto-policy is available on Homebrew formulae, casks, and apps", true)
		}
		pkg := fallbackStr(it.PackageName, fallbackStr(it.HomebrewCask, it.AppName))
		kind := fallbackStr(it.PackageKind, "pkg")
		return m, m.cyclePolicyAction(kind, pkg, fallbackStr(it.AppName, pkg))
	case "p":
		if _, ok := plan.Find("p"); !ok {
			return m, m.setToast("Nothing pin-able selected", true)
		}
		pkg := fallbackStr(it.PackageName, fallbackStr(it.HomebrewCask, it.AppName))
		kind := fallbackStr(it.PackageKind, "cask")
		grp := "Casks"
		if kind == "formula" {
			grp = "Formulae"
		} else if kind == "app" {
			grp = "Apps"
		}
		return m, m.startUnifiedPinPrompt(kind, grp, pkg)
	case "r":
		if _, ok := plan.Find("r"); ok {
			prompt := m.formatSingleRetryPrompt(it.StepID, it.TeamIDMismatch)
			m.confirm = confirmState{
				kind:        confirmRetry,
				stepIDs:     []string{it.StepID},
				trustTeamID: it.TeamIDMismatch && !m.isDryRun(),
				prompt:      prompt,
			}
		}
	case "n":
		if cmd := m.openSelectedReleaseNotes(); cmd != nil {
			return m, cmd
		}
	case "l":
		if it.StepID != "" {
			m.jumpToStepLogs(it.StepID)
		}
	case "y":
		if len(it.FixCommands) > 0 {
			cmd := it.FixCommands[0]
			return m, copyToClipboardCmd(cmd, "✔ Copied fix command: "+cmd)
		}
	}
	return m, nil
}

func (m ReportModel) filteredSteps() []state.StepRecord {
	if m.rec == nil {
		return nil
	}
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
	if moveCursor(&m.stepCursor, len(steps), key) {
		m.syncStepScroll(steps)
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
			m.syncStepScroll(steps)
		}
	case "l":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) {
			m.jumpToStepLogs(steps[m.stepCursor].ID)
		}
	case "r":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) && m.actions.StartTask != nil {
			st := steps[m.stepCursor]
			m.confirm = confirmState{
				kind:    confirmRetry,
				stepIDs: []string{st.ID},
				prompt:  m.formatSingleRetryPrompt(st.ID, false),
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
	m.logCurMatch = 0
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return
	}
	lines := m.currentLogLines()
	maxW := m.logContentWidth(ShellWidth(m.width))
	if m.logWrap && maxW > 12 {
		ascii := m.theme.IsASCII()
		visRow := 0
		for _, ln := range lines {
			clean := SanitizeText(ln, ascii)
			segs := wrapText(clean, maxW, ascii)
			if strings.Contains(strings.ToLower(clean), q) {
				hitOff := 0
				for k, seg := range segs {
					if strings.Contains(strings.ToLower(seg), q) {
						hitOff = k
						break
					}
				}
				m.logMatchIdx = append(m.logMatchIdx, visRow+hitOff)
			}
			visRow += len(segs)
		}
		return
	}
	for i, ln := range lines {
		if strings.Contains(strings.ToLower(ln), q) {
			m.logMatchIdx = append(m.logMatchIdx, i)
		}
	}
}

func (m ReportModel) handleLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	lines := m.currentLogLines()
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	maxW := m.logContentWidth(ShellWidth(m.width))
	totalRows := m.logVisualCount(lines, maxW)
	maxOff := maxInt(0, totalRows-viewH)
	key := msg.String()
	if scrollOffset(&m.logScroll, maxOff, 12, key) {
		return m, nil
	}
	switch key {
	case "[":
		if len(m.logStepList) > 0 {
			if m.logStepIdx > 0 {
				m.logStepIdx--
			} else {
				m.logStepIdx = len(m.logStepList) - 1
			}
			m.logSideScroll = clampScroll(keepCursorVisible(m.logStepIdx, m.logSideScroll, viewH), len(m.logStepList), viewH)
			m.logScroll = 0
			m.recomputeLogMatches()
		}
	case "]":
		if len(m.logStepList) > 0 {
			m.logStepIdx = (m.logStepIdx + 1) % len(m.logStepList)
			m.logSideScroll = clampScroll(keepCursorVisible(m.logStepIdx, m.logSideScroll, viewH), len(m.logStepList), viewH)
			m.logScroll = 0
			m.recomputeLogMatches()
		}
	case "w":
		m.logWrap = !m.logWrap
		m.recomputeLogMatches()
		newTotal := m.logVisualCount(lines, maxW)
		m.logScroll = clampScroll(m.logScroll, newTotal, viewH)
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
	case "y":
		return m, m.copyActiveLogsCmd()
	}
	return m, nil
}

func (m *ReportModel) jumpToFullLogBottom() {
	m.searching = false
	m.searchIn.Blur()
	if m.activeTab != tabLogs && m.query != "" {
		m.query = ""
		m.searchIn.SetValue("")
		m.rebuildChangeRows()
		m.clampAppsCursor()
		m.syncStepScroll(m.filteredSteps())
	}
	m.ensureLogsLoaded()
	m.activeTab = tabLogs
	m.logStepIdx = 0
	m.logSideScroll = 0
	m.recomputeLogMatches()
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	totalRows := m.logVisualCount(m.allLogs, m.logContentWidth(ShellWidth(m.width)))
	m.logScroll = maxInt(0, totalRows-viewH)
}

func (m ReportModel) openExternalPagerCmd() tea.Cmd {
	if m.rec.LogPath == "" {
		return func() tea.Msg { return toastMsg{text: "No saved log file for this run", warn: true} }
	}
	pagerParts := strings.Fields(strings.TrimSpace(os.Getenv("PAGER")))
	if len(pagerParts) == 0 {
		pagerParts = []string{"less"}
	}
	pagerBin := pagerParts[0]
	args := append([]string(nil), pagerParts[1:]...)
	if len(args) == 0 && (pagerBin == "less" || strings.HasSuffix(pagerBin, "/less")) {
		args = []string{"+G"}
	}
	args = append(args, "--", m.rec.LogPath)
	return tea.ExecProcess(exec.Command(pagerBin, args...), func(err error) tea.Msg {
		return pagerDoneMsg{err: err}
	})
}

func (m ReportModel) copyActiveLogsCmd() tea.Cmd {
	lines := m.currentLogLines()
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q != "" {
		var matched []string
		for _, ln := range lines {
			if strings.Contains(strings.ToLower(ln), q) {
				matched = append(matched, ln)
			}
		}
		lines = matched
	}
	if len(lines) == 0 {
		return m.setToast("No log lines to copy", false)
	}
	scope := "all steps"
	if m.logStepIdx > 0 && m.logStepIdx < len(m.logStepList) {
		scope = m.logStepList[m.logStepIdx]
	}
	if q != "" {
		scope += " (filtered)"
	}
	return copyToClipboardCmd(strings.Join(lines, "\n"), fmt.Sprintf("✔ Copied %s (%s)", pluralStr(len(lines), "log line", "log lines"), scope))
}

// retryTargets partitions retryable AttentionItems into primary (fail/net) and all warn+fail step IDs,
// excluding resolved, snoozed, TeamIDMismatch, deferred/Sparkle/macOS/reboot rows, and apps-audit.
func (m ReportModel) retryTargets() (primary, allWarnFail []string, netOnly bool) {
	teamBlocked := teamBlockedSteps(m.digest.AttentionItems)
	seenPri, seenAll, seenNet := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	var netIDs, priIDs []string

	for _, it := range m.digest.AttentionItems {
		if it.Resolved || it.Snoozed || it.TeamIDMismatch ||
			(it.Kind != AttnFail && it.Kind != AttnWarn) ||
			it.StepID == "" || it.StepID == "apps-audit" || teamBlocked[it.StepID] {
			continue
		}
		if !seenAll[it.StepID] {
			seenAll[it.StepID] = true
			allWarnFail = append(allWarnFail, it.StepID)
		}
		if it.ErrorTag == "net" && !seenNet[it.StepID] {
			seenNet[it.StepID] = true
			netIDs = append(netIDs, it.StepID)
		}
		if (it.Kind == AttnFail || it.ErrorTag == "net") && !seenPri[it.StepID] {
			seenPri[it.StepID] = true
			priIDs = append(priIDs, it.StepID)
		}
	}

	if len(priIDs) > 0 {
		return priIDs, allWarnFail, len(netIDs) > 0 && len(netIDs) == len(priIDs)
	}
	return allWarnFail, allWarnFail, false
}

func (m ReportModel) isDryRun() bool {
	return m.checkSession || (m.rec != nil && m.rec.DryRun)
}

func (m ReportModel) retryVerb() string {
	if m.isDryRun() {
		return "re-check"
	}
	return "retry"
}

func (m ReportModel) formatSingleRetryPrompt(stepID string, teamIDMismatch bool) string {
	if teamIDMismatch {
		if m.isDryRun() {
			return fmt.Sprintf("Re-check step '%s' (dry-run; signing identity changed previously)?  [y] run now  [n/Esc] cancel", stepID)
		}
		return "Signing identity changed! Verify vendor transfer before retrying!  [y] trust & retry  [n/Esc] cancel"
	}
	if m.isDryRun() {
		return fmt.Sprintf("Re-check step '%s' (dry-run)?  [y] run now  [n/Esc] cancel", stepID)
	}
	return fmt.Sprintf("Retry step '%s'?  [y] run now  [n/Esc] cancel", stepID)
}

func formatRetryConfirmPrompt(primary, altStepIDs []string, netOnly, dryRun bool, maxW int, ascii bool) string {
	if maxW < 40 {
		maxW = 40
	}
	suffix := "  [y] run now  [n/Esc] cancel"
	shortSuffix := "  [y] run  [n] cancel"
	if len(altStepIDs) > 0 {
		suffix = fmt.Sprintf("  [y] run  [a] all %d warn+fail  [n/Esc] cancel", len(altStepIDs))
		shortSuffix = "  [y] run  [a] all  [n] cancel"
	}

	noun := pluralStr(len(primary), "step", "steps")
	if netOnly {
		noun = pluralStr(len(primary), "net drop", "net drops")
	} else if len(altStepIDs) > 0 {
		noun = pluralStr(len(primary), "failed step", "failed steps")
	}
	lead := "Retry " + noun
	if dryRun {
		lead = "Re-check " + noun
	}

	if lipgloss.Width(lead+"?"+suffix) > maxW {
		suffix = shortSuffix
	}
	if dryRun {
		full := fmt.Sprintf("%s (dry-run: %s)?%s", lead, strings.Join(primary, ", "), suffix)
		if lipgloss.Width(full) <= maxW {
			return full
		}
		avail := maxW - lipgloss.Width(lead) - lipgloss.Width(" (dry-run: )?") - lipgloss.Width(suffix)
		if avail >= 10 {
			packed := oneLineItems(avail, primary, ascii)
			cand := fmt.Sprintf("%s (dry-run: %s)?%s", lead, packed, suffix)
			if lipgloss.Width(cand) <= maxW {
				return cand
			}
		}
		cand := lead + " (dry-run)?" + suffix
		if lipgloss.Width(cand) <= maxW {
			return cand
		}
		return lead + " (dry-run)?" + shortSuffix
	}
	full := fmt.Sprintf("%s (%s)?%s", lead, strings.Join(primary, ", "), suffix)
	if lipgloss.Width(full) <= maxW {
		return full
	}
	avail := maxW - lipgloss.Width(lead) - lipgloss.Width(suffix) - 4
	if avail >= 10 {
		packed := oneLineItems(avail, primary, ascii)
		cand := fmt.Sprintf("%s (%s)?%s", lead, packed, suffix)
		if lipgloss.Width(cand) <= maxW {
			return cand
		}
	}
	return lead + "?" + suffix
}

func (m *ReportModel) triggerRetryAllConfirm(showEmptyToast bool) tea.Cmd {
	primary, allWarnFail, netOnly := m.retryTargets()
	if len(primary) == 0 {
		if showEmptyToast {
			return m.setToast("No failed or retryable steps in this run", false)
		}
		return nil
	}
	if m.actions.StartTask == nil {
		if showEmptyToast {
			return m.setToast("Retry action unavailable in this mode", true)
		}
		return nil
	}
	var altIDs []string
	if len(allWarnFail) > len(primary) {
		altIDs = allWarnFail
	}
	m.confirm = confirmState{
		kind:       confirmRetryAll,
		stepIDs:    primary,
		altStepIDs: altIDs,
		prompt:     formatRetryConfirmPrompt(primary, altIDs, netOnly, m.isDryRun(), ShellWidth(m.width), m.theme.IsASCII()),
	}
	return nil
}

func (m ReportModel) openSoftwareUpdateCmd() tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("/usr/bin/open", "--", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension")
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
		}
		return toastMsg{text: "Opened macOS Software Update"}
	}
}

func isSafeExternalHTTPSURL(raw string) (string, bool) {
	return state.ValidatePublicHTTPSURL(raw)
}

func (m ReportModel) openExternalCmd() tea.Cmd {
	items := m.visibleAttentionItems()
	if m.activeTab == tabAttention && m.attnCursor >= 0 && m.attnCursor < len(items) {
		it := items[m.attnCursor]
		if (it.Kind == AttnDeferred || it.Kind == AttnSecurity || (it.Kind == AttnMacOS && it.AdvisoryOnly)) && it.AdvisoryURL != "" {
			safeURL, ok := isSafeExternalHTTPSURL(it.AdvisoryURL)
			if !ok {
				return func() tea.Msg {
					return toastMsg{text: "Blocked unsafe advisory URL", warn: true}
				}
			}
			lbl := SanitizeText(fallbackStr(it.PackageName, it.Title), true)
			return func() tea.Msg {
				cmd := exec.Command("/usr/bin/open", "--", safeURL)
				if cmd.Start() == nil {
					go func() { _ = cmd.Wait() }()
				}
				return toastMsg{text: "Opened security advisory for " + lbl}
			}
		}
		if it.Kind == AttnSparkle && it.DownloadURL != "" {
			safeURL, ok := isSafeExternalHTTPSURL(it.DownloadURL)
			if !ok {
				return func() tea.Msg {
					return toastMsg{text: "Blocked unsafe download URL for " + SanitizeText(it.AppName, true)}
				}
			}
			appName := SanitizeText(it.AppName, true)
			return func() tea.Msg {
				cmd := exec.Command("/usr/bin/open", "--", safeURL)
				if cmd.Start() == nil {
					go func() { _ = cmd.Wait() }()
				}
				return toastMsg{text: "Opened download link for " + appName}
			}
		}
	}
	if m.activeTab == tabApps {
		apps := m.filteredApps()
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if a.Path != "" {
				p := a.Path
				name := SanitizeText(a.Name, true)
				return func() tea.Msg {
					cmd := exec.Command("/usr/bin/open", "-R", "--", p)
					if cmd.Start() == nil {
						go func() { _ = cmd.Wait() }()
					}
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
