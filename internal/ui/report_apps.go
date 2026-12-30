package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type appsFilterMode int

const (
	appsFilterAll appsFilterMode = iota
	appsFilterOutdated
	appsFilterAdoptable
)

func (f appsFilterMode) label() string {
	switch f {
	case appsFilterOutdated:
		return "outdated"
	case appsFilterAdoptable:
		return "adoptable"
	default:
		return "all"
	}
}

type appsLoadedMsg struct {
	apps    []state.UnmanagedApp
	running map[string]bool
}

func normalizeAppKey(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".app")
}

func (m ReportModel) detectRunningApps() map[string]bool {
	if m.actions.DetectRunningApps != nil {
		return m.actions.DetectRunningApps()
	}
	return nil
}

func (m *ReportModel) ensureAppsLoadedCmd(forceRescan bool) tea.Cmd {
	if m.appsLoading {
		return nil
	}
	if m.appsLoaded && !forceRescan {
		return nil
	}
	if m.actions.ScanApps == nil {
		m.appsLoaded = true
		return nil
	}
	m.appsLoading = true
	scanFn := m.actions.ScanApps
	detectFn := m.actions.DetectRunningApps
	force := forceRescan
	return func() tea.Msg {
		apps := scanFn(force)
		var running map[string]bool
		if detectFn != nil {
			running = detectFn()
		}
		return appsLoadedMsg{apps: apps, running: running}
	}
}

func isAppMDM(a state.UnmanagedApp) bool {
	return a.MDMManaged || strings.EqualFold(strings.TrimSpace(a.UpdateSource), "mdm")
}

func (m ReportModel) isAppOpen(appName string) bool {
	key := normalizeAppKey(appName)
	return key != "" && m.appsRunning[key]
}

func (m ReportModel) isTargetOpen(appName, appPath string) bool {
	if m.isAppOpen(appName) {
		return true
	}
	if appPath != "" {
		base := filepath.Base(strings.TrimRight(appPath, "/"))
		if strings.HasSuffix(strings.ToLower(base), ".app") {
			return m.isAppOpen(base)
		}
	}
	return false
}

func (m *ReportModel) markAppRunning(appName string) {
	key := normalizeAppKey(appName)
	if key == "" {
		return
	}
	if m.appsRunning == nil {
		m.appsRunning = make(map[string]bool)
	}
	m.appsRunning[key] = true
}

func (m ReportModel) isAppAdoptable(a state.UnmanagedApp) bool {
	_, disabled := m.disabledOutcome(a.HomebrewCask)
	return a.HomebrewCask != "" && !isAppMDM(a) && !m.appsAdopted[a.HomebrewCask] && !disabled
}

func (m ReportModel) nonAdoptableToast(a state.UnmanagedApp) (string, bool) {
	if isAppMDM(a) {
		return "Managed by MDM/IT — skipping Homebrew adoption", false
	}
	if a.NeedsAdmin {
		return a.Name + " is owned by root — update it with an administrator account", false
	}
	if out, disabled := m.disabledOutcome(a.HomebrewCask); disabled {
		return fallbackStr(out.Reason, a.Name+" cask is disabled by Homebrew — update in-app"), true
	}
	return "", false
}

func (m *ReportModel) setAppSelected(cask string, sel bool) {
	if cask == "" {
		return
	}
	if sel {
		if m.appsSelected == nil {
			m.appsSelected = make(map[string]bool)
		}
		m.appsSelected[cask] = true
	} else {
		delete(m.appsSelected, cask)
	}
	m.clearNonDisabledOutcome(cask)
}

func (m *ReportModel) clampAppsCursor() {
	n := len(m.filteredApps())
	if n == 0 {
		m.appsCursor = 0
		m.appsScroll = 0
		return
	}
	if m.appsCursor >= n {
		m.appsCursor = n - 1
	}
	if m.appsCursor < 0 {
		m.appsCursor = 0
	}
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	availRows := m.appsTableAvailRows(viewH, n)
	m.appsScroll = clampScroll(keepCursorVisible(m.appsCursor, m.appsScroll, availRows), n, availRows)
}

func (m ReportModel) appsCounts() (unmanaged, adoptable, outdated int) {
	for _, a := range m.appsList {
		if a.HomebrewCask != "" && m.appsAdopted[a.HomebrewCask] {
			continue
		}
		unmanaged++
		if m.isAppAdoptable(a) {
			adoptable++
		}
		if a.Outdated && !isAppMDM(a) {
			outdated++
		}
	}
	return unmanaged, adoptable, outdated
}

