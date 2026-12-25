package ui

import (
	"context"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	tea "github.com/charmbracelet/bubbletea"
)

// RelaunchMode requests a clean full-TUI relaunch after exiting the Interactive Report.
type RelaunchMode int

const (
	RelaunchNone   RelaunchMode = iota
	RelaunchUpdate              // full live `macup` parallel update
	RelaunchCheck               // read-only `macup check` dry-run
	RelaunchPicker              // interactive `macup -i` Step Picker -> live update
)

// RetryExecResult captures updated StepRecords from an interactive `tea.Exec` step retry.
type RetryExecResult struct {
	StepIDs []string
	Records []state.StepRecord
	Err     error
}

// DeferredUpgradeExecResult captures the outcome of upgrading a deferred cask or formula.
type DeferredUpgradeExecResult struct {
	AppName string
	Cask    string
	Kind    string // "cask" | "formula"
	Err     error
}

// CachedUpgradeTarget identifies one pre-fetched cached cask or formula for batch apply ([U]).
type CachedUpgradeTarget struct {
	AppName string
	Name    string
	Kind    string // "cask" | "formula"
}

// BatchCachedExecResult captures the outcome of batch-applying cached updates ([U]).
type BatchCachedExecResult struct {
	Upgraded []CachedUpgradeTarget
	Failed   []string
	Err      error
}

// MigrateExecResult captures the outcome of migrating a deprecated package to its replacement ([m]).
type MigrateExecResult struct {
	OldPkg      string
	Replacement string
	Kind        string
	Err         error
}

// RollbackExecResult captures the outcome of restoring a rollback snapshot ([b] -> Enter).
type RollbackExecResult struct {
	Record *state.RollbackRecord
	Err    error
}

// ProviderRow is a pure-data provider summary projected from cmd/macup into internal/ui
// so internal/ui never imports internal/providers.
type ProviderRow struct {
	ID             string
	Name           string
	ShortName      string
	Lane           state.Lane
	Autonomy       engine.Autonomy
	Active         bool
	Disabled       bool
	DisabledReason string
}

// ReportActions injects executable callbacks from cmd/macup without coupling ui to providers/runner/automate.
type ReportActions struct {
	BuildAdoptExec               func(appName, cask, appPath string, force, quitOpen bool) (tea.ExecCommand, *AdoptExecResult)
	BuildBatchAdoptExec          func(targets []AdoptTarget, forceAll, quitOpen bool) (tea.ExecCommand, *BatchAdoptExecResult)
	BuildRetryExec               func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult)
	BuildDeferredItemUpgradeExec func(appName, pkg, kind string) (tea.ExecCommand, *DeferredUpgradeExecResult)
	BuildBatchCachedExec         func(targets []CachedUpgradeTarget) (tea.ExecCommand, *BatchCachedExecResult)
	BuildMigrateExec             func(oldPkg, replacement, kind string) (tea.ExecCommand, *MigrateExecResult)
	PinItem                      func(kind, name string) (string, error)
	LoadRules                    func() *state.RuleSet
	UpdateRules                  func(edit func(*state.RuleSet) error) error
	PreloadedAutopilot           *AutopilotSnapshot
	Autopilot                    AutopilotActions
	LoadRollbacks                func() ([]*state.RollbackRecord, []state.QuarantineEntry)
	BuildRollbackExec            func(rec *state.RollbackRecord) (tea.ExecCommand, *RollbackExecResult)
	ClearQuarantine              func(key string) error
	ScanApps                     func(force bool) []state.UnmanagedApp
	DetectRunningApps            func() map[string]bool
	LoadHistory                  func() []*state.RunRecord
	RunDoctor                    func() DoctorReport
	PersistRun                   func(rec *state.RunRecord)
	LoadSettings                 func() AppSettings
	SaveSettings                 func(AppSettings) (string, error)
	HasReleaseNotesTarget        func(state.ReleaseNoteRequest) bool
	FetchReleaseNotes            func(context.Context, state.ReleaseNoteRequest) state.ReleaseNoteResult
	LoadProviders                func() []ProviderRow
	LoadSnapshotDiff             func() (state.SnapshotDiff, bool)
	PreloadedApps                []state.UnmanagedApp
	ScheduleHint                 string // optional background schedule summary for All-Clean banner
	Standalone                   bool   // true when opened via `macup report` / `macup last`
	CanRelaunch                  bool   // true when host loop can relaunch a fresh Live DAG / check / Step Picker
}

