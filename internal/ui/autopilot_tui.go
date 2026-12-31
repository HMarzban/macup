package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// GuardRow describes one live macOS environment check shown in the Autopilot Guard Matrix.
type GuardRow struct {
	ID     string // "power" | "thermal" | "network" | "calls" | "disk" | "load"
	Label  string
	Value  string
	OK     bool
	Detail string
}

// AutopilotSnapshot is a decoupled pure-data snapshot injected into AutopilotModel & Overview Pulse
// so internal/ui never imports internal/automate or internal/providers.
type AutopilotSnapshot struct {
	Installed    bool
	Loaded       bool
	Paused       bool
	Mode         string // "off" | "prefetch" | "smart-apply"
	Cadence      string // e.g. "every 6h" | "daily 08:30"
	NextRun      string // e.g. "14:30" | "in 2h"
	LastRun      string // e.g. "12m ago"
	GuardsClear  bool
	GuardReason  string
	Guards       []GuardRow
	Staged       []state.StagedCask
	Rollbacks    []*state.RollbackRecord
	Quarantined  []state.QuarantineEntry
	Pending      *state.PendingStatus
	Rules        *state.RuleSet
	PinnedCount  int
	NotifyPolicy string // "actionable" | "critical" | "weekly" | "off"
	QuietHours   string // e.g. "22:00-08:00"
	PlistPath    string
	LogPath      string
}

// AutopilotActions injects executable control callbacks from cmd/macup into AutopilotModel.
type AutopilotActions struct {
	Refresh     func() AutopilotSnapshot
	SetMode     func(mode string) (string, error)
	TogglePause func(pause bool) (string, error)
	RunNow      func() (string, error)
	// FlushCandidates lists the downloaded updates to confirm; StartFlushTask
	// applies only the ones the user kept.
	FlushCandidates func() []CachedUpgradeTarget
	StartFlushTask  func(ctx context.Context, targets []CachedUpgradeTarget) (*TaskHandle, error)
}

// AutopilotIntent signals overlay transitions requested by AutopilotModel inside ReportModel.
type AutopilotIntent int

const (
	AutopilotNone AutopilotIntent = iota
	AutopilotClose
	AutopilotOpenSettings
	AutopilotOpenRollback
	AutopilotFlushCached
)

var autopilotModes = []string{"off", "prefetch", "smart-apply"}

// AutopilotModel drives both standalone `macup autopilot` and the in-report [P] Control Plane overlay.
type AutopilotModel struct {
	theme      Theme
	snap       AutopilotSnapshot
	actions    AutopilotActions
	standalone bool
	width      int
	height     int
	statusMsg  string
	statusWarn bool
	quitting   bool
	showArcade bool
	arcade     ArcadeGame
	brandTap   brandTapTracker
	taskModal  *taskModalState
	taskSeq    int
	review     confirmState // open batch dialog, kind confirmNone when closed
	flushable  bool         // downloaded updates are waiting
	// checkSession marks an overlay opened from a check report.
	checkSession bool

	modeCursor  string // highlighted mode, "" when on the current one
	confirmMode string // mode waiting for y
}

// NewAutopilotModel constructs the interactive Autopilot Control Plane.
func NewAutopilotModel(snap AutopilotSnapshot, theme Theme, standalone bool, actions AutopilotActions) AutopilotModel {
	if snap.Mode == "" {
		snap.Mode = "prefetch"
	} else {
		snap.Mode = config.NormalizeScheduleMode(snap.Mode)
	}
	return AutopilotModel{
		theme:      theme,
		snap:       snap,
		actions:    actions,
		standalone: standalone,
		width:      118,
		height:     36,
		flushable:  standalone && hasFlushCandidates(actions),
	}
}

func (a AutopilotModel) Init() tea.Cmd { return nil }

// Snapshot returns the current live AutopilotSnapshot held by the model.
func (a AutopilotModel) Snapshot() AutopilotSnapshot { return a.snap }

// ActiveTask returns the currently open foreground flush task handle, if any,
// so the host can drain Events and wait on Done before process exit.
func (a AutopilotModel) ActiveTask() *TaskHandle {
	if a.taskModal != nil && a.taskModal.handle != nil {
		return a.taskModal.handle
	}
	return nil
}

