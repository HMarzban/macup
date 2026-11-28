package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// renderTopBar renders the 2-line persistent Masthead + Zero-Wrap 7-Tab Bar
// (no redundant 3rd horizontal rule — cards provide their own crisp top border).
func (m ReportModel) renderTopBar(w int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons

	vGlyph, _ := m.theme.StatusGlyph(m.digest.VerdictStatus)
	pillSty := verdictPillStyle(m.rec.DryRun, m.digest.VerdictStatus, m.theme)

	var extraParts []string
	if !m.viewingLatest && m.viewingRunNum > 1 {
		extraParts = append(extraParts, m.theme.RenderPill(fmt.Sprintf("RUN #%d", m.viewingRunNum), m.theme.PillDryTag))
	}
	if m.rec.Parallel && m.digest.SpeedupRatio >= 1.15 && w >= BPNarrow {
		pTxt := fmt.Sprintf("%s %.1f×", ic.StatusParallel, m.digest.SpeedupRatio)
		if w >= 108 {
			pTxt = fmt.Sprintf("%s %.1f× parallel", ic.StatusParallel, m.digest.SpeedupRatio)
		}
		if ascii {
			pTxt = strings.ReplaceAll(strings.ReplaceAll(pTxt, "|| ", ""), "×", "x")
		}
		extraParts = append(extraParts, m.theme.RenderPill(pTxt, m.theme.PillPar))
	}
	extra := strings.Join(extraParts, " ")

	meta := m.rec.Start.Format("Mon 02 Jan 15:04")
	if m.rec.Host != "" && w >= 108 {
		meta += " · " + m.rec.Host
	}
	if m.rec.MacOS != "" && w >= 86 {
		meta += " · " + IconPrefix(ic.Apple, "macOS "+m.rec.MacOS)
	}
	line1 := RenderShellMasthead(m.theme, m.rec.Version, vGlyph+" "+m.digest.VerdictPillText, pillSty, extra, meta, w)

	// Unified 7-Tab Bar with semantic icons and compact non-zero bare count badges
	// (automatically selects the richest tier that fits strictly in <= w cols with ZERO wrap!).
	appsCnt := 0
	if m.appsLoaded && len(m.appsList) > 0 {
		for _, a := range m.appsList {
			if a.HomebrewCask == "" || !m.appsAdopted[a.HomebrewCask] {
				appsCnt++
			}
		}
	}
	histCnt := 0
	if m.histLoaded {
		histCnt = len(m.histRuns)
	}

	chgStyle := m.theme.Dim
	if m.digest.TotalChanges > 0 {
		chgStyle = m.theme.Green
	}
	attnStyle := m.theme.Dim
	if len(m.rec.Failures) > 0 {
		attnStyle = m.theme.RedBold
	} else if m.digest.UnresolvedAttn > 0 {
		attnStyle = m.theme.YellowB
	}

	type tabItem struct {
		id       reportTab
		icon     string
		num      string
		wide     string
		short    string
		badge    string
		critical bool
		bSty     lipgloss.Style
	}
	nzBadge := func(n int) string {
		if n <= 0 {
			return ""
		}
		return fmt.Sprintf("%d", n)
	}
	specs := []tabItem{
		{tabOverview, ic.TabOverview, "1", "Overview", "Over", "", false, m.theme.Dim},
		{tabChanges, ic.TabChanges, "2", "Changes", "Chg", nzBadge(m.digest.TotalChanges), false, chgStyle},
		{tabAttention, ic.TabAttention, "3", "Attention", "Attn", nzBadge(m.digest.UnresolvedAttn), m.digest.UnresolvedAttn > 0, attnStyle},
		{tabSteps, ic.TabSteps, "4", "Steps", "Step", nzBadge(len(m.rec.Steps)), false, m.theme.Dim},
		{tabLogs, ic.TabLogs, "5", "Logs", "Logs", "", false, m.theme.Dim},
		{tabApps, ic.TabApps, "6", "Apps", "Apps", nzBadge(appsCnt), false, m.theme.Cyan},
		{tabHistory, ic.TabHistory, "7", "History", "Hist", nzBadge(histCnt), false, m.theme.Dim},
	}

	buildStrip := func(useWide, showIcons, showAllBadges, showCriticalOnly, compactInactive bool, gap string) string {
		parts := make([]string, 0, len(specs))
		for _, ts := range specs {
			isAct := ts.id == m.activeTab
			lbl := ts.short
			if useWide || (compactInactive && isAct) {
				lbl = ts.wide
			}
			var head string
			if compactInactive && !isAct {
				head = ts.num
				if showIcons && ts.icon != "" {
					head = ts.icon + " " + ts.num
				}
			} else {
				head = ts.num + " " + lbl
				if showIcons && ts.icon != "" {
					head = ts.icon + " " + head
				}
			}
			showB := ts.badge != "" && (showAllBadges || (showCriticalOnly && ts.critical))
			if isAct {
				if showB {
					head += " " + ts.badge
				}
				parts = append(parts, m.theme.RenderPill(head, m.theme.TabActive))
			} else if showB {
				parts = append(parts, " "+m.theme.TabInactive.Render(head)+" "+ts.bSty.Render(ts.badge))
			} else {
				parts = append(parts, " "+m.theme.TabInactive.Render(head))
			}
		}
		return strings.Join(parts, gap)
	}

	// Pick the richest tab bar variant guaranteed to stay strictly within w columns.
	candidates := []string{
		buildStrip(true, true, true, true, false, "  "),  // Wide icons + full labels + all counts + generous gap
		buildStrip(true, true, true, true, false, " "),   // Standard icons + full labels + all counts
		buildStrip(true, false, true, true, false, " "),  // Full labels + all counts (no icons)
		buildStrip(false, true, true, true, false, " "),  // Icons + short labels + all counts
		buildStrip(false, true, false, true, false, " "), // Icons + short labels + critical Attention count only
		buildStrip(false, false, false, true, false, ""), // Short labels + critical Attention count
		buildStrip(false, true, false, true, true, " "),  // Ultra-narrow: icon+num for inactive, full label for active
	}
	leftTabs := candidates[len(candidates)-1]
	for _, cand := range candidates {
		if lipgloss.Width(cand) <= w {
			leftTabs = cand
			break
		}
	}
	if lipgloss.Width(leftTabs) > w {
		leftTabs = TruncateStyled(leftTabs, w, ascii)
	}

	// Optional subtle right cue when ample space remains (never causes wrap).
	rightHint := ""
	if !m.viewingLatest {
		rightHint = m.theme.Yellow.Render(SanitizeText("[7] switch run", ascii))
	} else if m.query != "" {
		rightHint = m.theme.Cyan.Render(IconPrefix(ic.Search, ClipRunes(m.query, 18, ascii)))
	}
	if rightHint != "" && lipgloss.Width(leftTabs)+lipgloss.Width(rightHint)+3 <= w {
		return line1 + "\n" + FitLineLeftRight(leftTabs, rightHint, w)
	}
	return line1 + "\n" + leftTabs
}

