package ui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

// TaskKind identifies the category of an in-TUI streaming task.
type TaskKind string

const (
	TaskAdopt    TaskKind = "adopt"
	TaskUpgrade  TaskKind = "upgrade"
	TaskMigrate  TaskKind = "migrate"
	TaskRollback TaskKind = "rollback"
	TaskRetry    TaskKind = "retry"
	TaskUnpin    TaskKind = "unpin"
)

// TaskPhase tracks the lifecycle stage rendered in modalTask's dynamic stepper.
type TaskPhase string

const (
	PhaseAuth      TaskPhase = "auth"
	PhasePrepare   TaskPhase = "prepare"
	PhaseFetch     TaskPhase = "fetch"
	PhaseInstall   TaskPhase = "install"
	PhaseVerify    TaskPhase = "verify"
	PhaseDone      TaskPhase = "done"
	PhaseFailed    TaskPhase = "failed"
	PhaseCancelled TaskPhase = "cancelled"
)

// TaskRequest is the pure-data request handed from internal/ui to cmd/macup's StartTask.
type TaskRequest struct {
	Kind           TaskKind
	Title          string
	Targets        []AdoptTarget
	CachedTargets  []CachedUpgradeTarget
	OldPkg         string
	Replacement    string
	PkgKind        string
	RollbackRec    *state.RollbackRecord
	StepIDs        []string
	UnpinTokens    []string
	Force          bool
	QuitOpen       bool
	DryRun         bool
	TrustTeamID    bool
	TargetRunStart time.Time
}

// AuthResponse returns credentials (or cancellation) to an open-pipe in-TUI auth session.
// Password bytes are cleared in defer by the receiver.
type AuthResponse struct {
	Cancelled bool
	Password  []byte
}

// TaskOutcome carries the typed completion payload of a finished streaming task.
type TaskOutcome struct {
	Kind        TaskKind
	Summary     string
	Notice      string // warning to keep with the run the task changed
	Err         error
	Adopt       *AdoptExecResult
	BatchAdopt  *BatchAdoptExecResult
	Deferred    *DeferredUpgradeExecResult
	BatchCached *BatchCachedExecResult
	Migrate     *MigrateExecResult
	Rollback    *RollbackExecResult
	Retry       *RetryExecResult
	Unpinned    []string
	RetryStepID string
}

// TaskEvent is emitted by the streaming task runner into modalTask.
type TaskEvent struct {
	Phase           TaskPhase
	ItemIndex       int
	ItemTotal       int
	ItemLabel       string
	StatusLine      string
	LogLines        []string
	NoiseFolded     int
	Uninterruptible bool
	NeedAuth        *AuthPromptReq
	Done            *TaskOutcome
}

// TaskHandle connects a running background task goroutine to the foreground modalTask.
type TaskHandle struct {
	Events   <-chan TaskEvent
	Done     <-chan struct{}
	Cancel   context.CancelFunc
	SendAuth func(AuthResponse)
}

const (
	taskLogMaxLines   = 2000
	taskCompactWidth  = 66
	taskCompactHeight = 10
)

var taskSpinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
var taskSpinASCII = []string{"|", "/", "-", "\\"}

type taskEventMsg struct {
	taskID int
	ev     TaskEvent
	closed bool
}

type taskSpinTickMsg struct {
	taskID int
}

type autopilotRefreshedMsg struct {
	snap AutopilotSnapshot
}

type taskModalAction uint8

const (
	taskActionNone taskModalAction = iota
	taskActionClose
	taskActionRetry
	taskActionRetryStep
	taskActionCopyError
)

type taskModalState struct {
	id                int
	req               TaskRequest
	handle            *TaskHandle
	ctxCancel         context.CancelFunc
	startedAt         time.Time
	finishedAt        time.Time
	spinFrame         int
	phase             TaskPhase
	lastActivePhase   TaskPhase
	sawAuth           bool
	sawPrepare        bool
	itemIndex         int
	itemTotal         int
	itemLabel         string
	statusLine        string
	logLines          []string
	totalLogCount     int
	noiseFolded       int
	uninterruptible   bool
	guardNotice       string
	copyNotice        string
	copyWarn          bool
	needAuth          *AuthPromptReq
	pw                *PasswordBuf
	done              *TaskOutcome
	reconciled        bool
	expanded          bool
	logScroll         int
	followTail        bool
	cancelRequested   bool
	renderedLogLayout atomic.Int64 // packs (totalH << 32) | logViewH for race-free scroll sync
}