func (a *AutopilotModel) setStatus(msg string, warn bool) {
	a.statusMsg = msg
	a.statusWarn = warn
}

func (a *AutopilotModel) refresh() {
	if a.actions.Refresh != nil {
		next := a.actions.Refresh()
		if next.Mode != "" {
			next.Mode = config.NormalizeScheduleMode(next.Mode)
		}
		a.snap = next
		a.flushable = a.standalone && hasFlushCandidates(a.actions)
	}
}

func hasFlushCandidates(actions AutopilotActions) bool {
	return actions.StartFlushTask != nil && actions.FlushCandidates != nil && len(actions.FlushCandidates()) > 0
}

func (a *AutopilotModel) applyMode(target string) {
	target = config.NormalizeScheduleMode(target)
	if target == a.snap.Mode && a.snap.Installed {
		return
	}
	if a.actions.SetMode != nil {
		msg, err := a.actions.SetMode(target)
		if err != nil {
			a.setStatus("Mode switch failed: "+err.Error(), true)
			return
		}
		a.snap.Mode = target
		if target == "off" {
			a.snap.Paused = false
		}
		a.refresh()
		if msg == "" {
			msg = "Autopilot mode set to " + target
		}
		a.setStatus(msg, false)
		return
	}
	a.snap.Mode = target
	a.setStatus("Autopilot mode set to "+target, false)
}

func (a *AutopilotModel) togglePause() {
	wantPause := !a.snap.Paused
	if a.actions.TogglePause != nil {
		msg, err := a.actions.TogglePause(wantPause)
		if err != nil {
			a.setStatus("Pause toggle failed: "+err.Error(), true)
			return
		}
		a.snap.Paused = wantPause
		a.refresh()
		if msg == "" {
			if wantPause {
				msg = "Autopilot paused"
			} else {
				msg = "Autopilot resumed"
			}
		}
		a.setStatus(msg, false)
		return
	}
	a.snap.Paused = wantPause
	if wantPause {
		a.setStatus("Autopilot paused", false)
	} else {
		a.setStatus("Autopilot resumed", false)
	}
}

// HandleKey processes keys in both standalone and overlay modes.
func (a *AutopilotModel) HandleKey(msg tea.KeyMsg) (AutopilotIntent, string) {
	before := a.statusMsg
	if a.handleModeKey(msg.String()) {
		if a.statusMsg == before {
			return AutopilotNone, ""
		}
		return AutopilotNone, a.statusMsg
	}
	switch msg.String() {
	case "esc", "q", "ctrl+c":
		return AutopilotClose, ""
	case "p", " ":
		a.togglePause()
		return AutopilotNone, a.statusMsg
	case "r":
		if a.actions.RunNow != nil {
			out, err := a.actions.RunNow()
			if err != nil {
				a.setStatus("Run-now failed: "+err.Error(), true)
			} else {
				a.refresh()
				a.setStatus(fallbackStr(out, "Triggered Autopilot pass in background"), false)
			}
		} else {
			a.setStatus("Run 'macup schedule run-now' from your shell", false)
		}
		return AutopilotNone, a.statusMsg
	case "g":
		a.refresh()
		a.setStatus("Re-probed macOS environment guards", false)
		return AutopilotNone, a.statusMsg
	case "U":
		return AutopilotFlushCached, ""
	case "S":
		return AutopilotOpenSettings, ""
	case "b":
		return AutopilotOpenRollback, ""
	}
	return AutopilotNone, ""
}

// HandleMouse supports clicking mode pills directly and clicking the status pill to pause/resume.
func (a *AutopilotModel) HandleMouse(x, y, bodyTopY, w, bodyH int) (AutopilotIntent, string) {
	mw := autopilotModalWidth(w)
	padLeft := 0
	if mw < w {
		padLeft = (w - mw) / 2
	}
	relX := x - ShellMarginCols(a.width) - padLeft
	if relX < 0 || relX >= mw {
		return AutopilotNone, ""
	}
	contentY := y - bodyTopY - CardHeaderRows(a.theme)
	// Row 0 inside card is the segmented Mode Bar: `[ off ]  [ prefetch ]  [ smart-apply ]   ... [STATUS]`
	if contentY == 0 {
		padX := CardPadX(mw, a.theme)
		innerX := relX - 1 - padX
		iw := CardInnerWidth(mw, a.theme)
		if innerX >= iw-14 && innerX < iw {
			a.togglePause()
			return AutopilotNone, a.statusMsg
		}
		pos := 0
		for _, mName := range autopilotModes {
			segW := lipgloss.Width(a.theme.RenderPill(mName, a.theme.PillTag))
			if innerX >= pos && innerX < pos+segW {
				a.chooseMode(mName)
				return AutopilotNone, a.statusMsg
			}
			pos += segW + 1
		}
	}
	return AutopilotNone, ""
}

