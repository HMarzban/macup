package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

type dagRenderedLine struct {
	text      string
	rowCursor int
	running   bool
}

// formatActiveProgressItems formats active fetch targets sorted slowest-first with an inline
// elapsed timer (>10s) and amber highlighting (>=30s) strictly within maxW (zero extra vertical rows).
func formatActiveProgressItems(active []string, since map[string]time.Time, now time.Time, maxW int, theme Theme) string {
	ascii := theme.IsASCII()
	if len(active) == 0 || maxW <= 0 {
		return ""
	}
	type activeEntry struct {
		raw string
		el  int
	}
	entries := make([]activeEntry, 0, len(active))
	for _, raw := range active {
		el := 0
		if since != nil {
			if ts, ok := since[raw]; ok && !ts.IsZero() {
				el = int(now.Sub(ts).Seconds())
			}
		}
		entries = append(entries, activeEntry{raw: raw, el: el})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].el > entries[j].el
	})
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		name := SanitizeText(e.raw, ascii)
		disp := name
		if e.el > 10 {
			disp = fmt.Sprintf("%s (%s)", name, FormatDur(e.el))
		}
		if e.el >= 30 {
			parts = append(parts, theme.Yellow.Render(disp))
		} else {
			parts = append(parts, theme.Dim.Render(disp))
		}
	}
	joined := strings.Join(parts, theme.Subtle.Render(", "))
	return TruncateStyled(joined, maxW, ascii)
}

func (m TUIModel) buildDAGLines(vis []*stepRowState, curIdx, cardW int, splitWide bool) []dagRenderedLine {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	innerW := CardInnerWidth(cardW, m.theme)

	// Compute live done/total counts per lane for crisp lane headers.
	laneDone := make(map[state.Lane]int)
	laneTotal := make(map[state.Lane]int)
	for _, r := range m.rows {
		if r.Status == state.StatusSkip && r.Summary == "not selected" {
			continue
		}
		laneTotal[r.Lane]++
		if r.Status.Done() {
			laneDone[r.Lane]++
		}
	}

	var body []dagRenderedLine
	var lastLane state.Lane

	nameW := 18
	if cardW >= 100 {
		nameW = 20
	}
	timeW := 11
	detW := innerW - 2 - 2 - 3 - nameW - 2 - timeW - 2
	if detW < 14 {
		detW = 14
	}

	for idx, r := range vis {
		if r.Lane != lastLane {
			if lastLane != "" {
				body = append(body, dagRenderedLine{text: "", rowCursor: -1})
			}
			lastLane = r.Lane
			lTitle := IconPrefix(ic.Lane(r.Lane), r.Lane.Title())
			lCnt := ""
			if tot := laneTotal[r.Lane]; tot > 0 {
				lCnt = fmt.Sprintf("  %d/%d", laneDone[r.Lane], tot)
			}
			body = append(body, dagRenderedLine{
				text:      m.theme.LaneHdr.Render(lTitle) + m.theme.Subtle.Render(lCnt),
				rowCursor: -1,
			})
		}

		isCur := idx == curIdx
		var glyph string
		if r.Status == state.StatusRunning {
			glyph = m.spinner.View()
		} else {
			g, gStyle := m.theme.StatusGlyph(r.Status)
			glyph = gStyle.Render(g)
		}

		var prefixCell string
		if ascii {
			prefixCell = m.theme.Dim.Render(fmt.Sprintf("%02d", r.Index))
		} else {
			prefixCell = m.theme.Subtle.Render(PadRightRunes(ic.Step(r.ID, r.Lane), 2, false))
		}

		nmStyle := m.theme.Bold
		if r.Status == state.StatusPending || r.Status == state.StatusSkip {
			nmStyle = m.theme.Dim
		}
		nm := nmStyle.Render(PadRightRunes(r.ShortName, nameW, ascii))

		detRaw := r.Summary
		detStyle := lipgloss.NewStyle()
		switch r.Status {
		case state.StatusRunning:
			detRaw = r.Activity
			if detRaw == "" {
				detRaw = "working…"
			}
			detStyle = m.theme.Dim
		case state.StatusWarn:
			detStyle = m.theme.Yellow
		case state.StatusFail:
			detStyle = m.theme.Red
		case state.StatusSkip, state.StatusPending:
			detStyle = m.theme.Dim
		}
		detClipped := PadRightRunes(SanitizeText(detRaw, ascii), detW, ascii)
		det := ColorizeArrows(detClipped, m.theme, detStyle)

		var ts string
		tsStyle := m.theme.Dim
		switch r.Status {
		case state.StatusRunning:
			el := int(time.Since(r.StartedAt).Seconds())
			ts = FormatDur(el)
			if r.EstSec > 0 {
				ts += "/" + FormatEst(r.EstSec)
				if el > r.EstSec {
					tsStyle = m.theme.Yellow
				}
			}
		case state.StatusOK, state.StatusWarn, state.StatusFail:
			ts = FormatDur(r.Duration)
		case state.StatusPending:
			if r.EstSec > 0 {
				ts = FormatEst(r.EstSec)
			}
		}
		tsCell := tsStyle.Render(fmt.Sprintf("%*s", timeW, ts))

		core := fmt.Sprintf("%s %s %s %s %s", glyph, prefixCell, nm, det, tsCell)
		var line string
		if isCur {
			line = m.theme.RenderHighlightRow(innerW, true, core)
		} else {
			line = "  " + core
		}
		body = append(body, dagRenderedLine{text: line, rowCursor: idx, running: r.Status == state.StatusRunning})

		if r.Status == state.StatusRunning && r.Progress != nil && r.Progress.Total > 0 {
			p := r.Progress
			pBarW := 18
			if cardW < BPNarrow {
				pBarW = 12
			} else if cardW >= 100 {
				pBarW = 24
			}
			pct := p.Current * 100 / p.Total
			subBar := RenderProgressBar(p.Current, p.Total, pBarW, m.theme)
			prefix := fmt.Sprintf("     %s %s %d/%d (%d%%)",
				m.theme.Cyan.Render(SanitizeText(p.Label, ascii)), subBar, p.Current, p.Total, pct)
			actMax := innerW - lipgloss.Width(prefix) - 2
			subTxt := prefix
			if actMax >= 6 && len(p.Active) > 0 {
				subTxt += "  " + formatActiveProgressItems(p.Active, r.ActiveSince, time.Now(), actMax, m.theme)
			}
			body = append(body, dagRenderedLine{text: subTxt, rowCursor: -1, running: true})
		}

		if !splitWide && m.expanded[r.ID] {
			var drawerLines []string
			for _, prob := range r.Problems {
				pg, ps := m.theme.StatusGlyph(prob.Severity)
				drawerLines = append(drawerLines, ps.Render(pg)+" "+ps.Render(ClipRunes(SanitizeText(prob.Message, ascii), innerW-14, ascii)))
			}
			logs := r.LogLines
			if len(logs) == 0 && len(drawerLines) == 0 {
				drawerLines = append(drawerLines, m.theme.Dim.Render("(no output yet)"))
			} else if len(logs) > 0 {
				tailN := 6
				stIdx := maxInt(0, len(logs)-tailN)
				for _, ln := range logs[stIdx:] {
					drawerLines = append(drawerLines, ColorizeLogLine(ln, innerW-12, "", m.theme))
				}
			}
			renderedDrawer := m.theme.DrawerBox.Render(strings.Join(drawerLines, "\n"))
			for _, dl := range strings.Split(renderedDrawer, "\n") {
				body = append(body, dagRenderedLine{text: "     " + dl, rowCursor: -1})
			}
		}
	}

	if len(body) == 0 {
		body = append(body, dagRenderedLine{text: m.theme.Dim.Render("No steps match filter '" + m.filter.label() + "'. Press f to cycle."), rowCursor: -1})
	}
	return body
}

