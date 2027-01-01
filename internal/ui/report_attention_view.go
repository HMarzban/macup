package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/charmbracelet/lipgloss"
)

// Keep suggestions separate from the keys allowed by PlanAttentionActions.
func (it AttentionItem) recommendationLines() []string {
	return it.recommendationLinesWithState(nil)
}

func (it AttentionItem) recommendationWithState(ds *state.DaemonState) (triage.Recommendation, bool) {
	if it.Resolved || it.Snoozed || it.TeamIDMismatch || it.AutoRolledBack || it.upgradeRestriction() != "" {
		return triage.Recommendation{}, false
	}
	kind := it.PackageKind
	var ruleKeys []string
	switch it.Kind {
	case AttnMacOS:
		kind = triage.KindMacOS
		if it.IsCLT {
			kind = triage.KindCLT
		}
		ruleKeys = triage.CanonicalRuleKeys(kind, it.PackageName, "")
	case AttnSparkle:
		kind = triage.KindApp
		ruleKeys = triage.CanonicalRuleKeys(triage.KindApp, it.AppName, it.HomebrewCask)
	case AttnDeferred, AttnSecurity:
		if kind == "" {
			return triage.Recommendation{}, false
		}
		ruleKeys = triage.CanonicalRuleKeys(kind, it.PackageName, it.HomebrewCask)
	default:
		return triage.Recommendation{}, false
	}
	tags := it.RiskTags
	if it.Quarantined {
		tags = append(append([]state.RiskTag(nil), tags...), state.TagQuarantined)
	}
	r := triage.Recommend(triage.Item{
		Kind: kind, Name: it.PackageName, OldVer: it.OldVer, NewVer: it.NewVer,
		RuleKeys:    ruleKeys,
		Installable: it.canDirectUpgrade(),
		Cached:      it.Cached,
		HasKEV:      it.HasKEV, HasHighCVE: it.HasHighCVE, Pinned: it.Pinned, AdvisoryOnly: it.AdvisoryOnly,
		RiskTier: it.RiskTier, RiskTags: tags, Policy: it.Policy, DependentsCount: it.DependentsCount,
		NeedsSudo: it.NeedsSudo, Restart: it.Restart, Running: strings.Contains(strings.ToLower(it.Detail), "running"),
	}, ds)
	return r, true
}

func (it AttentionItem) recommendationLinesWithState(ds *state.DaemonState) []string {
	r, ok := it.recommendationWithState(ds)
	if !ok {
		return nil
	}
	return []string{r.Advice, r.Rollback}
}

func (it AttentionItem) isQuarantinedWith(ds *state.DaemonState) bool {
	if it.Quarantined {
		return true
	}
	if ds == nil {
		return false
	}
	var keys []string
	if it.RuleKey != "" {
		keys = append(keys, it.RuleKey)
	}
	if it.Kind == AttnSparkle {
		keys = append(keys, triage.CanonicalRuleKeys(triage.KindApp, it.AppName, it.HomebrewCask)...)
	} else if it.PackageKind != "" && it.PackageName != "" {
		keys = append(keys, triage.CanonicalRuleKeys(it.PackageKind, it.PackageName, it.HomebrewCask)...)
	}
	for _, k := range keys {
		if ds.IsQuarantined(k, it.NewVer) {
			return true
		}
	}
	return false
}

func (m ReportModel) quarantineState() *state.DaemonState {
	var entries []state.QuarantineEntry
	if m.autopilotSnap != nil && len(m.autopilotSnap.Quarantined) > 0 {
		entries = m.autopilotSnap.Quarantined
	} else if len(m.rollbackQuar) > 0 {
		entries = m.rollbackQuar
	}
	if len(entries) == 0 {
		return nil
	}
	ds := &state.DaemonState{Quarantine: make(map[string]state.QuarantineEntry, len(entries))}
	for _, q := range entries {
		if k := strings.ToLower(strings.TrimSpace(q.Key)); k != "" {
			ds.Quarantine[k] = q
		}
	}
	return ds
}