func (m ReportModel) renderHelpOverlay(w, bodyH int) string {
	ic := m.theme.Icons
	lines := []string{
		m.theme.LaneHdr.Render(IconPrefix(ic.TabOverview, "GLOBAL NAVIGATION")),
		"  1–7 / Tab / ←→    Switch tabs (Overview, Changes, Attention, Steps, Logs, Apps, History)",
		"  ↑/↓ or j/k        Move cursor or scroll viewport",
		"  PgUp/PgDn, g/G    Page scroll or jump to top / bottom",
		"  Enter / Space     Inspect, primary action (Attention), expand drawer, or toggle selection",
		"  /                 Live filter (Changes, Steps, Logs, Apps); Esc clears",
		"  :                 Open fuzzy Command Palette (doctor, diff, tabs, actions)",
		"  Esc               Clear search -> clear selection -> return to Overview",
		"",
		m.theme.LaneHdr.Render(IconPrefix(ic.Palette, "INTERACTIVE ACTIONS")),
		"  a / A             Adopt selected app(s) via Homebrew Cask (Attention, Apps) / select all",
		"  u                 Quit, upgrade cached deferred cask & reopen (Attention tab)",
		"  p                 Pin Homebrew formula or ignore cask (Changes tab)",
		"  r / R             Retry step / retry all issues (Attention, Steps) or rescan Apps",
		"  d                 Toggle multi-run Changelog Diff (History tab)",
		"  o                 Open Software Update, Sparkle URL, or reveal App in Finder (Apps tab)",
		"  l                 Jump directly to the selected step's logs",
		"  c / y             Copy full Markdown report / copy selected fix command",
		"  e                 Open full log file in $PAGER (less)",
		"  s / f             Sort / filter (Steps, Apps); [ / ] switch step (Logs); E toggle all (Changes)",
		"  q / Ctrl+C        Exit report",
	}
	viewH := bodyH - 2
	maxOff := maxInt(0, len(lines)-viewH)
	scroll := minInt(m.helpScroll, maxOff)
	vis := slicePlain(lines, scroll, viewH)
	meta := "? or Esc close"
	if maxOff > 0 {
		meta = fmt.Sprintf("↑/↓ scroll (%d/%d) · ?/Esc close", scroll+1, maxOff+1)
	}
	return padToHeight(RenderTitledCard(IconPrefix(ic.Brand, "Keyboard Shortcuts"), meta, vis, w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme), bodyH)
}

