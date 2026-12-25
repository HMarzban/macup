package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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

func buildDoctorCardLines(rep DoctorReport, outerW int, theme Theme) (lines []string, meta string, bdrSty lipgloss.Style, bdrCol lipgloss.TerminalColor) {
	ascii := theme.IsASCII()
	iw := CardInnerWidth(outerW, theme)
	nameW := 23
	if outerW < 70 {
		nameW = 18
	}
	detW := iw - nameW - 6
	if detW < 16 {
		detW = 16
	}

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
			fixBadge := theme.Subtle.Render("fix: ")
			fixAvail := detW - 5
			if theme.Mode == ModeColor {
				fixBadge = theme.RenderPill("fix", theme.PillAction) + "  "
				fixAvail = detW - 7
			}
			lines = append(lines, pad+fixBadge+theme.Cyan.Render(ClipRunes(SanitizeText(c.Fix, ascii), maxInt(10, fixAvail), ascii)))
		}
	}

	meta = fmt.Sprintf("%d checks · %.1fs", len(rep.Checks), float64(rep.DurationMs)/1000.0)
	if theme.Mode == ModeColor {
		var pills []string
		if rep.Healthy > 0 {
			pills = append(pills, theme.RenderPill(fmt.Sprintf("%d ok", rep.Healthy), theme.PillSoftOK))
		}
		if rep.Warnings > 0 {
			pills = append(pills, theme.RenderPill(fmt.Sprintf("%d warn", rep.Warnings), theme.PillSoftWarn))
		}
		if rep.Failures > 0 {
			pills = append(pills, theme.RenderPill(fmt.Sprintf("%d fail", rep.Failures), theme.PillSoftDanger))
		}
		pills = append(pills, theme.Subtle.Render(fmt.Sprintf("%.1fs", float64(rep.DurationMs)/1000.0)))
		meta = strings.Join(pills, "  ")
	}
	bdrSty, bdrCol = theme.Border, theme.BorderFg
	if rep.Failures > 0 {
		bdrSty, bdrCol = theme.BorderDanger, theme.BorderDangC
	} else if rep.Warnings > 0 {
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
	}
	return lines, meta, bdrSty, bdrCol
}

// RenderDoctorCard renders a DoctorReport using the exact shared Bento card language.
func RenderDoctorCard(rep DoctorReport, outerW int, theme Theme) string {
	lines, meta, bdrSty, bdrCol := buildDoctorCardLines(rep, outerW, theme)
	title := IconPrefix(theme.Icons.Shield, "macup doctor — Environment & Shell Self-Check")
	return RenderTitledCard(title, meta, lines, outerW, 0, bdrSty, bdrCol, theme)
}

type paletteCmd struct {
	id      string
	section string
	icon    string
	label   string
	hint    string
}

const (
	paletteSecTabs     = "Tabs 1–7"
	paletteSecControls = "Control Planes"
	paletteSecUtils    = "Utilities"
)