func attentionItemGlyphFor(theme Theme, it AttentionItem) (string, lipgloss.Style) {
	ic := theme.Icons
	if it.Resolved {
		return theme.StatusGlyph(state.StatusOK)
	}
	if it.Snoozed {
		return firstIcon(ic.Snooze, ic.StatusDeferred), theme.Subtle
	}
	if it.TeamIDMismatch || it.BundleIDMismatch {
		return firstIcon(ic.Blocked, ic.StatusFail), theme.RedBold
	}
	if it.HasKEV || it.HasHighCVE {
		return firstIcon(ic.Shield, ic.StatusFail), theme.RedBold
	}
	if it.MDMManaged {
		return firstIcon(ic.Lock, ic.StatusDeferred), theme.Subtle
	}
	if it.MinMacOS != "" {
		return firstIcon(ic.Blocked, ic.StatusDeferred), theme.Dim
	}
	switch it.Kind {
	case AttnFail:
		return ic.StatusFail, theme.RedBold
	case AttnSecurity:
		return firstIcon(ic.Shield, ic.StatusFail), theme.RedBold
	case AttnDeferred:
		return ic.StatusDeferred, theme.YellowB
	case AttnMacOS:
		return firstIcon(ic.Apple, ic.StatusWarn), theme.YellowB
	case AttnSparkle:
		return firstIcon(ic.TabApps, ic.StatusWarn), theme.CyanBold
	default:
		return theme.StatusGlyph(it.Severity)
	}
}

func (m ReportModel) attentionItemGlyph(it AttentionItem) (string, lipgloss.Style) {
	return attentionItemGlyphFor(m.theme, it)
}

func (m ReportModel) attentionRowTag(it AttentionItem) string {
	switch {
	case it.TeamIDMismatch:
		return m.theme.RenderPill("team-id!", m.theme.PillSoftDanger)
	case it.BundleIDMismatch:
		return m.theme.RenderPill("bundle-id!", m.theme.PillSoftDanger)
	case it.ErrorTag == "sha256!":
		return m.theme.RenderPill("sha256!", m.theme.PillSoftDanger)
	case it.IsBSI:
		return m.theme.RenderPill("BSI", m.theme.PillSoftDanger)
	case it.HasKEV:
		return m.theme.RenderPill("KEV", m.theme.PillSoftDanger)
	case it.HasHighCVE && it.Kind != AttnMacOS:
		return m.theme.RenderPill("CVE", m.theme.PillSoftDanger)
	case it.Snoozed:
		return m.theme.RenderPill("snoozed", m.theme.PillTag)
	case it.ErrorTag == "http 403":
		return m.theme.RenderPill("http 403", m.theme.PillSoftWarn)
	case it.AutoRolledBack:
		return m.theme.RenderPill("rolled-back", m.theme.PillSoftWarn)
	case it.ErrorTag == "net":
		return m.theme.RenderPill("net", m.theme.PillSoftWarn)
	case it.MDMManaged:
		return m.theme.RenderPill("mdm", m.theme.PillTag)
	case it.MinMacOS != "":
		return m.theme.RenderPill(it.MinMacOS, m.theme.PillTag)
	case it.Blocked:
		return m.theme.RenderPill("blocked", m.theme.PillTag)
	case it.Replacement != "":
		return m.theme.RenderPill("deprecated", m.theme.PillSoftWarn)
	case it.RiskTier == state.RiskHigh && it.Kind == AttnDeferred && state.IsMajorBump(it.OldVer, it.NewVer):
		return m.theme.RenderPill("MAJOR", m.theme.PillSoftDanger)
	case it.IsCLT:
		return m.theme.RenderPill("CLT", m.theme.PillInfo)
	case it.Kind == AttnDeferred && it.Cached:
		return m.theme.RenderPill("cached", m.theme.PillTag)
	default:
		return ""
	}
}

