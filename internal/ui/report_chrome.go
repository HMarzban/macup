package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type tabSpan struct {
	id       reportTab
	startCol int
	endCol   int
	active   bool
}

type tabBarLayout struct {
	tabLine  string
	railLine string
	spans    []tabSpan
}

func (m ReportModel) computeTabBar(w int) tabBarLayout {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons

	appsBadgeN := 0
	if m.appsLoaded && len(m.appsList) > 0 {
		outdatedN, unmanagedN := 0, 0
		for _, a := range m.appsList {
			if a.HomebrewCask == "" || !m.appsAdopted[a.HomebrewCask] {
				unmanagedN++
				if a.Outdated {
					outdatedN++
				}
			}
		}
		if outdatedN > 0 {
			appsBadgeN = outdatedN
		} else {
			appsBadgeN = unmanagedN
		}
	}

	attnPill := m.theme.PillSoftWarn
	if len(m.rec.Failures) > 0 {
		attnPill = m.theme.PillSoftDanger
	}

	type tabItem struct {
		id       reportTab
		icon     string
		num      string
		wide     string
		short    string
		badge    string
		critical bool
		bPill    lipgloss.Style
		bText    lipgloss.Style
	}
	nzBadge := func(n int) string {
		if n <= 0 {
			return ""
		}
		return fmt.Sprintf("%d", n)
	}
	specs := []tabItem{
		{tabOverview, ic.TabOverview, "1", "Overview", "Over", "", false, m.theme.PillTag, m.theme.Dim},
		{tabChanges, ic.TabChanges, "2", "Changes", "Chg", nzBadge(m.digest.TotalChanges), false, m.theme.PillSoftOK, m.theme.GreenBold},
		{tabAttention, ic.TabAttention, "3", "Attention", "Attn", nzBadge(m.digest.UnresolvedAttn), m.digest.UnresolvedAttn > 0, attnPill, m.theme.YellowB},
		{tabSteps, ic.TabSteps, "4", "Steps", "Step", "", false, m.theme.PillTag, m.theme.Dim},
		{tabLogs, ic.TabLogs, "5", "Logs", "Logs", "", false, m.theme.PillTag, m.theme.Dim},
		{tabApps, ic.TabApps, "6", "Apps", "Apps", nzBadge(appsBadgeN), false, m.theme.PillInfo, m.theme.CyanBold},
		{tabHistory, ic.TabHistory, "7", "History", "Hist", "", false, m.theme.PillTag, m.theme.Dim},
	}

	buildStrip := func(useWide, showIcons, showAllBadges, showCriticalOnly, compactInactive bool, gapW int) (string, []tabSpan) {
		var parts []string
		spans := make([]tabSpan, 0, len(specs))
		cur := 0
		for _, ts := range specs {
			isAct := ts.id == m.activeTab
			lbl := ts.short
			if useWide || (compactInactive && isAct) {
				lbl = ts.wide
			}
			showB := ts.badge != "" && (showAllBadges || (showCriticalOnly && ts.critical))

			var seg string
			if m.theme.Mode != ModeColor {
				head := ts.num
				if !(compactInactive && !isAct) {
					head += " " + lbl
				}
				if showIcons && ts.icon != "" && !ascii {
					head = ts.num + " " + ts.icon + " " + lbl
					if compactInactive && !isAct {
						head = ts.num + " " + ts.icon
					}
				}
				if showB {
					head += " (" + ts.badge + ")"
				}
				if isAct {
					seg = m.theme.RenderPill(head, m.theme.TabActive)
				} else {
					seg = " " + m.theme.TabInactive.Render(head) + " "
				}
			} else if isAct {
				labelPart := ts.num + " " + lbl
				if showIcons && ts.icon != "" {
					labelPart = ts.num + " " + ts.icon + " " + lbl
				}
				if showB {
					seg = m.theme.TabActive.Render(" "+labelPart+" ") + ts.bText.Background(m.theme.TabActive.GetBackground()).Render(ts.badge+" ")
				} else {
					seg = m.theme.TabActive.Render(" " + labelPart + " ")
				}
			} else {
				iconLbl := lbl
				if compactInactive {
					iconLbl = ""
				}
				if showIcons && ts.icon != "" {
					if iconLbl != "" {
						iconLbl = ts.icon + " " + iconLbl
					} else {
						iconLbl = ts.icon
					}
				}
				seg = " " + m.theme.Subtle.Render(ts.num)
				if iconLbl != "" {
					seg += " " + m.theme.TabInactive.Render(iconLbl)
				}
				if showB {
					seg += " " + ts.bPill.Render(" "+ts.badge+" ")
				}
				seg += " "
			}
			sw := lipgloss.Width(seg)
			spans = append(spans, tabSpan{id: ts.id, startCol: cur, endCol: cur + sw, active: isAct})
			parts = append(parts, seg)
			cur += sw + gapW
		}
		return strings.Join(parts, strings.Repeat(" ", gapW)), spans
	}

	type variant struct {
		wide, icons, allB, critB, compact bool
		gap                               int
	}
	variants := []variant{
		{true, true, true, true, false, 1},
		{true, true, true, true, false, 0},
		{true, false, true, true, false, 1},
		{false, true, true, true, false, 1},
		{false, true, false, true, false, 1},
		{false, false, false, true, false, 0},
		{false, true, false, true, true, 1},
	}

	tabLine, spans := buildStrip(false, true, false, true, true, 0)
	for _, v := range variants {
		cand, sp := buildStrip(v.wide, v.icons, v.allB, v.critB, v.compact, v.gap)
		if lipgloss.Width(cand) <= w {
			tabLine, spans = cand, sp
			break
		}
	}
	if lipgloss.Width(tabLine) > w {
		tabLine = TruncateStyled(tabLine, w, ascii)
	}

	// Build continuous baseline rail with bright cyan active underline indicator!
	railCh, actCh := "─", "━"
	if ascii {
		railCh, actCh = "-", "="
	}
	var rail strings.Builder
	pos := 0
	for _, sp := range spans {
		if sp.startCol >= w {
			break
		}
		if sp.startCol > pos {
			rail.WriteString(m.theme.Border.Render(strings.Repeat(railCh, sp.startCol-pos)))
			pos = sp.startCol
		}
		end := minInt(w, sp.endCol)
		if end > pos {
			if sp.active {
				rail.WriteString(m.theme.CyanBold.Render(strings.Repeat(actCh, end-pos)))
			} else {
				rail.WriteString(m.theme.Border.Render(strings.Repeat(railCh, end-pos)))
			}
			pos = end
		}
	}
	if pos < w {
		rail.WriteString(m.theme.Border.Render(strings.Repeat(railCh, w-pos)))
	}

	// Optional subtle right cue on the tab line when ample space remains (never causes wrap).
	rightHint := ""
	if !m.viewingLatest {
		rightHint = m.theme.RenderPill(fmt.Sprintf("RUN #%d · [7] switch", m.viewingRunNum), m.theme.PillSoftWarn)
	} else if m.query != "" && !m.searching {
		rightHint = m.theme.RenderPill(IconPrefix(ic.Search, ClipRunes(m.query, 18, ascii)), m.theme.PillInfo)
	}
	if rightHint != "" && lipgloss.Width(tabLine)+lipgloss.Width(rightHint)+3 <= w {
		tabLine = FitLineLeftRight(tabLine, rightHint, w)
	}

	return tabBarLayout{tabLine: tabLine, railLine: rail.String(), spans: spans}
}

