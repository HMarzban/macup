package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

type ReportOptions struct {
	Width    int
	Mode     RenderMode
	Icons    IconMode
	Full     bool
	CardMode string         // "auto" | "compact" | "full" | "receipt"
	Rules    *state.RuleSet // optional: nil for canonical last-report.md, live rules for interactive/plain terminal
}

// RenderReport draws the redesigned cohesive Bento summary card (Color, Mono, ASCII, or Markdown).
func RenderReport(rec *state.RunRecord, opts ReportOptions) string {
	if rec == nil {
		rec = &state.RunRecord{}
	}
	if opts.Mode == ModeMD {
		return renderMarkdown(rec, opts.Rules)
	}
	w := opts.Width
	if w <= 0 {
		w = 100
	}
	if w > 220 {
		w = 220
	}
	if w < 60 {
		w = 60
	}
	theme := NewThemeWithIcons(opts.Mode, opts.Icons)
	d := DigestRunWithRules(rec, opts.Rules, time.Time{})

	if opts.CardMode == "receipt" {
		return RenderScrollbackReceipt(rec, d, w, theme) + "\n"
	}

	compact := !opts.Full && d.Check == nil && len(rec.Steps) > 0 && (opts.CardMode == "compact" ||
		((opts.CardMode == "" || opts.CardMode == "auto") && d.TotalChanges == 0 && len(rec.Failures) == 0 && d.UnresolvedAttn == 0 && rec.Result != "interrupted" && rec.Result != "failed"))

	var sections []string
	if d.Check != nil && !opts.Full {
		// A check is a list, not a dashboard: answer first, then the problems.
		sections = append(sections, renderHero(rec, d, w, theme), renderCheckCard(d, w, theme))
		if attn := RenderAttentionCard(rec, d, w, 3, theme); attn != "" {
			sections = append(sections, attn)
		}
		sections = append(sections, RenderFooterRail(rec, w, false, theme))
		return strings.Join(sections, "\n") + "\n"
	}
	if d.Stop != nil && !opts.Full {
		sections = append(sections, renderHero(rec, d, w, theme), renderStopCard(d, w, theme))
		if attn := RenderAttentionCard(rec, d, w, 3, theme); attn != "" {
			sections = append(sections, attn)
		}
		sections = append(sections, RenderFooterRail(rec, w, false, theme))
		return strings.Join(sections, "\n") + "\n"
	}
	sections = append(sections, RenderHeroAndKPI(rec, d, w, theme))

	if compact {
		sections = append(sections, RenderFooterRail(rec, w, false, theme))
		return strings.Join(sections, "\n") + "\n"
	}

	// Band 1: Full-width Needs Attention callout (only if issues exist).
	maxAttn := 3
	if opts.Full {
		maxAttn = 99
	}
	if attn := RenderAttentionCard(rec, d, w, maxAttn, theme); attn != "" {
		sections = append(sections, attn)
	}

	// Band 2: Bento Row A — What changed (58%) | Health (42%), or stacked when narrow.
	chgTitle, chgMeta := "What changed", "0 applied"
	if d.Check != nil {
		chgTitle = "Available"
	}
	if d.TotalChanges > 0 {
		chgMeta = pluralStr(d.TotalChanges, "update", "updates")
	} else if rec.DryRun {
		chgMeta = "dry-run"
	}
	hlMeta := d.HealthMap["Homebrew"]
	if hlMeta == "" && rec.DiskAfterKiB > 0 {
		hlMeta = formatGB(rec.DiskAfterKiB) + " free"
	}

	if w >= TwoColBreakpoint && len(d.HealthRows) > 0 {
		leftW := (w - BentoGap) * 56 / 100
		rightW := w - BentoGap - leftW
		lLines := BuildWhatChangedLines(rec, d, CardInnerWidth(leftW, theme), opts.Full, 12, theme)
		rLines := BuildHealthLines(d, CardInnerWidth(rightW, theme), theme)
		h := maxInt(len(lLines), len(rLines))
		leftCard := RenderTitledCard(IconPrefix(theme.Icons.TabChanges, chgTitle), chgMeta, lLines, leftW, h, theme.Border, theme.BorderFg, theme)
		rightCard := RenderTitledCard(IconPrefix(theme.Icons.KPIHealth, "System health"), hlMeta, rLines, rightW, h, theme.Border, theme.BorderFg, theme)
		sections = append(sections, lipgloss.JoinHorizontal(lipgloss.Top, leftCard, strings.Repeat(" ", BentoGap), rightCard))
	} else {
		lLines := BuildWhatChangedLines(rec, d, CardInnerWidth(w, theme), opts.Full, 12, theme)
		sections = append(sections, RenderTitledCard(IconPrefix(theme.Icons.TabChanges, chgTitle), chgMeta, lLines, w, 0, theme.Border, theme.BorderFg, theme))
		if len(d.HealthRows) > 0 {
			rLines := BuildHealthLines(d, CardInnerWidth(w, theme), theme)
			sections = append(sections, RenderTitledCard(IconPrefix(theme.Icons.KPIHealth, "System health"), hlMeta, rLines, w, 0, theme.Border, theme.BorderFg, theme))
		}
	}

	// Band 3: Bento Row B — 5-Lane Timeline Waterfall (50%) | Slowest steps (50%), or stacked when narrow.
	hasWaterfall := len(d.RanByDur) > 1 && rec.DurationSec > 0
	if len(d.RanByDur) > 0 {
		timeMeta := FormatDur(d.StepSumSec) + " work"
		wfMeta := FormatDur(rec.DurationSec) + " wall"

		if w >= TwoColBreakpoint && hasWaterfall && !opts.Full {
			leftW := (w - BentoGap) / 2
			rightW := w - BentoGap - leftW
			wfLines := BuildWaterfallLines(rec, CardInnerWidth(leftW, theme), "", theme)
			slLines := BuildSlowestLines(rec, d, CardInnerWidth(rightW, theme), false, theme)
			h := maxInt(len(wfLines), len(slLines))
			leftCard := RenderTitledCard(IconPrefix(theme.Icons.KPIDuration, "Timeline"), wfMeta, wfLines, leftW, h, theme.Border, theme.BorderFg, theme)
			rightCard := RenderTitledCard(IconPrefix(theme.Icons.Clock, "Slowest steps"), timeMeta, slLines, rightW, h, theme.Border, theme.BorderFg, theme)
			sections = append(sections, lipgloss.JoinHorizontal(lipgloss.Top, leftCard, strings.Repeat(" ", BentoGap), rightCard))
		} else {
			if hasWaterfall {
				wfLines := BuildWaterfallLines(rec, CardInnerWidth(w, theme), "", theme)
				sections = append(sections, RenderTitledCard(IconPrefix(theme.Icons.KPIDuration, "Timeline"), wfMeta, wfLines, w, 0, theme.Border, theme.BorderFg, theme))
			}
			slLines := BuildSlowestLines(rec, d, CardInnerWidth(w, theme), opts.Full, theme)
			sections = append(sections, RenderTitledCard(IconPrefix(theme.Icons.Clock, "Slowest steps"), timeMeta, slLines, w, 0, theme.Border, theme.BorderFg, theme))
		}
	}

	// Band 4: Every step table (--full only).
	if opts.Full {
		sections = append(sections, RenderEveryStepCard(rec, w, theme))
	}

	// Band 5: Clean unboxed utility rail.
	sections = append(sections, RenderFooterRail(rec, w, opts.Full, theme))
	return strings.Join(sections, "\n") + "\n"
}