type toastClearMsg struct{ seq int }
type toastMsg struct {
	text string
	warn bool
}
type retryDoneMsg struct{ res *RetryExecResult }
type deferredUpgradeDoneMsg struct{ res *DeferredUpgradeExecResult }
type batchCachedDoneMsg struct{ res *BatchCachedExecResult }
type migrateDoneMsg struct{ res *MigrateExecResult }
type rollbackDoneMsg struct{ res *RollbackExecResult }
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
	confirmBatchCached
	confirmMigrate
	confirmSnooze
	confirmRollback
	confirmPin
	confirmRelaunch
)

type confirmState struct {
	kind           confirmKind
	prompt         string
	appName        string
	appPath        string
	cask           string
	pkgKind        string // "cask" | "formula" | "app"
	adoptPrimary   adoptExecOpts
	adoptAltKey    string // "" | "u" | "f"
	adoptAlt       adoptExecOpts
	targets        []AdoptTarget
	cachedTargets  []CachedUpgradeTarget
	stepIDs        []string
	altStepIDs     []string
	trustTeamID    bool
	pinGroup       string
	pinKind        string
	pinPkg         string
	migrateOld     string
	migrateNew     string
	snoozeKey      string
	snoozeLabel    string
	snoozeVer      string
	rollbackRec    *state.RollbackRecord
	cmdPreview     string
	authBadge      string
	openWarning    string
	runMenuCur     int
	runMenuTouched bool
	unpinTargets   []string
}

// A cask and a formula can share a token. Only a formula operation resolves
// formula advisories, including those stored under the short name of a tap.
func (m *ReportModel) markPackageResolved(kind, pkg, replacement string) {
	if pkg == "" || (kind != "formula" && kind != "cask") {
		return
	}
	matches := func(name string) bool {
		if strings.EqualFold(name, pkg) {
			return true
		}
		return kind == "formula" && (!strings.Contains(name, "/") || !strings.Contains(pkg, "/")) &&
			triage.NormalizeFormulaKey(name) == triage.NormalizeFormulaKey(pkg)
	}
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if (it.Kind != AttnDeferred && it.Kind != AttnSecurity) || it.PackageKind != kind || !matches(it.PackageName) {
			continue
		}
		it.Resolved = true
		switch {
		case replacement != "":
			it.ResolvedNote = "migrated to " + replacement
		case it.HasHighCVE:
			it.ResolvedNote = "security fix applied"
		default:
			it.ResolvedNote = "upgraded"
		}
	}
	for si := range m.rec.Steps {
		step := &m.rec.Steps[si]
		var kept []state.DeferredCask
		for _, dc := range step.DeferredCasks {
			if dc.EffectiveKind() != kind || !matches(dc.Cask) {
				kept = append(kept, dc)
			}
		}
		step.DeferredCasks = kept
		if kind == "formula" {
			for vi := range step.FormulaVulns {
				if matches(step.FormulaVulns[vi].Formula) {
					step.FormulaVulns[vi].ResolvedInRun = true
				}
			}
		}
	}
	m.recomputeUnresolved()
}