func defaultPaletteCmds(ic IconSet, dryRun, canRelaunch bool) []paletteCmd {
	retryLbl := "Retry failed / network-dropped steps"
	retryHint := "R · retry"
	if dryRun {
		retryLbl = "Re-check failed / network-dropped steps (dry-run)"
		retryHint = "R · re-check"
	}
	cmds := []paletteCmd{
		{id: "tab-1", section: paletteSecTabs, icon: ic.TabOverview, label: "Overview & Run Summary", hint: "1 · Overview"},
		{id: "tab-2", section: paletteSecTabs, icon: ic.TabChanges, label: "Changes & Verified Versions", hint: "2 · Changes"},
		{id: "tab-3", section: paletteSecTabs, icon: ic.TabAttention, label: "Attention Triage Queue", hint: "3 · Attention"},
		{id: "tab-4", section: paletteSecTabs, icon: ic.TabSteps, label: "Steps & Timeline Waterfall", hint: "4 · Steps"},
		{id: "tab-5", section: paletteSecTabs, icon: ic.TabLogs, label: "Step-Scoped Logs", hint: "5 · Logs"},
		{id: "tab-6", section: paletteSecTabs, icon: ic.TabApps, label: "Apps Audit & Multi-Select Adopt", hint: "6 · macup audit"},
		{id: "tab-7", section: paletteSecTabs, icon: ic.TabHistory, label: "Run History & Changelog Diff", hint: "7 · macup history"},
	}
	if canRelaunch {
		cmds = append(cmds,
			paletteCmd{id: "run-update", section: paletteSecControls, icon: ic.StatusRunning, label: "Run full macup update now", hint: "x · update"},
			paletteCmd{id: "run-check", section: paletteSecControls, icon: ic.Search, label: "Run read-only update check (dry-run)", hint: "x · check"},
			paletteCmd{id: "run-picker", section: paletteSecControls, icon: ic.Palette, label: "Run interactive Step Picker (-i)", hint: "x · pick"},
		)
	}
	return append(cmds,
		paletteCmd{id: "autopilot", section: paletteSecControls, icon: ic.Autopilot, label: "Autopilot Control Plane (mode, pause, guards)", hint: "P · macup autopilot"},
		paletteCmd{id: "rollback", section: paletteSecControls, icon: ic.Rollback, label: "Rollback & Version Inspector (Cellar / APFS)", hint: "b · macup rollback"},
		paletteCmd{id: "settings", section: paletteSecControls, icon: ic.Brand, label: "Preferences & Theme Studio (themes, autopilot)", hint: "S · macup settings"},
		paletteCmd{id: "diff-runs", section: paletteSecControls, icon: ic.TabChanges, label: "Open Multi-Run Changelog Diff (last runs)", hint: "d · History"},
		paletteCmd{id: "providers", section: paletteSecControls, icon: ic.TabSteps, label: "Providers Directory (active, dormant, disabled)", hint: "read-only"},
		paletteCmd{id: "doctor", section: paletteSecControls, icon: ic.Shield, label: "Run macup doctor (environment self-check)", hint: "D · macup doctor"},
		paletteCmd{id: "rescan-apps", section: paletteSecUtils, icon: ic.TabApps, label: "Refresh unmanaged /Applications & Sparkle scan", hint: "Apps tab"},
		paletteCmd{id: "retry-all", section: paletteSecUtils, icon: ic.StatusRunning, label: retryLbl, hint: retryHint},
		paletteCmd{id: "copy-md", section: paletteSecUtils, icon: ic.TabLogs, label: "Copy full Markdown report to clipboard", hint: "c · pbcopy"},
		paletteCmd{id: "open-swu", section: paletteSecUtils, icon: ic.Apple, label: "Open macOS Software Update settings", hint: "System Settings"},
		paletteCmd{id: "open-pager", section: paletteSecUtils, icon: ic.Terminal, label: "Open full run log in $PAGER (less)", hint: "$PAGER"},
		paletteCmd{id: "help", section: paletteSecUtils, icon: ic.Palette, label: "Show keyboard shortcuts", hint: "? · help"},
		paletteCmd{id: "quit", section: paletteSecUtils, icon: ic.StatusFail, label: "Exit interactive report", hint: "q · quit"},
	)
}

func newPaletteInput(theme Theme) textinput.Model {
	ti := textinput.New()
	ti.Prompt = IconPrefix(theme.Icons.Palette, "") + " "
	if theme.IsASCII() {
		ti.Prompt = ": "
	}
	ti.Placeholder = "type command (e.g. autopilot, rollback, settings, doctor)…"
	ti.CharLimit = 64
	return ti
}

