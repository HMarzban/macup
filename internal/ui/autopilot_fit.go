package ui

import (
	"slices"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

// What the Autopilot panel gives up, in this order, when it is taller than the
// screen. Lines without a rank stay.
const (
	dropGuardHair = iota + 1
	dropStatusHair
	dropStagedHair
	dropModeDesc // goes as one block: half a sentence says nothing
	dropSchedule
	dropEmptyQueue
	dropRules
	dropClearGuard
	dropScopeNote
)

// fitPanelLines shortens lines to maxBody so the card keeps its bottom border.
// ranks maps a line index to its drop rank. keepLast holds on to the status line.
func fitPanelLines(lines []string, ranks map[int]int, maxBody int, keepLast bool) []string {
	rank := make([]int, len(lines))
	for i, r := range ranks {
		rank[i] = r
	}
	for r := dropGuardHair; r <= dropScopeNote && len(lines) > maxBody; r++ {
		for i := len(lines) - 1; i >= 0; i-- {
			if rank[i] == r && (len(lines) > maxBody || r == dropModeDesc) {
				lines = slices.Delete(lines, i, i+1)
				rank = slices.Delete(rank, i, i+1)
			}
		}
	}
	if len(lines) <= maxBody {
		return lines
	}
	if keepLast {
		return append(lines[:maxBody-1], lines[len(lines)-1])
	}
	return lines[:maxBody]
}

// guardMatrix lays out the guards in two columns, or in one when a value would
// be cut. clear[i] reports that row i holds only passing guards.
func (a AutopilotModel) guardMatrix(guards []GuardRow, mw, iw int) (rows []string, clear []bool) {
	t := a.theme
	ascii := t.IsASCII()
	prefix := func(g GuardRow) string {
		st := state.StatusOK
		if !g.OK {
			st = state.StatusWarn
		}
		sg, ss := t.StatusGlyph(st)
		pre := ss.Render(sg) + " "
		if gi := a.guardIcon(g.ID); gi != "" && !ascii {
			pre += t.Subtle.Render(gi) + " "
		}
		return pre
	}
	labelWidth := func(cellW int) int {
		if cellW < 34 {
			return 11
		}
		return 13
	}
	cell := func(g GuardRow, cellW, lblW int) string {
		valSty := t.Dim
		if !g.OK {
			valSty = t.Yellow
		}
		pre := prefix(g)
		valW := maxInt(8, cellW-lipgloss.Width(pre)-lblW-1)
		c := pre + t.Bold.Render(PadRightRunes(SanitizeText(g.Label, ascii), lblW, ascii)) + " " +
			valSty.Render(ClipRunes(SanitizeText(g.Value, ascii), valW, ascii))
		return PadRightStyled(c, cellW)
	}

	twoCol := mw >= 72 && len(guards) >= 2
	colW := (iw - 2) / 2
	leftW, rightW, lblW := colW, colW, labelWidth(colW)
	if twoCol {
		need := func(lblW int) (side [2]int) {
			for i, g := range guards {
				w := lipgloss.Width(prefix(g)) + lblW + 1 + lipgloss.Width(SanitizeText(g.Value, ascii))
				side[i%2] = maxInt(side[i%2], w)
			}
			return side
		}
		if n := need(lblW); n[0] > colW || n[1] > colW {
			// Trim the label column to the longest label, then widen one side.
			longest := 0
			for _, g := range guards {
				longest = maxInt(longest, lipgloss.Width(SanitizeText(g.Label, ascii)))
			}
			lblW = minInt(lblW, longest)
			n = need(lblW)
			if n[0]+2+n[1] <= iw {
				leftW = minInt(maxInt(colW, n[0]), iw-2-n[1])
				rightW = iw - 2 - leftW
			} else {
				twoCol = false
			}
		}
	}
	if !twoCol {
		for _, g := range guards {
			rows = append(rows, cell(g, iw, labelWidth(iw)))
			clear = append(clear, g.OK)
		}
		return rows, clear
	}
	for i := 0; i < len(guards); i += 2 {
		row, ok := cell(guards[i], leftW, lblW), guards[i].OK
		if i+1 < len(guards) {
			row += "  " + cell(guards[i+1], rightW, lblW)
			ok = ok && guards[i+1].OK
		}
		rows = append(rows, row)
		clear = append(clear, ok)
	}
	return rows, clear
}
