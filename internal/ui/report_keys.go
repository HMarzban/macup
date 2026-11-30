package ui

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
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

func (m ReportModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "esc":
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
	case "P":
		m.openAutopilot()
		return m, nil
	case "D":
		return m, m.openDoctor()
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
			return m, tea.ExecProcess(exec.Command(pagerBin, args...), func(err error) tea.Msg {
				return pagerDoneMsg{err: err}
			})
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
	var prompt string
	if kind == "formula" {
		prompt = fmt.Sprintf("Upgrade formula '%s' now?  [y] upgrade now  [n/Esc] cancel", pkg)
	} else if it.AppName != "" {
		prompt = fmt.Sprintf("Quit %s, upgrade cached cask '%s' & reopen?  [y] run now  [n/Esc] cancel", it.AppName, pkg)
	} else {
		prompt = fmt.Sprintf("Upgrade cached cask '%s' now?  [y] upgrade now  [n/Esc] cancel", pkg)
	}
	return confirmState{
		kind:    confirmDeferredUpgrade,
		appName: it.AppName,
		cask:    pkg,
		pkgKind: kind,
		prompt:  prompt,
	}, true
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
		for i, it := range m.visibleAttentionItems() {
			if it.canDirectUpgrade() && !it.Snoozed {
				m.attnCursor = i
				if m.actions.BuildDeferredItemUpgradeExec == nil && m.actions.BuildDeferredUpgradeExec == nil {
					return m, m.switchTab(tabAttention)
				}
				if cs, ok := m.buildDeferredConfirm(it); ok {
					m.confirm = cs
				}
				return m, nil
			}
		}
	case "U":
		return m, m.triggerBatchCachedConfirm()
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

func changeKindForGroup(group string) string {
	switch group {
	case "Formulae":
		return "formula"
	case "Casks", "Greedy casks":
		return "cask"
	default:
		return ""
	}
}

func (m ReportModel) handleChangesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	viewH := maxInt(1, m.bodyHeight()-3)
	if m.digest.TotalChanges == 0 {
		maxOff := maxInt(0, len(m.digest.AllCurrent)+4-viewH)
		switch key {
		case "up", "k":
			m.chgScroll = maxInt(0, m.chgScroll-1)
		case "down", "j":
			m.chgScroll = minInt(maxOff, m.chgScroll+1)
		case "pgup", "ctrl+u":
			m.chgScroll = maxInt(0, m.chgScroll-8)
		case "pgdown", "ctrl+d":
			m.chgScroll = minInt(maxOff, m.chgScroll+8)
		case "g", "home":
			m.chgScroll = 0
		case "G", "end":
			m.chgScroll = maxOff
		case "b":
			m.openRollbackInspector("")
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
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			filterPkg = m.chgRows[m.chgCursor].change.Name
		}
		m.openRollbackInspector(filterPkg)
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
	viewH := maxInt(1, m.bodyHeight()-3)
	if moveCursor(&m.attnCursor, len(items), key) {
		m.attnScroll = keepCursorVisible(m.attnCursor, m.attnScroll, viewH)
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

	if (key == "enter" || key == " ") && m.attnCursor >= 0 && m.attnCursor < len(items) {
		it := items[m.attnCursor]
		if !it.Resolved {
			switch {
			case it.TeamIDMismatch && it.AutoRolledBack && m.actions.LoadRollbacks != nil:
				key = "b"
			case it.Kind == AttnDeferred && it.Replacement != "" && !it.MDMManaged:
				key = "m"
			case it.canDirectUpgrade():
				key = "u"
			case it.Kind == AttnSparkle && it.HomebrewCask != "":
				key = "a"
			case it.Kind == AttnMacOS || (it.Kind == AttnSparkle && it.DownloadURL != ""):
				return m, m.openExternalCmd()
			case it.AutoRolledBack && m.actions.LoadRollbacks != nil:
				key = "b"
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
	case "b":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.AutoRolledBack && m.actions.LoadRollbacks != nil {
				m.openRollbackInspector(fallbackStr(it.PackageName, it.HomebrewCask))
			}
		}
	case "a":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved {
				m.confirm = confirmState{
					kind:     confirmAdopt,
					appName:  it.AppName,
					cask:     it.HomebrewCask,
					outdated: true,
					prompt:   fmt.Sprintf("Adopt %s (%s)?  [y] --adopt  [f] --force (upgrade)  [n/Esc] cancel", it.AppName, it.HomebrewCask),
				}
			}
		}
	case "u":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			pkg := fallbackStr(it.PackageName, it.HomebrewCask)
			if it.canDirectUpgrade() {
				if m.actions.BuildDeferredItemUpgradeExec == nil && m.actions.BuildDeferredUpgradeExec == nil {
					if it.PackageKind == "formula" {
						return m, m.setToast("Run: brew upgrade "+pkg, false)
					}
					return m, m.setToast("Run: brew upgrade --cask "+pkg, false)
				}
				if cs, ok := m.buildDeferredConfirm(it); ok {
					m.confirm = cs
				}
			}
		}
	case "m":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.MDMManaged {
				return m, m.setToast("Managed by MDM/IT — migration disabled", false)
			}
			if it.Resolved {
				return m, nil
			}
			return m, m.triggerMigrateConfirm(it)
		}
	case "z":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.RuleKey == "" {
				return m, m.setToast("This item cannot be snoozed", true)
			}
			pkg := fallbackStr(it.PackageName, fallbackStr(it.HomebrewCask, it.AppName))
			kind := fallbackStr(it.PackageKind, "pkg")
			return m, m.startSnoozeAction(kind, pkg, it.NewVer, fallbackStr(it.AppName, pkg))
		}
	case "t":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.MDMManaged {
				return m, m.setToast("Managed by MDM/IT — auto-policy disabled", false)
			}
			if it.RuleKey == "" {
				return m, m.setToast("Auto-policy is available on packages and apps", true)
			}
			pkg := fallbackStr(it.PackageName, fallbackStr(it.HomebrewCask, it.AppName))
			kind := fallbackStr(it.PackageKind, "pkg")
			return m, m.cyclePolicyAction(kind, pkg, fallbackStr(it.AppName, pkg))
		}
	case "p":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.MDMManaged {
				return m, m.setToast("Managed by MDM/IT — already excluded from upgrades", false)
			}
			if it.RuleKey == "" {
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
		}
	case "r":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.StepID != "" && m.actions.BuildRetryExec != nil {
				prompt := fmt.Sprintf("Retry step '%s'?  [y] run now  [n/Esc] cancel", it.StepID)
				if it.TeamIDMismatch {
					prompt = "Signing identity changed! Verify vendor transfer before retrying!  [y] trust & retry  [n/Esc] cancel"
				}
				m.confirm = confirmState{
					kind:    confirmRetry,
					stepIDs: []string{it.StepID},
					prompt:  prompt,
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
	sideRows := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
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
		if len(m.logStepList) > 0 {
			if m.logStepIdx > 0 {
				m.logStepIdx--
			} else {
				m.logStepIdx = len(m.logStepList) - 1
			}
			m.logSideScroll = keepCursorVisible(m.logStepIdx, m.logSideScroll, maxInt(1, sideRows-1))
			m.logScroll = 0
			m.recomputeLogMatches()
		}
	case "]":
		if len(m.logStepList) > 0 {
			m.logStepIdx = (m.logStepIdx + 1) % len(m.logStepList)
			m.logSideScroll = keepCursorVisible(m.logStepIdx, m.logSideScroll, maxInt(1, sideRows-1))
			m.logScroll = 0
			m.recomputeLogMatches()
		}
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
		if it.Resolved || it.Snoozed || it.StepID == "" || it.StepID == "macos-updates" || it.StepID == "apps-audit" {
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
		cmd := exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension")
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
		}
		return toastMsg{text: "Opened macOS Software Update"}
	}
}

func isSafeExternalHTTPSURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return "", false
	}
	return u.String(), true
}

func (m ReportModel) openExternalCmd() tea.Cmd {
	items := m.visibleAttentionItems()
	if m.activeTab == tabAttention && m.attnCursor >= 0 && m.attnCursor < len(items) {
		it := items[m.attnCursor]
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
