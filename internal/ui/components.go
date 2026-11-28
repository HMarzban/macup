package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/state"
)

const (
	TwoColBreakpoint = 94
	BentoGap         = 2
)

// RenderTitledCard draws a rounded card with its title and optional right-aligned meta
// embedded cleanly in the top border cap, guaranteeing exact outerW width and minInnerH height.
func RenderTitledCard(title, meta string, bodyLines []string, outerW, minInnerH int, borderStyle lipgloss.Style, borderColor lipgloss.TerminalColor, theme Theme) string {
	if outerW < 24 {
		outerW = 24
	}
	ascii := theme.IsASCII()
	tl, h, tr := "╭", "─", "╮"
	if ascii {
		tl, h, tr = "+", "-", "+"
	}

	tClean := SanitizeText(title, ascii)
	mClean := SanitizeText(meta, ascii)
	innerW := outerW - 4

	// Construct top border cap with embedded title + right-aligned meta.
	leftPart := borderStyle.Render(tl+h+" ") + theme.CardTitle.Render(tClean) + " "
	rightPart := borderStyle.Render(tr)
	if mClean != "" {
		// Truncate meta if card is narrow so fill >= 1.
		maxMeta := outerW - lipgloss.Width(leftPart) - 5
		if maxMeta > 4 {
			mClipped := ClipRunes(mClean, maxMeta, ascii)
			rightPart = " " + theme.Dim.Render(mClipped) + " " + borderStyle.Render(h+tr)
		}
	}
	fillW := outerW - lipgloss.Width(leftPart) - lipgloss.Width(rightPart)
	if fillW < 1 {
		maxT := outerW - 6
		leftPart = borderStyle.Render(tl+h+" ") + theme.CardTitle.Render(ClipRunes(tClean, maxT, ascii)) + " "
		rightPart = borderStyle.Render(tr)
		fillW = outerW - lipgloss.Width(leftPart) - lipgloss.Width(rightPart)
		if fillW < 1 {
			fillW = 1
		}
	}
	topCap := leftPart + borderStyle.Render(strings.Repeat(h, fillW)) + rightPart

	// Clip/normalize every body line to innerW so borders never drift.
	padded := make([]string, 0, maxInt(len(bodyLines), minInnerH))
	for _, ln := range bodyLines {
		padded = append(padded, ln)
	}
	for len(padded) < minInnerH {
		padded = append(padded, "")
	}
	_ = innerW

	b := lipgloss.RoundedBorder()
	if ascii {
		b = lipgloss.ASCIIBorder()
	}
	box := lipgloss.NewStyle().
		Border(b, false, true, true, true).
		Padding(0, 1).
		Width(outerW - 2)
	if theme.Mode == ModeColor && borderColor != nil {
		box = box.BorderForeground(borderColor)
	}
	return lipgloss.JoinVertical(lipgloss.Left, topCap, box.Render(strings.Join(padded, "\n")))
}

type kpiCell struct {
	label string
	val   string
	sub   string
}

