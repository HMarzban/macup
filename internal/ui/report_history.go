package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type historyLoadedMsg struct {
	runs []*state.RunRecord
}

type doctorLoadedMsg struct {
	report DoctorReport
}

// SnapshotDiffLoadedMsg delivers async-loaded Machine Snapshot Drift to HistoryDiffView.
type SnapshotDiffLoadedMsg struct {
	Diff state.SnapshotDiff
	OK   bool
}

// LoadSnapshotDiffCmd invokes ReportActions.LoadSnapshotDiff asynchronously via tea.Cmd.
func LoadSnapshotDiffCmd(loadFn func() (state.SnapshotDiff, bool)) tea.Cmd {
	if loadFn == nil {
		return nil
	}
	return func() tea.Msg {
		diff, ok := loadFn()
		return SnapshotDiffLoadedMsg{Diff: diff, OK: ok}
	}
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

// HistoryDiffView manages full-height Tab 7 Run Changelog Diff (`ComputeRunDiff`) with
// `[<]`/`[>]` baseline run stepping, vertical scroll, and `[s]` toggle to Machine Snapshot Drift.
type HistoryDiffView struct {
	SnapshotMode bool
	NoSnapshot   bool
	BaselineIdx  int // 1-based oldest run index in ComputeRunDiff(runs, 1, BaselineIdx)
	Scroll       int
	SnapLoading  bool
	SnapLoaded   bool
	SnapOK       bool
	SnapDiff     state.SnapshotDiff
}

// Reset initializes BaselineIdx from the selected history cursor (defaulting to min(N, 7) on run #1).
func (v *HistoryDiffView) Reset(runs []*state.RunRecord, selectedCur int) {
	v.SnapshotMode = false
	v.Scroll = 0
	v.BaselineIdx = defaultDiffBaselineIdx(len(runs), selectedCur)
}

func defaultDiffBaselineIdx(runCount, cur int) int {
	if runCount <= 1 {
		return runCount
	}
	toIdx := cur + 1
	if toIdx < 2 {
		toIdx = minInt(runCount, 7)
	}
	if toIdx > runCount {
		toIdx = runCount
	}
	return toIdx
}

// ApplySnapshotLoaded records an async SnapshotDiffLoadedMsg result.
func (v *HistoryDiffView) ApplySnapshotLoaded(msg SnapshotDiffLoadedMsg) {
	v.SnapLoading = false
	v.SnapLoaded = true
	v.SnapOK = msg.OK
	v.SnapDiff = msg.Diff
	v.Scroll = 0
}

// StepBaseline adjusts BaselineIdx by delta clamped to [2, runCount] and resets scroll.
func (v *HistoryDiffView) StepBaseline(delta, runCount int) bool {
	if runCount < 2 {
		return false
	}
	cur := v.BaselineIdx
	if cur < 2 {
		cur = minInt(runCount, 7)
	}
	next := cur + delta
	if next < 2 {
		next = 2
	}
	if next > runCount {
		next = runCount
	}
	if next == cur {
		return false
	}
	v.BaselineIdx = next
	v.Scroll = 0
	return true
}

// ToggleSnapshot flips between Run Changelog Diff and Machine Snapshot Drift, triggering
// an async load via loadFn the first time Snapshot Drift is opened.
func (v *HistoryDiffView) ToggleSnapshot(loadFn func() (state.SnapshotDiff, bool)) tea.Cmd {
	v.SnapshotMode = !v.SnapshotMode
	v.Scroll = 0
	if v.SnapshotMode && !v.SnapLoaded && !v.SnapLoading && loadFn != nil {
		v.SnapLoading = true
		return LoadSnapshotDiffCmd(loadFn)
	}
	return nil
}

// HandleKey processes navigation, baseline stepping, snapshot toggle, and exit inside Tab 7 diff view.
func (v *HistoryDiffView) HandleKey(msg tea.KeyMsg, runs []*state.RunRecord, w, bodyH int, theme Theme, loadSnap func() (state.SnapshotDiff, bool)) (closed bool, cmd tea.Cmd) {
	key := msg.String()
	maxOff, contentH := v.maxScroll(runs, w, bodyH, theme)

	if scrollOffset(&v.Scroll, maxOff, maxInt(1, contentH-1), key) {
		return false, nil
	}
	switch key {
	case "d", "esc":
		return true, nil
	case "<", ",":
		if !v.SnapshotMode {
			v.StepBaseline(-1, len(runs))
		}
	case ">", ".":
		if !v.SnapshotMode {
			v.StepBaseline(1, len(runs))
		}
	case "s", "S":
		return false, v.ToggleSnapshot(loadSnap)
	}
	return false, nil
}

// maxScroll returns how far the diff can scroll and how many lines it shows.
func (v HistoryDiffView) maxScroll(runs []*state.RunRecord, w, bodyH int, theme Theme) (maxOff, contentH int) {
	contentH = maxInt(1, maxInt(4, bodyH-CardChromeRows(theme))-2)
	return maxInt(0, len(v.bodyLines(runs, CardInnerWidth(w, theme), theme))-contentH), contentH
}

func (v HistoryDiffView) scrolls(runs []*state.RunRecord, w, bodyH int, theme Theme) bool {
	maxOff, _ := v.maxScroll(runs, w, bodyH, theme)
	return maxOff > 0
}

func (v HistoryDiffView) bodyLines(runs []*state.RunRecord, iw int, theme Theme) []string {
	if v.SnapshotMode {
		return renderSnapshotDiffLines(v.SnapDiff, v.SnapLoading, v.SnapLoaded, v.SnapOK, iw, theme)
	}
	toIdx := v.BaselineIdx
	if toIdx < 1 {
		toIdx = defaultDiffBaselineIdx(len(runs), 0)
	}
	diff := state.ComputeRunDiff(runs, 1, toIdx)
	return buildFullRunDiffLines(diff, iw, theme)
}

// Render renders the full-body-height Tab 7 diff card (Run Changelog Diff or Machine Snapshot Drift).
func (v HistoryDiffView) Render(runs []*state.RunRecord, w, bodyH int, theme Theme) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	viewH := maxInt(4, bodyH-CardChromeRows(theme))
	contentH := maxInt(1, viewH-2)

	toIdx := v.BaselineIdx
	if toIdx < 1 {
		toIdx = defaultDiffBaselineIdx(len(runs), 0)
	}

	var title, meta, modeLeft, modeRight string
	var body []string
	compact := iw < 76
	if v.SnapshotMode {
		title = IconPrefix(ic.TabChanges, "macup diff · Machine Snapshot Drift")
		if v.SnapLoading {
			meta = "loading"
		} else if v.SnapOK {
			meta = fmt.Sprintf("+%d -%d ~%d", v.SnapDiff.TotalAdded, v.SnapDiff.TotalRemoved, v.SnapDiff.TotalChanged)
		} else {
			meta = "unavailable"
		}
		if compact {
			modeLeft = theme.CyanBold.Render("Snapshot Drift")
			modeRight = theme.RenderKeyHint("s", "Changelog", false) + "  " + theme.RenderKeyHint("d", "Runs", false)
		} else {
			modeLeft = theme.CyanBold.Render("Snapshot Drift") + theme.Subtle.Render(SanitizeText("  ·  changes outside macup", ascii))
			modeRight = theme.RenderKeyHint("s", "Run Changelog", false) + "  " + theme.RenderKeyHint("d", "Runs", false)
		}
		body = renderSnapshotDiffLines(v.SnapDiff, v.SnapLoading, v.SnapLoaded, v.SnapOK, iw, theme)
	} else {
		diff := state.ComputeRunDiff(runs, 1, toIdx)
		if diff.RunCount <= 1 {
			title = IconPrefix(ic.TabChanges, fmt.Sprintf("macup diff · Run #%d", maxInt(1, diff.FromRun)))
		} else {
			title = IconPrefix(ic.TabChanges, fmt.Sprintf("macup diff · Runs #1..#%d (%s)", diff.ToRun, pluralStr(diff.RunCount, "run", "runs")))
		}
		metaParts := []string{pluralStr(diff.TotalUpdates, "update", "updates")}
		if diff.NetDiskKiB >= 51200 {
			metaParts = append(metaParts, "+"+formatGB(diff.NetDiskKiB)+" freed")
		} else if diff.NetDiskKiB <= -51200 {
			metaParts = append(metaParts, "-"+formatGB(-diff.NetDiskKiB))
		}
		meta = strings.Join(metaParts, " · ")
		if compact {
			stepCue := fmt.Sprintf("#1..#%d of %d", diff.ToRun, len(runs))
			modeLeft = theme.Bold.Render(SanitizeText(stepCue, ascii)) + " " + theme.RenderKeyHint("</>", "step", false)
			if v.NoSnapshot {
				modeRight = theme.RenderKeyHint("d", "Runs", false)
			} else {
				modeRight = theme.RenderKeyHint("s", "Snapshot", false) + "  " + theme.RenderKeyHint("d", "Runs", false)
			}
		} else {
			stepCue := fmt.Sprintf("Baseline: #1..#%d of %d", diff.ToRun, len(runs))
			modeLeft = theme.Bold.Render(SanitizeText(stepCue, ascii)) + "  " + theme.RenderKeyHint("</>", "step", false)
			if v.NoSnapshot {
				modeRight = theme.RenderKeyHint("d", "Runs", false)
			} else {
				modeRight = theme.RenderKeyHint("s", "Snapshot Drift", false) + "  " + theme.RenderKeyHint("d", "Runs", false)
			}
		}
		body = buildFullRunDiffLines(diff, iw, theme)
	}
	if rw := lipgloss.Width(modeRight); lipgloss.Width(modeLeft)+rw+2 > iw {
		modeLeft = TruncateStyled(modeLeft, maxInt(8, iw-rw-2), ascii)
	}

	scroll := clampScroll(v.Scroll, len(body), contentH)
	var rows []string
	rows = append(rows, FitLineLeftRight(modeLeft, modeRight, iw))
	rows = append(rows, RenderHairline(theme, iw))
	rows = append(rows, slicePlain(body, scroll, contentH)...)

	meta = prependScrollRange(SanitizeText(meta, ascii), scroll, contentH, len(body), theme)
	card := RenderTitledCard(title, meta, rows, w, viewH, theme.BorderFocus, theme.BorderFocusC, theme)
	return padToHeight(card, bodyH)
}

