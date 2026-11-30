package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	Index       int
	ID          string
	ShortName   string
	Name        string
	Lane        state.Lane
	Status      state.Status
	Activity    string
	Summary     string
	Progress    *engine.Progress
	ActiveSince map[string]time.Time
	activeLabel string
	StartedAt   time.Time
	Duration    int
	EstSec      int
	Changes     int
	Problems    []state.Problem
	LogLines    []string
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

	rows            []*stepRowState
	rowByID         map[string]*stepRowState
	cursor          int
	dagScroll       int
	userMovedCursor bool
	expanded        map[string]bool
	fullLog         bool
	logScroll       int
	logFollow       bool
	confirmCancel   bool
	filter          filterMode
	autoExit        bool
	finalizing      bool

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
		phase:     phaseLive,
		theme:     cfg.Theme,
		spinner:   sp,
		events:    cfg.Events,
		readyCh:   cfg.ReadyCh,
		cancel:    cfg.Cancel,
		runStart:  cfg.RunStart,
		host:      cfg.Host,
		macos:     cfg.MacOS,
		logShort:  cfg.LogShort,
		dryRun:    cfg.DryRun,
		parallel:  cfg.Parallel,
		estTotal:  cfg.EstTotal,
		actions:   cfg.Actions,
		rows:      rows,
		rowByID:   byID,
		expanded:  make(map[string]bool),
		logFollow: true,
		autoExit:  cfg.AutoExit,
		width:     100,
		height:    36,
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