// buildNarrowAttentionLines renders the <94-col accordion and returns the exact lineToItem index
// so mouse clicks on multi-line expanded rows always target the right item.
func (m ReportModel) buildNarrowAttentionLines(items []AttentionItem, w int) (lines []string, curLineIdx int, lineToItem []int) {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	cur := m.attnCursor
	if cur >= len(items) && len(items) > 0 {
		cur = len(items) - 1
	}
	qState := m.quarantineState()
	for i, it := range items {
		sel := i == cur
		if sel {
			curLineIdx = len(lines)
		}
		g, gs := m.attentionItemGlyph(it)
		rowTag := m.attentionRowTag(it)
		tagW := lipgloss.Width(rowTag)
		maxTitle := iw - 6 - tagW
		if tagW > 0 {
			maxTitle -= 2
		}
		if maxTitle < 12 {
			rowTag = ""
			maxTitle = iw - 6
		}
		title := fitVersioned(it, maxTitle, ascii)
		switch {
		case it.Resolved || it.Snoozed:
			title = m.theme.Dim.Render(title)
		case it.Kind == AttnSparkle || it.Kind == AttnDeferred || it.Kind == AttnSecurity:
			title = ColorizeArrows(title, m.theme, m.theme.Bold)
		}
		core := gs.Render(g) + " " + title
		if rowTag != "" {
			core = FitLineLeftRight(core, rowTag, maxInt(16, iw-2))
		}
		if sel {
			lines = append(lines, m.theme.RenderHighlightRow(iw, true, core))
			lineToItem = append(lineToItem, i)
			if it.TeamIDMismatch && !it.Resolved {
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(SanitizeText(IconPrefix(ic.StatusFail, "SECURITY ROLLBACK — Signing identity changed"), ascii), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			} else if it.BundleIDMismatch && !it.Resolved {
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(SanitizeText(IconPrefix(ic.Blocked, "UPGRADE BLOCKED — On-disk app does not match this cask"), ascii), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			} else if it.HasKEV && !it.Resolved {
				kevLbl := fmt.Sprintf("KEV ALERT — %s actively exploited", strings.Join(it.ActivelyExploitedCVEs[:minInt(2, len(it.ActivelyExploitedCVEs))], ", "))
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(SanitizeText(IconPrefix(ic.Shield, kevLbl), ascii), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			} else if it.HasHighCVE && it.Kind != AttnMacOS && !it.Resolved {
				cveLbl := fmt.Sprintf("SECURITY FIX — %s", strings.Join(it.SecurityCVEs[:minInt(2, len(it.SecurityCVEs))], ", "))
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(SanitizeText(IconPrefix(ic.Shield, cveLbl), ascii), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			}
			for _, hint := range it.recommendationLinesWithState(qState) {
				lines = append(lines, "    "+m.theme.Cyan.Render(ClipRunes(SanitizeText(hint, ascii), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			}
			detLines := wrapText(it.Detail, iw-6, ascii)
			if len(detLines) > 3 {
				detLines = detLines[:3]
			}
			for _, dl := range detLines {
				lines = append(lines, "    "+m.theme.Dim.Render(dl))
				lineToItem = append(lineToItem, i)
			}
			for _, f := range it.FixCommands {
				lines = append(lines, "    "+m.theme.Cyan.Render(ClipRunes(SanitizeText(f, ascii), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
				break
			}
			// 1 inline key-hint line in narrow accordion driven directly from PlanAttentionActions.
			plan := m.planForAttentionItem(it)
			var hintBits []string
			for _, act := range plan.Enabled() {
				if act.Key == "t" || act.Key == "p" {
					continue // keep narrow accordion compact; full rules appear in footer & wide pane
				}
				hintBits = append(hintBits, fmt.Sprintf("[%s] %s", act.Key, act.FooterLabel))
			}
			if len(hintBits) > 0 {
				lines = append(lines, "    "+m.theme.Subtle.Render(FitKeyHints(hintBits, iw-4, ascii)))
				lineToItem = append(lineToItem, i)
			}
		} else {
			lines = append(lines, "  "+core)
			lineToItem = append(lineToItem, i)
		}
	}
	return lines, curLineIdx, lineToItem
}

// Scroll the entire expanded selection into view. Rendering and hit testing
// must use the same offset when guidance or security lines change its height.
func (m ReportModel) narrowAttentionViewport(items []AttentionItem, w, listH int) (lines []string, lineToItem []int, scroll int) {
	lines, start, lineToItem := m.buildNarrowAttentionLines(items, w)
	extra := len(lines) - len(items)
	scroll = keepCursorVisible(start, m.attnScroll, maxInt(1, listH-extra))
	return lines, lineToItem, scroll
}

func (m ReportModel) attentionListHeight(viewH int) (listH int, showNetDock bool) {
	if len(m.digest.NetFailStepIDs) > 0 && viewH >= 8 {
		return viewH - 2, true
	}
	return viewH, false
}

func (m ReportModel) appendAttentionNetDock(vis []string, listH, innerW int, narrow bool) []string {
	for len(vis) < listH {
		vis = append(vis, "")
	}
	ascii := m.theme.IsASCII()
	n := len(m.digest.NetFailStepIDs)
	canRetry := m.actions.StartTask != nil
	verb := m.retryVerb()
	cmdPrefix := "macup --only "
	if m.isDryRun() {
		cmdPrefix = "macup check --only "
	}
	var msg string
	switch {
	case narrow && canRetry:
		msg = pluralStr(n, "step hit a network drop", "steps hit network drops") + " — R " + verb + " once online"
	case narrow:
		msg = pluralStr(n, "step hit a network drop", "steps hit network drops") + " — " + cmdPrefix + strings.Join(m.digest.NetFailStepIDs, ",")
	case canRetry:
		msg = pluralStr(n, "network drop", "network drops") + " — R " + verb
	default:
		msg = pluralStr(n, "network drop", "network drops")
	}
	dockLine := m.theme.Yellow.Render(ClipRunes(SanitizeText(IconPrefix(m.theme.Icons.Wifi, msg), ascii), maxInt(10, innerW), ascii))
	return append(vis, RenderHairline(m.theme, maxInt(1, innerW)), dockLine)
}

func (m ReportModel) renderAttentionTab(w, bodyH int) string {
	ic := m.theme.Icons
	items := m.visibleAttentionItems()
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))

	if len(items) == 0 {
		return m.renderEmptyAttentionCard(w, viewH, bodyH)
	}

	cur := m.attnCursor
	if cur >= len(items) {
		cur = len(items) - 1
	}

	// Master-Detail split on Standard+ screens (>= 94 cols)
	if w >= BPStandard {
		leftW := (w - BentoGap) * 55 / 100
		rightW := w - BentoGap - leftW
		lCard := m.renderAttentionListPane(items, cur, leftW, viewH)
		rCard := m.renderAttentionDetailPane(items[cur], rightW, viewH)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	listH, showNetDock := m.attentionListHeight(viewH)
	lines, _, scroll := m.narrowAttentionViewport(items, w, listH)
	visLines := slicePlain(lines, scroll, listH)
	if showNetDock {
		visLines = m.appendAttentionNetDock(visLines, listH, CardInnerWidth(w, m.theme), true)
	}
	meta := prependScrollRange(fmt.Sprintf("%d open", m.digest.UnresolvedAttn), scroll, listH, len(lines), m.theme)
	card := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention"), meta, visLines, w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderEmptyAttentionCard(w, viewH, bodyH int) string {
	ascii := m.theme.IsASCII()
	g, gs := m.theme.StatusGlyph(state.StatusOK)
	var body []string
	if m.digest.SnoozedAttn > 0 && !m.showSnoozed {
		body = []string{
			"",
			"  " + gs.Render(g) + " " + m.theme.GreenBold.Render(SanitizeText("No active issues — all remaining items are snoozed.", ascii)),
			"",
			"  " + m.theme.Dim.Render(fmt.Sprintf("%d snoozed %s hidden. Press [Z] to show snoozed items.", m.digest.SnoozedAttn, pluralWord(m.digest.SnoozedAttn, "item", "items"))),
		}
	} else {
		body = []string{
			"",
			"  " + gs.Render(g) + " " + m.theme.GreenBold.Render(SanitizeText("Nothing needs attention — your Mac is spotless.", ascii)),
			"",
			"  " + m.theme.Dim.Render("Press [6] anytime to audit /Applications."),
		}
	}
	meta := "0 issues"
	if m.digest.SnoozedAttn > 0 {
		meta = SanitizeText(fmt.Sprintf("0 active · %d snoozed", m.digest.SnoozedAttn), ascii)
	}
	return padToHeight(RenderTitledCard(IconPrefix(m.theme.Icons.TabAttention, "Attention queue"), meta, body, w, viewH, m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
}

func (m ReportModel) renderAttentionListPane(items []AttentionItem, cur, leftW, viewH int) string {
	ascii := m.theme.IsASCII()
	lInner := CardInnerWidth(leftW, m.theme)
	leftLines := make([]string, 0, len(items))
	for i, it := range items {
		glyph, gSty := m.attentionItemGlyph(it)

		// At most 1 soft inline tag per row (strict priority hierarchy — zero badge spam).
		rowTag := m.attentionRowTag(it)
		tagW := lipgloss.Width(rowTag)
		maxTitle := lInner - 6 - tagW
		if tagW > 0 {
			maxTitle -= 2
		}
		if maxTitle < 12 {
			rowTag = ""
			maxTitle = lInner - 6
		}

		title := fitVersioned(it, maxTitle, ascii)
		switch {
		case it.Resolved || it.Snoozed:
			title = m.theme.Dim.Render(title)
		case it.Kind == AttnSparkle || it.Kind == AttnDeferred || it.Kind == AttnSecurity:
			title = ColorizeArrows(title, m.theme, m.theme.Bold)
		}
		core := gSty.Render(glyph) + "  " + title
		if rowTag != "" {
			core = FitLineLeftRight(core, rowTag, maxInt(16, lInner-2))
		}
		if i == cur {
			leftLines = append(leftLines, m.theme.RenderHighlightRow(lInner, true, core))
		} else {
			leftLines = append(leftLines, "  "+core)
		}
	}

	listH, showNetDock := m.attentionListHeight(viewH)
	scroll := keepCursorVisible(cur, m.attnScroll, maxInt(1, listH-1))
	leftVis := slicePlain(leftLines, scroll, listH)
	if showNetDock {
		leftVis = m.appendAttentionNetDock(leftVis, listH, lInner, false)
	}
	qMeta := fmt.Sprintf("%d open", m.digest.UnresolvedAttn)
	if m.theme.Mode == ModeColor && m.digest.UnresolvedAttn > 0 {
		qPill := m.theme.PillSoftWarn
		if m.digest.SecurityAttn > 0 || len(m.rec.Failures) > 0 {
			qPill = m.theme.PillSoftDanger
		}
		qMeta = m.theme.RenderPill(qMeta, qPill)
	}
	if m.digest.SnoozedAttn > 0 {
		snzCue := fmt.Sprintf("%d snoozed", m.digest.SnoozedAttn)
		if m.showSnoozed {
			snzCue = "showing " + snzCue
		}
		qMeta += "  " + m.theme.Subtle.Render(snzCue)
	}
	qMeta = prependScrollRange(qMeta, scroll, listH, len(leftLines), m.theme)
	return RenderTitledCard(IconPrefix(m.theme.Icons.TabAttention, "Attention queue"), qMeta, leftVis, leftW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
}

func (m ReportModel) renderAttentionDetailPane(selItem AttentionItem, rightW, viewH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	rInner := CardInnerWidth(rightW, m.theme)
	var rightLines []string
	switch {
	case selItem.Resolved:
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		rightLines = append(rightLines, gs.Render(g)+" "+m.theme.GreenBold.Render("RESOLVED"))
		if selItem.ResolvedNote != "" {
			rightLines = append(rightLines, m.theme.Dim.Render(selItem.ResolvedNote))
		}
		rightLines = append(rightLines, "")
	case selItem.TeamIDMismatch:
		rightLines = append(rightLines,
			m.theme.RedBold.Render(IconPrefix(ic.StatusFail, "SECURITY ROLLBACK — Signing identity changed")),
			m.theme.Dim.Render(ClipRunes("Previous signed bundle restored automatically; TCC grants preserved.", rInner, ascii)),
			"",
		)
	case selItem.BundleIDMismatch:
		rightLines = append(rightLines,
			m.theme.RedBold.Render(IconPrefix(ic.Blocked, "UPGRADE BLOCKED — App Bundle ID mismatch")),
			m.theme.Dim.Render(ClipRunes("Skipped before download so a different app is not overwritten.", rInner, ascii)),
			"",
		)
	case selItem.Snoozed:
		rightLines = append(rightLines, m.theme.Dim.Render(IconPrefix(ic.Snooze, fallbackStr(selItem.SnoozeNote, "SNOOZED"))), "")
	}
	for _, line := range wrapText(selItem.Title, rInner, ascii) {
		rightLines = append(rightLines, m.theme.CardTitle.Render(line))
	}

	stepLine := m.theme.Dim.Render("Step: " + SanitizeText(fallbackStr(selItem.StepName, "system"), ascii))
	if selItem.PackageKind != "" {
		stepLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + m.theme.Dim.Render(selItem.PackageKind)
	}
	if selItem.cachedReady() {
		stepLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + m.theme.Green.Render("cached")
	}
	rightLines = append(rightLines, TruncateStyled(stepLine, rInner, ascii))
	if metaLine := m.attentionDetailMetaLine(selItem, rInner); metaLine != "" {
		rightLines = append(rightLines, metaLine)
	}

	// Budget for the actual actions first. Optional details must not push
	// the keys or the first security finding off a short screen.
	actions := m.attentionActionLines(selItem)
	secLines := renderDetailSecuritySection(selItem, rInner, viewH, m.theme)
	room := viewH - len(rightLines) - len(actions)
	if len(secLines) > 0 && room <= len(secLines) {
		secLines = secLines[1:] // remove the leading blank row
		secLines = secLines[:minInt(len(secLines), maxInt(2, room))]
	}
	room -= len(secLines)
	if room > 2 {
		rightLines = append(rightLines, "")
		room--
	}
	if room > 0 && selItem.Detail != "" {
		detail := wrapText(selItem.Detail, rInner, ascii)
		n := minInt(len(detail), minInt(room, 4))
		rightLines = append(rightLines, detail[:n]...)
		room -= n
	}
	rightLines = append(rightLines, secLines...)
	if rec, ok := selItem.recommendationWithState(m.quarantineState()); ok && room >= 2 {
		var recLines []string
		bodyW := maxInt(12, rInner-2)
		if rec.Advice != "" {
			for _, ln := range wrapText(rec.Advice, bodyW, ascii) {
				recLines = append(recLines, "  "+m.theme.Cyan.Render(ln))
			}
		}
		if rec.Impact != "" && rec.Impact != "unknown" {
			for i, ln := range wrapText("Impact: "+rec.Impact, bodyW, ascii) {
				if i == 0 && strings.HasPrefix(ln, "Impact: ") {
					recLines = append(recLines, "  "+m.theme.Subtle.Render("Impact: ")+m.theme.Dim.Render(strings.TrimPrefix(ln, "Impact: ")))
				} else {
					recLines = append(recLines, "  "+m.theme.Dim.Render(ln))
				}
			}
		}
		if rec.Rollback != "" {
			for i, ln := range wrapText("Rollback: "+rec.Rollback, bodyW, ascii) {
				if i == 0 && strings.HasPrefix(ln, "Rollback: ") {
					recLines = append(recLines, "  "+m.theme.Subtle.Render("Rollback: ")+m.theme.Dim.Render(strings.TrimPrefix(ln, "Rollback: ")))
				} else {
					recLines = append(recLines, "  "+m.theme.Dim.Render(ln))
				}
			}
		}
		if len(recLines) > 0 {
			if room >= 3 {
				maxRec := room - 2
				if len(recLines) > maxRec {
					recLines = recLines[:maxRec]
				}
				rightLines = append(rightLines, "", m.theme.LaneHdr.Render("UPDATE PLAN"))
				rightLines = append(rightLines, recLines...)
				room -= len(recLines) + 2
			} else {
				n := minInt(len(recLines), room)
				rightLines = append(rightLines, recLines[:n]...)
				room -= n
			}
		}
	}
	if room >= 3 && len(selItem.FixCommands) > 0 {
		fix := wrapText(selItem.FixCommands[0], rInner-4, ascii)
		if len(fix)+2 <= room {
			heading, prompt := "FIX COMMAND", "$ "
			if !isShellCommand(selItem.FixCommands[0]) {
				heading, prompt = "HOW TO FIX", ""
			}
			rightLines = append(rightLines, "", m.theme.LaneHdr.Render(heading))
			for _, line := range fix {
				rightLines = append(rightLines, "  "+m.theme.Cyan.Render(prompt+line))
				prompt = strings.Repeat(" ", len(prompt))
			}
			room -= len(fix) + 2
		}
	}
	if room > 0 {
		rightLines = append(rightLines, "")
	}
	rightLines = append(rightLines, actions...)

	rBdrSty, rBdrCol := m.theme.Border, m.theme.BorderFg
	if !selItem.Resolved && !selItem.Snoozed {
		if selItem.Severity == state.StatusFail || selItem.HasKEV || (selItem.HasHighCVE && selItem.Kind != AttnMacOS) {
			rBdrSty, rBdrCol = m.theme.BorderDanger, m.theme.BorderDangC
		} else {
			rBdrSty, rBdrCol = m.theme.BorderWarn, m.theme.BorderWarnC
		}
	}
	return RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, viewH), rightW, viewH, rBdrSty, rBdrCol, m.theme)
}

// attentionDetailMetaLine formats the quiet metadata row below Step: strictly <= 2 soft tags + optional plain dependents count.
func (m ReportModel) attentionDetailMetaLine(selItem AttentionItem, rInner int) string {
	ascii := m.theme.IsASCII()
	var metaTags []string
	addMetaTag := func(lbl string, sty lipgloss.Style) {
		if len(metaTags) < 2 {
			metaTags = append(metaTags, m.theme.RenderPill(lbl, sty))
		}
	}
	if selItem.TeamIDMismatch {
		addMetaTag("team-id!", m.theme.PillSoftDanger)
	}
	if selItem.BundleIDMismatch {
		addMetaTag("bundle-id!", m.theme.PillSoftDanger)
	}
	if selItem.AutoRolledBack {
		addMetaTag("rolled-back", m.theme.PillSoftWarn)
	}
	if selItem.ErrorTag == "sha256!" {
		addMetaTag("sha256!", m.theme.PillSoftDanger)
	} else if selItem.ErrorTag != "" {
		addMetaTag(selItem.ErrorTag, m.theme.PillSoftWarn)
	}
	if selItem.IsBSI {
		addMetaTag("BSI", m.theme.PillSoftDanger)
	} else if selItem.HasKEV {
		addMetaTag("KEV", m.theme.PillSoftDanger)
	} else if selItem.HasHighCVE && selItem.Kind != AttnMacOS {
		addMetaTag("CVE", m.theme.PillSoftDanger)
	} else if selItem.IsCLT {
		addMetaTag("CLT", m.theme.PillInfo)
	}
	if selItem.MinMacOS != "" {
		addMetaTag(selItem.MinMacOS, m.theme.PillTag)
	}
	if selItem.MDMManaged {
		addMetaTag("mdm", m.theme.PillTag)
	}
	if selItem.RiskTier != "" {
		rSty := m.theme.PillTag
		if selItem.RiskTier == state.RiskHigh {
			rSty = m.theme.PillSoftDanger
		} else if selItem.RiskTier == state.RiskMedium {
			rSty = m.theme.PillSoftWarn
		}
		addMetaTag("risk:"+string(selItem.RiskTier), rSty)
	}
	if selItem.Policy != "" && selItem.Policy != state.PolicyDefault {
		pSty := m.theme.PillInfo
		if selItem.Policy == state.PolicyManualOnly {
			pSty = m.theme.PillSoftWarn
		}
		addMetaTag("Policy: "+string(selItem.Policy), pSty)
	}
	metaLine := strings.Join(metaTags, " ")
	if selItem.DependentsCount > 0 {
		depTxt := m.theme.Dim.Render(pluralStr(selItem.DependentsCount, "dep", "deps"))
		if metaLine != "" {
			metaLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + depTxt
		} else {
			metaLine = depTxt
		}
	}
	if metaLine == "" {
		return ""
	}
	return TruncateStyled(metaLine, rInner, ascii)
}

func (m ReportModel) attentionActionLines(selItem AttentionItem) []string {
	plan := m.planForAttentionItem(selItem)
	header := m.theme.LaneHdr.Render("QUICK ACTIONS")
	if _, ok := plan.Primary(); ok {
		header += m.theme.Subtle.Render("  (Enter runs primary)")
	}
	lines := []string{header}
	var ruleRow, utilRow []string
	batchInserted := false
	appendBatchActions := func() {
		if batchInserted {
			return
		}
		batchInserted = true
		if n := m.batchReadyCount(); n >= 2 {
			lines = append(lines, "  "+m.theme.RenderKeyHint("U", "Apply "+pluralWord(n, "", "all ")+pluralStr(n, "cached update", "cached updates"), false))
		}
		if len(m.digest.NetFailStepIDs) >= 2 && m.actions.StartTask != nil {
			lines = append(lines, "  "+m.theme.RenderKeyHint("R", "Retry "+pluralWord(len(m.digest.NetFailStepIDs), "", "all ")+pluralStr(len(m.digest.NetFailStepIDs), "network-dropped step", "network-dropped steps"), false))
		}
	}
	for _, act := range plan.Enabled() {
		switch act.Key {
		case "z", "t", "p":
			ruleRow = append(ruleRow, m.theme.RenderKeyHint(act.Key, act.DetailLabel, act.Primary))
		case "y", "l":
			lbl := act.DetailLabel
			if act.Key == "l" && firstCommand(selItem.FixCommands) == "" {
				lbl = "Inspect step logs"
			}
			utilRow = append(utilRow, m.theme.RenderKeyHint(act.Key, lbl, act.Primary))
		default:
			if act.Key == "o" || act.Key == "n" {
				appendBatchActions()
			}
			lbl := act.DetailLabel
			if act.Key == "o" && !m.theme.IsASCII() {
				lbl += " ↗"
			}
			lines = append(lines, "  "+m.theme.RenderKeyHint(act.Key, lbl, act.Primary))
		}
	}
	appendBatchActions()
	if len(ruleRow) > 0 {
		lines = append(lines, "  "+strings.Join(ruleRow, "  "))
	}
	if len(utilRow) > 0 {
		lines = append(lines, "  "+strings.Join(utilRow, "  "))
	}

	if len(lines) == 1 {
		return nil
	}
	return lines
}
