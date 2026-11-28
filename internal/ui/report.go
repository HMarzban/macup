package ui

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/harvey/macup/internal/state"
)

type ReportOptions struct {
	Width    int
	Mode     RenderMode
	Full     bool
	CardMode string // "auto" | "compact" | "full"
}

// RenderReport draws the complete macup summary card (Color, Mono, ASCII, or Markdown).
func RenderReport(rec *state.RunRecord, opts ReportOptions) string {
	if opts.Mode == ModeMD {
		return renderMarkdown(rec)
	}
	w := opts.Width
	if w <= 0 {
		w = 99
	}
	if w > 120 {
		w = 120
	}
	if w < 60 {
		w = 60
	}
	theme := NewTheme(opts.Mode)
	ascii := theme.IsASCII()
	iw := w - 5

	// Digest changes, problems, health, current.
	d := digestRun(rec)

	compact := !opts.Full && len(rec.Steps) > 0 && (opts.CardMode == "compact" ||
		((opts.CardMode == "" || opts.CardMode == "auto") && d.totalChanges == 0 && len(rec.Failures) == 0 && rec.Result != "interrupted" && rec.Result != "failed"))

	var out []string
	hCh, vCh, tlCh, trCh, blCh, brCh, mlCh, mrCh := "─", "│", "╭", "╮", "╰", "╯", "├", "┤"
	if ascii {
		hCh, vCh, tlCh, trCh, blCh, brCh, mlCh, mrCh = "-", "|", "+", "+", "+", "+", "+", "+"
	}

	rule := func(l, r string, title, subtitle string) {
		if title == "" {
			out = append(out, " "+theme.Border.Render(l+strings.Repeat(hCh, w-3)+r))
			return
		}
		tClean := SanitizeText(title, ascii)
		sClean := SanitizeText(subtitle, ascii)
		maxT := w - 7
		combined := tClean + sClean
		if len([]rune(combined)) > maxT {
			combined = ClipRunes(combined, maxT, ascii)
			tClean = combined
			sClean = ""
		}
		used := len([]rune(tClean)) + len([]rune(sClean)) + 3
		rem := w - 3 - used
		if rem < 1 {
			rem = 1
		}
		out = append(out, " "+theme.Border.Render(l+hCh+" ")+theme.Bold.Render(tClean)+theme.Dim.Render(sClean)+" "+theme.Border.Render(strings.Repeat(hCh, rem)+r))
	}

	rowRaw := func(styled string, plainLen int) {
		pad := iw - plainLen
		if pad < 0 {
			pad = 0
		}
		out = append(out, " "+theme.Border.Render(vCh)+" "+styled+strings.Repeat(" ", pad)+" "+theme.Border.Render(vCh))
	}

	rowStyled := func(parts ...seg) {
		styled, n := renderSegs(parts, iw, ascii, theme)
		rowRaw(styled, n)
	}

	// ---- Header ----
	when := "unknown time"
	if !rec.Start.IsZero() {
		when = rec.Start.Format("Mon 02 Jan 2006 15:04")
		if !rec.End.IsZero() && rec.End.Format("15:04") != rec.Start.Format("15:04") {
			when += "–" + rec.End.Format("15:04")
		}
	}
	titleItems := []string{"macup " + rec.Version, when}
	if rec.DryRun {
		titleItems[0] += " (dry-run)"
	}
	if rec.Host != "" {
		titleItems = append(titleItems, rec.Host)
	}
	if rec.MacOS != "" {
		titleItems = append(titleItems, "macOS "+rec.MacOS)
	}
	for len(titleItems) > 2 && len([]rune(SanitizeText(strings.Join(titleItems, " · "), ascii))) > w-8 {
		if rec.Host != "" && len(titleItems) == 4 {
			titleItems = append(titleItems[:2], titleItems[3:]...) // drop host before macOS version
		} else {
			titleItems = titleItems[:len(titleItems)-1]
		}
	}
	rule(tlCh, trCh, strings.Join(titleItems, " · "), "")

	// Verdict
	vGlyph, vStyle := theme.StatusGlyph(d.verdictStatus)
	verdictFull := vGlyph + " " + d.verdictText
	timeTxt := FormatDur(rec.DurationSec)
	if est := FormatEst(rec.EstTotalSec); est != "" {
		timeTxt += " (usual " + est + ")"
	}
	cntTxt := d.countsText
	if d.pwText != "" {
		cntTxt += " · " + d.pwText
	}

	if compact {
		head := verdictFull + " · " + timeTxt
		if len([]rune(SanitizeText(head+" · "+cntTxt, ascii))) <= iw {
			rowStyled(seg{verdictFull, vStyle}, seg{" · ", theme.Dim}, seg{timeTxt, theme.Bold}, seg{" · " + cntTxt, theme.Dim})
		} else {
			rowStyled(seg{verdictFull, vStyle}, seg{" · ", theme.Dim}, seg{timeTxt, theme.Bold})
			ind := strings.Repeat(" ", len([]rune(vGlyph))+1)
			for _, l := range wrapText(cntTxt, iw-len(ind), ascii) {
				rowStyled(seg{ind + l, theme.Dim})
			}
		}
		if d.totalChanges > 0 {
			var flat []string
			for _, g := range d.groups {
				for _, ch := range d.byGroup[g] {
					flat = append(flat, ch.Display)
				}
			}
			prefix := fmt.Sprintf("Updated (%d)  ", d.totalChanges)
			one := oneLineItems(iw-len(prefix), flat, ascii)
			rowRaw(theme.Bold.Render(prefix)+ColorizeArrows(one, theme, lipgloss.NewStyle()), len([]rune(prefix))+len([]rune(SanitizeText(one, ascii))))
		} else if rec.DryRun {
			rowStyled(seg{"Dry-run complete: no changes were applied.", theme.Dim})
		} else {
			rowStyled(seg{"Nothing to update: every tool was already on its latest version.", theme.Dim})
		}
		if len(d.attention) > 0 || rec.RebootNotice != "" {
			renderAttention(rec, d, 2, iw, ascii, theme, rule, rowStyled)
		}
		rule(mlCh, mrCh, "", "")
		var hp []string
		if rec.DiskAfterKiB > 0 {
			hp = append(hp, formatGB(rec.DiskAfterKiB)+" free")
		}
		if v, ok := d.healthMap["Homebrew"]; ok {
			hp = append(hp, "Homebrew "+v)
		}
		if v, ok := d.healthMap["Supabase"]; ok && v != "" {
			hp = append(hp, v)
		}
		if len(d.ranByDur) > 0 && d.ranByDur[0].DurationSec > 0 {
			hp = append(hp, fmt.Sprintf("slowest %s %s", d.ranByDur[0].ShortName, FormatDur(d.ranByDur[0].DurationSec)))
		}
		for len(hp) > 1 && len([]rune(SanitizeText(strings.Join(hp, " · "), ascii))) > iw-8 {
			hp = hp[:len(hp)-1]
		}
		if len(hp) > 0 {
			rowStyled(seg{"health  ", theme.Dim}, seg{strings.Join(hp, " · "), lipgloss.NewStyle()})
		}
		rowStyled(seg{"more    ", theme.Dim}, seg{"macup --last --full", theme.Cyan}, seg{" · every step, change and time", theme.Dim})
		rule(blCh, brCh, "", "")
		return strings.Join(out, "\n") + "\n"
	}

	// ---- Full card ----
	rowStyled(seg{verdictFull, vStyle}, seg{" · ", theme.Dim}, seg{timeTxt, theme.Bold})
	ind := strings.Repeat(" ", len([]rune(vGlyph))+1)
	for _, l := range wrapText(cntTxt, iw-len(ind), ascii) {
		rowStyled(seg{ind + l, theme.Dim})
	}

	// Parallel Gantt timeline
	if len(d.ranByDur) > 1 && rec.DurationSec > 0 {
		renderTimeline(rec, iw, ascii, theme, rowRaw)
	}

	// ---- What changed ----
	chgSub := "nothing to update"
	if d.totalChanges > 0 {
		chgSub = fmt.Sprintf("%d update", d.totalChanges)
		if d.totalChanges != 1 {
			chgSub += "s"
		}
	}
	rule(mlCh, mrCh, "What changed", " · "+chgSub)

	lw := 14
	for _, g := range d.groups {
		lab := g
		if n := len(d.byGroup[g]); n > 1 {
			lab += fmt.Sprintf(" (%d)", n)
		}
		if len(lab)+2 > lw {
			lw = len(lab) + 2
		}
	}
	if lw > 26 {
		lw = 26
	}

	for _, g := range d.groups {
		items := make([]string, 0, len(d.byGroup[g]))
		for _, ch := range d.byGroup[g] {
			items = append(items, ch.Display)
		}
		n := len(items)
		if !opts.Full && n > 12 {
			items = append(items[:12], fmt.Sprintf("+%d more: macup --last --full", n-12))
		}
		lab := g
		if n > 1 {
			lab += fmt.Sprintf(" (%d)", n)
		}
		for i, ln := range packCSV(items, iw-lw, ascii) {
			lStr := ""
			if i == 0 {
				lStr = lab
			}
			lPad := fmt.Sprintf("%-*s", lw, lStr)
			if i == 0 && len([]rune(lStr)) >= lw {
				lPad = lStr + "  "
			}
			rowRaw(theme.Bold.Render(lPad)+ColorizeArrows(ln, theme, lipgloss.NewStyle()), len([]rune(lPad))+len([]rune(SanitizeText(ln, ascii))))
		}
	}
	if d.totalChanges == 0 {
		rowStyled(seg{"Every tool was already on its latest version.", theme.Dim})
	}
	if len(d.currentFiltered) > 0 {
		if opts.Full {
			curItems := make([]string, 0, len(d.currentFiltered))
			for _, c := range d.currentFiltered {
				curItems = append(curItems, strings.TrimSpace(c.Name+" "+c.Version))
			}
			for i, ln := range packCSV(curItems, iw-lw, ascii) {
				lStr := ""
				if i == 0 {
					lStr = "Current"
				}
				rowStyled(seg{fmt.Sprintf("%-*s", lw, lStr), theme.Dim}, seg{ln, theme.Dim})
			}
		} else {
			names := make([]string, 0, len(d.currentFiltered))
			for _, c := range d.currentFiltered {
				names = append(names, c.Name)
			}
			pre := "Already current: "
			rowStyled(seg{pre, theme.Dim}, seg{oneLineItems(iw-len(pre), names, ascii), theme.Dim})
		}
	}

	// ---- Needs attention ----
	if len(d.attention) > 0 || rec.RebootNotice != "" {
		maxLines := 3
		if opts.Full {
			maxLines = 99
		}
		renderAttention(rec, d, maxLines, iw, ascii, theme, rule, rowStyled)
	}

	// ---- Health ----
	if len(d.healthRows) > 0 {
		rule(mlCh, mrCh, "Health", "")
		for _, hr := range d.healthRows {
			lines := wrapText(hr.val, iw-10, ascii)
			for i, ln := range lines {
				lbl := ""
				if i == 0 {
					lbl = hr.label
				}
				rowStyled(seg{fmt.Sprintf("%-10s", lbl), theme.Dim}, seg{ln, hr.style(theme)})
			}
		}
	}

	// ---- Every step (--full) ----
	if opts.Full {
		rule(mlCh, mrCh, "Every step", "")
		mw := 1
		if ascii {
			mw = 2
		}
		sw := iw - mw - 1 - 3 - 20 - 7
		if sw < 16 {
			sw = 16
		}
		for _, st := range rec.Steps {
			g, gs := theme.StatusGlyph(st.Status)
			sumTxt := st.Summary
			if sumTxt == "" && st.Status == state.StatusSkip {
				sumTxt = "not selected"
			}
			lines := wrapText(sumTxt, sw, ascii)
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
			rowStyled(
				seg{g + " ", gs},
				seg{fmt.Sprintf("%02d ", st.Index), theme.Dim},
				seg{PadRightRunes(st.ShortName, 20, ascii), nmStyle},
				seg{PadRightRunes(lines[0], sw, ascii), sumStyle},
				seg{fmt.Sprintf("%7s", durTxt), theme.Dim},
			)
			pad := strings.Repeat(" ", mw+1+3+20)
			for _, extra := range lines[1:] {
				rowStyled(seg{pad, lipgloss.NewStyle()}, seg{extra, sumStyle})
			}
			for _, det := range st.Details {
				for _, dl := range wrapText(det, sw+7, ascii) {
					rowStyled(seg{pad, lipgloss.NewStyle()}, seg{dl, theme.Dim})
				}
			}
		}
	}

	// ---- Time ----
	if len(d.ranByDur) > 0 {
		stepSum := 0
		for _, st := range d.ranByDur {
			stepSum += st.DurationSec
		}
		limit := 6
		if opts.Full || len(d.ranByDur) < limit {
			limit = len(d.ranByDur)
		}
		speedup := ""
		if rec.DurationSec > 0 && stepSum > rec.DurationSec+5 {
			ratio := float64(stepSum) / float64(rec.DurationSec)
			if ratio >= 1.15 {
				speedup = fmt.Sprintf(" (%.1fx parallel)", ratio)
			}
		}
		sub := fmt.Sprintf(" · %s wall, %s step time%s", FormatDur(rec.DurationSec), FormatDur(stepSum), speedup)
		if limit < len(d.ranByDur) {
			sub += fmt.Sprintf(" · slowest %d of %d", limit, len(d.ranByDur))
		}
		rule(mlCh, mrCh, "Time", sub)

		maxS := d.ranByDur[0].DurationSec
		if maxS < 1 {
			maxS = 1
		}
		bw := iw - 7 - 1 - 20 - 18
		if bw > 30 {
			bw = 30
		}
		if bw < 8 {
			bw = 8
		}
		onCh, offCh := "█", "░"
		if ascii {
			onCh, offCh = "#", "."
		}
		for _, st := range d.ranByDur[:limit] {
			f := int(math.Round(float64(st.DurationSec) * float64(bw) / float64(maxS)))
			if f < 1 && st.DurationSec > 0 {
				f = 1
			}
			barStyle := theme.Cyan
			if st.Status == state.StatusWarn {
				barStyle = theme.Yellow
			} else if st.Status == state.StatusFail {
				barStyle = theme.Red
			}
			uTxt := ""
			uStyle := theme.Dim
			if est := FormatEst(st.EstSec); est != "" {
				uTxt = "usual " + est
				if st.DurationSec > int(float64(st.EstSec)*1.5) && st.DurationSec-st.EstSec >= 30 {
					uTxt += ", slower"
					uStyle = theme.Yellow
				} else if st.DurationSec*2 < st.EstSec && st.EstSec-st.DurationSec >= 30 {
					uTxt += ", faster"
					uStyle = theme.Green
				}
			}
			rowStyled(
				seg{fmt.Sprintf("%6s ", FormatDur(st.DurationSec)), lipgloss.NewStyle()},
				seg{strings.Repeat(onCh, f), barStyle},
				seg{strings.Repeat(offCh, bw-f), theme.Dim},
				seg{" " + PadRightRunes(st.ShortName, 20, ascii), lipgloss.NewStyle()},
				seg{uTxt, uStyle},
			)
		}
	}

	// ---- Footer ----
	rule(mlCh, mrCh, "", "")
	logDisplay := leftClipPath(fallbackStr(rec.LogShort, rec.LogPath), iw-6, ascii)
	if rec.LogPath != "" && opts.Mode == ModeColor && SupportsOSC() {
		linked := OSCLink("file://"+rec.LogPath, logDisplay, opts.Mode)
		rowRaw(theme.Dim.Render("log   ")+linked, 6+len([]rune(logDisplay)))
	} else {
		rowStyled(seg{"log   ", theme.Dim}, seg{logDisplay, lipgloss.NewStyle()})
	}
	if !opts.Full {
		rowStyled(seg{"more  ", theme.Dim}, seg{"macup --last --full", theme.Cyan}, seg{" · every step and every change", theme.Dim})
	} else if rec.MDPath != "" {
		rowStyled(seg{"md    ", theme.Dim}, seg{leftClipPath(rec.MDPath, iw-6, ascii), lipgloss.NewStyle()})
	}
	if rec.SnapshotPath != "" && opts.Full {
		rowStyled(seg{"snap  ", theme.Dim}, seg{leftClipPath(rec.SnapshotPath, iw-6, ascii), lipgloss.NewStyle()})
	}
	rule(blCh, brCh, "", "")
	return strings.Join(out, "\n") + "\n"
}