func buildKPICells(rec *state.RunRecord, d RunDigest, theme Theme) [4]kpiCell {
	ascii := theme.IsASCII()

	// 0: UPDATES
	upVal := theme.HeroValue.Render(fmt.Sprintf("%d updated", d.TotalChanges))
	if d.TotalChanges == 0 {
		if rec.DryRun {
			upVal = theme.CyanBold.Render("dry-run")
		} else {
			upVal = theme.GreenBold.Render("0 updated")
		}
	}
	upSub := "all tools up to date"
	if d.TotalChanges > 0 {
		upSub = fmt.Sprintf("%s · %d current", pluralStr(len(d.Groups), "group", "groups"), len(d.AllCurrent))
	} else if len(d.AllCurrent) > 0 {
		upSub = fmt.Sprintf("%d tools verified current", len(d.AllCurrent))
	}

	// 1: DURATION
	durVal := theme.HeroValue.Render(FormatDur(rec.DurationSec))
	if rec.EstTotalSec > 0 && rec.DurationSec > 0 {
		if rec.DurationSec*2 < rec.EstTotalSec && rec.EstTotalSec-rec.DurationSec >= 30 {
			tag := " ▼ faster"
			if ascii {
				tag = " -fast"
			}
			durVal += theme.Green.Render(tag)
		} else if rec.DurationSec > int(float64(rec.EstTotalSec)*1.5) && rec.DurationSec-rec.EstTotalSec >= 30 {
			tag := " ▲ slower"
			if ascii {
				tag = " +slow"
			}
			durVal += theme.Yellow.Render(tag)
		}
	}
	var durSubParts []string
	if d.StepSumSec > rec.DurationSec+5 {
		durSubParts = append(durSubParts, FormatDur(d.StepSumSec)+" work")
	}
	if est := FormatEst(rec.EstTotalSec); est != "" {
		durSubParts = append(durSubParts, "usual "+est)
	} else if !rec.Parallel {
		durSubParts = append(durSubParts, "serial run")
	}
	durSub := strings.Join(durSubParts, " · ")
	if durSub == "" {
		durSub = fmt.Sprintf("%d steps ran", len(d.RanByDur))
	}

	// 2: SPACE
	spaceDash := "—"
	if ascii {
		spaceDash = "-"
	}
	spaceVal := theme.HeroValue.Render(spaceDash)
	spaceSub := "disk unchanged"
	netKiB := rec.DiskAfterKiB - rec.DiskBeforeKiB
	brewFreed := d.HealthMap["brewfreed"]
	hkFreed := d.HealthMap["freed"]
	switch {
	case rec.DiskBeforeKiB > 0 && rec.DiskAfterKiB > 0 && netKiB >= 51200:
		spaceVal = theme.GreenBold.Render("+" + formatGB(netKiB) + " freed")
		spaceSub = formatGB(rec.DiskAfterKiB) + " free on disk"
	case brewFreed != "" || hkFreed != "":
		if hkFreed != "" {
			spaceVal = theme.GreenBold.Render(hkFreed + " freed")
		} else {
			spaceVal = theme.GreenBold.Render("+" + brewFreed + " freed")
		}
		if rec.DiskAfterKiB > 0 {
			spaceSub = formatGB(rec.DiskAfterKiB) + " free on disk"
		} else {
			spaceSub = "caches reclaimed"
		}
	case rec.DiskBeforeKiB > 0 && rec.DiskAfterKiB > 0 && netKiB <= -51200:
		spaceVal = theme.HeroValue.Render("-" + formatGB(-netKiB))
		spaceSub = formatGB(rec.DiskAfterKiB) + " free on disk"
	case rec.DiskAfterKiB > 0:
		spaceVal = theme.HeroValue.Render(formatGB(rec.DiskAfterKiB))
		spaceSub = "free on disk"
	}

	// 3: HEALTH
	var hlVal, hlSub string
	hb := d.HealthMap["Homebrew"]
	dkUp := d.HealthMap["Docker"] != "" || d.HealthMap["Supabase"] != ""
	switch {
	case len(rec.Failures) > 0 || rec.Result == "failed":
		hlVal = theme.RedBold.Render(pluralStr(max1(len(rec.Failures)), "failure", "failures"))
		hlSub = fallbackStr("Homebrew "+hb, "check attention")
	case rec.RebootNotice != "":
		hlVal = theme.YellowB.Render("Restart needed")
		hlSub = fallbackStr("Homebrew "+hb, "reboot required")
	case d.UnresolvedAttn > 0:
		hlVal = theme.YellowB.Render(pluralStr(d.UnresolvedAttn, "attention", "attention"))
		if strings.HasPrefix(hb, "0 ") {
			hlSub = "Homebrew 0 outdated"
		} else if hb != "" {
			hlSub = "Homebrew " + hb
		} else {
			hlSub = "review items below"
		}
	case strings.HasPrefix(hb, "0 "):
		hlVal = theme.GreenBold.Render("0 outdated")
		if dkUp {
			hlSub = "Homebrew · Docker ok"
		} else {
			hlSub = "Homebrew healthy"
		}
	default:
		hlVal = theme.GreenBold.Render("Healthy")
		hlSub = "all checks passed"
	}

	return [4]kpiCell{
		{label: "UPDATES", val: upVal, sub: SanitizeText(upSub, ascii)},
		{label: "DURATION", val: durVal, sub: SanitizeText(durSub, ascii)},
		{label: "SPACE", val: spaceVal, sub: SanitizeText(spaceSub, ascii)},
		{label: "HEALTH", val: hlVal, sub: SanitizeText(hlSub, ascii)},
	}
}

// RenderHeroAndKPI draws the unified top Hero Masthead + 4-column (wide) or 2x2 (narrow) KPI strip.
func RenderHeroAndKPI(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) string {
	ascii := theme.IsASCII()
	bdr := theme.Border
	tl, tr, h, v := "╭", "╮", "─", "│"
	if ascii {
		tl, tr, h, v = "+", "+", "-", "|"
	}
	innerW := outerW - 4

	var lines []string
	lines = append(lines, bdr.Render(tl+strings.Repeat(h, outerW-2)+tr))

	// Row 1: Brand mark + metadata (right-aligned)
	brandGlyph := "✦"
	if ascii {
		brandGlyph = "*"
	}
	brand := theme.Title.Render(brandGlyph+" macup "+rec.Version)
	if rec.DryRun {
		brand += " " + theme.RenderPill("DRY RUN", theme.PillDryTag)
	}
	when := "unknown time"
	if !rec.Start.IsZero() {
		when = rec.Start.Format("Mon 02 Jan · 15:04")
		if !rec.End.IsZero() && rec.End.Format("15:04") != rec.Start.Format("15:04") {
			when += "–" + rec.End.Format("15:04")
		}
	}
	metaParts := []string{when}
	if rec.Host != "" {
		metaParts = append(metaParts, rec.Host)
	}
	if rec.MacOS != "" {
		metaParts = append(metaParts, "macOS "+rec.MacOS)
	}
	maxMetaW := innerW - lipgloss.Width(brand) - 2
	for len(metaParts) > 1 && lipgloss.Width(SanitizeText(strings.Join(metaParts, " · "), ascii)) > maxMetaW {
		if rec.Host != "" && len(metaParts) == 3 {
			metaParts = []string{metaParts[0], metaParts[2]} // drop host before macOS
		} else {
			metaParts = metaParts[:len(metaParts)-1]
		}
	}
	metaStr := theme.Dim.Render(ClipRunes(SanitizeText(strings.Join(metaParts, " · "), ascii), maxMetaW, ascii))
	lines = append(lines, bdr.Render(v)+" "+FitLineLeftRight(brand, metaStr, innerW)+" "+bdr.Render(v))

	// Breathing row
	lines = append(lines, bdr.Render(v)+strings.Repeat(" ", outerW-2)+bdr.Render(v))

	// Row 3: Tier-1 Verdict Pill + Step Counts + optional Tier-2 Parallel Pill
	vGlyph, _ := theme.StatusGlyph(d.VerdictStatus)
	var pillStyle lipgloss.Style
	switch {
	case rec.DryRun && d.VerdictStatus == state.StatusOK:
		pillStyle = theme.PillDry
	case d.VerdictStatus == state.StatusFail:
		pillStyle = theme.PillFail
	case d.VerdictStatus == state.StatusWarn:
		pillStyle = theme.PillWarn
	default:
		pillStyle = theme.PillOK
	}
	verdictPill := theme.RenderPill(vGlyph+" "+d.VerdictPillText, pillStyle)

	parPill := ""
	if rec.Parallel && d.SpeedupRatio >= 1.15 {
		pTxt := fmt.Sprintf("∥ %.1f× parallel", d.SpeedupRatio)
		if ascii {
			pTxt = fmt.Sprintf("%.1fx parallel", d.SpeedupRatio)
		}
		parPill = theme.RenderPill(pTxt, theme.PillPar)
	}

	cntAvail := innerW - lipgloss.Width(verdictPill) - lipgloss.Width(parPill) - 4
	cntStr := SanitizeText(d.CountsText, ascii)
	dotSep := " · "
	if ascii {
		dotSep = " | "
	}
	if d.PWText != "" && lipgloss.Width(cntStr+dotSep+d.PWText) <= cntAvail {
		cntStr += dotSep + SanitizeText(d.PWText, ascii)
	}
	leftHero := verdictPill + "  " + theme.Dim.Render(ClipRunes(cntStr, maxInt(cntAvail, 10), ascii))
	lines = append(lines, bdr.Render(v)+" "+FitLineLeftRight(leftHero, parPill, innerW)+" "+bdr.Render(v))

	// KPI Strip
	lines = append(lines, renderKPIGrid(rec, d, outerW, true, theme))
	return strings.Join(lines, "\n")
}

