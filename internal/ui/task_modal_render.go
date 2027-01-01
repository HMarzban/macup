package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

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

func wrapTaskErrorLines(errText string, iw int, ascii bool) []string {
	avail := maxInt(12, iw-7)
	wrapped := wrapText(errText, avail, ascii)
	if len(wrapped) > 3 {
		tail := strings.Join(wrapped[2:], " ")
		wrapped = wrapped[:3]
		wrapped[2] = ClipRunes(tail, avail, ascii)
	}
	return wrapped
}

func renderCopyNotice(t *taskModalState, iw int, theme Theme) string {
	if t == nil || strings.TrimSpace(t.copyNotice) == "" {
		return ""
	}
	ascii := theme.IsASCII()
	txt := SanitizeText(strings.TrimSpace(t.copyNotice), ascii)
	if t.copyWarn {
		g, gs := theme.StatusGlyph(state.StatusWarn)
		return gs.Render(g) + " " + theme.Yellow.Render(ClipRunes(txt, maxInt(10, iw-2), ascii))
	}
	g, gs := theme.StatusGlyph(state.StatusOK)
	return gs.Render(g) + " " + theme.Green.Render(ClipRunes(txt, maxInt(10, iw-2), ascii))
}

func renderTaskStepper(t *taskModalState, iw int, theme Theme) string {
	ascii := theme.IsASCII()
	type stepNode struct {
		phase TaskPhase
		label string
	}
	var nodes []stepNode
	if t.sawAuth || t.lastActivePhase == PhaseAuth {
		nodes = append(nodes, stepNode{PhaseAuth, "Auth"})
	}
	if t.sawPrepare || t.lastActivePhase == PhasePrepare {
		nodes = append(nodes, stepNode{PhasePrepare, "Prepare"})
	}
	nodes = append(nodes, stepNode{PhaseFetch, "Fetch"}, stepNode{PhaseInstall, "Install"}, stepNode{PhaseVerify, "Verify"})

	allDone := t.phase == PhaseDone
	failed := t.phase == PhaseFailed
	cancelled := t.phase == PhaseCancelled

	activePhase := t.phase
	if failed || cancelled {
		activePhase = t.lastActivePhase
		if !isActiveTaskPhase(activePhase) {
			activePhase = PhaseFetch
		}
	}
	curOrd := phaseOrder(activePhase)

	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		nOrd := phaseOrder(n.phase)
		var g, lbl string
		switch {
		case allDone || nOrd < curOrd:
			g, lbl = theme.Green.Render(pickASCII(ascii, "●", "*")), theme.Dim.Render(n.label)
		case failed && n.phase == activePhase:
			g, lbl = theme.RedBold.Render(pickASCII(ascii, "✗", "x")), theme.RedBold.Render(n.label)
		case cancelled && n.phase == activePhase:
			g, lbl = theme.YellowB.Render(pickASCII(ascii, "△", "!")), theme.YellowB.Render(n.label)
		case !failed && !cancelled && nOrd == curOrd:
			g, lbl = theme.CyanBold.Render(pickASCII(ascii, "◉", ">")), theme.Bold.Render(n.label)
		default:
			g, lbl = theme.Subtle.Render(pickASCII(ascii, "○", "o")), theme.Subtle.Render(n.label)
		}
		parts = append(parts, g+" "+lbl)
	}
	return TruncateStyled(strings.Join(parts, theme.Subtle.Render(pickASCII(ascii, " ─── ", " --- "))), iw, ascii)
}

