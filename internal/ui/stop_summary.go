package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// stopSummary is what a stopped run changed and what it left behind.
type stopSummary struct {
	upgraded   []string // "gh 1.0 -> 2.0"
	unknown    []string // packages or steps that were being changed
	notStarted []string // packages never attempted
	stepsLeft  []string // steps never started
	notRun     []string // wrap-up work skipped
}

func buildStopSummary(rec *state.RunRecord) *stopSummary {
	s := &stopSummary{notRun: rec.NotRun}
	for _, st := range rec.Steps {
		for _, c := range st.Changes {
			s.upgraded = append(s.upgraded, nameWithVersions(c.Name, c.Old, c.New))
		}
		s.unknown = append(s.unknown, st.Unknown...)
		s.notStarted = append(s.notStarted, st.NotStarted...)
		switch {
		case st.Status == state.StatusSkip && st.Summary == "cancelled":
			s.stepsLeft = append(s.stepsLeft, st.ShortName)
		case st.Status == state.StatusFail && strings.HasPrefix(st.Summary, "interrupted") && len(st.Unknown)+len(st.NotStarted) == 0:
			// A step with no package detail was stopped part way through.
			s.unknown = append(s.unknown, st.ShortName+" step")
		}
	}
	return s
}

type stopRow struct {
	label, value string
	command      bool // the value is a command to run
}

// untouched is a stop that caught no package or step in the middle of a change.
func (s stopSummary) untouched() bool { return len(s.upgraded)+len(s.unknown) == 0 }

func (s stopSummary) rows() []stopRow {
	upgraded := "none recorded"
	switch {
	case s.untouched():
		upgraded = emptyChangesText(false)
	case len(s.upgraded) > 0:
		upgraded = strings.Join(s.upgraded, ", ")
	}
	rows := []stopRow{{label: fmt.Sprintf("Upgraded (%d)", len(s.upgraded)), value: upgraded}}
	if len(s.unknown) > 0 {
		rows = append(rows, stopRow{label: "State unknown", value: strings.Join(s.unknown, ", ") + " (was installing when you stopped)"})
	}
	var left []string
	if len(s.notStarted) > 0 {
		left = append(left, pluralStr(len(s.notStarted), "package", "packages")+": "+strings.Join(s.notStarted, ", "))
	}
	if len(s.stepsLeft) > 0 {
		left = append(left, pluralStr(len(s.stepsLeft), "step", "steps")+": "+strings.Join(s.stepsLeft, ", "))
	}
	if len(left) > 0 {
		rows = append(rows, stopRow{label: "Not started", value: strings.Join(left, "; ")})
	}
	if len(s.notRun) > 0 {
		rows = append(rows, stopRow{label: "Not run", value: strings.Join(s.notRun, ", ")})
	}
	return append(rows,
		stopRow{label: "Check first", value: "macup rollback --list", command: true},
		stopRow{label: "Then", value: "macup check", command: true})
}

const stopLabelW = 15

func (s stopSummary) lines(width int, theme Theme) []string {
	ascii := theme.IsASCII()
	var out []string
	for _, r := range s.rows() {
		for i, ln := range wrapText(SanitizeText(r.value, ascii), maxInt(16, width-stopLabelW), ascii) {
			label := ""
			if i == 0 {
				label = r.label
			}
			if r.command {
				ln = theme.Cyan.Render(ln)
			}
			out = append(out, theme.Bold.Render(PadRightRunes(label, stopLabelW, ascii))+ln)
		}
	}
	return out
}

func (s stopSummary) markdown() []string {
	out := []string{"## Stopped", ""}
	for _, r := range s.rows() {
		out = append(out, "- "+r.label+": "+EscapeMarkdown(r.value))
	}
	return append(out, "")
}

func (s stopSummary) receiptLine(width int, ascii bool) string {
	line := fmt.Sprintf("Stopped. %d upgraded, %d unknown. Run: macup rollback --list", len(s.upgraded), len(s.unknown))
	if s.untouched() {
		line = "Stopped. " + emptyChangesText(false)
	}
	return ClipRunes(line, width, ascii)
}

func renderStopCard(d RunDigest, width int, theme Theme) string {
	title := IconPrefix(theme.Icons.TabChanges, "What changed")
	return RenderTitledCard(title, "stopped", d.Stop.lines(CardInnerWidth(width, theme), theme), width, 0, theme.Border, theme.BorderFg, theme)
}
