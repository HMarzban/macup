package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	id              int
	req             TaskRequest
	handle          *TaskHandle
	ctxCancel       context.CancelFunc
	startedAt       time.Time
	finishedAt      time.Time
	spinFrame       int
	phase           TaskPhase
	sawAuth         bool
	sawPrepare      bool
	itemIndex       int
	itemTotal       int
	itemLabel       string
	statusLine      string
	logLines        []string
	totalLogCount   int
	noiseFolded     int
	uninterruptible bool
	guardNotice     string
	needAuth        *AuthPromptReq
	pw              *PasswordBuf
	done            *TaskOutcome
	reconciled      bool
	expanded        bool
	logScroll       int
	followTail      bool
	cancelRequested bool
}

func newTaskModalState(id int, req TaskRequest, handle *TaskHandle, ctxCancel context.CancelFunc) *taskModalState {
	return &taskModalState{
		id:         id,
		req:        req,
		handle:     handle,
		ctxCancel:  ctxCancel,
		startedAt:  time.Now(),
		phase:      PhaseFetch,
		pw:         NewPasswordBuf(),
		followTail: true,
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
				t.done = &TaskOutcome{Kind: t.req.Kind, Summary: "Task cancelled"}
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
				pwBytes := t.pw.TakeAndClear()
				t.needAuth.Mode = AuthVerifying
				t.needAuth.ErrorText = ""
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
			logViewH := taskExpandedLogViewH(totalH)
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
				t.guardNotice = "Completing rollback safely — do not interrupt"
				return taskActionNone, ""
			}
			t.requestCancel()
			return taskActionNone, ""
		case "q":
			if t.uninterruptible {
				t.guardNotice = "Completing rollback safely — do not interrupt"
				return taskActionNone, ""
			}
			return taskActionNone, ""
		}
		return taskActionNone, ""
	}

	// Phase 2: Completion (Success / Failure / Cancelled)
	if t.expanded {
		logViewH := taskExpandedLogViewH(totalH)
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
		if t.req.Kind == TaskUnpin && t.done.Err == nil && t.phase != PhaseCancelled && t.done.RetryStepID != "" {
			return taskActionRetryStep, t.done.RetryStepID
		}
		if t.done.Err != nil || t.phase == PhaseFailed || t.phase == PhaseCancelled {
			return taskActionRetry, ""
		}
	case "y", "Y":
		if t.done.Err != nil || t.phase == PhaseFailed {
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
			logViewH := taskExpandedLogViewH(totalH)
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
	sheetH := maxInt(12, totalH*90/100)
	if sheetH > totalH {
		sheetH = totalH
	}
	return maxInt(3, sheetH-10)
}

var taskDefaultTitles = map[TaskKind]string{
	TaskAdopt:    "Adopt App",
	TaskUpgrade:  "Apply Upgrade",
	TaskMigrate:  "Migrate Package",
	TaskRollback: "Offline Rollback",
	TaskRetry:    "Retry Step",
	TaskUnpin:    "Unpin Formula",
}

var taskDefaultSummaries = map[TaskKind]string{
	TaskAdopt:    "Adoption complete",
	TaskUpgrade:  "Upgrade complete",
	TaskMigrate:  "Migration complete",
	TaskRollback: "Rollback complete",
	TaskRetry:    "Retry complete",
	TaskUnpin:    "Unpinned formula",
}

var taskPhaseRank = map[TaskPhase]int{
	PhaseAuth: 0, PhasePrepare: 1, PhaseFetch: 2, PhaseInstall: 3, PhaseVerify: 4, PhaseDone: 5,
}

func defaultTaskTitle(req TaskRequest) string {
	if s := strings.TrimSpace(req.Title); s != "" {
		return s
	}
	return fallbackStr(taskDefaultTitles[req.Kind], "Running Task")
}

func defaultTaskSummary(req TaskRequest) string {
	return fallbackStr(taskDefaultSummaries[req.Kind], "Task complete")
}

func phaseOrder(p TaskPhase) int {
	if r, ok := taskPhaseRank[p]; ok {
		return r
	}
	return 2
}

func rollbackGuardText(ascii bool) string {
	if ascii {
		return "Completing rollback safely - do not interrupt"
	}
	return "Completing rollback safely — do not interrupt"
}

func pickASCII(ascii bool, uni, asc string) string {
	if ascii {
		return asc
	}
	return uni
}

func renderTaskStepper(t *taskModalState, iw int, theme Theme) string {
	ascii := theme.IsASCII()
	type stepNode struct {
		phase TaskPhase
		label string
	}
	var nodes []stepNode
	if t.sawAuth {
		nodes = append(nodes, stepNode{PhaseAuth, "Auth"})
	}
	if t.sawPrepare {
		nodes = append(nodes, stepNode{PhasePrepare, "Prepare"})
	}
	nodes = append(nodes, stepNode{PhaseFetch, "Fetch"}, stepNode{PhaseInstall, "Install"}, stepNode{PhaseVerify, "Verify"})

	curOrd := phaseOrder(t.phase)
	allDone, failed := t.phase == PhaseDone, t.phase == PhaseFailed
	parts := make([]string, 0, len(nodes))
	for i, n := range nodes {
		nOrd := phaseOrder(n.phase)
		var g, lbl string
		switch {
		case allDone || nOrd < curOrd:
			g, lbl = theme.Green.Render(pickASCII(ascii, "●", "*")), theme.Dim.Render(n.label)
		case failed && i == len(nodes)-1:
			g, lbl = theme.RedBold.Render(pickASCII(ascii, "✗", "x")), theme.RedBold.Render(n.label)
		case !failed && t.phase != PhaseCancelled && nOrd == curOrd:
			g, lbl = theme.CyanBold.Render(pickASCII(ascii, "◉", ">")), theme.Bold.Render(n.label)
		default:
			g, lbl = theme.Subtle.Render(pickASCII(ascii, "○", "o")), theme.Subtle.Render(n.label)
		}
		parts = append(parts, g+" "+lbl)
	}
	return TruncateStyled(strings.Join(parts, theme.Subtle.Render(pickASCII(ascii, " ─── ", " --- "))), iw, ascii)
}

func taskModalButtons(t *taskModalState, iw int, theme Theme) (string, []HitBox) {
	ascii := theme.IsASCII()
	logsLbl := fmt.Sprintf("Logs (%d)", t.totalLogCount)
	if t.expanded {
		logsLbl = "Collapse"
	}
	var btns []modalBtnSpec
	var rightOverride string
	switch {
	case t.done == nil:
		btns = append(btns, modalBtnSpec{id: "task:logs", key: "l", label: logsLbl})
		if t.uninterruptible {
			rightOverride = theme.YellowB.Render(ClipRunes(rollbackGuardText(ascii), maxInt(16, iw-18), ascii))
		} else if t.cancelRequested {
			rightOverride = theme.Dim.Render("Cancelling...")
		} else {
			btns = append(btns, modalBtnSpec{id: "task:cancel", key: "Ctrl+C", label: "Cancel"})
		}
	case t.done.Err != nil || t.phase == PhaseFailed:
		btns = []modalBtnSpec{
			{id: "task:retry", key: "r", label: "Retry", accent: true},
			{id: "task:copy", key: "y", label: "Copy error"},
			{id: "task:logs", key: "l", label: logsLbl},
			{id: "task:close", key: "Esc", label: "Close"},
		}
	case t.phase == PhaseCancelled:
		btns = []modalBtnSpec{
			{id: "task:retry", key: "r", label: "Retry", accent: true},
			{id: "task:logs", key: "l", label: logsLbl},
			{id: "task:close", key: "Enter/Esc", label: "Close"},
		}
	case t.req.Kind == TaskUnpin && t.done.RetryStepID != "":
		btns = []modalBtnSpec{
			{id: "task:retry", key: "r", label: "Retry step", accent: true},
			{id: "task:logs", key: "l", label: logsLbl},
			{id: "task:close", key: "Enter/Esc", label: "Done"},
		}
	default:
		btns = []modalBtnSpec{
			{id: "task:logs", key: "l", label: logsLbl},
			{id: "task:close", key: "Enter/Esc", label: "Done", accent: true},
		}
	}
	footerLine, relHits := renderModalButtonBar(btns, iw, theme)
	if rightOverride != "" && len(btns) == 1 {
		leftBtn := theme.RenderKeyHint(btns[0].key, btns[0].label, btns[0].accent)
		if lipgloss.Width(leftBtn)+lipgloss.Width(rightOverride)+2 <= iw {
			return FitLineLeftRight(leftBtn, rightOverride, iw), relHits
		}
		return rightOverride, nil
	}
	return footerLine, relHits
}

// RenderTaskModal renders modalTask across Phase 0 (inline Auth), Phase 1 (live compact / expanded),
// and Phase 2 (calm green success summary / auto-expanded red failure sheet).
func RenderTaskModal(t *taskModalState, theme Theme, w, totalH int) (string, []HitBox) {
	if t == nil {
		return "", nil
	}
	ascii := theme.IsASCII()
	ic := theme.Icons
	if t.needAuth != nil && t.done == nil {
		return RenderAuthBox(*t.needAuth, t.pw, t.spinnerStr(ascii), theme)
	}

	title := SanitizeText(defaultTaskTitle(t.req), ascii)
	durTxt := fmt.Sprintf("%.1fs", maxFloat64(0.1, t.elapsed().Seconds()))
	meta := durTxt
	if t.itemTotal > 1 && t.itemIndex > 0 {
		meta = fmt.Sprintf("%d/%d · %s", t.itemIndex, t.itemTotal, durTxt)
	}

	bdrS, bdrC, titlePrefix := theme.BorderFocus, theme.BorderFocusC, ic.StatusRunning
	switch {
	case t.done != nil && (t.done.Err != nil || t.phase == PhaseFailed):
		bdrS, bdrC, titlePrefix = theme.BorderDanger, theme.BorderDangC, ic.StatusFail
	case t.phase == PhaseCancelled:
		bdrS, bdrC, titlePrefix = theme.BorderWarn, theme.BorderWarnC, ic.StatusWarn
	case t.done != nil:
		bdrS, bdrC, titlePrefix = theme.BorderOK, theme.BorderOKC, ic.StatusOK
	case t.uninterruptible:
		bdrS, bdrC, titlePrefix = theme.BorderWarn, theme.BorderWarnC, ic.Rollback
	}

	mw := taskCompactWidth
	if t.expanded {
		mw = maxInt(taskCompactWidth, w*90/100)
		if mw > w-4 && w > 4 {
			mw = w - 4
		}
	}
	if mw > w {
		mw = maxInt(28, w)
	}
	iw := CardInnerWidth(mw, theme)
	padLeft := 1 + CardPadX(mw, theme)
	hdrRows := CardHeaderRows(theme)

	footerLine, relHits := taskModalButtons(t, iw, theme)
	noiseLine := ""
	if t.noiseFolded > 0 {
		badge := fmt.Sprintf("%d tap %s folded", t.noiseFolded, pluralWord(t.noiseFolded, "warning", "warnings"))
		noiseLine = theme.Subtle.Render(SanitizeText(badge, ascii))
	}
	stepperLine := renderTaskStepper(t, iw, theme)

	if t.expanded {
		sheetH := minInt(totalH, maxInt(12, totalH*90/100))
		innerTargetH := maxInt(6, sheetH-CardChromeRows(theme))
		var body []string
		if t.done != nil && (t.done.Err != nil || t.phase == PhaseFailed) {
			errText := "Task failed"
			if t.done.Err != nil {
				errText = t.done.Err.Error()
			}
			body = append(body, theme.RedBold.Render("Error: ")+theme.Red.Render(ClipRunes(SanitizeText(errText, ascii), maxInt(12, iw-7), ascii)))
		} else if t.done != nil {
			sum := fallbackStr(strings.TrimSpace(t.done.Summary), defaultTaskSummary(t.req))
			st := state.StatusOK
			if t.phase == PhaseCancelled {
				st = state.StatusWarn
			}
			g, gs := theme.StatusGlyph(st)
			body = append(body, gs.Render(g)+"  "+theme.Bold.Render(ClipRunes(SanitizeText(sum, ascii), maxInt(12, iw-3), ascii)))
		} else {
			body = append(body, stepperLine)
		}

		subRow := noiseLine
		if t.uninterruptible {
			subRow = theme.YellowB.Render(ClipRunes(rollbackGuardText(ascii), iw, ascii))
		} else if t.done == nil && t.statusLine != "" {
			st := theme.CyanBold.Render(t.spinnerStr(ascii)) + "  " + theme.Dim.Render(ClipRunes(t.statusLine, maxInt(12, iw-3), ascii))
			if noiseLine != "" && lipgloss.Width(st)+lipgloss.Width(noiseLine)+2 <= iw {
				subRow = FitLineLeftRight(st, noiseLine, iw)
			} else {
				subRow = st
			}
		}
		if subRow != "" {
			body = append(body, subRow)
		}
		body = append(body, RenderHairline(theme, iw))

		logViewH := maxInt(2, innerTargetH-len(body)-2)
		if len(t.logLines) == 0 {
			body = append(body, theme.Dim.Render("  (no log output yet)"))
			for i := 1; i < logViewH; i++ {
				body = append(body, "")
			}
		} else {
			maxScroll := maxInt(0, len(t.logLines)-logViewH)
			start := clampScroll(t.logScroll, len(t.logLines), logViewH)
			if t.followTail {
				start = maxScroll
			}
			for i := 0; i < logViewH; i++ {
				if idx := start + i; idx < len(t.logLines) {
					body = append(body, ColorizeLogLine(t.logLines[idx], iw, "", theme))
				} else {
					body = append(body, "")
				}
			}
		}

		body = append(body, RenderHairline(theme, iw))
		footerRowIdx := len(body)
		body = append(body, footerLine)
		card := RenderTitledCard(IconPrefix(titlePrefix, title), meta, body, mw, len(body), bdrS, bdrC, theme)
		return card, shiftTaskHits(relHits, padLeft, hdrRows+footerRowIdx)
	}

	var statusRow, infoRow, itemRow string
	if t.done != nil {
		sum := fallbackStr(strings.TrimSpace(t.done.Summary), defaultTaskSummary(t.req))
		if t.phase == PhaseCancelled {
			g, gs := theme.StatusGlyph(state.StatusWarn)
			statusRow = gs.Render(g) + "  " + theme.YellowB.Render(ClipRunes(SanitizeText(sum, ascii), maxInt(12, iw-3), ascii))
		} else if t.done.Err != nil || t.phase == PhaseFailed {
			errText := strings.TrimSpace(t.done.Summary)
			if errText == "" && t.done.Err != nil {
				errText = t.done.Err.Error()
			}
			errText = fallbackStr(errText, "Task failed")
			g, gs := theme.StatusGlyph(state.StatusFail)
			statusRow = gs.Render(g) + "  " + theme.RedBold.Render(ClipRunes(SanitizeText(errText, ascii), maxInt(12, iw-3), ascii))
		} else {
			g, gs := theme.StatusGlyph(state.StatusOK)
			statusRow = gs.Render(g) + "  " + theme.GreenBold.Render(ClipRunes(SanitizeText(sum, ascii), maxInt(12, iw-3), ascii))
		}
		if t.req.Kind == TaskUnpin && t.done.RetryStepID != "" && t.done.Err == nil && t.phase != PhaseFailed && t.phase != PhaseCancelled {
			infoRow = theme.Dim.Render(ClipRunes("Press [r] to retry "+SanitizeText(t.done.RetryStepID, ascii)+" now.", iw, ascii))
		} else if noiseLine != "" {
			infoRow = noiseLine
		} else if t.done.Err != nil || t.phase == PhaseFailed {
			infoRow = theme.Subtle.Render(fmt.Sprintf("Failed in %s · %d log %s", durTxt, t.totalLogCount, pluralWord(t.totalLogCount, "line", "lines")))
		} else {
			infoRow = theme.Subtle.Render(fmt.Sprintf("Completed in %s · %d log %s", durTxt, t.totalLogCount, pluralWord(t.totalLogCount, "line", "lines")))
		}
	} else {
		stTxt := fallbackStr(t.statusLine, "Working...")
		statusRow = theme.CyanBold.Render(t.spinnerStr(ascii)) + "  " + theme.Bold.Render(ClipRunes(stTxt, maxInt(12, iw-3), ascii))
		if t.itemLabel != "" {
			lbl := t.itemLabel
			if t.itemTotal > 1 {
				lbl = fmt.Sprintf("[%d/%d] %s", t.itemIndex, t.itemTotal, t.itemLabel)
			}
			itemRow = theme.Dim.Render(ClipRunes(lbl, iw, ascii))
		}
		if t.uninterruptible || t.guardNotice != "" {
			msg := fallbackStr(t.guardNotice, rollbackGuardText(ascii))
			if ascii {
				msg = rollbackGuardText(true)
			}
			infoRow = theme.YellowB.Render(ClipRunes(msg, iw, ascii))
		} else if noiseLine != "" {
			infoRow = noiseLine
		}
	}

	body := []string{stepperLine, itemRow, statusRow, infoRow, RenderHairline(theme, iw), footerLine}
	footerRowIdx := 5
	if ascii {
		body = []string{stepperLine, itemRow, statusRow, infoRow, "", "", RenderHairline(theme, iw), footerLine}
		footerRowIdx = 7
	}
	card := RenderTitledCard(IconPrefix(titlePrefix, title), meta, body, mw, len(body), bdrS, bdrC, theme)
	return card, shiftTaskHits(relHits, padLeft, hdrRows+footerRowIdx)
}

func shiftTaskHits(relHits []HitBox, padLeft, footerY int) []HitBox {
	if len(relHits) == 0 {
		return nil
	}
	hits := make([]HitBox, 0, len(relHits))
	for _, hb := range relHits {
		hits = append(hits, HitBox{
			ID: hb.ID,
			X:  padLeft + hb.X,
			Y:  footerY,
			W:  hb.W,
			H:  1,
		})
	}
	return hits
}

func maxFloat64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
