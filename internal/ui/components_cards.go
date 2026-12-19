package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

// FormatScrollRange returns a quiet card-header scroll range indicator ("1-14/38")
// when content overflows the viewport, or "" when everything fits.
func FormatScrollRange(start, visible, total int, theme Theme) string {
	if total <= 0 || visible <= 0 || total <= visible {
		return ""
	}
	if start < 0 {
		start = 0
	}
	end := minInt(total, start+visible)
	if start+1 > end {
		start = maxInt(0, end-1)
	}
	rng := fmt.Sprintf("%d-%d/%d", start+1, end, total)
	if theme.Mode == ModeColor {
		return theme.Subtle.Render(rng)
	}
	return rng
}

// prependScrollRange prepends a quiet scroll range to card meta when content overflows.
func prependScrollRange(meta string, start, visible, total int, theme Theme) string {
	rng := FormatScrollRange(start, visible, total, theme)
	if rng == "" {
		return meta
	}
	if meta == "" {
		return rng
	}
	sep := " · "
	if theme.IsASCII() {
		sep = " | "
	}
	if theme.Mode == ModeColor {
		return rng + theme.Subtle.Render("  ·  ") + meta
	}
	return rng + sep + meta
}

// RenderAutopilotPulseStrip draws the compact 3-row headerless Overview Autopilot Pulse strip.
// Returns "" (0 extra vertical rows) when Autopilot is uninstalled/off AND the run has no autonomous activity.
func RenderAutopilotPulseStrip(rec *state.RunRecord, snap *AutopilotSnapshot, cachedReady int, outerW int, theme Theme) string {
	hasAutoRun := rec != nil && (rec.Autonomous != nil || rec.Trigger == "daemon" || rec.Trigger == "autopilot")
	hasSnap := snap != nil && (snap.Installed || (snap.Mode != "" && snap.Mode != "off"))
	if !hasSnap && !hasAutoRun {
		return ""
	}
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(outerW, theme)

	mode := "prefetch"
	paused := false
	guardReason := ""
	nextRun := ""
	stagedN := 0
	autoN := 0
	rolledN := 0

	if snap != nil {
		if snap.Mode != "" {
			mode = snap.Mode
		}
		paused = snap.Paused
		guardReason = snap.GuardReason
		nextRun = snap.NextRun
		stagedN = len(snap.Staged)
		if snap.Pending != nil {
			if len(snap.Pending.AutoAppliedRecent) > 0 {
				autoN = len(snap.Pending.AutoAppliedRecent)
			}
			if len(snap.Pending.StagedReady) > stagedN {
				stagedN = len(snap.Pending.StagedReady)
			}
		}
	}
	if rec != nil && rec.Autonomous != nil {
		if len(rec.Autonomous.AutoApplied) > 0 {
			autoN = len(rec.Autonomous.AutoApplied)
		}
		if rec.Autonomous.StagedCount > stagedN {
			stagedN = rec.Autonomous.StagedCount
		}
		rolledN = len(rec.Autonomous.RolledBack)
		if rec.Autonomous.GuardSkipReason != "" && guardReason == "" {
			guardReason = rec.Autonomous.GuardSkipReason
		}
	}

	bdrSty, bdrCol := theme.Border, theme.BorderFg
	leadIcon := ic.Autopilot
	leadSty := theme.CyanBold
	statusWord := mode
	if paused {
		leadIcon = ic.StatusDeferred
		leadSty = theme.YellowB
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
		statusWord = "paused"
		if guardReason != "" {
			statusWord += " (" + guardReason + ")"
		}
	} else if guardReason != "" {
		leadIcon = ic.StatusDeferred
		leadSty = theme.YellowB
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
		statusWord = mode + " · deferred (" + guardReason + ")"
	} else if rolledN > 0 {
		leadSty = theme.YellowB
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
	} else if mode == "off" {
		leadSty = theme.Dim
		statusWord = "off"
	}

	var midParts []string
	if autoN > 0 {
		midParts = append(midParts, fmt.Sprintf("%d auto-updated", autoN))
	}
	if stagedN > 0 {
		midParts = append(midParts, fmt.Sprintf("%d staged", stagedN))
	}
	if rolledN > 0 {
		midParts = append(midParts, fmt.Sprintf("%d rolled back", rolledN))
	}
	if len(midParts) == 0 && nextRun != "" && !paused && mode != "off" {
		midParts = append(midParts, "next "+nextRun)
	}

	// Right controls: [U] apply N (only if >=2 cached ready) + [P] control
	var rightParts []string
	if cachedReady >= 2 && outerW >= BPNarrow {
		rightParts = append(rightParts, theme.RenderKeyHint("U", fmt.Sprintf("apply %d", cachedReady), true))
	}
	if outerW >= BPNarrow {
		rightParts = append(rightParts, theme.RenderKeyHint("P", "control", false))
	} else {
		rightParts = append(rightParts, theme.RenderKeyHint("P", "", false))
	}
	right := strings.Join(rightParts, "  ")

	sep := theme.Subtle.Render(SanitizeText("  ·  ", ascii))
	left := leadSty.Render(IconPrefix(leadIcon, "Autopilot")) + theme.Subtle.Render(SanitizeText(" · ", ascii)) + theme.Bold.Render(SanitizeText(statusWord, ascii))
	if outerW < BPNarrow {
		// Ultra-compact narrow form (<80 cols): never wraps.
		var bits []string
		if autoN > 0 {
			bits = append(bits, fmt.Sprintf("%d auto", autoN))
		}
		if stagedN > 0 {
			bits = append(bits, fmt.Sprintf("%d staged", stagedN))
		}
		if len(bits) == 0 && nextRun != "" && !paused {
			bits = append(bits, nextRun)
		}
		left = leadSty.Render(IconPrefix(leadIcon, "Autopilot")) + " " + theme.Dim.Render(SanitizeText(mode, ascii))
		if len(bits) > 0 {
			left += theme.Subtle.Render(SanitizeText(" · ", ascii)) + theme.Dim.Render(SanitizeText(strings.Join(bits, " · "), ascii))
		}
	} else if len(midParts) > 0 {
		left += sep + theme.Dim.Render(SanitizeText(strings.Join(midParts, " · "), ascii))
	}

	maxLeft := iw - lipgloss.Width(right) - 2
	if maxLeft < 12 {
		maxLeft = 12
	}
	if lipgloss.Width(left) > maxLeft {
		left = TruncateStyled(left, maxLeft, ascii)
	}
	line := FitLineLeftRight(left, right, iw)
	return RenderTitledCard("", "", []string{line}, outerW, 1, bdrSty, bdrCol, theme)
}

