package ui

import (
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// orderAttentionSteps puts the static card's steps in the order of the
// attention list (exploited, failed, high security, restart, warning,
// deferred) and says how many of them come before the restart notice.
func orderAttentionSteps(d RunDigest) ([]state.StepRecord, int) {
	first := make(map[string]int, len(d.AttentionItems))
	reboot := len(d.AttentionItems)
	for i, it := range d.AttentionItems {
		if it.Kind == AttnReboot {
			reboot = i
		}
		if _, ok := first[it.StepID]; !ok && it.StepID != "" {
			first[it.StepID] = i
		}
	}
	rank := func(st state.StepRecord) int {
		if i, ok := first[st.ID]; ok {
			return i
		}
		return len(d.AttentionItems)
	}
	steps := slices.Clone(d.AttentionSteps)
	slices.SortStableFunc(steps, func(a, b state.StepRecord) int { return rank(a) - rank(b) })
	before := 0
	for _, st := range steps {
		if rank(st) < reboot {
			before++
		}
	}
	return steps, before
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
