package ui

import (
	"fmt"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/state"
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

// BatchAdoptExecResult holds the outcome of adopting multiple selected apps from Tab 6.
type BatchAdoptExecResult struct {
	Adopted []string
	Failed  []string
	Err     error
}

func detectRunningAppNames() map[string]bool {
	out, err := exec.Command("ps", "-axo", "comm=").Output()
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

func (m ReportModel) filteredApps() []state.UnmanagedApp {
	q := strings.ToLower(strings.TrimSpace(m.query))
	var out []state.UnmanagedApp
	for _, a := range m.appsList {
		adopted := m.appsAdopted[a.HomebrewCask] && a.HomebrewCask != ""
		switch m.appsFilter {
		case appsFilterOutdated:
			if !a.Outdated || adopted {
				continue
			}
		case appsFilterAdoptable:
			if a.HomebrewCask == "" || adopted {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.HomebrewCask), q) {
			continue
		}
		out = append(out, a)
	}
	return out
}

func (m ReportModel) selectedAppCasks() (names []string, casks []string) {
	for _, a := range m.appsList {
		if a.HomebrewCask != "" && m.appsSelected[a.HomebrewCask] && !m.appsAdopted[a.HomebrewCask] {
			names = append(names, a.Name)
			casks = append(casks, a.HomebrewCask)
		}
	}
	return names, casks
}

func (m ReportModel) handleAppsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	apps := m.filteredApps()
	switch msg.String() {
	case "up", "k":
		if m.appsCursor > 0 {
			m.appsCursor--
		}
	case "down", "j":
		if m.appsCursor < len(apps)-1 {
			m.appsCursor++
		}
	case "g", "home":
		m.appsCursor = 0
	case "G", "end":
		if len(apps) > 0 {
			m.appsCursor = len(apps) - 1
		}
	case "f":
		m.appsFilter = (m.appsFilter + 1) % 3
		m.appsCursor = 0
	case "R":
		return m, m.ensureAppsLoadedCmd(true)
	case " ", "enter":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if a.HomebrewCask != "" && !m.appsAdopted[a.HomebrewCask] {
				m.appsSelected[a.HomebrewCask] = !m.appsSelected[a.HomebrewCask]
			}
		}
	case "A":
		// Select all visible adoptable apps (or clear if all already selected).
		allSel := true
		hasAny := false
		for _, a := range apps {
			if a.HomebrewCask != "" && !m.appsAdopted[a.HomebrewCask] {
				hasAny = true
				if !m.appsSelected[a.HomebrewCask] {
					allSel = false
				}
			}
		}
		if hasAny {
			for _, a := range apps {
				if a.HomebrewCask != "" && !m.appsAdopted[a.HomebrewCask] {
					m.appsSelected[a.HomebrewCask] = !allSel
				}
			}
		}
	case "a":
		names, casks := m.selectedAppCasks()
		if len(casks) == 0 && m.appsCursor >= 0 && m.appsCursor < len(apps) {
			a := apps[m.appsCursor]
			if a.HomebrewCask != "" && !m.appsAdopted[a.HomebrewCask] {
				names = []string{a.Name}
				casks = []string{a.HomebrewCask}
			}
		}
		if len(casks) == 0 {
			return m, m.setToast("Select at least one adoptable app with Space first", true)
		}
		if len(casks) == 1 {
			m.confirm = confirmState{
				kind:    confirmAdopt,
				appName: names[0],
				cask:    casks[0],
				prompt:  fmt.Sprintf("Adopt %s (%s)?  [y] --adopt  [f] --force (upgrade)  [n/Esc] cancel", names[0], casks[0]),
			}
			return m, nil
		}
		m.confirm = confirmState{
			kind:    confirmBatchAdopt,
			casks:   casks,
			appName: fmt.Sprintf("%d apps", len(casks)),
			prompt:  fmt.Sprintf("Adopt %d selected apps (%s)?  [y] --adopt  [f] --force (upgrade)  [n/Esc] cancel", len(casks), strings.Join(casks, ", ")),
		}
		return m, nil
	case "y":
		if m.appsCursor >= 0 && m.appsCursor < len(apps) && apps[m.appsCursor].HomebrewCask != "" {
			cmd := "macup adopt --force " + apps[m.appsCursor].HomebrewCask
			return m, copyToClipboardCmd(cmd, "✔ Copied: "+cmd)
		}
	}
	return m, nil
}