// RenderAttentionCard renders the full-width priority callout card when problems/updates exist.
func RenderAttentionCard(rec *state.RunRecord, d RunDigest, outerW int, maxLines int, theme Theme) string {
	return RenderAttentionCardEx(rec, d, outerW, maxLines, 0, false, theme)
}

// RenderAttentionCardEx renders the Needs Attention callout card with optional item capping
// and interactive TUI jump cues ([3] triage) when shown on the Overview tab.
func RenderAttentionCardEx(rec *state.RunRecord, d RunDigest, outerW int, maxLines, maxItems int, interactive bool, theme Theme, canRetryOpt ...bool) string {
	if len(d.AttentionSteps) == 0 && rec.RebootNotice == "" {
		return ""
	}
	canRetry := interactive
	if len(canRetryOpt) > 0 {
		canRetry = interactive && canRetryOpt[0]
	}
	ascii := theme.IsASCII()
	iw := CardInnerWidth(outerW, theme)
	hasFail := len(rec.Failures) > 0 || rec.Result == "failed" || rec.Result == "interrupted" || d.SecurityAttn > 0
	bdrStyle := theme.BorderWarn
	bdrColor := theme.BorderWarnC
	if hasFail {
		bdrStyle = theme.BorderDanger
		bdrColor = theme.BorderDangC
	}

	// Interactive TUI Overview: crisp, vertically capped summary with semantic action pills.
	if interactive && maxItems > 0 && len(d.AttentionItems) > 0 {
		var body []string
		shown := 0
		unresolved := 0
		for _, it := range d.AttentionItems {
			if it.Resolved || it.Snoozed {
				continue
			}
			unresolved++
			if shown >= maxItems {
				continue
			}
			shown++
			g, gs := attentionItemGlyphFor(theme, it)
			// Strict max-1-pill per Overview row matching actual actionable keys.
			tag := ""
			switch {
			case it.TeamIDMismatch:
				tag = theme.RenderPill("team-id!", theme.PillSoftDanger)
			case it.BundleIDMismatch:
				tag = theme.RenderPill("bundle-id!", theme.PillSoftDanger)
			case it.ErrorTag == "sha256!":
				tag = theme.RenderPill("sha256!", theme.PillSoftDanger)
			case it.Kind == AttnMacOS && it.IsBSI:
				tag = theme.RenderPill("BSI", theme.PillSoftDanger)
			case it.HasKEV:
				tag = theme.RenderPill("KEV", theme.PillSoftDanger)
			case it.HasHighCVE && it.Kind != AttnMacOS:
				tag = theme.RenderPill("CVE", theme.PillSoftDanger)
			case it.ErrorTag == "http 403":
				tag = theme.RenderPill("http 403", theme.PillSoftWarn)
			case it.AutoRolledBack:
				tag = theme.RenderPill("rolled-back", theme.PillSoftWarn)
			case it.ErrorTag == "net":
				tag = theme.RenderPill("net", theme.PillSoftWarn)
			case it.Kind == AttnDeferred && it.MinMacOS != "":
				tag = theme.RenderPill(it.MinMacOS, theme.PillTag)
			case it.Kind == AttnDeferred && it.MDMManaged:
				tag = theme.RenderPill("mdm", theme.PillTag)
			case it.Blocked:
				tag = theme.RenderPill("blocked", theme.PillTag)
			case it.canDirectUpgrade() && it.Replacement != "":
				tag = theme.RenderPill("m migrate", theme.PillAction)
			case it.canDirectUpgrade():
				tag = theme.RenderPill("u upgrade", theme.PillAction)
			case it.Kind == AttnSparkle && it.HomebrewCask != "":
				tag = theme.RenderPill("a adopt", theme.PillAction)
			case it.Kind == AttnSparkle:
				tag = theme.RenderPill("in-app", theme.PillTag)
			case it.Kind == AttnMacOS && it.IsCLT:
				tag = theme.RenderPill("CLT", theme.PillInfo)
			case it.Kind == AttnMacOS:
				tag = theme.RenderPill("o settings", theme.PillAction)
			case it.Kind == AttnFail:
				if rec.DryRun {
					tag = theme.RenderPill("r re-check", theme.PillSoftWarn)
				} else {
					tag = theme.RenderPill("r retry", theme.PillSoftWarn)
				}
			case it.Kind == AttnWarn:
				tag = theme.RenderPill("l logs", theme.PillTag)
			}
			tagW := lipgloss.Width(tag)
			leftW := iw - tagW - 2
			if tagW == 0 {
				leftW = iw
			}
			stepTag := ""
			if it.StepName != "" && !strings.HasPrefix(it.Title, it.StepName) {
				stepTag = theme.Dim.Render(SanitizeText(it.StepName, ascii)) + "  "
			}
			head := gs.Render(g) + "  " + stepTag + ColorizeArrows(SanitizeText(it.Title, ascii), theme, theme.Bold)
			if lipgloss.Width(head) > leftW {
				head = TruncateStyled(head, leftW, ascii)
			}
			if tag != "" {
				body = append(body, FitLineLeftRight(head, tag, iw))
			} else {
				body = append(body, head)
			}
		}
		if unresolved > shown {
			body = append(body, theme.Cyan.Render(fmt.Sprintf("   +%d more %s — press [3] to triage", unresolved-shown, pluralWord(unresolved-shown, "action", "actions"))))
		}
		if d.SnoozedAttn > 0 && len(body) > 0 {
			body = append(body, theme.Subtle.Render(SanitizeText(fmt.Sprintf("   · %d snoozed (press [3] then [Z] to review)", d.SnoozedAttn), ascii)))
		}
		if len(d.NetFailStepIDs) > 0 && len(body) > 0 {
			body = append(body, formatNetDropCallout(d.NetFailStepIDs, iw, true, canRetry, rec.DryRun, theme))
		}
		if len(body) == 0 {
			return ""
		}
		meta := fmt.Sprintf("%d open · [3] triage", unresolved)
		if theme.Mode == ModeColor {
			meta = theme.Dim.Render(fmt.Sprintf("%d open", unresolved)) + "  " + theme.RenderKeyHint("3", "triage", true)
		}
		title := IconPrefix(theme.Icons.TabAttention, "Needs attention")
		if theme.Mode == ModeColor {
			titleSty := theme.YellowB
			if hasFail {
				titleSty = theme.RedBold
			}
			title = titleSty.Render(IconPrefix(theme.Icons.TabAttention, "Needs attention"))
		}
		return RenderTitledCard(title, meta, body, outerW, 0, bdrStyle, bdrColor, theme)
	}

	var body []string
	var retryIDs []string
	for _, st := range d.AttentionSteps {
		if st.ID != "macos-updates" && st.ID != "apps-audit" {
			retryIDs = append(retryIDs, st.ID)
		}
		for _, p := range st.Problems {
			g, gs := theme.StatusGlyph(p.Severity)
			msgSty := theme.Yellow
			if p.Severity == state.StatusFail {
				msgSty = theme.Red
			}
			if maxLines < 1 {
				maxLines = 1
			}
			msgText := strings.TrimSpace(p.Message)
			if strings.HasPrefix(strings.ToLower(msgText), "net: ") {
				msgText = strings.TrimSpace(msgText[len("net: "):])
			}
			netBadge := ""
			if isNetworkProblem(p) {
				if ascii {
					netBadge = "[net] "
				} else {
					netBadge = theme.RenderPill("net", theme.PillSoftWarn) + " "
				}
			}
			safeShort := SanitizeText(st.ShortName, ascii)
			pre := fmt.Sprintf("%s %s  ", g, safeShort)
			lines := wrapText(msgText, iw-lipgloss.Width(pre)-lipgloss.Width(netBadge), ascii)
			if len(lines) == 0 {
				lines = []string{""}
			}
			if len(lines) > maxLines {
				lines = lines[:maxLines]
				ell := "…"
				if ascii {
					ell = "..."
				}
				lines[len(lines)-1] += " " + ell
			}
			body = append(body, gs.Render(g)+" "+theme.Bold.Render(safeShort)+"  "+netBadge+msgSty.Render(lines[0]))
			pad := strings.Repeat(" ", lipgloss.Width(pre))
			for _, ex := range lines[1:] {
				body = append(body, pad+msgSty.Render(ex))
			}
		}
		for _, u := range st.MacOSUpdates {
			nm := u.Name
			if u.Version != "" && !strings.Contains(nm, u.Version) {
				nm += " " + u.Version
			}
			ln := "  " + theme.Bold.Render(IconPrefix(theme.Icons.Apple, SanitizeText(nm, ascii)))
			if u.SizeKiB > 0 {
				ln += "  " + theme.Dim.Render(formatGB(u.SizeKiB))
			}
			if u.IsBSI {
				ln += "  " + theme.RedBold.Render("BSI security")
			} else if len(u.ActivelyExploitedCVEs) > 0 {
				ln += "  " + theme.RedBold.Render(fmt.Sprintf("[KEV] %s", pluralStr(len(u.ActivelyExploitedCVEs), "exploited CVE", "exploited CVEs")))
			} else if u.CVECount > 0 {
				ln += "  " + theme.Yellow.Render(pluralStr(u.CVECount, "CVE", "CVEs"))
			} else if u.IsCLT {
				ln += "  " + theme.Dim.Render("Command Line Tools")
			} else if u.Restart {
				ln += "  " + theme.Yellow.Render("restart required")
			}
			body = append(body, ln)
		}
		if outerW >= 112 && len(st.SparkleUpdates) >= 2 {
			colW := (iw - 4) / 2
			renderSpCell := func(sp state.SparkleUpdate) string {
				verRaw := fmt.Sprintf("%s -> %s", sp.Current, sp.Latest)
				right := ""
				if sp.HomebrewCask != "" {
					right = theme.Cyan.Render("[" + SanitizeText(sp.HomebrewCask, ascii) + "]")
				}
				maxName := colW - lipgloss.Width(SanitizeText(verRaw, ascii)) - lipgloss.Width(right) - 3
				if maxName < 8 {
					right = ""
					maxName = colW - lipgloss.Width(SanitizeText(verRaw, ascii)) - 2
				}
				appClean := ClipRunes(SanitizeText(sp.AppName, ascii), maxInt(6, maxName), ascii)
				left := theme.Bold.Render(appClean) + " " + ColorizeArrows(verRaw, theme, theme.Dim)
				if right != "" && lipgloss.Width(left)+lipgloss.Width(right)+2 <= colW {
					return FitLineLeftRight(left, right, colW)
				}
				return PadRightStyled(left, colW)
			}
			for i := 0; i < len(st.SparkleUpdates); i += 2 {
				if i+1 < len(st.SparkleUpdates) {
					body = append(body, "  "+renderSpCell(st.SparkleUpdates[i])+"  "+renderSpCell(st.SparkleUpdates[i+1]))
				} else {
					body = append(body, "  "+renderSpCell(st.SparkleUpdates[i]))
				}
			}
		} else {
			for _, sp := range st.SparkleUpdates {
				verTxt := ColorizeArrows(fmt.Sprintf("%s -> %s", sp.Current, sp.Latest), theme, theme.Dim)
				ln := "  " + theme.Bold.Render(SanitizeText(sp.AppName, ascii)) + "  " + verTxt
				if sp.HomebrewCask != "" {
					safeCask := SanitizeText(sp.HomebrewCask, ascii)
					hint := fmt.Sprintf("  (adopt: macup adopt --force %s)", safeCask)
					if lipgloss.Width(ln)+len(hint) <= iw {
						ln += theme.Dim.Render(hint)
					} else {
						tag := theme.Cyan.Render("[" + safeCask + "]")
						if lipgloss.Width(ln)+lipgloss.Width(tag)+2 <= iw {
							ln = FitLineLeftRight(ln, tag, iw)
						}
					}
				}
				body = append(body, ln)
			}
		}
		for _, dc := range st.DeferredCasks {
			g, gs := theme.Icons.StatusDeferred, theme.YellowB
			lbl := dc.Cask
			if dc.AppName != "" && !strings.EqualFold(dc.AppName, dc.Cask) {
				lbl = dc.AppName + " (" + dc.Cask + ")"
			}
			verTxt := ""
			if dc.Old != "" && dc.New != "" {
				verTxt = "  " + ColorizeArrows(fmt.Sprintf("%s -> %s", dc.Old, dc.New), theme, theme.Dim)
			}
			reason := dc.Reason
			if dc.EffectiveKind() == "formula" {
				reason = "formula · " + reason
			}
			if dc.Cached && dc.MinMacOS == "" {
				reason += " · cached"
			}
			secPrefix := ""
			if dc.SecuritySeverity == state.SeverityHigh || dc.SecuritySeverity == state.SeverityCritical {
				secPrefix = theme.RedBold.Render("[CVE] ")
			}
			body = append(body, gs.Render(g)+" "+secPrefix+theme.Bold.Render("Deferred")+"  "+theme.Bold.Render(SanitizeText(lbl, ascii))+verTxt+"  "+theme.Dim.Render("("+SanitizeText(reason, ascii)+")"))
		}
		body = append(body, formatStaticSecurityLines(st, iw, theme)...)
		if fixes := collectFixes(st); len(fixes) > 0 {
			var cmdStr string
			if theme.Mode == ModeColor {
				var styled []string
				for _, f := range fixes {
					styled = append(styled, theme.Cyan.Render(SanitizeText(f, ascii)))
				}
				cmdStr = strings.Join(styled, theme.Subtle.Render("  ·  "))
			} else {
				var plain []string
				for _, f := range fixes {
					plain = append(plain, SanitizeText(f, ascii))
				}
				cmdStr = strings.Join(plain, " | ")
			}
			if lipgloss.Width("  fix  "+cmdStr) <= iw {
				body = append(body, theme.Dim.Render("  fix  ")+cmdStr)
			} else {
				body = append(body, theme.Dim.Render("  fix  ")+theme.Cyan.Render(ClipRunes(SanitizeText(fixes[0], ascii), iw-7, ascii)))
				for _, f := range fixes[1:] {
					body = append(body, theme.Dim.Render("   or  ")+theme.Cyan.Render(ClipRunes(SanitizeText(f, ascii), iw-7, ascii)))
				}
			}
		}
	}
	if rec.RebootNotice != "" {
		g, gs := theme.StatusGlyph(state.StatusWarn)
		lines := wrapText(rec.RebootNotice, iw-18, ascii)
		body = append(body, gs.Render(g)+" "+theme.Bold.Render("Restart needed")+"  "+theme.Yellow.Render(lines[0]))
		for _, ex := range lines[1:] {
			body = append(body, "                  "+theme.Yellow.Render(ex))
		}
	}
	if len(d.NetFailStepIDs) > 0 {
		body = append(body, formatNetDropCallout(d.NetFailStepIDs, iw, false, false, rec.DryRun, theme))
	}
	if len(retryIDs) > 1 && !slices.Equal(retryIDs, d.NetFailStepIDs) {
		retryPrefix := "macup --only "
		retryLabel := "  retry all  "
		if rec.DryRun {
			retryPrefix = "macup check --only "
			retryLabel = "  re-check   "
		}
		body = append(body, theme.Dim.Render(retryLabel)+theme.Cyan.Render(SanitizeText(retryPrefix+strings.Join(retryIDs, ","), ascii)))
	}

	meta := pluralStr(max1(d.UnresolvedAttn), "issue", "issues")
	title := IconPrefix(theme.Icons.TabAttention, "Needs attention")
	return RenderTitledCard(title, meta, body, outerW, 0, bdrStyle, bdrColor, theme)
}

