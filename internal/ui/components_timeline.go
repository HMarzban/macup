package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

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

	laneW := 12
	if ascii {
		laneW = 10
	}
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
	// Warnings and failures keep their own shape, so color is not the only sign.
	warnCh, failCh := "╍", "╳"
	if ascii {
		warnCh, failCh = "!", "x"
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
				bar.WriteString(theme.Red.Render(failCh))
			case worst == state.StatusWarn:
				usedWarn = true
				bar.WriteString(theme.Yellow.Render(warnCh))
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
		laneHasHighlight := false
		if highlightStepID != "" {
			for _, s := range steps {
				if s.ID == highlightStepID {
					laneHasHighlight = true
					break
				}
			}
		}
		laneLabel := PadRightRunes(IconPrefix(theme.Icons.Lane(lane), name), laneW, ascii)
		lblStyled := theme.Dim.Render(laneLabel)
		if laneHasHighlight {
			lblStyled = theme.CyanBold.Render(laneLabel)
		}
		lines = append(lines, fmt.Sprintf("%s  %s %s",
			lblStyled,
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
		keyParts = append(keyParts, theme.Yellow.Render(warnCh)+" "+theme.Subtle.Render("warn"))
	}
	if usedFail {
		keyParts = append(keyParts, theme.Red.Render(failCh)+" "+theme.Subtle.Render("fail"))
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
			lg := "est. " + est + " · ▲ slower"
			if ascii {
				sh = "+slow"
				lg = "est. " + est + " | +slower"
			}
			deltas[i] = deltaInfo{short: sh, long: lg, style: theme.Yellow}
		} else if s.DurationSec*2 < s.EstSec && s.EstSec-s.DurationSec >= 30 {
			hasAnyDelta = true
			sh := "▼fast"
			lg := "est. " + est + " · ▼ faster"
			if ascii {
				sh = "-fast"
				lg = "est. " + est + " | -faster"
			}
			deltas[i] = deltaInfo{short: sh, long: lg, style: theme.Green}
		} else {
			deltas[i] = deltaInfo{long: "est. " + est, style: theme.Dim}
		}
	}

	fullCh, halfCh, emptyCh := "━", "╸", "─"
	if ascii {
		fullCh, halfCh, emptyCh = "=", "-", "."
	}

	wideMode := innerW >= 64
	nameW := 19
	if ascii {
		nameW = 17
	}
	if innerW >= 54 {
		nameW = 21
		if ascii {
			nameW = 19
		}
	}
	var bw int
	if wideMode {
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
		nm := PadRightRunes(IconPrefix(theme.Icons.Step(s.ID, s.Lane), SanitizeText(s.ShortName, ascii)), nameW, ascii)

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

	capParts := []string{fmt.Sprintf("%d of %s", len(shown), pluralStr(len(d.RanByDur), "step", "steps"))}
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
	iw := CardInnerWidth(outerW, theme)
	mw := 1
	if ascii {
		mw = 2
	}
	// Layout: "%s %s %s %s%s" -> glyph(mw) + sp(1) + prefix(2) + sp(1) + name(20) + sp(1) + summary(sw) + dur(7)
	sw := iw - mw - 32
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
			body = append(body, theme.LaneHdr.Render(IconPrefix(theme.Icons.Lane(st.Lane), st.Lane.Title())))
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
		var prefixCol string
		if ascii {
			prefixCol = theme.Dim.Render(fmt.Sprintf("%02d", st.Index))
		} else {
			stepIcon := theme.Icons.Step(st.ID, st.Lane)
			prefixCol = theme.Subtle.Render(PadRightRunes(stepIcon, 2, false))
		}
		body = append(body, fmt.Sprintf("%s %s %s %s%s",
			gs.Render(g),
			prefixCol,
			nmStyle.Render(PadRightRunes(SanitizeText(st.ShortName, ascii), 20, ascii)),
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
	return RenderTitledCard("Every step", pluralStr(len(rec.Steps), "step", "steps"), body, outerW, 0, theme.Border, theme.BorderFg, theme)
}

// RenderFooterRail draws the quiet unboxed 1-2 line utility rail below the Bento cards.
func RenderFooterRail(rec *state.RunRecord, outerW int, full bool, theme Theme) string {
	ascii := theme.IsASCII()
	sep := "  ·  "
	if ascii {
		sep = "  |  "
	}

	logPath := SanitizeText(leftClipPath(fallbackStr(rec.LogShort, rec.LogPath), outerW-24, ascii), ascii)
	logDisplay := logPath
	if rec.LogPath != "" && theme.Mode == ModeColor && SupportsOSC() {
		logDisplay = OSCLink("file://"+rec.LogPath, logPath, theme.Mode)
	}

	left := "  " + theme.Subtle.Render("log ") + theme.Dim.Render(logDisplay)
	right := theme.Subtle.Render("more: ") + theme.Cyan.Render("macup report")
	if full {
		if rec.MDPath != "" {
			right = theme.Subtle.Render("md: ") + theme.Dim.Render(SanitizeText(leftClipPath(rec.MDPath, 36, ascii), ascii))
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
	iw := CardInnerWidth(outerW, theme)
	vGlyph, _ := theme.StatusGlyph(d.VerdictStatus)
	pillStyle := verdictPillStyle(rec.DryRun, d.VerdictStatus, theme)

	when := rec.Start.Format("Mon 02 Jan 15:04")
	title := IconPrefix(theme.Icons.Brand, fmt.Sprintf("macup %s", rec.Version))
	if rec.DryRun {
		title += " (dry-run)"
	}
	meta := when
	if rec.MacOS != "" {
		meta += " · " + IconPrefix(theme.Icons.Apple, "macOS "+rec.MacOS)
	}

	var body []string
	verdictLine := theme.RenderPill(vGlyph+" "+d.VerdictPillText, pillStyle) + "  " +
		theme.Bold.Render(FormatDur(rec.DurationSec)) +
		theme.Dim.Render(SanitizeText(" · "+d.CountsText, ascii))
	if d.SpeedupRatio >= 1.15 {
		sp := fmt.Sprintf("  %s %.1f×", theme.Icons.StatusParallel, d.SpeedupRatio)
		if ascii {
			sp = fmt.Sprintf("  %.1fx", d.SpeedupRatio)
		}
		verdictLine += theme.Magenta.Render(sp)
	}
	body = append(body, verdictLine)

	lblW := 16
	if ascii {
		lblW = 15
	}
	if d.TotalChanges > 0 {
		var flat []string
		for _, g := range d.Groups {
			for _, ch := range d.ByGroup[g] {
				flat = append(flat, ch.Display)
			}
		}
		pre := PadRightRunes(IconPrefix(theme.Icons.KPIUpdates, fmt.Sprintf("Updated (%d)", d.TotalChanges)), lblW, ascii)
		one := oneLineItems(iw-lipgloss.Width(pre), flat, ascii)
		body = append(body, theme.Bold.Render(pre)+ColorizeArrows(one, theme, lipgloss.NewStyle()))
		if d.Stop != nil {
			body = append(body, theme.Yellow.Render(d.Stop.receiptLine(iw, ascii)))
		}
	} else if d.Check != nil {
		body = append(body, theme.Dim.Render(d.Check.receiptLine(iw, ascii)))
	} else if d.Stop != nil {
		body = append(body, theme.Dim.Render(d.Stop.receiptLine(iw, ascii)))
	} else {
		body = append(body, theme.Dim.Render(emptyChangesText(rec.DryRun)))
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
		attnLbl := PadRightRunes(IconPrefix(theme.Icons.TabAttention, "Attention"), lblW, ascii)
		body = append(body, theme.Yellow.Render(attnLbl+ClipRunes(SanitizeText(strings.Join(bits, " · "), ascii), iw-lblW, ascii)))
	}

	var hp []string
	if rec.DiskAfterKiB > 0 {
		hp = append(hp, IconPrefix(theme.Icons.Disk, formatGB(rec.DiskAfterKiB)+" free"))
	}
	if v := d.HealthMap["Homebrew"]; v != "" {
		hp = append(hp, IconPrefix(theme.Icons.LaneBrew, "Homebrew "+v))
	}
	if v := d.HealthMap["Supabase"]; v != "" {
		hp = append(hp, v)
	}
	if len(hp) > 0 {
		hlLbl := PadRightRunes(IconPrefix(theme.Icons.KPIHealth, "Health"), lblW, ascii)
		body = append(body, theme.Dim.Render(hlLbl)+ClipRunes(SanitizeText(strings.Join(hp, " · "), ascii), iw-lblW, ascii))
	}

	body = append(body, RenderHairline(theme, iw))
	moreLbl := PadRightRunes(IconPrefix(theme.Icons.Palette, "More"), lblW, ascii)
	moreTxt := theme.Cyan.Render("macup report") + theme.Dim.Render(SanitizeText(" (interactive) · ", ascii)) +
		theme.Cyan.Render("macup --last --full")
	body = append(body, theme.Dim.Render(moreLbl)+moreTxt)

	bdrStyle, bdrColor := theme.Border, theme.BorderFg
	switch d.VerdictStatus {
	case state.StatusFail:
		bdrStyle, bdrColor = theme.BorderDanger, theme.BorderDangC
	case state.StatusWarn:
		bdrStyle, bdrColor = theme.BorderWarn, theme.BorderWarnC
	case state.StatusOK:
		if !rec.DryRun {
			bdrStyle, bdrColor = theme.BorderOK, theme.BorderOKC
		}
	}
	return RenderTitledCard(title, meta, body, outerW, 0, bdrStyle, bdrColor, theme)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
