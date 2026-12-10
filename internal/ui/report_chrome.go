package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

type tabSpan struct {
	id       reportTab
	startCol int
	endCol   int
	active   bool
}

type tabBarLayout struct {
	tabLine       string
	railLine      string
	spans         []tabSpan
	relaunchStart int
	relaunchEnd   int
}

func (m ReportModel) computeTabBar(w int) tabBarLayout {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons

	appsBadgeN := 0
	if m.appsLoaded && len(m.appsList) > 0 {
		unmanagedN, _, outdatedN := m.appsCounts()
		if outdatedN > 0 {
			appsBadgeN = outdatedN
		} else {
			appsBadgeN = unmanagedN
		}
	}

	attnPill := m.theme.PillSoftWarn
	attnText := m.theme.YellowB
	if len(m.rec.Failures) > 0 || m.digest.SecurityAttn > 0 {
		attnPill = m.theme.PillSoftDanger
		attnText = m.theme.RedBold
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
		{tabAttention, ic.TabAttention, "3", "Attention", "Attn", nzBadge(m.digest.UnresolvedAttn), m.digest.UnresolvedAttn > 0, attnPill, attnText},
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
	isRelaunchPill := false
	if !m.viewingLatest {
		rightHint = m.theme.RenderPill(fmt.Sprintf("RUN #%d · [7] switch", m.viewingRunNum), m.theme.PillSoftWarn)
	} else if m.query != "" && !m.searching {
		rightHint = m.theme.RenderPill(IconPrefix(ic.Search, ClipRunes(m.query, 18, ascii)), m.theme.PillInfo)
	} else if m.actions.CanRelaunch {
		if m.isDryRun() {
			rightHint = m.theme.RenderPill("x update", m.theme.PillOK)
		} else {
			rightHint = m.theme.RenderPill("x run", m.theme.PillAction)
		}
		isRelaunchPill = true
	}
	relaunchStart, relaunchEnd := -1, -1
	if rightHint != "" {
		rw := lipgloss.Width(rightHint)
		if lipgloss.Width(tabLine)+rw+3 <= w {
			tabLine = FitLineLeftRight(tabLine, rightHint, w)
			if isRelaunchPill {
				relaunchStart = w - rw
				relaunchEnd = w
			}
		}
	}

	return tabBarLayout{
		tabLine:       tabLine,
		railLine:      rail.String(),
		spans:         spans,
		relaunchStart: relaunchStart,
		relaunchEnd:   relaunchEnd,
	}
}

// renderTopBar renders the unified 3-line Top Chrome:
//
//	Row 1: Persistent Masthead (brand + status pill + parallel pill | metadata)
//	Row 2: Connected 7-Tab Menu with semantic icons & soft count pills
//	Row 3: Continuous baseline rail with cyan active tab indicator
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

func (m ReportModel) helpOverlayLines() []string {
	ic := m.theme.Icons
	return []string{
		m.theme.LaneHdr.Render(IconPrefix(ic.TabOverview, "GLOBAL NAVIGATION")),
		"  1–7 / Tab / ←→    Switch tabs (Overview, Changes, Attention, Steps, Logs, Apps, History)",
		"  ↑/↓ or j/k        Move cursor or scroll viewport",
		"  PgUp/PgDn, g/G    Page scroll or jump to top / bottom",
		"  Enter / Space     Inspect, primary action (Attention), expand drawer, or toggle selection",
		"  /                 Live filter (Changes, Steps, Logs, Apps); Esc clears",
		"  :                 Open fuzzy Command Palette (autopilot, rollback, settings, doctor, diff)",
		"  P                 Open Autopilot Control Plane (mode, pause/resume, live macOS guards)",
		"  S                 Open Preferences & Theme Studio (6 themes, icons, density, autopilot)",
		"  D                 Run macup doctor (environment, PATH, TLS & Workbrew self-check)",
		"  Esc               Clear search -> clear selection -> return to Overview",
		"",
		m.theme.LaneHdr.Render(IconPrefix(ic.Palette, "INTERACTIVE ACTIONS & SMART RULES")),
		"  a / A             Adopt selected app(s) via Homebrew Cask (Attention, Apps) / select all",
		"  u / U             Upgrade single deferred item / batch apply all N cached updates",
		"  z / Z             Snooze item (7d or until next version) / toggle showing snoozed (Attention)",
		"  t                 Cycle Autopilot trust policy (default -> always-auto -> manual-only)",
		"  p                 Pin/ignore Homebrew formula, cask, or unmanaged app (Tabs 2, 3, 6)",
		"  m                 Migrate deprecated package -> replacement safely (Attention tab)",
		"  b                 Open Rollback & Version Inspector (Changes, Attention rollbacks, History, Autopilot)",
		"  r / R             Retry (or dry-run re-check) step / smart-retry failed & net drops, or rescan Apps",
		"  x                 Run macup again (update all, dry-run check, or Step Picker)",
		"  d                 Toggle multi-run Changelog Diff (History tab)",
		"  n                 View on-demand release notes for selected package/app (Changes, Attention, Apps)",
		"  o                 Open Software Update, security advisory, Sparkle URL, or reveal App in Finder",
		"  l                 Jump directly to the selected step's logs",
		"  c / y             Copy full Markdown report / copy selected fix command",
		"  e                 Open full log file in $PAGER (less)",
		"  s / f             Sort (Steps) / filter (Steps, Apps); [ / ] switch step (Logs); E toggle all (Changes)",
		"  q / Ctrl+C        Exit report",
	}
}

func (m ReportModel) helpMaxScroll() int {
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	return maxInt(0, len(m.helpOverlayLines())-viewH)
}

func (m ReportModel) renderHelpOverlay(w, bodyH int) string {
	ic := m.theme.Icons
	lines := m.helpOverlayLines()
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
	maxOff := maxInt(0, len(lines)-viewH)
	scroll := clampScroll(m.helpScroll, len(lines), viewH)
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
		return m.arcade.RenderFooter(m.theme, "back to report", w)
	}
	if m.showSettings {
		right := kh("Esc", "close")
		hints := []string{kh("↑/↓", "nav")}
		if m.settingsMod.cursor >= 0 && m.settingsMod.cursor < len(m.settingsMod.rows) && m.settingsMod.rows[m.settingsMod.cursor].id != "font_info" {
			hints = append(hints, kh("←/→ Space", "change"))
		}
		if m.settingsMod.dirty {
			hints = append(hints, kha("s", "save config.toml"))
		} else {
			hints = append(hints, kh("s", "save"))
		}
		hints = append(hints, kh("r", "defaults"))
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.showAutopilot {
		right := kh("Esc", "close")
		snap := m.autopilotMod.Snapshot()
		pauseLbl := "pause"
		if snap.Paused {
			pauseLbl = "resume"
		}
		hints := []string{kha("m/←→", "mode")}
		if config.NormalizeScheduleMode(snap.Mode) != "off" {
			hints = append(hints, kh("p", pauseLbl), kh("r", "run now"))
		}
		hints = append(hints, kh("g", "guards"))
		if len(snap.Staged) > 0 || m.digest.CachedReadyCount > 0 {
			hints = append(hints, kha("U", "flush"))
		}
		hints = append(hints, kh("S", "settings"))
		if m.actions.LoadRollbacks != nil {
			hints = append(hints, kh("b", "rollbacks"))
		}
		left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(m.theme, left, right, w)
	}
	if m.notes.open {
		return m.renderNotesFooter(w)
	}
	if m.showRollback {
		right := kh("Esc", "close")
		recs := m.filteredRollbacks()
		var hints []string
		if len(recs) > 0 {
			hints = append(hints, kh("↑/↓", "select"), kha("Enter", "rollback"))
			if m.actions.ClearQuarantine != nil && m.rollbackCur >= 0 && m.rollbackCur < len(recs) {
				if _, isQ := m.isRollbackQuarantined(recs[m.rollbackCur]); isQ {
					hints = append(hints, kh("u", "un-quarantine"))
				}
			}
		}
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
		hints := []string{kh("↑/↓", "scroll")}
		if m.actions.RunDoctor != nil {
			hints = append(hints, kh("r", "re-run"))
		}
		for _, c := range m.doctorRep.Checks {
			if c.Fix != "" && c.Status != state.StatusOK {
				hints = append(hints, kh("y", "copy fix"))
				break
			}
		}
		left := FitKeyHints(hints, w-lipgloss.Width(right)-3)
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
	retryHint := func(primary []string, netOnly bool) string {
		hasNet := len(m.digest.NetFailStepIDs) > 0
		verb := m.retryVerb()
		if netOnly && hasNet {
			return kha("R", fmt.Sprintf("%s %d net", verb, len(m.digest.NetFailStepIDs)))
		}
		return m.theme.RenderKeyHint("R", fmt.Sprintf("%s %d", verb, len(primary)), hasNet)
	}
	var hints []string
	switch m.activeTab {
	case tabOverview:
		if len(m.overviewLines(w, m.bodyHeight())) > m.bodyHeight() {
			hints = append(hints, kh("↑/↓", "scroll"))
		}
		hints = append(hints, kha("Enter", "inspect"))
		if m.digest.CachedReadyCount >= 2 {
			hints = append(hints, kha("U", fmt.Sprintf("apply %d", m.digest.CachedReadyCount)))
		}
		for _, it := range m.visibleAttentionItems() {
			if it.canDirectUpgrade() && !it.Snoozed {
				hints = append(hints, kh("u", "upgrade"))
				break
			}
		}
		if primary, _, netOnly := m.retryTargets(); len(primary) > 0 && m.actions.BuildRetryExec != nil {
			hints = append(hints, retryHint(primary, netOnly))
		}
		if m.autopilotSnap != nil || m.actions.LoadAutopilot != nil {
			hints = append(hints, kh("P", "autopilot"))
		}
		if m.actions.CanRelaunch {
			if m.isDryRun() {
				hints = append(hints, kha("x", "update"))
			} else {
				hints = append(hints, kh("x", "run"))
			}
		}
		hints = append(hints, kh("c", "copy md"), kh("q", exitLbl))

	case tabChanges:
		if m.digest.TotalChanges == 0 {
			if len(m.digest.AllCurrent) > 0 {
				hints = append(hints, kh("↑/↓", "scroll"))
			}
			if m.actions.LoadRollbacks != nil {
				hints = append(hints, kh("b", "rollback"))
			}
			hints = append(hints, kh("q", exitLbl))
		} else {
			hints = append(hints, kh("↑/↓", "nav"))
			if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) {
				r := m.chgRows[m.chgCursor]
				if r.isGroup {
					lbl := "collapse"
					if m.chgCollapsed[r.group] {
						lbl = "expand"
					}
					hints = append(hints, kh("Enter", lbl), kh("E", "all"))
				} else {
					if changeKindForGroup(r.group) != "" && r.change.Name != "" {
						if m.canOpenReleaseNotes() {
							hints = append(hints, kh("n", "notes"))
						}
						hints = append(hints, kh("p", "pin"), kh("t", "policy"))
						if m.actions.LoadRollbacks != nil {
							hints = append(hints, kh("b", "rollback"))
						}
					}
					if r.stepID != "" {
						hints = append(hints, kh("l", "logs"))
					}
					hints = append(hints, kh("y", "copy"))
				}
			}
			hints = append(hints, kh("/", "filter"), kh("q", exitLbl))
		}

	case tabAttention:
		items := m.visibleAttentionItems()
		if len(items) == 0 {
			if m.digest.SnoozedAttn > 0 {
				lbl := "show snoozed"
				if m.showSnoozed {
					lbl = "hide snoozed"
				}
				hints = append(hints, kh("Z", lbl))
			}
			hints = append(hints, kh("q", exitLbl))
		} else {
			hints = append(hints, kh("↑/↓", "nav"))
			if m.attnCursor >= 0 && m.attnCursor < len(items) {
				it := items[m.attnCursor]
				addedRollback := false
				addedCopy := false
				if !it.Resolved {
					switch {
					case it.TeamIDMismatch && it.AutoRolledBack && m.actions.LoadRollbacks != nil:
						hints = append(hints, kha("b", "rollback"))
						addedRollback = true
						if it.StepID != "" && m.actions.BuildRetryExec != nil {
							hints = append(hints, kh("r", m.retryVerb()))
						}
					case it.Kind == AttnDeferred && it.BundleIDMismatch:
						if len(it.FixCommands) > 0 {
							hints = append(hints, kha("y", "copy unlink"))
							addedCopy = true
						}
					case it.Kind == AttnDeferred && it.Replacement != "" && !it.MDMManaged:
						hints = append(hints, kha("m", "migrate"))
					case it.canDirectUpgrade():
						hints = append(hints, kha("u", "upgrade"))
					case it.Kind == AttnSparkle && it.HomebrewCask != "":
						hints = append(hints, kha("a", "adopt"))
					case it.Kind == AttnMacOS && it.AdvisoryOnly && it.AdvisoryURL != "":
						hints = append(hints, kha("o", "advisory"))
					case it.Kind == AttnMacOS || (it.Kind == AttnSparkle && it.DownloadURL != ""):
						hints = append(hints, kha("o", "open"))
					case it.AutoRolledBack && m.actions.LoadRollbacks != nil:
						hints = append(hints, kha("b", "rollback"))
						addedRollback = true
					case it.StepID != "" && m.actions.BuildRetryExec != nil:
						hints = append(hints, kha("r", m.retryVerb()))
					}
				}
				if it.AutoRolledBack && m.actions.LoadRollbacks != nil && !addedRollback {
					hints = append(hints, kh("b", "rollback"))
				}
				if m.digest.CachedReadyCount >= 2 {
					hints = append(hints, kha("U", fmt.Sprintf("apply %d", m.digest.CachedReadyCount)))
				}
				if primary, _, netOnly := m.retryTargets(); len(primary) > 0 && m.actions.BuildRetryExec != nil {
					soleFocused := len(primary) == 1 && !it.Resolved &&
						(it.Kind == AttnFail || it.Kind == AttnWarn) && it.StepID == primary[0]
					if len(primary) >= 2 || !soleFocused {
						hints = append(hints, retryHint(primary, netOnly))
					}
				}
				if (it.Kind == AttnDeferred || it.Kind == AttnSecurity) && it.AdvisoryURL != "" {
					hints = append(hints, kh("o", "advisory"))
				}
				if m.canOpenReleaseNotes() {
					hints = append(hints, kh("n", "notes"))
				}
				if it.RuleKey != "" {
					zLbl := "snooze"
					if it.Snoozed {
						zLbl = "unsnooze"
					}
					if it.MDMManaged || it.AdvisoryOnly {
						hints = append(hints, kh("z", zLbl))
					} else {
						hints = append(hints, kh("z", zLbl), kh("t", "policy"), kh("p", "pin"))
					}
				}
				if it.StepID != "" {
					hints = append(hints, kh("l", "logs"))
				}
				if len(it.FixCommands) > 0 && !addedCopy {
					hints = append(hints, kh("y", "copy"))
				}
			}
			if m.digest.SnoozedAttn > 0 {
				hints = append(hints, kh("Z", "snoozed"))
			}
		}

	case tabSteps:
		steps := m.filteredSteps()
		if len(steps) > 0 {
			hints = append(hints, kh("↑/↓", "nav"))
			if m.stepCursor >= 0 && m.stepCursor < len(steps) {
				st := steps[m.stepCursor]
				if len(st.Changes) > 0 || len(st.Problems) > 0 || len(st.Details) > 0 || st.Retries > 0 {
					hints = append(hints, kh("Enter", "drawer"))
				}
			}
			hints = append(hints, kh("s", "sort"), kh("f", "filter"), kh("/", "search"))
			if m.actions.BuildRetryExec != nil {
				hints = append(hints, kh("r", m.retryVerb()))
			}
			hints = append(hints, kh("l", "logs"))
		} else {
			hints = append(hints, kh("s", "sort"), kh("f", "filter"))
			if m.query != "" {
				hints = append(hints, kh("Esc", "clear"))
			}
			hints = append(hints, kh("q", exitLbl))
		}

	case tabLogs:
		if len(m.logStepList) > 1 {
			hints = append(hints, kh("[/]", "step"))
		}
		if len(m.currentLogLines()) > 0 {
			hints = append(hints, kh("↑/↓", "scroll"))
		}
		hints = append(hints, kh("/", "search"))
		if len(m.logMatchIdx) > 0 {
			hints = append(hints, kh("n/N", "match"))
		}
		hints = append(hints, kh("w", "wrap"))
		if m.rec.LogPath != "" {
			hints = append(hints, kh("e", "pager"))
		}

	case tabApps:
		apps := m.filteredApps()
		if m.appsLoading || len(apps) == 0 {
			if m.appsFilter != appsFilterAll {
				hints = append(hints, kh("f", "filter"))
			}
			if m.query != "" {
				hints = append(hints, kh("Esc", "clear"))
			}
			hints = append(hints, kh("R", "rescan"), kh("q", exitLbl))
		} else {
			selN := len(m.selectedAppTargets())
			hasAdoptable := false
			for _, a := range apps {
				if m.isAppAdoptable(a) {
					hasAdoptable = true
					break
				}
			}
			var curApp state.UnmanagedApp
			hasCur := m.appsCursor >= 0 && m.appsCursor < len(apps)
			if hasCur {
				curApp = apps[m.appsCursor]
			}
			curAdoptable := hasCur && m.isAppAdoptable(curApp)
			curMDM := hasCur && isAppMDM(curApp)
			if selN > 0 {
				hints = append(hints, kha("Enter/a", fmt.Sprintf("approve %d", selN)))
				if curAdoptable {
					hints = append(hints, kh("Space", "toggle"))
				}
				hints = append(hints, kh("Esc", "clear"))
			} else {
				if curAdoptable {
					hints = append(hints, kh("Space", "select"), kha("a", "approve"))
				}
				if hasAdoptable {
					hints = append(hints, kh("A", "all"))
				}
			}
			if hasCur {
				if curApp.Outdated && !curMDM {
					hints = append(hints, kh("z", "snooze"))
				}
				if curAdoptable {
					hints = append(hints, kh("t", "policy"))
				}
				if !curMDM {
					hints = append(hints, kh("p", "ignore"))
				}
				if curApp.Path != "" {
					hints = append(hints, kh("o", "reveal"))
				}
				if m.canOpenReleaseNotes() {
					hints = append(hints, kh("n", "notes"))
				}
			}
			hints = append(hints, kh("f", "filter"), kh("/", "search"), kh("R", "rescan"))
		}

	case tabHistory:
		if m.histDiffMode {
			hints = append(hints, kh("↑/↓", "scroll"), kh("d", "runs list"))
			if m.actions.LoadRollbacks != nil {
				hints = append(hints, kh("b", "rollback"))
			}
			hints = append(hints, kh("q", exitLbl))
		} else if len(m.histRuns) > 0 {
			hints = append(hints, kh("↑/↓", "nav"), kha("Enter", "load run"))
			if len(m.histRuns) >= 2 {
				hints = append(hints, kh("d", "changelog diff"))
			}
			if m.actions.LoadRollbacks != nil {
				hints = append(hints, kh("b", "rollback"))
			}
			hints = append(hints, kh("q", exitLbl))
		} else {
			if m.actions.LoadRollbacks != nil {
				hints = append(hints, kh("b", "rollback"))
			}
			hints = append(hints, kh("q", exitLbl))
		}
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
	scroll = clampScroll(scroll, len(lines), height)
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

func clampScroll(scroll, total, viewH int) int {
	maxOff := maxInt(0, total-viewH)
	if scroll > maxOff {
		scroll = maxOff
	}
	if scroll < 0 {
		scroll = 0
	}
	return scroll
}

func keepSpanVisible(startLine, endLine, scroll, total, viewH int) int {
	if endLine > startLine && endLine-startLine < viewH {
		scroll = keepCursorVisible(endLine, scroll, viewH)
	}
	scroll = keepCursorVisible(startLine, scroll, viewH)
	return clampScroll(scroll, total, viewH)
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
