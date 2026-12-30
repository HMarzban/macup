package ui

import (
	"context"
	"os"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type engineEventMsg engine.Event
type RunReadyMsg struct {
	Run *state.RunRecord
	Seq uint64
}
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
	Index        int
	ID           string
	ShortName    string
	Name         string
	Lane         state.Lane
	Status       state.Status
	Activity     string
	Summary      string
	Progress     *engine.Progress
	ActiveSince  map[string]time.Time
	activeLabel  string
	NetWaiting   bool
	NetWaitSince time.Time
	RetryAttempt int
	RetryMax     int
	RetryUntil   time.Time
	RetryCause   string
	StartedAt    time.Time
	Duration     int
	EstSec       int
	Changes      int
	Problems     []state.Problem
	LogLines     []string
}

func (r *stepRowState) clearTransient() {
	r.NetWaiting = false
	r.NetWaitSince = time.Time{}
	r.RetryAttempt = 0
	r.RetryMax = 0
	r.RetryUntil = time.Time{}
	r.RetryCause = ""
}

type tuiPhase int

const (
	phaseLive tuiPhase = iota
	phaseReport
	phasePicker
)

// TUIModel is the unified three-phase Bubble Tea application:
// Phase Picker (macup -i / x -> i) <-> Phase Live (DAG Dashboard w/ inline Auth)
// <-> Phase Report (Interactive 7-Tab Report Card) inside one alt-screen session.
type TUIModel struct {
	phase            tuiPhase
	runSeq           uint64
	theme            Theme
	spinner          spinner.Model
	events           <-chan engine.Event
	readyCh          <-chan *state.RunRecord
	authEvents       <-chan LiveAuthEvent
	sendAuth         func(AuthResponse)
	startFailed      <-chan error
	engDone          <-chan struct{}
	cancel           context.CancelFunc
	startRun         LiveRunStarter
	loadPicker       PickerLoader
	picker           PickerModel
	pickerFromReport bool
	pickerCancelled  bool
	pickerSteps      []*engine.Step
	pickerEst        map[string]int
	liveAuth         *AuthPromptReq
	liveAuthPW       *PasswordBuf
	startErr         error
	runStart         time.Time
	host             string
	macos            string
	logShort         string
	diskWarning      string
	dryRun           bool
	parallel         bool
	estTotal         int
	actions          ReportActions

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

	width            int
	height           int
	done             bool
	cancelling       bool
	netOffline       bool
	netCaptive       bool
	netOfflineSince  time.Time
	netReconnectedAt time.Time
	runRec           *state.RunRecord
	lastLiveRec      *state.RunRecord
	hasReport        bool
	report           ReportModel
	quitting         bool
}

type TUIConfig struct {
	Theme         Theme
	Steps         []*engine.Step
	Selected      map[string]bool
	Est           map[string]int
	EstTotal      int
	Events        <-chan engine.Event
	ReadyCh       <-chan *state.RunRecord
	AuthEvents    <-chan LiveAuthEvent
	SendAuth      func(AuthResponse)
	StartFailed   <-chan error
	EngDone       <-chan struct{}
	Cancel        context.CancelFunc
	StartRun      LiveRunStarter
	LoadPicker    PickerLoader
	InitialReport *state.RunRecord
	InitialTab    string
	InitialPicker *PickerConfig
	Width         int
	Height        int
	RunStart      time.Time
	Host          string
	MacOS         string
	LogShort      string
	DryRun        bool
	Parallel      bool
	AutoExit      bool
	DiskWarning   string
	Actions       ReportActions
}

func syncLiveSpinner(sp *spinner.Model, theme Theme) {
	if theme.IsASCII() {
		if len(sp.Spinner.Frames) != len(taskSpinASCII) || sp.Spinner.Frames[0] != taskSpinASCII[0] {
			sp.Spinner = spinner.Spinner{Frames: taskSpinASCII, FPS: 100 * time.Millisecond}
		}
		sp.Style = lipgloss.NewStyle()
		return
	}
	if len(sp.Spinner.Frames) != len(spinner.MiniDot.Frames) || sp.Spinner.Frames[0] != spinner.MiniDot.Frames[0] {
		sp.Spinner = spinner.MiniDot
	}
	if theme.Mode == ModeColor {
		sp.Style = theme.CyanBold
	} else {
		sp.Style = lipgloss.NewStyle()
	}
}