func renderMarkdown(rec *state.RunRecord, rules *state.RuleSet) string {
	if rec == nil {
		rec = &state.RunRecord{}
	}
	d := DigestRunWithRules(rec, rules, time.Time{})
	var o []string
	when := rec.Start.Format("Mon 02 Jan 2006 15:04")
	o = append(o, fmt.Sprintf("# macup %s report · %s", EscapeMarkdown(rec.Version), when), "")
	o = append(o, fmt.Sprintf("**%s** · %s  ", EscapeMarkdown(d.VerdictText), FormatDur(rec.DurationSec)))
	countsLine := EscapeMarkdown(d.CountsText)
	if d.TotalRetries > 0 && d.RecoveredRetries > 0 {
		countsLine += fmt.Sprintf(" · recovered (%s)", pluralStr(d.TotalRetries, "retry", "retries"))
	}
	o = append(o, countsLine+"  ")
	o = append(o, fmt.Sprintf("%s · macOS %s · log `%s`", EscapeMarkdown(rec.Host), EscapeMarkdown(rec.MacOS), EscapeMarkdown(rec.LogShort)), "")

	if d.Stop != nil {
		o = append(o, d.Stop.markdown()...)
	}
	if d.Check != nil && d.TotalChanges == 0 {
		o = append(o, d.Check.markdown()...)
	} else {
		o = append(o, fmt.Sprintf("## What changed (%d)", d.TotalChanges), "")
	}
	if len(d.Groups) == 0 && d.Check == nil && d.Stop == nil {
		o = append(o, emptyChangesText(rec.DryRun))
	}
	for _, g := range d.Groups {
		var items []string
		for _, ch := range d.ByGroup[g] {
			disp := EscapeMarkdown(strings.ReplaceAll(ch.Display, " -> ", " → "))
			if ch.SecurityFix {
				disp += " `CVE fix`"
			} else if ch.MajorBump {
				disp += " `MAJOR`"
			}
			items = append(items, disp)
		}
		lbl := EscapeMarkdown(g)
		if len(items) > 1 {
			lbl += fmt.Sprintf(" (%d)", len(items))
		}
		o = append(o, fmt.Sprintf("- **%s:** %s", lbl, strings.Join(items, ", ")))
	}
	o = append(o, "")

	if len(d.AttentionSteps) > 0 || rec.RebootNotice != "" {
		o = append(o, "## Needs attention", "")
		for _, st := range d.AttentionSteps {
			for _, p := range st.Problems {
				netTag := ""
				if isNetworkProblem(p) {
					netTag = " `net`"
				}
				o = append(o, fmt.Sprintf("- **%s (%s):**%s %s", EscapeMarkdown(st.ShortName), EscapeMarkdown(string(p.Severity)), netTag, EscapeMarkdown(p.Message)))
			}
			for _, u := range st.MacOSUpdates {
				extra := ""
				if len(u.ActivelyExploitedCVEs) > 0 {
					extra = fmt.Sprintf(" — `KEV` (%s)", EscapeMarkdown(strings.Join(u.ActivelyExploitedCVEs, ", ")))
				} else if u.CVECount > 0 {
					extra = fmt.Sprintf(" — %s", pluralStr(u.CVECount, "CVE", "CVEs"))
				}
				o = append(o, fmt.Sprintf("  - %s %s (%s)%s", EscapeMarkdown(u.Name), EscapeMarkdown(u.Version), formatGB(u.SizeKiB), extra))
			}
			for _, sp := range st.SparkleUpdates {
				o = append(o, fmt.Sprintf("  - %s %s → %s", EscapeMarkdown(sp.AppName), EscapeMarkdown(sp.Current), EscapeMarkdown(sp.Latest)))
			}
			for _, dc := range st.DeferredCasks {
				cveTag := ""
				if dc.SecuritySeverity == state.SeverityHigh || dc.SecuritySeverity == state.SeverityCritical {
					cveTag = "`CVE` "
				}
				o = append(o, fmt.Sprintf("  - %sDeferred `%s` (%s → %s): %s", cveTag, EscapeMarkdown(dc.Cask), EscapeMarkdown(dc.Old), EscapeMarkdown(dc.New), EscapeMarkdown(dc.Reason)))
			}
			o = append(o, formatMarkdownSecurityLines(st)...)
			if fixes := collectFixes(st); len(fixes) > 0 {
				var q []string
				for _, f := range fixes {
					q = append(q, "`"+strings.ReplaceAll(StripTerminalControl(f), "`", "'")+"`")
				}
				if last := len(q) - 1; last > 0 && fixes[last] == retryCommand(st) {
					q[last] = "then " + q[last]
				}
				o = append(o, "  - Fix: "+strings.Join(q, "; "))
			}
		}
		if rec.RebootNotice != "" {
			o = append(o, "- **Restart needed:** "+EscapeMarkdown(rec.RebootNotice))
		}
		o = append(o, "")
	}

	if len(d.HealthRows) > 0 {
		o = append(o, "## Health", "")
		for _, hr := range d.HealthRows {
			o = append(o, fmt.Sprintf("- **%s:** %s", EscapeMarkdown(hr.Label), EscapeMarkdown(hr.Val)))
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
			st.Index, EscapeMarkdownCell(st.ShortName), EscapeMarkdownCell(string(st.Status)), EscapeMarkdownCell(st.Summary), dur))
	}
	if rec.Parallel {
		o = append(o, "", "_Steps ran concurrently across DAG lanes; step times overlap._")
	}
	return strings.Join(o, "\n") + "\n"
}

