package ui

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	BuildBatchAdoptExec      func(casks []string, force bool) (tea.ExecCommand, *BatchAdoptExecResult)
	BuildRetryExec           func(stepIDs []string) (tea.ExecCommand, *RetryExecResult)
	BuildDeferredUpgradeExec func(appName, cask string) (tea.ExecCommand, *DeferredUpgradeExecResult)
	PinPackage               func(group, name string) (string, error)
	ScanApps                 func(force bool) []state.UnmanagedApp
	LoadHistory              func() []*state.RunRecord
	RunDoctor                func() DoctorReport
	PersistRun               func(rec *state.RunRecord)
	PreloadedApps            []state.UnmanagedApp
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
	casks    []string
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

	width  int
	height int

	activeTab   reportTab
	showHelp    bool
	showPalette bool
	paletteIn   textinput.Model
	paletteCur  int
	showDoctor  bool
	doctorLoading bool
	doctorRep   DoctorReport
	quitting    bool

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
	ti.Prompt = "/ "
	ti.Placeholder = "filter…"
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
		width:         width,
		height:        height,
		activeTab:     tabOverview,
		paletteIn:     newPaletteInput(),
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

func (m ReportModel) Init() tea.Cmd { return nil }

func (m ReportModel) Record() *state.RunRecord { return m.rec }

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
			return m, m.setToast("✔ Adopted "+msg.res.AppName+" ("+msg.res.Cask+") into Homebrew Cask", false)
		}
		if msg.res.VersionMismatch {
			return m, m.setToast("Version mismatch for "+msg.res.AppName+" — press [a] then [f] to adopt with --force", true)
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
			return m, m.setToast(fmt.Sprintf("✔ Adopted %d apps into Homebrew Cask", len(msg.adopted)), false)
		}
		if len(msg.adopted) > 0 {
			return m, m.setToast(fmt.Sprintf("Adopted %d apps; %d failed (%s)", len(msg.adopted), len(msg.failed), strings.Join(msg.failed, ", ")), true)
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

	case tea.KeyMsg:
		// 0. Command Palette overlay mode (:)
		if m.showPalette {
			return m.handlePaletteKey(msg)
		}

		// 0b. Inline Doctor overlay mode
		if m.showDoctor {
			switch msg.String() {
			case "esc", "q", "enter":
				m.showDoctor = false
			case "ctrl+c":
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}

		// 1. Help overlay mode
		if m.showHelp {
			switch msg.String() {
			case "?", "esc", "q", "enter":
				m.showHelp = false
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
			execCmd, res := m.actions.BuildAdoptExec(c.appName, c.cask, false)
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
			execCmd, res := m.actions.BuildBatchAdoptExec(c.casks, false)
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
			execCmd, res := m.actions.BuildBatchAdoptExec(c.casks, true)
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

func (m ReportModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "esc":
		if m.query != "" {
			m.query = ""
			m.searchIn.SetValue("")
			m.rebuildChangeRows()
			m.recomputeLogMatches()
			return m, nil
		}
		m.quitting = true
		return m, tea.Quit
	case "?":
		m.showHelp = true
		return m, nil
	case ":":
		m.showPalette = true
		m.paletteCur = 0
		m.paletteIn.SetValue("")
		m.paletteIn.Focus()
		return m, textinput.Blink

	// Direct tab jumps (1-7)
	case "1":
		m.activeTab = tabOverview
		return m, nil
	case "2":
		m.activeTab = tabChanges
		return m, nil
	case "3":
		m.activeTab = tabAttention
		return m, nil
	case "4":
		m.activeTab = tabSteps
		return m, nil
	case "5":
		m.ensureLogsLoaded()
		m.activeTab = tabLogs
		return m, nil
	case "6":
		m.activeTab = tabApps
		return m, m.ensureAppsLoadedCmd(false)
	case "7":
		m.activeTab = tabHistory
		return m, m.ensureHistoryLoadedCmd()
	case "tab", "right":
		m.activeTab = (m.activeTab + 1) % tabCount
		if m.activeTab == tabLogs {
			m.ensureLogsLoaded()
		} else if m.activeTab == tabApps {
			return m, m.ensureAppsLoadedCmd(false)
		} else if m.activeTab == tabHistory {
			return m, m.ensureHistoryLoadedCmd()
		}
		return m, nil
	case "shift+tab", "left":
		m.activeTab = (m.activeTab + tabCount - 1) % tabCount
		if m.activeTab == tabLogs {
			m.ensureLogsLoaded()
		} else if m.activeTab == tabApps {
			return m, m.ensureAppsLoadedCmd(false)
		} else if m.activeTab == tabHistory {
			return m, m.ensureHistoryLoadedCmd()
		}
		return m, nil

	// Global actions
	case "/":
		if m.activeTab == tabChanges || m.activeTab == tabSteps || m.activeTab == tabLogs || m.activeTab == tabApps {
			m.searching = true
			m.searchIn.Focus()
			return m, textinput.Blink
		}
		return m, nil
	case "c":
		md := RenderReport(m.rec, ReportOptions{Mode: ModeMD, Full: true})
		return m, copyToClipboardCmd(md, "✔ Copied Markdown report to clipboard")
	case "o":
		return m, m.openExternalCmd()
	case "e":
		if m.rec.LogPath != "" {
			pager := os.Getenv("PAGER")
			if pager == "" {
				pager = "less"
			}
			args := []string{m.rec.LogPath}
			if strings.HasSuffix(pager, "less") {
				args = []string{"-R", "+G", m.rec.LogPath}
			}
			return m, tea.ExecProcess(exec.Command(pager, args...), func(err error) tea.Msg {
				return pagerDoneMsg{err: err}
			})
		}
		return m, nil
	}

	// Tab-specific navigation & contextual actions
	switch m.activeTab {
	case tabOverview:
		return m.handleOverviewKey(msg)
	case tabChanges:
		return m.handleChangesKey(msg)
	case tabAttention:
		return m.handleAttentionKey(msg)
	case tabSteps:
		return m.handleStepsKey(msg)
	case tabLogs:
		return m.handleLogsKey(msg)
	case tabApps:
		return m.handleAppsKey(msg)
	case tabHistory:
		return m.handleHistoryKey(msg)
	}
	return m, nil
}

func (m ReportModel) handleOverviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.overScroll > 0 {
			m.overScroll--
		}
	case "down", "j":
		m.overScroll++
	case "pgup", "ctrl+u":
		m.overScroll = maxInt(0, m.overScroll-8)
	case "pgdown", "ctrl+d":
		m.overScroll += 8
	case "g", "home":
		m.overScroll = 0
	case "enter", " ":
		if m.digest.UnresolvedAttn > 0 {
			m.activeTab = tabAttention
		} else if m.digest.TotalChanges > 0 {
			m.activeTab = tabChanges
		} else {
			m.activeTab = tabSteps
		}
	case "R":
		ids := m.retryableStepIDs()
		if len(ids) > 0 && m.actions.BuildRetryExec != nil {
			m.confirm = confirmState{
				kind:    confirmRetryAll,
				prompt:  fmt.Sprintf("Retry %d steps (%s)?  [y] run now  [n/Esc] cancel", len(ids), strings.Join(ids, ", ")),
				stepIDs: ids,
			}
		}
	}
	return m, nil
}

func (m ReportModel) handleChangesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.chgCursor > 0 {
			m.chgCursor--
		}
	case "down", "j":
		if m.chgCursor < len(m.chgRows)-1 {
			m.chgCursor++
		}
	case "g", "home":
		m.chgCursor = 0
	case "G", "end":
		if len(m.chgRows) > 0 {
			m.chgCursor = len(m.chgRows) - 1
		}
	case "enter", " ":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) {
			r := m.chgRows[m.chgCursor]
			if r.isGroup {
				m.chgCollapsed[r.group] = !m.chgCollapsed[r.group]
				m.rebuildChangeRows()
			}
		}
	case "E":
		anyCollapsed := false
		for _, g := range m.digest.Groups {
			if m.chgCollapsed[g] {
				anyCollapsed = true
				break
			}
		}
		for _, g := range m.digest.Groups {
			m.chgCollapsed[g] = !anyCollapsed
		}
		m.rebuildChangeRows()
	case "l":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && m.chgRows[m.chgCursor].stepID != "" {
			m.jumpToStepLogs(m.chgRows[m.chgCursor].stepID)
		}
	case "p":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			r := m.chgRows[m.chgCursor]
			pkg := r.change.Name
			isBrew := r.group == "Formulae" || r.group == "Casks" || r.group == "Greedy casks"
			if !isBrew || pkg == "" {
				return m, m.setToast("Pin is available on Homebrew formulae and casks", true)
			}
			if m.actions.PinPackage == nil {
				return m, m.setToast("Run 'macup pin "+pkg+"' from your shell to pin", false)
			}
			kind := "formula (brew pin)"
			if r.group != "Formulae" {
				kind = "cask (add to ignore_casks)"
			}
			m.confirm = confirmState{
				kind:     confirmPin,
				pinGroup: r.group,
				pinPkg:   pkg,
				prompt:   fmt.Sprintf("Pin %s as %s?  [y] pin now  [n/Esc] cancel", pkg, kind),
			}
		}
	case "y":
		if m.chgCursor >= 0 && m.chgCursor < len(m.chgRows) && !m.chgRows[m.chgCursor].isGroup {
			return m, copyToClipboardCmd(m.chgRows[m.chgCursor].change.Display, "✔ Copied change to clipboard")
		}
	}
	return m, nil
}

