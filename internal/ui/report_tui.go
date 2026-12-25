package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type reportTab int

const (
	tabOverview reportTab = iota
	tabChanges
	tabAttention
	tabSteps
	tabLogs
	tabApps
	tabHistory
	tabCount
)

type stepsSortMode int

const (
	sortLaneOrder stepsSortMode = iota
	sortSlowest
	sortStatus
)

func (s stepsSortMode) label() string {
	switch s {
	case sortSlowest:
		return "slowest"
	case sortStatus:
		return "status"
	default:
		return "lane order"
	}
}

type changeRow struct {
	isGroup bool
	group   string
	count   int
	change  state.Change
	stepID  string
}

// ReportModel is the interactive 7-tab Bubble Tea report workspace.
type ReportModel struct {
	theme         Theme
	rec           *state.RunRecord
	digest        RunDigest
	actions       ReportActions
	rules         *state.RuleSet
	autopilotSnap *AutopilotSnapshot
	viewingLatest bool
	viewingRunNum int // 1-based index when viewing a historical run from Tab 7

	width  int
	height int

	activeTab      reportTab
	overlay        activeOverlay
	helpScroll     int
	paletteIn      textinput.Model
	paletteCur     int
	paletteScroll  int
	docScroll      int
	doctorLoading  bool
	doctorRep      DoctorReport
	settingsMod    SettingsModel
	autopilotMod   AutopilotModel
	rollbackList   []*state.RollbackRecord
	rollbackQuar   []state.QuarantineEntry
	rollbackCur    int
	rollbackScroll int
	rollbackFilter string
	arcade         ArcadeGame
	notes          notesModalState
	providersOv    ProvidersOverlay
	brandClicks    int
	lastBrandTap   time.Time
	quitting       bool
	relaunch       RelaunchMode

	// Toast & inline confirmation & search
	toastText string
	toastWarn bool
	toastSeq  int
	confirm   confirmState
	taskModal *taskModalState
	taskSeq   int
	searching bool
	searchIn  textinput.Model
	query     string

	// Tab 1: Overview scroll
	overScroll int

	// Tab 2: Changes
	chgCursor    int
	chgScroll    int
	chgCollapsed map[string]bool
	chgRows      []changeRow
	chgStepMap   map[string]string // change display -> stepID

	// Tab 3: Attention
	attnCursor  int
	attnScroll  int
	showSnoozed bool

	// Tab 4: Steps
	stepCursor   int
	stepScroll   int
	stepSort     stepsSortMode
	stepFilter   filterMode
	stepExpanded map[string]bool

	// Tab 5: Logs
	logsLoaded    bool
	allLogs       []string
	logsByStep    map[string][]string
	logStepList   []string // "" for All steps, then each step.ID
	logStepIdx    int
	logSideScroll int
	logScroll     int
	logWrap       bool
	logMatchIdx   []int
	logCurMatch   int

	// Tab 6: Apps Audit & Multi-Select Adopt
	appsLoaded   bool
	appsLoading  bool
	appsList     []state.UnmanagedApp
	appsRunning  map[string]bool
	appsSelected map[string]bool
	appsAdopted  map[string]bool
	appsOutcomes map[string]AdoptOutcome
	appsFilter   appsFilterMode
	appsCursor   int
	appsScroll   int

	// Tab 7: History & Run Diff
	histLoaded   bool
	histRuns     []*state.RunRecord
	histCursor   int
	histScroll   int
	histDiffMode bool
	histDiff     HistoryDiffView
}