// ---- Shared text helpers ----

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

// retryCommand runs the step again, after whatever fix it needs.
func retryCommand(st state.StepRecord) string {
	switch {
	case st.ID == "macos-updates":
		return ""
	case strings.HasPrefix(st.Summary, "interrupted"):
		return "macup check" // see what is left before changing anything again
	case st.ID == "pre-run":
		return "macup config edit" // the hook is a setting, not a step
	case retryCannotHelp(st) || onlySnoozed(st) || !canRetryStep(st.ID):
		return ""
	}
	return "macup --only " + st.ID
}

func collectFixes(st state.StepRecord) []string {
	fixes := append([]string(nil), st.FixHints...)
	if retry := retryCommand(st); retry != "" {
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

func wrapText(s string, width int, ascii bool) []string {
	s = SanitizeText(s, ascii)
	if width < 10 {
		width = 10
	}
	var lines []string
	r := []rune(s)
	for lipgloss.Width(string(r)) > width {
		// Count columns, not characters: CJK and emoji are two wide.
		fit, cols := 0, 0
		for fit < len(r) {
			cw := lipgloss.Width(string(r[fit]))
			if cols+cw > width {
				break
			}
			fit, cols = fit+1, cols+cw
		}
		cut := fit
		for i := fit; i >= width/3 && i < len(r); i-- {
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
		if cur == "" || lipgloss.Width(cand)+1 <= width {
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
		need := lipgloss.Width(cand)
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
