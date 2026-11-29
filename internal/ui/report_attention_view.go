package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

func (m ReportModel) attentionItemGlyph(it AttentionItem) (string, lipgloss.Style) {
	ic := m.theme.Icons
	if it.Resolved {
		return m.theme.StatusGlyph(state.StatusOK)
	}
	if it.Snoozed {
		return firstIcon(ic.Snooze, ic.StatusDeferred), m.theme.Subtle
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

// buildNarrowAttentionLines renders the <94-col accordion and returns the exact lineToItem index
// so mouse clicks on multi-line expanded rows always target the right item.
func (m ReportModel) buildNarrowAttentionLines(items []AttentionItem, w int) (lines []string, curLineIdx int, lineToItem []int) {
	ascii := m.theme.IsASCII()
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
		core := gs.Render(g) + " " + ClipRunes(SanitizeText(it.Title, ascii), iw-6, ascii)
		if sel {
			lines = append(lines, m.theme.RenderHighlightRow(iw, true, core))
			lineToItem = append(lineToItem, i)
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
			// 1 inline key-hint line in narrow accordion so primary actions stay discoverable.
			hintBits := []string{"[Enter] act"}
			if it.Kind == AttnDeferred && !it.Resolved {
				if it.Replacement != "" {
					hintBits = []string{"[m] migrate", "[z] snooze", "[Enter] act"}
				} else {
					hintBits = []string{"[u] upgrade", "[z] snooze", "[Enter] act"}
				}
			} else if it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved {
				hintBits = []string{"[a] adopt", "[z] snooze", "[Enter] act"}
			} else if it.StepID != "" && !it.Resolved {
				hintBits = []string{"[r] retry", "[l] logs", "[z] snooze"}
			}
			lines = append(lines, "    "+m.theme.Subtle.Render(SanitizeText(strings.Join(hintBits, " · "), ascii)))
			lineToItem = append(lineToItem, i)
		} else {
			lines = append(lines, "  "+core)
			lineToItem = append(lineToItem, i)
		}
	}
	return lines, curLineIdx, lineToItem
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

			// At most 1 soft inline tag per row (pill hierarchy rule — zero badge spam).
			rowTag := ""
			switch {
			case it.Snoozed:
				rowTag = m.theme.RenderPill("snoozed", m.theme.PillTag)
			case it.Replacement != "":
				rowTag = m.theme.RenderPill("deprecated", m.theme.PillSoftWarn)
			case it.RiskTier == state.RiskHigh && it.Kind == AttnDeferred && state.IsMajorBump(it.OldVer, it.NewVer):
				rowTag = m.theme.RenderPill("MAJOR", m.theme.PillSoftDanger)
			case it.Kind == AttnDeferred && it.Cached:
				rowTag = m.theme.RenderPill("cached", m.theme.PillTag)
			}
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
			} else if it.Kind == AttnSparkle || it.Kind == AttnDeferred {
				title = ColorizeArrows(title, m.theme, m.theme.Bold)
			}
			var core string
			if (it.Kind == AttnSparkle || it.Kind == AttnDeferred) && !it.Resolved && !it.Snoozed {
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
		} else if selItem.Snoozed {
			rightLines = append(rightLines, m.theme.Dim.Render(IconPrefix(ic.Snooze, fallbackStr(selItem.SnoozeNote, "SNOOZED"))))
			rightLines = append(rightLines, "")
		}
		rightLines = append(rightLines, m.theme.CardTitle.Render(ClipRunes(SanitizeText(selItem.Title, ascii), rInner, ascii)))

		stepLine := m.theme.Dim.Render("Step: " + fallbackStr(selItem.StepName, "system"))
		if selItem.PackageKind != "" {
			stepLine += m.theme.Subtle.Render(SanitizeText("  ·  ", ascii)) + m.theme.Dim.Render(selItem.PackageKind)
		}
		if selItem.Kind == AttnDeferred && selItem.Cached && m.theme.Mode == ModeColor {
			stepLine += m.theme.Subtle.Render("  ·  ") + m.theme.RenderPill("cached", m.theme.PillSoftOK)
		}
		rightLines = append(rightLines, TruncateStyled(stepLine, rInner, ascii))

		// Quiet metadata line below Step: (max 2 soft tags: risk/reason + active rule + dependents if >0)
		var metaTags []string
		if selItem.RiskTier != "" {
			rSty := m.theme.PillTag
			if selItem.RiskTier == state.RiskHigh {
				rSty = m.theme.PillSoftDanger
			} else if selItem.RiskTier == state.RiskMedium {
				rSty = m.theme.PillSoftWarn
			}
			metaTags = append(metaTags, m.theme.RenderPill("risk:"+string(selItem.RiskTier), rSty))
		}
		if selItem.Policy != "" && selItem.Policy != state.PolicyDefault {
			pSty := m.theme.PillInfo
			if selItem.Policy == state.PolicyManualOnly {
				pSty = m.theme.PillSoftWarn
			}
			metaTags = append(metaTags, m.theme.RenderPill("Policy: "+string(selItem.Policy), pSty))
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

		// Cap wrapped detail text to 4 lines so Quick Actions are NEVER clipped on 28-row screens!
		rightLines = append(rightLines, "")
		detWrapped := wrapText(selItem.Detail, rInner, ascii)
		if len(detWrapped) > 4 {
			detWrapped = detWrapped[:4]
			detWrapped[3] = ClipRunes(detWrapped[3], maxInt(8, rInner-3), ascii)
		}
		rightLines = append(rightLines, detWrapped...)

		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "", m.theme.Subtle.Render("FIX COMMAND"))
			for _, fln := range wrapText(selItem.FixCommands[0], rInner-4, ascii) {
				rightLines = append(rightLines, "  "+m.theme.Cyan.Render("$ "+fln))
			}
		}

		rightLines = append(rightLines, "", m.theme.Subtle.Render("QUICK ACTIONS  ")+m.theme.Dim.Render("(Enter runs primary)"))
		if selItem.Kind == AttnDeferred && selItem.Replacement != "" && !selItem.Resolved {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("m", "Migrate to '"+selItem.Replacement+"' safely", true))
		}
		if selItem.Kind == AttnDeferred && fallbackStr(selItem.PackageName, selItem.HomebrewCask) != "" && !selItem.Resolved {
			pkg := fallbackStr(selItem.PackageName, selItem.HomebrewCask)
			if selItem.PackageKind == "formula" {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Upgrade formula '"+pkg+"' now", selItem.Replacement == ""))
			} else if selItem.AppName != "" {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Quit "+selItem.AppName+", upgrade cached cask & reopen", selItem.Replacement == ""))
			} else {
				rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("u", "Upgrade cached '"+pkg+"' now", selItem.Replacement == ""))
			}
		}
		if m.digest.CachedReadyCount >= 2 {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("U", fmt.Sprintf("Apply all %d cached updates", m.digest.CachedReadyCount), false))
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
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("o", "Open release download", false))
		}
		if selItem.RuleKey != "" {
			zLbl := "Snooze"
			if selItem.Snoozed {
				zLbl = "Unsnooze"
			}
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("z", zLbl, false)+"  "+m.theme.RenderKeyHint("t", "Policy", false)+"  "+m.theme.RenderKeyHint("p", "Pin", false))
		}
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("y", "Copy fix command", false)+"  "+m.theme.RenderKeyHint("l", "Logs", false))
		} else if selItem.StepID != "" {
			rightLines = append(rightLines, "  "+m.theme.RenderKeyHint("l", "Inspect step logs", false))
		}

		rBdrSty, rBdrCol := m.theme.Border, m.theme.BorderFg
		if !selItem.Resolved && !selItem.Snoozed {
			if selItem.Severity == state.StatusFail {
				rBdrSty, rBdrCol = m.theme.BorderDanger, m.theme.BorderDangC
			} else {
				rBdrSty, rBdrCol = m.theme.BorderWarn, m.theme.BorderWarnC
			}
		}
		scroll := keepCursorVisible(cur, m.attnScroll, maxInt(1, viewH-1))
		leftVis := slicePlain(leftLines, scroll, viewH)
		qMeta := fmt.Sprintf("%d open", m.digest.UnresolvedAttn)
		if m.theme.Mode == ModeColor && m.digest.UnresolvedAttn > 0 {
			qMeta = m.theme.RenderPill(qMeta, m.theme.PillSoftWarn)
		}
		if m.digest.SnoozedAttn > 0 {
			snzCue := fmt.Sprintf("%d snoozed", m.digest.SnoozedAttn)
			if m.showSnoozed {
				snzCue = "showing " + snzCue
			}
			qMeta += "  " + m.theme.Subtle.Render(snzCue)
		}
		qMeta = prependScrollRange(qMeta, scroll, viewH, len(leftLines), m.theme)
		lCard := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention queue"), qMeta, leftVis, leftW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		rCard := RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, viewH), rightW, viewH, rBdrSty, rBdrCol, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Narrow single-column accordion with cursor-tracked scrolling + exact lineToItem click map!
	lines, curLineIdx, _ := m.buildNarrowAttentionLines(items, w)
	scroll := keepCursorVisible(curLineIdx, m.attnScroll, maxInt(1, viewH-2))
	meta := prependScrollRange(fmt.Sprintf("%d open", m.digest.UnresolvedAttn), scroll, viewH, len(lines), m.theme)
	card := RenderTitledCard(IconPrefix(ic.TabAttention, "Attention"), meta, slicePlain(lines, scroll, viewH), w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}