func NewReportModel(rec *state.RunRecord, theme Theme, width, height int, actions ReportActions) ReportModel {
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 34
	}
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "type to filter…"
	ti.CharLimit = 80

	var rules *state.RuleSet
	if actions.LoadRules != nil {
		rules = actions.LoadRules()
	}
	if rules == nil {
		rules = state.NewRuleSet()
	}

	var apSnap *AutopilotSnapshot
	if actions.PreloadedAutopilot != nil {
		cp := *actions.PreloadedAutopilot
		apSnap = &cp
	}

	if rec == nil {
		rec = &state.RunRecord{}
	}
	d := DigestRunWithRules(rec, rules, time.Now())
	collapsed := make(map[string]bool)
	if d.TotalChanges > 25 {
		for _, g := range d.Groups {
			if len(d.ByGroup[g]) > 8 {
				collapsed[g] = true
			}
		}
	}

	stepMap := make(map[string]string)
	for _, st := range rec.Steps {
		for _, ch := range st.Changes {
			stepMap[ch.Group+"\x00"+ch.Display] = st.ID
		}
	}

	stepList := []string{""}
	inMemByStep := make(map[string][]string)
	var inMemAll []string
	hasInMem := false
	for _, st := range rec.Steps {
		stepList = append(stepList, st.ID)
		if len(st.LogLines) > 0 {
			hasInMem = true
			inMemByStep[st.ID] = append([]string(nil), st.LogLines...)
			for _, ln := range st.LogLines {
				inMemAll = append(inMemAll, "["+st.ID+"] "+ln)
			}
		}
	}

	m := ReportModel{
		theme:         theme,
		rec:           rec,
		digest:        d,
		actions:       actions,
		rules:         rules,
		autopilotSnap: apSnap,
		viewingLatest: true,
		viewingRunNum: 1,
		width:         width,
		height:        height,
		activeTab:     tabOverview,
		paletteIn:     newPaletteInput(theme),
		searchIn:      ti,
		chgCollapsed:  collapsed,
		chgStepMap:    stepMap,
		stepExpanded:  make(map[string]bool),
		logsLoaded:    hasInMem,
		allLogs:       inMemAll,
		logsByStep:    inMemByStep,
		logStepList:   stepList,
		appsLoaded:    len(actions.PreloadedApps) > 0,
		appsList:      append([]state.UnmanagedApp(nil), actions.PreloadedApps...),
		appsRunning:   make(map[string]bool),
		appsSelected:  make(map[string]bool),
		appsAdopted:   make(map[string]bool),
		appsOutcomes:  make(map[string]AdoptOutcome),
	}
	if m.appsLoaded {
		if running := m.detectRunningApps(); running != nil {
			m.appsRunning = running
		}
	}
	m.hydrateAttentionQuarantine()
	m.rebuildChangeRows()
	if len(m.chgRows) > 1 && m.chgRows[0].isGroup && !m.chgRows[1].isGroup {
		m.chgCursor = 1
	}
	return m
}

func (m ReportModel) Init() tea.Cmd {
	return m.ensureHistoryLoadedCmd()
}

// RelaunchMode reports any post-exit full-TUI relaunch requested via `x` or the Command Palette.
func (m ReportModel) RelaunchMode() RelaunchMode { return m.relaunch }

func (m ReportModel) Record() *state.RunRecord { return m.rec }

// SetInitialTab selects the starting tab by name (overview, changes, attention,
// steps, logs, apps, history) for `macup report --tab` and macup:// deeplinks.
func (m *ReportModel) SetInitialTab(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "overview", "1":
		m.activeTab = tabOverview
	case "changes", "2":
		m.activeTab = tabChanges
	case "attention", "triage", "3":
		m.activeTab = tabAttention
	case "steps", "4":
		m.activeTab = tabSteps
	case "logs", "5":
		m.activeTab = tabLogs
	case "apps", "6":
		m.activeTab = tabApps
	case "history", "7":
		m.activeTab = tabHistory
	default:
		return false
	}
	return true
}

func (m *ReportModel) openSettings() {
	var cur AppSettings
	if m.actions.LoadSettings != nil {
		cur = m.actions.LoadSettings()
	} else {
		cur = AppSettingsFromConfig(nil)
	}
	m.settingsMod = NewSettingsModel(cur, m.theme, false, m.actions.SaveSettings)
	m.settingsMod.width = m.width
	m.settingsMod.height = m.height
	m.setOverlay(overlaySettings)
}

func (m *ReportModel) openDoctor() tea.Cmd {
	if m.actions.RunDoctor == nil {
		return m.setToast("Run 'macup doctor' from your shell for full diagnostics", false)
	}
	m.setOverlay(overlayDoctor)
	m.docScroll = 0
	m.doctorLoading = true
	return func() tea.Msg {
		return doctorLoadedMsg{report: m.actions.RunDoctor()}
	}
}

func (m *ReportModel) launchArcade() tea.Cmd {
	m.brandClicks = 0
	m.arcade = NewArcadeGame()
	m.arcade.Resize(ShellWidth(m.width), m.bodyHeight())
	m.arcade.seq++
	m.setOverlay(overlayArcade)
	return m.arcade.tickCmd()
}