func renderAttention(rec *state.RunRecord, d runDigest, maxLines, iw int, ascii bool, theme Theme, rule func(l, r, t, s string), rowStyled func(...seg)) {
	mlCh, mrCh := "├", "┤"
	if ascii {
		mlCh, mrCh = "+", "+"
	}
	np := 0
	for _, st := range d.attention {
		np += len(st.Problems)
	}
	if rec.RebootNotice != "" {
		np++
	}
	rule(mlCh, mrCh, "Needs attention", fmt.Sprintf(" · %d", np))

	var retryIDs []string
	for _, st := range d.attention {
		if st.ID != "macos-updates" && st.ID != "apps-audit" {
			retryIDs = append(retryIDs, st.ID)
		}
		for _, p := range st.Problems {
			g, gs := theme.StatusGlyph(p.Severity)
			pre := fmt.Sprintf("%s %s: ", g, st.ShortName)
			msgStyle := theme.Yellow
			if p.Severity == state.StatusFail {
				msgStyle = theme.Red
			}
			lines := wrapText(p.Message, iw-len([]rune(pre)), ascii)
			if len(lines) > maxLines {
				lines = lines[:maxLines]
				ell := "…"
				if ascii {
					ell = "..."
				}
				lines[len(lines)-1] += " " + ell
			}
			rowStyled(seg{g + " ", gs}, seg{st.ShortName + ": ", theme.Bold}, seg{lines[0], msgStyle})
			pad := strings.Repeat(" ", len([]rune(pre)))
			for _, extra := range lines[1:] {
				rowStyled(seg{pad, lipgloss.NewStyle()}, seg{extra, msgStyle})
			}
		}
		for _, u := range st.MacOSUpdates {
			nm := u.Name
			if u.Version != "" && !strings.Contains(nm, u.Version) {
				nm += " " + u.Version
			}
			var rest []seg
			rest = append(rest, seg{"    ", lipgloss.NewStyle()}, seg{nm, theme.Bold})
			if u.SizeKiB > 0 {
				rest = append(rest, seg{"  " + formatGB(u.SizeKiB), theme.Dim})
			}
			if u.Restart {
				rest = append(rest, seg{"  restart required", theme.Yellow})
			}
			rowStyled(rest...)
		}
		for _, sp := range st.SparkleUpdates {
			segs := []seg{
				{"    ", lipgloss.NewStyle()},
				{sp.AppName + " ", theme.Bold},
				{sp.Current + " -> " + sp.Latest, theme.Green},
			}
			if sp.HomebrewCask != "" {
				segs = append(segs, seg{"  (adopt: brew install --cask --adopt " + sp.HomebrewCask + ")", theme.Dim})
			}
			rowStyled(segs...)
		}
		fixes := collectFixes(st)
		if len(fixes) > 0 {
			rowStyled(seg{"    fix  ", theme.Dim}, seg{fixes[0], theme.Cyan})
			for _, f := range fixes[1:] {
				rowStyled(seg{"     or  ", theme.Dim}, seg{f, theme.Cyan})
			}
		}
	}
	if rec.RebootNotice != "" {
		g, gs := theme.StatusGlyph(state.StatusWarn)
		pre := g + " Restart needed: "
		lines := wrapText(rec.RebootNotice, iw-len([]rune(pre)), ascii)
		rowStyled(seg{g + " ", gs}, seg{"Restart needed: ", theme.Bold}, seg{lines[0], theme.Yellow})
		pad := strings.Repeat(" ", len([]rune(pre)))
		for _, extra := range lines[1:] {
			rowStyled(seg{pad, lipgloss.NewStyle()}, seg{extra, theme.Yellow})
		}
	}
	if len(retryIDs) > 1 {
		rowStyled(seg{"retry all  ", theme.Dim}, seg{"macup --only " + strings.Join(retryIDs, ","), theme.Cyan})
	}
}

