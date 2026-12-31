package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/charmbracelet/lipgloss"
)

// A check answers "what is outdated?". This file turns a dry-run record into
// that answer: every waiting update with versions, what was not looked at, and
// the commands that come next.

const (
	checkFormulae = "Formulae"
	checkApps     = "Apps"
	checkSystem   = "System"
	checkStore    = "App Store"
	checkTools    = "Tools"
	checkLeftOut  = "Left out"
)

var checkGroupOrder = []string{checkFormulae, checkApps, checkSystem, checkStore, checkTools, checkLeftOut}

type checkRow struct {
	group    string
	name     string
	oldVer   string
	newVer   string
	note     string   // used when there are no versions
	tags     []string // short warnings shown after the versions
	security bool
	major    bool
}

type checkSummary struct {
	total      int
	rows       []checkRow
	notChecked []string
	notes      []string

	brewUnlisted bool // Homebrew could not say what is outdated
}

// Steps that maintain or repeat other results and never look for updates.
var checkMaintenanceSteps = []string{"brew-update", "brew-cleanup", "housekeeping", "final-check", "prefetch"}

// comparedVersions reports whether a dry-run step looked for newer versions.
// Most tool steps only confirm the tool exists during a check.
func comparedVersions(st state.StepRecord) bool {
	if st.Status == state.StatusFail || st.Incomplete {
		return false
	}
	if st.PendingUpdates > 0 || len(st.Changes) > 0 {
		return true
	}
	if st.Status != state.StatusOK {
		return false
	}
	switch st.ID {
	case "brew-upgrade", "macos-updates", "apps-audit", "mas", "rust":
		return true
	}
	sum := strings.ToLower(st.Summary)
	return slices.ContainsFunc([]string{"up to date", "latest", "current", "nothing outdated"}, func(s string) bool {
		return strings.Contains(sum, s)
	})
}

func buildCheckSummary(rec *state.RunRecord, rules *state.RuleSet) checkSummary {
	var s checkSummary
	p := triage.FromRun(rec, rules, time.Time{})
	named := map[string]bool{}
	for _, it := range p.Items {
		if it.Disposition == triage.DispDiagnostic || it.Name == "" || it.Kind == triage.KindOther {
			continue
		}
		row := checkRow{name: it.Name, oldVer: it.OldVer, newVer: it.NewVer, major: it.Major}
		switch it.Kind {
		case triage.KindFormula:
			row.group = checkFormulae
		case triage.KindCask, triage.KindApp:
			row.group = checkApps
		case triage.KindMAS:
			row.group = checkStore
		default:
			row.group = checkSystem
		}
		switch {
		case it.HasKEV:
			row.security = true
			row.tags = append(row.tags, "actively exploited")
		case it.HasHighCVE:
			row.security = true
			row.tags = append(row.tags, "security fix")
		}
		if it.Major {
			row.tags = append(row.tags, "MAJOR")
		}
		if it.Running {
			row.tags = append(row.tags, "app is running")
		}
		if it.NeedsSudo {
			row.tags = append(row.tags, "needs password")
		}
		if it.Restart {
			row.tags = append(row.tags, "restart")
		}
		if it.Failed {
			row.tags = append(row.tags, "failed last time")
		}
		named[it.StepID] = true
		if it.Disposition != triage.DispActionable {
			row.group = checkLeftOut
			switch {
			case it.Pinned:
				row.tags = append(row.tags, "pinned")
			case it.Disposition == triage.DispSnoozed:
				row.tags = append(row.tags, "snoozed")
			default:
				row.tags = append(row.tags, "blocked: "+it.Reason)
			}
		} else {
			s.total++
		}
		s.rows = append(s.rows, row)
	}

	for _, st := range rec.Steps {
		if st.PendingUpdates > 0 && !named[st.ID] {
			s.total += st.PendingUpdates
			s.rows = append(s.rows, toolRow(st))
		}
		if slices.Contains(checkMaintenanceSteps, st.ID) {
			continue
		}
		skippedByFailure := st.Status == state.StatusSkip && strings.HasSuffix(st.Summary, " failed)")
		if (st.Status == state.StatusSkip && !skippedByFailure) || comparedVersions(st) {
			continue
		}
		name := st.ShortName
		switch st.ID {
		case "brew-upgrade":
			name = "Homebrew"
			s.brewUnlisted = st.Scan != nil && st.Scan.State == state.SourceFailed
		case "apps-audit":
			name = "apps outside Homebrew"
		}
		s.notChecked = append(s.notChecked, fallbackStr(name, st.ID))
	}

	// Rows that carry a security fix or cross a major version lead their group.
	slices.SortStableFunc(s.rows, func(a, b checkRow) int { return checkRank(a) - checkRank(b) })
	s.notes = checkNotes(p, rec)
	return s
}