func (m ReportModel) appsTableAvailRows(viewH, appCount int) int {
	if appCount > 0 && viewH >= 10 {
		return maxInt(1, viewH-6)
	}
	return maxInt(1, viewH-4)
}

func formatAppSource(a state.UnmanagedApp) string {
	if isAppMDM(a) {
		return "mdm"
	}
	src := strings.ToLower(strings.TrimSpace(a.UpdateSource))
	switch src {
	case "brew-catalog":
		return "catalog"
	case "", "none", "untracked":
		return "untracked"
	default:
		return src
	}
}

func (m ReportModel) filteredApps() []state.UnmanagedApp {
	q := strings.ToLower(strings.TrimSpace(m.query))
	var out []state.UnmanagedApp
	for _, a := range m.appsList {
		adopted := m.appsAdopted[a.HomebrewCask] && a.HomebrewCask != ""
		switch m.appsFilter {
		case appsFilterOutdated:
			if !a.Outdated || adopted || isAppMDM(a) {
				continue
			}
		case appsFilterAdoptable:
			if !m.isAppAdoptable(a) {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.HomebrewCask+" "+formatAppSource(a)), q) {
			continue
		}
		out = append(out, a)
	}
	return out
}

func (m ReportModel) selectedAppTargets() []AdoptTarget {
	var out []AdoptTarget
	for _, a := range m.appsList {
		if m.isAppAdoptable(a) && m.appsSelected[a.HomebrewCask] {
			out = append(out, AdoptTarget{
				AppName:  a.Name,
				Cask:     a.HomebrewCask,
				Path:     a.Path,
				Outdated: a.Outdated || m.appsOutcomes[a.HomebrewCask].Status == AdoptStatusSkippedOpen,
			})
		}
	}
	return out
}

type appsToolbar struct {
	line        string
	filterStart int
	filterEnd   int
	ctaStart    int
	ctaEnd      int
}

func (m ReportModel) appsToolbarLayout(w int) appsToolbar {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	origin := 1 + CardPadX(w, m.theme)
	_, adoptableN, outdatedN := m.appsCounts()
	selN := len(m.selectedAppTargets())

	filterLabel := m.theme.CyanBold.Render(m.appsFilter.label())
	if m.theme.Mode == ModeColor {
		filterLabel = m.theme.RenderPill(m.appsFilter.label(), m.theme.PillTag)
	}
	filterLead := fmt.Sprintf("%s %s", m.theme.Dim.Render(IconPrefix(ic.Filter, "Filter:")), filterLabel)
	filterTxt := fmt.Sprintf("%s  %s",
		filterLead,
		m.theme.Dim.Render(SanitizeText(fmt.Sprintf("%d outdated · %d adoptable", outdatedN, adoptableN), ascii)))
	if m.query != "" && !m.searching {
		filterTxt += "  " + m.theme.Yellow.Render(SanitizeText(fmt.Sprintf("%s %q", ic.Search, m.query), ascii))
	}

	cta := ""
	hasCTAPill := false
	if selN > 0 {
		hasCTAPill = true
		if iw >= 76 {
			cta = m.theme.RenderPill(fmt.Sprintf("Enter/a  Approve & Update (%d)", selN), m.theme.PillOK)
		} else {
			cta = m.theme.RenderPill(fmt.Sprintf("Approve (%d)", selN), m.theme.PillOK)
		}
	}

	tb := appsToolbar{
		filterStart: origin,
		ctaStart:    -1,
		ctaEnd:      -1,
	}
	filterW := lipgloss.Width(filterLead)
	if cta != "" {
		ctaW := lipgloss.Width(cta)
		maxLeft := iw - ctaW - 2
		if maxLeft <= 0 {
			tb.line = TruncateStyled(cta, iw, ascii)
			tb.filterEnd = origin
			if hasCTAPill {
				tb.ctaStart = origin
				tb.ctaEnd = origin + minInt(ctaW, iw)
			}
			return tb
		}
		if lipgloss.Width(filterTxt) > maxLeft {
			filterTxt = TruncateStyled(filterTxt, maxLeft, ascii)
		}
		leftW := lipgloss.Width(filterTxt)
		if filterW > leftW {
			filterW = leftW
		}
		tb.line = FitLineLeftRight(filterTxt, cta, iw)
		gap := iw - leftW - ctaW
		if gap < 1 {
			gap = 1
		}
		if hasCTAPill {
			tb.ctaStart = origin + leftW + gap
			tb.ctaEnd = tb.ctaStart + ctaW
		}
	} else {
		filterTxt = TruncateStyled(filterTxt, iw, ascii)
		leftW := lipgloss.Width(filterTxt)
		if filterW > leftW {
			filterW = leftW
		}
		tb.line = filterTxt
	}
	tb.filterEnd = origin + filterW
	return tb
}