func (m ReportModel) handleAttentionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.digest.AttentionItems
	switch msg.String() {
	case "up", "k":
		if m.attnCursor > 0 {
			m.attnCursor--
		}
	case "down", "j":
		if m.attnCursor < len(items)-1 {
			m.attnCursor++
		}
	case "g", "home":
		m.attnCursor = 0
	case "G", "end":
		if len(items) > 0 {
			m.attnCursor = len(items) - 1
		}
	case "a":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved {
				m.confirm = confirmState{
					kind:    confirmAdopt,
					appName: it.AppName,
					cask:    it.HomebrewCask,
					prompt:  fmt.Sprintf("Adopt %s (%s)?  [y] --adopt  [f] --force (upgrade)  [n/Esc] cancel", it.AppName, it.HomebrewCask),
				}
			}
		}
	case "u":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.Kind == AttnDeferred && it.HomebrewCask != "" && !it.Resolved {
				if m.actions.BuildDeferredUpgradeExec == nil {
					return m, m.setToast("Run: brew upgrade --cask "+it.HomebrewCask, false)
				}
				prompt := fmt.Sprintf("Upgrade cached '%s' now?  [y] upgrade now  [n/Esc] cancel", it.HomebrewCask)
				if it.AppName != "" {
					prompt = fmt.Sprintf("Quit %s, upgrade cached '%s' & reopen?  [y] upgrade now  [n/Esc] cancel", it.AppName, it.HomebrewCask)
				}
				m.confirm = confirmState{
					kind:    confirmDeferredUpgrade,
					appName: it.AppName,
					cask:    it.HomebrewCask,
					prompt:  prompt,
				}
			}
		}
	case "r":
		if m.attnCursor >= 0 && m.attnCursor < len(items) {
			it := items[m.attnCursor]
			if it.StepID != "" && m.actions.BuildRetryExec != nil {
				m.confirm = confirmState{
					kind:    confirmRetry,
					stepIDs: []string{it.StepID},
					prompt:  fmt.Sprintf("Retry step '%s'?  [y] run now  [n/Esc] cancel", it.StepID),
				}
			}
		}
	case "R":
		ids := m.retryableStepIDs()
		if len(ids) > 0 && m.actions.BuildRetryExec != nil {
			m.confirm = confirmState{
				kind:    confirmRetryAll,
				stepIDs: ids,
				prompt:  fmt.Sprintf("Retry %d steps (%s)?  [y] run now  [n/Esc] cancel", len(ids), strings.Join(ids, ", ")),
			}
		}
	case "l":
		if m.attnCursor >= 0 && m.attnCursor < len(items) && items[m.attnCursor].StepID != "" {
			m.jumpToStepLogs(items[m.attnCursor].StepID)
		}
	case "y":
		if m.attnCursor >= 0 && m.attnCursor < len(items) && len(items[m.attnCursor].FixCommands) > 0 {
			cmd := items[m.attnCursor].FixCommands[0]
			return m, copyToClipboardCmd(cmd, "✔ Copied fix command: "+cmd)
		}
	}
	return m, nil
}

