package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/state"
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

// AdoptExecResult captures the outcome of an interactive `tea.Exec` cask adopt.
type AdoptExecResult struct {
	AppName         string
	Cask            string
	VersionMismatch bool
	Err             error
}

// RetryExecResult captures updated StepRecords from an interactive `tea.Exec` step retry.
type RetryExecResult struct {
	StepIDs []string
	Records []state.StepRecord
	Err     error
}

// DeferredUpgradeExecResult captures the outcome of quitting, upgrading, and reopening a deferred cask.
type DeferredUpgradeExecResult struct {
	AppName string
	Cask    string
	Err     error
}

// ReportActions injects executable callbacks from cmd/macup without coupling ui to providers/runner.
type ReportActions struct {
	BuildAdoptExec           func(appName, cask string, force bool) (tea.ExecCommand, *AdoptExecResult)
	BuildBatchAdoptExec      func(targets []AdoptTarget, forceAll bool) (tea.ExecCommand, *BatchAdoptExecResult)
	BuildRetryExec           func(stepIDs []string) (tea.ExecCommand, *RetryExecResult)
	BuildDeferredUpgradeExec func(appName, cask string) (tea.ExecCommand, *DeferredUpgradeExecResult)
	PinPackage               func(group, name string) (string, error)
	ScanApps                 func(force bool) []state.UnmanagedApp
	LoadHistory              func() []*state.RunRecord
	RunDoctor                func() DoctorReport
	PersistRun               func(rec *state.RunRecord)
	LoadSettings             func() AppSettings
	SaveSettings             func(AppSettings) error
	PreloadedApps            []state.UnmanagedApp
	ScheduleHint             string // optional background schedule summary for All-Clean banner (e.g. "background prefetch · every 6h")
	Standalone               bool   // true when opened via `macup report` / `macup last` (no scrollback receipt printed on exit)
}

type toastClearMsg struct{ seq int }
type toastMsg struct {
	text string
	warn bool
}
type adoptDoneMsg struct{ res *AdoptExecResult }
type retryDoneMsg struct{ res *RetryExecResult }
type deferredUpgradeDoneMsg struct{ res *DeferredUpgradeExecResult }
type pinDoneMsg struct {
	msg string
	err error
}
type pagerDoneMsg struct{ err error }

type confirmKind int

const (
	confirmNone confirmKind = iota
	confirmAdopt
	confirmBatchAdopt
	confirmRetry
	confirmRetryAll
	confirmDeferredUpgrade
	confirmPin
)

type confirmState struct {
	kind     confirmKind
	prompt   string
	appName  string
	cask     string
	outdated bool
	targets  []AdoptTarget
	stepIDs  []string
	pinGroup string
	pinPkg   string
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
	viewingLatest bool
	viewingRunNum int // 1-based index when viewing a historical run from Tab 7

	width  int
	height int

	activeTab     reportTab
	showHelp      bool
	helpScroll    int
	showPalette   bool
	paletteIn     textinput.Model
	paletteCur    int
	paletteScroll int
	showDoctor    bool
	docScroll     int
	doctorLoading bool
	doctorRep     DoctorReport
	showSettings  bool
	settingsMod   SettingsModel
	showArcade    bool
	arcade        ArcadeGame
	brandClicks   int
	lastBrandTap  time.Time
	quitting      bool

	// Toast & inline confirmation & search
	toastText string
	toastWarn bool
	toastSeq  int
	confirm   confirmState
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
	attnCursor int
	attnScroll int

	// Tab 4: Steps
	stepCursor   int
	stepScroll   int
	stepSort     stepsSortMode
	stepFilter   filterMode
	stepExpanded map[string]bool

	// Tab 5: Logs
	logsLoaded  bool
	allLogs     []string
	logsByStep  map[string][]string
	logStepList []string // "" for All steps, then each step.ID
	logStepIdx  int
	logScroll   int
	logWrap     bool
	logMatchIdx []int
	logCurMatch int

	// Tab 6: Apps Audit & Multi-Select Adopt
	appsLoaded   bool
	appsLoading  bool
	appsList     []state.UnmanagedApp
	appsRunning  map[string]bool
	appsSelected map[string]bool
	appsAdopted  map[string]bool
	appsFilter   appsFilterMode
	appsCursor   int
	appsScroll   int

	// Tab 7: History & Run Diff
	histLoaded   bool
	histRuns     []*state.RunRecord
	histCursor   int
	histScroll   int
	histDiffMode bool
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

	d := DigestRun(rec)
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
	}
	if m.appsLoaded {
		m.appsRunning = detectRunningAppNames()
	}
	m.rebuildChangeRows()
	return m
}