func renderTimeline(rec *state.RunRecord, iw int, ascii bool, theme Theme, rowRaw func(string, int)) {
	lab := "timeline "
	tw := iw - len(lab) - 1
	if tw < 20 {
		return
	}
	wall := float64(rec.DurationSec)
	var ran []state.StepRecord
	for _, s := range rec.Steps {
		if s.Status != state.StatusSkip && s.Status != state.StatusPending {
			ran = append(ran, s)
		}
	}
	if len(ran) < 2 {
		return
	}

	okCh, parCh, warnCh, failCh, idleCh := "█", "▒", "▓", "╳", "·"
	if ascii {
		okCh, parCh, warnCh, failCh, idleCh = "#", "%", "!", "x", "."
	}

	var barBuf strings.Builder
	usedOK, usedPar, usedWarn, usedFail, usedIdle := false, false, false, false, false
	alt := false
	prevKind := ""

	for c := 0; c < tw; c++ {
		t := (float64(c) + 0.5) * wall / float64(tw)
		var active []state.StepRecord
		for _, s := range ran {
			dur := float64(s.DurationSec)
			if dur <= 0 {
				dur = 0.5
			}
			if t >= float64(s.StartOffsetSec) && t < float64(s.StartOffsetSec)+dur {
				active = append(active, s)
			}
		}
		var ch string
		var sty lipgloss.Style
		kind := ""
		switch {
		case len(active) == 0:
			ch, sty, kind = idleCh, theme.Dim, "idle"
			usedIdle = true
		case len(active) > 1 && rec.Parallel:
			worst := state.StatusOK
			for _, a := range active {
				if a.Status.Rank() > worst.Rank() {
					worst = a.Status
				}
			}
			ch, kind = parCh, "par"
			usedPar = true
			if worst == state.StatusFail {
				sty = theme.Red
			} else if worst == state.StatusWarn {
				sty = theme.Yellow
			} else {
				sty = theme.Magenta
			}
		default:
			s := active[len(active)-1]
			switch s.Status {
			case state.StatusFail:
				ch, sty, kind = failCh, theme.Red, "fail"
				usedFail = true
			case state.StatusWarn:
				ch, sty, kind = warnCh, theme.Yellow, "warn"
				usedWarn = true
			default:
				if kind != prevKind {
					alt = !alt
				}
				ch, kind = okCh, fmt.Sprintf("ok-%d", s.Index)
				if alt {
					sty = theme.Cyan
				} else {
					sty = theme.Blue
				}
				usedOK = true
			}
		}
		prevKind = kind
		barBuf.WriteString(sty.Render(ch))
	}
	rowRaw(theme.Dim.Render(lab)+barBuf.String()+" ", len(lab)+tw+1)

	// Key row
	var keyStyled []string
	keyPlainLen := 0
	addKey := func(sym string, sty lipgloss.Style, txt string) {
		if len(keyStyled) > 0 {
			keyPlainLen += 2
		}
		keyStyled = append(keyStyled, sty.Render(sym)+theme.Dim.Render(" "+txt))
		keyPlainLen += len([]rune(sym)) + 1 + len([]rune(txt))
	}
	if usedOK {
		addKey(okCh, theme.Cyan, "single step")
	}
	if usedPar {
		addKey(parCh, theme.Magenta, "running in parallel")
	}
	if usedWarn {
		addKey(warnCh, theme.Yellow, "warning")
	}
	if usedFail {
		addKey(failCh, theme.Red, "failed")
	}
	if usedIdle {
		addKey(idleCh, theme.Dim, "idle")
	}
	if len(keyStyled) > 0 {
		rowRaw(strings.Repeat(" ", len(lab))+strings.Join(keyStyled, "  "), len(lab)+keyPlainLen)
	}
}