func (m ReportModel) filteredSteps() []state.StepRecord {
	q := strings.ToLower(strings.TrimSpace(m.query))
	var out []state.StepRecord
	for _, s := range m.rec.Steps {
		switch m.stepFilter {
		case filterActiveChanged:
			if len(s.Changes) == 0 && len(s.Problems) == 0 {
				continue
			}
		case filterProblems:
			if len(s.Problems) == 0 && s.Status != state.StatusWarn && s.Status != state.StatusFail {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(s.ShortName+" "+s.ID+" "+s.Summary), q) {
			continue
		}
		out = append(out, s)
	}
	switch m.stepSort {
	case sortSlowest:
		sort.SliceStable(out, func(i, j int) bool { return out[i].DurationSec > out[j].DurationSec })
	case sortStatus:
		sort.SliceStable(out, func(i, j int) bool { return out[i].Status.Rank() > out[j].Status.Rank() })
	}
	return out
}

func (m ReportModel) handleStepsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	steps := m.filteredSteps()
	switch msg.String() {
	case "up", "k":
		if m.stepCursor > 0 {
			m.stepCursor--
		}
	case "down", "j":
		if m.stepCursor < len(steps)-1 {
			m.stepCursor++
		}
	case "g", "home":
		m.stepCursor = 0
	case "G", "end":
		if len(steps) > 0 {
			m.stepCursor = len(steps) - 1
		}
	case "s":
		m.stepSort = (m.stepSort + 1) % 3
		m.stepCursor = 0
	case "f":
		m.stepFilter = (m.stepFilter + 1) % 3
		m.stepCursor = 0
	case "enter", " ":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) {
			id := steps[m.stepCursor].ID
			m.stepExpanded[id] = !m.stepExpanded[id]
		}
	case "l":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) {
			m.jumpToStepLogs(steps[m.stepCursor].ID)
		}
	case "r":
		if m.stepCursor >= 0 && m.stepCursor < len(steps) && m.actions.BuildRetryExec != nil {
			st := steps[m.stepCursor]
			m.confirm = confirmState{
				kind:    confirmRetry,
				stepIDs: []string{st.ID},
				prompt:  fmt.Sprintf("Retry step '%s'?  [y] run now  [n/Esc] cancel", st.ID),
			}
		}
	}
	return m, nil
}

func (m ReportModel) currentLogLines() []string {
	if m.logStepIdx <= 0 || m.logStepIdx >= len(m.logStepList) {
		return m.allLogs
	}
	return m.logsByStep[m.logStepList[m.logStepIdx]]
}

func (m *ReportModel) recomputeLogMatches() {
	m.logMatchIdx = nil
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return
	}
	for i, ln := range m.currentLogLines() {
		if strings.Contains(strings.ToLower(ln), q) {
			m.logMatchIdx = append(m.logMatchIdx, i)
		}
	}
}

func (m ReportModel) handleLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	lines := m.currentLogLines()
	switch msg.String() {
	case "up", "k":
		if m.logScroll > 0 {
			m.logScroll--
		}
	case "down", "j":
		if m.logScroll < len(lines)-1 {
			m.logScroll++
		}
	case "pgup", "ctrl+u":
		m.logScroll = maxInt(0, m.logScroll-12)
	case "pgdown", "ctrl+d":
		m.logScroll = minInt(maxInt(0, len(lines)-1), m.logScroll+12)
	case "g", "home":
		m.logScroll = 0
	case "G", "end":
		m.logScroll = maxInt(0, len(lines)-1)
	case "[":
		if m.logStepIdx > 0 {
			m.logStepIdx--
		} else {
			m.logStepIdx = len(m.logStepList) - 1
		}
		m.logScroll = 0
		m.recomputeLogMatches()
	case "]":
		m.logStepIdx = (m.logStepIdx + 1) % len(m.logStepList)
		m.logScroll = 0
		m.recomputeLogMatches()
	case "w":
		m.logWrap = !m.logWrap
	case "n":
		if len(m.logMatchIdx) > 0 {
			m.logCurMatch = (m.logCurMatch + 1) % len(m.logMatchIdx)
			m.logScroll = m.logMatchIdx[m.logCurMatch]
		}
	case "N":
		if len(m.logMatchIdx) > 0 {
			m.logCurMatch = (m.logCurMatch + len(m.logMatchIdx) - 1) % len(m.logMatchIdx)
			m.logScroll = m.logMatchIdx[m.logCurMatch]
		}
	}
	return m, nil
}

func (m ReportModel) retryableStepIDs() []string {
	seen := make(map[string]bool)
	var ids []string
	for _, it := range m.digest.AttentionItems {
		if it.Resolved || it.StepID == "" || it.StepID == "macos-updates" || it.StepID == "apps-audit" {
			continue
		}
		if !seen[it.StepID] {
			seen[it.StepID] = true
			ids = append(ids, it.StepID)
		}
	}
	return ids
}

func (m ReportModel) openExternalCmd() tea.Cmd {
	// If on Attention tab with a Sparkle URL and no cask, open its download URL.
	if m.activeTab == tabAttention && m.attnCursor >= 0 && m.attnCursor < len(m.digest.AttentionItems) {
		it := m.digest.AttentionItems[m.attnCursor]
		if it.Kind == AttnSparkle && it.DownloadURL != "" {
			return func() tea.Msg {
				_ = exec.Command("open", it.DownloadURL).Start()
				return toastMsg{text: "Opened download link for " + it.AppName}
			}
		}
	}
	// Otherwise open macOS Software Update settings.
	return func() tea.Msg {
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension").Start()
		return toastMsg{text: "Opened macOS Software Update"}
	}
}

func copyToClipboardCmd(content, okMsg string) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("pbcopy")
		cmd.Stdin = strings.NewReader(content)
		if err := cmd.Run(); err != nil {
			return toastMsg{text: "Couldn't copy to clipboard", warn: true}
		}
		return toastMsg{text: okMsg}
	}
}

// ---- Rendering ----

func (m ReportModel) View() string {
	if m.quitting {
		return ""
	}
	w := ShellWidth(m.width)

	var b strings.Builder
	// 1. Compact Masthead + Interactive Tab Strip (3 lines fixed, 100% terminal width)
	b.WriteString(m.renderTopBar(w))
	b.WriteString("\n")

	// 2. Exact body height so pinned bottom rule + footer sit cleanly on the bottom row!
	bodyH := m.height - 6
	if bodyH < 8 {
		bodyH = 8
	}

	if m.showPalette {
		b.WriteString(m.renderPaletteOverlay(w, bodyH))
	} else if m.showDoctor {
		b.WriteString(m.renderDoctorOverlay(w, bodyH))
	} else if m.showHelp {
		b.WriteString(m.renderHelpOverlay(w, bodyH))
	} else {
		var body string
		switch m.activeTab {
		case tabOverview:
			body = m.renderOverviewTab(w, bodyH)
		case tabChanges:
			body = m.renderChangesTab(w, bodyH)
		case tabAttention:
			body = m.renderAttentionTab(w, bodyH)
		case tabSteps:
			body = m.renderStepsTab(w, bodyH)
		case tabLogs:
			body = m.renderLogsTab(w, bodyH)
		case tabApps:
			body = m.renderAppsTab(w, bodyH)
		case tabHistory:
			body = m.renderHistoryTab(w, bodyH)
		}
		b.WriteString(body)
	}

	// 3. Pinned bottom rule + contextual footer / toast / confirm / search bar
	b.WriteString("\n")
	b.WriteString(m.renderBottomBar(w))
	return ShellMargin(b.String(), m.width)
}

