package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

func (m ReportModel) renderActiveTabBody(w, bodyH int) string {
	switch m.activeTab {
	case tabOverview:
		return m.renderOverviewTab(w, bodyH)
	case tabChanges:
		return m.renderChangesTab(w, bodyH)
	case tabAttention:
		return m.renderAttentionTab(w, bodyH)
	case tabSteps:
		return m.renderStepsTab(w, bodyH)
	case tabLogs:
		return m.renderLogsTab(w, bodyH)
	case tabApps:
		return m.renderAppsTab(w, bodyH)
	case tabHistory:
		return m.renderHistoryTab(w, bodyH)
	default:
		return m.renderOverviewTab(w, bodyH)
	}
}

func (m ReportModel) View() string {
	if m.quitting {
		return ""
	}
	w := ShellWidth(m.width)
	bodyH := m.bodyHeight()
	ascii := m.theme.IsASCII()

	topBar := m.renderTopBar(w)
	body := m.renderActiveTabBody(w, bodyH)

	// Layer 1: Base overlays float over a dimmed topBar + active tab body while bottomBar stays LIVE.
	if m.overlay != overlayNone {
		if ovBody, ok := m.renderActiveOverlay(w, bodyH); ok {
			topBar = DimBackdrop(topBar, m.theme.BackdropDim, ascii)
			body, _ = compositeOverlayInBody(body, ovBody, w, bodyH, m.theme.BackdropDim, ascii)
		}
	}

	bottomBar := m.renderBaseBottomBar(w)
	frame := topBar + "\n\n" + body + "\n\n" + bottomBar

	// Layer 2: Foreground modalTask or floating modalPrompt dims the entire Layer 0+1 frame with BackdropDeep.
	if m.taskModal != nil {
		totalH := strings.Count(frame, "\n") + 1
		fg, hits := RenderTaskModal(m.taskModal, m.theme, w, totalH)
		frame, _ = compositeModalWithHits(frame, fg, hits, w, totalH, m.theme.BackdropDeep, ascii)
	} else if m.confirm.kind != confirmNone {
		totalH := strings.Count(frame, "\n") + 1
		fg, hits := RenderPromptModal(m.promptState(), m.theme, w)
		frame, _ = compositeModalWithHits(frame, fg, hits, w, totalH, m.theme.BackdropDeep, ascii)
	}

	return ShellMargin(frame, m.width)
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
	if m.digest.Stop != nil {
		// What a stop left behind is the answer, so it goes where the tiles go.
		blocks = append(blocks, renderStopCard(m.digest, w, m.theme))
	} else if m.height < shortTerminalRows {
		blocks = append(blocks, renderKPILine(m.rec, m.digest, w, m.theme))
	} else {
		blocks = append(blocks, RenderKPIStripOnly(m.rec, m.digest, w, m.theme))
	}

	allClean := !m.rec.DryRun && m.rec.SelectedSteps == m.rec.TotalSteps &&
		m.digest.VerdictStatus == state.StatusOK && len(m.digest.Groups) == 0 && m.digest.SnoozedAttn == 0 &&
		(len(m.digest.AllCurrent) > 0 || m.digest.HealthMap["Homebrew"] == "0 outdated")

	// Compact 3-row Overview Autopilot Pulse (0 rows when off & manual; merged into All-Clean banner when spotless!).
	pulse := ""
	if !allClean {
		pulse = RenderAutopilotPulseStrip(m.rec, m.autopilotSnap, m.batchReadyCount(), w, m.theme)
	}
	if pulse != "" && m.height >= shortTerminalRows {
		blocks = append(blocks, pulse)
	}

	if attn := RenderAttentionCardEx(m.rec, m.digest, w, 2, 3, true, m.theme, m.actions.StartTask != nil); attn != "" {
		blocks = append(blocks, attn)
	} else if allClean {
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		var metaBits []string
		if hb := m.digest.HealthMap["Homebrew"]; hb != "" {
			metaBits = append(metaBits, hb)
		}
		if m.rec.DiskAfterKiB > 0 {
			metaBits = append(metaBits, formatGB(m.rec.DiskAfterKiB)+" free")
		}
		if len(m.digest.AllCurrent) > 0 {
			metaBits = append(metaBits, fmt.Sprintf("%d verified", len(m.digest.AllCurrent)))
		}
		if m.digest.TotalRetries > 0 {
			metaBits = append(metaBits, fmt.Sprintf("recovered (%s)", pluralStr(m.digest.TotalRetries, "retry", "retries")))
		}
		if m.autopilotSnap != nil && (m.autopilotSnap.Installed || m.autopilotSnap.Mode != "off") {
			apTxt := "autopilot " + m.autopilotSnap.Mode
			if !m.autopilotSnap.Installed {
				apTxt = "autopilot not set up"
			}
			if m.autopilotSnap.Paused {
				apTxt = "autopilot paused"
			}
			metaBits = append(metaBits, apTxt)
		} else if m.actions.ScheduleHint != "" {
			metaBits = append(metaBits, m.actions.ScheduleHint)
		}
		sep := m.theme.Subtle.Render(SanitizeText("  ·  ", ascii))
		leftMsg := gs.Render(g) + "  " + m.theme.GreenBold.Render("All systems current")
		rightMsg := m.theme.Dim.Render(SanitizeText(strings.Join(metaBits, "  ·  "), ascii))
		if m.autopilotSnap != nil && w >= BPNarrow {
			rightMsg += "  " + m.theme.RenderKeyHint("P", "autopilot", false)
		}
		iw := CardInnerWidth(w, m.theme)
		var line string
		if lipgloss.Width(leftMsg)+lipgloss.Width(rightMsg)+3 <= iw {
			line = FitLineLeftRight(leftMsg, rightMsg, iw)
		} else {
			line = TruncateStyled(leftMsg+sep+rightMsg, iw, ascii)
		}
		blocks = append(blocks, RenderTitledCard("", "", []string{line}, w, 1, m.theme.BorderOK, m.theme.BorderOKC, m.theme))
	}

	if pulse != "" && m.height < shortTerminalRows {
		blocks = append(blocks, pulse) // after the items, not above them
	}

	chgMeta := "0 applied"
	if m.digest.Check != nil {
		chgMeta = "[2]"
	}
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
		if len(m.digest.HealthRows) > 0 {
			rLines := BuildHealthLines(m.digest, CardInnerWidth(w, m.theme), m.theme)
			blocks = append(blocks, RenderTitledCard(IconPrefix(ic.KPIHealth, "System health"), hlMeta, rLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	} else if m.digest.Stop != nil {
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
			RenderTitledCard(IconPrefix(ic.TabChanges, m.digest.changesCardTitle()), chgMeta, lLines, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			strings.Repeat(" ", BentoGap),
			RenderTitledCard(IconPrefix(ic.KPIHealth, "System health"), hlMeta, rLines, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
		))
	} else {
		lLines := BuildWhatChangedLinesEx(m.rec, m.digest, CardInnerWidth(w, m.theme), false, 6, true, m.theme)
		blocks = append(blocks, RenderTitledCard(IconPrefix(ic.TabChanges, m.digest.changesCardTitle()), chgMeta, lLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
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

	return strings.Split(strings.Join(blocks, "\n"), "\n")
}

func (m ReportModel) renderOverviewTab(w, bodyH int) string {
	allLines := m.overviewLines(w, bodyH)
	return sliceViewport(allLines, m.overScroll, bodyH, m.theme)
}

func changesZeroCols(w int) int {
	if w >= BPWide {
		return 3
	}
	if w >= BPStandard {
		return 2
	}
	return 1
}

func (m ReportModel) changesListViewH(bodyH int) int {
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
	if viewH >= 6 && len(m.chgRows) > 0 {
		return viewH - 2
	}
	return viewH
}

// changesZeroLines is the Changes tab of a run that applied nothing. Drawing
// and scrolling both use it, so the list can be scrolled to its end.
func (m ReportModel) changesZeroLines(w int) ([]string, string) {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	lines := []string{m.theme.Dim.Render(emptyChangesText(m.rec.DryRun)), ""}
	title := "Changes & Verified Versions"
	if m.digest.Stop != nil {
		lines = append(m.digest.Stop.lines(iw, m.theme), "")
		title = "Stopped"
	}
	if m.digest.Check != nil {
		lines = append(m.digest.Check.lines(iw, m.theme), "")
		title = "Available updates"
	}
	if len(m.digest.AllCurrent) > 0 {
		lines = append(lines, m.theme.LaneHdr.Render(IconPrefix(ic.Shield, "VERIFIED CURRENT VERSIONS")))
		cols := changesZeroCols(w)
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
				cleanName := SanitizeText(cur.Name, ascii)
				cell := m.theme.Bold.Render(PadRightRunes(IconPrefix(ic.Group(cleanName), cleanName), nameW, ascii)) +
					"  " + m.theme.Dim.Render(PadRightRunes(SanitizeText(cur.Version, ascii), verW, ascii))
				rowParts = append(rowParts, PadRightStyled(cell, colW))
			}
			lines = append(lines, strings.Join(rowParts, "  "))
		}
	}
	return lines, title
}

func (m ReportModel) renderChangesTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))

	if len(m.digest.Groups) == 0 {
		lines, title := m.changesZeroLines(w)
		scroll := clampScroll(m.chgScroll, len(lines), viewH)
		meta := fmt.Sprintf("0 updates · %d verified", len(m.digest.AllCurrent))
		if m.digest.Check != nil {
			meta = fmt.Sprintf("%d available · nothing changed", m.digest.Check.total)
		}
		if m.digest.Stop != nil {
			meta = "run was stopped"
		}
		meta = prependScrollRange(meta, scroll, viewH, len(lines), m.theme)
		card := RenderTitledCard(IconPrefix(ic.TabChanges, title), meta, slicePlain(lines, scroll, viewH), w, viewH, m.theme.Border, m.theme.BorderFg, m.theme)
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
			// Max 1 soft inline tag per row: SecurityFix > MAJOR > explicit auto/manual policy.
			rowTag := ""
			if r.change.SecurityFix {
				if ascii {
					rowTag = " [CVE fix]"
				} else {
					rowTag = " " + m.theme.RenderPill("CVE fix", m.theme.PillSoftOK)
				}
			} else if r.change.MajorBump {
				if ascii {
					rowTag = " [MAJOR]"
				} else {
					rowTag = " " + m.theme.RenderPill("MAJOR", m.theme.PillSoftDanger)
				}
			} else if m.rules != nil && r.change.Name != "" {
				if k := changeKindForGroup(r.group); k != "" {
					pol := m.rules.PolicyFor(state.RuleKey(k, r.change.Name))
					if pol == state.PolicyAlwaysAuto {
						rowTag = " " + m.theme.RenderPill("auto", m.theme.PillInfo)
					} else if pol == state.PolicyManualOnly {
						rowTag = " " + m.theme.RenderPill("manual", m.theme.PillTag)
					}
				}
			}
			availDisp := iw - 6 - lipgloss.Width(rowTag) - lipgloss.Width(tag)
			if availDisp < 18 {
				availDisp = 18
			}
			disp := ColorizeArrows(ClipRunes(r.change.Display, availDisp, ascii), m.theme, lipgloss.NewStyle())
			leftPart := "  " + disp + rowTag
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

	listViewH := m.changesListViewH(bodyH)
	showInspector := listViewH < viewH

	if len(m.chgRows) <= viewH-7 && len(m.digest.AllCurrent) > 0 && m.query == "" {
		availGrid := listViewH - len(lines) - 3
		if availGrid >= 1 {
			lines = append(lines,
				"",
				RenderHairline(m.theme, iw),
				m.theme.Subtle.Render(fmt.Sprintf("VERIFIED CURRENT (%d)", len(m.digest.AllCurrent))),
			)
			cols := 1
			if w >= BPStandard {
				cols = 2
			}
			colW := (iw - 2*(cols-1)) / cols
			nameW := colW * 58 / 100
			if nameW < 12 {
				nameW = 12
			}
			verW := maxInt(8, colW-nameW-2)
			totalRows := (len(m.digest.AllCurrent) + cols - 1) / cols
			showRows := minInt(availGrid, totalRows)
			truncated := totalRows > showRows
			if truncated && showRows > 1 {
				showRows--
			}
			shownItems := 0
			for rIdx := 0; rIdx < showRows; rIdx++ {
				var rowParts []string
				for c := 0; c < cols; c++ {
					idx := rIdx*cols + c
					if idx >= len(m.digest.AllCurrent) {
						break
					}
					cur := m.digest.AllCurrent[idx]
					shownItems++
					cell := m.theme.Dim.Render(PadRightRunes(SanitizeText(cur.Name, ascii), nameW, ascii)) +
						"  " + m.theme.Subtle.Render(PadRightRunes(SanitizeText(cur.Version, ascii), verW, ascii))
					rowParts = append(rowParts, PadRightStyled(cell, colW))
				}
				lines = append(lines, strings.Join(rowParts, "  "))
			}
			if truncated && len(m.digest.AllCurrent) > shownItems {
				more := fmt.Sprintf("... +%d more verified", len(m.digest.AllCurrent)-shownItems)
				if !ascii {
					more = fmt.Sprintf("… +%d more verified", len(m.digest.AllCurrent)-shownItems)
				}
				lines = append(lines, m.theme.Subtle.Render(more))
			}
		}
	}

	scroll := keepCursorVisible(m.chgCursor, m.chgScroll, maxInt(1, listViewH))
	vis := slicePlain(lines, scroll, listViewH)
	if showInspector {
		for len(vis) < listViewH {
			vis = append(vis, "")
		}
		vis = append(vis, RenderHairline(m.theme, iw), m.renderChangesInspector(iw))
	}
	meta := pluralStr(m.digest.TotalChanges, "update", "updates")
	chgMatchN := 0
	for _, r := range m.chgRows {
		if !r.isGroup {
			chgMatchN++
		}
	}
	bdrS, bdrC := m.theme.BorderFocus, m.theme.BorderFocusC
	if m.searching {
		meta = m.renderInHeaderSearch(chgMatchN, "match", "matches")
	} else if m.query != "" {
		meta = fmt.Sprintf("%s %q · %s", IconPrefix(ic.Search, "filter:"), m.query, pluralStr(chgMatchN, "match", "matches"))
	} else {
		meta = prependScrollRange(meta, scroll, listViewH, len(lines), m.theme)
	}
	card := RenderTitledCard(IconPrefix(ic.TabChanges, "Changes"), meta, vis, w, viewH, bdrS, bdrC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderChangesInspector(iw int) string {
	ascii := m.theme.IsASCII()
	cur := m.chgCursor
	if cur < 0 || cur >= len(m.chgRows) {
		return ""
	}
	r := m.chgRows[cur]
	sep := " · "
	if ascii {
		sep = " | "
	}
	if r.isGroup {
		stateLbl := "expanded"
		if m.chgCollapsed[r.group] && m.query == "" {
			stateLbl = "collapsed"
		}
		txt := fmt.Sprintf("%s%s%s%s%s", r.group, sep, pluralStr(r.count, "update", "updates"), sep, stateLbl)
		return m.theme.Subtle.Render(ClipRunes(SanitizeText(txt, ascii), iw, ascii))
	}
	var parts []string
	if r.stepID != "" {
		parts = append(parts, "Step: "+r.stepID)
	}
	if k := changeKindForGroup(r.group); k != "" {
		pol := "default"
		if m.rules != nil && r.change.Name != "" {
			if p := string(m.rules.PolicyFor(state.RuleKey(k, r.change.Name))); p != "" {
				pol = p
			}
		}
		parts = append(parts, "Policy: "+pol)
		if m.actions.LoadRollbacks != nil {
			state := "Rollback: no snapshot"
			if m.hasSnapshot(k, r.change.Name) {
				state = "Rollback: available"
			}
			parts = append(parts, state)
		}
	} else if r.group != "" {
		parts = append(parts, "Group: "+r.group)
	}
	return m.theme.Subtle.Render(ClipRunes(SanitizeText(strings.Join(parts, sep), ascii), iw, ascii))
}

func (m ReportModel) stepsListHeight(w, bodyH int) (wfH, listH int) {
	if len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0 && bodyH >= 18 {
		wfLines := BuildWaterfallLines(m.rec, CardInnerWidth(w, m.theme), "", m.theme)
		wfH = len(wfLines) + CardChromeRows(m.theme)
	}
	return wfH, maxInt(5, bodyH-wfH-CardChromeRows(m.theme))
}

func (m ReportModel) stepExpandedLineCount(s state.StepRecord) int {
	if !m.stepExpanded[s.ID] {
		return 0
	}
	n := 0
	if len(s.Changes) > 0 || s.Retries > 0 {
		n++
	}
	n += len(s.Problems) + len(s.Details)
	return n
}

func (m ReportModel) stepLineBounds(steps []state.StepRecord, cursor int) (startLine, endLine, totalLines int) {
	for i, s := range steps {
		rowStart := totalLines
		totalLines++
		totalLines += m.stepExpandedLineCount(s)
		if i == cursor {
			startLine = rowStart
			endLine = totalLines - 1
		}
	}
	return startLine, endLine, totalLines
}

func (m *ReportModel) syncStepScroll(steps []state.StepRecord) {
	if len(steps) == 0 {
		m.stepCursor = 0
		m.stepScroll = 0
		return
	}
	if m.stepCursor >= len(steps) {
		m.stepCursor = len(steps) - 1
	}
	if m.stepCursor < 0 {
		m.stepCursor = 0
	}
	_, listH := m.stepsListHeight(ShellWidth(m.width), m.bodyHeight())
	startLine, endLine, totalLines := m.stepLineBounds(steps, m.stepCursor)
	m.stepScroll = keepSpanVisible(startLine, endLine, m.stepScroll, totalLines, listH)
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
	wfH, listH := m.stepsListHeight(w, bodyH)
	if wfH > 0 {
		wfLines := BuildWaterfallLines(m.rec, CardInnerWidth(w, m.theme), selID, m.theme)
		wfCard := RenderTitledCard(IconPrefix(ic.KPIDuration, "Execution waterfall"), FormatDur(m.rec.DurationSec)+" wall", wfLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
		blocks = append(blocks, wfCard)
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
			m.theme.Bold.Render(PadRightRunes(SanitizeText(s.ShortName, ascii), 19, ascii)),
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
			var metaParts []string
			if len(s.Changes) > 0 {
				metaParts = append(metaParts, m.theme.Green.Render(fmt.Sprintf("changes: %d", len(s.Changes))))
			}
			if s.Retries > 0 {
				metaParts = append(metaParts, m.theme.Subtle.Render("("+pluralStr(s.Retries, "retry", "retries")+")"))
			}
			if len(metaParts) > 0 {
				lines = append(lines, "      "+strings.Join(metaParts, "  "))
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

	scroll := clampScroll(keepCursorVisible(curRowLine, m.stepScroll, listH), len(lines), listH)
	meta := fmt.Sprintf("sort:%s · filter:%s", m.stepSort.label(), m.stepFilter.label())
	if m.searching {
		meta = m.renderInHeaderSearch(len(steps), "step", "steps")
	} else if m.query != "" {
		meta += fmt.Sprintf(" · %s %q (%d)", ic.Search, m.query, len(steps))
	} else {
		meta = prependScrollRange(meta, scroll, listH, len(lines), m.theme)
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

func (m ReportModel) logContentWidth(w int) int {
	if w >= BPStandard {
		return CardInnerWidth(w-BentoGap-32, m.theme)
	}
	return CardInnerWidth(w, m.theme)
}

func (m ReportModel) wrappedLogRows(lines []string, maxW int) []string {
	ascii := m.theme.IsASCII()
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		clean := SanitizeText(ln, ascii)
		if m.logWrap && maxW > 12 {
			out = append(out, wrapText(clean, maxW, ascii)...)
		} else {
			out = append(out, clean)
		}
	}
	return out
}

func (m ReportModel) logVisualCount(lines []string, maxW int) int {
	if !m.logWrap || maxW <= 12 {
		return len(lines)
	}
	ascii := m.theme.IsASCII()
	total := 0
	for _, ln := range lines {
		total += len(wrapText(SanitizeText(ln, ascii), maxW, ascii))
	}
	return total
}

func (m ReportModel) renderLogsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	lines := m.currentLogLines()
	stepID := ""
	if m.logStepIdx >= 0 && m.logStepIdx < len(m.logStepList) {
		stepID = m.logStepList[m.logStepIdx]
	}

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
	maxW := m.logContentWidth(w)
	var visLines []string
	totalRows := len(lines)
	if m.logWrap && maxW > 12 {
		visLines = m.wrappedLogRows(lines, maxW)
		totalRows = len(visLines)
	}
	logStart := clampScroll(m.logScroll, totalRows, viewH)
	buildLogBody := func() []string {
		if len(lines) == 0 {
			return []string{m.theme.Dim.Render("(no log output recorded for " + stepLabel + ")")}
		}
		rLines := make([]string, 0, viewH)
		if m.logWrap && maxW > 12 {
			end := minInt(len(visLines), logStart+viewH)
			for i := logStart; i < end; i++ {
				rLines = append(rLines, ColorizeLogLine(visLines[i], 0, m.query, m.theme))
			}
			return rLines
		}
		end := minInt(len(lines), logStart+viewH)
		for i := logStart; i < end; i++ {
			rLines = append(rLines, ColorizeLogLine(SanitizeText(lines[i], ascii), maxW, m.query, m.theme))
		}
		return rLines
	}

	buildLogMeta := func(wide bool) string {
		if m.searching {
			return m.renderInHeaderSearch(len(m.logMatchIdx), "match", "matches")
		}
		if m.query != "" {
			var meta string
			if len(m.logMatchIdx) > 0 {
				cur := m.logCurMatch
				if cur < 0 || cur >= len(m.logMatchIdx) {
					cur = 0
				}
				if wide {
					meta = fmt.Sprintf("%s match %d/%d for %q", ic.Search, cur+1, len(m.logMatchIdx), m.query)
				} else {
					meta = fmt.Sprintf("%s match %d/%d", ic.Search, cur+1, len(m.logMatchIdx))
				}
			} else if wide {
				meta = fmt.Sprintf("%s %s for %q", ic.Search, pluralStr(0, "match", "matches"), m.query)
			} else {
				meta = fmt.Sprintf("%s %s", ic.Search, pluralStr(0, "match", "matches"))
			}
			if m.logWrap {
				meta += " · wrap"
			}
			return meta
		}
		meta := pluralStr(len(lines), "line", "lines")
		if m.logWrap {
			meta += " · wrap"
		}
		return prependScrollRange(meta, logStart, viewH, totalRows, m.theme)
	}

	if w >= BPStandard {
		leftW := 32
		rightW := w - BentoGap - leftW
		lInner := CardInnerWidth(leftW, m.theme)
		type sideRow struct {
			prefix string
			lbl    string
			cnt    int
			sel    bool
		}
		hasStepIcon := false
		for _, id := range m.logStepList {
			if id == "" {
				continue
			}
			if st, ok := stepMetaByID[id]; ok && ic.Step(st.ID, st.Lane) != "" {
				hasStepIcon = true
				break
			}
		}
		sideRows := make([]sideRow, 0, len(m.logStepList))
		maxPrefixW := 0
		for i, id := range m.logStepList {
			sel := i == m.logStepIdx
			lbl := "All steps"
			cnt := len(m.allLogs)
			var prefix string
			if id == "" {
				if hasStepIcon {
					prefix = "  " + m.theme.Subtle.Render(firstIcon(ic.TabLogs, " ")) + " "
				} else {
					prefix = m.theme.Subtle.Render(firstIcon(ic.TabLogs, " ")) + " "
				}
			} else {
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
			if pw := lipgloss.Width(prefix); pw > maxPrefixW {
				maxPrefixW = pw
			}
			sideRows = append(sideRows, sideRow{prefix: prefix, lbl: lbl, cnt: cnt, sel: sel})
		}
		var sLines []string
		for _, sr := range sideRows {
			alignedPrefix := PadRightStyled(sr.prefix, maxPrefixW)
			cntStr := m.theme.Subtle.Render(fmt.Sprintf("%4d", sr.cnt))
			lblW := maxInt(8, lInner-2-maxPrefixW-lipgloss.Width(cntStr)-1)
			lblTxt := PadRightRunes(SanitizeText(sr.lbl, ascii), lblW, ascii)
			if sr.cnt == 0 && !sr.sel {
				lblTxt = m.theme.Dim.Render(lblTxt)
			}
			core := alignedPrefix + lblTxt + " " + cntStr
			if sr.sel {
				sLines = append(sLines, m.theme.RenderHighlightRow(lInner, true, core))
			} else {
				sLines = append(sLines, "  "+core)
			}
		}
		lScroll := clampScroll(m.logSideScroll, len(sLines), viewH)
		sideMeta := prependScrollRange("[ / ]", lScroll, viewH, len(sLines), m.theme)
		lCard := RenderTitledCard("Step", sideMeta, slicePlain(sLines, lScroll, viewH), leftW, viewH, m.theme.Border, m.theme.BorderFg, m.theme)

		rCard := RenderTitledCard(IconPrefix(ic.TabLogs, "Logs: "+stepLabel), buildLogMeta(true), buildLogBody(), rightW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	title := IconPrefix(ic.TabLogs, stepLabel+"  ([ / ] step)")
	card := RenderTitledCard(title, buildLogMeta(false), buildLogBody(), w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}
