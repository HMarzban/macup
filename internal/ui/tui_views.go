package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

func (m TUIModel) cardInnerHeight() int {
	// 3 top rows + 1 top breathing + 1 bottom breathing + 2 footer + 1 alt-screen buffer = 8.
	bodyH := m.height - 8
	if bodyH < 8 {
		bodyH = 8
	}
	h := bodyH - CardChromeRows(m.theme)
	if h < 5 {
		h = 5
	}
	return h
}

func (m TUIModel) focusedLogMaxScroll() int {
	vis := m.visibleRows()
	if len(vis) == 0 {
		return 0
	}
	idx := m.cursor
	if idx >= len(vis) {
		idx = len(vis) - 1
	}
	maxOff := len(vis[idx].LogLines) - m.cardInnerHeight()
	if maxOff < 0 {
		return 0
	}
	return maxOff
}

func (m TUIModel) View() string {
	if m.quitting {
		return ""
	}
	if m.phase == phasePicker {
		return m.picker.View()
	}
	if m.phase == phaseReport {
		return m.report.View()
	}

	frame := m.renderLiveBaseFrame()
	if m.liveAuth != nil {
		w := ShellWidth(m.width)
		totalH := strings.Count(frame, "\n") + 1
		req := *m.liveAuth
		req.PhaseLive = true
		fg, hits := RenderAuthBox(req, m.liveAuthPW, m.spinner.View(), m.theme)
		frame, _ = compositeModalWithHits(frame, fg, hits, w, totalH, m.theme.BackdropDeep, m.theme.IsASCII())
	}
	return ShellMargin(frame, m.width)
}