func renderMarkdown(rec *state.RunRecord) string {
	d := digestRun(rec)
	var o []string
	when := rec.Start.Format("Mon 02 Jan 2006 15:04")
	o = append(o, fmt.Sprintf("# macup %s report · %s", rec.Version, when), "")
	o = append(o, fmt.Sprintf("**%s** · %s  ", d.verdictText, FormatDur(rec.DurationSec)))
	o = append(o, d.countsText+"  ")
	o = append(o, fmt.Sprintf("%s · macOS %s · log `%s`", rec.Host, rec.MacOS, rec.LogShort), "")

	o = append(o, fmt.Sprintf("## What changed (%d)", d.totalChanges), "")
	if d.totalChanges == 0 {
		o = append(o, "Nothing needed an update.")
	}
	for _, g := range d.groups {
		var items []string
		for _, ch := range d.byGroup[g] {
			items = append(items, strings.ReplaceAll(ch.Display, " -> ", " → "))
		}
		lbl := g
		if len(items) > 1 {
			lbl += fmt.Sprintf(" (%d)", len(items))
		}
		o = append(o, fmt.Sprintf("- **%s:** %s", lbl, strings.Join(items, ", ")))
	}
	o = append(o, "")

	if len(d.attention) > 0 || rec.RebootNotice != "" {
		o = append(o, "## Needs attention", "")
		for _, st := range d.attention {
			for _, p := range st.Problems {
				o = append(o, fmt.Sprintf("- **%s (%s):** %s", st.ShortName, p.Severity, p.Message))
			}
			for _, u := range st.MacOSUpdates {
				o = append(o, fmt.Sprintf("  - %s %s (%s)", u.Name, u.Version, formatGB(u.SizeKiB)))
			}
			for _, sp := range st.SparkleUpdates {
				o = append(o, fmt.Sprintf("  - %s %s → %s", sp.AppName, sp.Current, sp.Latest))
			}
			if fixes := collectFixes(st); len(fixes) > 0 {
				var q []string
				for _, f := range fixes {
					q = append(q, "`"+f+"`")
				}
				o = append(o, "  - Fix: "+strings.Join(q, " or "))
			}
		}
		if rec.RebootNotice != "" {
			o = append(o, "- **Restart needed:** "+rec.RebootNotice)
		}
		o = append(o, "")
	}

	if len(d.healthRows) > 0 {
		o = append(o, "## Health", "")
		for _, hr := range d.healthRows {
			o = append(o, fmt.Sprintf("- **%s:** %s", hr.label, hr.val))
		}
		o = append(o, "")
	}

	o = append(o, "## Steps", "", "| # | Step | Status | Result | Time |", "|---:|---|---|---|---:|")
	for _, st := range rec.Steps {
		dur := ""
		if st.Status != state.StatusSkip {
			dur = FormatDur(st.DurationSec)
		}
		o = append(o, fmt.Sprintf("| %d | %s | %s | %s | %s |",
			st.Index, st.ShortName, st.Status, strings.ReplaceAll(st.Summary, "|", "\\|"), dur))
	}
	if rec.Parallel {
		o = append(o, "", "_Steps ran concurrently across DAG lanes; step times overlap._")
	}
	return strings.Join(o, "\n") + "\n"
}