func (m ReportModel) renderBottomBar(w int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons

	// Overlay-specific footers so bottom bar NEVER shows stale tab hints while an overlay is open!
	if m.showPalette {
		left := m.theme.Subtle.Render(SanitizeText("↑/↓ select · Enter run command · type to filter · Esc close", ascii))
		right := m.theme.Cyan.Render("[Esc] close")
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showDoctor {
		left := m.theme.Subtle.Render(SanitizeText("↑/↓ scroll · r re-run checks · y copy first fix · Esc return", ascii))
		right := m.theme.Cyan.Render("[Esc] return")
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showHelp {
		left := m.theme.Subtle.Render(SanitizeText("↑/↓ scroll · ? or Esc close shortcuts", ascii))
		right := m.theme.Cyan.Render("[Esc] close")
		return RenderShellFooter(m.theme, left, right, w)
	}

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

	exitHint := "q receipt"
	if m.actions.Standalone {
		exitHint = "q quit"
	}
	var hints string
	switch m.activeTab {
	case tabOverview:
		hints = "↑/↓ scroll · Enter inspect · c copy md · o Software Update · " + exitHint
	case tabChanges:
		hints = "↑/↓ nav · Enter toggle · E all · / filter · p pin · l logs · y copy · " + exitHint
	case tabAttention:
		hints = "↑/↓ nav · Enter act · u upgrade · a adopt · r retry · o open · l logs · y copy · " + exitHint
	case tabSteps:
		hints = "↑/↓ nav · Enter drawer · s sort · f filter · / search · r retry · l logs · " + exitHint
	case tabLogs:
		hints = "[/] step · ↑/↓ scroll · / search · n/N match · w wrap · e pager · " + exitHint
	case tabApps:
		hints = "Space select · A all · a adopt · o open/reveal · f filter · / search · R rescan · " + exitHint
	case tabHistory:
		hints = "↑/↓ nav · Enter load run · d changelog diff · " + exitHint
	}
	right := m.theme.Cyan.Render(IconPrefix(ic.Palette, "[:] palette")) + "  " + m.theme.Subtle.Render("[?] help")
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
		msg := fmt.Sprintf("  ↓ %d more lines (scroll with ↑/↓ or press 2–7 for full tabs)", maxOff-scroll)
		vis[len(vis)-1] = theme.Subtle.Render(SanitizeText(msg, theme.IsASCII()))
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
