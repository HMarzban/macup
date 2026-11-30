package ui

import (
	"fmt"
	"os/exec"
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

type historyLoadedMsg struct {
	runs []*state.RunRecord
}

type doctorLoadedMsg struct {
	report DoctorReport
}

type batchAdoptDoneMsg struct {
	adopted []string
	failed  []string
	err     error
}

// AdoptTarget describes one selected unmanaged app queued for Homebrew Cask approval.
type AdoptTarget struct {
	AppName  string
	Cask     string
	Outdated bool
}

// BatchAdoptExecResult holds the outcome of adopting multiple selected apps from Tab 6.
type BatchAdoptExecResult struct {
	Adopted []string
	Failed  []string
	Err     error
}

func detectRunningAppNames() map[string]bool {
	out, err := exec.Command("/bin/ps", "-axo", "comm=").Output()
	if err != nil {
		return nil
	}
	res := make(map[string]bool)
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, ".app/")
		if idx < 0 {
			continue
		}
		prefix := line[:idx]
		if slash := strings.LastIndex(prefix, "/"); slash >= 0 {
			name := strings.ToLower(prefix[slash+1:])
			if name != "" {
				res[name] = true
			}
		}
	}
	return res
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
	force := forceRescan
	return func() tea.Msg {
		apps := scanFn(force)
		running := detectRunningAppNames()
		return appsLoadedMsg{apps: apps, running: running}
	}
}

func (m *ReportModel) ensureHistoryLoadedCmd() tea.Cmd {
	if m.histLoaded || m.actions.LoadHistory == nil {
		return nil
	}
	loadFn := m.actions.LoadHistory
	return func() tea.Msg {
		return historyLoadedMsg{runs: loadFn()}
	}
}

func isAppMDM(a state.UnmanagedApp) bool {
	return a.MDMManaged || strings.EqualFold(strings.TrimSpace(a.UpdateSource), "mdm")
}

func (m ReportModel) isAppAdoptable(a state.UnmanagedApp) bool {
	return a.HomebrewCask != "" && !isAppMDM(a) && !m.appsAdopted[a.HomebrewCask]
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
	switch strings.ToLower(strings.TrimSpace(a.UpdateSource)) {
	case "sparkle":
		return "sparkle"
	case "electron":
		return "electron"
	case "brew-catalog":
		return "brew-cat"
	case "setapp":
		return "setapp"
	case "jetbrains":
		return "jetbrains"
	case "squirrel":
		return "squirrel"
	case "", "none", "untracked":
		return "untracked"
	default:
		return strings.ToLower(strings.TrimSpace(a.UpdateSource))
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
				Outdated: a.Outdated,
			})
		}
	}
	return out
}

