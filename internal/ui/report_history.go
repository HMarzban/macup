package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

type historyLoadedMsg struct {
	runs []*state.RunRecord
}

type doctorLoadedMsg struct {
	report DoctorReport
}

func (m *ReportModel) ensureHistoryLoadedCmd() tea.Cmd {
	if m.histLoaded || m.actions.LoadHistory == nil {
		return nil
	}
	loadFn := m.actions.LoadHistory
	return func() tea.Msg {
		return historyLoadedMsg{runs: loadFn()}
	}
}

// ---- Tab 7: History & Run-over-Run Diff ----

func (m *ReportModel) syncHistoryScroll() {
	listRows := maxInt(1, m.historyListInnerHeight(ShellWidth(m.width), m.bodyHeight())-2)
	m.histScroll = clampScroll(keepCursorVisible(m.histCursor, m.histScroll, listRows), len(m.histRuns), listRows)
}

func (m ReportModel) handleHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	runs := m.histRuns
	key := msg.String()
	if moveCursor(&m.histCursor, len(runs), key) {
		m.syncHistoryScroll()
		return m, nil
	}
	switch key {
	case "d":
		m.histDiffMode = !m.histDiffMode
		m.syncHistoryScroll()
	case "b":
		m.openRollbackInspector("")
	case "enter", " ":
		if m.histCursor >= 0 && m.histCursor < len(runs) {
			chosen := runs[m.histCursor]
			m.loadRunIntoReport(chosen, m.histCursor == 0, m.histCursor+1)
			m.activeTab = tabOverview
			return m, m.setToast(fmt.Sprintf("Loaded Run #%d (%s)", m.histCursor+1, chosen.Start.Format("Mon 02 Jan 15:04")), false)
		}
	}
	return m, nil
}

func (m *ReportModel) loadRunIntoReport(rec *state.RunRecord, isLatest bool, runNum int) {
	m.rec = rec
	m.digest = DigestRunWithRules(rec, m.rules, time.Now())
	m.viewingLatest = isLatest
	m.viewingRunNum = runNum
	m.overScroll = 0
	m.chgCursor = 0
	m.chgScroll = 0
	m.attnCursor = 0
	m.attnScroll = 0
	m.stepCursor = 0
	m.stepScroll = 0
	m.logsLoaded = false
	m.allLogs = nil
	m.logsByStep = make(map[string][]string)
	m.logStepList = []string{""}
	for _, st := range rec.Steps {
		m.logStepList = append(m.logStepList, st.ID)
	}
	m.logStepIdx = 0
	m.logSideScroll = 0
	m.logScroll = 0
	m.chgStepMap = make(map[string]string)
	for _, st := range rec.Steps {
		for _, ch := range st.Changes {
			m.chgStepMap[ch.Group+"\x00"+ch.Display] = st.ID
		}
	}
	m.rebuildChangeRows()
}