// openReview asks before applying: the same dialog and rules as the report.
func (a *AutopilotModel) openReview() {
	var targets []CachedUpgradeTarget
	if a.actions.StartFlushTask != nil && a.actions.FlushCandidates != nil {
		targets = a.actions.FlushCandidates()
	}
	if len(targets) == 0 {
		a.setStatus("No cached updates ready to apply", false)
		return
	}
	a.review = confirmState{kind: confirmBatchCached, cachedTargets: targets}
}

func (a AutopilotModel) handleReviewKey(key string) (tea.Model, tea.Cmd) {
	switch {
	case a.review.reviewKey(key):
	case key == "esc" || key == "n" || key == "N" || key == "q":
		a.review = confirmState{}
	case key == "y" || key == "Y":
		if targets := includedTargets(a.review.cachedTargets); len(targets) > 0 {
			a.review = confirmState{}
			return a, a.startFlushTask(targets)
		}
	case key == "ctrl+c":
		a.quitting = true
		return a, tea.Quit
	}
	return a, nil
}

// handleReviewMouse keeps every click with the open dialog, as the report does:
// its rows and buttons answer, a click outside closes it, and nothing reaches
// the screen behind.
func (a AutopilotModel) handleReviewMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return a, nil
	}
	w := ShellWidth(a.width)
	_, rect := a.withReview(a.baseFrame(w), w)
	id, inside := rect.HitTest(msg.X-ShellMarginCols(a.width), msg.Y)
	switch {
	case !inside, id == "confirm:no":
		a.review = confirmState{}
	case id == "confirm:yes":
		return a.handleReviewKey("y")
	case id == "review:toggle":
		a.review.reviewKey("space")
	default:
		if row, ok := strings.CutPrefix(id, "review:"); ok {
			if n, err := strconv.Atoi(row); err == nil {
				a.review.reviewCur = n
				a.review.reviewKey("space")
			}
		}
	}
	return a, nil
}

// withReview draws the confirmation over frame. View and the mouse share it, so
// a click lands on what is drawn.
func (a AutopilotModel) withReview(frame string, w int) (string, ModalRect) {
	totalH := max(strings.Count(frame, "\n")+1, a.height-2)
	review := a.review
	review.checkNote = a.checkSession
	fg, hits := RenderPromptModal(review, a.theme, w)
	return compositeModalWithHits(frame, fg, hits, w, totalH, a.theme.BackdropDeep, a.theme.IsASCII())
}

func (a *AutopilotModel) startFlushTask(targets []CachedUpgradeTarget) tea.Cmd {
	if a.actions.StartFlushTask == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	handle, err := a.actions.StartFlushTask(ctx, targets)
	if err != nil || handle == nil {
		cancel()
		msg := "Failed to apply cached updates"
		if err != nil {
			msg = "Apply failed: " + err.Error()
		}
		a.setStatus(msg, true)
		return nil
	}
	a.taskSeq++
	req := TaskRequest{
		Kind:          TaskUpgrade,
		Title:         "Apply Cached Updates",
		CachedTargets: targets,
	}
	a.taskModal = newTaskModalState(a.taskSeq, req, handle, cancel)
	return tea.Batch(
		waitTaskEventCmd(a.taskModal.id, handle.Events),
		taskSpinTickCmd(a.taskModal.id),
	)
}

func (a AutopilotModel) frameHeight() int {
	return maxInt(12, a.height-7) + 6
}