func (m ReportModel) buildAppsApproveConfirm(apps []state.UnmanagedApp) (ReportModel, tea.Cmd) {
	targets := m.selectedAppTargets()
	if len(targets) == 0 && m.appsCursor >= 0 && m.appsCursor < len(apps) {
		a := apps[m.appsCursor]
		if isAppMDM(a) {
			return m, m.setToast("Managed by MDM/IT — skipping Homebrew adoption", false)
		}
		if m.isAppAdoptable(a) {
			targets = []AdoptTarget{{AppName: a.Name, Cask: a.HomebrewCask, Outdated: a.Outdated}}
		}
	}
	if len(targets) == 0 {
		return m, m.setToast("Select at least one adoptable app with Space first", true)
	}
	if len(targets) == 1 {
		t := targets[0]
		prompt := fmt.Sprintf("Approve %s (%s) into Homebrew?  [y] adopt & auto-manage  [f] force update  [n/Esc]", t.AppName, t.Cask)
		if t.Outdated {
			prompt = fmt.Sprintf("Approve & update %s (%s) via Homebrew?  [y] update & auto-manage  [a] link only  [n/Esc]", t.AppName, t.Cask)
		}
		m.confirm = confirmState{
			kind:     confirmAdopt,
			appName:  t.AppName,
			cask:     t.Cask,
			outdated: t.Outdated,
			prompt:   prompt,
		}
		return m, nil
	}
	outdatedN := 0
	for _, t := range targets {
		if t.Outdated {
			outdatedN++
		}
	}
	detail := ""
	if outdatedN > 0 {
		detail = fmt.Sprintf(" (%d outdated)", outdatedN)
	}
	m.confirm = confirmState{
		kind:    confirmBatchAdopt,
		targets: targets,
		appName: fmt.Sprintf("%d apps", len(targets)),
		prompt:  fmt.Sprintf("Approve %d apps into Homebrew%s?  [y] smart update+adopt  [f] force update all  [n/Esc]", len(targets), detail),
	}
	return m, nil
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
	case "f":
		m.appsFilter = (m.appsFilter + 1) % 3
		m.appsCursor = 0
		m.appsScroll = 0
	case "R":
		return m, m.ensureAppsLoadedCmd(true)
	case " ":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if isAppMDM(a) {
				return m, m.setToast("Managed by MDM/IT — skipping Homebrew adoption", false)
			}
			if m.isAppAdoptable(a) {
				m.appsSelected[a.HomebrewCask] = !m.appsSelected[a.HomebrewCask]
			}
		}
	case "enter":
		// When >=1 apps are checked, Enter immediately opens Approve & Update (intuitive!);
		// when 0 are checked, Enter toggles the current row.
		if len(m.selectedAppTargets()) > 0 {
			return m.buildAppsApproveConfirm(apps)
		}
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if isAppMDM(a) {
				return m, m.setToast("Managed by MDM/IT — skipping Homebrew adoption", false)
			}
			if m.isAppAdoptable(a) {
				m.appsSelected[a.HomebrewCask] = !m.appsSelected[a.HomebrewCask]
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
					m.appsSelected[a.HomebrewCask] = !allSel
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
			return m, m.cyclePolicyAction(kind, name, a.Name)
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
	case "y":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if !isAppMDM(a) && a.HomebrewCask != "" {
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

	unmanagedN, adoptableN, outdatedN := 0, 0, 0
	for _, a := range m.appsList {
		if a.HomebrewCask != "" && m.appsAdopted[a.HomebrewCask] {
			continue
		}
		unmanagedN++
		if m.isAppAdoptable(a) {
			adoptableN++
		}
		if a.Outdated && !isAppMDM(a) {
			outdatedN++
		}
	}
	selTargets := m.selectedAppTargets()

	var lines []string
	filterLabel := m.theme.CyanBold.Render(m.appsFilter.label())
	if m.theme.Mode == ModeColor {
		filterLabel = m.theme.RenderPill(m.appsFilter.label(), m.theme.PillTag)
	}
	filterTxt := fmt.Sprintf("%s %s  %s",
		m.theme.Dim.Render(IconPrefix(ic.Filter, "Filter:")), filterLabel,
		m.theme.Dim.Render(SanitizeText(fmt.Sprintf("%d outdated · %d adoptable", outdatedN, adoptableN), ascii)))
	if m.query != "" && !m.searching {
		filterTxt += "  " + m.theme.Yellow.Render(fmt.Sprintf("%s %q", ic.Search, m.query))
	}
	cta := ""
	if len(selTargets) > 0 {
		if iw >= 76 {
			cta = m.theme.RenderPill(fmt.Sprintf("Enter/a  Approve & Update (%d)", len(selTargets)), m.theme.PillOK)
		} else {
			cta = m.theme.RenderPill(fmt.Sprintf("Approve (%d)", len(selTargets)), m.theme.PillOK)
		}
	} else if adoptableN > 0 && iw >= 78 {
		cta = m.theme.Dim.Render("Space select · a approve & update")
	}
	if cta != "" {
		lines = append(lines, FitLineLeftRight(filterTxt, cta, iw))
	} else {
		lines = append(lines, TruncateStyled(filterTxt, iw, ascii))
	}
	lines = append(lines, "")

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
		hdr := strings.Repeat(" ", prefixW) +
			PadRightRunes("APPLICATION", nameW, ascii) + "  " +
			PadRightRunes("INSTALLED", verW, ascii) + "  " +
			PadRightRunes("SOURCE", srcW, ascii) + "  " +
			PadRightRunes("UPDATE", spW, ascii) + "  " +
			PadRightRunes("HOMEBREW CASK", caskW, ascii)
		lines = append(lines, m.theme.Subtle.Render(hdr))
		lines = append(lines, RenderHairline(m.theme, iw))
	case showSrc:
		availCols := iw - prefixW - 6 // 3 double-space gaps
		nameW = maxInt(15, availCols*36/100)
		srcW = maxInt(9, availCols*15/100)
		spW = maxInt(11, availCols*22/100)
		caskW = maxInt(10, availCols-nameW-srcW-spW)
		hdr := strings.Repeat(" ", prefixW) +
			PadRightRunes("APPLICATION", nameW, ascii) + "  " +
			PadRightRunes("SOURCE", srcW, ascii) + "  " +
			PadRightRunes("UPDATE", spW, ascii) + "  " +
			PadRightRunes("HOMEBREW CASK", caskW, ascii)
		lines = append(lines, m.theme.Subtle.Render(hdr))
		lines = append(lines, RenderHairline(m.theme, iw))
	default:
		availCols := iw - prefixW - 4 // 2 double-space gaps
		nameW = maxInt(14, availCols*44/100)
		spW = maxInt(10, availCols*24/100)
		caskW = maxInt(10, availCols-nameW-spW)
		hdr := strings.Repeat(" ", prefixW) +
			PadRightRunes("APPLICATION", nameW, ascii) + "  " +
			PadRightRunes("UPDATE", spW, ascii) + "  " +
			PadRightRunes("HOMEBREW CASK", caskW, ascii)
		lines = append(lines, m.theme.Subtle.Render(hdr))
		lines = append(lines, RenderHairline(m.theme, iw))
	}

	var rowLines []string
	for i, a := range apps {
		sel := i == m.appsCursor
		mdm := isAppMDM(a)
		adopted := a.HomebrewCask != "" && m.appsAdopted[a.HomebrewCask]
		checked := m.isAppAdoptable(a) && m.appsSelected[a.HomebrewCask]

		// Distinct iconography: Adopted (green OK), MDM (lock), Unmatched (dot), Selected (cyan Checked), Adoptable (Unchecked).
		var box string
		switch {
		case adopted:
			box = m.theme.GreenBold.Render(PadRightRunes(ic.StatusOK, boxColW, ascii))
		case mdm:
			box = m.theme.Subtle.Render(PadRightRunes(firstIcon(ic.Lock, ic.StatusPending), boxColW, ascii))
		case a.HomebrewCask == "":
			box = m.theme.Subtle.Render(PadRightRunes(ic.StatusPending, boxColW, ascii))
		case checked:
			box = m.theme.CyanBold.Render(PadRightRunes(ic.Checked, boxColW, ascii))
		default:
			box = m.theme.Subtle.Render(PadRightRunes(ic.Unchecked, boxColW, ascii))
		}

		nmSty := m.theme.Bold
		if adopted || mdm {
			nmSty = m.theme.Dim
		}
		isOpen := m.appsRunning[strings.ToLower(a.Name)] && !adopted
		// Strict max 1 inline tag inside APPLICATION: mdm (only when SOURCE col hidden) > rosetta > open.
		inlineLbl := ""
		inlineSty := m.theme.PillTag
		switch {
		case mdm && !showSrc:
			inlineLbl = "mdm"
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
			case "sparkle", "electron", "brew-cat":
				srcSty = m.theme.Dim
			case "mdm":
				srcSty = m.theme.Subtle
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
		if a.HomebrewCask != "" && !mdm {
			caskRaw = a.HomebrewCask
			caskSty = m.theme.Cyan
		} else if a.HomebrewCask != "" && mdm {
			caskRaw = a.HomebrewCask
			caskSty = m.theme.Subtle
		}
		caskCell := caskSty.Render(PadRightRunes(SanitizeText(caskRaw, ascii), caskW, ascii))

		var core string
		switch {
		case showVer && showSrc:
			core = fmt.Sprintf("%s  %s  %s  %s  %s  %s",
				box,
				nameCell,
				m.theme.Dim.Render(PadRightRunes(SanitizeText(a.Version, ascii), verW, ascii)),
				srcCell, spCell, caskCell,
			)
		case showSrc:
			core = fmt.Sprintf("%s  %s  %s  %s  %s",
				box, nameCell, srcCell, spCell, caskCell,
			)
		default:
			core = fmt.Sprintf("%s  %s  %s  %s",
				box, nameCell, spCell, caskCell,
			)
		}
		if sel {
			rowLines = append(rowLines, m.theme.RenderHighlightRow(iw, true, core))
		} else {
			rowLines = append(rowLines, "  "+core)
		}
	}
	if len(rowLines) == 0 {
		msg := "  All /Applications apps are managed by Homebrew or App Store."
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
			finderCue = " · [o] Finder"
		}
		var note string
		switch {
		case isAppMDM(cur):
			note = m.theme.Subtle.Render("Managed by MDM/IT (read-only)")
		case cur.RosettaOnly && cur.ARM64CaskAvailable && cur.HomebrewCask != "":
			if iw >= 64 {
				note = m.theme.Cyan.Render("native ARM64: macup adopt --force " + cur.HomebrewCask)
			} else {
				note = m.theme.Cyan.Render("ARM64 cask: [a] adopt")
			}
		case cur.RosettaOnly:
			note = m.theme.Yellow.Render("Intel x86_64 binary (Rosetta 2)")
		case cur.HomebrewCask != "":
			note = m.theme.Dim.Render(SanitizeText("cask: "+cur.HomebrewCask+finderCue, ascii))
		default:
			note = m.theme.Dim.Render(SanitizeText("source: "+formatAppSource(cur)+finderCue, ascii))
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

// ---- Tab 7: History & Run-over-Run Diff ----

func (m ReportModel) handleHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	runs := m.histRuns
	key := msg.String()
	listRows := maxInt(4, m.bodyHeight()-10)
	if moveCursor(&m.histCursor, len(runs), key) {
		m.histScroll = keepCursorVisible(m.histCursor, m.histScroll, listRows)
		return m, nil
	}
	switch key {
	case "d":
		m.histDiffMode = !m.histDiffMode
	case "b":
		m.openRollbackInspector("")
	case "enter", " ":
		if m.histCursor >= 0 && m.histCursor < len(runs) {
			chosen := runs[m.histCursor]
			m.loadRunIntoReport(chosen, m.histCursor == 0, m.histCursor+1)
			m.activeTab = tabOverview
			return m, m.setToast(fmt.Sprintf("Loaded Run #%d (%s)", m.histCursor+1, chosen.Start.Format("Mon 02 Jan 15:04")), false)
		}
	}
	return m, nil
}

func (m *ReportModel) loadRunIntoReport(rec *state.RunRecord, isLatest bool, runNum int) {
	m.rec = rec
	m.digest = DigestRunWithRules(rec, m.rules, time.Now())
	m.viewingLatest = isLatest
	m.viewingRunNum = runNum
	m.overScroll = 0
	m.chgCursor = 0
	m.chgScroll = 0
	m.attnCursor = 0
	m.attnScroll = 0
	m.stepCursor = 0
	m.stepScroll = 0
	m.logsLoaded = false
	m.allLogs = nil
	m.logsByStep = make(map[string][]string)
	m.logStepList = []string{""}
	for _, st := range rec.Steps {
		m.logStepList = append(m.logStepList, st.ID)
	}
	m.logStepIdx = 0
	m.logSideScroll = 0
	m.logScroll = 0
	m.chgStepMap = make(map[string]string)
	for _, st := range rec.Steps {
		for _, ch := range st.Changes {
			m.chgStepMap[ch.Group+"\x00"+ch.Display] = st.ID
		}
	}
	m.rebuildChangeRows()
}

func (m ReportModel) renderHistoryBottomCard(w int) string {
	ascii := m.theme.IsASCII()
	iw := CardInnerWidth(w, m.theme)
	runs := m.histRuns
	if len(runs) == 0 {
		return ""
	}
	cur := m.histCursor
	if cur >= len(runs) {
		cur = len(runs) - 1
	}
	if m.histDiffMode {
		toIdx := cur + 1
		if toIdx < 2 && len(runs) >= 2 {
			toIdx = minInt(len(runs), 7)
		}
		diff := state.ComputeRunDiff(runs, 1, toIdx)
		return RenderDiffCard(diff, "", w, false, m.theme)
	}
	sel := runs[cur]
	selDig := DigestRun(sel)
	var sumBits []string
	for _, g := range selDig.Groups {
		for _, ch := range selDig.ByGroup[g] {
			sumBits = append(sumBits, ch.Display)
			if len(sumBits) >= 5 {
				break
			}
		}
		if len(sumBits) >= 5 {
			break
		}
	}
	summary := "Everything was already up to date."
	if len(sumBits) > 0 {
		summary = oneLineItems(iw-24, sumBits, ascii)
	}
	cta := m.theme.RenderPill(fmt.Sprintf("Open Run #%d [Enter]", cur+1), m.theme.PillAction)
	line := FitLineLeftRight(ColorizeArrows(summary, m.theme, m.theme.Dim), cta, iw)
	return RenderTitledCard(fmt.Sprintf("Run #%d Summary", cur+1), sel.Start.Format("Mon 02 Jan 15:04"), []string{line}, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
}

// historyListInnerHeight returns the exact rendered list card height used by both renderHistoryTab and mouse hit-testing.
func (m ReportModel) historyListInnerHeight(w, bodyH int) int {
	bottomCard := m.renderHistoryBottomCard(w)
	bottomH := 0
	if bottomCard != "" {
		bottomH = strings.Count(bottomCard, "\n") + 1
	}
	h := bodyH - bottomH - CardChromeRows(m.theme)
	if h < 4 {
		h = 4
	}
	return h
}

func (m ReportModel) renderHistoryTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	runs := m.histRuns
	if len(runs) == 0 {
		body := []string{
			"",
			"  " + m.theme.Dim.Render("No saved run history yet."),
			"  " + m.theme.Subtle.Render("Note: dry-runs (macup check) aren't saved — run 'macup' to record your first snapshot."),
		}
		return padToHeight(RenderTitledCard(IconPrefix(ic.TabHistory, "Run History"), "0 runs", body, w, maxInt(4, bodyH-CardChromeRows(m.theme)), m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	if m.histCursor >= len(runs) {
		m.histCursor = len(runs) - 1
	}

	bottomCard := m.renderHistoryBottomCard(w)
	bottomH := strings.Count(bottomCard, "\n") + 1
	listInnerH := bodyH - bottomH - CardChromeRows(m.theme)
	if listInnerH < 4 {
		listInnerH = 4
	}

	showDisk := w >= 78
	showSpeed := w >= 88
	var hdrCols string
	if showDisk && showSpeed {
		hdrCols = "  #    WHEN              STATUS      DURATION     UPDATES    DISK"
	} else if showDisk {
		hdrCols = "  #    WHEN              STATUS      DUR     UPDATES    DISK"
	} else {
		hdrCols = "  #    WHEN              STATUS      DUR     UPDATES"
	}
	var rows []string
	diffBtn := m.theme.RenderKeyHint("d", "Changelog Diff", m.histDiffMode)
	rows = append(rows, FitLineLeftRight(m.theme.Subtle.Render(hdrCols), diffBtn, iw))
	rows = append(rows, RenderHairline(m.theme, iw))

	var runLines []string
	for i, r := range runs {
		sel := i == m.histCursor
		isLoaded := m.rec != nil && r.Start.Equal(m.rec.Start)
		st := state.StatusOK
		if r.Result == "failed" || r.Result == "interrupted" {
			st = state.StatusFail
		} else if r.Result == "warnings" {
			st = state.StatusWarn
		}
		g, gs := m.theme.StatusGlyph(st)
		spd := ""
		if showSpeed {
			if ratio := runSpeedupRatio(r); r.Parallel && ratio >= 1.15 {
				spd = fmt.Sprintf(" %.1f×", ratio)
				if ascii {
					spd = fmt.Sprintf(" %.1fx", ratio)
				}
			}
		}
		diskTxt := "—"
		if r.DiskBeforeKiB > 0 && r.DiskAfterKiB > 0 {
			net := r.DiskAfterKiB - r.DiskBeforeKiB
			if net >= 51200 {
				diskTxt = "+" + formatGB(net)
			} else if net <= -51200 {
				diskTxt = "-" + formatGB(-net)
			}
		}
		// Pad plain "#10" BEFORE styling so #1..#9 and #10+ align identically!
		numCell := m.theme.Subtle.Render(PadRightRunes(fmt.Sprintf("#%d", i+1), 4, ascii))
		if isLoaded {
			numCell = m.theme.CyanBold.Render(PadRightRunes(fmt.Sprintf("#%d*", i+1), 4, ascii))
		}
		updSty := m.theme.Dim
		if r.TotalChanges > 0 {
			updSty = m.theme.Green
		}
		durPart := m.theme.Bold.Render(PadRightRunes(FormatDur(r.DurationSec), 6, ascii))
		if showSpeed {
			durPart += m.theme.Magenta.Render(PadRightRunes(spd, 6, ascii))
		}
		core := fmt.Sprintf("%s %-16s  %s %-8s  %s  %s",
			numCell,
			r.Start.Format("Mon 02 Jan 15:04"),
			gs.Render(g),
			PadRightRunes(r.Result, 8, ascii),
			durPart,
			updSty.Render(PadRightRunes(fmt.Sprintf("%d upd", r.TotalChanges), 9, ascii)),
		)
		if showDisk {
			core += " " + m.theme.Dim.Render(SanitizeText(diskTxt, ascii))
		}
		if showSpeed && (r.Trigger == "daemon" || r.Trigger == "autopilot" || r.Autonomous != nil) {
			if m.theme.Mode == ModeColor {
				core += "  " + m.theme.RenderPill("auto", m.theme.PillTag)
			} else {
				core += " [auto]"
			}
		}
		if sel {
			runLines = append(runLines, m.theme.RenderHighlightRow(iw, true, core))
		} else {
			runLines = append(runLines, "  "+core)
		}
	}
	maxListRows := maxInt(1, listInnerH-2)
	scroll := keepCursorVisible(m.histCursor, m.histScroll, maxListRows)
	rows = append(rows, slicePlain(runLines, scroll, maxListRows)...)

	histMeta := prependScrollRange(fmt.Sprintf("last %d runs · * loaded", len(runs)), scroll, maxListRows, len(runLines), m.theme)
	topCard := RenderTitledCard(IconPrefix(ic.TabHistory, "Run History"), histMeta, rows, w, listInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(topCard+"\n"+bottomCard, bodyH)
}

func runSpeedupRatio(rec *state.RunRecord) float64 {
	if rec == nil || rec.DurationSec <= 0 {
		return 0
	}
	sum := 0
	for _, st := range rec.Steps {
		if st.Status != state.StatusSkip && st.Status != state.StatusPending {
			sum += st.DurationSec
		}
	}
	if sum <= rec.DurationSec+5 {
		return 0
	}
	return float64(sum) / float64(rec.DurationSec)
}
