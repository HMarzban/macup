package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/state"
)

// DoctorCheck represents a single row in `macup doctor` (used by both CLI and TUI palette).
type DoctorCheck struct {
	Name   string       `json:"name"`
	Status state.Status `json:"status"` // ok | warn | fail
	Detail string       `json:"detail"`
	Fix    string       `json:"fix,omitempty"`
}

// DoctorReport holds the complete result of `macup doctor`.
type DoctorReport struct {
	Checks     []DoctorCheck `json:"checks"`
	DurationMs int64         `json:"duration_ms"`
	Healthy    int           `json:"healthy"`
	Warnings   int           `json:"warnings"`
	Failures   int           `json:"failures"`
}

// RenderDoctorCard renders a DoctorReport using the exact shared Bento card language.
func RenderDoctorCard(rep DoctorReport, outerW int, theme Theme) string {
	ascii := theme.IsASCII()
	iw := outerW - 4
	nameW := 23
	if outerW < 70 {
		nameW = 18
	}
	detW := iw - nameW - 6
	if detW < 16 {
		detW = 16
	}

	var lines []string
	for _, c := range rep.Checks {
		g, gs := theme.StatusGlyph(c.Status)
		valSty := theme.Dim
		if c.Status == state.StatusWarn {
			valSty = theme.Yellow
		} else if c.Status == state.StatusFail {
			valSty = theme.Red
		}
		wrapped := wrapText(c.Detail, detW, ascii)
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		lines = append(lines, fmt.Sprintf("%s  %s  %s",
			gs.Render(g),
			theme.Bold.Render(PadRightRunes(SanitizeText(c.Name, ascii), nameW, ascii)),
			valSty.Render(wrapped[0]),
		))
		pad := strings.Repeat(" ", lipgloss.Width(g)+2+nameW+2)
		for _, extra := range wrapped[1:] {
			lines = append(lines, pad+valSty.Render(extra))
		}
		if c.Fix != "" && c.Status != state.StatusOK {
			lines = append(lines, pad+theme.Subtle.Render("fix: ")+theme.Cyan.Render(ClipRunes(SanitizeText(c.Fix, ascii), detW-5, ascii)))
		}
	}

	meta := fmt.Sprintf("%d checks · %.1fs", len(rep.Checks), float64(rep.DurationMs)/1000.0)
	bdrSty, bdrCol := theme.Border, theme.BorderFg
	if rep.Failures > 0 {
		bdrSty, bdrCol = theme.BorderDanger, theme.BorderDangC
	} else if rep.Warnings > 0 {
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
	}
	return RenderTitledCard("macup doctor — Environment & Shell Self-Check", meta, lines, outerW, 0, bdrSty, bdrCol, theme)
}

type paletteCmd struct {
	id    string
	label string
	hint  string
}

func defaultPaletteCmds() []paletteCmd {
	return []paletteCmd{
		{id: "tab-1", label: "Jump to Tab 1: Overview Bento", hint: "1 · Overview"},
		{id: "tab-2", label: "Jump to Tab 2: Changes & Verified Versions", hint: "2 · Changes"},
		{id: "tab-3", label: "Jump to Tab 3: Attention Triage Queue", hint: "3 · Attention"},
		{id: "tab-4", label: "Jump to Tab 4: Steps & Synchronized Waterfall", hint: "4 · Steps"},
		{id: "tab-5", label: "Jump to Tab 5: Step-Scoped Logs", hint: "5 · Logs"},
		{id: "tab-6", label: "Jump to Tab 6: Apps Audit & Multi-Select Adopt", hint: "6 · macup audit"},
		{id: "tab-7", label: "Jump to Tab 7: Run History & Changelog Diff", hint: "7 · macup history"},
		{id: "diff-7d", label: "Open 7-Day Changelog Diff (macup diff)", hint: "d · History"},
		{id: "doctor", label: "Run macup doctor (environment self-check)", hint: "macup doctor"},
		{id: "rescan-apps", label: "Refresh unmanaged /Applications & Sparkle scan", hint: "Apps tab"},
		{id: "retry-all", label: "Retry all failed / warned steps", hint: "R · retry"},
		{id: "copy-md", label: "Copy full Markdown report to clipboard", hint: "c · pbcopy"},
		{id: "open-swu", label: "Open macOS Software Update settings", hint: "o · System Settings"},
		{id: "open-pager", label: "Open full run log in $PAGER (less)", hint: "e · pager"},
		{id: "help", label: "Show keyboard shortcuts", hint: "? · help"},
		{id: "quit", label: "Exit to compact Scrollback Receipt", hint: "q · receipt"},
	}
}

func newPaletteInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ": "
	ti.Placeholder = "type command (e.g. doctor, apps, diff, logs, copy)…"
	ti.CharLimit = 64
	return ti
}

func (m ReportModel) filteredPaletteCmds() []paletteCmd {
	q := strings.ToLower(strings.TrimSpace(m.paletteIn.Value()))
	all := defaultPaletteCmds()
	if q == "" {
		return all
	}
	var exact, fuzzy []paletteCmd
	for _, c := range all {
		hay := strings.ToLower(c.label + " " + c.hint + " " + c.id)
		if strings.Contains(hay, q) {
			exact = append(exact, c)
		} else if fuzzySubseqMatch(hay, q) {
			fuzzy = append(fuzzy, c)
		}
	}
	return append(exact, fuzzy...)
}

