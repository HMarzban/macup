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
	// 1. Unified 3-row Top Chrome (Masthead + Tab Menu + Connected Underline Rail) + 1 breathing row!
	b.WriteString(m.renderTopBar(w))
	b.WriteString("\n\n")

	// 2. Exact body height so pinned bottom rule + footer sit cleanly on the bottom row!
	bodyH := m.bodyHeight()

	if m.showArcade {
		b.WriteString(m.arcade.Render(w, bodyH, m.theme))
	} else if m.showSettings {
		b.WriteString(m.settingsMod.RenderOverlay(w, bodyH))
	} else if m.showPalette {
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

	// 3. Breathing row + pinned bottom rule + contextual keycap footer
	b.WriteString("\n\n")
	b.WriteString(m.renderBottomBar(w))
	return ShellMargin(b.String(), m.width)
}

func (m ReportModel) renderInHeaderSearch(matchCount int, singular, plural string) string {
	ic := m.theme.Icons
	ascii := m.theme.IsASCII()
	matchTxt := fmt.Sprintf("%d %s", matchCount, pluralWord(matchCount, singular, plural))
	if m.theme.Mode != ModeColor {
		return fmt.Sprintf("%s %s (%s | Esc clear)", IconPrefix(ic.Search, "Filter:"), m.searchIn.View(), matchTxt)
	}
	sep := m.theme.Subtle.Render(SanitizeText("  ·  ", ascii))
	return m.theme.CyanBold.Render(IconPrefix(ic.Search, "Filter:")) + " " + m.searchIn.View() +
		sep + m.theme.Dim.Render(matchTxt) + "  " + m.theme.RenderKeyHint("Esc", "clear", false)
}