func (m ReportModel) Init() tea.Cmd {
	// Pre-load local run history (<1ms file stat) so Tab 7 badge count appears immediately.
	return m.ensureHistoryLoadedCmd()
}

func (m ReportModel) Record() *state.RunRecord { return m.rec }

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
	m.showSettings = true
}

func (m *ReportModel) launchArcade() tea.Cmd {
	m.brandClicks = 0
	m.arcade = NewArcadeGame()
	m.arcade.seq++
	m.showArcade = true
	return m.arcade.tickCmd()
}

func (m *ReportModel) refreshDigestPreserveResolved() {
	resolved := make(map[string]string)
	for _, it := range m.digest.AttentionItems {
		if it.Resolved {
			key := it.StepID + "\x00" + it.AppName + "\x00" + it.Title
			resolved[key] = it.ResolvedNote
		}
	}
	m.digest = DigestRun(m.rec)
	unresolved := 0
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		key := it.StepID + "\x00" + it.AppName + "\x00" + it.Title
		if note, ok := resolved[key]; ok {
			it.Resolved = true
			it.ResolvedNote = note
		} else {
			unresolved++
		}
	}
	m.digest.UnresolvedAttn = unresolved
	m.chgStepMap = make(map[string]string)
	for _, st := range m.rec.Steps {
		for _, ch := range st.Changes {
			m.chgStepMap[ch.Group+"\x00"+ch.Display] = st.ID
		}
	}
	m.rebuildChangeRows()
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

// switchTab activates a tab, clears cross-tab search filters, and triggers lazy loaders.
func (m *ReportModel) switchTab(t reportTab) tea.Cmd {
	if m.activeTab != t && m.query != "" {
		m.query = ""
		m.searchIn.SetValue("")
		m.rebuildChangeRows()
		m.recomputeLogMatches()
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
	// 3 top bar lines + 1 top breathing + 1 bottom breathing + 2 footer + 1 alt-screen buffer = 8.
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
			return
		}
	}
	m.logStepIdx = 0
}

func (m *ReportModel) setToast(text string, warn bool) tea.Cmd {
	m.toastSeq++
	m.toastText = text
	m.toastWarn = warn
	seq := m.toastSeq
	return tea.Tick(3500*time.Millisecond, func(time.Time) tea.Msg {
		return toastClearMsg{seq: seq}
	})
}