func (m ReportModel) renderHistoryBottomCard(w int) string {
	ascii := m.theme.IsASCII()
	iw := CardInnerWidth(w, m.theme)
	runs := m.histRuns
	if len(runs) == 0 {
		return ""
	}
	cur := m.histCursor
	if cur >= len(runs) {
		cur = len(runs) - 1
	}
	if m.histDiffMode {
		toIdx := cur + 1
		if toIdx < 2 && len(runs) >= 2 {
			toIdx = minInt(len(runs), 7)
		}
		diff := state.ComputeRunDiff(runs, 1, toIdx)
		return RenderDiffCard(diff, "", w, false, m.theme)
	}
	sel := runs[cur]
	selDig := DigestRun(sel)
	var sumBits []string
	for _, g := range selDig.Groups {
		for _, ch := range selDig.ByGroup[g] {
			sumBits = append(sumBits, ch.Display)
			if len(sumBits) >= 5 {
				break
			}
		}
		if len(sumBits) >= 5 {
			break
		}
	}
	summary := "Everything was already up to date."
	if len(sumBits) > 0 {
		summary = oneLineItems(iw-24, sumBits, ascii)
	}
	cta := m.theme.RenderPill(fmt.Sprintf("Open Run #%d [Enter]", cur+1), m.theme.PillAction)
	line := FitLineLeftRight(ColorizeArrows(summary, m.theme, m.theme.Dim), cta, iw)
	return RenderTitledCard(fmt.Sprintf("Run #%d Summary", cur+1), sel.Start.Format("Mon 02 Jan 15:04"), []string{line}, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
}

func (m ReportModel) historyListInnerHeight(w, bodyH int) int {
	bottomCard := m.renderHistoryBottomCard(w)
	bottomH := 0
	if bottomCard != "" {
		bottomH = strings.Count(bottomCard, "\n") + 1
	}
	return maxInt(4, bodyH-bottomH-CardChromeRows(m.theme))
}

func (m ReportModel) renderHistoryTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	iw := CardInnerWidth(w, m.theme)
	runs := m.histRuns
	if len(runs) == 0 {
		body := []string{
			"",
			"  " + m.theme.Dim.Render("No saved run history yet."),
			"  " + m.theme.Subtle.Render("Note: dry-runs (macup check) aren't saved — run 'macup' to record your first snapshot."),
		}
		return padToHeight(RenderTitledCard(IconPrefix(ic.TabHistory, "Run History"), "0 runs", body, w, maxInt(4, bodyH-CardChromeRows(m.theme)), m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	if m.histCursor >= len(runs) {
		m.histCursor = len(runs) - 1
	}

	bottomCard := m.renderHistoryBottomCard(w)
	bottomH := strings.Count(bottomCard, "\n") + 1
	listInnerH := maxInt(4, bodyH-bottomH-CardChromeRows(m.theme))

	showDisk := w >= 78
	showSpeed := w >= 88
	var hdrCols string
	if showDisk && showSpeed {
		hdrCols = "  #    WHEN              STATUS      DURATION     UPDATES    DISK"
	} else if showDisk {
		hdrCols = "  #    WHEN              STATUS      DUR     UPDATES    DISK"
	} else {
		hdrCols = "  #    WHEN              STATUS      DUR     UPDATES"
	}
	var rows []string
	diffBtn := m.theme.RenderKeyHint("d", "Changelog Diff", m.histDiffMode)
	rows = append(rows, FitLineLeftRight(m.theme.Subtle.Render(hdrCols), diffBtn, iw))
	rows = append(rows, RenderHairline(m.theme, iw))

	var runLines []string
	for i, r := range runs {
		sel := i == m.histCursor
		isLoaded := m.rec != nil && r.Start.Equal(m.rec.Start)
		st := state.StatusOK
		if r.Result == "failed" || r.Result == "interrupted" {
			st = state.StatusFail
		} else if r.Result == "warnings" {
			st = state.StatusWarn
		}
		g, gs := m.theme.StatusGlyph(st)
		spd := ""
		if showSpeed {
			if ratio := runSpeedupRatio(r); r.Parallel && ratio >= 1.15 {
				spd = fmt.Sprintf(" %.1f×", ratio)
				if ascii {
					spd = fmt.Sprintf(" %.1fx", ratio)
				}
			}
		}
		diskTxt := "—"
		if r.DiskBeforeKiB > 0 && r.DiskAfterKiB > 0 {
			net := r.DiskAfterKiB - r.DiskBeforeKiB
			if net >= 51200 {
				diskTxt = "+" + formatGB(net)
			} else if net <= -51200 {
				diskTxt = "-" + formatGB(-net)
			}
		}
		// Pad plain "#10" BEFORE styling so #1..#9 and #10+ align identically!
		numCell := m.theme.Subtle.Render(PadRightRunes(fmt.Sprintf("#%d", i+1), 4, ascii))
		if isLoaded {
			numCell = m.theme.CyanBold.Render(PadRightRunes(fmt.Sprintf("#%d*", i+1), 4, ascii))
		}
		updSty := m.theme.Dim
		if r.TotalChanges > 0 {
			updSty = m.theme.Green
		}
		durPart := m.theme.Bold.Render(PadRightRunes(FormatDur(r.DurationSec), 6, ascii))
		if showSpeed {
			durPart += m.theme.Magenta.Render(PadRightRunes(spd, 6, ascii))
		}
		core := fmt.Sprintf("%s %-16s  %s %-8s  %s  %s",
			numCell,
			r.Start.Format("Mon 02 Jan 15:04"),
			gs.Render(g),
			PadRightRunes(r.Result, 8, ascii),
			durPart,
			updSty.Render(PadRightRunes(fmt.Sprintf("%d upd", r.TotalChanges), 9, ascii)),
		)
		if showDisk {
			core += " " + m.theme.Dim.Render(SanitizeText(diskTxt, ascii))
		}
		if showSpeed && (r.Trigger == "daemon" || r.Trigger == "autopilot" || r.Autonomous != nil) {
			if m.theme.Mode == ModeColor {
				core += "  " + m.theme.RenderPill("auto", m.theme.PillTag)
			} else {
				core += " [auto]"
			}
		}
		if sel {
			runLines = append(runLines, m.theme.RenderHighlightRow(iw, true, core))
		} else {
			runLines = append(runLines, "  "+core)
		}
	}
	maxListRows := maxInt(1, listInnerH-2)
	scroll := clampScroll(keepCursorVisible(m.histCursor, m.histScroll, maxListRows), len(runLines), maxListRows)
	rows = append(rows, slicePlain(runLines, scroll, maxListRows)...)

	histMeta := prependScrollRange(fmt.Sprintf("last %d runs · * loaded", len(runs)), scroll, maxListRows, len(runLines), m.theme)
	topCard := RenderTitledCard(IconPrefix(ic.TabHistory, "Run History"), histMeta, rows, w, listInnerH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(topCard+"\n"+bottomCard, bodyH)
}

func runSpeedupRatio(rec *state.RunRecord) float64 {
	if rec == nil || rec.DurationSec <= 0 {
		return 0
	}
	sum := 0
	for _, st := range rec.Steps {
		if st.Status != state.StatusSkip && st.Status != state.StatusPending {
			sum += st.DurationSec
		}
	}
	if sum <= rec.DurationSec+5 {
		return 0
	}
	return float64(sum) / float64(rec.DurationSec)
}