func checkRank(r checkRow) int {
	switch {
	case r.security:
		return 0
	case r.major:
		return 1
	default:
		return 2
	}
}

// toolRow describes a step that reports updates without naming packages.
func toolRow(st state.StepRecord) checkRow {
	row := checkRow{group: checkTools, name: st.ShortName}
	text := strings.TrimSpace(strings.TrimSuffix(st.Summary, "(dry-run)"))
	if left, right, ok := strings.Cut(text, " -> "); ok && !strings.ContainsAny(right, ",") {
		if f := strings.Fields(left); len(f) > 0 {
			row.oldVer = f[len(f)-1]
		}
		if f := strings.Fields(right); len(f) > 0 {
			row.newVer = f[0]
		}
		return row
	}
	row.note = text
	if text == "" {
		row.note = pluralStr(st.PendingUpdates, "update", "updates")
	}
	return row
}

// checkNotes explains gaps that no step name on the not-checked list covers.
func checkNotes(p *triage.Projection, rec *state.RunRecord) []string {
	var notes []string
	add := func(source string) {
		if s := p.Sources[source]; s.State == state.SourceFailed {
			notes = append(notes, triage.FailedSourceNote(source, s))
		}
	}
	listed := func(stepID string) bool {
		return slices.ContainsFunc(rec.Steps, func(st state.StepRecord) bool {
			return st.ID == stepID && !comparedVersions(st)
		})
	}
	if !listed("brew-upgrade") {
		add(state.SourceHomebrew)
		add(state.SourceHomebrewSecurity)
	}
	if !listed("macos-updates") {
		add(state.SourceMacOSSecurity)
	}
	if n := p.Sources[state.SourceHomebrewSecurity].Skipped; n > 0 {
		notes = append(notes, fmt.Sprintf("%s not covered by the CVE check (tap or third-party)",
			pluralStr(n, "formula is", "formulae are")))
	}
	if note := state.UncoveredCVENote(p.Sources[state.SourceHomebrewSecurity].Uncovered); note != "" {
		notes = append(notes, note)
	}
	return notes
}

func (s checkSummary) headline() string {
	head := "No updates found"
	if s.total > 0 {
		head = pluralStr(s.total, "update", "updates") + " available"
	} else if s.brewUnlisted {
		head = "Homebrew was not checked"
	}
	return head + ". Nothing was changed."
}