// reconcilePostExec reloads rules.json, refreshes Rollback snapshots (re-anchoring cursor
// by ID), and recomputes the digest. Use reconcilePostExecCmd when returning a tea.Cmd so
// Autopilot.Refresh runs asynchronously off Update().
func (m *ReportModel) reconcilePostExec() {
	if m.actions.LoadRules != nil {
		if rs := m.actions.LoadRules(); rs != nil {
			m.rules = rs
		}
	}
	if m.actions.LoadRollbacks != nil && (m.overlay == overlayRollback || len(m.rollbackList) > 0) {
		m.reloadRollbacksReanchored()
	}
	m.refreshDigestPreserveResolved()
}

func (m *ReportModel) reloadRollbacksReanchored() {
	if m.actions.LoadRollbacks == nil {
		return
	}
	var anchorID string
	if old := m.filteredRollbacks(); m.rollbackCur >= 0 && m.rollbackCur < len(old) && old[m.rollbackCur] != nil {
		anchorID = old[m.rollbackCur].ID
	}
	m.rollbackList, m.rollbackQuar = m.actions.LoadRollbacks()
	recs := m.filteredRollbacks()
	if anchorID != "" {
		for i, r := range recs {
			if r != nil && r.ID == anchorID {
				m.rollbackCur = i
				return
			}
		}
	}
	if m.rollbackCur >= len(recs) {
		m.rollbackCur = maxInt(0, len(recs)-1)
	}
}

func (m *ReportModel) rebuildAllLogsFromSteps() {
	if m.rec == nil {
		return
	}
	var all []string
	for _, st := range m.rec.Steps {
		lines := m.logsByStep[st.ID]
		if len(lines) == 0 && len(st.LogLines) > 0 {
			lines = st.LogLines
		}
		for _, ln := range lines {
			all = append(all, "["+st.ID+"] "+ln)
		}
	}
	m.allLogs = all
	m.recomputeLogMatches()
}

// reconcilePostExecCmd reloads rules & rollback snapshots synchronously (re-anchoring
// rollbackCur by ID), refreshes digest preserving resolved flags, and runs Autopilot.Refresh
// asynchronously via tea.Cmd to avoid stalling Update().
func (m *ReportModel) reconcilePostExecCmd() tea.Cmd {
	m.reconcilePostExec()
	if m.actions.Autopilot.Refresh != nil {
		refreshFn := m.actions.Autopilot.Refresh
		return func() tea.Msg {
			return autopilotRefreshedMsg{snap: refreshFn()}
		}
	}
	return nil
}

func (m *ReportModel) hydrateAttentionQuarantine() {
	qState := m.quarantineState()
	if qState == nil {
		return
	}
	changed := false
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if !it.Quarantined && it.isQuarantinedWith(qState) {
			it.Quarantined = true
			changed = true
		}
	}
	if changed {
		m.recomputeUnresolved()
	}
}

func (m *ReportModel) refreshDigestPreserveResolved() {
	resolved := make(map[string]string)
	for _, it := range m.digest.AttentionItems {
		if it.Resolved {
			key := it.StepID + "\x00" + it.AppName + "\x00" + it.Title
			resolved[key] = it.ResolvedNote
		}
	}
	m.digest = DigestRunWithRules(m.rec, m.rules, time.Now())
	qState := m.quarantineState()
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		key := it.StepID + "\x00" + it.AppName + "\x00" + it.Title
		if note, ok := resolved[key]; ok {
			it.Resolved = true
			it.ResolvedNote = note
		}
		if !it.Quarantined && it.isQuarantinedWith(qState) {
			it.Quarantined = true
		}
	}
	m.recomputeUnresolved()
	m.chgStepMap = make(map[string]string)
	for _, st := range m.rec.Steps {
		for _, ch := range st.Changes {
			m.chgStepMap[ch.Group+"\x00"+ch.Display] = st.ID
		}
	}
	m.rebuildChangeRows()
	vis := m.visibleAttentionItems()
	if m.attnCursor >= len(vis) && len(vis) > 0 {
		m.attnCursor = len(vis) - 1
	}
	if len(vis) == 0 {
		m.attnCursor = 0
	}
}