func fuzzySubseqMatch(hay, needle string) bool {
	if strings.Contains(hay, needle) {
		return true
	}
	ni := 0
	nr := []rune(needle)
	for _, r := range hay {
		if r == nr[ni] {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}

func (m ReportModel) handlePaletteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	cmds := m.filteredPaletteCmds()
	switch msg.String() {
	case "esc", "ctrl+c":
		m.showPalette = false
		m.paletteIn.SetValue("")
		return m, nil
	case "up", "ctrl+p":
		if m.paletteCur > 0 {
			m.paletteCur--
		}
		return m, nil
	case "down", "ctrl+n":
		if m.paletteCur < len(cmds)-1 {
			m.paletteCur++
		}
		return m, nil
	case "enter":
		m.showPalette = false
		m.paletteIn.SetValue("")
		if len(cmds) == 0 {
			return m, nil
		}
		idx := m.paletteCur
		if idx >= len(cmds) {
			idx = 0
		}
		return m.executePaletteCmd(cmds[idx].id)
	default:
		var cmd tea.Cmd
		m.paletteIn, cmd = m.paletteIn.Update(msg)
		m.paletteCur = 0
		return m, cmd
	}
}

func (m ReportModel) executePaletteCmd(id string) (tea.Model, tea.Cmd) {
	switch id {
	case "tab-1":
		m.activeTab = tabOverview
		return m, nil
	case "tab-2":
		m.activeTab = tabChanges
		return m, nil
	case "tab-3":
		m.activeTab = tabAttention
		return m, nil
	case "tab-4":
		m.activeTab = tabSteps
		return m, nil
	case "tab-5":
		m.ensureLogsLoaded()
		m.activeTab = tabLogs
		return m, nil
	case "tab-6":
		m.activeTab = tabApps
		return m, m.ensureAppsLoadedCmd(false)
	case "tab-7":
		m.activeTab = tabHistory
		return m, m.ensureHistoryLoadedCmd()
	case "diff-7d":
		m.activeTab = tabHistory
		m.histDiffMode = true
		return m, m.ensureHistoryLoadedCmd()
	case "doctor":
		if m.actions.RunDoctor == nil {
			return m, m.setToast("Run 'macup doctor' from your shell for full diagnostics", false)
		}
		m.showDoctor = true
		m.doctorLoading = true
		return m, func() tea.Msg {
			return doctorLoadedMsg{report: m.actions.RunDoctor()}
		}
	case "rescan-apps":
		m.activeTab = tabApps
		return m, m.ensureAppsLoadedCmd(true)
	case "retry-all":
		ids := m.retryableStepIDs()
		if len(ids) == 0 {
			return m, m.setToast("No failed or retryable steps in this run", false)
		}
		if m.actions.BuildRetryExec == nil {
			return m, m.setToast("Retry action unavailable in this mode", true)
		}
		m.confirm = confirmState{
			kind:    confirmRetryAll,
			stepIDs: ids,
			prompt:  fmt.Sprintf("Retry %d steps (%s)?  [y] run now  [n/Esc] cancel", len(ids), strings.Join(ids, ", ")),
		}
		return m, nil
	case "copy-md":
		md := RenderReport(m.rec, ReportOptions{Mode: ModeMD, Full: true})
		return m, copyToClipboardCmd(md, "✔ Copied Markdown report to clipboard")
	case "open-swu":
		return m, m.openExternalCmd()
	case "open-pager":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	case "help":
		m.showHelp = true
		return m, nil
	case "quit":
		m.quitting = true
		return m, tea.Quit
	}
	return m, nil
}

func (m ReportModel) renderPaletteOverlay(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	cmds := m.filteredPaletteCmds()
	iw := w - 4

	var lines []string
	lines = append(lines, m.paletteIn.View())
	lines = append(lines, RenderRule(m.theme, iw))

	maxRows := bodyH - 5
	if maxRows < 4 {
		maxRows = 4
	}
	scroll := keepCursorVisible(m.paletteCur, 0, maxRows)
	end := minInt(len(cmds), scroll+maxRows)
	for i := scroll; i < end; i++ {
		c := cmds[i]
		sel := i == m.paletteCur
		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
			if ascii {
				cm = "> "
			}
		}
		lblSty := m.theme.Bold
		if !sel {
			lblSty = lipgloss.NewStyle()
		}
		left := cm + lblSty.Render(ClipRunes(SanitizeText(c.label, ascii), iw-24, ascii))
		right := m.theme.Subtle.Render(SanitizeText(c.hint, ascii))
		row := FitLineLeftRight(left, right, iw)
		if sel && m.theme.Mode == ModeColor {
			row = m.theme.Selected.Render(PadRightStyled(row, iw))
		}
		lines = append(lines, row)
	}
	if len(cmds) == 0 {
		lines = append(lines, m.theme.Dim.Render("  No matching commands. Press Esc to close."))
	}
	card := RenderTitledCard("Command Palette", "↑/↓ select · Enter run · Esc close", lines, w, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderDoctorOverlay(w, bodyH int) string {
	if m.doctorLoading {
		lines := []string{
			"",
			"  " + m.theme.Cyan.Render("Running environment & shell diagnostics…"),
		}
		return padToHeight(RenderTitledCard("macup doctor", "scanning", lines, w, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme), bodyH)
	}
	card := RenderDoctorCard(m.doctorRep, w, m.theme)
	all := strings.Split(card, "\n")
	all = append(all, "", "  "+m.theme.Dim.Render("Press Esc or Enter to return to Interactive Report."))
	return padToHeight(strings.Join(slicePlain(all, 0, bodyH), "\n"), bodyH)
}