func buildFullRunDiffLines(d state.RunDiff, iw int, theme Theme) []string {
	ascii := theme.IsASCII()
	if d.RunCount == 0 {
		return []string{"", "  " + theme.Dim.Render("No runs found in the requested window.")}
	}
	var lines []string
	winTxt := fmt.Sprintf("Window: %s -> %s  ·  %s (%s)",
		d.FromTime.Format("Mon 02 Jan 15:04"), d.ToTime.Format("Mon 02 Jan 15:04"),
		pluralStr(d.UniqueItems, "unique package", "unique packages"),
		pluralStr(d.TotalUpdates, "total update", "total updates"))
	lines = append(lines, theme.Dim.Render(ClipRunes(SanitizeText(winTxt, ascii), iw, ascii)), "")

	if len(d.Groups) == 0 {
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines = append(lines, "  "+gs.Render(g)+" "+theme.Green.Render("No package changes recorded across this window."))
	} else {
		for gi, grp := range d.Groups {
			items := d.ByGroup[grp]
			hdr := IconPrefix(theme.Icons.Group(grp), grp)
			if len(items) > 0 {
				hdr += fmt.Sprintf(" (%d)", len(items))
			}
			lines = append(lines, theme.LaneHdr.Render(ClipRunes(SanitizeText(hdr, ascii), iw, ascii)))
			for _, it := range items {
				disp := ClipRunes(SanitizeText(it.Display, ascii), maxInt(12, iw-4), ascii)
				suffix := ""
				if it.Runs > 1 {
					suffix = theme.Subtle.Render(fmt.Sprintf(" (%dx)", it.Runs))
				}
				lines = append(lines, "  "+ColorizeArrows(disp, theme, lipgloss.NewStyle())+suffix)
			}
			if gi < len(d.Groups)-1 {
				lines = append(lines, "")
			}
		}
	}

	summaryBits := []string{
		pluralStr(d.UniqueItems, "unique package", "unique packages"),
		fmt.Sprintf("runs #%d..#%d", d.FromRun, d.ToRun),
	}
	if d.TotalWarnings > 0 {
		summaryBits = append(summaryBits, pluralStr(d.TotalWarnings, "warning", "warnings"))
	}
	if d.TotalFailures > 0 {
		summaryBits = append(summaryBits, pluralStr(d.TotalFailures, "failure", "failures"))
	}
	lines = append(lines, RenderHairline(theme, iw), theme.Dim.Render(ClipRunes(SanitizeText(strings.Join(summaryBits, " · "), ascii), iw, ascii)))
	return lines
}