func (m ReportModel) handleAppsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	apps := m.filteredApps()
	key := msg.String()
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	availRows := m.appsTableAvailRows(viewH, len(apps))
	if moveCursor(&m.appsCursor, len(apps), key) {
		m.appsScroll = keepCursorVisible(m.appsCursor, m.appsScroll, availRows)
		return m, nil
	}
	switch key {
	case "f", "F":
		m.appsFilter = (m.appsFilter + 1) % 3
		m.appsCursor = 0
		m.appsScroll = 0
	case "R":
		return m, m.ensureAppsLoadedCmd(true)
	case "enter":
		// When >=1 apps are checked, Enter immediately opens Approve & Update (intuitive!);
		// when 0 are checked, Enter toggles the current row.
		if len(m.selectedAppTargets()) > 0 {
			return m.buildAppsApproveConfirm(apps)
		}
		fallthrough
	case " ":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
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
	case "A":
		allSel := true
		hasAny := false
		for _, a := range apps {
			if m.isAppAdoptable(a) {
				hasAny = true
				if !m.appsSelected[a.HomebrewCask] {
					allSel = false
				}
			}
		}
		if hasAny {
			for _, a := range apps {
				if m.isAppAdoptable(a) {
					m.setAppSelected(a.HomebrewCask, !allSel)
				}
			}
		}
	case "a":
		return m.buildAppsApproveConfirm(apps)
	case "t":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if isAppMDM(a) {
				return m, m.setToast("Managed by MDM/IT — policy disabled", false)
			}
			kind, name := "app", a.Name
			if a.HomebrewCask != "" {
				kind, name = "cask", a.HomebrewCask
			}
			return m, m.openPolicyChooser(kind, name, a.Name)
		}
	case "z":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			kind, name := "app", a.Name
			if a.HomebrewCask != "" {
				kind, name = "cask", a.HomebrewCask
			}
			return m, m.startSnoozeAction(kind, name, a.Latest, a.Name)
		}
	case "p":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if isAppMDM(a) {
				return m, m.setToast("Managed by MDM/IT — already excluded from upgrades", false)
			}
			return m, m.startUnifiedPinPrompt("app", "Apps", a.Name)
		}
	case "n":
		if cmd := m.openSelectedReleaseNotes(); cmd != nil {
			return m, cmd
		}
	case "y":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if m.isAppAdoptable(a) {
				cmd := "macup adopt --force " + a.HomebrewCask
				return m, copyToClipboardCmd(cmd, "✔ Copied: "+cmd)
			}
		}
	}
	return m, nil
}