// RenderKPIStripOnly renders a standalone rounded 4-col (wide) or 2x2 (narrow) KPI strip
// for the Interactive Report Overview tab (avoids repeating the Masthead already in the top bar!).
func RenderKPIStripOnly(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) string {
	return renderKPIGrid(rec, d, outerW, false, theme)
}

func renderKPIGrid(rec *state.RunRecord, d RunDigest, outerW int, attachedToHero bool, theme Theme) string {
	ascii := theme.IsASCII()
	bdr := theme.Border
	tl, tr, bl, br, h, v, ml, mr, tm, bm, cx := "╭", "╮", "╰", "╯", "─", "│", "├", "┤", "┬", "┴", "┼"
	if ascii {
		tl, tr, bl, br, h, v, ml, mr, tm, bm, cx = "+", "+", "+", "+", "-", "|", "+", "+", "+", "+", "+"
	}
	topL, topR := tl, tr
	if attachedToHero {
		topL, topR = ml, mr
	}

	cells := buildKPICells(rec, d, theme)
	renderCellLine := func(txt string, cellW int) string {
		inner := cellW - 2
		return " " + PadRightStyled(txt, inner) + " "
	}

	var lines []string
	if outerW >= TwoColBreakpoint {
		avail := outerW - 5
		base, rem := avail/4, avail%4
		cw := [4]int{base, base, base, base}
		for i := 0; i < rem; i++ {
			cw[i]++
		}
		topSep := topL + strings.Repeat(h, cw[0]) + tm + strings.Repeat(h, cw[1]) + tm + strings.Repeat(h, cw[2]) + tm + strings.Repeat(h, cw[3]) + topR
		botSep := bl + strings.Repeat(h, cw[0]) + bm + strings.Repeat(h, cw[1]) + bm + strings.Repeat(h, cw[2]) + bm + strings.Repeat(h, cw[3]) + br
		lines = append(lines, bdr.Render(topSep))

		row0 := bdr.Render(v)
		row1 := bdr.Render(v)
		row2 := bdr.Render(v)
		for i := 0; i < 4; i++ {
			inW := cw[i] - 2
			row0 += renderCellLine(theme.Label.Render(ClipRunes(cells[i].label, inW, ascii)), cw[i]) + bdr.Render(v)
			row1 += renderCellLine(cells[i].val, cw[i]) + bdr.Render(v)
			row2 += renderCellLine(theme.Dim.Render(ClipRunes(cells[i].sub, inW, ascii)), cw[i]) + bdr.Render(v)
		}
		lines = append(lines, row0, row1, row2, bdr.Render(botSep))
	} else {
		avail := outerW - 3
		c0 := (avail + 1) / 2
		c1 := avail - c0
		cw := [2]int{c0, c1}

		topSep := topL + strings.Repeat(h, c0) + tm + strings.Repeat(h, c1) + topR
		midSep := ml + strings.Repeat(h, c0) + cx + strings.Repeat(h, c1) + mr
		botSep := bl + strings.Repeat(h, c0) + bm + strings.Repeat(h, c1) + br
		lines = append(lines, bdr.Render(topSep))
		for pair := 0; pair < 2; pair++ {
			if pair == 1 {
				lines = append(lines, bdr.Render(midSep))
			}
			a, b := cells[pair*2], cells[pair*2+1]
			lines = append(lines,
				bdr.Render(v)+renderCellLine(theme.Label.Render(ClipRunes(a.label, cw[0]-2, ascii)), cw[0])+bdr.Render(v)+renderCellLine(theme.Label.Render(ClipRunes(b.label, cw[1]-2, ascii)), cw[1])+bdr.Render(v),
				bdr.Render(v)+renderCellLine(a.val, cw[0])+bdr.Render(v)+renderCellLine(b.val, cw[1])+bdr.Render(v),
				bdr.Render(v)+renderCellLine(theme.Dim.Render(ClipRunes(a.sub, cw[0]-2, ascii)), cw[0])+bdr.Render(v)+renderCellLine(theme.Dim.Render(ClipRunes(b.sub, cw[1]-2, ascii)), cw[1])+bdr.Render(v),
			)
		}
		lines = append(lines, bdr.Render(botSep))
	}

	return strings.Join(lines, "\n")
}

