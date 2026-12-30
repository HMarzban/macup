package ui

import (
	"context"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

// LiveRunRequest describes an in-TUI live update, dry-run check, or picker-selected run.
type LiveRunRequest struct {
	Mode     RelaunchMode
	DryRun   bool
	Selected map[string]bool
}

// LiveAuthEvent delivers an upfront or mid-run in-TUI sudo auth prompt into phaseLive.
// A nil Prompt dismisses any visible auth popover. A non-zero RunStart resets the live
// elapsed timer after upfront auth completes.
type LiveAuthEvent struct {
	Prompt   *AuthPromptReq
	RunStart time.Time
}

// LiveRunSession carries the channels and metadata of a started in-TUI live run.
type LiveRunSession struct {
	Theme       Theme
	Steps       []*engine.Step
	Selected    map[string]bool
	Est         map[string]int
	EstTotal    int
	Events      <-chan engine.Event
	ReadyCh     <-chan *state.RunRecord
	Cancel      context.CancelFunc
	RunStart    time.Time
	Host        string
	MacOS       string
	LogShort    string
	DryRun      bool
	Parallel    bool
	AutoExit    bool
	DiskWarning string // shown in the live header when free space is low
	Actions     ReportActions
	AuthEvents  <-chan LiveAuthEvent
	SendAuth    func(AuthResponse)
	StartFailed <-chan error
	EngDone     <-chan struct{}
}

// LiveRunStarter starts a fresh live update or dry-run check in-place inside TUIModel.
type LiveRunStarter func(ctx context.Context, req LiveRunRequest) (*LiveRunSession, error)

// PickerData provides freshly loaded steps and estimates for phasePicker.
type PickerData struct {
	Steps  []*engine.Step
	Est    map[string]int
	Host   string
	MacOS  string
	DryRun bool
}

// PickerLoader reloads config and steps for the in-TUI step picker.
type PickerLoader func(ctx context.Context, dryRun bool) (PickerData, error)

// RunStartFailedMsg reports that starting an in-place run failed (for example due to
// macup.lock contention) so TUIModel returns to phaseReport and displays a toast.
type RunStartFailedMsg struct {
	Seq uint64
	Err error
}

type seqEngineEventMsg struct {
	seq uint64
	ev  engine.Event
}

type liveAuthMsg struct {
	seq    uint64
	ev     LiveAuthEvent
	closed bool
}

func waitEventSeq(seq uint64, ch <-chan engine.Event) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return seqEngineEventMsg{seq: seq, ev: ev}
	}
}

func waitReadySeq(seq uint64, ch <-chan *state.RunRecord) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		rec, ok := <-ch
		if !ok || rec == nil {
			return nil
		}
		return RunReadyMsg{Run: rec, Seq: seq}
	}
}

func waitLiveAuthSeq(seq uint64, ch <-chan LiveAuthEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return liveAuthMsg{seq: seq, closed: true}
		}
		return liveAuthMsg{seq: seq, ev: ev}
	}
}

func waitStartFailedSeq(seq uint64, ch <-chan error) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		err, ok := <-ch
		if !ok || err == nil {
			return nil
		}
		return RunStartFailedMsg{Seq: seq, Err: err}
	}
}

func buildStepRows(steps []*engine.Step, selected map[string]bool, est map[string]int) ([]*stepRowState, map[string]*stepRowState) {
	rows := make([]*stepRowState, 0, len(steps))
	byID := make(map[string]*stepRowState, len(steps))
	for i, st := range steps {
		status := state.StatusPending
		summary := ""
		if selected != nil && !selected[st.ID] {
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
			EstSec:    est[st.ID],
		}
		rows = append(rows, r)
		byID[st.ID] = r
	}
	return rows, byID
}

// LastLiveResult returns the RunRecord produced by the most recent live/check run in this
// TUI session, kept separate from any older historical run currently viewed in Tab 7.
func (m TUIModel) LastLiveResult() *state.RunRecord { return m.lastLiveRec }

// ActiveTask returns the currently open foreground ReportModel task handle, if any,
// so the host can drain Events and wait on Done before process exit.
func (m TUIModel) ActiveTask() *TaskHandle {
	if m.phase == phaseReport && m.report.taskModal != nil && m.report.taskModal.handle != nil {
		return m.report.taskModal.handle
	}
	return nil
}