func (m ReportModel) filteredPaletteCmds() []paletteCmd {
	q := strings.ToLower(strings.TrimSpace(m.paletteIn.Value()))
	all := defaultPaletteCmds(m.theme.Icons, m.isDryRun(), m.actions.CanRelaunch)
	if q == "" {
		return all
	}
	// Secret arcade command stays hidden until discovered via 5x brand-icon click or typing arcade/game/easter/neon!
	if strings.Contains(q, "arcade") || strings.Contains(q, "game") || strings.Contains(q, "easter") || strings.Contains(q, "neon") || q == "egg" {
		all = append(all, paletteCmd{
			id:    "arcade",
			icon:  m.theme.Icons.Brand,
			label: "Launch NEON DAG // Secret Arcade",
			hint:  "5x click emblem",
		})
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

type paletteDisplayRow struct {
	text   string
	cmdIdx int // -1 for section headers or empty-state message
}

func paletteModalWidth(w int) int {
	if w >= 86 {
		return minInt(80, w-8)
	}
	return w
}

func paletteTopPad(cardH, bodyH int) int {
	if cardH >= bodyH {
		return 0
	}
	topPad := (bodyH - cardH) / 2
	if topPad > 4 {
		topPad = 3
	}
	return topPad
}

func (m ReportModel) paletteViewRows(bodyH int) int {
	return maxInt(4, bodyH-CardChromeRows(m.theme)-2)
}

func (m ReportModel) paletteDisplayRows(cmds []paletteCmd, iw int) ([]paletteDisplayRow, int) {
	ascii := m.theme.IsASCII()
	unfiltered := strings.TrimSpace(m.paletteIn.Value()) == ""
	if len(cmds) == 0 {
		return []paletteDisplayRow{{
			text:   m.theme.Dim.Render("  No matching commands. Press Esc to close."),
			cmdIdx: -1,
		}}, 0
	}
	var rows []paletteDisplayRow
	prevSec := ""
	curLine := 0
	for i, c := range cmds {
		if unfiltered && c.section != "" && c.section != prevSec {
			secLbl := strings.ToUpper(SanitizeText(c.section, ascii))
			rows = append(rows, paletteDisplayRow{
				text:   m.theme.LaneHdr.Render(secLbl),
				cmdIdx: -1,
			})
			prevSec = c.section
		}
		if i == m.paletteCur {
			curLine = len(rows)
		}
		sel := i == m.paletteCur
		lblSty := m.theme.Bold
		if !sel {
			lblSty = lipgloss.NewStyle()
		}
		prefix := ""
		if c.icon != "" {
			icSty := m.theme.Subtle
			if sel {
				icSty = m.theme.Cyan
			}
			prefix = icSty.Render(c.icon) + "  "
		}
		right := m.theme.Subtle.Render(SanitizeText(c.hint, ascii))
		if sel && m.theme.Mode == ModeColor {
			right = m.theme.RenderPill(c.hint, m.theme.KeyCapAccent)
		}
		leftMax := maxInt(14, iw-lipgloss.Width(right)-lipgloss.Width(prefix)-5)
		left := prefix + lblSty.Render(ClipRunes(SanitizeText(c.label, ascii), leftMax, ascii))
		var line string
		if sel {
			row := FitLineLeftRight(left, right, maxInt(14, iw-2))
			line = m.theme.RenderHighlightRow(iw, true, row)
		} else {
			line = "  " + FitLineLeftRight(left, right, maxInt(14, iw-2))
		}
		rows = append(rows, paletteDisplayRow{text: line, cmdIdx: i})
	}
	return rows, curLine
}

func (m ReportModel) paletteScrollForCursor(rows []paletteDisplayRow, curLine, viewRows int) int {
	scroll := keepCursorVisible(curLine, m.paletteScroll, maxInt(1, viewRows))
	if curLine > 0 && scroll == curLine && rows[curLine-1].cmdIdx < 0 {
		scroll = curLine - 1
	}
	return clampScroll(scroll, len(rows), viewRows)
}

func (m ReportModel) handlePaletteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	cmds := m.filteredPaletteCmds()
	bodyH := m.bodyHeight()
	viewRows := m.paletteViewRows(bodyH)
	iw := CardInnerWidth(paletteModalWidth(ShellWidth(m.width)), m.theme)
	syncPaletteScroll := func() {
		rows, curLine := m.paletteDisplayRows(cmds, iw)
		m.paletteScroll = m.paletteScrollForCursor(rows, curLine, viewRows)
	}
	switch msg.String() {
	case "esc", "ctrl+c":
		m.closeOverlay()
		m.paletteIn.SetValue("")
		return m, nil
	case "up", "ctrl+p":
		if m.paletteCur > 0 {
			m.paletteCur--
			syncPaletteScroll()
		}
		return m, nil
	case "down", "ctrl+n":
		if m.paletteCur < len(cmds)-1 {
			m.paletteCur++
			syncPaletteScroll()
		}
		return m, nil
	case "pgup":
		if len(cmds) > 0 {
			step := maxInt(1, viewRows-2)
			m.paletteCur = maxInt(0, m.paletteCur-step)
			syncPaletteScroll()
		}
		return m, nil
	case "pgdown":
		if len(cmds) > 0 {
			step := maxInt(1, viewRows-2)
			m.paletteCur = minInt(len(cmds)-1, m.paletteCur+step)
			syncPaletteScroll()
		}
		return m, nil
	case "enter":
		m.closeOverlay()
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
		m.paletteScroll = 0
		return m, cmd
	}
}

func (m ReportModel) executePaletteCmd(id string) (tea.Model, tea.Cmd) {
	switch id {
	case "tab-1":
		return m, m.switchTab(tabOverview)
	case "tab-2":
		return m, m.switchTab(tabChanges)
	case "tab-3":
		return m, m.switchTab(tabAttention)
	case "tab-4":
		return m, m.switchTab(tabSteps)
	case "tab-5":
		return m, m.switchTab(tabLogs)
	case "tab-6":
		return m, m.switchTab(tabApps)
	case "tab-7":
		return m, m.switchTab(tabHistory)
	case "run-update":
		if !m.actions.CanRelaunch {
			return m, nil
		}
		return m, m.requestRelaunch(RelaunchUpdate)
	case "run-check":
		if !m.actions.CanRelaunch {
			return m, nil
		}
		return m, m.requestRelaunch(RelaunchCheck)
	case "run-picker":
		if !m.actions.CanRelaunch {
			return m, nil
		}
		return m, m.requestRelaunch(RelaunchPicker)
	case "autopilot":
		m.openAutopilot()
		return m, nil
	case "rollback":
		m.openRollbackInspector("")
		return m, nil
	case "settings":
		m.openSettings()
		return m, nil
	case "arcade":
		return m, m.launchArcade()
	case "diff-runs":
		m.histDiffMode = true
		m.histDiff.Reset(m.histRuns, m.histCursor)
		m.histScroll = 0
		return m, m.switchTab(tabHistory)
	case "providers":
		if m.actions.LoadProviders == nil {
			return m, m.setToast("Run 'macup providers' from your shell for provider status", false)
		}
		m.providersOv = NewProvidersOverlay(nil, true, m.theme)
		m.setOverlay(overlayProviders)
		return m, LoadProvidersCmd(m.actions.LoadProviders)
	case "doctor":
		return m, m.openDoctor()
	case "rescan-apps":
		m.activeTab = tabApps
		return m, m.ensureAppsLoadedCmd(true)
	case "retry-all":
		return m, m.triggerRetryAllConfirm(true)
	case "copy-md":
		md := RenderReport(m.rec, ReportOptions{Mode: ModeMD, Full: true})
		return m, copyToClipboardCmd(md, "✔ Copied Markdown report to clipboard")
	case "open-swu":
		return m, m.openSoftwareUpdateCmd()
	case "open-pager":
		return m, m.openExternalPagerCmd()
	case "help":
		m.setOverlay(overlayHelp)
		m.helpScroll = 0
		return m, nil
	case "quit":
		m.quitting = true
		return m, tea.Quit
	}
	return m, nil
}

func (m ReportModel) renderPaletteOverlay(w, bodyH int) string {
	ic := m.theme.Icons
	cmds := m.filteredPaletteCmds()

	// Centered floating modal on standard/wide terminals (>=86 cols); full-width on narrow panes!
	mw := paletteModalWidth(w)
	iw := CardInnerWidth(mw, m.theme)
	viewRows := m.paletteViewRows(bodyH)
	rows, curLine := m.paletteDisplayRows(cmds, iw)
	scroll := m.paletteScrollForCursor(rows, curLine, viewRows)
	end := minInt(len(rows), scroll+viewRows)
	vis := rows[scroll:end]

	lines := make([]string, 0, 2+len(vis))
	lines = append(lines, m.paletteIn.View())
	lines = append(lines, RenderHairline(m.theme, iw))
	for _, r := range vis {
		lines = append(lines, r.text)
	}

	meta := pluralStr(len(cmds), "command", "commands")
	meta = prependScrollRange(meta, scroll, viewRows, len(rows), m.theme)
	card := RenderTitledCard(IconPrefix(ic.Palette, "Command Palette"), meta, lines, mw, 0, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)

	// Center horizontally and vertically cleanly inside bodyH!
	cardLines := strings.Split(card, "\n")
	padLeft := ""
	if mw < w {
		padLeft = strings.Repeat(" ", (w-mw)/2)
	}
	topPad := paletteTopPad(len(cardLines), bodyH)
	var out []string
	for i := 0; i < topPad; i++ {
		out = append(out, "")
	}
	for _, cl := range cardLines {
		if len(out) >= bodyH {
			break
		}
		out = append(out, padLeft+cl)
	}
	return padToHeight(strings.Join(out, "\n"), bodyH)
}

func (m ReportModel) doctorMaxScroll() int {
	if m.doctorLoading {
		return 0
	}
	mw := autopilotModalWidth(ShellWidth(m.width))
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	lines, _, _, _ := buildDoctorCardLines(m.doctorRep, mw, m.theme)
	return maxInt(0, len(lines)-viewH)
}

func (m ReportModel) renderDoctorOverlay(w, bodyH int) string {
	ic := m.theme.Icons
	mw := autopilotModalWidth(w)
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))
	var card string
	if m.doctorLoading {
		lines := []string{
			"",
			"  " + m.theme.Cyan.Render(SanitizeText("Running environment & shell diagnostics…", m.theme.IsASCII())),
		}
		card = RenderTitledCard(IconPrefix(ic.Shield, "macup doctor"), "scanning", lines, mw, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	} else {
		lines, meta, bdrSty, bdrCol := buildDoctorCardLines(m.doctorRep, mw, m.theme)
		scroll := clampScroll(m.docScroll, len(lines), viewH)
		vis := slicePlain(lines, scroll, viewH)
		meta = prependScrollRange(meta, scroll, viewH, len(lines), m.theme)
		title := IconPrefix(ic.Shield, "macup doctor — Environment & Shell Self-Check")
		card = RenderTitledCard(title, meta, vis, mw, viewH, bdrSty, bdrCol, m.theme)
	}
	if mw < w {
		pad := strings.Repeat(" ", (w-mw)/2)
		raw := strings.Split(card, "\n")
		for i := range raw {
			raw[i] = pad + raw[i]
		}
		card = strings.Join(raw, "\n")
	}
	return padToHeight(card, bodyH)
}