func renderSnapshotDiffLines(d state.SnapshotDiff, loading, loaded, ok bool, iw int, theme Theme) []string {
	ascii := theme.IsASCII()
	if loading {
		return []string{"", "  " + theme.Cyan.Render(SanitizeText("Comparing latest two machine snapshots…", ascii))}
	}
	if !loaded || !ok {
		return []string{
			"",
			"  " + theme.Dim.Render("Machine snapshot drift needs at least two saved snapshots."),
			"  " + theme.Subtle.Render("Run 'macup' or 'macup snapshot' twice to track changes outside macup."),
		}
	}
	var lines []string
	winTxt := fmt.Sprintf("Snapshots: %s -> %s  ·  +%d added · -%d removed · ~%d changed",
		d.OlderAt.Format("Mon 02 Jan 15:04"), d.NewerAt.Format("Mon 02 Jan 15:04"),
		d.TotalAdded, d.TotalRemoved, d.TotalChanged)
	lines = append(lines, theme.Dim.Render(ClipRunes(SanitizeText(winTxt, ascii), iw, ascii)), "")
	if len(d.Skipped) > 0 {
		note := "Not compared, one snapshot could not read: " + strings.Join(d.Skipped, ", ")
		for _, ln := range wrapText(SanitizeText(note, ascii), maxInt(20, iw-2), ascii) {
			lines = append(lines, "  "+theme.Yellow.Render(ln))
		}
		lines = append(lines, "")
	}
	if len(d.Sections) == 0 {
		g, gs := theme.StatusGlyph(state.StatusOK)
		msg := "No changes outside macup between the latest two snapshots."
		if len(d.Skipped) > 0 {
			msg = "No changes in the sections that could be compared."
		}
		lines = append(lines, "  "+gs.Render(g)+" "+theme.Green.Render(msg))
		return lines
	}
	for si, sec := range d.Sections {
		lines = append(lines, theme.LaneHdr.Render(ClipRunes(SanitizeText(sec.Category, ascii), iw, ascii)))
		for _, a := range sec.Added {
			lines = append(lines, "  "+theme.Green.Render("+ "+ClipRunes(SanitizeText(a, ascii), maxInt(12, iw-4), ascii)))
		}
		for _, r := range sec.Removed {
			lines = append(lines, "  "+theme.Red.Render("- "+ClipRunes(SanitizeText(r, ascii), maxInt(12, iw-4), ascii)))
		}
		for _, c := range sec.Changed {
			lines = append(lines, "  "+theme.Yellow.Render("~ "+ClipRunes(SanitizeText(c, ascii), maxInt(12, iw-4), ascii)))
		}
		if si < len(d.Sections)-1 {
			lines = append(lines, "")
		}
	}
	return lines
}