// ---- Digest helpers ----

type healthRow struct {
	label string
	val   string
	kind  string
}

func (h healthRow) style(t Theme) lipgloss.Style {
	switch h.kind {
	case "g":
		return t.Green
	case "y":
		return t.Yellow
	default:
		return lipgloss.NewStyle()
	}
}

type runDigest struct {
	verdictStatus   state.Status
	verdictText     string
	countsText      string
	pwText          string
	groups          []string
	byGroup         map[string][]state.Change
	totalChanges    int
	currentFiltered []state.CurrentItem
	attention       []state.StepRecord
	healthMap       map[string]string
	healthRows      []healthRow
	ranByDur        []state.StepRecord
}

var preferredGroupOrder = []string{
	"Homebrew", "Formulae", "Casks", "Greedy casks", "App Store", "Claude Code",
	"Node (nvm)", "npm (nvm)", "npm (brew)", "Rust", "Cargo crates", "uv tools",
	"pipx", "Go tools", "bun", "Supabase CLI", "oh-my-zsh", "VS Code extensions", "Cursor extensions",
}

func digestRun(rec *state.RunRecord) runDigest {
	var d runDigest
	d.byGroup = make(map[string][]state.Change)
	d.healthMap = make(map[string]string)

	nok, nwarn, nfail, nskip := 0, 0, 0, 0
	var gSeen []string
	var allCur []state.CurrentItem
	var hSeen []string

	for _, st := range rec.Steps {
		switch st.Status {
		case state.StatusOK:
			nok++
		case state.StatusWarn:
			nwarn++
		case state.StatusFail:
			nfail++
		default:
			nskip++
		}
		if st.Status != state.StatusSkip && st.Status != state.StatusPending {
			d.ranByDur = append(d.ranByDur, st)
		}
		if len(st.Problems) > 0 {
			d.attention = append(d.attention, st)
		}
		for _, ch := range st.Changes {
			if _, ok := d.byGroup[ch.Group]; !ok {
				gSeen = append(gSeen, ch.Group)
			}
			d.byGroup[ch.Group] = append(d.byGroup[ch.Group], ch)
			d.totalChanges++
		}
		allCur = append(allCur, st.Current...)
		for _, h := range st.Health {
			if _, exists := d.healthMap[h.Key]; !exists {
				hSeen = append(hSeen, h.Key)
			}
			d.healthMap[h.Key] = h.Value
		}
	}

	sort.Slice(d.ranByDur, func(i, j int) bool {
		if d.ranByDur[i].DurationSec != d.ranByDur[j].DurationSec {
			return d.ranByDur[i].DurationSec > d.ranByDur[j].DurationSec
		}
		return d.ranByDur[i].Index < d.ranByDur[j].Index
	})

	inPref := make(map[string]bool)
	for _, g := range preferredGroupOrder {
		inPref[g] = true
		if len(d.byGroup[g]) > 0 {
			d.groups = append(d.groups, g)
		}
	}
	for _, g := range gSeen {
		if !inPref[g] {
			d.groups = append(d.groups, g)
		}
	}

	// Verdict
	switch {
	case rec.Result == "interrupted":
		d.verdictStatus = state.StatusFail
		d.verdictText = "Interrupted"
		if len(rec.InterruptedIn) > 0 {
			d.verdictText += " during " + strings.Join(rec.InterruptedIn, ", ")
		}
	case len(rec.Failures) > 0 || rec.Result == "failed":
		d.verdictStatus = state.StatusFail
		d.verdictText = pluralStr(max1(len(rec.Failures)), "failure", "failures")
		if len(rec.Warnings) > 0 {
			d.verdictText += ", " + pluralStr(len(rec.Warnings), "warning", "warnings")
		}
	case len(rec.Warnings) > 0 || rec.Result == "warnings":
		d.verdictStatus = state.StatusWarn
		d.verdictText = pluralStr(max1(len(rec.Warnings)), "warning", "warnings")
	default:
		d.verdictStatus = state.StatusOK
		if rec.DryRun {
			d.verdictText = "Check complete"
		} else {
			d.verdictText = "All good"
		}
	}

	partial := rec.SelectedSteps > 0 && rec.TotalSteps > 0 && rec.SelectedSteps < rec.TotalSteps
	nns := 0
	if partial {
		nns = rec.TotalSteps - rec.SelectedSteps
		if nns > nskip {
			nns = nskip
		}
	}
	headCnt := fmt.Sprintf("%d steps:", len(rec.Steps))
	if partial {
		headCnt = fmt.Sprintf("%d of %d steps:", rec.SelectedSteps, rec.TotalSteps)
	}
	cParts := []string{fmt.Sprintf("%d ok", nok)}
	if nwarn > 0 {
		cParts = append(cParts, fmt.Sprintf("%d with warnings", nwarn))
	}
	if nfail > 0 {
		cParts = append(cParts, fmt.Sprintf("%d failed", nfail))
	}
	if nskip > nns {
		cParts = append(cParts, fmt.Sprintf("%d skipped", nskip-nns))
	}
	d.countsText = headCnt + " " + strings.Join(cParts, " · ")

	if rec.PasswordCount > 0 {
		times := fmt.Sprintf("%d times", rec.PasswordCount)
		if rec.PasswordCount == 1 {
			times = "once"
		} else if rec.PasswordCount == 2 {
			times = "twice"
		}
		d.pwText = "password asked " + times
	} else if rec.SudoNeeded {
		d.pwText = "no password needed"
	}
	if len(rec.PasswordMaybe) > 0 {
		if d.pwText != "" {
			d.pwText += "; "
		}
		d.pwText += "brew may have asked again for " + strings.Join(rec.PasswordMaybe, ", ")
	}

	// Health rows
	if rec.DiskAfterKiB > 0 {
		t := formatGB(rec.DiskAfterKiB) + " free"
		if rec.DiskBeforeKiB > 0 {
			diff := rec.DiskAfterKiB - rec.DiskBeforeKiB
			if diff >= 51200 {
				t += " · " + formatGB(diff) + " more than before"
			} else if diff <= -51200 {
				t += " · " + formatGB(-diff) + " less than before (new versions)"
			}
		}
		if v := d.healthMap["brewfreed"]; v != "" {
			t += " · brew cleanup freed " + v
		}
		if v := d.healthMap["freed"]; v != "" {
			t += " · housekeeping freed " + v
		}
		d.healthRows = append(d.healthRows, healthRow{label: "Disk", val: t})
	}
	if v, ok := d.healthMap["Homebrew"]; ok {
		k := "y"
		if strings.HasPrefix(v, "0 ") {
			k = "g"
		}
		d.healthRows = append(d.healthRows, healthRow{label: "Homebrew", val: v, kind: k})
	}
	var dk []string
	for _, k := range []string{"Docker", "Supabase"} {
		if v := d.healthMap[k]; v != "" {
			dk = append(dk, v)
		}
	}
	if len(dk) > 0 {
		d.healthRows = append(d.healthRows, healthRow{label: "Docker", val: strings.Join(dk, " · ")})
	}

	// Versions line (deduped like "Node v26.13.1 (nvm, brew)").
	verKeys := []string{"Claude Code", "Node (nvm)", "Node (brew)", "npm (nvm)", "npm (brew)"}
	vShown := make(map[string]bool)
	var vPool []state.CurrentItem
	for _, k := range verKeys {
		v := d.healthMap[k]
		if v == "" && k == "npm (nvm)" {
			for _, c := range allCur {
				if c.Name == k {
					v = c.Version
					break
				}
			}
		}
		if v == "" || len(d.byGroup[k]) > 0 {
			continue
		}
		vShown[k] = true
		vPool = append(vPool, state.CurrentItem{Name: k, Version: v})
	}
	if merged := mergeVersionItems(vPool); len(merged) > 0 {
		d.healthRows = append(d.healthRows, healthRow{label: "Versions", val: strings.Join(merged, " · ")})
	}

	seenCur := make(map[string]bool)
	for _, c := range allCur {
		if vShown[c.Name] || seenCur[c.Name] {
			continue
		}
		seenCur[c.Name] = true
		d.currentFiltered = append(d.currentFiltered, c)
	}

	doneH := map[string]bool{"freed": true, "brewfreed": true, "Homebrew": true, "Docker": true, "Supabase": true}
	for _, k := range verKeys {
		doneH[k] = true
	}
	for _, k := range hSeen {
		if !doneH[k] {
			d.healthRows = append(d.healthRows, healthRow{label: k, val: d.healthMap[k]})
		}
	}
	return d
}