func (a AutopilotModel) applyAutopilotTaskAction(act taskModalAction, arg string) (AutopilotModel, tea.Cmd) {
	switch act {
	case taskActionClose:
		if a.taskModal != nil {
			a.taskModal.clearSecrets()
			a.taskModal.releaseCtx()
			a.taskModal = nil
		}
		return a, nil
	case taskActionRetry:
		var targets []CachedUpgradeTarget
		if a.taskModal != nil {
			targets = a.taskModal.req.CachedTargets
			a.taskModal.clearSecrets()
			a.taskModal.releaseCtx()
			a.taskModal = nil
		}
		return a, a.startFlushTask(targets)
	case taskActionCopyError:
		return a, copyToClipboardCmd(arg, "✔ Copied error details to clipboard")
	default:
		return a, nil
	}
}

func (a AutopilotModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if a.taskModal != nil {
		switch msg := msg.(type) {
		case toastMsg:
			a.taskModal.setCopyFeedback(strings.TrimPrefix(msg.text, "✔ "), msg.warn)
			return a, nil
		case taskSpinTickMsg:
			if msg.taskID == a.taskModal.id && a.taskModal.done == nil {
				a.taskModal.spinFrame++
				return a, taskSpinTickCmd(a.taskModal.id)
			}
			return a, nil
		case taskEventMsg:
			if msg.taskID != a.taskModal.id {
				return a, nil
			}
			a.taskModal.applyEvent(msg.ev, msg.closed, a.theme.IsASCII())
			var cmds []tea.Cmd
			if a.taskModal.done != nil && !a.taskModal.reconciled {
				a.taskModal.reconciled = true
				out := a.taskModal.done
				switch {
				case out.Err != nil:
					a.setStatus("Apply failed: "+out.Err.Error(), true)
				case out.BatchCached != nil && len(out.BatchCached.Upgraded) > 0:
					a.setStatus("Applied "+pluralStr(len(out.BatchCached.Upgraded), "cached update", "cached updates"), false)
				case strings.TrimSpace(out.Summary) != "":
					a.setStatus(out.Summary, false)
				default:
					a.setStatus("Cached updates applied", false)
				}
				if a.actions.Refresh != nil {
					refreshFn := a.actions.Refresh
					cmds = append(cmds, func() tea.Msg {
						next := refreshFn()
						if next.Mode != "" {
							next.Mode = config.NormalizeScheduleMode(next.Mode)
						}
						return autopilotRefreshedMsg{snap: next}
					})
				}
			}
			if a.taskModal.done == nil && !msg.closed && a.taskModal.handle != nil {
				cmds = append(cmds, waitTaskEventCmd(a.taskModal.id, a.taskModal.handle.Events))
			}
			return a, tea.Batch(cmds...)
		case tea.KeyMsg:
			act, arg := a.taskModal.handleKey(msg, a.frameHeight())
			return a.applyAutopilotTaskAction(act, arg)
		case tea.MouseMsg:
			act, arg := a.taskModal.handleMouse(msg, a.theme, ShellWidth(a.width), a.frameHeight(), ShellMarginCols(a.width))
			return a.applyAutopilotTaskAction(act, arg)
		}
	}
	switch msg := msg.(type) {
	case taskEventMsg, taskSpinTickMsg:
		return a, nil
	case autopilotRefreshedMsg:
		a.snap = msg.snap
		return a, nil
	case tea.WindowSizeMsg:
		a.width = msg.Width
		a.height = msg.Height
		if a.showArcade {
			a.arcade.Resize(ShellWidth(a.width), maxInt(12, a.height-7))
		}
		return a, nil
	case arcadeTickMsg:
		if a.showArcade && msg.seq == a.arcade.seq {
			a.arcade.Step()
			return a, a.arcade.tickCmd()
		}
		return a, nil
	case tea.MouseMsg:
		if a.showArcade {
			a.arcade.HandleMouse(msg, ShellWidth(a.width), maxInt(12, a.height-7), ShellMarginCols(a.width))
			return a, nil
		}
		if a.review.kind != confirmNone {
			return a.handleReviewMouse(msg)
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			relX := msg.X - ShellMarginCols(a.width)
			if msg.Y == 0 && relX >= 0 && relX < 15 {
				unlock, hint := a.brandTap.tap(a.theme.Icons.Brand)
				if unlock {
					a.arcade = NewArcadeGame()
					a.arcade.Resize(ShellWidth(a.width), maxInt(12, a.height-7))
					a.arcade.seq++
					a.showArcade = true
					a.statusMsg = ""
					return a, a.arcade.tickCmd()
				}
				a.setStatus(hint, false)
				return a, nil
			}
			bodyH := maxInt(12, a.height-7)
			a.HandleMouse(msg.X, msg.Y, 3, ShellWidth(a.width), bodyH)
		}
		return a, nil
	case tea.KeyMsg:
		if a.showArcade {
			closed, quitApp := a.arcade.HandleKey(msg)
			if quitApp {
				a.quitting = true
				return a, tea.Quit
			}
			if closed {
				a.showArcade = false
			}
			return a, nil
		}
		if a.review.kind != confirmNone {
			return a.handleReviewKey(msg.String())
		}
		intent, _ := a.HandleKey(msg)
		switch intent {
		case AutopilotClose:
			a.quitting = true
			return a, tea.Quit
		case AutopilotFlushCached:
			a.openReview()
		}
	}
	return a, nil
}