func (m ReportModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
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
		if msg.res == nil {
			return m, nil
		}
		if msg.res.Err == nil {
			m.markCaskAdopted(msg.res.Cask)
			if m.actions.PersistRun != nil && m.viewingLatest && !m.rec.DryRun {
				m.actions.PersistRun(m.rec)
			}
			return m, m.setToast("✔ Approved "+msg.res.AppName+" into Homebrew — future macup runs will auto-update it", false)
		}
		if msg.res.VersionMismatch {
			return m, m.setToast("Version mismatch for "+msg.res.AppName+" — press [a] then [f] to force-update & adopt", true)
		}
		return m, m.setToast("Adopt failed for "+msg.res.AppName+": "+msg.res.Err.Error(), true)

	case batchAdoptDoneMsg:
		for _, cask := range msg.adopted {
			m.markCaskAdopted(cask)
		}
		if len(msg.adopted) > 0 && m.actions.PersistRun != nil && m.viewingLatest && !m.rec.DryRun {
			m.actions.PersistRun(m.rec)
		}
		if len(msg.adopted) > 0 && len(msg.failed) == 0 {
			return m, m.setToast(fmt.Sprintf("✔ Approved %d %s into Homebrew — future macup runs will auto-update them", len(msg.adopted), pluralWord(len(msg.adopted), "app", "apps")), false)
		}
		if len(msg.adopted) > 0 {
			return m, m.setToast(fmt.Sprintf("Approved %d into Homebrew; %d skipped/failed (%s)", len(msg.adopted), len(msg.failed), strings.Join(msg.failed, ", ")), true)
		}
		if msg.err != nil {
			return m, m.setToast("Batch adopt failed: "+msg.err.Error(), true)
		}
		return m, m.setToast("No apps were adopted", true)

	case appsLoadedMsg:
		m.appsLoading = false
		m.appsLoaded = true
		m.appsList = msg.apps
		if msg.running != nil {
			m.appsRunning = msg.running
		}
		return m, nil

	case historyLoadedMsg:
		m.histLoaded = true
		m.histRuns = msg.runs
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
			byID := make(map[string]state.StepRecord)
			for _, nr := range msg.res.Records {
				byID[nr.ID] = nr
			}
			for i, old := range m.rec.Steps {
				if nr, ok := byID[old.ID]; ok {
					nr.Index = old.Index
					nr.Lane = old.Lane
					m.rec.Steps[i] = nr
					if len(nr.LogLines) > 0 {
						m.logsByStep[nr.ID] = append([]string(nil), nr.LogLines...)
					}
				}
			}
			// Recompute top-level warnings, failures, total changes, result.
			m.rec.Warnings = []string{}
			m.rec.Failures = []string{}
			m.rec.TotalChanges = 0
			for _, st := range m.rec.Steps {
				m.rec.TotalChanges += len(st.Changes)
				for _, p := range st.Problems {
					if p.Severity == state.StatusFail {
						m.rec.Failures = append(m.rec.Failures, p.Message)
					} else if p.Severity == state.StatusWarn {
						m.rec.Warnings = append(m.rec.Warnings, p.Message)
					}
				}
			}
			switch {
			case len(m.rec.Failures) > 0:
				m.rec.Result = "failed"
			case len(m.rec.Warnings) > 0:
				m.rec.Result = "warnings"
			default:
				m.rec.Result = "ok"
			}
			m.refreshDigestPreserveResolved()
			if m.actions.PersistRun != nil && m.viewingLatest && !m.rec.DryRun {
				m.actions.PersistRun(m.rec)
			}
			if len(msg.res.Records) == 1 {
				nr := msg.res.Records[0]
				if nr.Status == state.StatusOK {
					return m, m.setToast(fmt.Sprintf("✔ Retried %s — ok (%s)", nr.ShortName, FormatDur(nr.DurationSec)), false)
				}
				return m, m.setToast(fmt.Sprintf("! Retried %s — %s (%s)", nr.ShortName, nr.Status, nr.Summary), true)
			}
			return m, m.setToast(fmt.Sprintf("✔ Retried %d steps", len(msg.res.Records)), false)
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
			m.markDeferredUpgraded(msg.res.Cask)
			if m.actions.PersistRun != nil && m.viewingLatest && !m.rec.DryRun {
				m.actions.PersistRun(m.rec)
			}
			lbl := msg.res.Cask
			if msg.res.AppName != "" {
				lbl = msg.res.AppName + " (" + msg.res.Cask + ")"
			}
			return m, m.setToast("✔ Upgraded cached cask "+lbl, false)
		}
		return m, m.setToast("Upgrade failed for "+msg.res.Cask+": "+msg.res.Err.Error(), true)

	case pinDoneMsg:
		if msg.err != nil {
			return m, m.setToast("Pin failed: "+msg.err.Error(), true)
		}
		return m, m.setToast("✔ "+msg.msg, false)

	case pagerDoneMsg:
		return m, nil

	case arcadeTickMsg:
		if m.showArcade && msg.seq == m.arcade.seq {
			m.arcade.Step()
			return m, m.arcade.tickCmd()
		}
		return m, nil

	case tea.KeyMsg:
		// 00. Hidden NEON DAG mini-game overlay
		if m.showArcade {
			switch msg.String() {
			case "esc", "q":
				m.arcade.persistHighScore()
				m.showArcade = false
			case "ctrl+c":
				m.arcade.persistHighScore()
				m.quitting = true
				return m, tea.Quit
			case "left", "a", "h":
				m.arcade.moveShip(-3)
			case "right", "d", "l":
				m.arcade.moveShip(3)
			case " ":
				if !m.arcade.gameOver {
					m.arcade.paused = !m.arcade.paused
				}
			case "r":
				m.arcade.reset()
			}
			return m, nil
		}

		// 00b. Interactive Preferences & Theme Studio overlay (live preview!)
		if m.showSettings {
			closed, savedNow := m.settingsMod.HandleKey(msg)
			m.theme = m.settingsMod.Theme()
			m.paletteIn = newPaletteInput(m.theme)
			if closed {
				m.showSettings = false
				return m, nil
			}
			if savedNow {
				return m, m.setToast("✔ Preferences saved to config.toml", false)
			}
			return m, nil
		}

		// 0. Command Palette overlay mode (:)
		if m.showPalette {
			return m.handlePaletteKey(msg)
		}

		// 0b. Inline Doctor overlay mode (scrollable + r rescan + y copy first fix)
		if m.showDoctor {
			switch msg.String() {
			case "esc", "q", "enter":
				m.showDoctor = false
				m.docScroll = 0
			case "up", "k":
				if m.docScroll > 0 {
					m.docScroll--
				}
			case "down", "j":
				m.docScroll++
			case "pgup", "ctrl+u":
				m.docScroll = maxInt(0, m.docScroll-8)
			case "pgdown", "ctrl+d":
				m.docScroll += 8
			case "g", "home":
				m.docScroll = 0
			case "r":
				if m.actions.RunDoctor != nil {
					m.doctorLoading = true
					m.docScroll = 0
					return m, func() tea.Msg {
						return doctorLoadedMsg{report: m.actions.RunDoctor()}
					}
				}
			case "y":
				for _, c := range m.doctorRep.Checks {
					if c.Fix != "" && c.Status != state.StatusOK {
						return m, copyToClipboardCmd(c.Fix, "✔ Copied doctor fix: "+c.Fix)
					}
				}
			case "ctrl+c":
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}

		// 1. Help overlay mode (scrollable)
		if m.showHelp {
			switch msg.String() {
			case "?", "esc", "q", "enter":
				m.showHelp = false
				m.helpScroll = 0
			case "up", "k":
				if m.helpScroll > 0 {
					m.helpScroll--
				}
			case "down", "j":
				m.helpScroll++
			case "pgup", "ctrl+u":
				m.helpScroll = maxInt(0, m.helpScroll-8)
			case "pgdown", "ctrl+d":
				m.helpScroll += 8
			case "g", "home":
				m.helpScroll = 0
			case "ctrl+c":
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}

		// 2. Inline confirmation mode ([y]/[f]/[n/Esc])
		if m.confirm.kind != confirmNone {
			return m.handleConfirmKey(msg)
		}

		// 3. Inline search bar mode
		if m.searching {
			switch msg.String() {
			case "esc":
				m.searching = false
				m.query = ""
				m.searchIn.SetValue("")
				m.rebuildChangeRows()
				m.recomputeLogMatches()
				return m, nil
			case "enter":
				m.searching = false
				m.query = m.searchIn.Value()
				m.rebuildChangeRows()
				m.recomputeLogMatches()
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
				return m, cmd
			}
		}

		// 4. Normal global & tab keys
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *ReportModel) markCaskAdopted(cask string) {
	if cask == "" {
		return
	}
	if m.appsAdopted == nil {
		m.appsAdopted = make(map[string]bool)
	}
	m.appsAdopted[cask] = true
	delete(m.appsSelected, cask)
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if it.Kind == AttnSparkle && it.HomebrewCask == cask {
			it.Resolved = true
			it.ResolvedNote = "adopted into Homebrew Cask"
		}
	}
	for si := range m.rec.Steps {
		var kept []state.SparkleUpdate
		for _, sp := range m.rec.Steps[si].SparkleUpdates {
			if sp.HomebrewCask != cask {
				kept = append(kept, sp)
			}
		}
		m.rec.Steps[si].SparkleUpdates = kept
	}
	m.recomputeUnresolved()
}