func (m *ReportModel) rebuildChangeRows() {
	q := strings.ToLower(strings.TrimSpace(m.query))
	var rows []changeRow
	for _, g := range m.digest.Groups {
		var matched []state.Change
		for _, ch := range m.digest.ByGroup[g] {
			if q == "" || strings.Contains(strings.ToLower(ch.Display), q) || strings.Contains(strings.ToLower(g), q) {
				matched = append(matched, ch)
			}
		}
		if len(matched) == 0 {
			continue
		}
		rows = append(rows, changeRow{isGroup: true, group: g, count: len(matched)})
		if !m.chgCollapsed[g] || q != "" {
			for _, ch := range matched {
				rows = append(rows, changeRow{
					group:  g,
					change: ch,
					stepID: m.chgStepMap[g+"\x00"+ch.Display],
				})
			}
		}
	}
	m.chgRows = rows
	if m.chgCursor >= len(rows) && len(rows) > 0 {
		m.chgCursor = len(rows) - 1
	}
	if m.chgCursor < 0 {
		m.chgCursor = 0
	}
}

func (m *ReportModel) ensureLogsLoaded() {
	if m.logsLoaded {
		return
	}
	m.logsLoaded = true
	all, byStep := LoadStepLogsFromFile(m.rec.LogPath)
	m.allLogs = all
	m.logsByStep = byStep
}

func (m *ReportModel) switchTab(t reportTab) tea.Cmd {
	if m.activeTab != t && m.query != "" {
		m.query = ""
		m.searchIn.SetValue("")
		m.rebuildChangeRows()
		m.recomputeLogMatches()
		m.clampAppsCursor()
	}
	m.activeTab = t
	switch t {
	case tabLogs:
		m.ensureLogsLoaded()
	case tabApps:
		return m.ensureAppsLoadedCmd(false)
	case tabHistory:
		return m.ensureHistoryLoadedCmd()
	}
	return nil
}

func (m ReportModel) bodyHeight() int {
	h := m.height - 8
	if h < 8 {
		h = 8
	}
	return h
}

func (m *ReportModel) jumpToStepLogs(stepID string) {
	m.ensureLogsLoaded()
	m.activeTab = tabLogs
	m.logScroll = 0
	for i, id := range m.logStepList {
		if id == stepID {
			m.logStepIdx = i
			viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
			m.logSideScroll = clampScroll(keepCursorVisible(i, m.logSideScroll, viewH), len(m.logStepList), viewH)
			return
		}
	}
	m.logStepIdx = 0
	m.logSideScroll = 0
}

func (m *ReportModel) setToast(text string, warn bool) tea.Cmd {
	return m.setToastFor(text, warn, 3500*time.Millisecond)
}

func (m *ReportModel) setToastFor(text string, warn bool, d time.Duration) tea.Cmd {
	m.toastSeq++
	m.toastText = text
	m.toastWarn = warn
	seq := m.toastSeq
	return tea.Tick(d, func(time.Time) tea.Msg {
		return toastClearMsg{seq: seq}
	})
}