func (m ReportModel) renderAppsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	iw := w - 4

	if m.appsLoading {
		lines := []string{
			"",
			"  " + m.theme.Cyan.Render("Scanning /Applications, Caskroom, and Sparkle feeds…"),
		}
		return padToHeight(RenderTitledCard("Apps Audit & Homebrew Adoption", "scanning", lines, w, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme), bodyH)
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
		if a.HomebrewCask != "" {
			adoptableN++
		}
		if a.Outdated {
			outdatedN++
		}
	}
	_, selCasks := m.selectedAppCasks()

	var lines []string
	// Filter & CTA bar
	filterBar := fmt.Sprintf("Filter: %s  (%d outdated · %d adoptable)   ",
		m.theme.CyanBold.Render(m.appsFilter.label()), outdatedN, adoptableN)
	cta := m.theme.Dim.Render("Space select · a adopt")
	if len(selCasks) > 0 {
		cta = m.theme.RenderPill(fmt.Sprintf("Adopt Selected (%d) [a]", len(selCasks)), m.theme.PillOK)
	}
	lines = append(lines, FitLineLeftRight(filterBar, cta, iw))
	lines = append(lines, RenderRule(m.theme, iw))

	// Fluid column widths scaling cleanly across narrow, standard, and ultrawide terminals
	availCols := iw - 6 - 6 // marker/box + 3 double-space gaps
	nameW := availCols * 40 / 100
	verW := availCols * 16 / 100
	spW := availCols * 18 / 100
	if nameW < 18 {
		nameW = 18
	}
	if verW < 10 {
		verW = 10
	}
	if spW < 12 {
		spW = 12
	}
	caskW := availCols - nameW - verW - spW
	if caskW < 10 {
		caskW = 10
	}
	hdr := fmt.Sprintf("      %s  %s  %s  %s",
		PadRightRunes("Application", nameW, ascii),
		PadRightRunes("Installed", verW, ascii),
		PadRightRunes("Sparkle", spW, ascii),
		PadRightRunes("Homebrew Cask", caskW, ascii))
	lines = append(lines, m.theme.Label.Render(hdr))

	var rowLines []string
	for i, a := range apps {
		sel := i == m.appsCursor
		adopted := a.HomebrewCask != "" && m.appsAdopted[a.HomebrewCask]
		checked := a.HomebrewCask != "" && m.appsSelected[a.HomebrewCask] && !adopted

		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
			if ascii {
				cm = "> "
			}
		}

		var box string
		switch {
		case adopted:
			b := "[✔]"
			if ascii {
				b = "[x]"
			}
			box = m.theme.GreenBold.Render(b)
		case a.HomebrewCask == "":
			box = m.theme.Subtle.Render(" · ")
			if ascii {
				box = m.theme.Subtle.Render(" . ")
			}
		case checked:
			b := "[✔]"
			if ascii {
				b = "[x]"
			}
			box = m.theme.CyanBold.Render(b)
		default:
			box = m.theme.Subtle.Render("[ ]")
		}

		nameDisp := a.Name
		if m.appsRunning[strings.ToLower(a.Name)] && !adopted {
			nameDisp += " (open)"
		}
		nmSty := m.theme.Bold
		if adopted {
			nmSty = m.theme.Dim
		}

		spRaw := "—"
		spSty := m.theme.Subtle
		if adopted {
			spRaw = "✔ managed"
			spSty = m.theme.Green
		} else if a.Outdated && a.Latest != "" {
			spRaw = "→ " + a.Latest
			spSty = m.theme.YellowB
		} else if a.Latest != "" {
			spRaw = "latest"
			spSty = m.theme.Green
		} else if a.HasSparkle {
			spRaw = "no feed"
		}
		spCell := spSty.Render(PadRightRunes(SanitizeText(spRaw, ascii), spW, ascii))

		caskRaw := "—"
		caskSty := m.theme.Subtle
		if a.HomebrewCask != "" {
			caskRaw = a.HomebrewCask
			caskSty = m.theme.Cyan
		}
		caskCell := caskSty.Render(PadRightRunes(SanitizeText(caskRaw, ascii), caskW, ascii))

		row := fmt.Sprintf("%s%s %s  %s  %s  %s",
			cm, box,
			nmSty.Render(PadRightRunes(SanitizeText(nameDisp, ascii), nameW, ascii)),
			m.theme.Dim.Render(PadRightRunes(SanitizeText(a.Version, ascii), verW, ascii)),
			spCell, caskCell,
		)
		if sel && m.theme.Mode == ModeColor {
			row = m.theme.Selected.Render(PadRightStyled(row, iw))
		}
		rowLines = append(rowLines, row)
	}
	if len(rowLines) == 0 {
		rowLines = append(rowLines, m.theme.Dim.Render("  No matching unmanaged apps found."))
	}

	availRows := bodyH - 6
	if availRows < 4 {
		availRows = 4
	}
	scroll := keepCursorVisible(m.appsCursor, m.appsScroll, availRows)
	lines = append(lines, slicePlain(rowLines, scroll, availRows)...)

	meta := fmt.Sprintf("%d unmanaged · %d adoptable", unmanagedN, adoptableN)
	card := RenderTitledCard("Apps Audit & Homebrew Adoption", meta, lines, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme)
	return padToHeight(card, bodyH)
}