func NewTUIModel(cfg TUIConfig) TUIModel {
	sp := spinner.New()
	syncLiveSpinner(&sp, cfg.Theme)

	w, h := cfg.Width, cfg.Height
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 36
	}

	rows, byID := buildStepRows(cfg.Steps, cfg.Selected, cfg.Est)

	m := TUIModel{
		phase:       phaseLive,
		runSeq:      1,
		theme:       cfg.Theme,
		spinner:     sp,
		events:      cfg.Events,
		readyCh:     cfg.ReadyCh,
		authEvents:  cfg.AuthEvents,
		sendAuth:    cfg.SendAuth,
		startFailed: cfg.StartFailed,
		engDone:     cfg.EngDone,
		cancel:      cfg.Cancel,
		startRun:    cfg.StartRun,
		loadPicker:  cfg.LoadPicker,
		pickerSteps: cfg.Steps,
		pickerEst:   cfg.Est,
		runStart:    cfg.RunStart,
		host:        cfg.Host,
		macos:       cfg.MacOS,
		logShort:    cfg.LogShort,
		dryRun:      cfg.DryRun,
		parallel:    cfg.Parallel,
		diskWarning: cfg.DiskWarning,
		estTotal:    cfg.EstTotal,
		actions:     cfg.Actions,
		rows:        rows,
		rowByID:     byID,
		expanded:    make(map[string]bool),
		logFollow:   true,
		autoExit:    cfg.AutoExit,
		width:       w,
		height:      h,
	}
	if cfg.InitialReport != nil {
		rm := NewReportModel(cfg.InitialReport, cfg.Theme, w, h, cfg.Actions)
		if cfg.InitialTab != "" {
			rm.SetInitialTab(cfg.InitialTab)
		}
		m.phase = phaseReport
		m.report = rm
		m.runRec = cfg.InitialReport
		m.hasReport = true
		m.done = true
	} else if cfg.InitialPicker != nil {
		pc := *cfg.InitialPicker
		if pc.Width <= 0 {
			pc.Width = w
		}
		if pc.Height <= 0 {
			pc.Height = h
		}
		m.phase = phasePicker
		m.picker = NewPickerModel(pc)
	}
	return m
}

func tickEvery() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m TUIModel) Init() tea.Cmd {
	switch m.phase {
	case phaseReport:
		return m.report.Init()
	case phasePicker:
		return m.picker.Init()
	default:
		return m.liveInitCmd()
	}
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

func (m *TUIModel) cancelOrQuit() tea.Cmd {
	m.clearLiveAuth()
	if !m.done && !m.cancelling && m.cancel != nil {
		m.cancelling = true
		m.cancel()
		return nil
	}
	m.quitting = true
	if m.theme.Mode == ModeColor {
		EmitOSCProgress(os.Stdout, 0, 0)
	}
	return tea.Quit
}

func (m *TUIModel) finishToReport(rec *state.RunRecord) tea.Cmd {
	m.clearLiveAuth()
	m.done = true
	m.finalizing = false
	m.cancelling = false
	m.confirmCancel = false
	m.netOffline = false
	m.netCaptive = false
	m.runRec = rec
	m.lastLiveRec = rec
	if m.runRec != nil {
		for i := range m.runRec.Steps {
			if r := m.rowByID[m.runRec.Steps[i].ID]; r != nil && len(m.runRec.Steps[i].LogLines) == 0 {
				m.runRec.Steps[i].LogLines = r.LogLines
			}
		}
	}
	if m.theme.Mode == ModeColor {
		EmitOSCProgress(os.Stdout, 0, 0)
	}
	if m.autoExit || (m.runRec != nil && m.runRec.Result == "interrupted") {
		m.quitting = true
		return tea.Quit
	}
	m.report = NewReportModel(m.runRec, m.theme, m.width, m.height, m.actions)
	m.hasReport = true
	// If the user was inspecting a step's full logs when the run finished, preserve context!
	if m.fullLog {
		vis := m.visibleRows()
		if m.cursor >= 0 && m.cursor < len(vis) {
			m.report.jumpToStepLogs(vis[m.cursor].ID)
		}
	}
	m.phase = phaseReport
	return m.report.Init()
}

func (m TUIModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.phase == phasePicker {
		return m.updatePickerPhase(msg)
	}
	if m.phase == phaseReport {
		return m.updateReportPhase(msg)
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.keepCursorVisible()
		return m, nil

	case RunStartFailedMsg:
		return m.handleRunStartFailed(msg)

	case liveAuthMsg:
		return m.handleLiveAuthMsg(msg)

	case tea.MouseMsg:
		if m.liveAuth != nil {
			return m.handleLiveAuthMouse(msg)
		}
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
				m.keepCursorVisible()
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
		if msg.Seq != 0 && msg.Seq != m.runSeq {
			return m, nil
		}
		return m, m.finishToReport(msg.Run)

	case seqEngineEventMsg:
		if msg.seq != 0 && msg.seq != m.runSeq {
			return m, nil
		}
		return m.applyEngineEvent(msg.ev)

	case engineEventMsg:
		return m.applyEngineEvent(engine.Event(msg))

	case tea.KeyMsg:
		if m.liveAuth != nil {
			return m.handleLiveAuthKey(msg)
		}
		key := msg.String()

		// Inline cancel confirmation gate (prevents accidental double-'q' abort from full-log!).
		if m.confirmCancel {
			switch key {
			case "y", "Y", "enter", "ctrl+c":
				m.confirmCancel = false
				return m, m.cancelOrQuit()
			case "n", "N", "esc":
				m.confirmCancel = false
				return m, nil
			}
			return m, nil
		}

		switch key {
		case "ctrl+c":
			return m, m.cancelOrQuit()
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
			return m, m.cancelOrQuit()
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
				m.keepCursorVisible()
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
					m.keepCursorVisible()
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
				m.keepCursorVisible()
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
					m.keepCursorVisible()
				}
			}
		case "g", "home":
			if m.fullLog {
				m.logScroll = 0
				m.logFollow = false
			} else {
				m.cursor = 0
				m.userMovedCursor = true
				m.keepCursorVisible()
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
					m.keepCursorVisible()
				}
			}
		case "enter", " ":
			if m.fullLog {
				return m, nil
			}
			vis := m.visibleRows()
			if m.cursor >= 0 && m.cursor < len(vis) {
				_, splitWide := m.dagLayout()
				if splitWide {
					m.fullLog = true
					m.logFollow = true
					m.logScroll = m.focusedLogMaxScroll()
					m.userMovedCursor = true
				} else {
					id := vis[m.cursor].ID
					m.expanded[id] = !m.expanded[id]
					m.userMovedCursor = true
					m.keepCursorVisible()
				}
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
			m.keepCursorVisible()
		case "p":
			m.autoExit = !m.autoExit
		}
	}
	return m, nil
}

