package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

type engineEventMsg engine.Event
type RunReadyMsg struct{ Run *state.RunRecord }
type tickMsg time.Time

type filterMode int

const (
	filterAll filterMode = iota
	filterActiveChanged
	filterProblems
)

func (f filterMode) label() string {
	switch f {
	case filterActiveChanged:
		return "active/changed"
	case filterProblems:
		return "problems"
	default:
		return "all"
	}
}

type stepRowState struct {
	Index     int
	ID        string
	ShortName string
	Name      string
	Lane      state.Lane
	Status    state.Status
	Activity  string
	Summary   string
	Progress  *engine.Progress
	StartedAt time.Time
	Duration  int
	EstSec    int
	Changes   int
	Problems  []state.Problem
	LogLines  []string
}

type tuiPhase int

const (
	phaseLive tuiPhase = iota
	phaseReport
)

// TUIModel is the unified two-phase Bubble Tea application:
// Phase 1 (Live DAG Dashboard) -> seamlessly transitions in-place to
// Phase 2 (Interactive 7-Tab Report Card) inside one alt-screen session!
type TUIModel struct {
	phase    tuiPhase
	theme    Theme
	spinner  spinner.Model
	events   <-chan engine.Event
	readyCh  <-chan *state.RunRecord
	cancel   context.CancelFunc
	runStart time.Time
	host     string
	macos    string
	logShort string
	dryRun   bool
	parallel bool
	estTotal int
	actions  ReportActions

	rows       []*stepRowState
	rowByID    map[string]*stepRowState
	cursor     int
	expanded   map[string]bool
	fullLog    bool
	logScroll  int
	filter     filterMode
	autoExit   bool
	finalizing bool

	width      int
	height     int
	done       bool
	cancelling bool
	runRec     *state.RunRecord
	report     ReportModel
	quitting   bool
}

type TUIConfig struct {
	Theme    Theme
	Steps    []*engine.Step
	Selected map[string]bool
	Est      map[string]int
	EstTotal int
	Events   <-chan engine.Event
	ReadyCh  <-chan *state.RunRecord
	Cancel   context.CancelFunc
	RunStart time.Time
	Host     string
	MacOS    string
	LogShort string
	DryRun   bool
	Parallel bool
	AutoExit bool
	Actions  ReportActions
}

func NewTUIModel(cfg TUIConfig) TUIModel {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	if cfg.Theme.Mode == ModeColor {
		sp.Style = cfg.Theme.CyanBold
	}

	rows := make([]*stepRowState, 0, len(cfg.Steps))
	byID := make(map[string]*stepRowState, len(cfg.Steps))
	for i, st := range cfg.Steps {
		status := state.StatusPending
		summary := ""
		if cfg.Selected != nil && !cfg.Selected[st.ID] {
			status = state.StatusSkip
			summary = "not selected"
		}
		r := &stepRowState{
			Index:     i + 1,
			ID:        st.ID,
			ShortName: st.ShortName,
			Name:      st.Name,
			Lane:      st.Lane,
			Status:    status,
			Summary:   summary,
			EstSec:    cfg.Est[st.ID],
		}
		rows = append(rows, r)
		byID[st.ID] = r
	}

	return TUIModel{
		phase:    phaseLive,
		theme:    cfg.Theme,
		spinner:  sp,
		events:   cfg.Events,
		readyCh:  cfg.ReadyCh,
		cancel:   cfg.Cancel,
		runStart: cfg.RunStart,
		host:     cfg.Host,
		macos:    cfg.MacOS,
		logShort: cfg.LogShort,
		dryRun:   cfg.DryRun,
		parallel: cfg.Parallel,
		estTotal: cfg.EstTotal,
		actions:  cfg.Actions,
		rows:     rows,
		rowByID:  byID,
		expanded: make(map[string]bool),
		autoExit: cfg.AutoExit,
		width:    100,
		height:   36,
	}
}

func waitEvent(ch <-chan engine.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return engineEventMsg(ev)
	}
}

func waitReady(ch <-chan *state.RunRecord) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		rec, ok := <-ch
		if !ok || rec == nil {
			return nil
		}
		return RunReadyMsg{Run: rec}
	}
}

func tickEvery() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m TUIModel) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, waitEvent(m.events), waitReady(m.readyCh), tickEvery())
}

