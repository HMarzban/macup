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
	// 1. Compact Masthead + Interactive Tab Strip (2 lines fixed, zero double-rule seam!)
	b.WriteString(m.renderTopBar(w))
	b.WriteString("\n")

	// 2. Exact body height so pinned bottom rule + footer sit cleanly on the bottom row!
	bodyH := m.bodyHeight()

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

	// 3. Pinned bottom rule + contextual footer / overlay hints / toast / confirm / search bar
	b.WriteString("\n")
	b.WriteString(m.renderBottomBar(w))
	return ShellMargin(b.String(), m.width)
}

func (m ReportModel) overviewLines(w, bodyH int) []string {
	ic := m.theme.Icons
	var blocks []string
	blocks = append(blocks, RenderKPIStripOnly(m.rec, m.digest, w, m.theme))

	// Cap Overview Attention card to top 4 items with explicit [3] triage jump cues.
	if attn := RenderAttentionCardEx(m.rec, m.digest, w, 2, 4, true, m.theme); attn != "" {
		blocks = append(blocks, attn)
	}

	chgMeta := "nothing to update"
	if m.digest.TotalChanges > 0 {
		chgMeta = pluralStr(m.digest.TotalChanges, "update", "updates") + " · [2]"
	}
	hlMeta := m.digest.HealthMap["Homebrew"]
	if hlMeta == "" && m.rec.DiskAfterKiB > 0 {
		hlMeta = formatGB(m.rec.DiskAfterKiB) + " free"
	}

	if w >= BPStandard && len(m.digest.HealthRows) > 0 {
		leftW := (w - BentoGap) * 58 / 100
		rightW := w - BentoGap - leftW
		lLines := BuildWhatChangedLinesEx(m.rec, m.digest, leftW-4, false, 6, true, m.theme)
		rLines := BuildHealthLines(m.digest, rightW-4, m.theme)
		h := maxInt(len(lLines), len(rLines))
		blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
			RenderTitledCard(IconPrefix(ic.TabChanges, "What changed"), chgMeta, lLines, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			strings.Repeat(" ", BentoGap),
			RenderTitledCard(IconPrefix(ic.KPIHealth, "Health"), hlMeta, rLines, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
		))
	} else {
		lLines := BuildWhatChangedLinesEx(m.rec, m.digest, w-4, false, 6, true, m.theme)
		blocks = append(blocks, RenderTitledCard(IconPrefix(ic.TabChanges, "What changed"), chgMeta, lLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		if len(m.digest.HealthRows) > 0 {
			rLines := BuildHealthLines(m.digest, w-4, m.theme)
			blocks = append(blocks, RenderTitledCard(IconPrefix(ic.KPIHealth, "Health"), hlMeta, rLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	if len(m.digest.RanByDur) > 0 {
		hasWF := len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0
		if w >= BPStandard && hasWF {
			leftW := (w - BentoGap) / 2
			rightW := w - BentoGap - leftW
			wf := BuildWaterfallLines(m.rec, leftW-4, "", m.theme)
			sl := BuildSlowestLines(m.rec, m.digest, rightW-4, false, m.theme)
			h := maxInt(len(wf), len(sl))
			blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
				RenderTitledCard(IconPrefix(ic.KPIDuration, "Timeline"), FormatDur(m.rec.DurationSec)+" wall", wf, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
				strings.Repeat(" ", BentoGap),
				RenderTitledCard(IconPrefix(ic.Clock, "Slowest steps"), FormatDur(m.digest.StepSumSec)+" work · [4]", sl, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			))
		} else {
			sl := BuildSlowestLines(m.rec, m.digest, w-4, false, m.theme)
			blocks = append(blocks, RenderTitledCard(IconPrefix(ic.Clock, "Slowest steps"), FormatDur(m.digest.StepSumSec)+" work · [4]", sl, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	rawJoined := strings.Join(blocks, "\n")
	rawLines := strings.Count(rawJoined, "\n") + 1
	sep := "\n"
	if len(blocks) > 1 && rawLines+(len(blocks)-1) <= bodyH {
		sep = "\n\n"
	}
	return strings.Split(strings.Join(blocks, sep), "\n")
}

func (m ReportModel) renderOverviewTab(w, bodyH int) string {
	allLines := m.overviewLines(w, bodyH)
	return sliceViewport(allLines, m.overScroll, bodyH, m.theme)
}

func (m ReportModel) renderChangesTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := w - 4
	viewH := bodyH - 2

	// Zero-updates view: viewport-sliced multi-column grid of Verified Current Versions!
	if m.digest.TotalChanges == 0 {
		var lines []string
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		lines = append(lines, gs.Render(g)+" "+m.theme.Green.Render("Every checked tool was already on its latest version."))
		lines = append(lines, "")
		if len(m.digest.AllCurrent) > 0 {
			lines = append(lines, m.theme.LaneHdr.Render(IconPrefix(ic.Shield, "VERIFIED CURRENT VERSIONS")))
			cols := 1
			if w >= BPWide {
				cols = 3
			} else if w >= BPStandard {
				cols = 2
			}
			colW := (iw - 2*(cols-1)) / cols
			nameW := colW * 58 / 100
			if nameW < 14 {
				nameW = 14
			}
			verW := maxInt(8, colW-nameW-2)
			for i := 0; i < len(m.digest.AllCurrent); i += cols {
				var rowParts []string
				for c := 0; c < cols && i+c < len(m.digest.AllCurrent); c++ {
					cur := m.digest.AllCurrent[i+c]
					cell := m.theme.Bold.Render(PadRightRunes(IconPrefix(ic.Group(cur.Name), cur.Name), nameW, ascii)) +
						"  " + m.theme.Dim.Render(PadRightRunes(SanitizeText(cur.Version, ascii), verW, ascii))
					rowParts = append(rowParts, PadRightStyled(cell, colW))
				}
				lines = append(lines, strings.Join(rowParts, "  "))
			}
		}
		maxOff := maxInt(0, len(lines)-viewH)
		scroll := minInt(m.chgScroll, maxOff)
		card := RenderTitledCard(IconPrefix(ic.TabChanges, "Changes & Verified Versions"), fmt.Sprintf("0 updates · %d verified", len(m.digest.AllCurrent)), slicePlain(lines, scroll, viewH), w, viewH, m.theme.Border, m.theme.BorderFg, m.theme)
		return padToHeight(card, bodyH)
	}

	var lines []string
	for i, r := range m.chgRows {
		sel := i == m.chgCursor
		var core string
		if r.isGroup {
			tri := ic.Expanded
			if m.chgCollapsed[r.group] && m.query == "" {
				tri = ic.Collapsed
			}
			grpLbl := IconPrefix(ic.Group(r.group), r.group)
			core = m.theme.CyanBold.Render(tri) + " " + m.theme.CardTitle.Render(grpLbl) + " " + m.theme.Dim.Render(fmt.Sprintf("(%d)", r.count))
		} else {
			tag := ""
			if r.stepID != "" {
				tag = m.theme.Subtle.Render(r.stepID)
			}
			majorTag := ""
			if r.change.MajorBump {
				if ascii {
					majorTag = " [MAJOR]"
				} else {
					majorTag = " " + m.theme.RenderPill("MAJOR", m.theme.PillWarn)
				}
			}
			availDisp := iw - 6 - lipgloss.Width(majorTag) - lipgloss.Width(tag)
			if availDisp < 18 {
				availDisp = 18
			}
			disp := ColorizeArrows(ClipRunes(r.change.Display, availDisp, ascii), m.theme, lipgloss.NewStyle())
			leftPart := "  " + disp + majorTag
			if tag != "" {
				core = FitLineLeftRight(leftPart, tag, iw-2)
			} else {
				core = leftPart
			}
		}
		if sel {
			lines = append(lines, m.theme.RenderHighlightRow(iw, true, core))
		} else {
			lines = append(lines, "  "+core)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, m.theme.Dim.Render("No changes match '"+m.query+"'. Press Esc to clear."))
	}

	scroll := keepCursorVisible(m.chgCursor, m.chgScroll, maxInt(1, viewH-1))
	vis := slicePlain(lines, scroll, viewH)
	meta := fmt.Sprintf("%d updates", m.digest.TotalChanges)
	if m.query != "" {
		meta = fmt.Sprintf("%s %q · %d rows", IconPrefix(ic.Search, "filter:"), m.query, len(m.chgRows))
	}
	card := RenderTitledCard(IconPrefix(ic.TabChanges, "Changes"), meta, vis, w, viewH, m.theme.Border, m.theme.BorderFg, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderAttentionTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	items := m.digest.AttentionItems
	viewH := bodyH - 2
	if len(items) == 0 {
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		body := []string{
			"",
			"  " + gs.Render(g) + " " + m.theme.GreenBold.Render("Nothing needs attention — your Mac is spotless."),
			"",
			"  " + m.theme.Dim.Render("Run 'macup audit' anytime to check for unmanaged /Applications apps."),
		}
		return padToHeight(RenderTitledCard(IconPrefix(ic.TabAttention, "Attention queue"), "0 issues", body, w, viewH, m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	cur := m.attnCursor
	if cur >= len(items) {
		cur = len(items) - 1
	}

	itemGlyph := func(it AttentionItem) (string, lipgloss.Style) {
		if it.Resolved {
			return m.theme.StatusGlyph(state.StatusOK)
		}
		switch it.Kind {
		case AttnFail:
			return ic.StatusFail, m.theme.RedBold
		case AttnDeferred:
			return ic.StatusDeferred, m.theme.YellowB
		case AttnMacOS:
			return firstIcon(ic.Apple, ic.StatusWarn), m.theme.YellowB
		case AttnSparkle:
			return firstIcon(ic.TabApps, ic.StatusWarn), m.theme.CyanBold
		default:
			return m.theme.StatusGlyph(it.Severity)
		}
	}

	// Master-Detail split on Standard+ screens (>= 94 cols)
	if w >= BPStandard {
		leftW := (w - BentoGap) * 56 / 100
		rightW := w - BentoGap - leftW
		lInner := leftW - 4
		rInner := rightW - 4

		var leftLines []string
		for i, it := range items {
			sel := i == cur
			glyph, gSty := itemGlyph(it)
			title := ClipRunes(SanitizeText(it.Title, ascii), lInner-6, ascii)
			tSty := lipgloss.NewStyle()
			if it.Resolved {
				tSty = m.theme.Dim
			} else if it.Kind == AttnSparkle || it.Kind == AttnDeferred {
				title = ColorizeArrows(title, m.theme, m.theme.Bold)
			}
			var core string
			if (it.Kind == AttnSparkle || it.Kind == AttnDeferred) && !it.Resolved {
				core = gSty.Render(glyph) + " " + title
			} else {
				core = gSty.Render(glyph) + " " + tSty.Render(title)
			}
			if sel {
				leftLines = append(leftLines, m.theme.RenderHighlightRow(lInner, true, core))
			} else {
				leftLines = append(leftLines, "  "+core)
			}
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
		rightLines = append(rightLines, "", m.theme.Label.Render("QUICK ACTIONS  (Enter runs primary)"))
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
		} else if selItem.Kind == AttnSparkle && selItem.DownloadURL != "" {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[o]")+" Open Sparkle release download")
		}
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[y]")+" Copy fix command to clipboard")
		}
		if selItem.StepID != "" {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[l]")+" Inspect step logs")
		}

		// Left Queue has keyboard focus -> BorderFocus; Right Details shows severity tint or quiet border.
		rBdrSty, rBdrCol := m.theme.Border, m.theme.BorderFg
		if !selItem.Resolved {
			if selItem.Severity == state.StatusFail {
				rBdrSty, rBdrCol = m.theme.BorderDanger, m.theme.BorderDangC
			} else {
				rBdrSty, rBdrCol = m.theme.BorderWarn, m.theme.BorderWarnC
			}
		}
		leftVis := slicePlain(leftLines, keepCursorVisible(cur, m.attnScroll, maxInt(1, viewH-1)), viewH)
		lCard := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention queue"), fmt.Sprintf("%d open", m.digest.UnresolvedAttn), leftVis, leftW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		rCard := RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, viewH), rightW, viewH, rBdrSty, rBdrCol, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Narrow single-column accordion with cursor-tracked scrolling!
	var lines []string
	curLineIdx := 0
	iw := w - 4
	for i, it := range items {
		sel := i == cur
		if sel {
			curLineIdx = len(lines)
		}
		g, gs := itemGlyph(it)
		core := gs.Render(g) + " " + ClipRunes(SanitizeText(it.Title, ascii), iw-6, ascii)
		if sel {
			lines = append(lines, m.theme.RenderHighlightRow(iw, true, core))
			for _, dl := range wrapText(it.Detail, iw-6, ascii) {
				lines = append(lines, "    "+m.theme.Dim.Render(dl))
			}
			for _, f := range it.FixCommands {
				lines = append(lines, "    "+m.theme.Cyan.Render(ClipRunes(SanitizeText(f, ascii), iw-6, ascii)))
			}
		} else {
			lines = append(lines, "  "+core)
		}
	}
	scroll := keepCursorVisible(curLineIdx, m.attnScroll, maxInt(1, viewH-2))
	card := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention"), fmt.Sprintf("%d open", m.digest.UnresolvedAttn), slicePlain(lines, scroll, viewH), w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderStepsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	steps := m.filteredSteps()
	cur := m.stepCursor
	if cur >= len(steps) && len(steps) > 0 {
		cur = len(steps) - 1
	}
	selID := ""
	if cur >= 0 && cur < len(steps) {
		selID = steps[cur].ID
	}

	var blocks []string
	wfH := 0
	if len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0 && bodyH >= 16 {
		wfLines := BuildWaterfallLines(m.rec, w-4, selID, m.theme)
		wfCard := RenderTitledCard(IconPrefix(ic.KPIDuration, "Execution waterfall"), FormatDur(m.rec.DurationSec)+" wall", wfLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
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
	if w >= BPWide {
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
		var prefixCol string
		if ascii {
			prefixCol = m.theme.Dim.Render(fmt.Sprintf("%02d", s.Index))
		} else {
			prefixCol = m.theme.Subtle.Render(PadRightRunes(ic.Step(s.ID, s.Lane), 2, false))
		}
		core := fmt.Sprintf("%s %s %s %s%s %s",
			gs.Render(g),
			prefixCol,
			m.theme.Bold.Render(PadRightRunes(s.ShortName, 19, ascii)),
			ColorizeArrows(PadRightRunes(SanitizeText(s.Summary, ascii), sumW, ascii), m.theme, sumSty),
			miniWF,
			m.theme.Dim.Render(fmt.Sprintf("%6s", durTxt)),
		)
		if sel {
			lines = append(lines, m.theme.RenderHighlightRow(iw, true, core))
		} else {
			lines = append(lines, "  "+core)
		}

		if m.stepExpanded[s.ID] {
			if len(s.Changes) > 0 {
				lines = append(lines, "      "+m.theme.Green.Render(fmt.Sprintf("changes: %d", len(s.Changes))))
			}
			for _, p := range s.Problems {
				pg, ps := m.theme.StatusGlyph(p.Severity)
				lines = append(lines, "      "+ps.Render(pg+" "+ClipRunes(SanitizeText(p.Message, ascii), iw-10, ascii)))
			}
			for _, det := range s.Details {
				lines = append(lines, "      "+m.theme.Dim.Render(ClipRunes(SanitizeText(det, ascii), iw-10, ascii)))
			}
		}
	}
	if len(lines) == 0 {
		msg := "No steps match the current filter."
		if m.query != "" {
			msg = fmt.Sprintf("No steps match %q. Press Esc to clear.", m.query)
		}
		lines = append(lines, m.theme.Dim.Render(msg))
	}

	scroll := keepCursorVisible(curRowLine, m.stepScroll, maxInt(1, listH-1))
	meta := fmt.Sprintf("sort:%s · filter:%s", m.stepSort.label(), m.stepFilter.label())
	if m.query != "" {
		meta += fmt.Sprintf(" · %s %q", ic.Search, m.query)
	}
	listCard := RenderTitledCard(IconPrefix(ic.TabSteps, "Steps"), meta, slicePlain(lines, scroll, listH), w, listH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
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
	ic := m.theme.Icons
	lines := m.currentLogLines()
	stepID := m.logStepList[m.logStepIdx]

	stepMetaByID := make(map[string]state.StepRecord, len(m.rec.Steps))
	for _, st := range m.rec.Steps {
		stepMetaByID[st.ID] = st
	}
	stepLabel := "All steps"
	if stepID != "" {
		if st, ok := stepMetaByID[stepID]; ok && st.ShortName != "" {
			stepLabel = st.ShortName
		} else {
			stepLabel = stepID
		}
	}

	styleLogLine := func(clean string) string {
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
		if len(lines) == 0 {
			return []string{m.theme.Dim.Render("(no log output recorded for " + stepLabel + ")")}
		}
		start := minInt(m.logScroll, maxInt(0, len(lines)-viewH))
		if start < 0 {
			start = 0
		}
		rLines := make([]string, 0, viewH)
		for i := start; i < len(lines) && len(rLines) < viewH; i++ {
			clean := SanitizeText(lines[i], ascii)
			if m.logWrap && maxW > 12 {
				for _, seg := range wrapText(clean, maxW, ascii) {
					if len(rLines) >= viewH {
						break
					}
					rLines = append(rLines, styleLogLine(seg))
				}
			} else {
				rLines = append(rLines, styleLogLine(ClipRunes(clean, maxW, ascii)))
			}
		}
		return rLines
	}

	if w >= BPStandard {
		leftW := 30
		rightW := w - BentoGap - leftW
		lInner := leftW - 4
		var sLines []string
		for i, id := range m.logStepList {
			sel := i == m.logStepIdx
			lbl := "All steps"
			cnt := len(m.allLogs)
			prefix := m.theme.Subtle.Render(firstIcon(ic.TabLogs, " ")) + " "
			if id != "" {
				cnt = len(m.logsByStep[id])
				if st, ok := stepMetaByID[id]; ok {
					g, gs := m.theme.StatusGlyph(st.Status)
					stepIc := ic.Step(st.ID, st.Lane)
					if stepIc != "" {
						prefix = gs.Render(g) + " " + m.theme.Subtle.Render(stepIc) + " "
					} else {
						prefix = gs.Render(g) + " "
					}
					lbl = st.ShortName
				} else {
					lbl = id
				}
			}
			cntStr := m.theme.Subtle.Render(fmt.Sprintf("%4d", cnt))
			lblW := maxInt(8, lInner-2-lipgloss.Width(prefix)-lipgloss.Width(cntStr)-1)
			core := prefix + PadRightRunes(SanitizeText(lbl, ascii), lblW, ascii) + " " + cntStr
			if sel {
				sLines = append(sLines, m.theme.RenderHighlightRow(lInner, true, core))
			} else {
				sLines = append(sLines, "  "+core)
			}
		}
		lScroll := keepCursorVisible(m.logStepIdx, 0, maxInt(1, viewH-1))
		lCard := RenderTitledCard("Step", "[ / ]", slicePlain(sLines, lScroll, viewH), leftW, viewH, m.theme.Border, m.theme.BorderFg, m.theme)

		meta := fmt.Sprintf("%d lines", len(lines))
		if m.logWrap {
			meta += " · wrap"
		}
		if m.query != "" {
			meta = fmt.Sprintf("%s %d matches for %q", ic.Search, len(m.logMatchIdx), m.query)
		}
		rCard := RenderTitledCard(IconPrefix(ic.TabLogs, "Logs: "+stepLabel), meta, buildLogBody(rightW-4), rightW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Single-pane narrow logs (clear [ / ] step indicator instead of misleading arrows)
	title := IconPrefix(ic.TabLogs, stepLabel+"  ([ / ] step)")
	meta := fmt.Sprintf("%d lines", len(lines))
	if m.query != "" {
		meta = fmt.Sprintf("%s %d matches", ic.Search, len(m.logMatchIdx))
	}
	card := RenderTitledCard(title, meta, buildLogBody(w-4), w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}
