package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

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
	case it.Replacement != "":
		return m.theme.RenderPill("deprecated", m.theme.PillSoftWarn)
	case it.RiskTier == state.RiskHigh && it.Kind == AttnDeferred && state.IsMajorBump(it.OldVer, it.NewVer):
		return m.theme.RenderPill("MAJOR", m.theme.PillSoftDanger)
	case it.MDMManaged:
		return m.theme.RenderPill("mdm", m.theme.PillTag)
	case it.MinMacOS != "":
		return m.theme.RenderPill(it.MinMacOS, m.theme.PillTag)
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
		core := gs.Render(g) + " " + ClipRunes(SanitizeText(it.Title, ascii), maxTitle, ascii)
		if rowTag != "" {
			core = FitLineLeftRight(core, rowTag, maxInt(16, iw-2))
		}
		if sel {
			lines = append(lines, m.theme.RenderHighlightRow(iw, true, core))
			lineToItem = append(lineToItem, i)
			if it.TeamIDMismatch && !it.Resolved {
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(IconPrefix(ic.StatusFail, "SECURITY ROLLBACK — Signing identity changed"), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			} else if it.BundleIDMismatch && !it.Resolved {
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(IconPrefix(ic.Blocked, "UPGRADE BLOCKED — On-disk app does not match this cask"), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			} else if it.HasKEV && !it.Resolved {
				kevLbl := fmt.Sprintf("KEV ALERT — %s actively exploited", strings.Join(it.ActivelyExploitedCVEs[:minInt(2, len(it.ActivelyExploitedCVEs))], ", "))
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(IconPrefix(ic.Shield, kevLbl), iw-6, ascii)))
				lineToItem = append(lineToItem, i)
			} else if it.HasHighCVE && it.Kind != AttnMacOS && !it.Resolved {
				cveLbl := fmt.Sprintf("SECURITY FIX — %s", strings.Join(it.SecurityCVEs[:minInt(2, len(it.SecurityCVEs))], ", "))
				lines = append(lines, "    "+m.theme.RedBold.Render(ClipRunes(IconPrefix(ic.Shield, cveLbl), iw-6, ascii)))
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
			// 1 inline key-hint line in narrow accordion matching live available actions (zero dead keys).
			var hintBits []string
			zVerb := "[z] snooze"
			if it.Snoozed {
				zVerb = "[z] unsnooze"
			}
			switch {
			case it.TeamIDMismatch && it.AutoRolledBack && m.actions.LoadRollbacks != nil && !it.Resolved:
				hintBits = append(hintBits, "[b] rollback")
				if it.StepID != "" && m.actions.BuildRetryExec != nil {
					hintBits = append(hintBits, "[r] trust & retry")
				}
				if it.StepID != "" {
					hintBits = append(hintBits, "[l] logs")
				}
			case it.AutoRolledBack && m.actions.LoadRollbacks != nil && !it.Resolved:
				hintBits = append(hintBits, "[b] rollback")
				if it.StepID != "" && m.actions.BuildRetryExec != nil {
					hintBits = append(hintBits, "[r] "+m.retryVerb())
				}
				if it.StepID != "" {
					hintBits = append(hintBits, "[l] logs")
				}
			case it.Kind == AttnSecurity && !it.Resolved:
				if it.canDirectUpgrade() {
					hintBits = append(hintBits, "[u] upgrade")
				}
				if it.AdvisoryURL != "" {
					hintBits = append(hintBits, "[o] advisory")
				}
				if it.RuleKey != "" {
					hintBits = append(hintBits, zVerb)
				}
			case it.Kind == AttnDeferred && !it.Resolved:
				if it.BundleIDMismatch {
					if len(it.FixCommands) > 0 {
						hintBits = append(hintBits, "[y] copy unlink")
					}
					if it.RuleKey != "" {
						hintBits = append(hintBits, zVerb)
					}
					if it.StepID != "" {
						hintBits = append(hintBits, "[l] logs")
					}
				} else if it.MinMacOS != "" || it.MDMManaged {
					if it.RuleKey != "" {
						hintBits = append(hintBits, zVerb)
					}
					if it.StepID != "" {
						hintBits = append(hintBits, "[l] logs")
					}
				} else if it.Replacement != "" {
					hintBits = append(hintBits, "[m] migrate", zVerb)
				} else if it.canDirectUpgrade() {
					hintBits = append(hintBits, "[u] upgrade", zVerb)
				}
			case it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved:
				hintBits = append(hintBits, "[a] adopt", zVerb)
			case it.Kind == AttnSparkle && it.DownloadURL != "" && !it.Resolved:
				hintBits = append(hintBits, "[o] download", zVerb)
			case it.Kind == AttnMacOS && !it.Resolved:
				if it.AdvisoryOnly && it.AdvisoryURL != "" {
					hintBits = append(hintBits, "[o] advisory")
				} else {
					hintBits = append(hintBits, "[o] Software Update")
				}
				if it.RuleKey != "" {
					hintBits = append(hintBits, zVerb)
				}
				if len(it.FixCommands) > 0 {
					hintBits = append(hintBits, "[y] copy cmd")
				}
			default:
				if !it.Resolved && it.StepID != "" && m.actions.BuildRetryExec != nil {
					hintBits = append(hintBits, "[r] "+m.retryVerb())
				}
				if it.StepID != "" {
					hintBits = append(hintBits, "[l] logs")
				}
				if it.RuleKey != "" {
					hintBits = append(hintBits, zVerb)
				}
			}
			if m.canOpenReleaseNotes() {
				hintBits = append(hintBits, "[n] notes")
			}
			if len(hintBits) > 0 {
				lines = append(lines, "    "+m.theme.Subtle.Render(SanitizeText(strings.Join(hintBits, " · "), ascii)))
				lineToItem = append(lineToItem, i)
			}
		} else {
			lines = append(lines, "  "+core)
			lineToItem = append(lineToItem, i)
		}
	}
	return lines, curLineIdx, lineToItem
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
	canRetry := m.actions.BuildRetryExec != nil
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
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	items := m.visibleAttentionItems()
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))

	if len(items) == 0 {
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		var body []string
		if m.digest.SnoozedAttn > 0 && !m.showSnoozed {
			body = []string{
				"",
				"  " + gs.Render(g) + " " + m.theme.GreenBold.Render("No active issues — all remaining items are snoozed."),
				"",
				"  " + m.theme.Dim.Render(fmt.Sprintf("%d snoozed %s hidden. Press [Z] to show snoozed items.", m.digest.SnoozedAttn, pluralWord(m.digest.SnoozedAttn, "item", "items"))),
			}
		} else {
			body = []string{
				"",
				"  " + gs.Render(g) + " " + m.theme.GreenBold.Render("Nothing needs attention — your Mac is spotless."),
				"",
				"  " + m.theme.Dim.Render("Run 'macup audit' anytime to check for unmanaged /Applications apps."),
			}
		}
		meta := "0 issues"
		if m.digest.SnoozedAttn > 0 {
			meta = fmt.Sprintf("0 active · %d snoozed ([Z] show)", m.digest.SnoozedAttn)
		}
		return padToHeight(RenderTitledCard(IconPrefix(ic.TabAttention, "Attention queue"), meta, body, w, viewH, m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	cur := m.attnCursor
	if cur >= len(items) {
		cur = len(items) - 1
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

			title := ClipRunes(SanitizeText(it.Title, ascii), maxTitle, ascii)
			tSty := lipgloss.NewStyle()
			if it.Resolved || it.Snoozed {
				tSty = m.theme.Dim
			} else if it.Kind == AttnSparkle || it.Kind == AttnDeferred || it.Kind == AttnSecurity {
				title = ColorizeArrows(title, m.theme, m.theme.Bold)
			}
			var core string
			if (it.Kind == AttnSparkle || it.Kind == AttnDeferred || it.Kind == AttnSecurity) && !it.Resolved && !it.Snoozed {
				core = gSty.Render(glyph) + "  " + title
			} else {
				core = gSty.Render(glyph) + "  " + tSty.Render(title)
			}
			if rowTag != "" {
				core = FitLineLeftRight(core, rowTag, maxInt(16, lInner-2))
			}
			if sel {
				leftLines = append(leftLines, m.theme.RenderHighlightRow(lInner, true, core))
			} else {
				leftLines = append(leftLines, "  "+core)
			}
		}

		// Right Decision Detail Pane for selected item
		selItem := items[cur]
		var rightLines []string
		if selItem.Resolved {
			g, gs := m.theme.StatusGlyph(state.StatusOK)
			rightLines = append(rightLines, gs.Render(g)+" "+m.theme.GreenBold.Render("RESOLVED"))
			if selItem.ResolvedNote != "" {
				rightLines = append(rightLines, m.theme.Dim.Render(selItem.ResolvedNote))
			}
			rightLines = append(rightLines, "")
		} else if selItem.TeamIDMismatch {
			rightLines = append(rightLines, m.theme.RedBold.Render(IconPrefix(ic.StatusFail, "SECURITY ROLLBACK — Signing identity changed")))
			rightLines = append(rightLines, m.theme.Dim.Render(ClipRunes("Previous signed bundle restored automatically; TCC grants preserved.", rInner, ascii)))
			rightLines = append(rightLines, "")
		} else if selItem.BundleIDMismatch {
			rightLines = append(rightLines, m.theme.RedBold.Render(IconPrefix(ic.Blocked, "UPGRADE BLOCKED — App Bundle ID mismatch")))
			rightLines = append(rightLines, m.theme.Dim.Render(ClipRunes("Skipped before download so a different app is not overwritten.", rInner, ascii)))
			rightLines = append(rightLines, "")
		} else if selItem.Snoozed {
			rightLines = append(rightLines, m.theme.Dim.Render(IconPrefix(ic.Snooze, fallbackStr(selItem.SnoozeNote, "SNOOZED"))))
			rightLines = append(rightLines, "")
		}
		rightLines = append(rightLines, m.theme.CardTitle.Render(ClipRunes(SanitizeText(selItem.Title, ascii), rInner, ascii)))

		stepLine := m.theme.Dim.Render("Step: " + fallbackStr(selItem.StepName, "system"))
		if selItem.PackageKind != "" {
			stepLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + m.theme.Dim.Render(selItem.PackageKind)
		}
		if selItem.Kind == AttnDeferred && selItem.Cached && selItem.MinMacOS == "" && !selItem.MDMManaged {
			stepLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + m.theme.Green.Render("cached")
		}
		rightLines = append(rightLines, TruncateStyled(stepLine, rInner, ascii))

		// Quiet metadata line below Step: strictly <= 2 soft tags + optional plain dependents count.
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
		var metaLine string
		if len(metaTags) > 0 {
			metaLine = strings.Join(metaTags, " ")
		}
		if selItem.DependentsCount > 0 {
			depTxt := m.theme.Dim.Render(pluralStr(selItem.DependentsCount, "dep", "deps"))
			if metaLine != "" {
				metaLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + depTxt
			} else {
				metaLine = depTxt
			}
		}
		if metaLine != "" {
			rightLines = append(rightLines, TruncateStyled(metaLine, rInner, ascii))
		}

		// Cap wrapped detail text dynamically so Quick Actions are NEVER clipped on 24-28 row screens!
		secLines := renderDetailSecuritySection(selItem, rInner, viewH, m.theme)
		rightLines = append(rightLines, "")
		maxDetLines := 4
		if viewH <= 16 && len(secLines) > 0 {
			maxDetLines = 1
		} else if viewH <= 18 {
			maxDetLines = 2
		} else if viewH <= 21 {
			maxDetLines = 3
		}
		detWrapped := wrapText(selItem.Detail, rInner, ascii)
		if len(detWrapped) > maxDetLines {
			detWrapped = detWrapped[:maxDetLines]
			detWrapped[maxDetLines-1] = ClipRunes(detWrapped[maxDetLines-1], maxInt(8, rInner-3), ascii)
		}
		rightLines = append(rightLines, detWrapped...)

		if len(secLines) > 0 {
			rightLines = append(rightLines, secLines...)
		}

		// Keep FIX COMMAND when vertical budget leaves >=4 lines for Quick Actions.
		if len(selItem.FixCommands) > 0 && (len(secLines) == 0 || viewH-len(rightLines) >= 8) {
			rightLines = append(rightLines, "", m.theme.Subtle.Render("FIX COMMAND"))
			fixWrapped := wrapText(selItem.FixCommands[0], rInner-4, ascii)
			if viewH <= 18 && len(fixWrapped) > 2 {
				fixWrapped = fixWrapped[:2]
			}
			for _, fln := range fixWrapped {
				rightLines = append(rightLines, "  "+m.theme.Cyan.Render("$ "+fln))
			}
		}

		rightLines = append(rightLines, "", m.theme.Subtle.Render("QUICK ACTIONS  ")+m.theme.Dim.Render("(Enter runs primary)"))
		hasPrimary := false
		if selItem.AutoRolledBack && m.actions.LoadRollbacks != nil && !selItem.Resolved {
			isPri := selItem.TeamIDMismatch || (selItem.Kind != AttnDeferred && selItem.Kind != AttnSparkle && selItem.Kind != AttnMacOS)
			if isPri {
				hasPrimary = true
			}
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("b", "Inspect rollback snapshot", isPri))
		}
		if selItem.Kind == AttnDeferred && selItem.Replacement != "" && !selItem.MDMManaged && !selItem.BundleIDMismatch && !selItem.Resolved {
			hasPrimary = true
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("m", "Migrate to '"+selItem.Replacement+"' safely", true))
		}
		if selItem.canDirectUpgrade() {
			pkg := fallbackStr(selItem.PackageName, selItem.HomebrewCask)
			isPri := !hasPrimary && selItem.Replacement == ""
			if isPri {
				hasPrimary = true
			}
			if selItem.PackageKind == "formula" {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Upgrade formula '"+pkg+"' now", isPri))
			} else if selItem.AppName != "" {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Quit "+selItem.AppName+", upgrade cached cask & reopen", isPri))
			} else {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Upgrade cached '"+pkg+"' now", isPri))
			}
		}
		if m.digest.CachedReadyCount >= 2 {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("U", fmt.Sprintf("Apply all %d cached updates", m.digest.CachedReadyCount), false))
		}
		if selItem.Kind == AttnSparkle && selItem.HomebrewCask != "" && !selItem.Resolved {
			hasPrimary = true
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("a", "Adopt / upgrade via Homebrew Cask", true))
		}
		if !selItem.Resolved && selItem.StepID != "" && (selItem.Kind == AttnFail || selItem.Kind == AttnWarn) && m.actions.BuildRetryExec != nil {
			rLbl := "Retry step '" + selItem.StepID + "' now"
			if m.isDryRun() {
				rLbl = "Re-check step '" + selItem.StepID + "' (dry-run)"
			} else if selItem.TeamIDMismatch {
				rLbl = "Trust vendor transfer & retry '" + selItem.StepID + "'"
			}
			isPri := !hasPrimary && !selItem.TeamIDMismatch
			if isPri {
				hasPrimary = true
			}
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("r", rLbl, isPri))
		}
		if len(m.digest.NetFailStepIDs) >= 2 && m.actions.BuildRetryExec != nil {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("R", fmt.Sprintf("Retry all %d network-dropped steps", len(m.digest.NetFailStepIDs)), false))
		}
		if selItem.Kind == AttnMacOS {
			hasPrimary = true
			if selItem.AdvisoryOnly && selItem.AdvisoryURL != "" {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open Apple security advisory", true))
			} else {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open macOS Software Update", true))
			}
		} else if (selItem.Kind == AttnDeferred || selItem.Kind == AttnSecurity) && selItem.AdvisoryURL != "" {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open security advisory", false))
		} else if selItem.Kind == AttnSparkle && selItem.DownloadURL != "" {
			isPri := !hasPrimary && selItem.HomebrewCask == ""
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open release download", isPri))
		}
		if m.canOpenReleaseNotes() {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("n", "View release notes", false))
		}
		if selItem.RuleKey != "" {
			zLbl := "Snooze"
			if selItem.Snoozed {
				zLbl = "Unsnooze"
			}
			if selItem.MDMManaged || selItem.AdvisoryOnly {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("z", zLbl, false))
			} else {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("z", zLbl, false)+"  "+m.theme.RenderKeyHint("t", "Policy", false)+"  "+m.theme.RenderKeyHint("p", "Pin", false))
			}
		}
		if len(selItem.FixCommands) > 0 && selItem.StepID != "" {
			copyPri := !hasPrimary && selItem.BundleIDMismatch && !selItem.Resolved
			copyLbl := "Copy fix command"
			if copyPri {
				copyLbl = "Copy unlink command"
			}
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("y", copyLbl, copyPri)+"  "+m.theme.RenderKeyHint("l", "Logs", false))
		} else if len(selItem.FixCommands) > 0 {
			copyPri := !hasPrimary && selItem.BundleIDMismatch && !selItem.Resolved
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("y", "Copy fix command", copyPri))
		} else if selItem.StepID != "" {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("l", "Inspect step logs", false))
		}

		rBdrSty, rBdrCol := m.theme.Border, m.theme.BorderFg
		if !selItem.Resolved && !selItem.Snoozed {
			if selItem.Severity == state.StatusFail || selItem.HasKEV || (selItem.HasHighCVE && selItem.Kind != AttnMacOS) {
				rBdrSty, rBdrCol = m.theme.BorderDanger, m.theme.BorderDangC
			} else {
				rBdrSty, rBdrCol = m.theme.BorderWarn, m.theme.BorderWarnC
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
		lCard := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention queue"), qMeta, leftVis, leftW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		rCard := RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, viewH), rightW, viewH, rBdrSty, rBdrCol, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Narrow single-column accordion with cursor-tracked scrolling + exact lineToItem click map!
	listH, showNetDock := m.attentionListHeight(viewH)
	lines, curLineIdx, _ := m.buildNarrowAttentionLines(items, w)
	scroll := keepCursorVisible(curLineIdx, m.attnScroll, maxInt(1, listH-2))
	visLines := slicePlain(lines, scroll, listH)
	if showNetDock {
		visLines = m.appendAttentionNetDock(visLines, listH, CardInnerWidth(w, m.theme), true)
	}
	meta := prependScrollRange(fmt.Sprintf("%d open", m.digest.UnresolvedAttn), scroll, listH, len(lines), m.theme)
	card := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention"), meta, visLines, w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}