// ---- Tab 7: History & Run-over-Run Diff ----

func (m ReportModel) handleHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	runs := m.histRuns
	switch msg.String() {
	case "up", "k":
		if m.histCursor > 0 {
			m.histCursor--
		}
	case "down", "j":
		if m.histCursor < len(runs)-1 {
			m.histCursor++
		}
	case "g", "home":
		m.histCursor = 0
	case "G", "end":
		if len(runs) > 0 {
			m.histCursor = len(runs) - 1
		}
	case "d":
		m.histDiffMode = !m.histDiffMode
	case "enter", " ":
		if m.histCursor >= 0 && m.histCursor < len(runs) {
			chosen := runs[m.histCursor]
			m.loadRunIntoReport(chosen, m.histCursor == 0)
			m.activeTab = tabOverview
			return m, m.setToast(fmt.Sprintf("Loaded Run #%d (%s)", m.histCursor+1, chosen.Start.Format("Mon 02 Jan 15:04")), false)
		}
	}
	return m, nil
}

func (m *ReportModel) loadRunIntoReport(rec *state.RunRecord, isLatest bool) {
	m.rec = rec
	m.digest = DigestRun(rec)
	m.viewingLatest = isLatest
	m.overScroll = 0
	m.chgCursor = 0
	m.attnCursor = 0
	m.stepCursor = 0
	m.logsLoaded = false
	m.allLogs = nil
	m.logsByStep = make(map[string][]string)
	m.logStepList = []string{""}
	for _, st := range rec.Steps {
		m.logStepList = append(m.logStepList, st.ID)
	}
	m.logStepIdx = 0
	m.chgStepMap = make(map[string]string)
	for _, st := range rec.Steps {
		for _, ch := range st.Changes {
			m.chgStepMap[ch.Group+"\x00"+ch.Display] = st.ID
		}
	}
	m.rebuildChangeRows()
}