// renderTopBar renders the unified 3-line Top Chrome:
//   Row 1: Persistent Masthead (brand + status pill + parallel pill | metadata)
//   Row 2: Connected 7-Tab Menu with semantic icons & soft count pills
//   Row 3: Continuous baseline rail with cyan active tab indicator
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
	tb := m.computeTabBar(w)
	return line1 + "\n" + tb.tabLine + "\n" + tb.railLine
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
		"  :                 Open fuzzy Command Palette (autopilot, rollback, settings, doctor, diff)",
		"  P                 Open Autopilot Control Plane (mode, pause/resume, live macOS guards)",
		"  S                 Open Preferences & Theme Studio (6 themes, icons, density, autopilot)",
		"  Esc               Clear search -> clear selection -> return to Overview",
		"",
		m.theme.LaneHdr.Render(IconPrefix(ic.Palette, "INTERACTIVE ACTIONS & SMART RULES")),
		"  a / A             Adopt selected app(s) via Homebrew Cask (Attention, Apps) / select all",
		"  u / U             Upgrade single deferred item / batch apply all N cached updates",
		"  z / Z             Snooze item (7d or until next version) / toggle showing snoozed (Attention)",
		"  t                 Cycle Autopilot trust policy (default -> always-auto -> manual-only)",
		"  p                 Pin/ignore Homebrew formula, cask, or unmanaged app (Tabs 2, 3, 6)",
		"  m                 Migrate deprecated package -> replacement safely (Attention tab)",
		"  b                 Open Rollback & Version Inspector (Changes & History tabs)",
		"  r / R             Retry step / retry all issues (Attention, Steps) or rescan Apps",
		"  d                 Toggle multi-run Changelog Diff (History tab)",
		"  o                 Open Software Update, Sparkle URL, or reveal App in Finder (Apps tab)",
		"  l                 Jump directly to the selected step's logs",
		"  c / y             Copy full Markdown report / copy selected fix command",
		"  e                 Open full log file in $PAGER (less)",
		"  s / f             Sort / filter (Steps, Apps); [ / ] switch step (Logs); E toggle all (Changes)",
		"  q / Ctrl+C        Exit report",
	}
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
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
	kh := func(k, l string) string { return m.theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return m.theme.RenderKeyHint(k, l, true) }

	// Overlay-specific keycap footers so bottom bar NEVER shows stale tab hints!
	if m.showArcade {
		right := kh("Esc", "back to report")
		left := FitKeyHints([]string{kh("←/→ or a/d", "steer"), kh("Space", "pause"), kh("r", "restart"), kh("click", "nudge")}, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showSettings {
		right := kh("Esc", "close")
		left := FitKeyHints([]string{kh("↑/↓", "nav"), kh("←/→ Space", "change"), kha("s", "save config.toml"), kh("r", "defaults")}, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showAutopilot {
		right := kh("Esc", "close")
		pauseLbl := "pause"
		if m.autopilotMod.Snapshot().Paused {
			pauseLbl = "resume"
		}
		hints := []string{kha("m/←→", "mode"), kh("p", pauseLbl), kh("r", "run now"), kh("g", "guards")}
		if len(m.autopilotMod.Snapshot().Staged) > 0 || m.digest.CachedReadyCount > 0 {
			hints = append(hints, kha("U", "flush"))
		}
		hints = append(hints, kh("S", "settings"), kh("b", "rollbacks"))
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showRollback {
		right := kh("Esc", "close")
		hints := []string{kh("↑/↓", "select"), kha("Enter", "rollback"), kh("u", "un-quarantine")}
		if m.rollbackFilter != "" {
			hints = append(hints, kh("a", "show all"))
		}
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showPalette {
		right := kh("Esc", "close")
		left := FitKeyHints([]string{kh("↑/↓", "select"), kha("Enter", "run command"), kh("type", "fuzzy filter")}, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showDoctor {
		right := kh("Esc", "return")
		left := FitKeyHints([]string{kh("↑/↓", "scroll"), kh("r", "re-run"), kh("y", "copy fix")}, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showHelp {
		right := kh("Esc", "close")
		left := FitKeyHints([]string{kh("↑/↓", "scroll"), kh("?", "toggle")}, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w)
	}

	if m.confirm.kind != confirmNone {
		return RenderShellFooter(m.theme, m.theme.YellowB.Render(ClipRunes(SanitizeText(m.confirm.prompt, ascii), w, ascii)), "", w)
	}
	if m.searching {
		right := kh("Esc", "clear")
		left := FitKeyHints([]string{kha("Enter", "apply filter"), kh("type", "live search")}, w-lipgloss.Width(right)-3)
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.toastText != "" {
		sty := m.theme.ToastOK
		if m.toastWarn {
			sty = m.theme.ToastWarn
		}
		return RenderShellFooter(m.theme, sty.Render(ClipRunes(SanitizeText(m.toastText, ascii), w, ascii)), "", w)
	}

	exitLbl := "receipt"
	if m.actions.Standalone {
		exitLbl = "quit"
	}
	var hints []string
	switch m.activeTab {
	case tabOverview:
		hints = []string{kh("↑/↓", "scroll"), kha("Enter", "inspect")}
		if m.digest.CachedReadyCount >= 2 {
			hints = append(hints, kha("U", fmt.Sprintf("apply %d", m.digest.CachedReadyCount)))
		}
		for _, it := range m.visibleAttentionItems() {
			if it.Kind == AttnDeferred && !it.Resolved && fallbackStr(it.PackageName, it.HomebrewCask) != "" {
				hints = append(hints, kh("u", "upgrade"))
				break
			}
		}
		hints = append(hints, kh("P", "autopilot"), kh("c", "copy md"), kh("q", exitLbl))
	case tabChanges:
		hints = []string{kh("↑/↓", "nav"), kh("Enter", "toggle"), kh("p", "pin"), kh("t", "policy"), kh("b", "rollback"), kh("/", "filter"), kh("l", "logs"), kh("q", exitLbl)}
	case tabAttention:
		hints = []string{kh("↑/↓", "nav"), kha("Enter", "act"), kh("u", "upgrade")}
		if m.digest.CachedReadyCount >= 2 {
			hints = append(hints, kha("U", fmt.Sprintf("apply %d", m.digest.CachedReadyCount)))
		}
		hints = append(hints, kh("z", "snooze"), kh("t", "policy"), kh("p", "pin"), kh("a", "adopt"), kh("r", "retry"))
		if m.digest.SnoozedAttn > 0 {
			hints = append(hints, kh("Z", "snoozed"))
		}
	case tabSteps:
		hints = []string{kh("↑/↓", "nav"), kh("Enter", "drawer"), kh("s", "sort"), kh("f", "filter"), kh("/", "search"), kh("r", "retry"), kh("l", "logs")}
	case tabLogs:
		hints = []string{kh("[/]", "step"), kh("↑/↓", "scroll"), kh("/", "search"), kh("n/N", "match"), kh("w", "wrap"), kh("e", "pager")}
	case tabApps:
		hints = []string{kh("Space", "select"), kh("A", "all"), kha("Enter/a", "approve"), kh("t", "policy"), kh("z", "snooze"), kh("p", "ignore"), kh("o", "reveal"), kh("R", "rescan")}
	case tabHistory:
		hints = []string{kh("↑/↓", "nav"), kha("Enter", "load run"), kh("d", "changelog diff"), kh("b", "rollback"), kh("q", exitLbl)}
	}
	right := kha(":", "palette") + "   " + kh("?", "help")
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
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
	if scroll > 0 && len(vis) > 1 {
		topMsg := fmt.Sprintf("  ↑ %s above (↑/↓ scroll · g top)", pluralStr(scroll, "line", "lines"))
		vis[0] = theme.Subtle.Render(SanitizeText(topMsg, theme.IsASCII()))
	}
	if scroll < maxOff && len(vis) > 0 {
		msg := fmt.Sprintf("  ↓ %s (scroll with ↑/↓ or press 2–7 for full tabs)", pluralStr(maxOff-scroll, "more line", "more lines"))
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