// LiveSessionChannels returns the channels and cancel function of the most recently started
// live session so the host can drain events and wait on engDone after prog.Run().
func (m TUIModel) LiveSessionChannels() (events <-chan engine.Event, engDone <-chan struct{}, cancel context.CancelFunc) {
	return m.events, m.engDone, m.cancel
}

// PickerCancelled reports whether an initial `macup -i` picker session was cancelled before running.
func (m TUIModel) PickerCancelled() bool { return m.pickerCancelled }

// StartErr returns a fatal startup error (such as lock contention on initial `macup -i` confirm).
func (m TUIModel) StartErr() error { return m.startErr }

// Phase & sequence inspection helpers for tests and host coordination.
func (m TUIModel) InPickerPhase() bool { return m.phase == phasePicker }
func (m TUIModel) InLivePhase() bool   { return m.phase == phaseLive }
func (m TUIModel) InReportPhase() bool { return m.phase == phaseReport }
func (m TUIModel) RunSeq() uint64      { return m.runSeq }

func (m *TUIModel) clearLiveAuth() {
	if m.liveAuthPW != nil {
		m.liveAuthPW.Clear()
	}
	m.liveAuth = nil
}

func (m *TUIModel) sendLiveAuthResp(resp AuthResponse) {
	if m.sendAuth != nil {
		m.sendAuth(resp)
		return
	}
	clear(resp.Password)
}

func (m TUIModel) handleLiveAuthMsg(msg liveAuthMsg) (tea.Model, tea.Cmd) {
	if msg.seq != 0 && msg.seq != m.runSeq {
		return m, nil
	}
	if msg.closed {
		m.clearLiveAuth()
		return m, nil
	}
	if !msg.ev.RunStart.IsZero() {
		m.runStart = msg.ev.RunStart
	}
	if msg.ev.Prompt == nil {
		m.clearLiveAuth()
		return m, waitLiveAuthSeq(m.runSeq, m.authEvents)
	}
	cp := *msg.ev.Prompt
	cp.PhaseLive = true
	if m.liveAuthPW == nil {
		m.liveAuthPW = NewPasswordBuf()
	}
	if cp.Mode == AuthPassword {
		m.liveAuthPW.Clear()
	}
	m.liveAuth = &cp
	return m, waitLiveAuthSeq(m.runSeq, m.authEvents)
}

func (m TUIModel) handleLiveAuthKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.liveAuth == nil {
		return m, nil
	}
	if m.liveAuth.Mode == AuthPassword {
		if m.liveAuthPW == nil {
			m.liveAuthPW = NewPasswordBuf()
		}
		submitted, cancelled := m.liveAuthPW.HandleKey(msg)
		if submitted {
			if m.liveAuthPW.Len() == 0 {
				next := *m.liveAuth
				next.HintText = "Enter password first"
				m.liveAuth = &next
				return m, nil
			}
			pw := m.liveAuthPW.TakeAndClear()
			next := *m.liveAuth
			next.Mode = AuthVerifying
			next.ErrorText = ""
			next.HintText = ""
			m.liveAuth = &next
			m.sendLiveAuthResp(AuthResponse{Password: pw})
			return m, nil
		}
		if cancelled {
			m.clearLiveAuth()
			m.sendLiveAuthResp(AuthResponse{Cancelled: true})
			if msg.Type == tea.KeyCtrlC {
				return m, m.cancelOrQuit()
			}
			return m, nil
		}
		if m.liveAuthPW.Len() > 0 && m.liveAuth.HintText != "" {
			next := *m.liveAuth
			next.HintText = ""
			m.liveAuth = &next
		}
		return m, nil
	}

	switch msg.Type {
	case tea.KeyEsc:
		m.clearLiveAuth()
		m.sendLiveAuthResp(AuthResponse{Cancelled: true})
		return m, nil
	case tea.KeyCtrlC:
		m.clearLiveAuth()
		m.sendLiveAuthResp(AuthResponse{Cancelled: true})
		return m, m.cancelOrQuit()
	}
	return m, nil
}