func newTaskModalState(id int, req TaskRequest, handle *TaskHandle, ctxCancel context.CancelFunc) *taskModalState {
	return &taskModalState{
		id:              id,
		req:             req,
		handle:          handle,
		ctxCancel:       ctxCancel,
		startedAt:       time.Now(),
		phase:           PhaseFetch,
		lastActivePhase: PhaseFetch,
		pw:              NewPasswordBuf(),
		followTail:      true,
	}
}

func isActiveTaskPhase(p TaskPhase) bool {
	switch p {
	case PhaseAuth, PhasePrepare, PhaseFetch, PhaseInstall, PhaseVerify:
		return true
	default:
		return false
	}
}

func waitTaskEventCmd(taskID int, ch <-chan TaskEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return taskEventMsg{taskID: taskID, closed: true}
		}
		return taskEventMsg{taskID: taskID, ev: ev}
	}
}

func taskSpinTickCmd(taskID int) tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg {
		return taskSpinTickMsg{taskID: taskID}
	})
}

func (t *taskModalState) spinnerStr(ascii bool) string {
	if ascii {
		return taskSpinASCII[t.spinFrame%len(taskSpinASCII)]
	}
	return taskSpinFrames[t.spinFrame%len(taskSpinFrames)]
}

func (t *taskModalState) elapsed() time.Duration {
	if !t.finishedAt.IsZero() {
		return t.finishedAt.Sub(t.startedAt)
	}
	return time.Since(t.startedAt)
}

func (t *taskModalState) clearSecrets() {
	if t.pw != nil {
		t.pw.Clear()
	}
}

func (t *taskModalState) releaseCtx() {
	if t.ctxCancel != nil {
		t.ctxCancel()
		t.ctxCancel = nil
	}
}

func (t *taskModalState) setCopyFeedback(text string, warn bool) {
	if t == nil {
		return
	}
	t.copyNotice = strings.TrimSpace(text)
	t.copyWarn = warn
}

func (t *taskModalState) setRenderedLogViewH(totalH, logViewH int) {
	if t == nil || totalH <= 0 || logViewH <= 0 {
		return
	}
	t.renderedLogLayout.Store((int64(totalH) << 32) | int64(uint32(logViewH)))
}

func (t *taskModalState) resolvedExpandedLogViewH(totalH int) int {
	if t != nil {
		packed := t.renderedLogLayout.Load()
		if int(packed>>32) == totalH {
			if vh := int(uint32(packed)); vh >= 2 {
				return vh
			}
		}
	}
	return taskExpandedLogViewH(totalH)
}

func (t *taskModalState) requestCancel() {
	if t.uninterruptible || t.done != nil {
		return
	}
	t.cancelRequested = true
	t.statusLine = "Cancelling..."
	if t.handle != nil && t.handle.Cancel != nil {
		t.handle.Cancel()
	} else if t.ctxCancel != nil {
		t.ctxCancel()
	}
}