func (m ReportModel) renderAppsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))

	if m.appsLoading {
		lines := []string{
			"",
			"  " + m.theme.Cyan.Render("Scanning /Applications, Caskroom, and Sparkle feeds…"),
		}
		return padToHeight(RenderTitledCard(IconPrefix(ic.TabApps, "Apps Audit & Homebrew Adoption"), "scanning", lines, w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme), bodyH)
	}

	apps := m.filteredApps()
	if m.appsCursor >= len(apps) && len(apps) > 0 {
		m.appsCursor = len(apps) - 1
	}

	unmanagedN, adoptableN, _ := m.appsCounts()
	tb := m.appsToolbarLayout(w)
	lines := []string{tb.line, ""}

	// Responsive 5 / 4 / 3 columns: Standard (>=94) 5-col, Narrow (80-93) 4-col, Compact (<80) 3-col!
	showVer := w >= BPStandard
	showSrc := w >= BPNarrow
	boxColW := lipgloss.Width(ic.Checked)
	if boxColW < 1 {
		boxColW = 1
	}
	prefixW := 2 + boxColW + 2 // focusBar/spaces + box + 2 spaces

	var nameW, verW, srcW, spW, caskW int
	switch {
	case showVer && showSrc:
		availCols := iw - prefixW - 8 // 4 double-space gaps
		nameW = maxInt(16, availCols*31/100)
		verW = maxInt(8, availCols*12/100)
		srcW = maxInt(9, availCols*13/100)
		spW = maxInt(12, availCols*19/100)
		caskW = maxInt(10, availCols-nameW-verW-srcW-spW)
	case showSrc:
		availCols := iw - prefixW - 6 // 3 double-space gaps
		nameW = maxInt(15, availCols*36/100)
		srcW = maxInt(9, availCols*15/100)
		spW = maxInt(11, availCols*22/100)
		caskW = maxInt(10, availCols-nameW-srcW-spW)
	default:
		availCols := iw - prefixW - 4 // 2 double-space gaps
		nameW = maxInt(14, availCols*44/100)
		spW = maxInt(10, availCols*24/100)
		caskW = maxInt(10, availCols-nameW-spW)
	}
	hdrParts := []string{PadRightRunes("APPLICATION", nameW, ascii)}
	if showVer && showSrc {
		hdrParts = append(hdrParts, PadRightRunes("INSTALLED", verW, ascii))
	}
	if showSrc {
		hdrParts = append(hdrParts, PadRightRunes("SOURCE", srcW, ascii))
	}
	hdrParts = append(hdrParts, PadRightRunes("UPDATE", spW, ascii), PadRightRunes("HOMEBREW CASK", caskW, ascii))
	lines = append(lines, m.theme.Subtle.Render(strings.Repeat(" ", prefixW)+strings.Join(hdrParts, "  ")))
	lines = append(lines, RenderHairline(m.theme, iw))

	var rowLines []string
	for i, a := range apps {
		sel := i == m.appsCursor
		mdm := isAppMDM(a)
		adopted := a.HomebrewCask != "" && m.appsAdopted[a.HomebrewCask]
		var out AdoptOutcome
		if a.HomebrewCask != "" {
			out = m.appsOutcomes[a.HomebrewCask]
		}
		checked := m.isAppAdoptable(a) && m.appsSelected[a.HomebrewCask]

		// Distinct iconography: Adopted (green OK), MDM (lock), Disabled (red Blocked), Unmatched (dot),
		// Selected+Open (yellow Checked), Selected (cyan Checked), Open (yellow Warn), Failed (red Fail), Adoptable (Unchecked).
		var box string
		switch {
		case adopted:
			box = m.theme.GreenBold.Render(PadRightRunes(ic.StatusOK, boxColW, ascii))
		case mdm:
			box = m.theme.Subtle.Render(PadRightRunes(firstIcon(ic.Lock, ic.StatusPending), boxColW, ascii))
		case out.Status == AdoptStatusDisabled:
			box = m.theme.Red.Render(PadRightRunes(firstIcon(ic.Blocked, ic.StatusFail), boxColW, ascii))
		case a.HomebrewCask == "":
			box = m.theme.Subtle.Render(PadRightRunes(ic.StatusPending, boxColW, ascii))
		case checked && out.Status == AdoptStatusSkippedOpen:
			box = m.theme.YellowB.Render(PadRightRunes(ic.Checked, boxColW, ascii))
		case checked:
			box = m.theme.CyanBold.Render(PadRightRunes(ic.Checked, boxColW, ascii))
		case out.Status == AdoptStatusSkippedOpen:
			box = m.theme.YellowB.Render(PadRightRunes(ic.StatusWarn, boxColW, ascii))
		case out.Status == AdoptStatusFailed:
			box = m.theme.RedBold.Render(PadRightRunes(ic.StatusFail, boxColW, ascii))
		default:
			box = m.theme.Subtle.Render(PadRightRunes(ic.Unchecked, boxColW, ascii))
		}

		nmSty := m.theme.Bold
		if adopted || mdm || out.Status == AdoptStatusDisabled {
			nmSty = m.theme.Dim
		}
		isOpen := m.isTargetOpen(a.Name, a.Path) && !adopted
		// Strict max 1 inline tag inside APPLICATION: mdm (only when SOURCE col hidden) > rosetta > open.
		inlineLbl := ""
		inlineSty := m.theme.PillTag
		switch {
		case mdm && !showSrc:
			inlineLbl = "mdm"
		case a.NeedsAdmin:
			inlineLbl = "needs admin"
		case a.RosettaOnly && !adopted:
			inlineLbl = "rosetta"
			inlineSty = m.theme.PillSoftWarn
		case isOpen:
			inlineLbl = "open"
		}
		var nameCell string
		if inlineLbl != "" && m.theme.Mode == ModeColor {
			tag := m.theme.RenderPill(inlineLbl, inlineSty)
			tagW := lipgloss.Width(tag)
			if nameW >= tagW+10 {
				maxNm := maxInt(6, nameW-tagW-2)
				nameCell = PadRightStyled(nmSty.Render(ClipRunes(SanitizeText(a.Name, ascii), maxNm, ascii))+"  "+tag, nameW)
			}
		}
		if nameCell == "" {
			nameDisp := a.Name
			if inlineLbl != "" {
				nameDisp += " (" + inlineLbl + ")"
			}
			nameCell = nmSty.Render(PadRightRunes(SanitizeText(nameDisp, ascii), nameW, ascii))
		}

		srcRaw := formatAppSource(a)
		var srcCell string
		if showSrc {
			srcSty := m.theme.Subtle
			switch srcRaw {
			case "sparkle", "electron", "catalog":
				srcSty = m.theme.Dim
			}
			srcCell = srcSty.Render(PadRightRunes(SanitizeText(srcRaw, ascii), srcW, ascii))
		}

		spRaw := "manual"
		spSty := m.theme.Subtle
		switch {
		case adopted:
			spRaw = IconPrefix(ic.StatusOK, "auto-updates")
			spSty = m.theme.Green
		case mdm:
			spRaw = "managed"
			spSty = m.theme.Dim
		case out.Status == AdoptStatusDisabled:
			spRaw = IconPrefix(firstIcon(ic.Blocked, ic.StatusFail), "disabled")
			spSty = m.theme.Red
		case out.Status == AdoptStatusSkippedOpen:
			spRaw = IconPrefix(ic.StatusWarn, "open")
			spSty = m.theme.YellowB
		case out.Status == AdoptStatusFailed:
			spRaw = IconPrefix(ic.StatusFail, "failed")
			spSty = m.theme.RedBold
		case a.Outdated && a.Latest != "":
			spRaw = IconPrefix(ic.Arrow, a.Latest)
			if a.RosettaOnly && a.ARM64CaskAvailable && spW >= lipgloss.Width(spRaw)+6 {
				spRaw += " arm64"
			}
			spSty = m.theme.YellowB
		case a.RosettaOnly && a.ARM64CaskAvailable:
			spRaw = IconPrefix(ic.Arrow, "arm64")
			spSty = m.theme.CyanBold
		case a.Latest != "":
			spRaw = "latest"
			spSty = m.theme.Green
		case a.HasSparkle:
			spRaw = "no feed"
		default:
			if !showSrc && srcRaw != "untracked" {
				spRaw = srcRaw
			}
		}
		spCell := spSty.Render(PadRightRunes(SanitizeText(spRaw, ascii), spW, ascii))

		caskRaw := "—"
		caskSty := m.theme.Subtle
		if a.HomebrewCask != "" {
			caskRaw = a.HomebrewCask
			switch {
			case out.Status == AdoptStatusDisabled:
				caskSty = m.theme.Dim
			case !mdm:
				caskSty = m.theme.Cyan
			}
		}
		caskCell := caskSty.Render(PadRightRunes(SanitizeText(caskRaw, ascii), caskW, ascii))

		cols := []string{box, nameCell}
		if showVer && showSrc {
			cols = append(cols, m.theme.Dim.Render(PadRightRunes(SanitizeText(a.Version, ascii), verW, ascii)))
		}
		if showSrc {
			cols = append(cols, srcCell)
		}
		cols = append(cols, spCell, caskCell)
		core := strings.Join(cols, "  ")
		if sel {
			rowLines = append(rowLines, m.theme.RenderHighlightRow(iw, true, core))
		} else {
			rowLines = append(rowLines, "  "+core)
		}
	}
	if len(rowLines) == 0 {
		msg := "  All /Applications apps are managed by Homebrew or App Store."
		if !m.appsScanned && len(m.appsList) == 0 {
			msg = "  Not scanned in this view. Run: macup audit"
		}
		if len(m.appsList) > 0 {
			if m.query != "" {
				msg = fmt.Sprintf("  No apps match %q under filter '%s'. Press Esc to clear or f to switch.", m.query, m.appsFilter.label())
			} else {
				msg = fmt.Sprintf("  No apps match filter '%s'. Press f to cycle filters.", m.appsFilter.label())
			}
		}
		rowLines = append(rowLines, m.theme.Dim.Render(msg))
	}

	availRows := m.appsTableAvailRows(viewH, len(apps))
	scroll := keepCursorVisible(m.appsCursor, m.appsScroll, availRows)
	lines = append(lines, slicePlain(rowLines, scroll, availRows)...)

	// 1-line bottom Selected App Inspector strip (path + Rosetta ARM64 / MDM context).
	if len(apps) > 0 && viewH >= 10 && m.appsCursor >= 0 && m.appsCursor < len(apps) {
		cur := apps[m.appsCursor]
		lines = append(lines, RenderHairline(m.theme, iw))
		pathTxt := state.ShortPath(cur.Path)
		if pathTxt == "" {
			pathTxt = cur.Name
		}
		finderCue := ""
		if cur.Path != "" {
			if ascii {
				finderCue = " · [o] -> Finder"
			} else {
				finderCue = " · [o] ↗ Finder"
			}
		}
		if m.canOpenReleaseNotes() {
			finderCue += " · [n] notes"
		}
		var curOut AdoptOutcome
		if cur.HomebrewCask != "" {
			curOut = m.appsOutcomes[cur.HomebrewCask]
		}
		maxNoteW := maxInt(18, iw-20)
		var note string
		switch {
		case curOut.Status == AdoptStatusSkippedOpen:
			raw := "Skipped (open) — [a] quit, update & reopen"
			if curOut.ManualClose {
				raw = fallbackStr(strings.TrimSpace(curOut.Reason), "Skipped (open) — close app manually and retry")
			} else if iw < 78 {
				raw = "Skipped (open) — [a] quit+update"
			}
			note = m.theme.Yellow.Render(ClipRunes(SanitizeText(raw, ascii), maxNoteW, ascii))
		case curOut.Status == AdoptStatusDisabled:
			raw := fallbackStr(curOut.Reason, "Cask disabled by Homebrew — update in-app")
			note = m.theme.Red.Render(ClipRunes(SanitizeText(raw, ascii), maxNoteW, ascii))
		case curOut.Status == AdoptStatusFailed:
			raw := "Failed: " + fallbackStr(curOut.Reason, "adopt failed")
			note = m.theme.Red.Render(ClipRunes(SanitizeText(raw, ascii), maxNoteW, ascii))
		case isAppMDM(cur):
			note = m.theme.Subtle.Render(ClipRunes("Managed by MDM/IT (read-only)", maxNoteW, ascii))
		case cur.RosettaOnly && cur.ARM64CaskAvailable && cur.HomebrewCask != "":
			raw := "ARM64 native cask — [a] adopt"
			if iw < 64 {
				raw = "ARM64 cask: [a] adopt"
			}
			note = m.theme.Cyan.Render(ClipRunes(SanitizeText(raw, ascii), maxNoteW, ascii))
		case cur.RosettaOnly:
			note = m.theme.Yellow.Render(ClipRunes("Intel x86_64 binary (Rosetta 2)", maxNoteW, ascii))
		case cur.HomebrewCask != "":
			safeCue := SanitizeText(finderCue, ascii)
			caskMax := maxInt(8, maxNoteW-lipgloss.Width("cask: ")-lipgloss.Width(safeCue))
			caskTxt := ClipRunes(SanitizeText(cur.HomebrewCask, ascii), caskMax, ascii)
			note = m.theme.Dim.Render(ClipRunes("cask: "+caskTxt+safeCue, maxNoteW, ascii))
		default:
			safeCue := SanitizeText(finderCue, ascii)
			srcMax := maxInt(8, maxNoteW-lipgloss.Width("source: ")-lipgloss.Width(safeCue))
			srcTxt := ClipRunes(SanitizeText(formatAppSource(cur), ascii), srcMax, ascii)
			note = m.theme.Dim.Render(ClipRunes("source: "+srcTxt+safeCue, maxNoteW, ascii))
		}
		leftW := maxInt(14, iw-lipgloss.Width(note)-3)
		left := m.theme.Subtle.Render("Path: ") + m.theme.Dim.Render(ClipRunes(SanitizeText(pathTxt, ascii), maxInt(8, leftW-6), ascii))
		lines = append(lines, FitLineLeftRight(left, note, iw))
	}

	meta := fmt.Sprintf("%d unmanaged · %d adoptable", unmanagedN, adoptableN)
	if m.searching {
		meta = m.renderInHeaderSearch(len(apps), "app", "apps")
	} else {
		meta = prependScrollRange(meta, scroll, availRows, len(rowLines), m.theme)
	}
	card := RenderTitledCard(IconPrefix(ic.TabApps, "Apps Audit & Homebrew Adoption"), meta, lines, w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}
