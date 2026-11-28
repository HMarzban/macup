package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/state"
)

const (
	TwoColBreakpoint = 94
	BentoGap         = 1
)

// CardPadX returns the horizontal inner padding per side inside RenderTitledCard,
// scaling cleanly with UIPrefs.Density ("compact"=1, "comfortable"=2, "spacious"=3).
func CardPadX(outerW int, theme Theme) int {
	if theme.IsASCII() || outerW < 44 {
		return 1
	}
	switch ActiveUIPrefs().Density {
	case "compact":
		return 1
	case "spacious":
		if outerW >= 56 {
			return 3
		}
		return 2
	default:
		return 2
	}
}

// CardInnerWidth returns the exact usable text width inside a RenderTitledCard of width outerW.
func CardInnerWidth(outerW int, theme Theme) int {
	iw := outerW - 2 - CardPadX(outerW, theme)*2
	if iw < 12 {
		iw = 12
	}
	return iw
}

// CardChromeRows returns the vertical rows consumed by card chrome (borders + inner header/hairline).
// Color/Mono titled cards use 4 rows (top + header + hairline + bottom); ASCII uses 2 rows.
func CardChromeRows(theme Theme) int {
	if theme.IsASCII() {
		return 2
	}
	return 4
}

func verdictPillStyle(dryRun bool, status state.Status, theme Theme) lipgloss.Style {
	switch {
	case dryRun && status == state.StatusOK:
		return theme.PillDry
	case status == state.StatusFail:
		return theme.PillFail
	case status == state.StatusWarn:
		return theme.PillWarn
	default:
		return theme.PillOK
	}
}

