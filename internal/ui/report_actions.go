package ui

import (
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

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
	Upgraded []string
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

// ReportActions injects executable callbacks from cmd/macup without coupling ui to providers/runner/automate.
type ReportActions struct {
	BuildAdoptExec               func(appName, cask string, force bool) (tea.ExecCommand, *AdoptExecResult)
	BuildBatchAdoptExec          func(targets []AdoptTarget, forceAll bool) (tea.ExecCommand, *BatchAdoptExecResult)
	BuildRetryExec               func(stepIDs []string) (tea.ExecCommand, *RetryExecResult)
	BuildDeferredUpgradeExec     func(appName, cask string) (tea.ExecCommand, *DeferredUpgradeExecResult)
	BuildDeferredItemUpgradeExec func(appName, pkg, kind string) (tea.ExecCommand, *DeferredUpgradeExecResult)
	BuildBatchCachedExec         func(targets []CachedUpgradeTarget) (tea.ExecCommand, *BatchCachedExecResult)
	BuildMigrateExec             func(oldPkg, replacement, kind string) (tea.ExecCommand, *MigrateExecResult)
	PinPackage                   func(group, name string) (string, error)
	PinItem                      func(kind, name string) (string, error)
	LoadRules                    func() *state.RuleSet
	SaveRules                    func(*state.RuleSet) error
	PreloadedAutopilot           *AutopilotSnapshot
	LoadAutopilot                func() AutopilotSnapshot
	Autopilot                    AutopilotActions
	LoadRollbacks                func() ([]*state.RollbackRecord, []state.QuarantineEntry)
	BuildRollbackExec            func(rec *state.RollbackRecord) (tea.ExecCommand, *RollbackExecResult)
	ClearQuarantine              func(key string) error
	ScanApps                     func(force bool) []state.UnmanagedApp
	LoadHistory                  func() []*state.RunRecord
	RunDoctor                    func() DoctorReport
	PersistRun                   func(rec *state.RunRecord)
	LoadSettings                 func() AppSettings
	SaveSettings                 func(AppSettings) error
	SaveSettingsWithNotice       func(AppSettings) (string, error)
	PreloadedApps                []state.UnmanagedApp
	ScheduleHint                 string // optional background schedule summary for All-Clean banner
	Standalone                   bool   // true when opened via `macup report` / `macup last`
}

type toastClearMsg struct{ seq int }
type toastMsg struct {
	text string
	warn bool
}
type adoptDoneMsg struct{ res *AdoptExecResult }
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
)

type confirmState struct {
	kind          confirmKind
	prompt        string
	appName       string
	cask          string
	pkgKind       string // "cask" | "formula" | "app"
	outdated      bool
	targets       []AdoptTarget
	cachedTargets []CachedUpgradeTarget
	stepIDs       []string
	pinGroup      string
	pinKind       string
	pinPkg        string
	migrateOld    string
	migrateNew    string
	snoozeKey     string
	snoozeLabel   string
	snoozeVer     string
	rollbackRec   *state.RollbackRecord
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

func (m *ReportModel) markDeferredUpgraded(pkg string) {
	if pkg == "" {
		return
	}
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if it.Kind == AttnDeferred && (it.PackageName == pkg || it.HomebrewCask == pkg) {
			it.Resolved = true
			it.ResolvedNote = "upgraded from cache"
		}
	}
	for si := range m.rec.Steps {
		var kept []state.DeferredCask
		for _, dc := range m.rec.Steps[si].DeferredCasks {
			if dc.Cask != pkg {
				kept = append(kept, dc)
			}
		}
		m.rec.Steps[si].DeferredCasks = kept
	}
	m.recomputeUnresolved()
}

func (m *ReportModel) markMigrated(oldPkg, replacement string) {
	if oldPkg == "" {
		return
	}
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if it.PackageName == oldPkg || it.HomebrewCask == oldPkg {
			it.Resolved = true
			it.ResolvedNote = "migrated to " + replacement
		}
	}
	for si := range m.rec.Steps {
		var kept []state.DeferredCask
		for _, dc := range m.rec.Steps[si].DeferredCasks {
			if dc.Cask != oldPkg {
				kept = append(kept, dc)
			}
		}
		m.rec.Steps[si].DeferredCasks = kept
	}
	m.recomputeUnresolved()
}

func (m *ReportModel) recomputeUnresolved() {
	n := 0
	snoozed := 0
	cachedReady := 0
	for _, it := range m.digest.AttentionItems {
		if it.Snoozed {
			snoozed++
			continue
		}
		if !it.Resolved {
			n++
			if it.Kind == AttnDeferred && it.Cached && it.MinMacOS == "" && !it.MDMManaged {
				cachedReady++
			}
		}
	}
	m.digest.UnresolvedAttn = n
	m.digest.SnoozedAttn = snoozed
	m.digest.CachedReadyCount = cachedReady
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
	key := msg.String()

	// Dedicated 1-line inline Snooze picker: [1] 7 days  [2] until next version  [Esc] cancel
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
		case confirmAdopt:
			if m.actions.BuildAdoptExec == nil {
				return m, m.setToast("Adopt action unavailable in this mode", true)
			}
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
			if m.actions.BuildDeferredItemUpgradeExec != nil {
				execCmd, res := m.actions.BuildDeferredItemUpgradeExec(c.appName, c.cask, fallbackStr(c.pkgKind, "cask"))
				return m, tea.Exec(execCmd, func(err error) tea.Msg {
					if err != nil && res.Err == nil {
						res.Err = err
					}
					return deferredUpgradeDoneMsg{res: res}
				})
			}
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
			if m.actions.PinItem != nil && c.pinKind != "" {
				k, pkg := c.pinKind, c.pinPkg
				return m, func() tea.Msg {
					out, err := m.actions.PinItem(k, pkg)
					return pinDoneMsg{msg: out, err: err}
				}
			}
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