func (m ReportModel) renderTopBar(w int) string {
	ascii := m.theme.IsASCII()
	narrow := w < 102

	// Line 1: Shared persistent Masthead (identical to Step Picker & Live DAG Run!)
	vGlyph, _ := m.theme.StatusGlyph(m.digest.VerdictStatus)
	var pillSty lipgloss.Style
	switch {
	case m.rec.DryRun && m.digest.VerdictStatus == state.StatusOK:
		pillSty = m.theme.PillDry
	case m.digest.VerdictStatus == state.StatusFail:
		pillSty = m.theme.PillFail
	case m.digest.VerdictStatus == state.StatusWarn:
		pillSty = m.theme.PillWarn
	default:
		pillSty = m.theme.PillOK
	}

	extra := ""
	if m.rec.Parallel && m.digest.SpeedupRatio >= 1.15 && w >= 80 {
		pTxt := fmt.Sprintf("∥ %.1f×", m.digest.SpeedupRatio)
		if w >= 108 {
			pTxt = fmt.Sprintf("∥ %.1f× parallel", m.digest.SpeedupRatio)
		}
		if ascii {
			pTxt = strings.ReplaceAll(strings.ReplaceAll(pTxt, "∥ ", ""), "×", "x")
		}
		extra = m.theme.RenderPill(pTxt, m.theme.PillPar)
	}
	meta := m.rec.Start.Format("Mon 02 Jan 15:04")
	if m.rec.Host != "" && w >= 104 {
		meta += " · " + m.rec.Host
	}
	if m.rec.MacOS != "" && w >= 86 {
		meta += " · macOS " + m.rec.MacOS
	}
	line1 := RenderShellMasthead(m.theme, m.rec.Version, vGlyph+" "+m.digest.VerdictPillText, pillSty, extra, meta, w)

	// Line 2: Unified 7-Tab Bar with semantic badge counts
	appsBadge := ""
	if m.appsLoaded && len(m.appsList) > 0 {
		rem := 0
		for _, a := range m.appsList {
			if a.HomebrewCask == "" || !m.appsAdopted[a.HomebrewCask] {
				rem++
			}
		}
		appsBadge = fmt.Sprintf("(%d)", rem)
	}
	histBadge := ""
	if m.histLoaded && len(m.histRuns) > 0 {
		histBadge = fmt.Sprintf("(%d)", len(m.histRuns))
	}

	tabSpec := []struct {
		id    reportTab
		wide  string
		short string
		badge string
		bSty  lipgloss.Style
	}{
		{tabOverview, "1 Overview", "1 Over", "", m.theme.Dim},
		{tabChanges, "2 Changes", "2 Chg", fmt.Sprintf("(%d)", m.digest.TotalChanges), func() lipgloss.Style {
			if m.digest.TotalChanges > 0 {
				return m.theme.Green
			}
			return m.theme.Dim
		}()},
		{tabAttention, "3 Attention", "3 Attn", fmt.Sprintf("(%d)", m.digest.UnresolvedAttn), func() lipgloss.Style {
			if len(m.rec.Failures) > 0 {
				return m.theme.RedBold
			}
			if m.digest.UnresolvedAttn > 0 {
				return m.theme.YellowB
			}
			return m.theme.Green
		}()},
		{tabSteps, "4 Steps", "4 Step", fmt.Sprintf("(%d)", len(m.rec.Steps)), m.theme.Dim},
		{tabLogs, "5 Logs", "5 Log", "", m.theme.Dim},
		{tabApps, "6 Apps", "6 Apps", appsBadge, m.theme.Cyan},
		{tabHistory, "7 History", "7 Hist", histBadge, m.theme.Dim},
	}

	compact := w < 82
	var tabs []string
	for _, ts := range tabSpec {
		lbl := ts.wide
		if narrow {
			lbl = ts.short
		}
		showBadge := ts.badge != "" && !compact
		if ts.id == m.activeTab {
			if showBadge {
				lbl += " " + ts.badge
			}
			tabs = append(tabs, m.theme.RenderPill(lbl, m.theme.TabActive))
		} else {
			if showBadge {
				tabs = append(tabs, " "+m.theme.TabInactive.Render(lbl)+" "+ts.bSty.Render(ts.badge))
			} else {
				tabs = append(tabs, " "+m.theme.TabInactive.Render(lbl))
			}
		}
	}
	tabGap := " "
	if w >= 132 {
		tabGap = "  "
	}
	leftTabs := strings.Join(tabs, tabGap)
	rightHint := ""
	if w >= 122 {
		rightHint = m.theme.Subtle.Render(SanitizeText("Tab/1–7 switch · : palette", ascii))
	}
	line2 := FitLineLeftRight(leftTabs, rightHint, w)
	line3 := RenderRule(m.theme, w)
	return line1 + "\n" + line2 + "\n" + line3
}