func (m TUIModel) dagScrollStart(body []dagRenderedLine, curIdx, cardInnerH int) int {
	focusLine := 0
	if !m.userMovedCursor {
		for i, rl := range body {
			if rl.running {
				focusLine = i
			}
		}
	} else {
		for i, rl := range body {
			if rl.rowCursor == curIdx {
				focusLine = i
				break
			}
		}
	}
	start := keepCursorVisible(focusLine, m.dagScroll, maxInt(1, cardInnerH-2))
	if start+cardInnerH > len(body) {
		start = maxInt(0, len(body)-cardInnerH)
	}
	return start
}

// dagRowAtPoint resolves a terminal mouse click (x, y) inside the DAG card to a visible step index.
func (m TUIModel) dagRowAtPoint(x, y int) (idx int, splitWide bool, ok bool) {
	vis := m.visibleRows()
	if len(vis) == 0 {
		return 0, false, false
	}
	w := ShellWidth(m.width)
	relX := x - ShellMarginCols(m.width)
	splitWide = w >= BPWide
	cardW := w
	if splitWide {
		cardW = (w - BentoGap) * 60 / 100
	}
	if relX < 0 || relX >= cardW {
		return 0, splitWide, false
	}
	hdrRows := 3
	if m.theme.IsASCII() {
		hdrRows = 1
	}
	contentY := y - 4 - hdrRows // 3 top rows + 1 breathing + card header
	cardInnerH := m.cardInnerHeight()
	if contentY < 0 || contentY >= cardInnerH {
		return 0, splitWide, false
	}
	curIdx := m.cursor
	if curIdx >= len(vis) {
		curIdx = len(vis) - 1
	}
	body := m.buildDAGLines(vis, curIdx, cardW, splitWide)
	start := m.dagScrollStart(body, curIdx, cardInnerH)
	lineIdx := start + contentY
	if lineIdx >= 0 && lineIdx < len(body) && body[lineIdx].rowCursor >= 0 {
		return body[lineIdx].rowCursor, splitWide, true
	}
	return 0, splitWide, false
}

