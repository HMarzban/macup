package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

// RenderDiffCard renders a state.RunDiff using the shared Bento card chrome (used by both
// `macup diff` CLI and Tab 7 History inside the Interactive Report).
func RenderDiffCard(d state.RunDiff, title string, outerW int, full bool, theme Theme) string {
	ascii := theme.IsASCII()
	iw := CardInnerWidth(outerW, theme)

	if d.RunCount == 0 {
		body := []string{theme.Dim.Render("No runs found in the requested window.")}
		return RenderTitledCard(fallbackStr(title, "macup diff"), "0 runs", body, outerW, 0, theme.Border, theme.BorderFg, theme)
	}

	if title == "" {
		if d.FromRun == d.ToRun {
			title = IconPrefix(theme.Icons.TabChanges, fmt.Sprintf("macup diff · Run #%d (%s)", d.FromRun, d.ToTime.Format("Mon 02 Jan")))
		} else {
			title = IconPrefix(theme.Icons.TabChanges, fmt.Sprintf("macup diff · Since %s (%s)", d.FromTime.Format("Mon 02 Jan"), pluralStr(d.RunCount, "run", "runs")))
		}
	}

	metaParts := []string{pluralStr(d.TotalUpdates, "update", "updates")}
	if d.NetDiskKiB >= 51200 {
		metaParts = append(metaParts, "+"+formatGB(d.NetDiskKiB)+" freed")
	} else if d.NetDiskKiB <= -51200 {
		metaParts = append(metaParts, "-"+formatGB(-d.NetDiskKiB))
	}
	meta := strings.Join(metaParts, " · ")

	var body []string
	if len(d.Groups) == 0 {
		g, gs := theme.StatusGlyph(state.StatusOK)
		body = append(body, gs.Render(g)+" "+theme.Green.Render("No package changes recorded across this window."))
	} else {
		lw := 16
		if ascii {
			lw = 14
		}
		for _, grp := range d.Groups {
			lab := IconPrefix(theme.Icons.Group(grp), grp)
			if n := len(d.ByGroup[grp]); n > 1 {
				lab += fmt.Sprintf(" (%d)", n)
			}
			if w := lipgloss.Width(lab) + 2; w > lw {
				lw = w
			}
		}
		if lw > 26 {
			lw = 26
		}
		avail := iw - lw
		if avail < 16 {
			avail = 16
		}
		for _, grp := range d.Groups {
			items := d.ByGroup[grp]
			displays := make([]string, 0, len(items))
			for _, it := range items {
				displays = append(displays, it.Display)
			}
			if !full && len(displays) > 6 {
				displays = append(displays[:6], fmt.Sprintf("+%d more", len(displays)-6))
			}
			lab := IconPrefix(theme.Icons.Group(grp), grp)
			if len(items) > 1 {
				lab += fmt.Sprintf(" (%d)", len(items))
			}
			packed := packCSV(displays, avail, ascii)
			if !full && len(packed) > 2 {
				packed = append(packed[:2], fmt.Sprintf("+more in %s", grp))
			}
			rowIdx := 0
			for _, ln := range packed {
				for _, sub := range wrapText(ln, avail, ascii) {
					lStr := ""
					if rowIdx == 0 {
						lStr = lab
					}
					lPad := PadRightRunes(lStr, lw, ascii)
					if rowIdx == 0 && lipgloss.Width(lStr) >= lw {
						lPad = ClipRunes(lStr, lw-1, ascii) + " "
					}
					body = append(body, theme.Bold.Render(lPad)+ColorizeArrows(sub, theme, lipgloss.NewStyle()))
					rowIdx++
				}
			}
		}
	}

	summaryBits := []string{
		pluralStr(d.UniqueItems, "unique package", "unique packages"),
		fmt.Sprintf("runs #%d..#%d", d.FromRun, d.ToRun),
	}
	if d.TotalWarnings > 0 {
		summaryBits = append(summaryBits, pluralStr(d.TotalWarnings, "warning", "warnings"))
	}
	if d.TotalFailures > 0 {
		summaryBits = append(summaryBits, pluralStr(d.TotalFailures, "failure", "failures"))
	}
	body = append(body, theme.Dim.Render(SanitizeText(strings.Join(summaryBits, " · "), ascii)))

	return RenderTitledCard(title, meta, body, outerW, 0, theme.BorderFocus, theme.BorderFocusC, theme)
}

// RenderDiffMarkdown formats a RunDiff as GitHub-flavored Markdown.
func RenderDiffMarkdown(d state.RunDiff) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# macup diff (%s · %s)\n\n", pluralStr(d.RunCount, "run", "runs"), pluralStr(d.TotalUpdates, "update", "updates"))
	if d.RunCount == 0 {
		b.WriteString("No runs found in window.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "- **Window:** %s → %s (runs #%d..#%d)\n",
		d.FromTime.Format("2006-01-02 15:04"), d.ToTime.Format("2006-01-02 15:04"), d.FromRun, d.ToRun)
	fmt.Fprintf(&b, "- **Unique packages updated:** %d (%s)\n", d.UniqueItems, pluralStr(d.TotalUpdates, "total update", "total updates"))
	if d.NetDiskKiB != 0 {
		sign := "+"
		val := d.NetDiskKiB
		if val < 0 {
			sign = "-"
			val = -val
		}
		fmt.Fprintf(&b, "- **Net disk change:** %s%s\n", sign, formatGB(val))
	}
	b.WriteString("\n")
	for _, g := range d.Groups {
		items := d.ByGroup[g]
		fmt.Fprintf(&b, "## %s (%d)\n", EscapeMarkdown(g), len(items))
		for _, it := range items {
			fmt.Fprintf(&b, "- %s\n", EscapeMarkdown(strings.ReplaceAll(it.Display, " -> ", " → ")))
		}
		b.WriteString("\n")
	}
	return b.String()
}
