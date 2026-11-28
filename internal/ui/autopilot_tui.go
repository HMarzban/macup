package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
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
	FlushCached func() (tea.ExecCommand, *BatchCachedExecResult)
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
	}
}

func (a AutopilotModel) Init() tea.Cmd { return nil }

// Snapshot returns the current live AutopilotSnapshot held by the model.
func (a AutopilotModel) Snapshot() AutopilotSnapshot { return a.snap }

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
	}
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

func (a *AutopilotModel) cycleMode(dir int) {
	next := cycleSlice(autopilotModes, a.snap.Mode, dir)
	a.applyMode(next)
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
	switch msg.String() {
	case "esc", "q", "ctrl+c":
		return AutopilotClose, ""
	case "m", "right", "l":
		a.cycleMode(1)
		return AutopilotNone, a.statusMsg
	case "left", "h":
		a.cycleMode(-1)
		return AutopilotNone, a.statusMsg
	case "1":
		a.applyMode("off")
		return AutopilotNone, a.statusMsg
	case "2":
		a.applyMode("prefetch")
		return AutopilotNone, a.statusMsg
	case "3":
		a.applyMode("smart-apply")
		return AutopilotNone, a.statusMsg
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
	hdrRows := 3
	if a.theme.IsASCII() {
		hdrRows = 1
	}
	contentY := y - bodyTopY - hdrRows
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
				a.applyMode(mName)
				return AutopilotNone, a.statusMsg
			}
			pos += segW + 1
		}
	}
	return AutopilotNone, ""
}

type autopilotFlushDoneMsg struct{ res *BatchCachedExecResult }