func (m TUIModel) renderLiveBaseFrame() string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	w := ShellWidth(m.width)

	var b strings.Builder

	doneN, selN := m.counts()
	runningN := m.runningCount()
	chgN, warnN, failN := m.liveTallies()
	elapsed := int(time.Since(m.runStart).Seconds())
	if elapsed < 0 || (m.liveAuth != nil && doneN == 0 && runningN == 0) {
		elapsed = 0
	}
	if m.done && m.runRec != nil {
		elapsed = m.runRec.DurationSec
	}

	var metaParts []string
	metaParts = append(metaParts, m.runStart.Format("Mon 02 Jan 15:04"))
	if m.host != "" && w >= BPStandard {
		metaParts = append(metaParts, m.host)
	}
	if m.macos != "" {
		metaParts = append(metaParts, IconPrefix(ic.Apple, "macOS "+m.macos))
	}

	var statusPill string
	var statusStyle lipgloss.Style
	switch {
	case m.cancelling:
		statusPill, statusStyle = "STOPPING…", m.theme.PillWarn
	case m.finalizing:
		if ascii {
			statusPill, statusStyle = "FINALIZING...", m.theme.PillInfo
		} else {
			statusPill, statusStyle = m.spinner.View()+" FINALIZING…", m.theme.PillInfo
		}
	case m.netCaptive:
		statusPill, statusStyle = "CAPTIVE PORTAL", m.theme.PillWarn
	case m.netOffline:
		offSec := 0
		if !m.netOfflineSince.IsZero() {
			offSec = maxInt(0, int(time.Since(m.netOfflineSince).Seconds()))
		}
		if ascii {
			statusPill = fmt.Sprintf("OFFLINE %s", FormatDur(offSec))
		} else if w < BPNarrow && m.dryRun {
			statusPill = fmt.Sprintf("OFFLINE · %s", FormatDur(offSec))
		} else {
			statusPill = fmt.Sprintf("OFFLINE · waiting %s", FormatDur(offSec))
		}
		statusStyle = m.theme.PillWarn
	case !m.netReconnectedAt.IsZero() && time.Since(m.netReconnectedAt) < 3*time.Second:
		statusPill = IconPrefix(ic.StatusOK, "RECONNECTED")
		if ascii {
			statusPill = "RECONNECTED"
		}
		statusStyle = m.theme.PillSoftOK
	case runningN > 1:
		statusPill, statusStyle = fmt.Sprintf("%s %d PARALLEL", ic.StatusParallel, runningN), m.theme.PillPar
	case runningN == 1:
		statusPill, statusStyle = IconPrefix(ic.StatusRunning, "1 RUNNING"), m.theme.PillInfo
	case m.done:
		statusPill, statusStyle = IconPrefix(ic.StatusOK, "FINISHED"), m.theme.PillOK
	default:
		statusPill, statusStyle = "STARTING…", m.theme.PillInfo
	}
	extra := ""
	if m.dryRun {
		extra = m.theme.RenderPill("DRY RUN", m.theme.PillDryTag)
	}
	if m.diskWarning != "" {
		extra = m.theme.RenderPill(m.diskWarning, m.theme.PillWarn)
	}

	b.WriteString(RenderShellMasthead(m.theme, config.Version, statusPill, statusStyle, extra, strings.Join(metaParts, " · "), w))
	b.WriteString("\n")

	// Full-width Progress Rail with soft signal pills + continuous baseline rail + breathing gap!
	etaStr := ""
	if !m.done && !m.netOffline && m.estTotal > 0 {
		if rem := m.estTotal - elapsed; rem > 5 {
			etaStr = " · " + FormatEst(rem) + " left"
		}
	}
	var tallyParts []string
	addTally := func(n int, label string, pill lipgloss.Style) {
		if n <= 0 {
			return
		}
		txt := fmt.Sprintf("%d %s", n, label)
		if m.theme.Mode == ModeColor {
			txt = m.theme.RenderPill(txt, pill)
		}
		tallyParts = append(tallyParts, txt)
	}
	addTally(chgN, "upd", m.theme.PillSoftOK)
	addTally(warnN, "warn", m.theme.PillSoftWarn)
	addTally(failN, "fail", m.theme.PillSoftDanger)
	tallyStr := ""
	if len(tallyParts) > 0 {
		tallyStr = "  " + strings.Join(tallyParts, " ")
	}
	logSuffix := ""
	if w >= 122 && m.logShort != "" {
		logDisplay := leftClipPath(m.logShort, maxInt(18, w/4), ascii)
		logSuffix = " · log " + logDisplay
	}
	pct := 0
	if selN > 0 {
		pct = doneN * 100 / selN
	}
	buildRightProg := func(withLog, withETA, withTally bool) string {
		tStr := ""
		if withTally {
			tStr = tallyStr
		}
		eStr := ""
		if withETA {
			eStr = etaStr
		}
		lStr := ""
		if withLog {
			lStr = logSuffix
		}
		return m.theme.Bold.Render(fmt.Sprintf("%d%%", pct)) + "  " +
			m.theme.Dim.Render(fmt.Sprintf("%d/%d", doneN, selN)) +
			tStr + "  " +
			m.theme.Dim.Render(SanitizeText(fmt.Sprintf("%s%s%s", FormatDur(elapsed), eStr, lStr), ascii))
	}
	// Progressively drop optional right-side metadata on narrow (<80 col) panes so progress bar NEVER wraps!
	rightProg := buildRightProg(true, true, true)
	if w-lipgloss.Width(rightProg)-3 < 14 {
		rightProg = buildRightProg(false, true, true)
	}
	if w-lipgloss.Width(rightProg)-3 < 14 {
		rightProg = buildRightProg(false, false, true)
	}
	if w-lipgloss.Width(rightProg)-3 < 10 {
		rightProg = buildRightProg(false, false, false)
	}
	barW := w - lipgloss.Width(rightProg) - 3
	if barW < 8 {
		barW = 8
		rightProg = TruncateStyled(rightProg, maxInt(10, w-barW-2), ascii)
	}
	bar := RenderProgressBar(doneN, selN, barW, m.theme)
	b.WriteString(FitLineLeftRight(bar, rightProg, w))
	b.WriteString("\n" + RenderRule(m.theme, w) + "\n\n")

	cardInnerH := m.cardInnerHeight()

	vis := m.visibleRows()
	curIdx := m.cursor
	if curIdx >= len(vis) && len(vis) > 0 {
		curIdx = len(vis) - 1
	}

	// Full-screen tail-following Live Logs viewer (`l`).
	if m.fullLog && len(vis) > 0 {
		r := vis[curIdx]
		lines := r.LogLines
		start := m.logScroll
		if m.logFollow {
			start = len(lines)
		}
		start = clampScroll(start, len(lines), cardInnerH)
		end := minInt(len(lines), start+cardInnerH)
		innerW := CardInnerWidth(w, m.theme)
		logView := make([]string, 0, cardInnerH)
		for _, ln := range lines[start:end] {
			logView = append(logView, ColorizeLogLine(ln, innerW, "", m.theme))
		}
		if len(logView) == 0 {
			logView = append(logView, m.theme.Dim.Render("(waiting for log output…)"))
		}
		followMeta := m.theme.RenderPill("FOLLOW", m.theme.PillSoftOK)
		if !m.logFollow {
			followMeta = m.theme.RenderPill("PAUSED · G follow", m.theme.PillSoftWarn)
		}
		title := IconPrefix(ic.Step(r.ID, r.Lane), fmt.Sprintf("Live Logs: %s", r.Name))
		meta := fmt.Sprintf("%d lines", len(lines))
		if m.theme.Mode == ModeColor {
			meta = followMeta + "  " + m.theme.Dim.Render(meta)
		} else {
			meta = fmt.Sprintf("%d lines · %s", len(lines), SanitizeText(followMeta, ascii))
		}
		b.WriteString(RenderTitledCard(title, meta, logView, w, cardInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme))
		b.WriteString("\n\n" + m.footerBar(w))
		return b.String()
	}

	// Wide desktop split (>=130 cols): 60% Live DAG | 40% Live Step Log Inspector!
	dagW, splitWide := m.dagLayout()
	dagCard := m.renderDAGCard(vis, curIdx, dagW, cardInnerH, splitWide)
	if splitWide {
		inspCard := m.renderLiveInspectorCard(vis[curIdx], w-BentoGap-dagW, cardInnerH)
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, dagCard, strings.Repeat(" ", BentoGap), inspCard))
	} else {
		b.WriteString(dagCard)
	}
	b.WriteString("\n\n" + m.footerBar(w))
	return b.String()
}