func (m *ReportModel) recomputeUnresolved() {
	n, snoozed, cachedReady, netCount, netIDs, kevN, highCVEN, secAttn := computeAttentionRollups(m.digest.AttentionItems)
	m.digest.UnresolvedAttn = n
	m.digest.SnoozedAttn = snoozed
	m.digest.CachedReadyCount = cachedReady
	m.digest.NetFailCount = netCount
	m.digest.NetFailStepIDs = netIDs
	m.digest.KEVCount = kevN
	m.digest.HighCVECount = highCVEN
	m.digest.SecurityAttn = secAttn
	if m.rec.Result == "interrupted" || len(m.rec.Failures) > 0 || m.rec.Result == "failed" {
		return
	}
	if kevN > 0 {
		m.digest.VerdictStatus = state.StatusFail
		m.digest.VerdictText = pluralStr(kevN, "KEV alert", "KEV alerts")
		m.digest.VerdictPillText = strings.ToUpper(m.digest.VerdictText)
	} else if n > 0 {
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

func (m *ReportModel) execRetryCmd(stepIDs []string) tea.Cmd {
	return m.execRetryCmdWithTrust(stepIDs, false)
}

func (m *ReportModel) execRetryCmdWithTrust(stepIDs []string, trustTeamID bool) tea.Cmd {
	if m.actions.BuildRetryExec == nil {
		return m.setToast("Retry action unavailable in this mode", true)
	}
	execCmd, res := m.actions.BuildRetryExec(stepIDs, m.rec != nil && m.rec.DryRun, trustTeamID)
	return tea.Exec(execCmd, func(err error) tea.Msg {
		if err != nil && res.Err == nil {
			res.Err = err
		}
		return retryDoneMsg{res: res}
	})
}

func (m *ReportModel) openRelaunchConfirm() {
	prompt := "Run macup again?  [u] update all  [c] check (dry-run)  [i] pick steps  [Esc] cancel"
	cur := 1 // Default to Dry-Run Check on live reports
	if m.isDryRun() {
		prompt = "Run macup now?  [u/Enter] update all  [c] re-check  [i] pick steps  [Esc] cancel"
		cur = 0 // Default to Full Update on dry-run reports
	}
	m.confirm = confirmState{
		kind:           confirmRelaunch,
		prompt:         prompt,
		runMenuCur:     cur,
		runMenuTouched: false,
	}
}

func relaunchModeForIndex(idx int) RelaunchMode {
	switch idx {
	case 0:
		return RelaunchUpdate
	case 1:
		return RelaunchCheck
	case 2:
		return RelaunchPicker
	default:
		return RelaunchUpdate
	}
}

func (m *ReportModel) requestRelaunch(mode RelaunchMode) tea.Cmd {
	m.confirm = confirmState{}
	m.relaunch = mode
	m.quitting = true
	return tea.Quit
}

func (m ReportModel) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	c := m.confirm
	key := msg.String()
	if key == "ctrl+c" {
		m.quitting = true
		return m, tea.Quit
	}

	// Floating Snooze popover: [1] 7d  [2] next version  [3] 1d  [4] 30d  [Esc] cancel
	if c.kind == confirmSnooze {
		switch key {
		case "esc", "n", "N":
			m.confirm = confirmState{}
			return m, nil
		case "1", "y", "Y", "enter":
			m.confirm = confirmState{}
			return m, m.applySnoozeRule(c.snoozeKey, c.snoozeLabel, time.Now().Add(7*24*time.Hour), "")
		case "2":
			m.confirm = confirmState{}
			if strings.TrimSpace(c.snoozeVer) == "" {
				return m, m.applySnoozeRule(c.snoozeKey, c.snoozeLabel, time.Now().Add(7*24*time.Hour), "")
			}
			return m, m.applySnoozeRule(c.snoozeKey, c.snoozeLabel, time.Time{}, c.snoozeVer)
		case "3":
			m.confirm = confirmState{}
			return m, m.applySnoozeRule(c.snoozeKey, c.snoozeLabel, time.Now().Add(24*time.Hour), "")
		case "4":
			m.confirm = confirmState{}
			return m, m.applySnoozeRule(c.snoozeKey, c.snoozeLabel, time.Now().Add(30*24*time.Hour), "")
		}
		return m, nil
	}

	// Floating Run Menu popover: ↑/↓ + Enter, direct [u]/[c]/[i], [Esc] cancel
	if c.kind == confirmRelaunch {
		switch key {
		case "esc", "n", "N":
			m.confirm = confirmState{}
			return m, nil
		case "up", "k":
			m.confirm.runMenuCur = (m.confirm.runMenuCur + 2) % 3
			m.confirm.runMenuTouched = true
			return m, nil
		case "down", "j":
			m.confirm.runMenuCur = (m.confirm.runMenuCur + 1) % 3
			m.confirm.runMenuTouched = true
			return m, nil
		case "u", "U":
			return m, m.requestRelaunch(RelaunchUpdate)
		case "enter":
			if m.isDryRun() || c.runMenuTouched {
				return m, m.requestRelaunch(relaunchModeForIndex(c.runMenuCur))
			}
		case "c", "C":
			return m, m.requestRelaunch(RelaunchCheck)
		case "i", "I":
			return m, m.requestRelaunch(RelaunchPicker)
		}
		return m, nil
	}

	switch key {
	case "esc", "n", "N":
		m.confirm = confirmState{}
		return m, nil
	case "y", "Y", "enter":
		m.confirm = confirmState{}
		switch c.kind {
		case confirmAdopt, confirmBatchAdopt:
			return m.dispatchAdoptConfirm(c, c.adoptPrimary)
		case confirmRetry, confirmRetryAll:
			return m, m.execRetryCmdWithTrust(c.stepIDs, c.kind == confirmRetry && c.trustTeamID)
		case confirmDeferredUpgrade:
			if m.actions.BuildDeferredItemUpgradeExec == nil {
				return m, m.setToast("Upgrade action unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildDeferredItemUpgradeExec(c.appName, c.cask, fallbackStr(c.pkgKind, "cask"))
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return deferredUpgradeDoneMsg{res: res}
			})
		case confirmBatchCached:
			if m.actions.BuildBatchCachedExec == nil {
				return m, m.setToast("Batch cached upgrade unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildBatchCachedExec(c.cachedTargets)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return batchCachedDoneMsg{res: res}
			})
		case confirmMigrate:
			if m.actions.BuildMigrateExec == nil {
				return m, m.setToast("Migrate action unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildMigrateExec(c.migrateOld, c.migrateNew, fallbackStr(c.pkgKind, "formula"))
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return migrateDoneMsg{res: res}
			})
		case confirmRollback:
			if m.actions.BuildRollbackExec == nil || c.rollbackRec == nil {
				return m, m.setToast("Rollback action unavailable in this mode", true)
			}
			execCmd, res := m.actions.BuildRollbackExec(c.rollbackRec)
			return m, tea.Exec(execCmd, func(err error) tea.Msg {
				if err != nil && res.Err == nil {
					res.Err = err
				}
				return rollbackDoneMsg{res: res}
			})
		case confirmPin:
			if m.actions.PinItem == nil {
				return m, m.setToast("Pin action unavailable in this mode", true)
			}
			k, pkg := c.pinKind, c.pinPkg
			return m, func() tea.Msg {
				out, err := m.actions.PinItem(k, pkg)
				return pinDoneMsg{msg: out, err: err}
			}
		}
	case "a", "A":
		if c.kind == confirmRetryAll && len(c.altStepIDs) > 0 {
			m.confirm = confirmState{}
			return m, m.execRetryCmd(c.altStepIDs)
		}
	case "u", "U", "f", "F":
		if (c.kind == confirmAdopt || c.kind == confirmBatchAdopt) &&
			c.adoptAltKey != "" && strings.EqualFold(key, c.adoptAltKey) {
			return m.dispatchAdoptConfirm(c, c.adoptAlt)
		}
	}
	return m, nil
}