func (m TUIModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Delegate everything once transitioned into the Interactive Report phase!
	if m.phase == phaseReport {
		if ws, ok := msg.(tea.WindowSizeMsg); ok {
			m.width = ws.Width
			m.height = ws.Height
		}
		rm, cmd := m.report.Update(msg)
		m.report = rm.(ReportModel)
		m.runRec = m.report.Record()
		if m.report.quitting {
			m.quitting = true
		}
		return m, cmd
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case tickMsg:
		if m.done && !m.finalizing {
			return m, nil
		}
		return m, tickEvery()

	case RunReadyMsg:
		m.done = true
		m.finalizing = false
		m.cancelling = false
		m.runRec = msg.Run
		// Preserve live in-memory LogLines on the finalized record for instant Tab 5 inspection.
		for i := range m.runRec.Steps {
			if r := m.rowByID[m.runRec.Steps[i].ID]; r != nil && len(m.runRec.Steps[i].LogLines) == 0 {
				m.runRec.Steps[i].LogLines = r.LogLines
			}
		}
		EmitOSCProgress(os.Stdout, 0, 0)
		if m.autoExit || (m.runRec != nil && m.runRec.Result == "interrupted") {
			m.quitting = true
			return m, tea.Quit
		}
		// Seamless in-place transition to the 7-Tab Interactive Report Card!
		m.report = NewReportModel(m.runRec, m.theme, m.width, m.height, m.actions)
		m.phase = phaseReport
		return m, m.report.Init()

	case engineEventMsg:
		ev := engine.Event(msg)
		switch ev.Kind {
		case engine.EventStepStart:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Status = state.StatusRunning
				r.StartedAt = time.Now()
				r.Activity = "starting…"
			}
		case engine.EventStepActivity:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Activity = ev.Activity
			}
		case engine.EventStepProgress:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Progress = ev.Progress
			}
		case engine.EventStepLog:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.LogLines = append(r.LogLines, ev.LogLine)
				if len(r.LogLines) > 300 {
					r.LogLines = r.LogLines[len(r.LogLines)-300:]
				}
			}
		case engine.EventStepDone:
			if r := m.rowByID[ev.StepID]; r != nil && ev.Record != nil {
				r.Status = ev.Record.Status
				r.Summary = ev.Record.Summary
				r.Duration = ev.Record.DurationSec
				r.Changes = len(ev.Record.Changes)
				r.Problems = ev.Record.Problems
				r.Progress = nil
			}
			doneN, selN := m.counts()
			if selN > 0 {
				EmitOSCProgress(os.Stdout, 1, doneN*100/selN)
			}
		case engine.EventRunDone:
			m.done = true
			m.runRec = ev.Run
			if m.readyCh != nil {
				m.finalizing = true
				return m, nil
			}
			EmitOSCProgress(os.Stdout, 0, 0)
			if m.autoExit || (ev.Run != nil && ev.Run.Result == "interrupted") {
				m.quitting = true
				return m, tea.Quit
			}
			m.report = NewReportModel(m.runRec, m.theme, m.width, m.height, m.actions)
			m.phase = phaseReport
			return m, m.report.Init()
		}
		return m, waitEvent(m.events)

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			if !m.done && !m.cancelling && m.cancel != nil {
				m.cancelling = true
				m.cancel()
				return m, nil
			}
			m.quitting = true
			EmitOSCProgress(os.Stdout, 0, 0)
			return m, tea.Quit
		case "q":
			if m.fullLog {
				m.fullLog = false
				return m, nil
			}
			if !m.done && !m.cancelling && m.cancel != nil {
				m.cancelling = true
				m.cancel()
				return m, nil
			}
			m.quitting = true
			EmitOSCProgress(os.Stdout, 0, 0)
			return m, tea.Quit
		case "up", "k":
			if m.fullLog {
				if m.logScroll > 0 {
					m.logScroll--
				}
			} else if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.fullLog {
				m.logScroll++
			} else {
				vis := m.visibleRows()
				if m.cursor < len(vis)-1 {
					m.cursor++
				}
			}
		case "enter", " ":
			vis := m.visibleRows()
			if m.cursor >= 0 && m.cursor < len(vis) {
				id := vis[m.cursor].ID
				m.expanded[id] = !m.expanded[id]
			}
		case "l":
			m.fullLog = !m.fullLog
			m.logScroll = 0
		case "f":
			m.filter = (m.filter + 1) % 3
			m.cursor = 0
		case "p":
			m.autoExit = !m.autoExit
		}
	}
	return m, nil
}