// RenderTitledCard draws a unified rounded card with consistent inner padding, clean inner
// header row + quiet hairline divider (in Color/Mono), or compact +- title -+ frame in ModeASCII.
// When both title and meta are empty, renders a compact headerless rounded card (used by KPI tiles).
func RenderTitledCard(title, meta string, bodyLines []string, outerW, minInnerH int, borderStyle lipgloss.Style, borderColor lipgloss.TerminalColor, theme Theme) string {
	if outerW < 20 {
		outerW = 20
	}
	ascii := theme.IsASCII()
	padX := CardPadX(outerW, theme)
	innerW := outerW - 2 - padX*2
	if innerW < 8 {
		innerW = 8
	}

	// Compact ASCII card format (preserves 100% 7-bit ASCII purity and existing script/pipe layouts).
	if ascii {
		tl, h, tr := "+", "-", "+"
		tClean := SanitizeText(title, true)
		mClean := SanitizeText(meta, true)
		var topCap string
		if tClean == "" && mClean == "" {
			topCap = borderStyle.Render(tl + strings.Repeat(h, outerW-2) + tr)
		} else {
			leftPart := borderStyle.Render(tl+h+" ") + theme.CardTitle.Render(tClean) + " "
			rightPart := borderStyle.Render(tr)
			if mClean != "" {
				maxMeta := outerW - lipgloss.Width(leftPart) - 5
				if maxMeta > 4 {
					rightPart = " " + theme.Dim.Render(ClipRunes(mClean, maxMeta, true)) + " " + borderStyle.Render(h+tr)
				}
			}
			fillW := outerW - lipgloss.Width(leftPart) - lipgloss.Width(rightPart)
			if fillW < 1 {
				leftPart = borderStyle.Render(tl+h+" ") + theme.CardTitle.Render(ClipRunes(tClean, maxInt(4, outerW-6), true)) + " "
				rightPart = borderStyle.Render(tr)
				fillW = maxInt(1, outerW-lipgloss.Width(leftPart)-lipgloss.Width(rightPart))
			}
			topCap = leftPart + borderStyle.Render(strings.Repeat(h, fillW)) + rightPart
		}
		padded := make([]string, 0, maxInt(len(bodyLines), minInnerH))
		for _, ln := range bodyLines {
			ln = SanitizeText(ln, true)
			if lipgloss.Width(ln) > innerW {
				ln = TruncateStyled(ln, innerW, true)
			}
			padded = append(padded, ln)
		}
		for len(padded) < minInnerH {
			padded = append(padded, "")
		}
		box := lipgloss.NewStyle().
			Border(lipgloss.ASCIIBorder(), false, true, true, true).
			Padding(0, padX).
			Width(outerW - 2)
		return lipgloss.JoinVertical(lipgloss.Left, topCap, box.Render(strings.Join(padded, "\n")))
	}

	// Unified v5.2 Rounded Panel (Color / Mono): clean inner header + quiet hairline divider!
	hasHeader := title != "" || meta != ""
	content := make([]string, 0, len(bodyLines)+2)
	if hasHeader {
		var leftHdr string
		if strings.Contains(title, "\x1b[") {
			leftHdr = title
		} else {
			leftHdr = theme.CardTitle.Render(SanitizeText(title, false))
		}
		var rightHdr string
		if meta != "" {
			if strings.Contains(meta, "\x1b[") {
				rightHdr = meta
			} else {
				rightHdr = theme.Dim.Render(SanitizeText(meta, false))
			}
		}
		if rightHdr != "" {
			rw := lipgloss.Width(rightHdr)
			if rw+6 >= innerW {
				rightHdr = TruncateStyled(rightHdr, maxInt(4, innerW/3), false)
				rw = lipgloss.Width(rightHdr)
			}
			maxLeft := maxInt(8, innerW-rw-2)
			if lipgloss.Width(leftHdr) > maxLeft {
				leftHdr = TruncateStyled(leftHdr, maxLeft, false)
			}
			content = append(content, FitLineLeftRight(leftHdr, rightHdr, innerW))
		} else {
			content = append(content, TruncateStyled(leftHdr, innerW, false))
		}
		content = append(content, RenderHairline(theme, innerW))
	}

	for _, ln := range bodyLines {
		if lipgloss.Width(ln) > innerW {
			ln = TruncateStyled(ln, innerW, false)
		}
		content = append(content, ln)
	}
	targetBody := minInnerH
	if hasHeader {
		targetBody += 2
	}
	for len(content) < targetBody {
		content = append(content, "")
	}

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Padding(0, padX).
		Width(outerW - 2)
	if theme.Mode == ModeColor && borderColor != nil {
		box = box.BorderForeground(borderColor)
	}
	return box.Render(strings.Join(content, "\n"))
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
		hlVal = theme.YellowB.Render(fmt.Sprintf("%d open", d.UnresolvedAttn))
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

	ic := theme.Icons
	return [4]kpiCell{
		{label: IconPrefix(ic.KPIUpdates, "UPDATES"), val: upVal, sub: SanitizeText(upSub, ascii)},
		{label: IconPrefix(ic.KPIDuration, "DURATION"), val: durVal, sub: SanitizeText(durSub, ascii)},
		{label: IconPrefix(ic.KPISpace, "SPACE"), val: spaceVal, sub: SanitizeText(spaceSub, ascii)},
		{label: IconPrefix(ic.KPIHealth, "HEALTH"), val: hlVal, sub: SanitizeText(hlSub, ascii)},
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
	brand := theme.Title.Render(IconPrefix(theme.Icons.Brand, "macup "+rec.Version))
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
		metaParts = append(metaParts, IconPrefix(theme.Icons.Apple, "macOS "+rec.MacOS))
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

	// Row 2: Tier-1 Verdict Pill + Step Counts + optional Tier-2 Parallel Pill
	vGlyph, _ := theme.StatusGlyph(d.VerdictStatus)
	verdictPill := theme.RenderPill(vGlyph+" "+d.VerdictPillText, verdictPillStyle(rec.DryRun, d.VerdictStatus, theme))

	parPill := ""
	if rec.Parallel && d.SpeedupRatio >= 1.15 {
		pTxt := fmt.Sprintf("%s %.1f× parallel", theme.Icons.StatusParallel, d.SpeedupRatio)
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

// RenderKPIStripOnly renders 4 distinct rounded KPI tiles side-by-side (>=94 cols) or as a
// crisp 2x2 rounded tile grid (<94 cols) in Color/Mono, or an ASCII grid in ModeASCII.
func RenderKPIStripOnly(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) string {
	if theme.IsASCII() {
		return renderKPIGrid(rec, d, outerW, false, theme)
	}
	cells := buildKPICells(rec, d, theme)
	healthBdrSty, healthBdrCol := theme.Border, theme.BorderFg
	if len(rec.Failures) > 0 || rec.Result == "failed" {
		healthBdrSty, healthBdrCol = theme.BorderDanger, theme.BorderDangC
	} else if d.UnresolvedAttn > 0 || rec.RebootNotice != "" {
		healthBdrSty, healthBdrCol = theme.BorderWarn, theme.BorderWarnC
	}
	renderTile := func(idx int, tw int) string {
		c := cells[idx]
		iw := CardInnerWidth(tw, theme)
		body := []string{
			theme.Label.Render(ClipRunes(c.label, iw, false)),
			TruncateStyled(c.val, iw, false),
			theme.Subtle.Render(ClipRunes(c.sub, iw, false)),
		}
		bSty, bCol := theme.Border, theme.BorderFg
		if idx == 3 {
			bSty, bCol = healthBdrSty, healthBdrCol
		}
		return RenderTitledCard("", "", body, tw, 3, bSty, bCol, theme)
	}

	gap := strings.Repeat(" ", BentoGap)
	if outerW >= TwoColBreakpoint {
		avail := outerW - BentoGap*3
		base, rem := avail/4, avail%4
		tw := [4]int{base, base, base, base}
		for i := 0; i < rem; i++ {
			tw[3-i]++
		}
		return lipgloss.JoinHorizontal(lipgloss.Top,
			renderTile(0, tw[0]), gap,
			renderTile(1, tw[1]), gap,
			renderTile(2, tw[2]), gap,
			renderTile(3, tw[3]),
		)
	}
	leftW := (outerW - BentoGap) / 2
	rightW := outerW - BentoGap - leftW
	topRow := lipgloss.JoinHorizontal(lipgloss.Top, renderTile(0, leftW), gap, renderTile(1, rightW))
	botRow := lipgloss.JoinHorizontal(lipgloss.Top, renderTile(2, leftW), gap, renderTile(3, rightW))
	return topRow + "\n" + botRow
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
		return " " + PadRightStyled(TruncateStyled(txt, inner, ascii), inner) + " "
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
	return RenderAttentionCardEx(rec, d, outerW, maxLines, 0, false, theme)
}

// RenderAttentionCardEx renders the Needs Attention callout card with optional item capping
// and interactive TUI jump cues ([3] triage) when shown on the Overview tab.
func RenderAttentionCardEx(rec *state.RunRecord, d RunDigest, outerW int, maxLines, maxItems int, interactive bool, theme Theme) string {
	if len(d.AttentionSteps) == 0 && rec.RebootNotice == "" {
		return ""
	}
	ascii := theme.IsASCII()
	iw := CardInnerWidth(outerW, theme)
	hasFail := len(rec.Failures) > 0 || rec.Result == "failed" || rec.Result == "interrupted"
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
			if it.Resolved {
				continue
			}
			unresolved++
			if shown >= maxItems {
				continue
			}
			shown++
			var g string
			var gs lipgloss.Style
			switch it.Kind {
			case AttnFail:
				g, gs = theme.Icons.StatusFail, theme.RedBold
			case AttnDeferred:
				g, gs = theme.Icons.StatusDeferred, theme.YellowB
			case AttnMacOS:
				g, gs = firstIcon(theme.Icons.Apple, theme.Icons.StatusWarn), theme.YellowB
			case AttnSparkle:
				g, gs = firstIcon(theme.Icons.TabApps, theme.Icons.StatusWarn), theme.CyanBold
			default:
				g, gs = theme.StatusGlyph(it.Severity)
			}
			tag := ""
			switch it.Kind {
			case AttnDeferred:
				tag = theme.RenderPill("u upgrade", theme.PillAction)
			case AttnSparkle:
				if it.HomebrewCask != "" {
					tag = theme.RenderPill("a adopt", theme.PillAction)
				} else {
					tag = theme.RenderPill("in-app", theme.PillTag)
				}
			case AttnFail:
				tag = theme.RenderPill("r retry", theme.PillSoftWarn)
			case AttnMacOS:
				tag = theme.RenderPill("o settings", theme.PillAction)
			case AttnWarn:
				tag = theme.RenderPill("l logs", theme.PillTag)
			}
			tagW := lipgloss.Width(tag)
			leftW := iw - tagW - 2
			if tagW == 0 {
				leftW = iw
			}
			stepTag := ""
			if it.StepName != "" && !strings.HasPrefix(it.Title, it.StepName) {
				stepTag = theme.Dim.Render(it.StepName) + "  "
			}
			head := gs.Render(g) + "  " + stepTag + ColorizeArrows(SanitizeText(it.Title, ascii), theme, theme.Bold)
			if it.Kind == AttnDeferred && strings.Contains(strings.ToLower(it.Detail), "cache") && lipgloss.Width(head)+10 <= leftW {
				head += "  " + theme.RenderPill("cached", theme.PillTag)
			}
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
		if len(body) == 0 {
			return ""
		}
		// Keep header count calm/subtle; reserve accent pill for [3] triage cue!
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
			title = titleSty.Render(IconPrefix(theme.Icons.TabAttention, " Needs attention"))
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
			ln := "  " + theme.Bold.Render(IconPrefix(theme.Icons.Apple, nm))
			if u.SizeKiB > 0 {
				ln += "  " + theme.Dim.Render(formatGB(u.SizeKiB))
			}
			if u.Restart {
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
					} else {
						tag := theme.Cyan.Render("[" + sp.HomebrewCask + "]")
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
	title := IconPrefix(theme.Icons.TabAttention, "Needs attention")
	return RenderTitledCard(title, meta, body, outerW, 0, bdrStyle, bdrColor, theme)
}

func firstIcon(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func pluralWord(n int, s, p string) string {
	if n == 1 {
		return s
	}
	return p
}

// BuildWhatChangedLines generates body lines for the What Changed card (static Bento).
func BuildWhatChangedLines(rec *state.RunRecord, d RunDigest, innerW int, full bool, maxGroupItems int, theme Theme) []string {
	return BuildWhatChangedLinesEx(rec, d, innerW, full, maxGroupItems, false, theme)
}

// BuildWhatChangedLinesEx generates body lines for What Changed with ecosystem icons and
// optional interactive jump hints (+N more [2]) for the TUI Overview tab.
func BuildWhatChangedLinesEx(rec *state.RunRecord, d RunDigest, innerW int, full bool, maxGroupItems int, interactive bool, theme Theme) []string {
	ascii := theme.IsASCII()
	var lines []string

	lw := 14
	if ascii {
		lw = 13
	}
	if d.TotalChanges == 0 {
		if rec.DryRun {
			lines = append(lines, theme.Dim.Render("Dry-run complete: no changes were applied."))
		} else {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, gs.Render(g)+" "+theme.Green.Render("Everything is already on its latest version."))
		}
	} else {
		for _, g := range d.Groups {
			lab := IconPrefix(theme.Icons.Group(g), g)
			if n := len(d.ByGroup[g]); n > 1 {
				lab += fmt.Sprintf(" (%d)", n)
			}
			if w := lipgloss.Width(lab) + 2; w > lw {
				lw = w
			}
		}
		capW := 22
		if innerW >= 72 {
			capW = 28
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
				moreTag := fmt.Sprintf("+%d more", n-maxGroupItems)
				if interactive {
					moreTag += " [2]"
				}
				items = append(items[:maxGroupItems], moreTag)
			}
			lab := IconPrefix(theme.Icons.Group(g), g)
			if n > 1 {
				lab += fmt.Sprintf(" (%d)", n)
			}
			avail := innerW - lw
			if avail < 16 {
				avail = 16
			}
			packed := packCSV(items, avail, ascii)
			if !full && len(packed) > 3 {
				if interactive {
					packed = append(packed[:2], fmt.Sprintf("+more in %s [2]", g))
				} else {
					packed = append(packed[:2], fmt.Sprintf("+more in %s (macup --last --full)", g))
				}
			}
			for i, ln := range packed {
				lStr := ""
				if i == 0 {
					lStr = lab
				}
				lPad := PadRightRunes(lStr, lw, ascii)
				if i == 0 && lipgloss.Width(lStr) >= lw {
					lPad = ClipRunes(lStr, lw-1, ascii) + " "
				}
				rendered := ColorizeArrows(ln, theme, lipgloss.NewStyle())
				if theme.Mode == ModeColor && strings.Contains(ln, "[MAJOR]") {
					rendered = strings.ReplaceAll(rendered, "[MAJOR]", theme.RenderPill("MAJOR", theme.PillSoftDanger))
				}
				lines = append(lines, theme.Bold.Render(lPad)+rendered)
			}
		}
	}

	if len(d.CurrentFiltered) > 0 {
		curLbl := IconPrefix(theme.Icons.StatusOK, "Current")
		if ascii {
			curLbl = "Current"
		}
		if full {
			curItems := make([]string, 0, len(d.CurrentFiltered))
			for _, c := range d.CurrentFiltered {
				curItems = append(curItems, strings.TrimSpace(c.Name+" "+c.Version))
			}
			for i, ln := range packCSV(curItems, innerW-lw, ascii) {
				lbl := ""
				if i == 0 {
					lbl = curLbl
				}
				lines = append(lines, theme.Dim.Render(PadRightRunes(lbl, lw, ascii)+ln))
			}
		} else {
			names := make([]string, 0, len(d.CurrentFiltered))
			for _, c := range d.CurrentFiltered {
				names = append(names, c.Name)
			}
			pre := PadRightRunes(curLbl, lw, ascii)
			lines = append(lines, theme.Dim.Render(pre+oneLineItems(innerW-lw, names, ascii)))
		}
	}
	return lines
}

// BuildHealthLines generates body lines for the System Health card with aligned 1-cell icons.
func BuildHealthLines(d RunDigest, innerW int, theme Theme) []string {
	ascii := theme.IsASCII()
	lblW := 12
	if ascii {
		lblW = 10
	}
	var lines []string
	for _, hr := range d.HealthRows {
		wrapped := wrapText(hr.Val, innerW-lblW, ascii)
		for i, ln := range wrapped {
			lbl := ""
			if i == 0 {
				lbl = IconPrefix(theme.Icons.HealthIcon(hr.Label), hr.Label)
			}
			lines = append(lines, theme.Dim.Render(PadRightRunes(lbl, lblW, ascii))+hr.Style(theme).Render(ln))
		}
	}
	return lines
}