func (m ReportModel) overviewLines(w, bodyH int) []string {
	ic := m.theme.Icons
	ascii := m.theme.IsASCII()
	var blocks []string
	blocks = append(blocks, RenderKPIStripOnly(m.rec, m.digest, w, m.theme))

	allClean := m.digest.TotalChanges == 0 && m.digest.UnresolvedAttn == 0 && len(m.rec.Failures) == 0 && !m.rec.DryRun

	// Cap Overview Attention card to top 4 items; when spotless & 0 changes, show rich emerald All-Clean banner!
	if attn := RenderAttentionCardEx(m.rec, m.digest, w, 2, 4, true, m.theme); attn != "" {
		blocks = append(blocks, attn)
	} else if allClean {
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		var metaBits []string
		if hb := m.digest.HealthMap["Homebrew"]; hb != "" {
			metaBits = append(metaBits, hb)
		} else {
			metaBits = append(metaBits, "0 outdated")
		}
		if m.rec.DiskAfterKiB > 0 {
			metaBits = append(metaBits, formatGB(m.rec.DiskAfterKiB)+" free")
		}
		if len(m.digest.AllCurrent) > 0 {
			metaBits = append(metaBits, fmt.Sprintf("%d verified", len(m.digest.AllCurrent)))
		}
		if m.actions.ScheduleHint != "" {
			metaBits = append(metaBits, m.actions.ScheduleHint)
		}
		sep := m.theme.Subtle.Render(SanitizeText("  ·  ", ascii))
		leftMsg := gs.Render(g) + "  " + m.theme.GreenBold.Render("All systems current")
		rightMsg := m.theme.Dim.Render(SanitizeText(strings.Join(metaBits, "  ·  "), ascii))
		iw := CardInnerWidth(w, m.theme)
		var line string
		if lipgloss.Width(leftMsg)+lipgloss.Width(rightMsg)+3 <= iw {
			line = FitLineLeftRight(leftMsg, rightMsg, iw)
		} else {
			line = TruncateStyled(leftMsg+sep+rightMsg, iw, ascii)
		}
		blocks = append(blocks, RenderTitledCard("", "", []string{line}, w, 1, m.theme.BorderOK, m.theme.BorderOKC, m.theme))
	}

	chgMeta := "nothing to update"
	if m.digest.TotalChanges > 0 {
		if m.theme.Mode == ModeColor {
			chgMeta = m.theme.Dim.Render(pluralStr(m.digest.TotalChanges, "update", "updates")) + "  " + m.theme.Cyan.Render("[2]")
		} else {
			chgMeta = pluralStr(m.digest.TotalChanges, "update", "updates") + " · [2]"
		}
	}
	hlMeta := m.digest.HealthMap["Homebrew"]
	if hlMeta == "" && m.rec.DiskAfterKiB > 0 {
		hlMeta = formatGB(m.rec.DiskAfterKiB) + " free"
	} else if m.theme.Mode == ModeColor && strings.HasPrefix(hlMeta, "0 ") {
		hlMeta = m.theme.RenderPill(hlMeta, m.theme.PillSoftOK)
	}

	if allClean {
		// Hide empty "What changed" table when 0 updates & 0 issues; show clean full-width System health!
		if len(m.digest.HealthRows) > 0 {
			rLines := BuildHealthLines(m.digest, CardInnerWidth(w, m.theme), m.theme)
			blocks = append(blocks, RenderTitledCard(IconPrefix(ic.KPIHealth, "System health"), hlMeta, rLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	} else if w >= BPStandard && len(m.digest.HealthRows) > 0 {
		leftW := (w - BentoGap) * 56 / 100
		rightW := w - BentoGap - leftW
		lLines := BuildWhatChangedLinesEx(m.rec, m.digest, CardInnerWidth(leftW, m.theme), false, 6, true, m.theme)
		rLines := BuildHealthLines(m.digest, CardInnerWidth(rightW, m.theme), m.theme)
		h := maxInt(len(lLines), len(rLines))
		blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
			RenderTitledCard(IconPrefix(ic.TabChanges, "What changed"), chgMeta, lLines, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			strings.Repeat(" ", BentoGap),
			RenderTitledCard(IconPrefix(ic.KPIHealth, "System health"), hlMeta, rLines, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
		))
	} else {
		lLines := BuildWhatChangedLinesEx(m.rec, m.digest, CardInnerWidth(w, m.theme), false, 6, true, m.theme)
		blocks = append(blocks, RenderTitledCard(IconPrefix(ic.TabChanges, "What changed"), chgMeta, lLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		if len(m.digest.HealthRows) > 0 {
			rLines := BuildHealthLines(m.digest, CardInnerWidth(w, m.theme), m.theme)
			blocks = append(blocks, RenderTitledCard(IconPrefix(ic.KPIHealth, "System health"), hlMeta, rLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	if len(m.digest.RanByDur) > 0 {
		hasWF := len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0
		slMeta := FormatDur(m.digest.StepSumSec) + " work · [4]"
		if m.theme.Mode == ModeColor {
			slMeta = m.theme.Dim.Render(FormatDur(m.digest.StepSumSec)+" work") + "  " + m.theme.Cyan.Render("[4]")
		}
		if w >= BPStandard && hasWF {
			leftW := (w - BentoGap) / 2
			rightW := w - BentoGap - leftW
			wf := BuildWaterfallLines(m.rec, CardInnerWidth(leftW, m.theme), "", m.theme)
			sl := BuildSlowestLines(m.rec, m.digest, CardInnerWidth(rightW, m.theme), false, m.theme)
			h := maxInt(len(wf), len(sl))
			blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
				RenderTitledCard(IconPrefix(ic.KPIDuration, "Timeline"), FormatDur(m.rec.DurationSec)+" wall", wf, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
				strings.Repeat(" ", BentoGap),
				RenderTitledCard(IconPrefix(ic.Clock, "Slowest steps"), slMeta, sl, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			))
		} else {
			sl := BuildSlowestLines(m.rec, m.digest, CardInnerWidth(w, m.theme), false, m.theme)
			blocks = append(blocks, RenderTitledCard(IconPrefix(ic.Clock, "Slowest steps"), slMeta, sl, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	// Tight rounded Bento seam between cards (0 blank rows), preserving full breathing gap below menu rail!
	return strings.Split(strings.Join(blocks, "\n"), "\n")
}

func (m ReportModel) renderOverviewTab(w, bodyH int) string {
	allLines := m.overviewLines(w, bodyH)
	return sliceViewport(allLines, m.overScroll, bodyH, m.theme)
}

func (m ReportModel) renderChangesTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))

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
					majorTag = " " + m.theme.RenderPill("MAJOR", m.theme.PillSoftDanger)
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
	chgMatchN := 0
	for _, r := range m.chgRows {
		if !r.isGroup {
			chgMatchN++
		}
	}
	bdrS, bdrC := m.theme.Border, m.theme.BorderFg
	if m.searching {
		meta = m.renderInHeaderSearch(chgMatchN, "match", "matches")
		bdrS, bdrC = m.theme.BorderFocus, m.theme.BorderFocusC
	} else if m.query != "" {
		meta = fmt.Sprintf("%s %q · %d %s", IconPrefix(ic.Search, "filter:"), m.query, chgMatchN, pluralWord(chgMatchN, "match", "matches"))
	}
	card := RenderTitledCard(IconPrefix(ic.TabChanges, "Changes"), meta, vis, w, viewH, bdrS, bdrC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderAttentionTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	items := m.digest.AttentionItems
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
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
		leftW := (w - BentoGap) * 55 / 100
		rightW := w - BentoGap - leftW
		lInner := CardInnerWidth(leftW, m.theme)
		rInner := CardInnerWidth(rightW, m.theme)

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
				core = gSty.Render(glyph) + "  " + title
			} else {
				core = gSty.Render(glyph) + "  " + tSty.Render(title)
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
		stepLine := m.theme.Dim.Render("Step: " + fallbackStr(selItem.StepName, "system"))
		if selItem.Kind == AttnDeferred && strings.Contains(strings.ToLower(selItem.Detail), "cache") && m.theme.Mode == ModeColor {
			stepLine += m.theme.Subtle.Render("   ·   ") + m.theme.RenderPill("cached", m.theme.PillSoftOK)
		}
		rightLines = append(rightLines, stepLine)
		rightLines = append(rightLines, "")
		rightLines = append(rightLines, wrapText(selItem.Detail, rInner, ascii)...)
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "", m.theme.Subtle.Render("FIX COMMAND"))
			for _, f := range selItem.FixCommands {
				for _, fln := range wrapText(f, rInner-4, ascii) {
					rightLines = append(rightLines, "  "+m.theme.Cyan.Render("$ "+fln))
				}
			}
		}
		rightLines = append(rightLines, "", m.theme.Subtle.Render("QUICK ACTIONS  ")+m.theme.Dim.Render("(Enter runs primary)"))
		if selItem.Kind == AttnDeferred && selItem.HomebrewCask != "" && !selItem.Resolved {
			if selItem.AppName != "" {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Quit "+selItem.AppName+", upgrade cached cask & reopen", true))
			} else {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Upgrade cached '"+selItem.HomebrewCask+"' now", true))
			}
		}
		if selItem.Kind == AttnSparkle && selItem.HomebrewCask != "" && !selItem.Resolved {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("a", "Adopt / upgrade via Homebrew Cask", true))
		}
		if selItem.StepID != "" && selItem.Kind != AttnMacOS && m.actions.BuildRetryExec != nil {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("r", "Retry step '"+selItem.StepID+"' now", false))
		}
		if selItem.Kind == AttnMacOS {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open macOS Software Update", true))
		} else if selItem.Kind == AttnSparkle && selItem.DownloadURL != "" {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open Sparkle release download", false))
		}
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("y", "Copy fix command to clipboard", false))
		}
		if selItem.StepID != "" {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("l", "Inspect step logs", false))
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
		qMeta := fmt.Sprintf("%d open", m.digest.UnresolvedAttn)
		if m.theme.Mode == ModeColor && m.digest.UnresolvedAttn > 0 {
			qMeta = m.theme.RenderPill(qMeta, m.theme.PillSoftWarn)
		}
		lCard := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention queue"), qMeta, leftVis, leftW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		rCard := RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, viewH), rightW, viewH, rBdrSty, rBdrCol, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Narrow single-column accordion with cursor-tracked scrolling!
	var lines []string
	curLineIdx := 0
	iw := CardInnerWidth(w, m.theme)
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
	if len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0 && bodyH >= 18 {
		wfLines := BuildWaterfallLines(m.rec, CardInnerWidth(w, m.theme), selID, m.theme)
		wfCard := RenderTitledCard(IconPrefix(ic.KPIDuration, "Execution waterfall"), FormatDur(m.rec.DurationSec)+" wall", wfLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
		blocks = append(blocks, wfCard)
		wfH = strings.Count(wfCard, "\n") + 1
	}

	listH := bodyH - wfH - CardChromeRows(m.theme)
	if listH < 5 {
		listH = 5
	}
	iw := CardInnerWidth(w, m.theme)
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
	if m.searching {
		meta = m.renderInHeaderSearch(len(steps), "step", "steps")
	} else if m.query != "" {
		meta += fmt.Sprintf(" · %s %q (%d)", ic.Search, m.query, len(steps))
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

	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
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
					rLines = append(rLines, ColorizeLogLine(seg, 0, m.query, m.theme))
				}
			} else {
				rLines = append(rLines, ColorizeLogLine(clean, maxW, m.query, m.theme))
			}
		}
		return rLines
	}

	if w >= BPStandard {
		leftW := 32
		rightW := w - BentoGap - leftW
		lInner := CardInnerWidth(leftW, m.theme)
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
		if m.searching {
			meta = m.renderInHeaderSearch(len(m.logMatchIdx), "match", "matches")
		} else if m.query != "" {
			meta = fmt.Sprintf("%s %d matches for %q", ic.Search, len(m.logMatchIdx), m.query)
		}
		rCard := RenderTitledCard(IconPrefix(ic.TabLogs, "Logs: "+stepLabel), meta, buildLogBody(CardInnerWidth(rightW, m.theme)), rightW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Single-pane narrow logs (clear [ / ] step indicator instead of misleading arrows)
	title := IconPrefix(ic.TabLogs, stepLabel+"  ([ / ] step)")
	meta := fmt.Sprintf("%d lines", len(lines))
	if m.searching {
		meta = m.renderInHeaderSearch(len(m.logMatchIdx), "match", "matches")
	} else if m.query != "" {
		meta = fmt.Sprintf("%s %d matches", ic.Search, len(m.logMatchIdx))
	}
	card := RenderTitledCard(title, meta, buildLogBody(CardInnerWidth(w, m.theme)), w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}