func (m TUIModel) visibleRows() []*stepRowState {
	var out []*stepRowState
	for _, r := range m.rows {
		switch m.filter {
		case filterActiveChanged:
			if r.Status != state.StatusRunning && r.Changes == 0 && len(r.Problems) == 0 {
				continue
			}
		case filterProblems:
			if len(r.Problems) == 0 && r.Status != state.StatusWarn && r.Status != state.StatusFail {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (m TUIModel) counts() (doneN, selN int) {
	for _, r := range m.rows {
		if r.Status == state.StatusSkip && r.Summary == "not selected" {
			continue
		}
		selN++
		if r.Status.Done() {
			doneN++
		}
	}
	return doneN, selN
}

func (m TUIModel) runningCount() int {
	n := 0
	for _, r := range m.rows {
		if r.Status == state.StatusRunning {
			n++
		}
	}
	return n
}

func (m TUIModel) View() string {
	if m.quitting {
		return ""
	}
	if m.phase == phaseReport {
		return m.report.View()
	}

	w := ShellWidth(m.width)
	innerW := w - 4

	var b strings.Builder

	doneN, selN := m.counts()
	runningN := m.runningCount()
	elapsed := int(time.Since(m.runStart).Seconds())
	if m.done && m.runRec != nil {
		elapsed = m.runRec.DurationSec
	}

	var metaParts []string
	metaParts = append(metaParts, m.runStart.Format("Mon 02 Jan 15:04"))
	if m.host != "" && w >= 90 {
		metaParts = append(metaParts, m.host)
	}
	if m.macos != "" {
		metaParts = append(metaParts, "macOS "+m.macos)
	}

	var statusPill string
	var statusStyle lipgloss.Style
	switch {
	case m.cancelling:
		statusPill, statusStyle = "STOPPING…", m.theme.PillWarn
	case m.finalizing:
		statusPill, statusStyle = m.spinner.View()+" FINALIZING…", m.theme.TabActive
	case runningN > 1:
		statusPill, statusStyle = fmt.Sprintf("∥ %d PARALLEL", runningN), m.theme.PillPar
	case runningN == 1:
		statusPill, statusStyle = "● 1 RUNNING", m.theme.TabActive
	case m.done:
		statusPill, statusStyle = "✔ FINISHED", m.theme.PillOK
	default:
		statusPill, statusStyle = "STARTING…", m.theme.TabActive
	}
	extra := ""
	if m.dryRun {
		extra = m.theme.RenderPill("DRY RUN", m.theme.PillDryTag)
	}

	b.WriteString(RenderShellMasthead(m.theme, config.Version, statusPill, statusStyle, extra, strings.Join(metaParts, " · "), w))
	b.WriteString("\n")

	// Full-width Progress Rail right beneath Masthead (matches Report's Tab Rail height!)
	etaStr := ""
	if !m.done && m.estTotal > 0 {
		rem := m.estTotal - elapsed
		if rem > 5 {
			etaStr = " · " + FormatEst(rem) + " left"
		}
	}
	logDisplay := leftClipPath(m.logShort, maxInt(20, w/3), m.theme.IsASCII())
	rightProg := fmt.Sprintf("%s  %s",
		m.theme.Bold.Render(fmt.Sprintf("%d/%d", doneN, selN)),
		m.theme.Dim.Render(SanitizeText(fmt.Sprintf("· %s elapsed%s · log %s", FormatDur(elapsed), etaStr, logDisplay), m.theme.IsASCII())),
	)
	barW := w - lipgloss.Width(rightProg) - 3
	if barW < 12 {
		barW = 12
	}
	bar := RenderProgressBar(doneN, selN, barW, m.theme)
	b.WriteString(FitLineLeftRight(bar, rightProg, w))
	b.WriteString("\n")
	b.WriteString(RenderRule(m.theme, w))
	b.WriteString("\n")

	// Exact body height so the DAG card expands smoothly and footer pins to the bottom row!
	bodyH := m.height - 6
	if bodyH < 8 {
		bodyH = 8
	}
	cardInnerH := bodyH - 2
	if cardInnerH < 5 {
		cardInnerH = 5
	}

	vis := m.visibleRows()
	if m.fullLog && len(vis) > 0 {
		idx := m.cursor
		if idx >= len(vis) {
			idx = len(vis) - 1
		}
		r := vis[idx]
		lines := r.LogLines
		start := m.logScroll
		if start > len(lines)-cardInnerH {
			start = len(lines) - cardInnerH
		}
		if start < 0 {
			start = 0
		}
		end := start + cardInnerH
		if end > len(lines) {
			end = len(lines)
		}
		logView := make([]string, 0, cardInnerH)
		for _, ln := range lines[start:end] {
			logView = append(logView, m.theme.Dim.Render(ClipRunes(SanitizeText(ln, m.theme.IsASCII()), innerW, m.theme.IsASCII())))
		}
		if len(logView) == 0 {
			logView = append(logView, m.theme.Dim.Render("(no log output yet)"))
		}
		title := fmt.Sprintf("Live Logs: [%02d] %s", r.Index, r.Name)
		meta := fmt.Sprintf("%d lines · press l or q to return", len(lines))
		b.WriteString(RenderTitledCard(title, meta, logView, w, cardInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme))
		b.WriteString("\n" + m.footerBar(w))
		return ShellMargin(b.String(), m.width)
	}

	type renderedLine struct {
		text      string
		rowCursor int
	}
	var body []renderedLine
	var lastLane state.Lane

	nameW := 20
	if w >= 130 {
		nameW = 22
	}
	timeW := 11
	detW := innerW - 2 - 2 - 3 - nameW - 2 - timeW - 2
	if detW < 16 {
		detW = 16
	}

	for idx, r := range vis {
		if r.Lane != lastLane {
			lastLane = r.Lane
			body = append(body, renderedLine{
				text:      m.theme.LaneHdr.Render(r.Lane.Title()),
				rowCursor: -1,
			})
		}

		curMark := "  "
		if idx == m.cursor {
			curMark = m.theme.CyanBold.Render("▸ ")
			if m.theme.IsASCII() {
				curMark = "> "
			}
		}

		var glyph string
		if r.Status == state.StatusRunning {
			glyph = m.spinner.View()
		} else {
			g, gStyle := m.theme.StatusGlyph(r.Status)
			glyph = gStyle.Render(g)
		}

		nn := m.theme.Dim.Render(fmt.Sprintf("%02d", r.Index))
		nmStyle := m.theme.Bold
		if r.Status == state.StatusPending || r.Status == state.StatusSkip {
			nmStyle = m.theme.Dim
		}
		nm := nmStyle.Render(PadRightRunes(r.ShortName, nameW, m.theme.IsASCII()))

		detRaw := r.Summary
		detStyle := lipgloss.NewStyle()
		switch r.Status {
		case state.StatusRunning:
			detRaw = r.Activity
			if detRaw == "" {
				detRaw = "working…"
			}
			detStyle = m.theme.Dim
		case state.StatusWarn:
			detStyle = m.theme.Yellow
		case state.StatusFail:
			detStyle = m.theme.Red
		case state.StatusSkip, state.StatusPending:
			detStyle = m.theme.Dim
		}
		detClipped := PadRightRunes(SanitizeText(detRaw, m.theme.IsASCII()), detW, m.theme.IsASCII())
		det := ColorizeArrows(detClipped, m.theme, detStyle)

		var ts string
		tsStyle := m.theme.Dim
		switch r.Status {
		case state.StatusRunning:
			el := int(time.Since(r.StartedAt).Seconds())
			ts = FormatDur(el)
			if r.EstSec > 0 {
				ts += "/" + FormatEst(r.EstSec)
				if el > r.EstSec {
					tsStyle = m.theme.Yellow
				}
			}
		case state.StatusOK, state.StatusWarn, state.StatusFail:
			ts = FormatDur(r.Duration)
		case state.StatusPending:
			if r.EstSec > 0 {
				ts = FormatEst(r.EstSec)
			}
		}
		tsCell := tsStyle.Render(fmt.Sprintf("%*s", timeW, ts))

		line := fmt.Sprintf("%s%s %s %s %s %s", curMark, glyph, nn, nm, det, tsCell)
		if idx == m.cursor && m.theme.Mode == ModeColor {
			line = m.theme.Selected.Render(PadRightStyled(line, innerW))
		}
		body = append(body, renderedLine{text: line, rowCursor: idx})

		if r.Status == state.StatusRunning && r.Progress != nil && r.Progress.Total > 0 {
			p := r.Progress
			pBarW := 22
			if w >= 120 {
				pBarW = 30
			}
			subBar := RenderProgressBar(p.Current, p.Total, pBarW, m.theme)
			actStr := strings.Join(p.Active, ", ")
			subTxt := fmt.Sprintf("       %s %s %d/%d  %s",
				m.theme.Cyan.Render(p.Label), subBar, p.Current, p.Total,
				m.theme.Dim.Render(ClipRunes(actStr, maxInt(16, innerW-pBarW-26), m.theme.IsASCII())),
			)
			body = append(body, renderedLine{text: subTxt, rowCursor: -1})
		}

		if m.expanded[r.ID] {
			logs := r.LogLines
			if len(logs) == 0 {
				body = append(body, renderedLine{text: "       " + m.theme.Dim.Render("(no output yet)"), rowCursor: -1})
			} else {
				tailN := 6
				start := len(logs) - tailN
				if start < 0 {
					start = 0
				}
				var drawerLines []string
				for _, ln := range logs[start:] {
					drawerLines = append(drawerLines, m.theme.Dim.Render(ClipRunes(SanitizeText(ln, m.theme.IsASCII()), innerW-12, m.theme.IsASCII())))
				}
				renderedDrawer := m.theme.DrawerBox.Render(strings.Join(drawerLines, "\n"))
				for _, dl := range strings.Split(renderedDrawer, "\n") {
					body = append(body, renderedLine{text: "     " + dl, rowCursor: -1})
				}
			}
		}
	}

	cursorLine := 0
	for i, rl := range body {
		if rl.rowCursor == m.cursor {
			cursorLine = i
			break
		}
	}
	start := 0
	if len(body) > cardInnerH {
		if cursorLine >= cardInnerH-2 {
			start = cursorLine - cardInnerH + 3
		}
		if start+cardInnerH > len(body) {
			start = len(body) - cardInnerH
		}
		if start < 0 {
			start = 0
		}
	}
	end := start + cardInnerH
	if end > len(body) {
		end = len(body)
	}
	cardLines := make([]string, 0, cardInnerH)
	for _, rl := range body[start:end] {
		cardLines = append(cardLines, rl.text)
	}

	cardMeta := fmt.Sprintf("filter:%s · Enter toggles live log drawer", m.filter.label())
	if len(body) > cardInnerH {
		cardMeta = fmt.Sprintf("%d-%d/%d rows · filter:%s", start+1, end, len(body), m.filter.label())
	}
	b.WriteString(RenderTitledCard("DAG Execution", cardMeta, cardLines, w, cardInnerH, m.theme.Border, m.theme.BorderFg, m.theme))
	b.WriteString("\n" + m.footerBar(w))
	return ShellMargin(b.String(), m.width)
}

func (m TUIModel) footerBar(w int) string {
	if m.cancelling {
		return RenderShellFooter(m.theme, m.theme.Yellow.Render("Stopping running steps cleanly and saving finished results…"), "", w)
	}
	if m.finalizing {
		return RenderShellFooter(m.theme, m.theme.Cyan.Render("Finalizing snapshot & preparing interactive report…"), "", w)
	}
	exitTxt := "report"
	if m.autoExit {
		exitTxt = "auto-exit"
	}
	keys := fmt.Sprintf("↑/↓ select · Enter logs · l full-log · f filter[%s] · p on-finish[%s] · q cancel", m.filter.label(), exitTxt)
	right := m.theme.Subtle.Render(fmt.Sprintf("%d×%d", m.width, m.height))
	left := m.theme.Subtle.Render(ClipRunes(SanitizeText(keys, m.theme.IsASCII()), maxInt(20, w-lipgloss.Width(right)-2), m.theme.IsASCII()))
	return RenderShellFooter(m.theme, left, right, w)
}

func (m TUIModel) Result() *state.RunRecord { return m.runRec }
func (m TUIModel) OpenedReport() bool       { return m.phase == phaseReport }