func (a AutopilotModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = msg.Width
		a.height = msg.Height
		return a, nil
	case arcadeTickMsg:
		if a.showArcade && msg.seq == a.arcade.seq {
			a.arcade.Step()
			return a, a.arcade.tickCmd()
		}
		return a, nil
	case autopilotFlushDoneMsg:
		a.refresh()
		if msg.res != nil && msg.res.Err != nil {
			a.setStatus("Flush failed: "+msg.res.Err.Error(), true)
		} else if msg.res != nil && len(msg.res.Upgraded) > 0 {
			a.setStatus(fmt.Sprintf("Applied %d cached updates", len(msg.res.Upgraded)), false)
		} else {
			a.setStatus("Cached flush complete", false)
		}
		return a, nil
	case tea.MouseMsg:
		if a.showArcade {
			if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelUp {
				a.arcade.moveShip(-3)
			} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelDown {
				a.arcade.moveShip(3)
			} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
				relX := msg.X - ShellMarginCols(a.width)
				w := ShellWidth(a.width)
				if relX >= w/2-4 && relX <= w/2+4 {
					a.arcade.Fire()
				} else if relX < w/2 {
					a.arcade.moveShip(-4)
				} else {
					a.arcade.moveShip(4)
				}
			}
			return a, nil
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			relX := msg.X - ShellMarginCols(a.width)
			if msg.Y == 0 && relX >= 0 && relX < 15 {
				unlock, hint := a.brandTap.tap(a.theme.Icons.Brand)
				if unlock {
					a.arcade = NewArcadeGame()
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
		intent, _ := a.HandleKey(msg)
		switch intent {
		case AutopilotClose:
			a.quitting = true
			return a, tea.Quit
		case AutopilotFlushCached:
			if a.actions.FlushCached != nil {
				cmd, res := a.actions.FlushCached()
				if cmd != nil {
					return a, tea.Exec(cmd, func(err error) tea.Msg {
						if err != nil && res.Err == nil {
							res.Err = err
						}
						return autopilotFlushDoneMsg{res: res}
					})
				}
			}
			a.setStatus("No cached updates ready to flush", false)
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
		return "Zero-mutation pre-warm — caches updates for ~8s interactive runs."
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
		if t.Mode == ModeColor {
			if active {
				modeSegs = append(modeSegs, t.RenderPill(mName, t.PillAction))
			} else {
				modeSegs = append(modeSegs, t.RenderPill(mName, t.PillTag))
			}
		} else {
			if active {
				modeSegs = append(modeSegs, "["+strings.ToUpper(mName)+"]")
			} else {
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
	lines = append(lines, t.Dim.Render(ClipRunes(SanitizeText(autopilotModeDesc(a.snap.Mode), ascii), iw, ascii)))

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
	if len(schedBits) > 0 {
		lines = append(lines, t.Subtle.Render(ClipRunes(SanitizeText(strings.Join(schedBits, sep), ascii), iw, ascii)))
	}

	// 2. Live macOS Guard Matrix (2x3 when mw >= 86, 1-col when < 86)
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
	if mw >= 86 && len(guards) >= 2 {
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
	lines = append(lines, RenderHairline(t, iw))
	stagedHdr := IconPrefix(ic.Cached, "STAGED QUEUE & RULES")
	stagedRight := t.Subtle.Render(fmt.Sprintf("%d staged", len(a.snap.Staged)))
	if len(a.snap.Staged) >= 2 && t.Mode == ModeColor {
		stagedRight = t.RenderKeyHint("U", fmt.Sprintf("flush %d", len(a.snap.Staged)), true)
	}
	lines = append(lines, FitLineLeftRight(t.LaneHdr.Render(stagedHdr), stagedRight, iw))

	if len(a.snap.Staged) == 0 {
		lines = append(lines, t.Dim.Render("  No GUI casks waiting for app quit — cache is clear."))
	} else {
		maxShow := minInt(3, len(a.snap.Staged))
		for i := 0; i < maxShow; i++ {
			sc := a.snap.Staged[i]
			nm := fallbackStr(sc.AppName, sc.Token)
			stateTxt := "open (applies 5m after quit)"
			if !sc.ClosedSince.IsZero() {
				stateTxt = fmt.Sprintf("closed %s — ready soon", humanShortAge(time.Since(sc.ClosedSince)))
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
		if rb.Status == "active" || rb.Status == "intent" {
			activeRB++
		}
	}
	if activeRB > 0 || len(a.snap.Quarantined) > 0 {
		var rbBits []string
		if activeRB > 0 {
			rbBits = append(rbBits, fmt.Sprintf("%d rollback %s available ([b] inspect)", activeRB, pluralWord(activeRB, "snapshot", "snapshots")))
		}
		if len(a.snap.Quarantined) > 0 {
			rbBits = append(rbBits, fmt.Sprintf("%d quarantined", len(a.snap.Quarantined)))
		}
		lines = append(lines, "  "+t.Yellow.Render(IconPrefix(ic.Rollback, SanitizeText(strings.Join(rbBits, " · "), ascii))))
	}

	// 1-line rules summary
	snz, autoC, manC := 0, 0, 0
	if a.snap.Rules != nil {
		snz, autoC, manC = a.snap.Rules.ActiveCounts(time.Now())
	}
	ruleLine := fmt.Sprintf("Rules: %d snoozed · %d always-auto · %d manual-only · %d pinned", snz, autoC, manC, a.snap.PinnedCount)
	lines = append(lines, "  "+t.Subtle.Render(ClipRunes(SanitizeText(ruleLine, ascii), iw-2, ascii)))

	if a.statusMsg != "" {
		lines = append(lines, RenderHairline(t, iw))
		sty := t.GreenBold
		if a.statusWarn {
			sty = t.YellowB
		}
		lines = append(lines, sty.Render(ClipRunes(SanitizeText(a.statusMsg, ascii), iw, ascii)))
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
	kh := func(k, l string) string { return t.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return t.RenderKeyHint(k, l, true) }

	pill := "ACTIVE"
	pillS := t.PillOK
	if a.snap.Mode == "off" || !a.snap.Installed {
		pill, pillS = "OFF", t.PillTag
	} else if a.snap.Paused {
		pill, pillS = "PAUSED", t.PillWarn
	}
	bodyH := maxInt(12, a.height-7)
	if a.showArcade {
		top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Brand, "SECRET ARCADE"), t.PillPar, "", a.arcade.rankTitle(), w)
		body := a.arcade.Render(w, bodyH, t)
		right := kh("Esc", "back to autopilot")
		pauseLbl := "pause"
		if a.arcade.paused {
			pauseLbl = "resume"
		}
		left := FitKeyHints([]string{kh("←/→ a/d", "steer"), kha("Space/↑", "fire"), kh("p", pauseLbl), kh("r", "restart")}, maxInt(16, w-lipgloss.Width(right)-3))
		foot := RenderShellFooter(t, left, right, w)
		return ShellMargin(top+"\n"+RenderRule(t, w)+"\n\n"+body+"\n\n"+foot, a.width)
	}
	top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Autopilot, "AUTOPILOT "+pill), pillS, "", a.snap.Cadence, w)
	body := a.RenderOverlay(w, bodyH)

	right := kh("Esc", "close")
	pauseLbl := "pause"
	if a.snap.Paused {
		pauseLbl = "resume"
	}
	hints := []string{kha("m/←→", "mode")}
	if config.NormalizeScheduleMode(a.snap.Mode) != "off" {
		hints = append(hints, kh("p", pauseLbl), kh("r", "run now"))
	}
	hints = append(hints, kh("g", "guards"))
	if len(a.snap.Staged) > 0 {
		hints = append(hints, kha("U", "flush"))
	}
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
	foot := RenderShellFooter(t, left, right, w)
	return ShellMargin(top+"\n"+RenderRule(t, w)+"\n\n"+body+"\n\n"+foot, a.width)
}

// RenderAutopilotCard renders a static Bento summary of Autopilot state (for --plain / non-TTY `macup autopilot`).
func RenderAutopilotCard(snap AutopilotSnapshot, theme Theme, w int) string {
	m := NewAutopilotModel(snap, theme, false, AutopilotActions{})
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	stTxt := "active"
	if snap.Mode == "off" || !snap.Installed {
		stTxt = "off"
	} else if snap.Paused {
		stTxt = "paused"
	}
	var lines []string
	lines = append(lines,
		theme.Dim.Render("Mode        ")+theme.Bold.Render(SanitizeText(snap.Mode, ascii))+theme.Dim.Render(" ("+stTxt+")"),
		theme.Dim.Render("Summary     ")+SanitizeText(autopilotModeDesc(snap.Mode), ascii),
	)
	if snap.Cadence != "" {
		sched := snap.Cadence
		if snap.NextRun != "" && !snap.Paused && snap.Mode != "off" {
			sched += " · next " + snap.NextRun
		}
		lines = append(lines, theme.Dim.Render("Schedule    ")+SanitizeText(sched, ascii))
	}
	guardTxt := "all clear"
	if !snap.GuardsClear && snap.GuardReason != "" {
		guardTxt = "deferred: " + snap.GuardReason
	}
	lines = append(lines, theme.Dim.Render("Guards      ")+SanitizeText(guardTxt, ascii))
	for _, g := range snap.Guards {
		sg, ss := theme.StatusGlyph(state.StatusOK)
		if !g.OK {
			sg, ss = theme.StatusGlyph(state.StatusWarn)
		}
		lines = append(lines, "  "+ss.Render(sg)+" "+PadRightRunes(SanitizeText(g.Label, ascii), 14, ascii)+" "+SanitizeText(g.Value, ascii))
	}
	if len(snap.Staged) > 0 {
		lines = append(lines, theme.Dim.Render("Staged      ")+fmt.Sprintf("%d GUI casks awaiting quit", len(snap.Staged)))
	}
	snz, autoC, manC := 0, 0, 0
	if snap.Rules != nil {
		snz, autoC, manC = snap.Rules.ActiveCounts(time.Now())
	}
	lines = append(lines, theme.Dim.Render("Rules       ")+SanitizeText(fmt.Sprintf("%d snoozed · %d auto · %d manual · %d pinned", snz, autoC, manC, snap.PinnedCount), ascii))
	if snap.NotifyPolicy != "" {
		lines = append(lines, theme.Dim.Render("Notify      ")+SanitizeText(snap.NotifyPolicy+" (quiet "+fallbackStr(snap.QuietHours, "22:00-08:00")+")", ascii))
	}
	_ = m
	_ = iw
	return RenderTitledCard(IconPrefix(ic.Autopilot, "macup autopilot"), stTxt, lines, w, 0, theme.Border, theme.BorderFg, theme)
}

// StatusCardInput bundles the fast <1ms data for RenderStatusCard (shared by cmd/macup/status.go).
type StatusCardInput struct {
	Pending     *state.PendingStatus
	Rules       *state.RuleSet
	Mode        string
	AgentActive bool
	AgentPaused bool
	NextRun     string
	Now         time.Time
}

// RenderStatusCard renders the upgraded <1ms `macup status` Bento card splitting
// "WHILE YOU WORKED" (autonomous silent wins) from "NEEDS YOUR CALL" (decisions).
func RenderStatusCard(in StatusCardInput, theme Theme, w int) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	p := in.Pending
	if p == nil {
		p = &state.PendingStatus{Mode: in.Mode}
	}
	mode := config.NormalizeScheduleMode(fallbackStr(p.Mode, in.Mode))

	var lines []string
	meta := mode
	if !p.CheckedAt.IsZero() {
		meta = mode + " · " + humanShortAge(now.Sub(p.CheckedAt)) + " ago"
	}

	if p.CheckedAt.IsZero() && !p.HasAutonomousActivity() {
		lines = append(lines,
			theme.Dim.Render("No update check cached yet."),
			"",
			theme.Dim.Render("Check now          ")+theme.Cyan.Render("macup check"),
			theme.Dim.Render("Enable Autopilot   ")+theme.Cyan.Render("macup autopilot"),
		)
		return RenderTitledCard(IconPrefix(ic.KPIUpdates, "macup status"), meta, lines, w, 0, theme.Border, theme.BorderFg, theme)
	}

	// Optional active guard pause line
	if in.AgentPaused {
		lines = append(lines, theme.YellowB.Render(IconPrefix(ic.StatusDeferred, "Autopilot paused"))+theme.Dim.Render(" — run 'macup autopilot' to resume"))
	} else if p.SkippedReason != "" {
		ageNote := ""
		if !p.LastGuardAt.IsZero() {
			ageNote = " (" + humanShortAge(now.Sub(p.LastGuardAt)) + " ago)"
		}
		lines = append(lines, theme.Yellow.Render(IconPrefix(ic.StatusDeferred, "Guard deferred: "+SanitizeText(p.SkippedReason+ageNote, ascii))))
	}

	// Section 1: WHILE YOU WORKED (omitted if empty)
	if p.HasAutonomousActivity() || p.PrefetchedCount > 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		lines = append(lines, theme.LaneHdr.Render(IconPrefix(ic.Autopilot, "WHILE YOU WORKED")))
		if len(p.AutoAppliedRecent) > 0 {
			names := make([]string, 0, len(p.AutoAppliedRecent))
			for _, ch := range p.AutoAppliedRecent {
				names = append(names, fallbackStr(ch.Name, ch.Display))
			}
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, "  "+gs.Render(g)+" "+theme.Green.Render(fmt.Sprintf("%d silently updated", len(p.AutoAppliedRecent)))+
				theme.Dim.Render("  ("+oneLineItems(maxInt(16, iw-28), names, ascii)+")"))
		}
		if len(p.StagedReady) > 0 {
			lines = append(lines, "  "+theme.Cyan.Render(IconPrefix(ic.Cached, fmt.Sprintf("%d staged for app-quit apply", len(p.StagedReady))))+
				theme.Dim.Render("  ("+oneLineItems(maxInt(16, iw-34), p.StagedReady, ascii)+")"))
		}
		if p.PrefetchedCount > 0 {
			est := ""
			if p.EstApplySec > 0 {
				est = fmt.Sprintf(" (~%ds to apply)", p.EstApplySec)
			}
			lines = append(lines, "  "+theme.Green.Render(IconPrefix(ic.Cached, fmt.Sprintf("%d pre-warmed in cache%s", p.PrefetchedCount, est))))
		}
		if p.LastRollbackNote != "" {
			lines = append(lines, "  "+theme.YellowB.Render(IconPrefix(ic.Rollback, "Auto-rollback: "+SanitizeText(p.LastRollbackNote, ascii))))
		}
	}

	// Section 2: NEEDS YOUR CALL (omitted if 0 pending and 0 snoozed)
	if p.TotalPending > 0 || p.SnoozedCount > 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		lines = append(lines, theme.LaneHdr.Render(IconPrefix(ic.TabAttention, "NEEDS YOUR CALL")))
		if p.TotalPending == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, "  "+gs.Render(g)+" "+theme.Green.Render("No unsnoozed actions pending"))
		} else {
			var parts []string
			if len(p.OutdatedFormulae) > 0 {
				parts = append(parts, pluralStr(len(p.OutdatedFormulae), "formula", "formulae"))
			}
			if len(p.OutdatedCasks) > 0 {
				parts = append(parts, pluralStr(len(p.OutdatedCasks), "cask", "casks"))
			}
			if p.SparkleUpdates > 0 {
				parts = append(parts, fmt.Sprintf("%d apps", p.SparkleUpdates))
			}
			if p.MacOSUpdates > 0 {
				parts = append(parts, fmt.Sprintf("%d macOS", p.MacOSUpdates))
			}
			if p.CLTUpdates > 0 {
				parts = append(parts, fmt.Sprintf("%d CLT", p.CLTUpdates))
			}
			if p.DeprecatedCount > 0 {
				parts = append(parts, fmt.Sprintf("%d deprecated", p.DeprecatedCount))
			}
			lines = append(lines, "  "+theme.YellowB.Render(fmt.Sprintf("%d available", p.TotalPending))+theme.Dim.Render(" ("+strings.Join(parts, ", ")+")"))
			if len(p.MajorBumps) > 0 {
				lines = append(lines, "  "+theme.YellowB.Render("Major bumps   ")+theme.Dim.Render(oneLineItems(maxInt(16, iw-18), p.MajorBumps, ascii)))
			}
			if len(p.DeferredRunning) > 0 {
				lines = append(lines, "  "+theme.Yellow.Render("Running apps  ")+theme.Dim.Render(oneLineItems(maxInt(16, iw-18), p.DeferredRunning, ascii)))
			}
		}
		if p.SnoozedCount > 0 {
			lines = append(lines, "  "+theme.Subtle.Render(SanitizeText(fmt.Sprintf("· %d snoozed", p.SnoozedCount), ascii)))
		}
	} else {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines = append(lines, "  "+gs.Render(g)+" "+theme.GreenBold.Render("Up to date — nothing needs your call"))
	}

	// 1-line CLI footer
	lines = append(lines, RenderHairline(theme, iw))
	sep := theme.Subtle.Render(SanitizeText("  ·  ", ascii))
	foot := theme.Cyan.Render("macup") + sep + theme.Cyan.Render("macup autopilot") + sep + theme.Cyan.Render("macup report")
	if in.NextRun != "" && !in.AgentPaused && mode != "off" {
		foot = FitLineLeftRight(foot, theme.Subtle.Render("next "+SanitizeText(in.NextRun, ascii)), iw)
	}
	lines = append(lines, foot)

	bdr, col := theme.Border, theme.BorderFg
	if p.LastRollbackNote != "" || p.TotalPending > 0 {
		bdr, col = theme.BorderWarn, theme.BorderWarnC
	} else if !p.CheckedAt.IsZero() {
		bdr, col = theme.BorderOK, theme.BorderOKC
	}
	return RenderTitledCard(IconPrefix(ic.KPIUpdates, "macup status"), meta, lines, w, 0, bdr, col, theme)
}