func (t *taskModalState) applyEvent(ev TaskEvent, closed bool, ascii bool) {
	if closed {
		t.clearSecrets()
		t.needAuth = nil
		t.uninterruptible = false
		t.guardNotice = ""
		if t.done == nil {
			t.finishedAt = time.Now()
			if t.cancelRequested {
				t.phase = PhaseCancelled
				t.done = &TaskOutcome{Kind: t.req.Kind, Summary: "Cancelled"}
			} else {
				t.phase = PhaseDone
				t.done = &TaskOutcome{Kind: t.req.Kind, Summary: defaultTaskSummary(t.req)}
			}
		}
		t.releaseCtx()
		return
	}

	if ev.Phase != "" {
		t.phase = ev.Phase
		if isActiveTaskPhase(ev.Phase) {
			t.lastActivePhase = ev.Phase
		}
		if ev.Phase == PhaseAuth {
			t.sawAuth = true
		}
		if ev.Phase == PhasePrepare {
			t.sawPrepare = true
		}
	}

	if ev.NeedAuth != nil {
		reqCopy := *ev.NeedAuth
		if t.pw == nil {
			t.pw = NewPasswordBuf()
		}
		if reqCopy.Mode == AuthPassword {
			t.pw.Clear()
		}
		t.needAuth = &reqCopy
		t.sawAuth = true
		t.phase = PhaseAuth
		t.lastActivePhase = PhaseAuth
	} else if ev.Phase != "" && ev.Phase != PhaseAuth {
		t.clearSecrets()
		t.needAuth = nil
	}

	if ev.ItemTotal > 0 {
		t.itemTotal = ev.ItemTotal
	}
	if ev.ItemIndex > 0 {
		t.itemIndex = ev.ItemIndex
	}
	if ev.ItemLabel != "" {
		t.itemLabel = SanitizeText(ev.ItemLabel, ascii)
	}
	if ev.StatusLine != "" {
		t.statusLine = SanitizeText(ev.StatusLine, ascii)
	}
	if ev.NoiseFolded > 0 {
		t.noiseFolded += ev.NoiseFolded
	}

	t.uninterruptible = ev.Uninterruptible
	if !t.uninterruptible {
		t.guardNotice = ""
	}

	if len(ev.LogLines) > 0 {
		t.totalLogCount += len(ev.LogLines)
		for _, ln := range ev.LogLines {
			t.logLines = append(t.logLines, SanitizeText(ln, ascii))
		}
		if len(t.logLines) > taskLogMaxLines {
			excess := len(t.logLines) - taskLogMaxLines
			trimmed := make([]string, taskLogMaxLines)
			copy(trimmed, t.logLines[excess:])
			t.logLines = trimmed
		}
		if t.followTail {
			t.logScroll = maxInt(0, len(t.logLines)-1)
		}
	}

	if ev.Done != nil {
		t.clearSecrets()
		t.needAuth = nil
		t.uninterruptible = false
		t.guardNotice = ""
		outCopy := *ev.Done
		if outCopy.Kind == "" {
			outCopy.Kind = t.req.Kind
		}
		t.done = &outCopy
		t.finishedAt = time.Now()
		switch {
		case t.phase == PhaseCancelled || (t.cancelRequested && errors.Is(outCopy.Err, context.Canceled)):
			t.phase = PhaseCancelled
		case outCopy.Err != nil || t.phase == PhaseFailed:
			t.phase = PhaseFailed
			t.expanded = true
			t.followTail = true
			t.logScroll = maxInt(0, len(t.logLines)-1)
		default:
			t.phase = PhaseDone
		}
		t.releaseCtx()
	}
}

func (t *taskModalState) handleKey(msg tea.KeyMsg, totalH int) (taskModalAction, string) {
	// Phase 0: Inline Auth
	if t.needAuth != nil && t.done == nil {
		if t.needAuth.Mode == AuthPassword {
			if t.pw == nil {
				t.pw = NewPasswordBuf()
			}
			submitted, cancelled := t.pw.HandleKey(msg)
			if submitted {
				if t.pw.Len() == 0 {
					t.needAuth.HintText = "Enter password first"
					return taskActionNone, ""
				}
				pwBytes := t.pw.TakeAndClear()
				t.needAuth.Mode = AuthVerifying
				t.needAuth.ErrorText = ""
				t.needAuth.HintText = ""
				if t.handle != nil && t.handle.SendAuth != nil {
					t.handle.SendAuth(AuthResponse{Password: pwBytes})
				} else {
					clear(pwBytes)
				}
				return taskActionNone, ""
			}
			if cancelled {
				t.cancelAuth()
				return taskActionNone, ""
			}
			if t.pw.Len() > 0 && t.needAuth.HintText != "" {
				t.needAuth.HintText = ""
			}
			return taskActionNone, ""
		}
		switch msg.Type {
		case tea.KeyEsc, tea.KeyCtrlC:
			t.cancelAuth()
		}
		return taskActionNone, ""
	}

	key := msg.String()

	// Phase 1: Live execution
	if t.done == nil {
		if t.expanded {
			logViewH := t.resolvedExpandedLogViewH(totalH)
			maxScroll := maxInt(0, len(t.logLines)-logViewH)
			if scrollOffset(&t.logScroll, maxScroll, maxInt(4, logViewH/2), key) {
				t.followTail = t.logScroll >= maxScroll
				return taskActionNone, ""
			}
		}
		switch key {
		case "l", "L":
			t.expanded = !t.expanded
			if t.expanded {
				t.followTail = true
				t.logScroll = maxInt(0, len(t.logLines)-1)
			}
			return taskActionNone, ""
		case "ctrl+c":
			if t.uninterruptible {
				t.guardNotice = "Locked — Completing rollback safely — do not interrupt"
				return taskActionNone, ""
			}
			t.requestCancel()
			return taskActionNone, ""
		case "q":
			if t.uninterruptible {
				t.guardNotice = "Locked — Completing rollback safely — do not interrupt"
				return taskActionNone, ""
			}
			return taskActionNone, ""
		}
		return taskActionNone, ""
	}

	// Phase 2: Completion (Success / Failure / Cancelled)
	if t.expanded {
		logViewH := t.resolvedExpandedLogViewH(totalH)
		maxScroll := maxInt(0, len(t.logLines)-logViewH)
		if scrollOffset(&t.logScroll, maxScroll, maxInt(4, logViewH/2), key) {
			t.followTail = t.logScroll >= maxScroll
			return taskActionNone, ""
		}
	}

	switch key {
	case "l", "L":
		t.expanded = !t.expanded
		if t.expanded {
			t.followTail = true
			t.logScroll = maxInt(0, len(t.logLines)-1)
		}
		return taskActionNone, ""
	case "esc", "enter", "q", "ctrl+c":
		t.clearSecrets()
		return taskActionClose, ""
	case "r", "R":
		if t.req.Kind == TaskUnpin && t.done.Err == nil && t.phase != PhaseFailed && t.phase != PhaseCancelled && t.done.RetryStepID != "" {
			return taskActionRetryStep, t.done.RetryStepID
		}
		if t.phase == PhaseCancelled || t.done.Err != nil || t.phase == PhaseFailed {
			return taskActionRetry, ""
		}
	case "y", "Y":
		if t.phase != PhaseCancelled && (t.done.Err != nil || t.phase == PhaseFailed) {
			return taskActionCopyError, t.errorCopyPayload()
		}
	}
	return taskActionNone, ""
}