func (m TUIModel) applyEngineEvent(ev engine.Event) (tea.Model, tea.Cmd) {
	switch ev.Kind {
	case engine.EventNetworkState:
		if ev.Network != nil {
			doneN, selN := m.counts()
			pct := 0
			if selN > 0 {
				pct = doneN * 100 / selN
			}
			switch ev.Network.Status {
			case engine.NetworkReconnecting, engine.NetworkOffline, engine.NetworkCaptive:
				m.netOffline = true
				m.netCaptive = ev.Network.Status == engine.NetworkCaptive
				m.netReconnectedAt = time.Time{}
				if m.netOfflineSince.IsZero() {
					m.netOfflineSince = time.Now()
					if ev.Network.Elapsed > 0 {
						m.netOfflineSince = m.netOfflineSince.Add(-ev.Network.Elapsed)
					}
				}
				if m.theme.Mode == ModeColor {
					EmitOSCProgress(os.Stdout, 4, pct)
				}
			case engine.NetworkOnline:
				if m.netOffline || m.netCaptive {
					m.netOffline = false
					m.netCaptive = false
					m.netOfflineSince = time.Time{}
					m.netReconnectedAt = time.Now()
					if m.theme.Mode == ModeColor {
						EmitOSCProgress(os.Stdout, 1, pct)
					}
				}
			}
		}
	case engine.EventStepStart:
		if r := m.rowByID[ev.StepID]; r != nil {
			r.Status = state.StatusRunning
			r.StartedAt = time.Now()
			r.Activity = "starting…"
			r.Progress = nil
			r.ActiveSince = nil
			r.activeLabel = ""
			r.clearTransient()
		}
		m.keepCursorVisible()
	case engine.EventStepActivity:
		if r := m.rowByID[ev.StepID]; r != nil {
			r.Activity = ev.Activity
			r.NetWaiting = ev.NetWaiting
			if ev.NetWaiting {
				if r.NetWaitSince.IsZero() {
					r.NetWaitSince = time.Now()
				}
			} else {
				r.NetWaitSince = time.Time{}
			}
			r.RetryAttempt = ev.RetryAttempt
			r.RetryMax = ev.RetryMax
			r.RetryCause = ev.RetryCause
			if ev.RetryWaitSec > 0 {
				r.RetryUntil = time.Now().Add(time.Duration(ev.RetryWaitSec) * time.Second)
			} else {
				r.RetryUntil = time.Time{}
			}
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
		m.keepCursorVisible()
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
			r.clearTransient()
		}
		m.keepCursorVisible()
		doneN, selN := m.counts()
		if selN > 0 && m.theme.Mode == ModeColor {
			oscState := 1
			if m.netOffline || m.netCaptive {
				oscState = 4
			}
			EmitOSCProgress(os.Stdout, oscState, doneN*100/selN)
		}
	case engine.EventRunDone:
		if m.readyCh != nil {
			m.done = true
			m.runRec = ev.Run
			m.lastLiveRec = ev.Run
			m.finalizing = true
			return m, nil
		}
		return m, m.finishToReport(ev.Run)
	}
	return m, waitEventSeq(m.runSeq, m.events)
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

func (m TUIModel) waitingCount() int {
	n := 0
	for _, r := range m.rows {
		if r.Status == state.StatusRunning && r.NetWaiting {
			n++
		}
	}
	return n
}

func (m TUIModel) Result() *state.RunRecord { return m.runRec }
func (m TUIModel) OpenedReport() bool       { return m.phase == phaseReport }

// RelaunchMode reports any post-exit full-TUI relaunch requested from the Interactive Report.
func (m TUIModel) RelaunchMode() RelaunchMode {
	if m.phase == phaseReport {
		return m.report.RelaunchMode()
	}
	return RelaunchNone
}