// RenderRollbackCard renders a static Bento table of reversible snapshots & quarantines
// (shared by `macup rollback --list` / `--plain` and non-TTY callers).
func RenderRollbackCard(records []*state.RollbackRecord, quarantine []state.QuarantineEntry, theme Theme, w int) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	var lines []string
	if len(records) == 0 && len(quarantine) == 0 {
		lines = append(lines, theme.Dim.Render("No rollback snapshots yet (auto-retained for 7 days after upgrades)."))
		return RenderTitledCard(IconPrefix(ic.Rollback, "macup rollback"), "0 snapshots", lines, w, 0, theme.Border, theme.BorderFg, theme)
	}
	if len(records) > 0 {
		lines = append(lines, theme.Subtle.Render("  PACKAGE              VERSION                 KIND / MECHANISM    AGE     STATUS"))
		lines = append(lines, RenderHairline(theme, iw))
		for _, r := range records {
			mech := "formula · Cellar"
			if r.Kind == "cask" {
				mech = "cask · APFS CoW"
			}
			age := humanShortAge(time.Since(r.Timestamp))
			ver := fmt.Sprintf("%s -> %s", r.NewVer, r.OldVer)
			stSty := theme.Dim
			switch r.Status {
			case "active":
				stSty = theme.Green
			case "rolled_back":
				stSty = theme.Cyan
			case "failed":
				stSty = theme.Red
			}
			row := fmt.Sprintf("  %s  %s  %s  %s  %s",
				theme.Bold.Render(PadRightRunes(SanitizeText(r.Name, ascii), 19, ascii)),
				ColorizeArrows(PadRightRunes(SanitizeText(ver, ascii), 22, ascii), theme, theme.Dim),
				theme.Dim.Render(PadRightRunes(SanitizeText(mech, ascii), 18, ascii)),
				theme.Subtle.Render(PadRightRunes(age, 6, ascii)),
				stSty.Render(SanitizeText(r.Status, ascii)),
			)
			lines = append(lines, TruncateStyled(row, iw, ascii))
		}
	}
	if len(quarantine) > 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		lines = append(lines, theme.YellowB.Render(fmt.Sprintf("QUARANTINED (%d)", len(quarantine))))
		for _, q := range quarantine {
			lines = append(lines, "  "+theme.Yellow.Render(SanitizeText(fmt.Sprintf("%s @ %s (%d failures): %s", q.Key, q.BadVersion, q.FailCount, q.LastError), ascii)))
		}
	}
	return RenderTitledCard(IconPrefix(ic.Rollback, "macup rollback"), fmt.Sprintf("%d snapshots", len(records)), lines, w, 0, theme.Border, theme.BorderFg, theme)
}

func humanShortAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