// ---- Tab 7: History & Run-over-Run Diff ----

func (m *ReportModel) syncHistoryScroll() {
	listRows := maxInt(1, m.historyListInnerHeight(ShellWidth(m.width), m.bodyHeight())-2)
	m.histScroll = clampScroll(keepCursorVisible(m.histCursor, m.histScroll, listRows), len(m.histRuns), listRows)
}

func (m ReportModel) handleHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	runs := m.histRuns
	key := msg.String()
	if m.histDiffMode {
		if key == "b" {
			m.openRollbackInspector("")
			return m, nil
		}
		if key == "s" || key == "S" {
			if !m.histDiff.SnapshotMode && m.actions.LoadSnapshotDiff == nil {
				return m, m.setToast("Snapshot drift unavailable in this mode", false)
			}
		}
		if m.histDiff.BaselineIdx < 1 && len(runs) > 0 {
			m.histDiff.BaselineIdx = defaultDiffBaselineIdx(len(runs), m.histCursor)
		}
		closed, cmd := m.histDiff.HandleKey(msg, runs, ShellWidth(m.width), m.bodyHeight(), m.theme, m.actions.LoadSnapshotDiff)
		if closed {
			m.histDiffMode = false
			m.syncHistoryScroll()
			return m, nil
		}
		return m, cmd
	}

	if moveCursor(&m.histCursor, len(runs), key) {
		m.syncHistoryScroll()
		return m, nil
	}
	switch key {
	case "d":
		if len(runs) < 2 {
			return m, m.setToast("Need at least 2 saved runs to compare", false)
		}
		m.histDiffMode = true
		m.histDiff.NoSnapshot = m.actions.LoadSnapshotDiff == nil
		m.histDiff.Reset(runs, m.histCursor)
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
			m.chgStepMap[ch.Group+"\x00"+markedDisplay(ch)] = st.ID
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
		toIdx := defaultDiffBaselineIdx(len(runs), cur)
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
	summary := emptyChangesText(sel.DryRun)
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

	if m.histDiffMode {
		dv := m.histDiff
		dv.NoSnapshot = m.actions.LoadSnapshotDiff == nil
		if dv.BaselineIdx < 1 {
			dv.BaselineIdx = defaultDiffBaselineIdx(len(runs), m.histCursor)
		}
		return dv.Render(runs, w, bodyH, m.theme)
	}

	bottomCard := m.renderHistoryBottomCard(w)
	bottomH := strings.Count(bottomCard, "\n") + 1
	listInnerH := maxInt(4, bodyH-bottomH-CardChromeRows(m.theme))

	showDisk := w >= 78
	showSpeed := w >= 88
	var hdrCols string
	if showDisk && showSpeed {
		hdrCols = "  #    WHEN              STATUS      DURATION      UPDATES   DISK"
	} else if showDisk {
		hdrCols = "  #    WHEN              STATUS      DUR     UPDATES   DISK"
	} else {
		hdrCols = "  #    WHEN              STATUS      DUR     UPDATES"
	}
	var rows []string
	if len(runs) >= 2 {
		diffBtn := m.theme.RenderKeyHint("d", "Changelog Diff", m.histDiffMode)
		rows = append(rows, FitLineLeftRight(m.theme.Subtle.Render(hdrCols), diffBtn, iw))
	} else {
		rows = append(rows, m.theme.Subtle.Render(hdrCols))
	}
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
		resLbl := r.Result
		if resLbl == "interrupted" {
			resLbl = "stopped"
		}
		core := fmt.Sprintf("%s %-16s  %s %-8s  %s  %s",
			numCell,
			r.Start.Format("Mon 02 Jan 15:04"),
			gs.Render(g),
			PadRightRunes(resLbl, 8, ascii),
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

	histMeta := prependScrollRange(fmt.Sprintf("last %s · * loaded", pluralStr(len(runs), "run", "runs")), scroll, maxListRows, len(runLines), m.theme)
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