func mergeVersionItems(items []state.CurrentItem) []string {
	type entry struct {
		base string
		ver  string
		tags []string
		raw  string
	}
	var out []*entry
	idx := make(map[string]*entry)
	for _, it := range items {
		base, tag := splitTag(it.Name)
		normV := strings.TrimPrefix(it.Version, "v")
		key := base + "\x00" + normV
		if e, ok := idx[key]; ok {
			if tag != "" {
				dup := false
				for _, t := range e.tags {
					if t == tag {
						dup = true
					}
				}
				if !dup {
					e.tags = append(e.tags, tag)
				}
			}
			continue
		}
		var tags []string
		if tag != "" {
			tags = append(tags, tag)
		}
		e := &entry{base: base, ver: it.Version, tags: tags, raw: it.Name}
		idx[key] = e
		out = append(out, e)
	}
	res := make([]string, 0, len(out))
	for _, e := range out {
		if len(e.tags) <= 1 {
			res = append(res, e.raw+" "+e.ver)
		} else {
			res = append(res, fmt.Sprintf("%s %s (%s)", e.base, e.ver, strings.Join(e.tags, ", ")))
		}
	}
	return res
}

func splitTag(name string) (base, tag string) {
	if i := strings.Index(name, " ("); i >= 0 && strings.HasSuffix(name, ")") {
		return name[:i], name[i+2 : len(name)-1]
	}
	return name, ""
}