// lines lays the summary out for width columns, for both the static report and
// the TUI. In ASCII mode every line is 7-bit.
func (s checkSummary) lines(width int, theme Theme) []string {
	ascii := theme.IsASCII()
	clean := func(v string) string { return SanitizeText(v, ascii) }
	width = maxInt(width, 40)

	var out []string
	for i, l := range wrapText(s.headline(), width, ascii) {
		if i == 0 {
			l = theme.Bold.Render(l)
		}
		out = append(out, l)
	}

	nameW, oldW, newW := 10, 0, 0
	for _, r := range s.rows {
		nameW = maxInt(nameW, lipgloss.Width(clean(r.name)))
		oldW = maxInt(oldW, lipgloss.Width(clean(r.oldVer)))
		newW = maxInt(newW, lipgloss.Width(clean(r.newVer)))
	}
	nameW = minInt(nameW, maxInt(18, width*2/5))
	oldW = minInt(oldW, 16)
	newW = minInt(newW, 16)

	for _, group := range checkGroupOrder {
		var rows []checkRow
		for _, r := range s.rows {
			if r.group == group {
				rows = append(rows, r)
			}
		}
		if len(rows) == 0 {
			continue
		}
		out = append(out, "", "  "+theme.LaneHdr.Render(group))
		for _, r := range rows {
			line := "    " + PadRightRunes(clean(r.name), nameW, ascii) + "  "
			switch {
			case r.note != "":
				line += clean(r.note)
			case r.oldVer == "":
				line += strings.Repeat(" ", oldW) + "    " + PadRightRunes(clean(r.newVer), newW, ascii)
			default:
				line += PadRightRunes(clean(r.oldVer), oldW, ascii) + " -> " + PadRightRunes(clean(r.newVer), newW, ascii)
			}
			tags := clean(strings.Join(r.tags, ", "))
			switch {
			case tags == "":
				out = append(out, strings.TrimRight(ClipRunes(line, width, ascii), " "))
			case lipgloss.Width(line)+2+lipgloss.Width(tags) <= width:
				out = append(out, line+"  "+checkTagStyle(r, theme).Render(tags))
			default:
				out = append(out, strings.TrimRight(ClipRunes(line, width, ascii), " "))
				for _, t := range wrapText(tags, width-8, ascii) {
					out = append(out, "        "+checkTagStyle(r, theme).Render(t))
				}
			}
		}
	}

	out = append(out, "")
	if len(s.notChecked) > 0 {
		out = append(out, hangingList("  Not checked: ", s.notChecked, width, ascii)...)
	}
	for _, note := range s.notes {
		for _, l := range wrapText(note, width-2, ascii) {
			out = append(out, "  "+l)
		}
	}
	next := []string{"macup plan (risks)", "macup -i (choose)", "macup (update all)"}
	if s.total == 0 {
		next = next[:0]
	}
	if len(next) > 0 {
		row := "  Next:  " + strings.Join(next, "   ")
		if lipgloss.Width(row) <= width {
			out = append(out, row)
		} else {
			out = append(out, "  Next:  "+next[0])
			for _, c := range next[1:] {
				out = append(out, "         "+c)
			}
		}
	}
	return out
}

func checkTagStyle(r checkRow, theme Theme) lipgloss.Style {
	switch {
	case r.security:
		return theme.RedBold
	case r.major:
		return theme.YellowB
	default:
		return theme.Dim
	}
}

// hangingList prints "label a, b, c", wrapped under the first item.
func hangingList(label string, items []string, width int, ascii bool) []string {
	indent := strings.Repeat(" ", 4)
	packed := packCSV(items, width-lipgloss.Width(label), ascii)
	out := make([]string, 0, len(packed))
	for i, l := range packed {
		if i == 0 {
			out = append(out, label+l)
		} else {
			out = append(out, indent+l)
		}
	}
	return out
}

// renderCheckCard is the static report's answer to "what is outdated?".
func renderCheckCard(d RunDigest, width int, theme Theme) string {
	title := IconPrefix(theme.Icons.TabChanges, "Available updates")
	return RenderTitledCard(title, "check only", d.Check.lines(CardInnerWidth(width, theme), theme), width, 0, theme.Border, theme.BorderFg, theme)
}

func (s checkSummary) markdown() []string {
	out := []string{fmt.Sprintf("## Available (%d)", s.total), "", EscapeMarkdown(s.headline()), ""}
	for _, r := range s.rows {
		line := "- " + EscapeMarkdown(r.name)
		switch {
		case r.note != "":
			line += ": " + EscapeMarkdown(r.note)
		case r.oldVer != "":
			line += " " + EscapeMarkdown(r.oldVer) + " → " + EscapeMarkdown(r.newVer)
		case r.newVer != "":
			line += " " + EscapeMarkdown(r.newVer)
		}
		if r.group == checkLeftOut {
			line += " (left out)"
		}
		for _, t := range r.tags {
			line += " `" + EscapeMarkdown(t) + "`"
		}
		out = append(out, line)
	}
	if len(s.notChecked) > 0 {
		out = append(out, "", "Not checked: "+EscapeMarkdown(strings.Join(s.notChecked, ", ")))
	}
	for _, note := range s.notes {
		out = append(out, "", EscapeMarkdown(note))
	}
	return out
}

// receiptLine is the one-line form of a check for terminal scrollback.
func (s checkSummary) receiptLine(width int, ascii bool) string {
	line := "Nothing was changed."
	if s.total == 0 {
		return line
	}
	var items []string
	for _, r := range s.rows {
		if r.group != checkLeftOut {
			items = append(items, r.name)
		}
	}
	line += " " + fmt.Sprintf("%d available: ", s.total)
	return line + oneLineItems(width-lipgloss.Width(line), items, ascii)
}

func (m ReportModel) changesCardTitle() string {
	if m.digest.Check != nil {
		return "Available"
	}
	return "What changed"
}