func taskModalButtons(t *taskModalState, iw int, theme Theme) (string, []HitBox) {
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
			pill := theme.RenderPill("LOCKED", theme.PillSoftWarn)
			full := pill + " " + theme.Dim.Render("cannot cancel")
			leftBtn := theme.RenderKeyHint(btns[0].key, btns[0].label, btns[0].accent)
			if lipgloss.Width(leftBtn)+lipgloss.Width(full)+2 <= iw {
				rightOverride = full
			} else {
				rightOverride = pill
			}
		} else if t.cancelRequested {
			rightOverride = theme.Dim.Render("Cancelling...")
		} else {
			btns = append(btns, modalBtnSpec{id: "task:cancel", key: "Ctrl+C", label: "Cancel"})
		}
	case t.phase == PhaseCancelled:
		btns = []modalBtnSpec{
			{id: "task:retry", key: "r", label: "Retry", accent: true},
			{id: "task:logs", key: "l", label: logsLbl},
			{id: "task:close", key: "Enter/Esc", label: "Close"},
		}
	case t.done.Err != nil || t.phase == PhaseFailed:
		btns = []modalBtnSpec{
			{id: "task:retry", key: "r", label: "Retry", accent: true},
			{id: "task:copy", key: "y", label: "Copy error"},
			{id: "task:logs", key: "l", label: logsLbl},
			{id: "task:close", key: "Esc", label: "Close"},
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

// retryWarning describes retried steps that did not end cleanly, or "". The
// task itself ran, so it carries no error.
func retryWarning(req TaskRequest, out *TaskOutcome) string {
	if out == nil || out.Retry == nil {
		return ""
	}
	var bad []state.StepRecord
	for _, r := range out.Retry.Records {
		if r.Status == state.StatusWarn || r.Status == state.StatusFail {
			bad = append(bad, r)
		}
	}
	switch {
	case len(bad) == 0:
		return ""
	case len(out.Retry.Records) == 1:
		verb := " retried: "
		if req.DryRun {
			verb = " re-checked: "
		}
		return fallbackStr(bad[0].ShortName, bad[0].ID) + verb + fallbackStr(bad[0].Summary, string(bad[0].Status))
	}
	return fmt.Sprintf("%d of %s finished with warnings", len(bad), pluralStr(len(out.Retry.Records), "step", "steps"))
}

// RenderTaskModal renders modalTask across Phase 0 (inline Auth), Phase 1 (live compact / expanded),
// and Phase 2 (calm green success summary / amber cancel summary / auto-expanded red failure sheet).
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
	case t.phase == PhaseCancelled:
		bdrS, bdrC, titlePrefix = theme.BorderWarn, theme.BorderWarnC, ic.StatusWarn
	case t.done != nil && (t.done.Err != nil || t.phase == PhaseFailed):
		bdrS, bdrC, titlePrefix = theme.BorderDanger, theme.BorderDangC, ic.StatusFail
	case retryWarning(t.req, t.done) != "":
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
	copyLine := renderCopyNotice(t, iw, theme)
	stepperLine := renderTaskStepper(t, iw, theme)

	if t.expanded {
		sheetH := minInt(totalH, maxInt(12, totalH*90/100))
		innerTargetH := maxInt(6, sheetH-CardChromeRows(theme))
		var body []string
		if t.phase == PhaseCancelled {
			sum := "Cancelled"
			if t.done != nil {
				sum = fallbackStr(strings.TrimSpace(t.done.Summary), "Cancelled")
			}
			g, gs := theme.StatusGlyph(state.StatusWarn)
			body = append(body, gs.Render(g)+"  "+theme.YellowB.Render(ClipRunes(SanitizeText(sum, ascii), maxInt(12, iw-3), ascii)))
		} else if t.done != nil && (t.done.Err != nil || t.phase == PhaseFailed) {
			errText := "Task failed"
			if t.done.Err != nil {
				errText = t.done.Err.Error()
			}
			for i, ln := range wrapTaskErrorLines(errText, iw, ascii) {
				if i == 0 {
					body = append(body, theme.RedBold.Render("Error: ")+theme.Red.Render(ln))
				} else {
					body = append(body, "       "+theme.Red.Render(ln))
				}
			}
		} else if note := retryWarning(t.req, t.done); note != "" {
			g, gs := theme.StatusGlyph(state.StatusWarn)
			body = append(body, gs.Render(g)+"  "+theme.YellowB.Render(ClipRunes(SanitizeText(note, ascii), maxInt(12, iw-3), ascii)))
		} else if t.done != nil {
			sum := fallbackStr(strings.TrimSpace(t.done.Summary), defaultTaskSummary(t.req))
			g, gs := theme.StatusGlyph(state.StatusOK)
			body = append(body, gs.Render(g)+"  "+theme.Bold.Render(ClipRunes(SanitizeText(sum, ascii), maxInt(12, iw-3), ascii)))
		} else {
			body = append(body, stepperLine)
		}

		subRow := noiseLine
		if t.uninterruptible {
			msg := fallbackStr(t.guardNotice, rollbackGuardText(ascii))
			if ascii {
				msg = SanitizeText(msg, true)
			}
			subRow = theme.YellowB.Render(ClipRunes(msg, iw, ascii))
		} else if t.done != nil && copyLine != "" {
			if noiseLine != "" && lipgloss.Width(copyLine)+lipgloss.Width(noiseLine)+2 <= iw {
				subRow = FitLineLeftRight(copyLine, noiseLine, iw)
			} else {
				subRow = copyLine
			}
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
		t.setRenderedLogViewH(totalH, logViewH)
		start := 0
		if len(t.logLines) == 0 {
			body = append(body, theme.Dim.Render("  (no log output yet)"))
			for i := 1; i < logViewH; i++ {
				body = append(body, "")
			}
		} else {
			maxScroll := maxInt(0, len(t.logLines)-logViewH)
			start = clampScroll(t.logScroll, len(t.logLines), logViewH)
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
		meta = prependScrollRange(meta, start, logViewH, len(t.logLines), theme)

		body = append(body, RenderHairline(theme, iw))
		footerRowIdx := len(body)
		body = append(body, footerLine)
		card := RenderTitledCard(IconPrefix(titlePrefix, title), meta, body, mw, len(body), bdrS, bdrC, theme)
		return card, shiftTaskHits(relHits, padLeft, hdrRows+footerRowIdx)
	}

	var statusRow, infoRow, itemRow string
	if t.done != nil {
		if t.phase == PhaseCancelled {
			sum := fallbackStr(strings.TrimSpace(t.done.Summary), "Cancelled")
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
		} else if note := retryWarning(t.req, t.done); note != "" {
			g, gs := theme.StatusGlyph(state.StatusWarn)
			statusRow = gs.Render(g) + "  " + theme.YellowB.Render(ClipRunes(SanitizeText(note, ascii), maxInt(12, iw-3), ascii))
		} else {
			sum := fallbackStr(strings.TrimSpace(t.done.Summary), defaultTaskSummary(t.req))
			g, gs := theme.StatusGlyph(state.StatusOK)
			statusRow = gs.Render(g) + "  " + theme.GreenBold.Render(ClipRunes(SanitizeText(sum, ascii), maxInt(12, iw-3), ascii))
		}
		if t.req.Kind == TaskUnpin && t.done.RetryStepID != "" && t.done.Err == nil && t.phase != PhaseFailed && t.phase != PhaseCancelled {
			infoRow = theme.Dim.Render(ClipRunes("Press [r] to retry "+SanitizeText(t.done.RetryStepID, ascii)+" now.", iw, ascii))
		} else if noiseLine != "" {
			infoRow = noiseLine
		} else if t.phase == PhaseCancelled {
			infoRow = theme.Subtle.Render(fmt.Sprintf("Cancelled in %s · %d log %s", durTxt, t.totalLogCount, pluralWord(t.totalLogCount, "line", "lines")))
		} else if t.done.Err != nil || t.phase == PhaseFailed {
			infoRow = theme.Subtle.Render(fmt.Sprintf("Failed in %s · %d log %s", durTxt, t.totalLogCount, pluralWord(t.totalLogCount, "line", "lines")))
		} else {
			infoRow = theme.Subtle.Render(fmt.Sprintf("Completed in %s · %d log %s", durTxt, t.totalLogCount, pluralWord(t.totalLogCount, "line", "lines")))
		}
		if copyLine != "" {
			if infoRow != "" && lipgloss.Width(infoRow)+lipgloss.Width(copyLine)+2 <= iw {
				infoRow = FitLineLeftRight(infoRow, copyLine, iw)
			} else {
				infoRow = copyLine
			}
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
				msg = SanitizeText(msg, true)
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
	if left := stoppedBatchRows(t, iw, theme); left != nil {
		body = append(append([]string{stepperLine}, left...), RenderHairline(theme, iw), footerLine)
		footerRowIdx = len(body) - 1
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

// stoppedBatchRows replaces the status rows of a batch the user stopped with
// what it did and did not do.
func stoppedBatchRows(t *taskModalState, width int, theme Theme) []string {
	if t.phase != PhaseCancelled || t.done == nil || t.done.BatchCached == nil {
		return nil
	}
	bc, ascii := t.done.BatchCached, theme.IsASCII()
	list := func(label string, names []string) string {
		v := "none"
		if len(names) > 0 {
			v = strings.Join(names, ", ")
		}
		return ClipRunes(SanitizeText(label+": "+v, ascii), width, ascii)
	}
	var done []string
	for _, u := range bc.Upgraded {
		done = append(done, u.Name)
	}
	return []string{
		theme.Bold.Render(list("Upgraded", done)),
		theme.YellowB.Render(list("State unknown", bc.Unknown)),
		list("Not started", bc.NotStarted),
		theme.Cyan.Render(ClipRunes("Check first: macup rollback --list", width, ascii)),
	}
}