func formatNetDropCallout(stepIDs []string, iw int, interactive, canRetry, dryRun bool, theme Theme) string {
	ascii := theme.IsASCII()
	cmdPrefix := "macup --only "
	verb := "retry"
	if dryRun {
		cmdPrefix = "macup check --only "
		verb = "re-check"
	}
	cmd := cmdPrefix + strings.Join(stepIDs, ",")
	if !interactive && ascii {
		line := fmt.Sprintf("  net %s  %s  (%s; %s once online)", verb, cmd, pluralStr(len(stepIDs), "network drop", "network drops"), verb)
		return ClipRunes(line, iw, true)
	}
	lead := pluralStr(len(stepIDs), "step hit a network drop", "steps hit network drops")
	var msg string
	switch {
	case canRetry && iw < 68:
		msg = lead + " — R " + verb + " when online"
	case canRetry:
		msg = lead + " — press R to " + verb + " once back online"
	default:
		msg = lead + " — run: " + cmd + " once online"
		if lipgloss.Width(IconPrefix(theme.Icons.Wifi, msg))+3 > iw {
			msg = lead + " — " + cmd
		}
	}
	return "   " + theme.Yellow.Render(ClipRunes(SanitizeText(IconPrefix(theme.Icons.Wifi, msg), ascii), maxInt(10, iw-3), ascii))
}