type dagRenderedLine struct {
	text      string
	rowCursor int
	running   bool
}

var shortNetCauses = map[string]string{
	"connection reset":   "conn reset",
	"timed out":          "timeout",
	"DNS lookup":         "dns",
	"TLS handshake":      "tls drop",
	"connection refused": "refused",
	"unexpected EOF":     "eof",
}

func shortenNetCause(cause string) string {
	if short, ok := shortNetCauses[cause]; ok {
		return short
	}
	return cause
}

func isAmberRunningRow(r *stepRowState) bool {
	return r != nil && (r.NetWaiting || r.RetryAttempt > 0 || (r.Progress != nil && r.Progress.Retrying > 0))
}

// formatRunningActivity builds the 1-line adaptive status message for a running step.
func formatRunningActivity(r *stepRowState, detW int, ascii bool) (string, bool) {
	ell := "…"
	if ascii {
		ell = "..."
	}
	if r == nil {
		return "working" + ell, false
	}
	if r.NetWaiting {
		waitSec := 0
		if !r.NetWaitSince.IsZero() {
			waitSec = maxInt(0, int(time.Since(r.NetWaitSince).Seconds()))
		}
		dur := FormatDur(waitSec)
		if detW >= 38 {
			sep := " — "
			if ascii {
				sep = " - "
			}
			return fmt.Sprintf("offline%swaiting for network (%s)%s", sep, dur, ell), true
		}
		sep := " · "
		if ascii {
			sep = " - "
		}
		return fmt.Sprintf("offline%swaiting (%s)%s", sep, dur, ell), true
	}
	if r.RetryAttempt > 0 {
		att := fmt.Sprintf("%d", r.RetryAttempt)
		if r.RetryMax > 0 {
			att = fmt.Sprintf("%d/%d", r.RetryAttempt, r.RetryMax)
		}
		remSec := 0
		if !r.RetryUntil.IsZero() {
			if rem := time.Until(r.RetryUntil); rem > 0 {
				remSec = maxInt(1, int((rem+500*time.Millisecond)/time.Second))
			}
		}
		cause := strings.TrimSpace(r.RetryCause)
		if detW < 38 && cause != "" {
			cause = shortenNetCause(cause)
		}
		if cause != "" {
			cause = " (" + cause + ")"
		}
		if remSec > 0 {
			return fmt.Sprintf("retry %s in %ds%s%s", att, remSec, cause, ell), true
		}
		return fmt.Sprintf("retry %s running%s%s", att, cause, ell), true
	}
	if r.Progress != nil && r.Progress.Retrying > 0 {
		p := r.Progress
		lbl := strings.TrimSpace(p.Label)
		if lbl == "" || strings.HasPrefix(strings.ToLower(lbl), "retrying") {
			lbl = "Downloading"
		}
		if detW >= 38 {
			return fmt.Sprintf("%s %d/%d (retrying %d dropped)", lbl, p.Current, p.Total, p.Retrying), true
		}
		return fmt.Sprintf("%s %d/%d (retry %d)", lbl, p.Current, p.Total, p.Retrying), true
	}
	if r.Activity != "" {
		return r.Activity, false
	}
	return "working" + ell, false
}