func (m ReportModel) renderHistoryTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	iw := w - 4
	runs := m.histRuns
	if len(runs) == 0 {
		body := []string{
			"",
			"  " + m.theme.Dim.Render("No saved run history available yet."),
		}
		return padToHeight(RenderTitledCard("Run History", "0 runs", body, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	if m.histCursor >= len(runs) {
		m.histCursor = len(runs) - 1
	}

	// Build bottom panel first so we know exact height available for top list.
	var bottomCard string
	if m.histDiffMode {
		toIdx := m.histCursor + 1
		if toIdx < 2 && len(runs) >= 2 {
			toIdx = minInt(len(runs), 7)
		}
		diff := state.ComputeRunDiff(runs, 1, toIdx)
		bottomCard = RenderDiffCard(diff, "", w, false, m.theme)
	} else {
		sel := runs[m.histCursor]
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
			summary = oneLineItems(iw-22, sumBits, ascii)
		}
		cta := m.theme.RenderPill(fmt.Sprintf("Open Run #%d [Enter]", m.histCursor+1), m.theme.TabActive)
		line := FitLineLeftRight(ColorizeArrows(summary, m.theme, m.theme.Dim), cta, iw)
		bottomCard = RenderTitledCard(fmt.Sprintf("Run #%d Summary", m.histCursor+1), sel.Start.Format("Mon 02 Jan 15:04"), []string{line}, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
	}

	bottomH := strings.Count(bottomCard, "\n") + 1
	listInnerH := bodyH - bottomH - 3
	if listInnerH < 4 {
		listInnerH = 4
	}

	var rows []string
	diffBtn := m.theme.Dim.Render("[d] Toggle Changelog Diff")
	if m.histDiffMode {
		diffBtn = m.theme.RenderPill("✔ Showing Changelog Diff [d]", m.theme.TabActive)
	}
	rows = append(rows, FitLineLeftRight(m.theme.Label.Render("  #   When               Status      Duration      Updates    Disk"), diffBtn, iw))

	var runLines []string
	for i, r := range runs {
		sel := i == m.histCursor
		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
			if ascii {
				cm = "> "
			}
		}
		st := state.StatusOK
		if r.Result == "failed" || r.Result == "interrupted" {
			st = state.StatusFail
		} else if r.Result == "warnings" {
			st = state.StatusWarn
		}
		g, gs := m.theme.StatusGlyph(st)
		d := DigestRun(r)
		spd := ""
		if r.Parallel && d.SpeedupRatio >= 1.15 {
			spd = fmt.Sprintf(" %.1f×", d.SpeedupRatio)
			if ascii {
				spd = fmt.Sprintf(" %.1fx", d.SpeedupRatio)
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
		row := fmt.Sprintf("%s%-3s %-17s  %s %-8s  %s%s  %-10s %s",
			cm,
			m.theme.Subtle.Render(fmt.Sprintf("#%d", i+1)),
			r.Start.Format("Mon 02 Jan 15:04"),
			gs.Render(g),
			PadRightRunes(r.Result, 8, ascii),
			m.theme.Bold.Render(PadRightRunes(FormatDur(r.DurationSec), 6, ascii)),
			m.theme.Magenta.Render(PadRightRunes(spd, 6, ascii)),
			m.theme.Green.Render(PadRightRunes(fmt.Sprintf("%d upd", r.TotalChanges), 10, ascii)),
			m.theme.Dim.Render(diskTxt),
		)
		if sel && m.theme.Mode == ModeColor {
			row = m.theme.Selected.Render(PadRightStyled(row, iw))
		}
		runLines = append(runLines, row)
	}
	scroll := keepCursorVisible(m.histCursor, m.histScroll, maxInt(1, listInnerH-1))
	rows = append(rows, slicePlain(runLines, scroll, maxInt(1, listInnerH-1))...)

	topCard := RenderTitledCard("Run History", fmt.Sprintf("last %d runs", len(runs)), rows, w, listInnerH, m.theme.Border, m.theme.BorderFg, m.theme)
	return padToHeight(topCard+"\n"+bottomCard, bodyH)
}