func (t *taskModalState) cancelAuth() {
	t.clearSecrets()
	t.cancelRequested = true
	if t.handle != nil && t.handle.SendAuth != nil {
		t.handle.SendAuth(AuthResponse{Cancelled: true})
	}
	if t.handle != nil && t.handle.Cancel != nil {
		t.handle.Cancel()
	} else if t.ctxCancel != nil {
		t.ctxCancel()
	}
}

func (t *taskModalState) errorCopyPayload() string {
	var parts []string
	if t.done != nil && t.done.Err != nil {
		parts = append(parts, "Error: "+t.done.Err.Error())
	}
	if len(t.logLines) > 0 {
		start := maxInt(0, len(t.logLines)-10)
		parts = append(parts, strings.Join(t.logLines[start:], "\n"))
	}
	return strings.Join(parts, "\n")
}

func (t *taskModalState) handleMouse(msg tea.MouseMsg, theme Theme, w, totalH, marginCols int) (taskModalAction, string) {
	if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
		if t.expanded && t.needAuth == nil {
			logViewH := t.resolvedExpandedLogViewH(totalH)
			maxScroll := maxInt(0, len(t.logLines)-logViewH)
			dir := "up"
			if msg.Button == tea.MouseButtonWheelDown {
				dir = "down"
			}
			if scrollOffset(&t.logScroll, maxScroll, 4, dir) {
				t.followTail = t.logScroll >= maxScroll
			}
		}
		return taskActionNone, ""
	}
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return taskActionNone, ""
	}
	rect := taskModalRect(t, theme, w, totalH)
	relX := msg.X - marginCols
	id, inside := rect.HitTest(relX, msg.Y)
	if !inside {
		// Click outside closes only when finished; no-op while running or during Auth.
		if t.done != nil {
			t.clearSecrets()
			return taskActionClose, ""
		}
		return taskActionNone, ""
	}
	switch id {
	case "auth:submit":
		return t.handleKey(tea.KeyMsg{Type: tea.KeyEnter}, totalH)
	case "auth:cancel":
		return t.handleKey(tea.KeyMsg{Type: tea.KeyEsc}, totalH)
	case "task:logs":
		return t.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}, totalH)
	case "task:cancel":
		return t.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC}, totalH)
	case "task:close":
		t.clearSecrets()
		return taskActionClose, ""
	case "task:retry":
		return t.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}, totalH)
	case "task:copy":
		return t.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}, totalH)
	}
	return taskActionNone, ""
}

func taskModalRect(t *taskModalState, theme Theme, w, totalH int) ModalRect {
	fg, hits := RenderTaskModal(t, theme, w, totalH)
	fgLines := strings.Split(fg, "\n")
	fgW := minInt(w, maxVisualWidth(fgLines))
	fgH := minInt(totalH, len(fgLines))
	x := maxInt(0, (w-fgW)/2)
	y := maxInt(0, (totalH-fgH)/2)
	shifted := make([]HitBox, len(hits))
	for i, hb := range hits {
		hb.X += x
		hb.Y += y
		shifted[i] = hb
	}
	return ModalRect{X: x, Y: y, W: fgW, H: fgH, HitBoxes: shifted}
}

func taskExpandedLogViewH(totalH int) int {
	sheetH := minInt(totalH, maxInt(12, totalH*90/100))
	innerTargetH := maxInt(6, sheetH-4)
	return maxInt(2, innerTargetH-5)
}