func (m ReportModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.taskModal != nil {
		switch msg.(type) {
		case taskEventMsg, taskSpinTickMsg, tea.KeyMsg, tea.MouseMsg:
			mod, cmd, _ := m.handleTaskModalUpdate(msg)
			return mod, cmd
		}
	}
	switch msg := msg.(type) {
	case taskEventMsg, taskSpinTickMsg:
		return m, nil

	case autopilotRefreshedMsg:
		cp := msg.snap
		m.autopilotSnap = &cp
		if m.overlay == overlayAutopilot {
			apSnap := msg.snap
			apSnap.Rules = m.ensureRules()
			m.autopilotMod.snap = apSnap
		}
		return m, nil

	case tea.WindowSizeMsg:
		oldWidth := m.width
		m.width = msg.Width
		m.height = msg.Height
		m.settingsMod.width = msg.Width
		m.settingsMod.height = msg.Height
		m.autopilotMod.width = msg.Width
		m.autopilotMod.height = msg.Height
		if m.overlay == overlayArcade {
			m.arcade.Resize(ShellWidth(m.width), m.bodyHeight())
		}
		if m.overlay == overlayNotes {
			m.primeNotesCache()
		}
		if m.activeTab == tabSteps {
			m.syncStepScroll(m.filteredSteps())
		}
		// Terminal can retain the previous right pane in the new margin.
		if m.width > 0 && m.width < oldWidth {
			return m, tea.ClearScreen
		}
		return m, nil

	case tea.MouseMsg:
		return m.handleMouse(msg)

	case toastClearMsg:
		if msg.seq == m.toastSeq {
			m.toastText = ""
		}
		return m, nil

	case toastMsg:
		return m, m.setToast(msg.text, msg.warn)

	case adoptDoneMsg:
		return m.handleAdoptDone(msg)

	case batchAdoptDoneMsg:
		return m.handleBatchAdoptDone(msg)

	case appsLoadedMsg:
		m.appsLoading = false
		m.appsLoaded = true
		m.appsList = msg.apps
		m.appsOutcomes = make(map[string]AdoptOutcome)
		if msg.running != nil {
			m.appsRunning = msg.running
		}
		if len(m.appsSelected) > 0 {
			adoptable := make(map[string]bool, len(m.appsList))
			for _, a := range m.appsList {
				if m.isAppAdoptable(a) {
					adoptable[a.HomebrewCask] = true
				}
			}
			for cask := range m.appsSelected {
				if !adoptable[cask] {
					delete(m.appsSelected, cask)
				}
			}
		}
		m.clampAppsCursor()
		return m, nil

	case historyLoadedMsg:
		m.histLoaded = true
		m.histRuns = msg.runs
		return m, nil

	case SnapshotDiffLoadedMsg:
		m.histDiff.ApplySnapshotLoaded(msg)
		return m, nil

	case ProvidersLoadedMsg:
		m.providersOv.SetRows(msg.Rows)
		return m, nil

	case doctorLoadedMsg:
		m.doctorLoading = false
		m.doctorRep = msg.report
		return m, nil

	case retryDoneMsg:
		if msg.res == nil {
			return m, nil
		}
		if len(msg.res.Records) > 0 {
			patchRunRecordForRetry(m.rec, msg.res.Records)
			if m.logsByStep == nil {
				m.logsByStep = make(map[string][]string)
			}
			for _, nr := range msg.res.Records {
				if len(nr.LogLines) > 0 {
					m.logsByStep[nr.ID] = append([]string(nil), nr.LogLines...)
				}
			}
			m.rebuildAllLogsFromSteps()
			recCmd := m.reconcilePostExecCmd()
			if m.actions.PersistRun != nil && m.rec != nil {
				m.actions.PersistRun(m.rec)
			}
			pastVerb := "Retried"
			dryTag := ""
			if m.isDryRun() {
				pastVerb = "Re-checked"
				dryTag = " (dry-run)"
			}
			if len(msg.res.Records) == 1 {
				nr := msg.res.Records[0]
				if nr.Status == state.StatusOK {
					return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("✔ %s %s%s — ok (%s)", pastVerb, nr.ShortName, dryTag, FormatDur(nr.DurationSec)), false))
				}
				return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("! %s %s%s — %s (%s)", pastVerb, nr.ShortName, dryTag, nr.Status, nr.Summary), true))
			}
			return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("✔ %s %d steps%s", pastVerb, len(msg.res.Records), dryTag), false))
		}
		if msg.res.Err != nil {
			return m, m.setToast("Retry failed: "+msg.res.Err.Error(), true)
		}
		return m, nil

	case deferredUpgradeDoneMsg:
		if msg.res == nil {
			return m, nil
		}
		if msg.res.Err == nil {
			m.markPackageResolved(msg.res.Kind, msg.res.Cask, "")
			recCmd := m.reconcilePostExecCmd()
			if m.actions.PersistRun != nil && m.rec != nil {
				m.actions.PersistRun(m.rec)
			}
			lbl := msg.res.Cask
			if msg.res.AppName != "" {
				lbl = msg.res.AppName + " (" + msg.res.Cask + ")"
			}
			kindLbl := "cached cask"
			if msg.res.Kind == "formula" {
				kindLbl = "formula"
			}
			return m, tea.Batch(recCmd, m.setToast("✔ Upgraded "+kindLbl+" "+lbl, false))
		}
		recCmd := m.reconcilePostExecCmd()
		return m, tea.Batch(recCmd, m.setToast("Upgrade failed for "+msg.res.Cask+": "+msg.res.Err.Error(), true))

	case batchCachedDoneMsg:
		if msg.res == nil {
			return m, nil
		}
		for _, pkg := range msg.res.Upgraded {
			m.markPackageResolved(pkg.Kind, pkg.Name, "")
		}
		recCmd := m.reconcilePostExecCmd()
		if len(msg.res.Upgraded) > 0 && m.actions.PersistRun != nil && m.rec != nil {
			m.actions.PersistRun(m.rec)
		}
		if len(msg.res.Upgraded) > 0 && len(msg.res.Failed) == 0 {
			return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("✔ Applied %d cached updates", len(msg.res.Upgraded)), false))
		}
		if len(msg.res.Upgraded) > 0 {
			return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("Applied %d; %d failed (%s)", len(msg.res.Upgraded), len(msg.res.Failed), strings.Join(msg.res.Failed, ", ")), true))
		}
		if msg.res.Err != nil {
			return m, tea.Batch(recCmd, m.setToast("Batch apply failed: "+msg.res.Err.Error(), true))
		}
		return m, tea.Batch(recCmd, m.setToast("No cached updates were applied", true))

	case migrateDoneMsg:
		if msg.res == nil {
			return m, nil
		}
		if msg.res.Err == nil {
			m.markPackageResolved(msg.res.Kind, msg.res.OldPkg, msg.res.Replacement)
			recCmd := m.reconcilePostExecCmd()
			if m.actions.PersistRun != nil && m.rec != nil {
				m.actions.PersistRun(m.rec)
			}
			return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("✔ Migrated %s -> %s", msg.res.OldPkg, msg.res.Replacement), false))
		}
		recCmd := m.reconcilePostExecCmd()
		return m, tea.Batch(recCmd, m.setToast("Migration failed: "+msg.res.Err.Error(), true))

	case rollbackDoneMsg:
		if msg.res == nil {
			return m, nil
		}
		recCmd := m.reconcilePostExecCmd()
		if msg.res.Err == nil && msg.res.Record != nil {
			return m, tea.Batch(recCmd, m.setToast(fmt.Sprintf("✔ Rolled back %s to %s", msg.res.Record.Name, msg.res.Record.OldVer), false))
		}
		if msg.res.Err != nil {
			return m, tea.Batch(recCmd, m.setToast("Rollback failed: "+msg.res.Err.Error(), true))
		}
		return m, recCmd

	case pinDoneMsg:
		if msg.err != nil {
			return m, m.setToast("Pin failed: "+msg.err.Error(), true)
		}
		return m, m.setToast("✔ "+msg.msg, false)

	case pagerDoneMsg:
		return m, nil

	case arcadeTickMsg:
		if m.overlay == overlayArcade && msg.seq == m.arcade.seq {
			m.arcade.Step()
			return m, m.arcade.tickCmd()
		}
		return m, nil

	case notesSpinTickMsg:
		if m.overlay == overlayNotes && m.notes.loading && msg.reqID == m.notes.reqID {
			m.notes.spinFrame++
			return m, notesSpinTickCmd(msg.reqID)
		}
		return m, nil

	case notesLoadedMsg:
		if m.overlay != overlayNotes || msg.reqID != m.notes.reqID {
			return m, nil
		}
		if m.notes.cancel != nil {
			m.notes.cancel()
			m.notes.cancel = nil
		}
		m.notes.loading = false
		m.notes.result = msg.result
		m.notes.scroll = 0
		m.primeNotesCache()
		return m, nil

	case tea.KeyMsg:
		if model, cmd, handled := m.handleOverlayKey(msg); handled {
			return model, cmd
		}

		if m.confirm.kind != confirmNone {
			return m.handleConfirmKey(msg)
		}

		if m.searching {
			switch msg.String() {
			case "esc":
				m.searching = false
				m.query = ""
				m.searchIn.SetValue("")
				m.rebuildChangeRows()
				m.recomputeLogMatches()
				m.clampAppsCursor()
				return m, nil
			case "enter":
				m.searching = false
				m.query = m.searchIn.Value()
				m.rebuildChangeRows()
				m.recomputeLogMatches()
				m.clampAppsCursor()
				if m.activeTab == tabLogs && len(m.logMatchIdx) > 0 {
					m.logCurMatch = 0
					m.logScroll = m.logMatchIdx[0]
				}
				return m, nil
			default:
				var cmd tea.Cmd
				m.searchIn, cmd = m.searchIn.Update(msg)
				m.query = m.searchIn.Value()
				m.rebuildChangeRows()
				m.recomputeLogMatches()
				m.clampAppsCursor()
				return m, cmd
			}
		}

		return m.handleKey(msg)
	}
	return m, nil
}