func (m TUIModel) renderDAGCard(vis []*stepRowState, curIdx, cardW, cardInnerH int, splitWide bool) string {
	ic := m.theme.Icons
	body := m.buildDAGLines(vis, curIdx, cardW, splitWide)
	start := m.dagScrollStart(body, curIdx, cardInnerH)
	end := minInt(len(body), start+cardInnerH)
	cardLines := make([]string, 0, cardInnerH)
	for _, rl := range body[start:end] {
		cardLines = append(cardLines, rl.text)
	}

	cardMeta := fmt.Sprintf("filter: %s", m.filter.label())
	if m.theme.Mode == ModeColor {
		cardMeta = m.theme.Dim.Render(cardMeta)
		if len(body) > cardInnerH {
			cardMeta = m.theme.Subtle.Render(fmt.Sprintf("%d-%d/%d  ·  ", start+1, end, len(body))) + cardMeta
		}
	} else {
		if !splitWide {
			cardMeta += " · Enter drawer"
		}
		if len(body) > cardInnerH {
			cardMeta = fmt.Sprintf("%d-%d/%d · %s", start+1, end, len(body), cardMeta)
		}
	}
	return RenderTitledCard(IconPrefix(ic.TabSteps, "DAG Execution"), cardMeta, cardLines, cardW, cardInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
}

func (m TUIModel) renderLiveInspectorCard(r *stepRowState, cardW, cardInnerH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(cardW, m.theme)

	var lines []string
	g, gs := m.theme.StatusGlyph(r.Status)
	if r.Status == state.StatusRunning {
		g = m.spinner.View()
		gs = m.theme.CyanBold
	}
	lines = append(lines, gs.Render(g)+" "+m.theme.CardTitle.Render(ClipRunes(SanitizeText(r.Name, ascii), iw-4, ascii)))
	if r.Status == state.StatusRunning && r.Activity != "" {
		lines = append(lines, m.theme.Cyan.Render(ClipRunes(SanitizeText(r.Activity, ascii), iw, ascii)))
	} else if r.Summary != "" {
		lines = append(lines, m.theme.Dim.Render(ClipRunes(SanitizeText(r.Summary, ascii), iw, ascii)))
	}
	for _, prob := range r.Problems {
		pg, ps := m.theme.StatusGlyph(prob.Severity)
		lines = append(lines, ps.Render(pg+" "+ClipRunes(SanitizeText(prob.Message, ascii), iw-3, ascii)))
	}
	lines = append(lines, RenderHairline(m.theme, maxInt(1, iw)))

	remH := cardInnerH - len(lines)
	if remH < 1 {
		remH = 1
	}
	if len(r.LogLines) == 0 {
		lines = append(lines, m.theme.Dim.Render("(waiting for step output…)"))
	} else {
		stIdx := maxInt(0, len(r.LogLines)-remH)
		for _, ln := range r.LogLines[stIdx:] {
			lines = append(lines, ColorizeLogLine(ln, iw, "", m.theme))
		}
	}
	title := IconPrefix(ic.TabLogs, "Step Inspector")
	meta := fmt.Sprintf("%d lines · l full", len(r.LogLines))
	if m.theme.Mode == ModeColor {
		meta = m.theme.RenderPill("FOLLOW", m.theme.PillSoftOK) + "  " + m.theme.Dim.Render(fmt.Sprintf("%d lines", len(r.LogLines)))
	}
	return RenderTitledCard(title, meta, lines, cardW, cardInnerH, m.theme.Border, m.theme.BorderFg, m.theme)
}

func (m TUIModel) footerBar(w int) string {
	ic := m.theme.Icons
	kh := func(k, l string) string { return m.theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return m.theme.RenderKeyHint(k, l, true) }

	if m.confirmCancel {
		return RenderShellFooter(m.theme, m.theme.YellowB.Render("Cancel running update?  [y/Ctrl+C] stop  [n/Esc] continue"), "", w)
	}
	if m.cancelling {
		return RenderShellFooter(m.theme, m.theme.Yellow.Render(SanitizeText("Stopping running steps cleanly and saving finished results…", m.theme.IsASCII())), "", w)
	}
	if m.finalizing {
		return RenderShellFooter(m.theme, m.theme.Cyan.Render(SanitizeText("Finalizing snapshot & preparing interactive report…", m.theme.IsASCII())), "", w)
	}
	if m.fullLog {
		right := kha("l", "back")
		left := FitKeyHints([]string{kh("↑/↓", "scroll"), kh("PgUp/Dn", "page"), kh("g", "top"), kh("G", "follow tail")}, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w)
	}

	exitTxt := "report"
	if m.autoExit {
		exitTxt = "auto-exit"
	}
	rightParts := []string{kha("p", exitTxt)}
	if runN := m.runningCount(); runN > 0 {
		rightParts = append(rightParts, m.theme.RenderPill(fmt.Sprintf("%s %d active", ic.StatusParallel, runN), m.theme.PillPar))
	}
	right := strings.Join(rightParts, "  ")
	hints := []string{kh("↑/↓", "select")}
	if w < BPWide {
		hints = append(hints, kh("Enter", "drawer"))
	}
	hints = append(hints, kh("l", "full-log"), kh("f", "filter["+m.filter.label()+"]"), kh("q", "stop"))
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
	return RenderShellFooter(m.theme, left, right, w)
}