func (m TUIModel) runningGlyph(r *stepRowState) string {
	ascii := m.theme.IsASCII()
	if r != nil && r.NetWaiting {
		return m.theme.Yellow.Render(m.theme.Icons.StatusDeferred)
	}
	if isAmberRunningRow(r) {
		if ascii {
			return m.theme.Yellow.Render(m.theme.Icons.StatusRunning)
		}
		return m.theme.Yellow.Render(StripTerminalControl(m.spinner.View()))
	}
	if ascii {
		return m.theme.Icons.StatusRunning
	}
	return m.spinner.View()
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
			glyph = m.runningGlyph(r)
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
			var isAmber bool
			detRaw, isAmber = formatRunningActivity(r, detW, ascii)
			if isAmber {
				detStyle = m.theme.Yellow
			} else {
				detStyle = m.theme.Dim
			}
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
			lblSty := m.theme.Cyan
			if p.Retrying > 0 {
				lblSty = m.theme.Yellow
			}
			prefix := fmt.Sprintf("     %s %s %d/%d (%d%%)",
				lblSty.Render(SanitizeText(p.Label, ascii)), subBar, p.Current, p.Total, pct)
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

func (m TUIModel) dagLayout() (cardW int, splitWide bool) {
	w := ShellWidth(m.width)
	vis := m.visibleRows()
	splitWide = w >= BPWide && len(vis) > 0
	cardW = w
	if splitWide {
		cardW = (w - BentoGap) * 60 / 100
	}
	return cardW, splitWide
}

// autoFollowRowIndex picks the first active/running step, preferring brew-upgrade when active.
func autoFollowRowIndex(vis []*stepRowState) (int, bool) {
	firstRunning := -1
	for i, r := range vis {
		if r.Status != state.StatusRunning {
			continue
		}
		if r.ID == "brew-upgrade" {
			return i, true
		}
		if firstRunning < 0 {
			firstRunning = i
		}
	}
	if firstRunning >= 0 {
		return firstRunning, true
	}
	return 0, false
}

func dagFocusLine(body []dagRenderedLine, curIdx int) int {
	for i, rl := range body {
		if rl.rowCursor == curIdx {
			return i
		}
	}
	return 0
}

// keepCursorVisible updates the persistent m.dagScroll offset so the focused DAG line
// stays inside the viewport without bottom-pinning or jittering when navigating upward.
func (m *TUIModel) keepCursorVisible() {
	vis := m.visibleRows()
	if len(vis) == 0 {
		m.cursor = 0
		m.dagScroll = 0
		return
	}
	m.clampCursor()
	if !m.userMovedCursor {
		if idx, ok := autoFollowRowIndex(vis); ok {
			m.cursor = idx
		}
	}
	cardW, splitWide := m.dagLayout()
	cardInnerH := m.cardInnerHeight()
	body := m.buildDAGLines(vis, m.cursor, cardW, splitWide)
	focusLine := dagFocusLine(body, m.cursor)

	endLine := focusLine
	if focusLine+1 < len(body) && body[focusLine+1].rowCursor == -1 && body[focusLine+1].running {
		endLine = focusLine + 1
	}
	scroll := keepSpanVisible(focusLine, endLine, m.dagScroll, len(body), cardInnerH)
	if scroll == 1 && focusLine == 1 && len(body) > 0 && body[0].rowCursor == -1 {
		scroll = 0
	}
	m.dagScroll = scroll
}

// dagRowAtPoint resolves a terminal mouse click (x, y) inside the DAG card to a visible step index.
func (m TUIModel) dagRowAtPoint(x, y int) (idx int, splitWide bool, ok bool) {
	vis := m.visibleRows()
	if len(vis) == 0 {
		return 0, false, false
	}
	relX := x - ShellMarginCols(m.width)
	cardW, splitWide := m.dagLayout()
	if relX < 0 || relX >= cardW {
		return 0, splitWide, false
	}
	contentY := y - 4 - CardHeaderRows(m.theme) // 3 top rows + 1 breathing + card header
	cardInnerH := m.cardInnerHeight()
	if contentY < 0 || contentY >= cardInnerH {
		return 0, splitWide, false
	}
	curIdx := m.cursor
	if curIdx >= len(vis) {
		curIdx = len(vis) - 1
	}
	body := m.buildDAGLines(vis, curIdx, cardW, splitWide)
	start := clampScroll(m.dagScroll, len(body), cardInnerH)
	lineIdx := start + contentY
	if lineIdx >= 0 && lineIdx < len(body) && body[lineIdx].rowCursor >= 0 {
		return body[lineIdx].rowCursor, splitWide, true
	}
	return 0, splitWide, false
}

func (m TUIModel) renderDAGCard(vis []*stepRowState, curIdx, cardW, cardInnerH int, splitWide bool) string {
	ic := m.theme.Icons
	body := m.buildDAGLines(vis, curIdx, cardW, splitWide)
	start := clampScroll(m.dagScroll, len(body), cardInnerH)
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
	dagTitle := "Update progress"
	if m.dryRun {
		dagTitle = "Checking updates"
	}
	return RenderTitledCard(IconPrefix(ic.TabSteps, dagTitle), cardMeta, cardLines, cardW, cardInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
}

func (m TUIModel) renderLiveInspectorCard(r *stepRowState, cardW, cardInnerH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(cardW, m.theme)

	var lines []string
	var leadGlyph string
	if r.Status == state.StatusRunning {
		leadGlyph = m.runningGlyph(r)
	} else {
		g, gs := m.theme.StatusGlyph(r.Status)
		leadGlyph = gs.Render(g)
	}
	lines = append(lines, leadGlyph+" "+m.theme.CardTitle.Render(ClipRunes(SanitizeText(r.Name, ascii), iw-4, ascii)))
	if r.Status == state.StatusRunning {
		isAmber := isAmberRunningRow(r)
		act := r.Activity
		if act == "" && isAmber {
			act, _ = formatRunningActivity(r, iw, ascii)
		}
		if act != "" {
			actSty := m.theme.Cyan
			if isAmber {
				actSty = m.theme.Yellow
			}
			lines = append(lines, actSty.Render(ClipRunes(SanitizeText(act, ascii), iw, ascii)))
		}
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
	meta := fmt.Sprintf("%d lines · Enter/l full", len(r.LogLines))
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
		prompt := m.theme.YellowB.Render("Cancel running update?")
		hints := kha("y/Ctrl+C", "stop") + "   " + kh("Esc", "continue")
		return RenderShellFooter(m.theme, prompt+"  "+hints, "", w)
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

	exitTxt := "stay open"
	if m.autoExit {
		exitTxt = "auto-exit"
	}
	rightParts := []string{kh("p", exitTxt)}
	if runN := m.runningCount(); runN > 0 {
		waitN := m.waitingCount()
		if m.netOffline && waitN > 0 && waitN == runN {
			wTxt := IconPrefix(ic.StatusDeferred, fmt.Sprintf("%d waiting", waitN))
			if m.theme.IsASCII() {
				wTxt = fmt.Sprintf("%d waiting", waitN)
			}
			rightParts = append(rightParts, m.theme.RenderPill(wTxt, m.theme.PillSoftWarn))
		} else {
			rightParts = append(rightParts, m.theme.RenderPill(fmt.Sprintf("%s %d active", ic.StatusParallel, runN), m.theme.PillPar))
		}
	}
	right := strings.Join(rightParts, "  ")
	hints := []string{kh("↑/↓", "select")}
	if w < BPWide {
		hints = append(hints, kh("Enter", "drawer"), kh("l", "full-log"))
	} else {
		hints = append(hints, kh("Enter/l", "full-log"))
	}
	hints = append(hints, kh("f", "filter["+m.filter.label()+"]"), kh("q", "stop"))
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
	return RenderShellFooter(m.theme, left, right, w)
}
