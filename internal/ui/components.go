package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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

// CardHeaderRows returns the vertical rows above the card body (top border + inner header/hairline).
// Color/Mono titled cards use 3 rows; ASCII uses 1 row.
func CardHeaderRows(theme Theme) int {
	return CardChromeRows(theme) - 1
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
			leftHdr = stripNonSGRControl(title)
		} else {
			leftHdr = theme.CardTitle.Render(SanitizeText(title, false))
		}
		var rightHdr string
		if meta != "" {
			if strings.Contains(meta, "\x1b[") {
				rightHdr = stripNonSGRControl(meta)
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
	upSub := "no updates applied"
	if rec.DryRun {
		upSub = "no changes made"
	}
	if d.Stop != nil {
		upSub = "stopped part way"
		if d.TotalChanges == 0 && !d.Stop.untouched() {
			upVal = theme.CyanBold.Render("unfinished")
		}
	}
	if d.TotalChanges == 0 && d.Check != nil && d.Check.total > 0 {
		upVal = theme.CyanBold.Render(fmt.Sprintf("%d available", d.Check.total))
	}
	if d.TotalChanges > 0 && d.Stop == nil {
		upSub = fmt.Sprintf("%s · %d current", pluralStr(len(d.Groups), "group", "groups"), len(d.AllCurrent))
	} else if len(d.AllCurrent) > 0 {
		upSub = pluralStr(len(d.AllCurrent), "tool", "tools") + " verified current"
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
		durSubParts = append(durSubParts, "est. "+est)
	} else if !rec.Parallel {
		durSubParts = append(durSubParts, "serial run")
	}
	durSub := strings.Join(durSubParts, " · ")
	if durSub == "" {
		durSub = pluralStr(len(d.RanByDur), "step ran", "steps ran")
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
	if rec.DryRun { // nothing was removed, so any change is not from this run
		netKiB, brewFreed, hkFreed = 0, "", ""
	}
	switch {
	case rec.DiskBeforeKiB > 0 && rec.DiskAfterKiB > 0 && netKiB >= 51200:
		spaceVal = theme.GreenBold.Render("+" + formatGB(netKiB) + " freed")
		spaceSub = formatGB(rec.DiskAfterKiB) + " free on disk"
	case brewFreed != "" || hkFreed != "":
		if hkFreed != "" {
			spaceVal = theme.GreenBold.Render(SanitizeText(hkFreed+" freed", ascii))
		} else {
			spaceVal = theme.GreenBold.Render(SanitizeText("+"+brewFreed+" freed", ascii))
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
	case d.KEVCount > 0:
		hlVal = theme.RedBold.Render(pluralStr(d.KEVCount, "KEV alert", "KEV alerts"))
		hlSub = "actively exploited CVE"
	case d.SecurityAttn > 0:
		hlVal = theme.RedBold.Render(pluralStr(d.SecurityAttn, "security fix", "security fixes"))
		hlSub = "high/critical CVE ready"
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
	case d.Incomplete:
		hlVal = theme.YellowB.Render("Incomplete")
		hlSub = "some checks failed"
	case d.WarnCount > 0 || len(rec.Warnings) > 0:
		hlVal = theme.YellowB.Render("Review warnings")
		hlSub = "see step details"
	case rec.SelectedSteps < rec.TotalSteps:
		hlVal = theme.CyanBold.Render("Selected steps")
		hlSub = "no issues reported"
	case strings.HasPrefix(hb, "0 "):
		hlVal = theme.GreenBold.Render("0 outdated")
		if dkUp {
			hlSub = "Homebrew · Docker ok"
		} else {
			hlSub = "Homebrew healthy"
		}
	default:
		hlVal = theme.GreenBold.Render("Healthy")
		hlSub = "no issues reported"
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
	lines := heroLines(rec, d, outerW, theme)
	// KPI Strip
	lines = append(lines, renderKPIGrid(rec, d, maxInt(outerW, 20), true, theme))
	return strings.Join(lines, "\n")
}

// renderHero is the masthead on its own, closed at the bottom.
func renderHero(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) string {
	bl, br, h := "╰", "╯", "─"
	if theme.IsASCII() {
		bl, br, h = "+", "+", "-"
	}
	bottom := theme.Border.Render(bl + strings.Repeat(h, maxInt(outerW, 20)-2) + br)
	return strings.Join(append(heroLines(rec, d, outerW, theme), bottom), "\n")
}

func heroLines(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) []string {
	if rec == nil {
		rec = &state.RunRecord{}
	}
	if outerW < 20 {
		outerW = 20
	}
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
	brand := theme.Title.Render(IconPrefix(theme.Icons.Brand, "macup "+SanitizeText(rec.Version, ascii)))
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
	return lines
}

// RenderKPIStripOnly renders 4 distinct rounded KPI tiles side-by-side (>=94 cols) or as a
// crisp 2x2 rounded tile grid (<94 cols) in Color/Mono, or an ASCII grid in ModeASCII.
func RenderKPIStripOnly(rec *state.RunRecord, d RunDigest, outerW int, theme Theme) string {
	if theme.IsASCII() {
		return renderKPIGrid(rec, d, outerW, false, theme)
	}
	cells := buildKPICells(rec, d, theme)
	healthBdrSty, healthBdrCol := theme.Border, theme.BorderFg
	if len(rec.Failures) > 0 || rec.Result == "failed" || d.SecurityAttn > 0 {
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

// stripNonSGRControl preserves SGR color sequences (\x1b[...m) emitted by Lipgloss while
// removing OSC/DCS/APC escapes and C0/C1 control chars so pre-styled headers cannot be abused.
func stripNonSGRControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			if s[i+1] == '[' {
				j := i + 2
				for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == ';' || s[j] == ':') {
					j++
				}
				if j < len(s) && s[j] == 'm' {
					b.WriteString(s[i : j+1])
					i = j + 1
					continue
				}
			}
			i += 2
			continue
		}
		if s[i] == '\t' || s[i] == '\r' || s[i] == '\n' {
			b.WriteByte(' ')
			i++
			continue
		}
		if s[i] < 0x20 || s[i] == 0x7f {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		if (r >= 0x80 && r <= 0x9f) || state.IsUnsafeBidiOrLineSep(r) {
			i += size
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

func renderKPIGrid(rec *state.RunRecord, d RunDigest, outerW int, attachedToHero bool, theme Theme) string {
	if rec == nil {
		rec = &state.RunRecord{}
	}
	if outerW < 20 {
		outerW = 20
	}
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

// An empty change list also occurs when an update was deferred or a run stopped.
func emptyChangesText(dryRun bool) string {
	if dryRun {
		return "Dry run. Nothing was changed."
	}
	return "No updates recorded."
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
	if d.Stop != nil {
		lines = append(lines, d.Stop.lines(innerW, theme)...)
	} else if d.TotalChanges == 0 && d.Check != nil {
		lines = append(lines, d.Check.lines(innerW, theme)...)
	} else if len(d.Groups) == 0 {
		lines = append(lines, theme.Dim.Render(emptyChangesText(rec.DryRun)))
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
				if ch.SecurityFix {
					disp += " [CVE fix]"
				} else if ch.MajorBump {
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
				if theme.Mode == ModeColor && strings.Contains(ln, "[CVE fix]") {
					rendered = strings.ReplaceAll(rendered, "[CVE fix]", theme.RenderPill("CVE fix", theme.PillSoftOK))
				}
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

// shortTerminalRows is the height below which the Overview gives its room to
// the items that need attention instead of to the four tiles.
const shortTerminalRows = 30

// renderKPILine is the tiles on one line. Health is already in the header.
func renderKPILine(rec *state.RunRecord, d RunDigest, w int, theme Theme) string {
	cells := buildKPICells(rec, d, theme)
	sep := theme.Subtle.Render(SanitizeText("  ·  ", theme.IsASCII()))
	var vals []string
	for _, c := range cells[:3] {
		// A tile with nothing measured shows a dash, which says nothing inline.
		if v := ansi.Strip(c.val); v != "—" && v != "-" {
			vals = append(vals, c.val)
		}
	}
	line := strings.Join(vals, sep)
	return " " + TruncateStyled(line, w-1, theme.IsASCII())
}