func (m TUIModel) handleLiveAuthMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.liveAuth == nil || msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return m, nil
	}
	frame := m.renderLiveBaseFrame()
	w := ShellWidth(m.width)
	totalH := strings.Count(frame, "\n") + 1
	req := *m.liveAuth
	req.PhaseLive = true
	fg, hits := RenderAuthBox(req, m.liveAuthPW, m.spinner.View(), m.theme)
	_, rect := compositeModalWithHits(frame, fg, hits, w, totalH, m.theme.BackdropDeep, m.theme.IsASCII())
	relX := msg.X - ShellMarginCols(m.width)
	id, _ := rect.HitTest(relX, msg.Y)
	switch id {
	case "auth:cancel":
		return m.handleLiveAuthKey(tea.KeyMsg{Type: tea.KeyEsc})
	case "auth:submit":
		return m.handleLiveAuthKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return m, nil
}

func formatRunStartErrToast(err error) string {
	if err == nil {
		return "Couldn't start run"
	}
	msg := strings.TrimSpace(strings.TrimPrefix(err.Error(), "macup lock contention: "))
	if msg == "" {
		return "Couldn't start run"
	}
	return msg
}

func (m TUIModel) updateReportPhase(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = ws.Width
		m.height = ws.Height
	}
	switch sm := msg.(type) {
	case RunStartFailedMsg:
		if sm.Seq != 0 && sm.Seq != m.runSeq {
			return m, nil
		}
		return m, m.report.setToast(formatRunStartErrToast(sm.Err), true)
	case seqEngineEventMsg, engineEventMsg, RunReadyMsg, liveAuthMsg:
		return m, nil
	}

	rm, cmd := m.report.Update(msg)
	m.report = rm.(ReportModel)
	m.theme = m.report.theme
	syncLiveSpinner(&m.spinner, m.theme)
	m.runRec = m.report.Record()
	if reqMode := m.report.RelaunchMode(); reqMode != RelaunchNone && m.startRun != nil {
		m.report.relaunch = RelaunchNone
		m.report.quitting = false
		return m.beginInPlaceRelaunch(reqMode)
	}
	if m.report.quitting {
		m.quitting = true
	}
	return m, cmd
}

func (m TUIModel) updatePickerPhase(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = ws.Width
		m.height = ws.Height
	}
	switch msg.(type) {
	case seqEngineEventMsg, engineEventMsg, RunReadyMsg, liveAuthMsg, RunStartFailedMsg:
		return m, nil
	}
	isCtrlC := false
	if km, ok := msg.(tea.KeyMsg); ok && km.Type == tea.KeyCtrlC {
		isCtrlC = true
	}

	pm, cmd := m.picker.Update(msg)
	m.picker = pm.(PickerModel)
	if m.picker.Cancelled() {
		if m.pickerFromReport && !isCtrlC {
			m.pickerFromReport = false
			m.phase = phaseReport
			m.syncReportWindowSize()
			return m, nil
		}
		m.pickerCancelled = true
		m.quitting = true
		return m, tea.Quit
	}
	if m.picker.Confirmed() {
		sel := m.picker.Selected()
		dryRun := m.picker.dryRun
		return m.launchLiveRun(LiveRunRequest{
			Mode:     RelaunchPicker,
			DryRun:   dryRun,
			Selected: sel,
		})
	}
	return m, cmd
}

func (m TUIModel) beginInPlaceRelaunch(mode RelaunchMode) (tea.Model, tea.Cmd) {
	switch mode {
	case RelaunchUpdate:
		return m.launchLiveRun(LiveRunRequest{Mode: RelaunchUpdate, DryRun: false})
	case RelaunchCheck:
		return m.launchLiveRun(LiveRunRequest{Mode: RelaunchCheck, DryRun: true})
	case RelaunchPicker:
		return m.enterPickerFromReport()
	default:
		return m, nil
	}
}

func (m TUIModel) enterPickerFromReport() (tea.Model, tea.Cmd) {
	var data PickerData
	if m.loadPicker != nil {
		loaded, err := m.loadPicker(context.Background(), false)
		if err != nil {
			return m, m.report.setToast(err.Error(), true)
		}
		data = loaded
	} else {
		data = PickerData{
			Steps:  m.pickerSteps,
			Est:    m.pickerEst,
			Host:   m.host,
			MacOS:  m.macos,
			DryRun: false,
		}
	}
	m.picker = NewPickerModel(PickerConfig{
		Theme:  m.theme,
		Steps:  data.Steps,
		Est:    data.Est,
		Host:   data.Host,
		MacOS:  data.MacOS,
		DryRun: data.DryRun,
		Width:  m.width,
		Height: m.height,
	})
	m.pickerFromReport = true
	m.phase = phasePicker
	return m, m.picker.Init()
}