// RenderAttentionCard renders the full-width priority callout card when problems/updates exist.
func RenderAttentionCard(rec *state.RunRecord, d RunDigest, outerW int, maxLines int, theme Theme) string {
	if len(d.AttentionSteps) == 0 && rec.RebootNotice == "" {
		return ""
	}
	ascii := theme.IsASCII()
	iw := outerW - 4
	hasFail := len(rec.Failures) > 0 || rec.Result == "failed" || rec.Result == "interrupted"
	bdrStyle := theme.BorderWarn
	bdrColor := theme.BorderWarnC
	if hasFail {
		bdrStyle = theme.BorderDanger
		bdrColor = theme.BorderDangC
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
			pre := fmt.Sprintf("%s %s  ", g, st.ShortName)
			lines := wrapText(p.Message, iw-lipgloss.Width(pre), ascii)
			if len(lines) > maxLines {
				lines = lines[:maxLines]
				ell := "…"
				if ascii {
					ell = "..."
				}
				lines[len(lines)-1] += " " + ell
			}
			body = append(body, gs.Render(g)+" "+theme.Bold.Render(st.ShortName)+"  "+msgSty.Render(lines[0]))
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
			ln := "  " + theme.Bold.Render(nm)
			if u.SizeKiB > 0 {
				ln += "  " + theme.Dim.Render(formatGB(u.SizeKiB))
			}
			if u.Restart {
				ln += "  " + theme.Yellow.Render("restart required")
			}
			body = append(body, ln)
		}
		if outerW >= 112 && len(st.SparkleUpdates) >= 2 {
			// Crisp 2-column Sparkle grid on wide terminals!
			colW := (iw - 4) / 2
			renderSpCell := func(sp state.SparkleUpdate) string {
				verRaw := fmt.Sprintf("%s -> %s", sp.Current, sp.Latest)
				right := ""
				if sp.HomebrewCask != "" {
					right = theme.Cyan.Render("[" + sp.HomebrewCask + "]")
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
				ln := "  " + theme.Bold.Render(sp.AppName) + "  " + verTxt
				if sp.HomebrewCask != "" {
					hint := fmt.Sprintf("  (adopt: macup adopt --force %s)", sp.HomebrewCask)
					if lipgloss.Width(ln)+len(hint) <= iw {
						ln += theme.Dim.Render(hint)
					}
				}
				body = append(body, ln)
			}
		}
		for _, dc := range st.DeferredCasks {
			g, gs := theme.StatusGlyph(state.StatusWarn)
			lbl := dc.Cask
			if dc.AppName != "" && !strings.EqualFold(dc.AppName, dc.Cask) {
				lbl = dc.AppName + " (" + dc.Cask + ")"
			}
			verTxt := ""
			if dc.Old != "" && dc.New != "" {
				verTxt = "  " + ColorizeArrows(fmt.Sprintf("%s -> %s", dc.Old, dc.New), theme, theme.Dim)
			}
			reason := dc.Reason
			if dc.Cached {
				reason += " · cached"
			}
			body = append(body, gs.Render(g)+" "+theme.Bold.Render("Deferred")+"  "+theme.Bold.Render(lbl)+verTxt+"  "+theme.Dim.Render("("+SanitizeText(reason, ascii)+")"))
		}
		if fixes := collectFixes(st); len(fixes) > 0 {
			cmdStr := strings.Join(fixes, theme.Subtle.Render(" · "))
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
	if len(retryIDs) > 1 {
		body = append(body, theme.Dim.Render("  retry all  ")+theme.Cyan.Render("macup --only "+strings.Join(retryIDs, ",")))
	}

	meta := pluralStr(max1(d.UnresolvedAttn), "issue", "issues")
	return RenderTitledCard("Needs attention", meta, body, outerW, 0, bdrStyle, bdrColor, theme)
}

// BuildWhatChangedLines generates body lines for the What Changed card (used in both Bento static & TUI Overview).
func BuildWhatChangedLines(rec *state.RunRecord, d RunDigest, innerW int, full bool, maxGroupItems int, theme Theme) []string {
	ascii := theme.IsASCII()
	var lines []string

	lw := 13
	if d.TotalChanges == 0 {
		if rec.DryRun {
			lines = append(lines, theme.Dim.Render("Dry-run complete: no changes were applied."))
		} else {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, gs.Render(g)+" "+theme.Green.Render("Everything is already on its latest version."))
		}
	} else {
		for _, g := range d.Groups {
			lab := g
			if n := len(d.ByGroup[g]); n > 1 {
				lab += fmt.Sprintf(" (%d)", n)
			}
			if len(lab)+2 > lw {
				lw = len(lab) + 2
			}
		}
		capW := 20
		if innerW >= 72 {
			capW = 26
		}
		if lw > capW {
			lw = capW
		}
		for _, g := range d.Groups {
			items := make([]string, 0, len(d.ByGroup[g]))
			for _, ch := range d.ByGroup[g] {
				disp := ch.Display
				if ch.MajorBump {
					disp += " [MAJOR]"
				}
				items = append(items, disp)
			}
			n := len(items)
			if !full && maxGroupItems > 0 && n > maxGroupItems {
				items = append(items[:maxGroupItems], fmt.Sprintf("+%d more", n-maxGroupItems))
			}
			lab := g
			if n > 1 {
				lab += fmt.Sprintf(" (%d)", n)
			}
			avail := innerW - lw
			if avail < 16 {
				avail = 16
			}
			packed := packCSV(items, avail, ascii)
			if !full && len(packed) > 3 {
				packed = append(packed[:2], fmt.Sprintf("+more in %s (macup --last --full)", g))
			}
			for i, ln := range packed {
				lStr := ""
				if i == 0 {
					lStr = lab
				}
				lPad := PadRightRunes(lStr, lw, ascii)
				if i == 0 && len([]rune(lStr)) >= lw {
					lPad = ClipRunes(lStr, lw-1, ascii) + " "
				}
				lines = append(lines, theme.Bold.Render(lPad)+ColorizeArrows(ln, theme, lipgloss.NewStyle()))
			}
		}
	}

	if len(d.CurrentFiltered) > 0 {
		if full {
			curItems := make([]string, 0, len(d.CurrentFiltered))
			for _, c := range d.CurrentFiltered {
				curItems = append(curItems, strings.TrimSpace(c.Name+" "+c.Version))
			}
			for i, ln := range packCSV(curItems, innerW-lw, ascii) {
				lbl := ""
				if i == 0 {
					lbl = "Current"
				}
				lines = append(lines, theme.Dim.Render(PadRightRunes(lbl, lw, ascii)+ln))
			}
		} else {
			names := make([]string, 0, len(d.CurrentFiltered))
			for _, c := range d.CurrentFiltered {
				names = append(names, c.Name)
			}
			pre := PadRightRunes("Current", lw, ascii)
			lines = append(lines, theme.Dim.Render(pre+oneLineItems(innerW-lw, names, ascii)))
		}
	}
	return lines
}

// BuildHealthLines generates body lines for the System Health card.
func BuildHealthLines(d RunDigest, innerW int, theme Theme) []string {
	ascii := theme.IsASCII()
	var lines []string
	for _, hr := range d.HealthRows {
		wrapped := wrapText(hr.Val, innerW-10, ascii)
		for i, ln := range wrapped {
			lbl := ""
			if i == 0 {
				lbl = hr.Label
			}
			lines = append(lines, theme.Dim.Render(fmt.Sprintf("%-10s", lbl))+hr.Style(theme).Render(ln))
		}
	}
	return lines
}

// BuildWaterfallLines renders the sleek 5-lane DAG mini-waterfall using 25%-height ━/╸ bars on ─ tracks.
func BuildWaterfallLines(rec *state.RunRecord, innerW int, highlightStepID string, theme Theme) []string {
	ascii := theme.IsASCII()
	wall := float64(rec.DurationSec)
	if wall <= 0 {
		return nil
	}
	laneNames := map[state.Lane]string{
		state.LaneBrew:       "Brew",
		state.LaneToolchains: "Toolchains",
		state.LaneSystem:     "System",
		state.LaneServices:   "Services",
		state.LaneWrapup:     "Wrap-up",
	}

	byLane := make(map[state.Lane][]state.StepRecord)
	for _, s := range rec.Steps {
		if s.Status == state.StatusSkip || s.Status == state.StatusPending {
			continue
		}
		byLane[s.Lane] = append(byLane[s.Lane], s)
	}

	const laneW = 10
	const durW = 6
	trackW := innerW - laneW - 2 - 1 - durW
	if trackW < 12 {
		trackW = 12
	}

	fullCh, halfCh, parCh, emptyCh := "━", "╸", "━", "─"
	if theme.Mode == ModeMono {
		parCh = "═"
	} else if ascii {
		fullCh, halfCh, parCh, emptyCh = "=", "-", "#", "."
	}

	usedOK, usedPar, usedWarn, usedFail := false, false, false, false
	var lines []string

	for _, lane := range state.LaneOrder {
		steps := byLane[lane]
		if len(steps) == 0 {
			continue
		}
		minS, maxE := steps[0].StartOffsetSec, steps[0].StartOffsetSec+steps[0].DurationSec
		for _, s := range steps[1:] {
			if s.StartOffsetSec < minS {
				minS = s.StartOffsetSec
			}
			if e := s.StartOffsetSec + s.DurationSec; e > maxE {
				maxE = e
			}
		}
		span := maxE - minS
		if span < 0 {
			span = 0
		}

		var bar strings.Builder
		for c := 0; c < trackW; c++ {
			t0 := float64(c) * wall / float64(trackW)
			t1 := float64(c+1) * wall / float64(trackW)
			tm := (t0 + t1) / 2.0

			activeN := 0
			worst := state.StatusOK
			maxEndInCell := 0.0
			isHighlighted := false

			for _, s := range steps {
				s0 := float64(s.StartOffsetSec)
				dur := float64(s.DurationSec)
				if dur < 0.5 {
					dur = 0.5
				}
				s1 := s0 + dur
				if tm >= s0 && tm < s1 || (s0 >= t0 && s0 < t1) {
					activeN++
					if s.Status.Rank() > worst.Rank() {
						worst = s.Status
					}
					if s1 > maxEndInCell {
						maxEndInCell = s1
					}
					if highlightStepID != "" && s.ID == highlightStepID {
						isHighlighted = true
					}
				}
			}

			if activeN == 0 {
				bar.WriteString(theme.Track.Render(emptyCh))
				continue
			}

			ch := fullCh
			if maxEndInCell > t0 && maxEndInCell < t0+(t1-t0)*0.6 {
				ch = halfCh
			}

			switch {
			case worst == state.StatusFail:
				usedFail = true
				if ascii {
					ch = "x"
				}
				bar.WriteString(theme.Red.Render(ch))
			case worst == state.StatusWarn:
				usedWarn = true
				if ascii {
					ch = "!"
				}
				bar.WriteString(theme.Yellow.Render(ch))
			case activeN >= 2 && rec.Parallel:
				usedPar = true
				if isHighlighted {
					bar.WriteString(theme.CyanBold.Render(parCh))
				} else {
					bar.WriteString(theme.Magenta.Render(parCh))
				}
			default:
				usedOK = true
				if isHighlighted {
					bar.WriteString(theme.GreenBold.Render(ch))
				} else {
					bar.WriteString(theme.Cyan.Render(ch))
				}
			}
		}

		name := laneNames[lane]
		if name == "" {
			name = string(lane)
		}
		lines = append(lines, fmt.Sprintf("%s  %s %s",
			theme.Dim.Render(PadRightRunes(name, laneW, ascii)),
			bar.String(),
			theme.Dim.Render(fmt.Sprintf("%*s", durW, FormatDur(span))),
		))
	}

	if len(lines) == 0 {
		return nil
	}

	// Clean time axis row aligned beneath trackW.
	tStart := "0s"
	tMid := FormatDur(rec.DurationSec / 2)
	tEnd := FormatDur(rec.DurationSec)
	axis := tStart
	midPos := trackW/2 - len(tMid)/2
	if midPos > len(axis) {
		axis += strings.Repeat(" ", midPos-len(axis)) + tMid
	}
	if trackW-len(tEnd) > len(axis) {
		axis += strings.Repeat(" ", trackW-len(tEnd)-len(axis)) + tEnd
	}
	lines = append(lines, strings.Repeat(" ", laneW+2)+theme.Subtle.Render(axis))

	// Micro-legend placed cleanly BELOW the time axis so it never touches the bars.
	var keyParts []string
	if usedOK {
		keyParts = append(keyParts, theme.Cyan.Render(fullCh)+" "+theme.Subtle.Render("ok"))
	}
	if usedPar {
		keyParts = append(keyParts, theme.Magenta.Render(parCh)+" "+theme.Subtle.Render("parallel"))
	}
	if usedWarn {
		wCh := fullCh
		if ascii {
			wCh = "!"
		}
		keyParts = append(keyParts, theme.Yellow.Render(wCh)+" "+theme.Subtle.Render("warn"))
	}
	if usedFail {
		fCh := fullCh
		if ascii {
			fCh = "x"
		}
		keyParts = append(keyParts, theme.Red.Render(fCh)+" "+theme.Subtle.Render("fail"))
	}
	if len(keyParts) > 0 {
		lines = append(lines, strings.Repeat(" ", laneW+2)+strings.Join(keyParts, "  "))
	}
	return lines
}

// BuildSlowestLines renders sleek half-cell ━/╸ timing bars with tabular durations & fast/slow tags.
func BuildSlowestLines(rec *state.RunRecord, d RunDigest, innerW int, full bool, theme Theme) []string {
	if len(d.RanByDur) == 0 {
		return nil
	}
	ascii := theme.IsASCII()
	limit := 6
	if full || len(d.RanByDur) < limit {
		limit = len(d.RanByDur)
	}
	shown := d.RanByDur[:limit]

	maxS := shown[0].DurationSec
	if maxS < 1 {
		maxS = 1
	}

	// Check if any row has a notable speed delta vs historical estimate.
	type deltaInfo struct {
		short string
		long  string
		style lipgloss.Style
	}
	deltas := make([]deltaInfo, len(shown))
	hasAnyDelta := false
	for i, s := range shown {
		if s.EstSec <= 0 {
			continue
		}
		est := FormatEst(s.EstSec)
		if s.DurationSec > int(float64(s.EstSec)*1.5) && s.DurationSec-s.EstSec >= 30 {
			hasAnyDelta = true
			sh := "▲slow"
			lg := "usual " + est + " · ▲ slower"
			if ascii {
				sh = "+slow"
				lg = "usual " + est + " | +slower"
			}
			deltas[i] = deltaInfo{short: sh, long: lg, style: theme.Yellow}
		} else if s.DurationSec*2 < s.EstSec && s.EstSec-s.DurationSec >= 30 {
			hasAnyDelta = true
			sh := "▼fast"
			lg := "usual " + est + " · ▼ faster"
			if ascii {
				sh = "-fast"
				lg = "usual " + est + " | -faster"
			}
			deltas[i] = deltaInfo{short: sh, long: lg, style: theme.Green}
		} else {
			deltas[i] = deltaInfo{long: "usual " + est, style: theme.Dim}
		}
	}

	fullCh, halfCh, emptyCh := "━", "╸", "─"
	if ascii {
		fullCh, halfCh, emptyCh = "=", "-", "."
	}

	wideMode := innerW >= 64
	nameW := 17
	if innerW >= 54 {
		nameW = 19
	}
	var bw int
	if wideMode {
		// Reserve ~24 cols for long estimate/speed delta note, give the rest fluidly to the bar!
		deltaW := 24
		bw = innerW - nameW - 1 - 1 - 6 - 2 - deltaW
		if bw < 14 {
			bw = 14
		}
		if bw > 54 {
			bw = 54
		}
	} else {
		bw = innerW - nameW - 1 - 1 - 6
		if hasAnyDelta {
			bw -= 6
		}
		if bw < 8 {
			bw = 8
		}
	}

	var lines []string
	for i, s := range shown {
		halves := int(math.Round(float64(s.DurationSec) * float64(bw*2) / float64(maxS)))
		if s.DurationSec > 0 && halves == 0 {
			halves = 1
		}
		if halves > bw*2 {
			halves = bw * 2
		}
		fc, hc := halves/2, halves%2
		ec := bw - fc - hc
		barStyle := theme.Cyan
		if s.Status == state.StatusWarn {
			barStyle = theme.Yellow
		} else if s.Status == state.StatusFail {
			barStyle = theme.Red
		}
		barStr := barStyle.Render(strings.Repeat(fullCh, fc)+strings.Repeat(halfCh, hc)) + theme.Track.Render(strings.Repeat(emptyCh, ec))
		durStr := theme.Dim.Render(fmt.Sprintf("%6s", FormatDur(s.DurationSec)))
		nm := PadRightRunes(s.ShortName, nameW, ascii)

		row := nm + " " + barStr + " " + durStr
		if wideMode {
			if deltas[i].long != "" {
				row += "  " + deltas[i].style.Render(ClipRunes(deltas[i].long, innerW-nameW-bw-10, ascii))
			}
		} else if hasAnyDelta {
			if deltas[i].short != "" {
				row += " " + deltas[i].style.Render(fmt.Sprintf("%-5s", deltas[i].short))
			} else {
				row += "      "
			}
		}
		lines = append(lines, row)
	}

	// Compact summary caption at bottom of Slowest card.
	capParts := []string{fmt.Sprintf("%d of %d steps", len(shown), len(d.RanByDur))}
	if d.SpeedupRatio >= 1.15 {
		sp := fmt.Sprintf("%.1f× faster via DAG", d.SpeedupRatio)
		if ascii {
			sp = fmt.Sprintf("%.1fx faster via DAG", d.SpeedupRatio)
		}
		capParts = append(capParts, sp)
	}
	lines = append(lines, theme.Subtle.Render(SanitizeText(strings.Join(capParts, " · "), ascii)))
	return lines
}

// RenderEveryStepCard renders the full step-by-step table grouped by lane (`--full`).
func RenderEveryStepCard(rec *state.RunRecord, outerW int, theme Theme) string {
	ascii := theme.IsASCII()
	iw := outerW - 4
	mw := 1
	if ascii {
		mw = 2
	}
	sw := iw - mw - 1 - 3 - 20 - 7
	if sw < 14 {
		sw = 14
	}

	var body []string
	var lastLane state.Lane
	for _, st := range rec.Steps {
		if st.Lane != lastLane {
			if lastLane != "" {
				body = append(body, "")
			}
			lastLane = st.Lane
			body = append(body, theme.LaneHdr.Render(st.Lane.Title()))
		}
		g, gs := theme.StatusGlyph(st.Status)
		sumTxt := st.Summary
		if sumTxt == "" && st.Status == state.StatusSkip {
			sumTxt = "not selected"
		}
		wrapped := wrapText(sumTxt, sw, ascii)
		durTxt := ""
		if st.Status != state.StatusSkip {
			durTxt = FormatDur(st.DurationSec)
		}
		sumStyle := lipgloss.NewStyle()
		nmStyle := theme.Bold
		switch st.Status {
		case state.StatusWarn:
			sumStyle = theme.Yellow
		case state.StatusFail:
			sumStyle = theme.Red
		case state.StatusSkip:
			sumStyle = theme.Dim
			nmStyle = theme.Dim
		}
		body = append(body, fmt.Sprintf("%s %s %s %s%s",
			gs.Render(g),
			theme.Dim.Render(fmt.Sprintf("%02d", st.Index)),
			nmStyle.Render(PadRightRunes(st.ShortName, 20, ascii)),
			ColorizeArrows(PadRightRunes(wrapped[0], sw, ascii), theme, sumStyle),
			theme.Dim.Render(fmt.Sprintf("%7s", durTxt)),
		))
		pad := strings.Repeat(" ", mw+1+3+20)
		for _, extra := range wrapped[1:] {
			body = append(body, pad+sumStyle.Render(extra))
		}
		for _, det := range st.Details {
			for _, dl := range wrapText(det, sw+7, ascii) {
				body = append(body, pad+theme.Dim.Render(dl))
			}
		}
	}
	return RenderTitledCard("Every step", fmt.Sprintf("%d steps", len(rec.Steps)), body, outerW, 0, theme.Border, theme.BorderFg, theme)
}

// RenderFooterRail draws the quiet unboxed 1-2 line utility rail below the Bento cards.
func RenderFooterRail(rec *state.RunRecord, outerW int, full bool, theme Theme) string {
	ascii := theme.IsASCII()
	sep := "  ·  "
	if ascii {
		sep = "  |  "
	}

	logPath := leftClipPath(fallbackStr(rec.LogShort, rec.LogPath), outerW-24, ascii)
	logDisplay := logPath
	if rec.LogPath != "" && theme.Mode == ModeColor && SupportsOSC() {
		logDisplay = OSCLink("file://"+rec.LogPath, logPath, theme.Mode)
	}

	left := "  " + theme.Subtle.Render("log ") + theme.Dim.Render(logDisplay)
	right := theme.Subtle.Render("more: ") + theme.Cyan.Render("macup report")
	if full {
		if rec.MDPath != "" {
			right = theme.Subtle.Render("md: ") + theme.Dim.Render(leftClipPath(rec.MDPath, 36, ascii))
		}
	} else {
		right = theme.Subtle.Render("more: ") + theme.Cyan.Render("macup --last --full")
	}

	if lipgloss.Width(left)+lipgloss.Width(sep)+lipgloss.Width(right) <= outerW {
		return left + theme.Subtle.Render(sep) + right
	}
	return left + "\n  " + right
}

// RenderScrollbackReceipt renders a crisp 6-9 line cohesive receipt left in terminal scrollback
// after exiting the Interactive Report TUI.
func RenderScrollbackReceipt(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) string {
	ascii := theme.IsASCII()
	iw := outerW - 4
	vGlyph, _ := theme.StatusGlyph(d.VerdictStatus)
	var pillStyle lipgloss.Style
	switch {
	case rec.DryRun && d.VerdictStatus == state.StatusOK:
		pillStyle = theme.PillDry
	case d.VerdictStatus == state.StatusFail:
		pillStyle = theme.PillFail
	case d.VerdictStatus == state.StatusWarn:
		pillStyle = theme.PillWarn
	default:
		pillStyle = theme.PillOK
	}

	when := rec.Start.Format("Mon 02 Jan 15:04")
	title := fmt.Sprintf("macup %s", rec.Version)
	if rec.DryRun {
		title += " (dry-run)"
	}
	meta := when
	if rec.MacOS != "" {
		meta += " · macOS " + rec.MacOS
	}

	var body []string
	verdictLine := theme.RenderPill(vGlyph+" "+d.VerdictPillText, pillStyle) + "  " +
		theme.Bold.Render(FormatDur(rec.DurationSec)) +
		theme.Dim.Render(SanitizeText(" · "+d.CountsText, ascii))
	if d.SpeedupRatio >= 1.15 {
		sp := fmt.Sprintf("  ∥ %.1f×", d.SpeedupRatio)
		if ascii {
			sp = fmt.Sprintf("  %.1fx", d.SpeedupRatio)
		}
		verdictLine += theme.Magenta.Render(sp)
	}
	body = append(body, verdictLine)

	if d.TotalChanges > 0 {
		var flat []string
		for _, g := range d.Groups {
			for _, ch := range d.ByGroup[g] {
				flat = append(flat, ch.Display)
			}
		}
		pre := fmt.Sprintf("Updated (%d)  ", d.TotalChanges)
		one := oneLineItems(iw-len(pre), flat, ascii)
		body = append(body, theme.Bold.Render(pre)+ColorizeArrows(one, theme, lipgloss.NewStyle()))
	} else if rec.DryRun {
		body = append(body, theme.Dim.Render("Dry-run complete: no changes were applied."))
	} else {
		body = append(body, theme.Dim.Render("No updates needed: every tool was already current."))
	}

	if d.UnresolvedAttn > 0 {
		var bits []string
		for _, it := range d.AttentionItems {
			if it.Resolved {
				continue
			}
			g, _ := theme.StatusGlyph(it.Severity)
			bits = append(bits, g+" "+it.Title)
			if len(bits) == 3 {
				break
			}
		}
		if d.UnresolvedAttn > len(bits) {
			bits = append(bits, fmt.Sprintf("+%d more", d.UnresolvedAttn-len(bits)))
		}
		body = append(body, theme.Yellow.Render("Attention    "+ClipRunes(SanitizeText(strings.Join(bits, " · "), ascii), iw-13, ascii)))
	}

	var hp []string
	if rec.DiskAfterKiB > 0 {
		hp = append(hp, formatGB(rec.DiskAfterKiB)+" free")
	}
	if v := d.HealthMap["Homebrew"]; v != "" {
		hp = append(hp, "Homebrew "+v)
	}
	if v := d.HealthMap["Supabase"]; v != "" {
		hp = append(hp, v)
	}
	if len(hp) > 0 {
		body = append(body, theme.Dim.Render("Health       ")+ClipRunes(SanitizeText(strings.Join(hp, " · "), ascii), iw-13, ascii))
	}

	moreTxt := theme.Cyan.Render("macup report") + theme.Dim.Render(SanitizeText(" (interactive) · ", ascii)) +
		theme.Cyan.Render("macup --last --full")
	body = append(body, theme.Dim.Render("More         ")+moreTxt)

	bdrStyle, bdrColor := theme.Border, theme.BorderFg
	if d.VerdictStatus == state.StatusFail {
		bdrStyle, bdrColor = theme.BorderDanger, theme.BorderDangC
	}
	return RenderTitledCard(title, meta, body, outerW, 0, bdrStyle, bdrColor, theme)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