func (m *TUIModel) clampCursor() {
	vis := m.visibleRows()
	if len(vis) == 0 {
		m.cursor = 0
		return
	}
	if m.cursor >= len(vis) {
		m.cursor = len(vis) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m TUIModel) cardInnerHeight() int {
	// 3 top rows + 1 top breathing + 1 bottom breathing + 2 footer + 1 alt-screen buffer = 8.
	bodyH := m.height - 8
	if bodyH < 8 {
		bodyH = 8
	}
	h := bodyH - CardChromeRows(m.theme)
	if h < 5 {
		h = 5
	}
	return h
}

func (m TUIModel) focusedLogMaxScroll() int {
	vis := m.visibleRows()
	if len(vis) == 0 {
		return 0
	}
	idx := m.cursor
	if idx >= len(vis) {
		idx = len(vis) - 1
	}
	maxOff := len(vis[idx].LogLines) - m.cardInnerHeight()
	if maxOff < 0 {
		return 0
	}
	return maxOff
}

func (m TUIModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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

	case tea.MouseMsg:
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelUp {
			return m.Update(tea.KeyMsg{Type: tea.KeyUp})
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelDown {
			return m.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft && !m.fullLog && !m.confirmCancel {
			if idx, splitWide, ok := m.dagRowAtPoint(msg.X, msg.Y); ok {
				wasCur := m.cursor == idx
				m.cursor = idx
				m.userMovedCursor = true
				m.logScroll = 0
				m.logFollow = true
				if wasCur && !splitWide {
					vis := m.visibleRows()
					if idx >= 0 && idx < len(vis) {
						id := vis[idx].ID
						m.expanded[id] = !m.expanded[id]
					}
				}
			}
		}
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
		m.confirmCancel = false
		m.runRec = msg.Run
		for i := range m.runRec.Steps {
			if r := m.rowByID[m.runRec.Steps[i].ID]; r != nil && len(m.runRec.Steps[i].LogLines) == 0 {
				m.runRec.Steps[i].LogLines = r.LogLines
			}
		}
		if m.theme.Mode == ModeColor {
			EmitOSCProgress(os.Stdout, 0, 0)
		}
		if m.autoExit || (m.runRec != nil && m.runRec.Result == "interrupted") {
			m.quitting = true
			return m, tea.Quit
		}
		m.report = NewReportModel(m.runRec, m.theme, m.width, m.height, m.actions)
		// If the user was inspecting a step's full logs when the run finished, preserve context!
		if m.fullLog {
			vis := m.visibleRows()
			if m.cursor >= 0 && m.cursor < len(vis) {
				m.report.jumpToStepLogs(vis[m.cursor].ID)
			}
		}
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
				r.Progress = nil
				r.ActiveSince = nil
				r.activeLabel = ""
			}
			m.clampCursor()
		case engine.EventStepActivity:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Activity = ev.Activity
			}
		case engine.EventStepProgress:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Progress = ev.Progress
				if ev.Progress == nil || len(ev.Progress.Active) == 0 {
					r.ActiveSince = nil
					r.activeLabel = ""
				} else {
					if r.activeLabel != ev.Progress.Label {
						r.ActiveSince = nil
						r.activeLabel = ev.Progress.Label
					}
					now := time.Now()
					next := make(map[string]time.Time, len(ev.Progress.Active))
					for _, name := range ev.Progress.Active {
						if ts, ok := r.ActiveSince[name]; ok {
							next[name] = ts
						} else {
							next[name] = now
						}
					}
					r.ActiveSince = next
				}
			}
		case engine.EventStepLog:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.LogLines = append(r.LogLines, ev.LogLine)
				if len(r.LogLines) > 400 {
					r.LogLines = r.LogLines[len(r.LogLines)-400:]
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
				r.ActiveSince = nil
			}
			m.clampCursor()
			doneN, selN := m.counts()
			if selN > 0 && m.theme.Mode == ModeColor {
				EmitOSCProgress(os.Stdout, 1, doneN*100/selN)
			}
		case engine.EventRunDone:
			m.done = true
			m.runRec = ev.Run
			if m.readyCh != nil {
				m.finalizing = true
				return m, nil
			}
			if m.theme.Mode == ModeColor {
				EmitOSCProgress(os.Stdout, 0, 0)
			}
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
		key := msg.String()

		// Inline cancel confirmation gate (prevents accidental double-'q' abort from full-log!).
		if m.confirmCancel {
			switch key {
			case "y", "Y", "enter", "ctrl+c":
				m.confirmCancel = false
				if !m.done && !m.cancelling && m.cancel != nil {
					m.cancelling = true
					m.cancel()
					return m, nil
				}
				m.quitting = true
				if m.theme.Mode == ModeColor {
					EmitOSCProgress(os.Stdout, 0, 0)
				}
				return m, tea.Quit
			case "n", "N", "esc":
				m.confirmCancel = false
				return m, nil
			}
			return m, nil
		}

		switch key {
		case "ctrl+c":
			if !m.done && !m.cancelling && m.cancel != nil {
				m.cancelling = true
				m.cancel()
				return m, nil
			}
			m.quitting = true
			if m.theme.Mode == ModeColor {
				EmitOSCProgress(os.Stdout, 0, 0)
			}
			return m, tea.Quit
		case "esc":
			if m.fullLog {
				m.fullLog = false
			}
			return m, nil
		case "q":
			if m.fullLog {
				m.fullLog = false
				return m, nil
			}
			if !m.done && !m.cancelling && m.cancel != nil {
				m.confirmCancel = true
				return m, nil
			}
			m.quitting = true
			if m.theme.Mode == ModeColor {
				EmitOSCProgress(os.Stdout, 0, 0)
			}
			return m, tea.Quit
		case "up", "k":
			if m.fullLog {
				if m.logFollow {
					m.logScroll = m.focusedLogMaxScroll()
					m.logFollow = false
				}
				if m.logScroll > 0 {
					m.logScroll--
				}
			} else if m.cursor > 0 {
				m.cursor--
				m.userMovedCursor = true
			}
		case "down", "j":
			if m.fullLog {
				maxOff := m.focusedLogMaxScroll()
				if m.logScroll < maxOff {
					m.logScroll++
				}
				if m.logScroll >= maxOff {
					m.logFollow = true
				}
			} else {
				vis := m.visibleRows()
				if m.cursor < len(vis)-1 {
					m.cursor++
					m.userMovedCursor = true
				}
			}
		case "pgup", "ctrl+u":
			if m.fullLog {
				if m.logFollow {
					m.logScroll = m.focusedLogMaxScroll()
					m.logFollow = false
				}
				m.logScroll = maxInt(0, m.logScroll-10)
			} else if m.cursor > 0 {
				m.cursor = maxInt(0, m.cursor-8)
				m.userMovedCursor = true
			}
		case "pgdown", "ctrl+d":
			if m.fullLog {
				maxOff := m.focusedLogMaxScroll()
				m.logScroll = minInt(maxOff, m.logScroll+10)
				if m.logScroll >= maxOff {
					m.logFollow = true
				}
			} else {
				vis := m.visibleRows()
				if len(vis) > 0 {
					m.cursor = minInt(len(vis)-1, m.cursor+8)
					m.userMovedCursor = true
				}
			}
		case "g", "home":
			if m.fullLog {
				m.logScroll = 0
				m.logFollow = false
			} else {
				m.cursor = 0
				m.userMovedCursor = true
			}
		case "G", "end":
			if m.fullLog {
				m.logScroll = m.focusedLogMaxScroll()
				m.logFollow = true
			} else {
				vis := m.visibleRows()
				if len(vis) > 0 {
					m.cursor = len(vis) - 1
					m.userMovedCursor = true
				}
			}
		case "enter", " ":
			if m.fullLog {
				return m, nil
			}
			vis := m.visibleRows()
			if m.cursor >= 0 && m.cursor < len(vis) {
				id := vis[m.cursor].ID
				m.expanded[id] = !m.expanded[id]
				m.userMovedCursor = true
			}
		case "l":
			m.fullLog = !m.fullLog
			if m.fullLog {
				m.logFollow = true
				m.logScroll = m.focusedLogMaxScroll()
			}
		case "f":
			m.filter = (m.filter + 1) % 3
			m.cursor = 0
			m.dagScroll = 0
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

func (m TUIModel) liveTallies() (changesN, warnN, failN int) {
	for _, r := range m.rows {
		changesN += r.Changes
		if r.Status == state.StatusWarn {
			warnN++
		} else if r.Status == state.StatusFail {
			failN++
		}
	}
	return changesN, warnN, failN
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

	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	w := ShellWidth(m.width)

	var b strings.Builder

	doneN, selN := m.counts()
	runningN := m.runningCount()
	chgN, warnN, failN := m.liveTallies()
	elapsed := int(time.Since(m.runStart).Seconds())
	if m.done && m.runRec != nil {
		elapsed = m.runRec.DurationSec
	}

	var metaParts []string
	metaParts = append(metaParts, m.runStart.Format("Mon 02 Jan 15:04"))
	if m.host != "" && w >= BPStandard {
		metaParts = append(metaParts, m.host)
	}
	if m.macos != "" {
		metaParts = append(metaParts, IconPrefix(ic.Apple, "macOS "+m.macos))
	}

	var statusPill string
	var statusStyle lipgloss.Style
	switch {
	case m.cancelling:
		statusPill, statusStyle = "STOPPING…", m.theme.PillWarn
	case m.finalizing:
		statusPill, statusStyle = m.spinner.View()+" FINALIZING…", m.theme.PillInfo
	case runningN > 1:
		statusPill, statusStyle = fmt.Sprintf("%s %d PARALLEL", ic.StatusParallel, runningN), m.theme.PillPar
	case runningN == 1:
		statusPill, statusStyle = IconPrefix(ic.StatusRunning, "1 RUNNING"), m.theme.PillInfo
	case m.done:
		statusPill, statusStyle = IconPrefix(ic.StatusOK, "FINISHED"), m.theme.PillOK
	default:
		statusPill, statusStyle = "STARTING…", m.theme.PillInfo
	}
	extra := ""
	if m.dryRun {
		extra = m.theme.RenderPill("DRY RUN", m.theme.PillDryTag)
	}

	b.WriteString(RenderShellMasthead(m.theme, config.Version, statusPill, statusStyle, extra, strings.Join(metaParts, " · "), w))
	b.WriteString("\n")

	// Full-width Progress Rail with soft signal pills + continuous baseline rail + breathing gap!
	etaStr := ""
	if !m.done && m.estTotal > 0 {
		rem := m.estTotal - elapsed
		if rem > 5 {
			etaStr = " · " + FormatEst(rem) + " left"
		}
	}
	var tallyParts []string
	if chgN > 0 {
		if m.theme.Mode == ModeColor {
			tallyParts = append(tallyParts, m.theme.RenderPill(fmt.Sprintf("%d upd", chgN), m.theme.PillSoftOK))
		} else {
			tallyParts = append(tallyParts, fmt.Sprintf("%d upd", chgN))
		}
	}
	if warnN > 0 {
		if m.theme.Mode == ModeColor {
			tallyParts = append(tallyParts, m.theme.RenderPill(fmt.Sprintf("%d warn", warnN), m.theme.PillSoftWarn))
		} else {
			tallyParts = append(tallyParts, fmt.Sprintf("%d warn", warnN))
		}
	}
	if failN > 0 {
		if m.theme.Mode == ModeColor {
			tallyParts = append(tallyParts, m.theme.RenderPill(fmt.Sprintf("%d fail", failN), m.theme.PillSoftDanger))
		} else {
			tallyParts = append(tallyParts, fmt.Sprintf("%d fail", failN))
		}
	}
	tallyStr := ""
	if len(tallyParts) > 0 {
		tallyStr = "  " + strings.Join(tallyParts, " ")
	}
	logSuffix := ""
	if w >= 122 && m.logShort != "" {
		logDisplay := leftClipPath(m.logShort, maxInt(18, w/4), ascii)
		logSuffix = " · log " + logDisplay
	}
	pct := 0
	if selN > 0 {
		pct = doneN * 100 / selN
	}
	buildRightProg := func(withLog, withETA, withTally bool) string {
		tStr := ""
		if withTally {
			tStr = tallyStr
		}
		eStr := ""
		if withETA {
			eStr = etaStr
		}
		lStr := ""
		if withLog {
			lStr = logSuffix
		}
		return m.theme.Bold.Render(fmt.Sprintf("%d%%", pct)) + "  " +
			m.theme.Dim.Render(fmt.Sprintf("%d/%d", doneN, selN)) +
			tStr + "  " +
			m.theme.Dim.Render(SanitizeText(fmt.Sprintf("%s%s%s", FormatDur(elapsed), eStr, lStr), ascii))
	}
	// Progressively drop optional right-side metadata on narrow (<80 col) panes so progress bar NEVER wraps!
	rightProg := buildRightProg(true, true, true)
	if w-lipgloss.Width(rightProg)-3 < 14 {
		rightProg = buildRightProg(false, true, true)
	}
	if w-lipgloss.Width(rightProg)-3 < 14 {
		rightProg = buildRightProg(false, false, true)
	}
	if w-lipgloss.Width(rightProg)-3 < 10 {
		rightProg = buildRightProg(false, false, false)
	}
	barW := w - lipgloss.Width(rightProg) - 3
	if barW < 8 {
		barW = 8
		rightProg = TruncateStyled(rightProg, maxInt(10, w-barW-2), ascii)
	}
	bar := RenderProgressBar(doneN, selN, barW, m.theme)
	b.WriteString(FitLineLeftRight(bar, rightProg, w))
	b.WriteString("\n" + RenderRule(m.theme, w) + "\n\n")

	cardInnerH := m.cardInnerHeight()

	vis := m.visibleRows()
	curIdx := m.cursor
	if curIdx >= len(vis) && len(vis) > 0 {
		curIdx = len(vis) - 1
	}

	// Full-screen tail-following Live Logs viewer (`l`).
	if m.fullLog && len(vis) > 0 {
		r := vis[curIdx]
		lines := r.LogLines
		maxOff := maxInt(0, len(lines)-cardInnerH)
		start := m.logScroll
		if m.logFollow {
			start = maxOff
		}
		if start > maxOff {
			start = maxOff
		}
		if start < 0 {
			start = 0
		}
		end := minInt(len(lines), start+cardInnerH)
		innerW := CardInnerWidth(w, m.theme)
		logView := make([]string, 0, cardInnerH)
		for _, ln := range lines[start:end] {
			logView = append(logView, ColorizeLogLine(ln, innerW, "", m.theme))
		}
		if len(logView) == 0 {
			logView = append(logView, m.theme.Dim.Render("(waiting for log output…)"))
		}
		followMeta := m.theme.RenderPill("FOLLOW", m.theme.PillSoftOK)
		if !m.logFollow {
			followMeta = m.theme.RenderPill("PAUSED · G follow", m.theme.PillSoftWarn)
		}
		title := IconPrefix(ic.Step(r.ID, r.Lane), fmt.Sprintf("Live Logs: %s", r.Name))
		meta := fmt.Sprintf("%d lines", len(lines))
		if m.theme.Mode == ModeColor {
			meta = followMeta + "  " + m.theme.Dim.Render(meta)
		} else {
			meta = fmt.Sprintf("%d lines · %s", len(lines), SanitizeText(followMeta, ascii))
		}
		b.WriteString(RenderTitledCard(title, meta, logView, w, cardInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme))
		b.WriteString("\n\n" + m.footerBar(w))
		return ShellMargin(b.String(), m.width)
	}

	// Wide desktop split (>=130 cols): 60% Live DAG | 40% Live Step Log Inspector!
	splitWide := w >= BPWide && len(vis) > 0
	dagW := w
	inspectorW := 0
	if splitWide {
		dagW = (w - BentoGap) * 60 / 100
		inspectorW = w - BentoGap - dagW
	}

	dagCard := m.renderDAGCard(vis, curIdx, dagW, cardInnerH, splitWide)
	if splitWide {
		inspCard := m.renderLiveInspectorCard(vis[curIdx], inspectorW, cardInnerH)
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, dagCard, strings.Repeat(" ", BentoGap), inspCard))
	} else {
		b.WriteString(dagCard)
	}
	b.WriteString("\n\n" + m.footerBar(w))
	return ShellMargin(b.String(), m.width)
}

func (m TUIModel) Result() *state.RunRecord { return m.runRec }
func (m TUIModel) OpenedReport() bool       { return m.phase == phaseReport }