func (m *ReportModel) markDeferredUpgraded(cask string) {
	if cask == "" {
		return
	}
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if it.Kind == AttnDeferred && it.HomebrewCask == cask {
			it.Resolved = true
			it.ResolvedNote = "upgraded from cache"
		}
	}
	for si := range m.rec.Steps {
		var kept []state.DeferredCask
		for _, dc := range m.rec.Steps[si].DeferredCasks {
			if dc.Cask != cask {
				kept = append(kept, dc)
			}
		}
		m.rec.Steps[si].DeferredCasks = kept
	}
	m.recomputeUnresolved()
}

func (m *ReportModel) recomputeUnresolved() {
	n := 0
	for _, it := range m.digest.AttentionItems {
		if !it.Resolved {
			n++
		}
	}
	m.digest.UnresolvedAttn = n
	if m.rec.Result == "interrupted" || len(m.rec.Failures) > 0 || m.rec.Result == "failed" {
		return
	}
	if n > 0 {
		m.digest.VerdictStatus = state.StatusWarn
		m.digest.VerdictText = pluralStr(n, "action", "actions")
		m.digest.VerdictPillText = strings.ToUpper(m.digest.VerdictText)
	} else {
		m.digest.VerdictStatus = state.StatusOK
		if m.rec.DryRun {
			m.digest.VerdictText = "Check complete"
			m.digest.VerdictPillText = "CHECK COMPLETE"
		} else {
			m.digest.VerdictText = "All good"
			m.digest.VerdictPillText = "ALL GOOD"
		}
	}
}