func autopilotModalWidth(w int) int {
	if w >= 104 {
		return minInt(100, w-4)
	}
	return w
}

func autopilotModeDesc(mode string) string {
	switch config.NormalizeScheduleMode(mode) {
	case "off":
		return "Autopilot off — macup runs only when invoked interactively."
	case "smart-apply":
		return "Auto-applies low-risk CLI & stages pure-.app casks (5m after quit)."
	default:
		return "Downloads updates ahead of time. Installs nothing."
	}
}

func (a AutopilotModel) guardIcon(id string) string {
	ic := a.theme.Icons
	switch id {
	case "power":
		return ic.Battery
	case "thermal":
		return ic.Therm
	case "network":
		return ic.Wifi
	case "calls":
		return ic.Call
	case "disk":
		return ic.Disk
	case "load":
		return ic.CPU
	default:
		return ic.Shield
	}
}

// RenderOverlay renders the Autopilot Control Plane inside an existing bodyH (overlay or standalone).
func (a AutopilotModel) RenderOverlay(w, bodyH int) string {
	t := a.theme
	ascii := t.IsASCII()
	ic := t.Icons
	mw := autopilotModalWidth(w)
	iw := CardInnerWidth(mw, t)

	var lines []string

	// 1. Segmented Mode Bar + right Status Pill
	var modeSegs []string
	for _, mName := range autopilotModes {
		active := strings.EqualFold(a.snap.Mode, mName)
		cursor := a.modeCursor == mName || a.confirmMode == mName
		if t.Mode == ModeColor {
			switch {
			case cursor:
				modeSegs = append(modeSegs, t.RenderPill(mName, t.PillInfo.Underline(true)))
			case active:
				modeSegs = append(modeSegs, t.RenderPill(mName, t.PillAction))
			default:
				modeSegs = append(modeSegs, t.RenderPill(mName, t.PillTag))
			}
		} else {
			switch {
			case cursor:
				modeSegs = append(modeSegs, ">"+mName+"<")
			case active:
				modeSegs = append(modeSegs, "["+strings.ToUpper(mName)+"]")
			default:
				modeSegs = append(modeSegs, " "+mName+" ")
			}
		}
	}
	statusPill := t.RenderPill("ACTIVE", t.PillOK)
	if a.snap.Mode == "off" || (!a.snap.Installed && !a.snap.Loaded) {
		statusPill = t.RenderPill("OFF", t.PillTag)
	} else if a.snap.Paused {
		statusPill = t.RenderPill("PAUSED", t.PillWarn)
	}
	lines = append(lines, FitLineLeftRight(strings.Join(modeSegs, " "), statusPill, iw))
	modeDescIdx := len(lines)
	if help, asking := a.modeHelpLine(); asking {
		for _, l := range wrapText(help, iw, ascii) {
			lines = append(lines, t.YellowB.Render(l))
		}
	} else {
		lines = append(lines, t.Dim.Render(ClipRunes(SanitizeText(help, ascii), iw, ascii)))
	}

	// Cadence & schedule telemetry line (fit cleanly within iw with zero mid-word clipping on 78-col)
	var schedBits []string
	if a.snap.Cadence != "" {
		schedBits = append(schedBits, "cadence: "+a.snap.Cadence)
	}
	if a.snap.NextRun != "" && !a.snap.Paused && a.snap.Mode != "off" {
		schedBits = append(schedBits, "next: "+a.snap.NextRun)
	}
	if a.snap.LastRun != "" {
		schedBits = append(schedBits, "last: "+a.snap.LastRun)
	}
	sep := "  ·  "
	if mw < 86 {
		sep = " · "
	}
	if a.snap.NotifyPolicy != "" {
		np := "notify: " + a.snap.NotifyPolicy
		if a.snap.QuietHours != "" && a.snap.NotifyPolicy != "off" {
			np += " (quiet " + a.snap.QuietHours + ")"
		}
		cand := strings.Join(append(append([]string(nil), schedBits...), np), sep)
		if lipgloss.Width(SanitizeText(cand, ascii)) <= iw {
			schedBits = append(schedBits, np)
		} else if mw >= 86 {
			// Try shorter notify without quiet hours if full version overflows.
			npShort := "notify: " + a.snap.NotifyPolicy
			candShort := strings.Join(append(append([]string(nil), schedBits...), npShort), sep)
			if lipgloss.Width(SanitizeText(candShort, ascii)) <= iw {
				schedBits = append(schedBits, npShort)
			}
		}
	}
	schedIdx := -1
	if len(schedBits) > 0 {
		schedIdx = len(lines)
		lines = append(lines, t.Subtle.Render(ClipRunes(SanitizeText(strings.Join(schedBits, sep), ascii), iw, ascii)))
	}

	// 2. Live macOS Guard Matrix (2x3 when mw >= 72, 1-col when < 72)
	guardHairIdx := len(lines)
	lines = append(lines, RenderHairline(t, iw))
	guardPill := t.RenderPill("ALL GUARDS CLEAR", t.PillSoftOK)
	if !a.snap.GuardsClear && a.snap.GuardReason != "" {
		guardPill = t.RenderPill("DEFERRED: "+ClipRunes(a.snap.GuardReason, 24, ascii), t.PillSoftWarn)
	}
	lines = append(lines, FitLineLeftRight(t.LaneHdr.Render(IconPrefix(ic.Shield, "MACOS ENVIRONMENT GUARDS")), guardPill, iw))

	guards := a.snap.Guards
	if len(guards) == 0 {
		guards = []GuardRow{
			{ID: "power", Label: "Power & LPM", Value: "press [g] to probe", OK: true},
		}
	}
	renderGuardCell := func(g GuardRow, cellW int) string {
		st := state.StatusOK
		valSty := t.Dim
		if !g.OK {
			st = state.StatusWarn
			valSty = t.Yellow
		}
		sg, ss := t.StatusGlyph(st)
		gi := a.guardIcon(g.ID)
		lbl := SanitizeText(g.Label, ascii)
		val := SanitizeText(g.Value, ascii)
		pre := ss.Render(sg) + " "
		if gi != "" && !ascii {
			pre += t.Subtle.Render(gi) + " "
		}
		lblW := 13
		if cellW < 34 {
			lblW = 11
		}
		valW := maxInt(8, cellW-lipgloss.Width(pre)-lblW-1)
		cell := pre + t.Bold.Render(PadRightRunes(lbl, lblW, ascii)) + " " + valSty.Render(ClipRunes(val, valW, ascii))
		return PadRightStyled(cell, cellW)
	}
	if mw >= 72 && len(guards) >= 2 {
		colW := (iw - 2) / 2
		for i := 0; i < len(guards); i += 2 {
			if i+1 < len(guards) {
				lines = append(lines, renderGuardCell(guards[i], colW)+"  "+renderGuardCell(guards[i+1], colW))
			} else {
				lines = append(lines, renderGuardCell(guards[i], colW))
			}
		}
	} else {
		for _, g := range guards {
			lines = append(lines, renderGuardCell(g, iw))
		}
	}

	// 3. Staged Queue, Rollbacks & Rules Summary
	stagedHairIdx := len(lines)
	lines = append(lines, RenderHairline(t, iw))
	stagedHdr := IconPrefix(ic.Cached, "STAGED QUEUE & RULES")
	stagedRight := t.Subtle.Render(fmt.Sprintf("%d staged", len(a.snap.Staged)))
	if len(a.snap.Staged) >= 2 && t.Mode == ModeColor && (!a.standalone || a.flushable) {
		stagedRight = t.RenderKeyHint("U", "apply", true)
	}
	lines = append(lines, FitLineLeftRight(t.LaneHdr.Render(stagedHdr), stagedRight, iw))

	if len(a.snap.Staged) == 0 {
		lines = append(lines, t.Dim.Render("  No GUI casks waiting for app quit — cache is clear."))
	} else {
		maxShow := minInt(3, len(a.snap.Staged))
		if bodyH <= 16 {
			maxShow = minInt(1, len(a.snap.Staged))
		}
		for i := 0; i < maxShow; i++ {
			sc := a.snap.Staged[i]
			nm := fallbackStr(sc.AppName, sc.Token)
			stateTxt := "open (applies 5m after quit)"
			if !sc.ClosedSince.IsZero() {
				stateTxt = fmt.Sprintf("closed %s — ready soon", HumanAge(time.Since(sc.ClosedSince)))
			}
			ver := ColorizeArrows(fmt.Sprintf("%s -> %s", sc.OldVer, sc.NewVer), t, t.Dim)
			row := "  " + t.Bold.Render(SanitizeText(nm, ascii)) + "  " + ver + "  " + t.Subtle.Render(SanitizeText(stateTxt, ascii))
			lines = append(lines, TruncateStyled(row, iw, ascii))
		}
		if len(a.snap.Staged) > maxShow {
			lines = append(lines, t.Subtle.Render(fmt.Sprintf("  +%d more staged", len(a.snap.Staged)-maxShow)))
		}
	}

	// Quarantines / active rollbacks summary (only shown when non-empty)
	activeRB := 0
	for _, rb := range a.snap.Rollbacks {
		if rb.CanRestore() {
			activeRB++
		}
	}
	if activeRB > 0 || len(a.snap.Quarantined) > 0 {
		var rbBits []string
		if activeRB > 0 {
			rbNote := fmt.Sprintf("%d rollback %s available", activeRB, pluralWord(activeRB, "snapshot", "snapshots"))
			if !a.standalone {
				rbNote += " ([b] inspect)"
			}
			rbBits = append(rbBits, rbNote)
		}
		if len(a.snap.Quarantined) > 0 {
			rbBits = append(rbBits, fmt.Sprintf("%d quarantined", len(a.snap.Quarantined)))
		}
		lines = append(lines, "  "+t.Yellow.Render(IconPrefix(ic.Rollback, SanitizeText(strings.Join(rbBits, " · "), ascii))))
	}

	// 1-line rules & rollback scope summary
	snz, autoC, manC := 0, 0, 0
	if a.snap.Rules != nil {
		snz, autoC, manC = a.snap.Rules.ActiveCounts(time.Now())
	}
	ruleLine := fmt.Sprintf("Rules: %d snoozed · %d always-auto · %d manual-only · %d pinned", snz, autoC, manC, a.snap.PinnedCount)
	lines = append(lines, "  "+t.Subtle.Render(ClipRunes(SanitizeText(ruleLine, ascii), iw-2, ascii)))
	lines = append(lines, "  "+t.Subtle.Render(ClipRunes(SanitizeText("Rollback: "+rollbackScopeNote, ascii), iw-2, ascii)))

	statusHairIdx := -1
	if a.standalone && a.statusMsg != "" {
		statusHairIdx = len(lines)
		lines = append(lines, RenderHairline(t, iw))
		sty := t.GreenBold
		if a.statusWarn {
			sty = t.YellowB
		}
		lines = append(lines, sty.Render(ClipRunes(SanitizeText(a.statusMsg, ascii), iw, ascii)))
	}

	// On compact viewports (80x24 -> bodyH <= 16), drop non-essential dividers and secondary
	// copy before RenderTitledCard so the Rollback scope note and bottom border never clip.
	if bodyH <= 16 {
		if a.modeCursor != "" || a.confirmMode != "" {
			modeDescIdx = -1 // the question or the Enter hint must stay
		}
		maxBody := maxInt(1, bodyH-CardChromeRows(t))
		dropAt := func(idx int) {
			if idx < 0 || idx >= len(lines) || len(lines) <= maxBody {
				return
			}
			lines = append(lines[:idx], lines[idx+1:]...)
			for _, p := range []*int{&modeDescIdx, &schedIdx, &guardHairIdx, &stagedHairIdx, &statusHairIdx} {
				if *p > idx {
					*p--
				} else if *p == idx {
					*p = -1
				}
			}
		}
		for _, idxPtr := range []*int{&guardHairIdx, &statusHairIdx, &stagedHairIdx, &modeDescIdx, &schedIdx} {
			if len(lines) <= maxBody {
				break
			}
			dropAt(*idxPtr)
		}
	}

	bdrS, bdrC := t.BorderFocus, t.BorderFocusC
	if a.snap.Paused || (!a.snap.GuardsClear && a.snap.GuardReason != "") {
		bdrS, bdrC = t.BorderWarn, t.BorderWarnC
	}
	meta := a.snap.Mode
	if a.snap.Cadence != "" {
		meta += " · " + a.snap.Cadence
	}
	card := RenderTitledCard(IconPrefix(ic.Autopilot, "Autopilot Control Plane"), meta, lines, mw, 0, bdrS, bdrC, t)

	cardLines := strings.Split(card, "\n")
	padLeft := ""
	if mw < w {
		padLeft = strings.Repeat(" ", (w-mw)/2)
	}
	var out []string
	for _, cl := range cardLines {
		if len(out) >= bodyH {
			break
		}
		out = append(out, padLeft+cl)
	}
	return padToHeight(strings.Join(out, "\n"), bodyH)
}