func collectFixes(st state.StepRecord) []string {
	fixes := append([]string(nil), st.FixHints...)
	if st.ID != "macos-updates" {
		retry := "macup --only " + st.ID
		found := false
		for _, f := range fixes {
			if f == retry {
				found = true
				break
			}
		}
		if !found {
			fixes = append(fixes, retry)
		}
	}
	return fixes
}

type seg struct {
	text  string
	style lipgloss.Style
}

func renderSegs(parts []seg, maxW int, ascii bool, theme Theme) (string, int) {
	var b strings.Builder
	used := 0
	for _, p := range parts {
		txt := SanitizeText(p.text, ascii)
		if txt == "" {
			continue
		}
		room := maxW - used
		if room <= 0 {
			break
		}
		r := []rune(txt)
		if len(r) > room {
			txt = ClipRunes(txt, room, ascii)
			b.WriteString(p.style.Render(txt))
			used += len([]rune(txt))
			break
		}
		b.WriteString(p.style.Render(txt))
		used += len(r)
	}
	return b.String(), used
}

func wrapText(s string, width int, ascii bool) []string {
	s = SanitizeText(s, ascii)
	if width < 10 {
		width = 10
	}
	var lines []string
	r := []rune(s)
	for len(r) > width {
		cut := width
		for i := width; i >= width/3; i-- {
			if r[i] == ' ' {
				cut = i
				break
			}
		}
		head := strings.TrimRight(string(r[:cut]), " ·|")
		rest := strings.TrimLeft(string(r[cut:]), " ·|")
		lines = append(lines, head)
		r = []rune(rest)
	}
	lines = append(lines, string(r))
	return lines
}