func (m ReportModel) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	c := m.confirm
	switch msg.String() {
	case "esc", "n", "N":
		m.confirm = confirmState{}
		return m, nil
	case "y", "Y", "enter":
		m.confirm = confirmState{}
		switch c.kind {
		case confirmAdopt:
			if m.actions.BuildAdoptExec == nil {
				return m, m.setToast("Adopt action unavailable in this mode", true)
			}
			// Smart default: if outdated, update+manage (--force); if current, link cleanly (--adopt).
			execCmd, res := m.actions.BuildAdoptExec(c.appName, c.cask, c.outdated)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return adoptDoneMsg{res: res}
			})
		case confirmBatchAdopt:
			if m.actions.BuildBatchAdoptExec == nil {
				return m, m.setToast("Batch adopt action unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildBatchAdoptExec(c.targets, false)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return batchAdoptDoneMsg{adopted: res.Adopted, failed: res.Failed, err: res.Err}
			})
		case confirmRetry, confirmRetryAll:
			if m.actions.BuildRetryExec == nil {
				return m, m.setToast("Retry action unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildRetryExec(c.stepIDs)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return retryDoneMsg{res: res}
			})
		case confirmDeferredUpgrade:
			if m.actions.BuildDeferredUpgradeExec == nil {
				return m, m.setToast("Upgrade action unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildDeferredUpgradeExec(c.appName, c.cask)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return deferredUpgradeDoneMsg{res: res}
			})
		case confirmPin:
			if m.actions.PinPackage == nil {
				return m, m.setToast("Pin action unavailable in this mode", true)
			}
			grp, pkg := c.pinGroup, c.pinPkg
			return m, func() tea.Msg {
				out, err := m.actions.PinPackage(grp, pkg)
				return pinDoneMsg{msg: out, err: err}
			}
		}
	case "a", "A":
		if c.kind == confirmAdopt && m.actions.BuildAdoptExec != nil {
			m.confirm = confirmState{}
			execCmd, res := m.actions.BuildAdoptExec(c.appName, c.cask, false)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return adoptDoneMsg{res: res}
			})
		}
	case "f", "F":
		if c.kind == confirmAdopt && m.actions.BuildAdoptExec != nil {
			m.confirm = confirmState{}
			execCmd, res := m.actions.BuildAdoptExec(c.appName, c.cask, true)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return adoptDoneMsg{res: res}
			})
		}
		if c.kind == confirmBatchAdopt && m.actions.BuildBatchAdoptExec != nil {
			m.confirm = confirmState{}
			execCmd, res := m.actions.BuildBatchAdoptExec(c.targets, true)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return batchAdoptDoneMsg{adopted: res.Adopted, failed: res.Failed, err: res.Err}
			})
		}
	}
	return m, nil
}