func (a AutopilotModel) View() string {
	if a.quitting {
		return ""
	}
	w := ShellWidth(a.width)
	t := a.theme
	bodyH := maxInt(12, a.height-7)
	if a.showArcade {
		top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Brand, "SECRET ARCADE"), t.PillPar, "", a.arcade.rankTitle(), w)
		body := a.arcade.Render(w, bodyH, t)
		foot := a.arcade.RenderFooter(t, "back to autopilot", w)
		return ShellMargin(top+"\n"+RenderRule(t, w)+"\n\n"+body+"\n\n"+foot, a.width)
	}
	frame := a.baseFrame(w)
	if a.taskModal == nil && a.review.kind != confirmNone {
		frame, _ = a.withReview(frame, w)
	}
	if a.taskModal != nil {
		totalH := strings.Count(frame, "\n") + 1
		fg, hits := RenderTaskModal(a.taskModal, t, w, totalH)
		frame, _ = compositeModalWithHits(frame, fg, hits, w, totalH, t.BackdropDeep, t.IsASCII())
	}
	return ShellMargin(frame, a.width)
}

// baseFrame is the screen behind any dialog.
func (a AutopilotModel) baseFrame(w int) string {
	t := a.theme
	kh := func(k, l string) string { return t.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return t.RenderKeyHint(k, l, true) }
	pill := "ACTIVE"
	pillS := t.PillOK
	if a.snap.Mode == "off" || !a.snap.Installed {
		pill, pillS = "OFF", t.PillTag
	} else if a.snap.Paused {
		pill, pillS = "PAUSED", t.PillWarn
	}
	top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Autopilot, "AUTOPILOT "+pill), pillS, "", a.snap.Cadence, w)
	body := a.RenderOverlay(w, maxInt(12, a.height-7))

	right := kh("Esc", "close")
	pauseLbl := "pause"
	if a.snap.Paused {
		pauseLbl = "resume"
	}
	hints := []string{kha("m/←→", "mode")}
	if a.modeCursor != "" {
		hints = append(hints, kha("Enter", "apply"))
	}
	if config.NormalizeScheduleMode(a.snap.Mode) != "off" {
		hints = append(hints, kh("p", pauseLbl))
		if a.actions.RunNow != nil {
			hints = append(hints, kh("r", "run now"))
		}
	}
	hints = append(hints, kh("g", "guards"))
	if a.flushable {
		hints = append(hints, kha("U", "apply"))
	}
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
	if question, asking := a.questionHints(); asking {
		left, right = question, ""
	}
	if a.review.kind != confirmNone || a.taskModal != nil {
		left, right = "", "" // the dialog takes every key and shows its own
	}
	foot := RenderShellFooter(t, left, right, w)
	return top + "\n" + RenderRule(t, w) + "\n\n" + body + "\n\n" + foot
}
