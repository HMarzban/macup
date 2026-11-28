package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/state"
)

func (m ReportModel) View() string {
	if m.quitting {
		return ""
	}
	w := ShellWidth(m.width)

	var b strings.Builder
	// 1. Compact Masthead + Interactive Tab Strip (3 lines fixed, 100% terminal width)
	b.WriteString(m.renderTopBar(w))
	b.WriteString("\n")

	// 2. Exact body height so pinned bottom rule + footer sit cleanly on the bottom row!
	bodyH := m.height - 6
	if bodyH < 8 {
		bodyH = 8
	}

	if m.showPalette {
		b.WriteString(m.renderPaletteOverlay(w, bodyH))
	} else if m.showDoctor {
		b.WriteString(m.renderDoctorOverlay(w, bodyH))
	} else if m.showHelp {
		b.WriteString(m.renderHelpOverlay(w, bodyH))
	} else {
		var body string
		switch m.activeTab {
		case tabOverview:
			body = m.renderOverviewTab(w, bodyH)
		case tabChanges:
			body = m.renderChangesTab(w, bodyH)
		case tabAttention:
			body = m.renderAttentionTab(w, bodyH)
		case tabSteps:
			body = m.renderStepsTab(w, bodyH)
		case tabLogs:
			body = m.renderLogsTab(w, bodyH)
		case tabApps:
			body = m.renderAppsTab(w, bodyH)
		case tabHistory:
			body = m.renderHistoryTab(w, bodyH)
		}
		b.WriteString(body)
	}

	// 3. Pinned bottom rule + contextual footer / toast / confirm / search bar
	b.WriteString("\n")
	b.WriteString(m.renderBottomBar(w))
	return ShellMargin(b.String(), m.width)
}

func (m ReportModel) renderTopBar(w int) string {
	ascii := m.theme.IsASCII()
	narrow := w < 102

	// Line 1: Shared persistent Masthead (identical to Step Picker & Live DAG Run!)
	vGlyph, _ := m.theme.StatusGlyph(m.digest.VerdictStatus)
	pillSty := verdictPillStyle(m.rec.DryRun, m.digest.VerdictStatus, m.theme)

	extra := ""
	if m.rec.Parallel && m.digest.SpeedupRatio >= 1.15 && w >= 80 {
		pTxt := fmt.Sprintf("∥ %.1f×", m.digest.SpeedupRatio)
		if w >= 108 {
			pTxt = fmt.Sprintf("∥ %.1f× parallel", m.digest.SpeedupRatio)
		}
		if ascii {
			pTxt = strings.ReplaceAll(strings.ReplaceAll(pTxt, "∥ ", ""), "×", "x")
		}
		extra = m.theme.RenderPill(pTxt, m.theme.PillPar)
	}
	meta := m.rec.Start.Format("Mon 02 Jan 15:04")
	if m.rec.Host != "" && w >= 104 {
		meta += " · " + m.rec.Host
	}
	if m.rec.MacOS != "" && w >= 86 {
		meta += " · macOS " + m.rec.MacOS
	}
	line1 := RenderShellMasthead(m.theme, m.rec.Version, vGlyph+" "+m.digest.VerdictPillText, pillSty, extra, meta, w)

	// Line 2: Unified 7-Tab Bar with semantic badge counts
	appsBadge := ""
	if m.appsLoaded && len(m.appsList) > 0 {
		rem := 0
		for _, a := range m.appsList {
			if a.HomebrewCask == "" || !m.appsAdopted[a.HomebrewCask] {
				rem++
			}
		}
		appsBadge = fmt.Sprintf("(%d)", rem)
	}
	histBadge := ""
	if m.histLoaded && len(m.histRuns) > 0 {
		histBadge = fmt.Sprintf("(%d)", len(m.histRuns))
	}

	chgStyle := m.theme.Dim
	if m.digest.TotalChanges > 0 {
		chgStyle = m.theme.Green
	}
	attnStyle := m.theme.Green
	if len(m.rec.Failures) > 0 {
		attnStyle = m.theme.RedBold
	} else if m.digest.UnresolvedAttn > 0 {
		attnStyle = m.theme.YellowB
	}

	tabSpec := []struct {
		id    reportTab
		wide  string
		short string
		badge string
		bSty  lipgloss.Style
	}{
		{tabOverview, "1 Overview", "1 Over", "", m.theme.Dim},
		{tabChanges, "2 Changes", "2 Chg", fmt.Sprintf("(%d)", m.digest.TotalChanges), chgStyle},
		{tabAttention, "3 Attention", "3 Attn", fmt.Sprintf("(%d)", m.digest.UnresolvedAttn), attnStyle},
		{tabSteps, "4 Steps", "4 Step", fmt.Sprintf("(%d)", len(m.rec.Steps)), m.theme.Dim},
		{tabLogs, "5 Logs", "5 Log", "", m.theme.Dim},
		{tabApps, "6 Apps", "6 Apps", appsBadge, m.theme.Cyan},
		{tabHistory, "7 History", "7 Hist", histBadge, m.theme.Dim},
	}

	compact := w < 82
	var tabs []string
	for _, ts := range tabSpec {
		lbl := ts.wide
		if narrow {
			lbl = ts.short
		}
		showBadge := ts.badge != "" && !compact
		if ts.id == m.activeTab {
			if showBadge {
				lbl += " " + ts.badge
			}
			tabs = append(tabs, m.theme.RenderPill(lbl, m.theme.TabActive))
		} else if showBadge {
			tabs = append(tabs, " "+m.theme.TabInactive.Render(lbl)+" "+ts.bSty.Render(ts.badge))
		} else {
			tabs = append(tabs, " "+m.theme.TabInactive.Render(lbl))
		}
	}
	tabGap := " "
	if w >= 132 {
		tabGap = "  "
	}
	leftTabs := strings.Join(tabs, tabGap)
	rightHint := ""
	if w >= 122 {
		rightHint = m.theme.Subtle.Render(SanitizeText("Tab/1–7 switch · : palette", ascii))
	}
	line2 := FitLineLeftRight(leftTabs, rightHint, w)
	line3 := RenderRule(m.theme, w)
	return line1 + "\n" + line2 + "\n" + line3
}