func packCSV(items []string, width int, ascii bool) []string {
	if width < 12 {
		width = 12
	}
	var lines []string
	cur := ""
	for _, raw := range items {
		it := SanitizeText(raw, ascii)
		cand := it
		if cur != "" {
			cand = cur + ", " + it
		}
		if cur == "" || len([]rune(cand))+1 <= width {
			cur = cand
			continue
		}
		lines = append(lines, cur+",")
		cur = it
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func oneLineItems(avail int, items []string, ascii bool) string {
	cur := ""
	k := 0
	for i, raw := range items {
		it := SanitizeText(raw, ascii)
		left := len(items) - i - 1
		cand := it
		if cur != "" {
			cand = cur + ", " + it
		}
		need := len([]rune(cand))
		if left > 0 {
			need += len(fmt.Sprintf(", +%d more", left))
		}
		if need > avail && cur != "" {
			break
		}
		cur = cand
		k++
	}
	if k < len(items) {
		cur += fmt.Sprintf(", +%d more", len(items)-k)
	}
	return cur
}

func leftClipPath(p string, w int, ascii bool) string {
	r := []rune(p)
	if len(r) <= w || w < 6 {
		return p
	}
	ell := "…"
	if ascii {
		ell = "..."
	}
	return ell + string(r[len(r)-w+len([]rune(ell)):])
}

func formatGB(kib int64) string {
	g := float64(kib) / 1048576.0
	if g >= 100 {
		return fmt.Sprintf("%.0f GB", g)
	}
	if g >= 0.95 {
		return fmt.Sprintf("%.1f GB", g)
	}
	return fmt.Sprintf("%.0f MB", float64(kib)/1024.0)
}

func pluralStr(n int, s, p string) string {
	if n == 1 {
		return "1 " + s
	}
	return fmt.Sprintf("%d %s", n, p)
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

func fallbackStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return v
}