func (m *TUIModel) syncReportWindowSize() {
	if m.width > 0 && m.height > 0 {
		rm, _ := m.report.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
		m.report = rm.(ReportModel)
	}
}

func (m TUIModel) launchLiveRun(req LiveRunRequest) (tea.Model, tea.Cmd) {
	if m.startRun == nil {
		if m.hasReport {
			m.pickerFromReport = false
			m.phase = phaseReport
			m.syncReportWindowSize()
			return m, m.report.setToast("Run launcher unavailable in this mode", true)
		}
		m.quitting = true
		return m, tea.Quit
	}
	sess, err := m.startRun(context.Background(), req)
	if err != nil || sess == nil {
		if err == nil {
			err = context.Canceled
		}
		if m.hasReport {
			m.pickerFromReport = false
			m.phase = phaseReport
			m.syncReportWindowSize()
			return m, m.report.setToast(formatRunStartErrToast(err), true)
		}
		m.startErr = err
		m.quitting = true
		return m, tea.Quit
	}
	m.applyLiveSession(sess)
	return m, m.liveInitCmd()
}

func (m *TUIModel) applyLiveSession(sess *LiveRunSession) {
	m.clearLiveAuth()
	m.runSeq++
	m.phase = phaseLive
	m.pickerFromReport = false
	m.pickerCancelled = false
	m.startErr = nil
	m.done = false
	m.finalizing = false
	m.cancelling = false
	m.confirmCancel = false
	m.netOffline = false
	m.netCaptive = false
	m.netOfflineSince = time.Time{}
	m.netReconnectedAt = time.Time{}

	if sess.Theme.Icons.StatusOK != "" {
		m.theme = sess.Theme
		syncLiveSpinner(&m.spinner, m.theme)
	}
	m.events = sess.Events
	m.readyCh = sess.ReadyCh
	m.cancel = sess.Cancel
	m.authEvents = sess.AuthEvents
	m.sendAuth = sess.SendAuth
	m.startFailed = sess.StartFailed
	m.engDone = sess.EngDone

	if !sess.RunStart.IsZero() {
		m.runStart = sess.RunStart
	} else {
		m.runStart = time.Now()
	}
	if sess.Host != "" {
		m.host = sess.Host
	}
	if sess.MacOS != "" {
		m.macos = sess.MacOS
	}
	m.logShort = sess.LogShort
	m.dryRun = sess.DryRun
	m.parallel = sess.Parallel
	m.diskWarning = sess.DiskWarning
	m.estTotal = sess.EstTotal
	m.autoExit = sess.AutoExit
	m.actions = sess.Actions

	m.pickerSteps = sess.Steps
	m.pickerEst = sess.Est
	m.rows, m.rowByID = buildStepRows(sess.Steps, sess.Selected, sess.Est)
	m.cursor = 0
	m.dagScroll = 0
	m.userMovedCursor = false
	m.expanded = make(map[string]bool)
	m.fullLog = false
	m.logScroll = 0
	m.logFollow = true
	m.filter = filterAll
}

func (m TUIModel) liveInitCmd() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,
		waitEventSeq(m.runSeq, m.events),
		waitReadySeq(m.runSeq, m.readyCh),
		waitLiveAuthSeq(m.runSeq, m.authEvents),
		waitStartFailedSeq(m.runSeq, m.startFailed),
		tickEvery(),
	)
}

func (m TUIModel) handleRunStartFailed(msg RunStartFailedMsg) (tea.Model, tea.Cmd) {
	if msg.Seq != 0 && msg.Seq != m.runSeq {
		return m, nil
	}
	m.clearLiveAuth()
	if m.hasReport {
		m.phase = phaseReport
		m.syncReportWindowSize()
		return m, m.report.setToast(formatRunStartErrToast(msg.Err), true)
	}
	m.startErr = msg.Err
	m.quitting = true
	return m, tea.Quit
}