func (m ReportModel) renderOverviewTab(w, bodyH int) string {
	// Compose exact same shared Bento components used in static RenderReport,
	// using RenderKPIStripOnly so the masthead isn't repeated below the TopBar!
	var blocks []string
	blocks = append(blocks, RenderKPIStripOnly(m.rec, m.digest, w, m.theme))

	if attn := RenderAttentionCard(m.rec, m.digest, w, 2, m.theme); attn != "" {
		blocks = append(blocks, attn)
	}

	chgMeta := "nothing to update"
	if m.digest.TotalChanges > 0 {
		chgMeta = pluralStr(m.digest.TotalChanges, "update", "updates")
	}
	hlMeta := m.digest.HealthMap["Homebrew"]
	if hlMeta == "" && m.rec.DiskAfterKiB > 0 {
		hlMeta = formatGB(m.rec.DiskAfterKiB) + " free"
	}

	if w >= TwoColBreakpoint && len(m.digest.HealthRows) > 0 {
		leftW := (w - BentoGap) * 58 / 100
		rightW := w - BentoGap - leftW
		lLines := BuildWhatChangedLines(m.rec, m.digest, leftW-4, false, 6, m.theme)
		rLines := BuildHealthLines(m.digest, rightW-4, m.theme)
		h := maxInt(len(lLines), len(rLines))
		blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
			RenderTitledCard("What changed", chgMeta, lLines, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			strings.Repeat(" ", BentoGap),
			RenderTitledCard("Health", hlMeta, rLines, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
		))
	} else {
		lLines := BuildWhatChangedLines(m.rec, m.digest, w-4, false, 6, m.theme)
		blocks = append(blocks, RenderTitledCard("What changed", chgMeta, lLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		if len(m.digest.HealthRows) > 0 {
			rLines := BuildHealthLines(m.digest, w-4, m.theme)
			blocks = append(blocks, RenderTitledCard("Health", hlMeta, rLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	if len(m.digest.RanByDur) > 0 {
		hasWF := len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0
		if w >= TwoColBreakpoint && hasWF {
			leftW := (w - BentoGap) / 2
			rightW := w - BentoGap - leftW
			wf := BuildWaterfallLines(m.rec, leftW-4, "", m.theme)
			sl := BuildSlowestLines(m.rec, m.digest, rightW-4, false, m.theme)
			h := maxInt(len(wf), len(sl))
			blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
				RenderTitledCard("Timeline", FormatDur(m.rec.DurationSec)+" wall", wf, leftW, h, m.theme.Border, m.theme.BorderFg, m.theme),
				strings.Repeat(" ", BentoGap),
				RenderTitledCard("Slowest steps", FormatDur(m.digest.StepSumSec)+" work", sl, rightW, h, m.theme.Border, m.theme.BorderFg, m.theme),
			))
		} else {
			sl := BuildSlowestLines(m.rec, m.digest, w-4, false, m.theme)
			blocks = append(blocks, RenderTitledCard("Slowest steps", FormatDur(m.digest.StepSumSec)+" work", sl, w, 0, m.theme.Border, m.theme.BorderFg, m.theme))
		}
	}

	// Add gentle vertical rhythm between Bento bands when the terminal has breathing height!
	rawJoined := strings.Join(blocks, "\n")
	rawLines := strings.Count(rawJoined, "\n") + 1
	sep := "\n"
	if len(blocks) > 1 && rawLines+(len(blocks)-1) <= bodyH {
		sep = "\n\n"
	}
	allLines := strings.Split(strings.Join(blocks, sep), "\n")
	return sliceViewport(allLines, m.overScroll, bodyH, m.theme)
}

func (m ReportModel) renderChangesTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	iw := w - 4

	// Special zero-updates view: show Verified Current Versions cleanly!
	if m.digest.TotalChanges == 0 {
		var lines []string
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		lines = append(lines, gs.Render(g)+" "+m.theme.Green.Render("Every checked tool was already on its latest version."))
		lines = append(lines, "")
		if len(m.digest.AllCurrent) > 0 {
			lines = append(lines, m.theme.LaneHdr.Render("VERIFIED CURRENT VERSIONS"))
			for _, cur := range m.digest.AllCurrent {
				lines = append(lines, fmt.Sprintf("  %s  %s",
					m.theme.Bold.Render(PadRightRunes(cur.Name, 26, ascii)),
					m.theme.Dim.Render(cur.Version)))
			}
		}
		card := RenderTitledCard("Changes & Verified Versions", "0 updates", lines, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme)
		return padToHeight(card, bodyH)
	}

	var lines []string
	for i, r := range m.chgRows {
		sel := i == m.chgCursor
		curMark := "  "
		if sel {
			curMark = m.theme.CyanBold.Render("▸ ")
		}
		var ln string
		if r.isGroup {
			tri := "▾"
			if m.chgCollapsed[r.group] && m.query == "" {
				tri = "▸"
			}
			ln = curMark + m.theme.CyanBold.Render(tri) + " " + m.theme.CardTitle.Render(r.group) + " " + m.theme.Dim.Render(fmt.Sprintf("(%d)", r.count))
		} else {
			disp := ColorizeArrows(ClipRunes(r.change.Display, iw-26, ascii), m.theme, lipgloss.NewStyle())
			majorTag := ""
			if r.change.MajorBump {
				if ascii {
					majorTag = " [MAJOR]"
				} else {
					majorTag = " " + m.theme.RenderPill("MAJOR", m.theme.PillWarn)
				}
			}
			tag := ""
			if r.stepID != "" {
				tag = m.theme.Subtle.Render(" [" + r.stepID + "]")
			}
			ln = curMark + "  " + disp + majorTag + tag
		}
		if sel && m.theme.Mode == ModeColor {
			ln = m.theme.Selected.Render(PadRightStyled(ln, iw))
		}
		lines = append(lines, ln)
	}
	if len(lines) == 0 {
		lines = append(lines, m.theme.Dim.Render("No changes match '"+m.query+"'. Press Esc to clear."))
	}

	scroll := keepCursorVisible(m.chgCursor, m.chgScroll, bodyH-3)
	vis := slicePlain(lines, scroll, bodyH-2)
	meta := fmt.Sprintf("%d updates", m.digest.TotalChanges)
	if m.query != "" {
		meta = fmt.Sprintf("filter: %q · %d rows", m.query, len(m.chgRows))
	}
	card := RenderTitledCard("Changes", meta, vis, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderAttentionTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	items := m.digest.AttentionItems
	if len(items) == 0 {
		g, gs := m.theme.StatusGlyph(state.StatusOK)
		body := []string{
			"",
			"  " + gs.Render(g) + " " + m.theme.GreenBold.Render("Nothing needs attention — your Mac is spotless."),
			"",
			"  " + m.theme.Dim.Render("Run 'macup audit' anytime to check for unmanaged /Applications apps."),
		}
		return padToHeight(RenderTitledCard("Attention queue", "0 issues", body, w, bodyH-2, m.theme.Border, m.theme.BorderFg, m.theme), bodyH)
	}

	cur := m.attnCursor
	if cur >= len(items) {
		cur = len(items) - 1
	}

	// Master-Detail split on wide screens (>= 90 cols)
	if w >= 90 {
		leftW := (w - BentoGap) * 56 / 100
		rightW := w - BentoGap - leftW
		lInner := leftW - 4
		rInner := rightW - 4

		var leftLines []string
		for i, it := range items {
			sel := i == cur
			cm := "  "
			if sel {
				cm = m.theme.CyanBold.Render("▸ ")
			}
			var glyph string
			var gSty lipgloss.Style
			if it.Resolved {
				glyph, gSty = m.theme.StatusGlyph(state.StatusOK)
			} else {
				glyph, gSty = m.theme.StatusGlyph(it.Severity)
			}
			title := ClipRunes(SanitizeText(it.Title, ascii), lInner-8, ascii)
			tSty := lipgloss.NewStyle()
			if it.Resolved {
				tSty = m.theme.Dim
			} else if it.Kind == AttnSparkle || it.Kind == AttnDeferred {
				title = ColorizeArrows(title, m.theme, m.theme.Bold)
			}
			var row string
			if (it.Kind == AttnSparkle || it.Kind == AttnDeferred) && !it.Resolved {
				row = cm + gSty.Render(glyph) + " " + title
			} else {
				row = cm + gSty.Render(glyph) + " " + tSty.Render(title)
			}
			if sel && m.theme.Mode == ModeColor {
				row = m.theme.Selected.Render(PadRightStyled(row, lInner))
			}
			leftLines = append(leftLines, row)
		}

		// Right Detail pane for selected item
		selItem := items[cur]
		var rightLines []string
		if selItem.Resolved {
			g, gs := m.theme.StatusGlyph(state.StatusOK)
			rightLines = append(rightLines, gs.Render(g)+" "+m.theme.GreenBold.Render("RESOLVED"))
			if selItem.ResolvedNote != "" {
				rightLines = append(rightLines, m.theme.Dim.Render(selItem.ResolvedNote))
			}
			rightLines = append(rightLines, "")
		}
		rightLines = append(rightLines, m.theme.CardTitle.Render(ClipRunes(SanitizeText(selItem.Title, ascii), rInner, ascii)))
		rightLines = append(rightLines, m.theme.Dim.Render("Step: "+fallbackStr(selItem.StepName, "system")))
		rightLines = append(rightLines, "")
		for _, ln := range wrapText(selItem.Detail, rInner, ascii) {
			rightLines = append(rightLines, ln)
		}
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "", m.theme.Label.Render("FIX COMMANDS"))
			for _, f := range selItem.FixCommands {
				for _, fln := range wrapText(f, rInner-2, ascii) {
					rightLines = append(rightLines, "  "+m.theme.Cyan.Render(fln))
				}
			}
		}
		rightLines = append(rightLines, "", m.theme.Label.Render("QUICK ACTIONS"))
		if selItem.Kind == AttnDeferred && selItem.HomebrewCask != "" && !selItem.Resolved {
			if selItem.AppName != "" {
				rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[u]")+" Quit "+selItem.AppName+", upgrade cached cask & reopen")
			} else {
				rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[u]")+" Upgrade cached '"+selItem.HomebrewCask+"' now")
			}
		}
		if selItem.Kind == AttnSparkle && selItem.HomebrewCask != "" && !selItem.Resolved {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[a]")+" Adopt / upgrade via Homebrew Cask")
		}
		if selItem.StepID != "" && selItem.Kind != AttnMacOS && m.actions.BuildRetryExec != nil {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[r]")+" Retry step '"+selItem.StepID+"' now")
		}
		if selItem.Kind == AttnMacOS {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[o]")+" Open macOS Software Update")
		}
		if len(selItem.FixCommands) > 0 {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[y]")+" Copy fix command to clipboard")
		}
		if selItem.StepID != "" {
			rightLines = append(rightLines, "  "+m.theme.CyanBold.Render("[l]")+" Inspect step logs")
		}

		bdrSty, bdrCol := m.theme.BorderWarn, m.theme.BorderWarnC
		if len(m.rec.Failures) > 0 {
			bdrSty, bdrCol = m.theme.BorderDanger, m.theme.BorderDangC
		}
		leftVis := slicePlain(leftLines, keepCursorVisible(cur, m.attnScroll, bodyH-3), bodyH-2)
		lCard := RenderTitledCard("Attention queue", fmt.Sprintf("%d open", m.digest.UnresolvedAttn), leftVis, leftW, bodyH-2, bdrSty, bdrCol, m.theme)
		rCard := RenderTitledCard("Details & Actions", selItem.StepID, slicePlain(rightLines, 0, bodyH-2), rightW, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Narrow single-column accordion
	var lines []string
	iw := w - 4
	for i, it := range items {
		sel := i == cur
		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
		}
		g, gs := m.theme.StatusGlyph(it.Severity)
		if it.Resolved {
			g, gs = m.theme.StatusGlyph(state.StatusOK)
		}
		lines = append(lines, cm+gs.Render(g)+" "+ClipRunes(SanitizeText(it.Title, ascii), iw-6, ascii))
		if sel {
			for _, dl := range wrapText(it.Detail, iw-6, ascii) {
				lines = append(lines, "      "+m.theme.Dim.Render(dl))
			}
			for _, f := range it.FixCommands {
				lines = append(lines, "      "+m.theme.Cyan.Render(ClipRunes(SanitizeText(f, ascii), iw-6, ascii)))
			}
		}
	}
	card := RenderTitledCard("Attention", fmt.Sprintf("%d open", m.digest.UnresolvedAttn), slicePlain(lines, 0, bodyH-2), w, bodyH-2, m.theme.BorderWarn, m.theme.BorderWarnC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderStepsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	steps := m.filteredSteps()
	cur := m.stepCursor
	if cur >= len(steps) && len(steps) > 0 {
		cur = len(steps) - 1
	}
	selID := ""
	if cur >= 0 && cur < len(steps) {
		selID = steps[cur].ID
	}

	// Synchronized Waterfall Header highlighting the currently selected step!
	var blocks []string
	wfH := 0
	if len(m.digest.RanByDur) > 1 && m.rec.DurationSec > 0 && bodyH >= 16 {
		wfLines := BuildWaterfallLines(m.rec, w-4, selID, m.theme)
		wfCard := RenderTitledCard("Execution waterfall", FormatDur(m.rec.DurationSec)+" wall", wfLines, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
		blocks = append(blocks, wfCard)
		wfH = strings.Count(wfCard, "\n") + 1
	}

	listH := bodyH - wfH - 2
	if listH < 5 {
		listH = 5
	}
	iw := w - 4
	showMiniWF := w >= 100 && m.rec.DurationSec > 0
	miniCols := 14
	if w >= 136 {
		miniCols = 24
	} else if w >= 118 {
		miniCols = 18
	}

	var lines []string
	curRowLine := 0
	for i, s := range steps {
		sel := i == cur
		if sel {
			curRowLine = len(lines)
		}
		cm := "  "
		if sel {
			cm = m.theme.CyanBold.Render("▸ ")
		}
		g, gs := m.theme.StatusGlyph(s.Status)
		durTxt := ""
		if s.Status != state.StatusSkip {
			durTxt = FormatDur(s.DurationSec)
		}
		miniWF := ""
		miniW := 0
		if showMiniWF {
			miniWF = " " + renderMiniStepSpan(s, m.rec.DurationSec, miniCols, m.theme)
			miniW = miniCols + 1
		}
		sumW := iw - 2 - 2 - 3 - 19 - 7 - miniW - 3
		if sumW < 12 {
			sumW = 12
		}
		sumSty := lipgloss.NewStyle()
		switch s.Status {
		case state.StatusWarn:
			sumSty = m.theme.Yellow
		case state.StatusFail:
			sumSty = m.theme.Red
		case state.StatusSkip:
			sumSty = m.theme.Dim
		}
		row := fmt.Sprintf("%s%s %s %s %s%s %s",
			cm, gs.Render(g),
			m.theme.Dim.Render(fmt.Sprintf("%02d", s.Index)),
			m.theme.Bold.Render(PadRightRunes(s.ShortName, 19, ascii)),
			ColorizeArrows(PadRightRunes(SanitizeText(s.Summary, ascii), sumW, ascii), m.theme, sumSty),
			miniWF,
			m.theme.Dim.Render(fmt.Sprintf("%6s", durTxt)),
		)
		if sel && m.theme.Mode == ModeColor {
			row = m.theme.Selected.Render(PadRightStyled(row, iw))
		}
		lines = append(lines, row)

		if m.stepExpanded[s.ID] {
			if len(s.Changes) > 0 {
				lines = append(lines, "      "+m.theme.Green.Render(fmt.Sprintf("changes: %d", len(s.Changes))))
			}
			for _, p := range s.Problems {
				lines = append(lines, "      "+m.theme.Yellow.Render("! "+ClipRunes(SanitizeText(p.Message, ascii), iw-10, ascii)))
			}
			for _, det := range s.Details {
				lines = append(lines, "      "+m.theme.Dim.Render(ClipRunes(SanitizeText(det, ascii), iw-10, ascii)))
			}
		}
	}
	if len(lines) == 0 {
		lines = append(lines, m.theme.Dim.Render("No steps match the current filter."))
	}

	scroll := keepCursorVisible(curRowLine, m.stepScroll, listH-1)
	meta := fmt.Sprintf("sort:%s · filter:%s", m.stepSort.label(), m.stepFilter.label())
	listCard := RenderTitledCard("Steps", meta, slicePlain(lines, scroll, listH), w, listH, m.theme.Border, m.theme.BorderFg, m.theme)
	blocks = append(blocks, listCard)
	return padToHeight(strings.Join(blocks, "\n"), bodyH)
}

func renderMiniStepSpan(s state.StepRecord, wallSec, width int, theme Theme) string {
	if wallSec <= 0 || s.Status == state.StatusSkip {
		return strings.Repeat(" ", width)
	}
	onCh, offCh := "━", "─"
	if theme.IsASCII() {
		onCh, offCh = "=", "."
	}
	sty := theme.Cyan
	if s.Status == state.StatusWarn {
		sty = theme.Yellow
	} else if s.Status == state.StatusFail {
		sty = theme.Red
	}
	startC := s.StartOffsetSec * width / wallSec
	dur := s.DurationSec
	if dur < 1 {
		dur = 1
	}
	endC := (s.StartOffsetSec + dur) * width / wallSec
	if endC <= startC {
		endC = startC + 1
	}
	if endC > width {
		endC = width
	}
	if startC >= width {
		startC = width - 1
	}
	var b strings.Builder
	for i := 0; i < width; i++ {
		if i >= startC && i < endC {
			b.WriteString(sty.Render(onCh))
		} else {
			b.WriteString(theme.Track.Render(offCh))
		}
	}
	return b.String()
}

func (m ReportModel) renderLogsTab(w, bodyH int) string {
	ascii := m.theme.IsASCII()
	lines := m.currentLogLines()
	stepID := m.logStepList[m.logStepIdx]
	stepLabel := "All steps"
	if stepID != "" {
		stepLabel = stepID
	}

	renderLogLine := func(raw string, maxW int) string {
		clean := SanitizeText(raw, ascii)
		if !m.logWrap {
			clean = ClipRunes(clean, maxW, ascii)
		}
		low := strings.ToLower(clean)
		switch {
		case m.query != "" && strings.Contains(low, strings.ToLower(m.query)):
			return m.theme.CyanBold.Render(clean)
		case strings.Contains(low, "fail:") || strings.Contains(low, "error:"):
			return m.theme.Red.Render(clean)
		case strings.Contains(low, "warn:"):
			return m.theme.Yellow.Render(clean)
		case strings.Contains(low, "changed:"):
			return m.theme.Green.Render(clean)
		default:
			return m.theme.Dim.Render(clean)
		}
	}

	viewH := bodyH - 2
	if w >= 95 {
		leftW := 26
		rightW := w - BentoGap - leftW
		var sLines []string
		for i, id := range m.logStepList {
			sel := i == m.logStepIdx
			cm := "  "
			if sel {
				cm = m.theme.CyanBold.Render("▸ ")
			}
			lbl := "All steps"
			cnt := len(m.allLogs)
			if id != "" {
				lbl = id
				cnt = len(m.logsByStep[id])
			}
			row := cm + PadRightRunes(lbl, leftW-11, ascii) + m.theme.Subtle.Render(fmt.Sprintf("%4d", cnt))
			if sel && m.theme.Mode == ModeColor {
				row = m.theme.Selected.Render(PadRightStyled(row, leftW-4))
			}
			sLines = append(sLines, row)
		}
		lScroll := keepCursorVisible(m.logStepIdx, 0, viewH-1)
		lCard := RenderTitledCard("Step", "[ / ]", slicePlain(sLines, lScroll, viewH), leftW, viewH, m.theme.Border, m.theme.BorderFg, m.theme)

		rLines := make([]string, 0, viewH)
		if len(lines) == 0 {
			rLines = append(rLines, m.theme.Dim.Render("(no log output recorded for "+stepLabel+")"))
		} else {
			start := minInt(m.logScroll, maxInt(0, len(lines)-viewH))
			end := minInt(len(lines), start+viewH)
			for _, ln := range lines[start:end] {
				rLines = append(rLines, renderLogLine(ln, rightW-4))
			}
		}
		meta := fmt.Sprintf("%d lines", len(lines))
		if m.query != "" {
			meta = fmt.Sprintf("%d matches for %q", len(m.logMatchIdx), m.query)
		}
		rCard := RenderTitledCard("Logs: "+stepLabel, meta, rLines, rightW, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
		return padToHeight(lipgloss.JoinHorizontal(lipgloss.Top, lCard, strings.Repeat(" ", BentoGap), rCard), bodyH)
	}

	// Single-pane narrow logs
	rLines := make([]string, 0, viewH)
	if len(lines) == 0 {
		rLines = append(rLines, m.theme.Dim.Render("(no log lines for "+stepLabel+")"))
	} else {
		start := minInt(m.logScroll, maxInt(0, len(lines)-viewH))
		end := minInt(len(lines), start+viewH)
		for _, ln := range lines[start:end] {
			rLines = append(rLines, renderLogLine(ln, w-4))
		}
	}
	title := fmt.Sprintf("◀ %s ▶", stepLabel)
	card := RenderTitledCard(title, fmt.Sprintf("%d lines", len(lines)), rLines, w, viewH, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme)
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderHelpOverlay(w, bodyH int) string {
	lines := []string{
		m.theme.LaneHdr.Render("GLOBAL NAVIGATION"),
		"  1–7 / Tab         Switch tabs (Overview, Changes, Attention, Steps, Logs, Apps, History)",
		"  ↑/↓ or j/k        Move cursor or scroll viewport",
		"  PgUp/PgDn, g/G    Page scroll or jump to top / bottom",
		"  Enter / Space     Inspect, expand drawer, toggle group, or select app",
		"  /                 Live filter (Changes, Steps, Logs, Apps); Esc clears",
		"  :                 Open fuzzy Command Palette (jump to doctor, diff, tabs, actions)",
		"",
		m.theme.LaneHdr.Render("INTERACTIVE ACTIONS"),
		"  a / A             Adopt selected app(s) via Homebrew Cask (Attention, Apps) / select all",
		"  u                 Quit, upgrade cached deferred cask & reopen (Attention tab)",
		"  p                 Pin Homebrew formula or ignore cask (Changes tab)",
		"  r / R             Retry step / retry all issues (Attention, Steps) or rescan Apps",
		"  d                 Toggle multi-run Changelog Diff (History tab)",
		"  o                 Open macOS Software Update (or Sparkle download URL)",
		"  l                 Jump directly to the selected step's logs",
		"  c / y             Copy full Markdown report / copy selected fix command",
		"  e                 Open full log file in $PAGER (less)",
		"  s / f             Sort / filter (Steps, Apps); [ / ] switch step (Logs); E toggle all (Changes)",
		"  q / Esc           Exit to compact 7-line Scrollback Receipt",
	}
	return padToHeight(RenderTitledCard("Unified macup Shell — Keyboard Shortcuts", "press ? or Esc to close", lines, w, bodyH-2, m.theme.BorderFocus, m.theme.BorderFocusC, m.theme), bodyH)
}

func (m ReportModel) renderBottomBar(w int) string {
	ascii := m.theme.IsASCII()
	if m.confirm.kind != confirmNone {
		return RenderShellFooter(m.theme, m.theme.YellowB.Render(ClipRunes(SanitizeText(m.confirm.prompt, ascii), w, ascii)), "", w)
	}
	if m.searching {
		return RenderShellFooter(m.theme, m.searchIn.View()+m.theme.Dim.Render("   (Enter apply · Esc clear)"), "", w)
	}
	if m.toastText != "" {
		sty := m.theme.ToastOK
		if m.toastWarn {
			sty = m.theme.ToastWarn
		}
		return RenderShellFooter(m.theme, sty.Render(ClipRunes(SanitizeText(m.toastText, ascii), w, ascii)), "", w)
	}

	var hints string
	switch m.activeTab {
	case tabOverview:
		hints = "1–7 tabs · ↑/↓ scroll · Enter inspect · c copy md · o Software Update · q receipt"
	case tabChanges:
		hints = "1–7 tabs · ↑/↓ nav · Enter toggle · E all · / filter · p pin · l logs · y copy · q receipt"
	case tabAttention:
		hints = "1–7 tabs · ↑/↓ nav · u upgrade · a adopt · r retry · o settings · l logs · y copy · q receipt"
	case tabSteps:
		hints = "1–7 tabs · ↑/↓ nav · Enter drawer · s sort · f filter · r retry · l logs · q receipt"
	case tabLogs:
		hints = "1–7 tabs · [/] step · ↑/↓ scroll · / search · n/N match · w wrap · e pager · q receipt"
	case tabApps:
		hints = "1–7 tabs · Space select · A all · a adopt · f filter · / search · R rescan · q receipt"
	case tabHistory:
		hints = "1–7 tabs · ↑/↓ nav · Enter open run · d changelog diff · q receipt"
	}
	right := m.theme.Cyan.Render("[:] palette") + "  " + m.theme.Subtle.Render("[?] help")
	left := m.theme.Subtle.Render(ClipRunes(SanitizeText(hints, ascii), maxInt(20, w-lipgloss.Width(right)-2), ascii))
	return RenderShellFooter(m.theme, left, right, w)
}

func sliceViewport(lines []string, scroll, height int, theme Theme) string {
	if len(lines) <= height {
		return padToHeight(strings.Join(lines, "\n"), height)
	}
	maxOff := len(lines) - height
	if scroll > maxOff {
		scroll = maxOff
	}
	if scroll < 0 {
		scroll = 0
	}
	vis := append([]string(nil), lines[scroll:scroll+height]...)
	if scroll < maxOff && len(vis) > 0 {
		vis[len(vis)-1] = theme.Subtle.Render(fmt.Sprintf("  ↓ %d more lines (scroll with ↑/↓ or press 2–5 for full tabs)", maxOff-scroll))
	}
	return strings.Join(vis, "\n")
}

func slicePlain(lines []string, scroll, height int) []string {
	if height <= 0 {
		return nil
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll > len(lines) {
		scroll = len(lines)
	}
	end := scroll + height
	if end > len(lines) {
		end = len(lines)
	}
	return lines[scroll:end]
}

func keepCursorVisible(cursor, currentScroll, maxRows int) int {
	if maxRows < 1 {
		return 0
	}
	if cursor < currentScroll {
		return cursor
	}
	if cursor >= currentScroll+maxRows {
		return cursor - maxRows + 1
	}
	return currentScroll
}

func padToHeight(s string, targetH int) string {
	n := strings.Count(s, "\n") + 1
	if n >= targetH {
		return s
	}
	return s + strings.Repeat("\n", targetH-n)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