func (m ReportModel) renderOverviewTab(w, bodyH int) string {
	// Compose exact same shared Bento components used in static RenderReport,
	// using RenderKPIStripOnly so the masthead isn't repeated below the TopBar!
	var blocks []string
	blocks = append(blocks, RenderKPIStripOnly(m.rec, m.digest, w, m.theme))

	if attn := RenderAttentionCard(m.rec, m.digest, w, 2, m.theme); attn != "" {
		blocks = append(blocks, attn)
	}

	chgMeta := "nothing to update"
	if m.digest.TotalChanges > 0 {
		chgMeta = pluralStr(m.digest.TotalChanges, "update", "updates")
	}
	hlMeta := m.digest.HealthMap["Homebrew"]
	if hlMeta == "" && m.rec.DiskAfterKiB > 0 {
		hlMeta = formatGB(m.rec.DiskAfterKiB) + " free"
	}

	if w >= TwoColBreakpoint && len(m.digest.HealthRows) > 0 {
		leftW := (w - BentoGap) * 58 / 100
		rightW := w - BentoGap - leftW
		lLines := BuildWhatChangedLines(m.rec, m.digest, leftW-4, false, 6, m.theme)
		rLines := BuildHealthLines(m.digest, rightW-4, m.theme)
		h := maxInt(len(lLines), len(rLines))
		blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
			RenderTitledCard("What changed", chgMeta, lLines, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			strings.Repeat(" ", BentoGap),
			RenderTitledCard("Health", hlMeta, rLines, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
		))
	} else {
		lLines := BuildWhatChangedLines(m.rec, m.digest, w-4, false, 6, m.theme)
		blocks = append(blocks, RenderTitledCard("What changed", chgMeta, lLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		if len(m.digest.HealthRows) > 0 {
			rLines := BuildHealthLines(m.digest, w-4, m.theme)
			blocks = append(blocks, RenderTitledCard("Health", hlMeta, rLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	if len(m.digest.RanByDur) > 0 {
		hasWF := len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0
		if w >= TwoColBreakpoint && hasWF {
			leftW := (w - BentoGap) / 2
			rightW := w - BentoGap - leftW
			wf := BuildWaterfallLines(m.rec, leftW-4, "", m.theme)
			sl := BuildSlowestLines(m.rec, m.digest, rightW-4, false, m.theme)
			h := maxInt(len(wf), len(sl))
			blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
				RenderTitledCard("Timeline", FormatDur(m.rec.DurationSec)+" wall", wf, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
				strings.Repeat(" ", BentoGap),
				RenderTitledCard("Slowest steps", FormatDur(m.digest.StepSumSec)+" work", sl, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			))
		} else {
			sl := BuildSlowestLines(m.rec, m.digest, w-4, false, m.theme)
			blocks = append(blocks, RenderTitledCard("Slowest steps", FormatDur(m.digest.StepSumSec)+" work", sl, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	// Add gentle vertical rhythm between Bento bands when the terminal has breathing height!
	rawJoined := strings.Join(blocks, "\n")
	rawLines := strings.Count(rawJoined, "\n") + 1
	sep := "\n"
	if len(blocks) > 1 && rawLines+(len(blocks)-1) <= bodyH {
		sep = "\n\n"
	}
	allLines := strings.Split(strings.Join(blocks, sep), "\n")
	return sliceViewport(allLines, m.overScroll, bodyH, m.theme)
}

func (m ReportModel) renderChangesTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	iw := w - 4

	// Special zero-updates view: show Verified Current Versions cleanly!
	if m.digest.TotalChanges == 0 {
		var lines []string
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		lines = append(lines, gs.Render(g)+" "+m.theme.Green.Render("Every checked tool was already on its latest version."))
		lines = append(lines, "")
		if len(m.digest.AllCurrent) > 0 {
			lines = append(lines, m.theme.LaneHdr.Render("VERIFIED CURRENT VERSIONS"))
			for _, cur := range m.digest.AllCurrent {
				lines = append(lines, fmt.Sprintf("  %s  %s",
					m.theme.Bold.Render(PadRightRunes(cur.Name, 26, ascii)),
					m.theme.Dim.Render(cur.Version)))
			}
		}
		card := RenderTitledCard("Changes & Verified Versions", "0 updates", lines, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme)
		return padToHeight(card, bodyH)
	}

	var lines []string
	for i, r := range m.chgRows {
		sel := i == m.chgCursor
		curMark := "  "
		if sel {
			curMark = m.theme.CyanBold.Render("▸ ")
		}
		var ln string
		if r.isGroup {
			tri := "▾"
			if m.chgCollapsed[r.group] && m.query == "" {
				tri = "▸"
			}
			ln = curMark + m.theme.CyanBold.Render(tri) + " " + m.theme.CardTitle.Render(r.group) + " " + m.theme.Dim.Render(fmt.Sprintf("(%d)", r.count))
		} else {
			disp := ColorizeArrows(ClipRunes(r.change.Display, iw-26, ascii), m.theme, lipgloss.NewStyle())
			majorTag := ""
			if r.change.MajorBump {
				if ascii {
					majorTag = " [MAJOR]"
				} else {
					majorTag = " " + m.theme.RenderPill("MAJOR", m.theme.PillWarn)
				}
			}
			tag := ""
			if r.stepID != "" {
				tag = m.theme.Subtle.Render(" [" + r.stepID + "]")
			}
			ln = curMark + "  " + disp + majorTag + tag
		}
		if sel && m.theme.Mode == ModeColor {
			ln = m.theme.Selected.Render(PadRightStyled(ln, iw))
		}
		lines = append(lines, ln)
	}
	if len(lines) == 0 {
		lines = append(lines, m.theme.Dim.Render("No changes match '"+m.query+"'. Press Esc to clear."))
	}

	scroll := keepCursorVisible(m.chgCursor, m.chgScroll, bodyH-3)
	vis := slicePlain(lines, scroll, bodyH-2)
	meta := fmt.Sprintf("%d updates", m.digest.TotalChanges)
	if m.query != "" {
		meta = fmt.Sprintf("filter: %q · %d rows", m.query, len(m.chgRows))
	}
	card := RenderTitledCard("Changes", meta, vis, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderAttentionTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	items := m.digest.AttentionItems
	if len(items) == 0 {
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		body := []string{
			"",
			"  " + gs.Render(g) + " " + m.theme.GreenBold.Render("Nothing needs attention — your Mac is spotless."),
			"",
			"  " + m.theme.Dim.Render("Run 'macup audit' anytime to check for unmanaged /Applications apps."),
		}
		return padToHeight(RenderTitledCard("Attention queue", "0 issues", body, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	cur := m.attnCursor
	if cur >= len(items) {
		cur = len(items) - 1
	}

	// Master-Detail split on wide screens (>= 90 cols)
	if w >= 90 {
		leftW := (w - BentoGap) * 56 / 100
		rightW := w - BentoGap - leftW
		lInner := leftW - 4
		rInner := rightW - 4

		var leftLines []string
		for i, it := range items {
			sel := i == cur
			cm := "  "
			if sel {
				cm = m.theme.CyanBold.Render("▸ ")
			}
			var glyph string
			var gSty lipgloss.Style
			if it.Resolved {
				glyph, gSty = m.theme.StatusGlyph(state.StatusOK)
			} else {
				glyph, gSty = m.theme.StatusGlyph(it.Severity)
			}
			title := ClipRunes(SanitizeText(it.Title, ascii), lInner-8, ascii)
			tSty := lipgloss.NewStyle()
			if it.Resolved {
				tSty = m.theme.Dim
			} else if it.Kind == AttnSparkle || it.Kind == AttnDeferred {
				title = ColorizeArrows(title, m.theme, m.theme.Bold)
			}
			var row string
			if (it.Kind == AttnSparkle || it.Kind == AttnDeferred) && !it.Resolved {
				row = cm + gSty.Render(glyph) + " " + title
			} else {
				row = cm + gSty.Render(glyph) + " " + tSty.Render(title)
			}
			if sel && m.theme.Mode == ModeColor {
				row = m.theme.Selected.Render(PadRightStyled(row, lInner))
			}
			leftLines = append(leftLines, row)
		}

		// Right Detail pane for selected item
		selItem := items[cur]
		var rightLines []string
		if selItem.Resolved {
			g, gs := m.theme.StatusGlyph(state.StatusOK)
			rightLines = append(rightLines, gs.Render(g)+" "+m.theme.GreenBold.Render("RESOLVED"))
			if selItem.ResolvedNote != "" {
				rightLines = append(rightLines, m.theme.Dim.Render(selItem.ResolvedNote))
			}
			rightLines = append(rightLines, "")
		}
		rightLines = append(rightLines, m.theme.CardTitle.Render(ClipRunes(SanitizeText(selItem.Title, ascii), rInner, ascii)))
		rightLines = append(rightLines, m.theme.Dim.Render("Step: "+fallbackStr(selItem.StepName, "system")))
		rightLines = append(rightLines, "")
		rightLines = append(rightLines, wrapText(selItem.Detail, rInner, ascii)...)
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "", m.theme.Label.Render("FIX COMMANDS"))
			for _, f := range selItem.FixCommands {
				for _, fln := range wrapText(f, rInner-2, ascii) {
					rightLines = append(rightLines, "  "+m.theme.Cyan.Render(fln))
				}
			}
		}
		rightLines = append(rightLines, "", m.theme.Label.Render("QUICK ACTIONS"))
		if selItem.Kind == AttnDeferred && selItem.HomebrewCask != "" && !selItem.Resolved {
			if selItem.AppName != "" {
				rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[u]")+" Quit "+selItem.AppName+", upgrade cached cask & reopen")
			} else {
				rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[u]")+" Upgrade cached '"+selItem.HomebrewCask+"' now")
			}
		}
		if selItem.Kind == AttnSparkle && selItem.HomebrewCask != "" && !selItem.Resolved {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[a]")+" Adopt / upgrade via Homebrew Cask")
		}
		if selItem.StepID != "" && selItem.Kind != AttnMacOS && m.actions.BuildRetryExec != nil {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[r]")+" Retry step '"+selItem.StepID+"' now")
		}
		if selItem.Kind == AttnMacOS {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[o]")+" Open macOS Software Update")
		}
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[y]")+" Copy fix command to clipboard")
		}
		if selItem.StepID != "" {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[l]")+" Inspect step logs")
		}

		bdrSty, bdrCol := m.theme.BorderWarn, m.theme.BorderWarnC
		if len(m.rec.Failures) > 0 {
			bdrSty, bdrCol = m.theme.BorderDanger, m.theme.BorderDangC
		}
		leftVis := slicePlain(leftLines, keepCursorVisible(cur, m.attnScroll, bodyH-3), bodyH-2)
		lCard := RenderTitledCard("Attention queue", fmt.Sprintf("%d open", m.digest.UnresolvedAttn), leftVis, leftW, bodyH-2, bdrSty, bdrCol, m.theme)
		rCard := RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, bodyH-2), rightW, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Narrow single-column accordion
	var lines []string
	iw := w - 4
	for i, it := range items {
		sel := i == cur
		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
		}
		g, gs := m.theme.StatusGlyph(it.Severity)
		if it.Resolved {
			g, gs = m.theme.StatusGlyph(state.StatusOK)
		}
		lines = append(lines, cm+gs.Render(g)+" "+ClipRunes(SanitizeText(it.Title, ascii), iw-6, ascii))
		if sel {
			for _, dl := range wrapText(it.Detail, iw-6, ascii) {
				lines = append(lines, "      "+m.theme.Dim.Render(dl))
			}
			for _, f := range it.FixCommands {
				lines = append(lines, "      "+m.theme.Cyan.Render(ClipRunes(SanitizeText(f, ascii), iw-6, ascii)))
			}
		}
	}
	card := RenderTitledCard("Attention", fmt.Sprintf("%d open", m.digest.UnresolvedAttn), slicePlain(lines, 0, bodyH-2), w, bodyH-2, m.theme.BorderWarn, m.theme.BorderWarnC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderStepsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	steps := m.filteredSteps()
	cur := m.stepCursor
	if cur >= len(steps) && len(steps) > 0 {
		cur = len(steps) - 1
	}
	selID := ""
	if cur >= 0 && cur < len(steps) {
		selID = steps[cur].ID
	}

	// Synchronized Waterfall Header highlighting the currently selected step!
	var blocks []string
	wfH := 0
	if len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0 && bodyH >= 16 {
		wfLines := BuildWaterfallLines(m.rec, w-4, selID, m.theme)
		wfCard := RenderTitledCard("Execution waterfall", FormatDur(m.rec.DurationSec)+" wall", wfLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
		blocks = append(blocks, wfCard)
		wfH = strings.Count(wfCard, "\n") + 1
	}

	listH := bodyH - wfH - 2
	if listH < 5 {
		listH = 5
	}
	iw := w - 4
	showMiniWF := w >= 100 && m.rec.DurationSec > 0
	miniCols := 14
	if w >= 136 {
		miniCols = 24
	} else if w >= 118 {
		miniCols = 18
	}

	var lines []string
	curRowLine := 0
	for i, s := range steps {
		sel := i == cur
		if sel {
			curRowLine = len(lines)
		}
		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
		}
		g, gs := m.theme.StatusGlyph(s.Status)
		durTxt := ""
		if s.Status != state.StatusSkip {
			durTxt = FormatDur(s.DurationSec)
		}
		miniWF := ""
		miniW := 0
		if showMiniWF {
			miniWF = " " + renderMiniStepSpan(s, m.rec.DurationSec, miniCols, m.theme)
			miniW = miniCols + 1
		}
		sumW := iw - 2 - 2 - 3 - 19 - 7 - miniW - 3
		if sumW < 12 {
			sumW = 12
		}
		sumSty := lipgloss.NewStyle()
		switch s.Status {
		case state.StatusWarn:
			sumSty = m.theme.Yellow
		case state.StatusFail:
			sumSty = m.theme.Red
		case state.StatusSkip:
			sumSty = m.theme.Dim
		}
		row := fmt.Sprintf("%s%s %s %s %s%s %s",
			cm, gs.Render(g),
			m.theme.Dim.Render(fmt.Sprintf("%02d", s.Index)),
			m.theme.Bold.Render(PadRightRunes(s.ShortName, 19, ascii)),
			ColorizeArrows(PadRightRunes(SanitizeText(s.Summary, ascii), sumW, ascii), m.theme, sumSty),
			miniWF,
			m.theme.Dim.Render(fmt.Sprintf("%6s", durTxt)),
		)
		if sel && m.theme.Mode == ModeColor {
			row = m.theme.Selected.Render(PadRightStyled(row, iw))
		}
		lines = append(lines, row)

		if m.stepExpanded[s.ID] {
			if len(s.Changes) > 0 {
				lines = append(lines, "      "+m.theme.Green.Render(fmt.Sprintf("changes: %d", len(s.Changes))))
			}
			for _, p := range s.Problems {
				lines = append(lines, "      "+m.theme.Yellow.Render("! "+ClipRunes(SanitizeText(p.Message, ascii), iw-10, ascii)))
			}
			for _, det := range s.Details {
				lines = append(lines, "      "+m.theme.Dim.Render(ClipRunes(SanitizeText(det, ascii), iw-10, ascii)))
			}
		}
	}
	if len(lines) == 0 {
		lines = append(lines, m.theme.Dim.Render("No steps match the current filter."))
	}

	scroll := keepCursorVisible(curRowLine, m.stepScroll, listH-1)
	meta := fmt.Sprintf("sort:%s · filter:%s", m.stepSort.label(), m.stepFilter.label())
	listCard := RenderTitledCard("Steps", meta, slicePlain(lines, scroll, listH), w, listH, m.theme.Border, m.theme.BorderFg, m.theme)
	blocks = append(blocks, listCard)
	return padToHeight(strings.Join(blocks, "\n"), bodyH)
}

func renderMiniStepSpan(s state.StepRecord, wallSec, width int, theme Theme) string {
	if wallSec <= 0 || s.Status == state.StatusSkip {
		return strings.Repeat(" ", width)
	}
	onCh, offCh := "━", "─"
	if theme.IsASCII() {
		onCh, offCh = "=", "."
	}
	sty := theme.Cyan
	if s.Status == state.StatusWarn {
		sty = theme.Yellow
	} else if s.Status == state.StatusFail {
		sty = theme.Red
	}
	startC := s.StartOffsetSec * width / wallSec
	dur := s.DurationSec
	if dur < 1 {
		dur = 1
	}
	endC := (s.StartOffsetSec + dur) * width / wallSec
	if endC <= startC {
		endC = startC + 1
	}
	if endC > width {
		endC = width
	}
	if startC >= width {
		startC = width - 1
	}
	var b strings.Builder
	for i := 0; i < width; i++ {
		if i >= startC && i < endC {
			b.WriteString(sty.Render(onCh))
		} else {
			b.WriteString(theme.Track.Render(offCh))
		}
	}
	return b.String()
}

func (m ReportModel) renderLogsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	lines := m.currentLogLines()
	stepID := m.logStepList[m.logStepIdx]
	stepLabel := "All steps"
	if stepID != "" {
		stepLabel = stepID
	}

	renderLogLine := func(raw string, maxW int) string {
		clean := SanitizeText(raw, ascii)
		if !m.logWrap {
			clean = ClipRunes(clean, maxW, ascii)
		}
		low := strings.ToLower(clean)
		switch {
		case m.query != "" && strings.Contains(low, strings.ToLower(m.query)):
			return m.theme.CyanBold.Render(clean)
		case strings.Contains(low, "fail:") || strings.Contains(low, "error:"):
			return m.theme.Red.Render(clean)
		case strings.Contains(low, "warn:"):
			return m.theme.Yellow.Render(clean)
		case strings.Contains(low, "changed:"):
			return m.theme.Green.Render(clean)
		default:
			return m.theme.Dim.Render(clean)
		}
	}

	viewH := bodyH - 2
	buildLogBody := func(maxW int) []string {
		rLines := make([]string, 0, viewH)
		if len(lines) == 0 {
			return append(rLines, m.theme.Dim.Render("(no log output recorded for "+stepLabel+")"))
		}
		start := minInt(m.logScroll, maxInt(0, len(lines)-viewH))
		end := minInt(len(lines), start+viewH)
		for _, ln := range lines[start:end] {
			rLines = append(rLines, renderLogLine(ln, maxW))
		}
		return rLines
	}

	if w >= 95 {
		leftW := 26
		rightW := w - BentoGap - leftW
		var sLines []string
		for i, id := range m.logStepList {
			sel := i == m.logStepIdx
			cm := "  "
			if sel {
				cm = m.theme.CyanBold.Render("▸ ")
			}
			lbl := "All steps"
			cnt := len(m.allLogs)
			if id != "" {
				lbl = id
				cnt = len(m.logsByStep[id])
			}
			row := cm + PadRightRunes(lbl, leftW-11, ascii) + m.theme.Subtle.Render(fmt.Sprintf("%4d", cnt))
			if sel && m.theme.Mode == ModeColor {
				row = m.theme.Selected.Render(PadRightStyled(row, leftW-4))
			}
			sLines = append(sLines, row)
		}
		lScroll := keepCursorVisible(m.logStepIdx, 0, viewH-1)
		lCard := RenderTitledCard("Step", "[ / ]", slicePlain(sLines, lScroll, viewH), leftW, viewH, m.theme.Border, m.theme.BorderFg, m.theme)

		meta := fmt.Sprintf("%d lines", len(lines))
		if m.query != "" {
			meta = fmt.Sprintf("%d matches for %q", len(m.logMatchIdx), m.query)
		}
		rCard := RenderTitledCard("Logs: "+stepLabel, meta, buildLogBody(rightW-4), rightW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Single-pane narrow logs
	title := fmt.Sprintf("◀ %s ▶", stepLabel)
	card := RenderTitledCard(title, fmt.Sprintf("%d lines", len(lines)), buildLogBody(w-4), w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderHelpOverlay(w, bodyH int) string {
	lines := []string{
		m.theme.LaneHdr.Render("GLOBAL NAVIGATION"),
		"  1–7 / Tab         Switch tabs (Overview, Changes, Attention, Steps, Logs, Apps, History)",
		"  ↑/↓ or j/k        Move cursor or scroll viewport",
		"  PgUp/PgDn, g/G    Page scroll or jump to top / bottom",
		"  Enter / Space     Inspect, expand drawer, toggle group, or select app",
		"  /                 Live filter (Changes, Steps, Logs, Apps); Esc clears",
		"  :                 Open fuzzy Command Palette (jump to doctor, diff, tabs, actions)",
		"",
		m.theme.LaneHdr.Render("INTERACTIVE ACTIONS"),
		"  a / A             Adopt selected app(s) via Homebrew Cask (Attention, Apps) / select all",
		"  u                 Quit, upgrade cached deferred cask & reopen (Attention tab)",
		"  p                 Pin Homebrew formula or ignore cask (Changes tab)",
		"  r / R             Retry step / retry all issues (Attention, Steps) or rescan Apps",
		"  d                 Toggle multi-run Changelog Diff (History tab)",
		"  o                 Open macOS Software Update (or Sparkle download URL)",
		"  l                 Jump directly to the selected step's logs",
		"  c / y             Copy full Markdown report / copy selected fix command",
		"  e                 Open full log file in $PAGER (less)",
		"  s / f             Sort / filter (Steps, Apps); [ / ] switch step (Logs); E toggle all (Changes)",
		"  q / Esc           Exit to compact 7-line Scrollback Receipt",
	}
	return padToHeight(RenderTitledCard("Unified macup Shell — Keyboard Shortcuts", "press ? or Esc to close", lines, w, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme), bodyH)
}

func (m ReportModel) renderBottomBar(w int) string {
	ascii := m.theme.IsASCII()
	if m.confirm.kind != confirmNone {
		return RenderShellFooter(m.theme, m.theme.YellowB.Render(ClipRunes(SanitizeText(m.confirm.prompt, ascii), w, ascii)), "", w)
	}
	if m.searching {
		return RenderShellFooter(m.theme, m.searchIn.View()+m.theme.Dim.Render("   (Enter apply · Esc clear)"), "", w)
	}
	if m.toastText != "" {
		sty := m.theme.ToastOK
		if m.toastWarn {
			sty = m.theme.ToastWarn
		}
		return RenderShellFooter(m.theme, sty.Render(ClipRunes(SanitizeText(m.toastText, ascii), w, ascii)), "", w)
	}

	var hints string
	switch m.activeTab {
	case tabOverview:
		hints = "1–7 tabs · ↑/↓ scroll · Enter inspect · c copy md · o Software Update · q receipt"
	case tabChanges:
		hints = "1–7 tabs · ↑/↓ nav · Enter toggle · E all · / filter · p pin · l logs · y copy · q receipt"
	case tabAttention:
		hints = "1–7 tabs · ↑/↓ nav · u upgrade · a adopt · r retry · o settings · l logs · y copy · q receipt"
	case tabSteps:
		hints = "1–7 tabs · ↑/↓ nav · Enter drawer · s sort · f filter · r retry · l logs · q receipt"
	case tabLogs:
		hints = "1–7 tabs · [/] step · ↑/↓ scroll · / search · n/N match · w wrap · e pager · q receipt"
	case tabApps:
		hints = "1–7 tabs · Space select · A all · a adopt · f filter · / search · R rescan · q receipt"
	case tabHistory:
		hints = "1–7 tabs · ↑/↓ nav · Enter open run · d changelog diff · q receipt"
	}
	right := m.theme.Cyan.Render("[:] palette") + "  " + m.theme.Subtle.Render("[?] help")
	left := m.theme.Subtle.Render(ClipRunes(SanitizeText(hints, ascii), maxInt(20, w-lipgloss.Width(right)-2), ascii))
	return RenderShellFooter(m.theme, left, right, w)
}

func sliceViewport(lines []string, scroll, height int, theme Theme) string {
	if len(lines) <= height {
		return padToHeight(strings.Join(lines, "\n"), height)
	}
	maxOff := len(lines) - height
	if scroll > maxOff {
		scroll = maxOff
	}
	if scroll < 0 {
		scroll = 0
	}
	vis := append([]string(nil), lines[scroll:scroll+height]...)
	if scroll < maxOff && len(vis) > 0 {
		vis[len(vis)-1] = theme.Subtle.Render(fmt.Sprintf("  ↓ %d more lines (scroll with ↑/↓ or press 2–5 for full tabs)", maxOff-scroll))
	}
	return strings.Join(vis, "\n")
}

func slicePlain(lines []string, scroll, height int) []string {
	if height <= 0 {
		return nil
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll > len(lines) {
		scroll = len(lines)
	}
	end := scroll + height
	if end > len(lines) {
		end = len(lines)
	}
	return lines[scroll:end]
}

func keepCursorVisible(cursor, currentScroll, maxRows int) int {
	if maxRows < 1 {
		return 0
	}
	if cursor < currentScroll {
		return cursor
	}
	if cursor >= currentScroll+maxRows {
		return cursor - maxRows + 1
	}
	return currentScroll
}

func padToHeight(s string, targetH int) string {
	n := strings.Count(s, "\n") + 1
	if n >= targetH {
		return s
	}
	return s + strings.Repeat("\n", targetH-n)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
