package ui

import (
	"context"
	"fmt"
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

// RetryExecResult captures updated StepRecords from an in-TUI streaming step retry.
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

// BatchCachedExecResult captures the outcome of batch-applying cached updates ([U]).
type BatchCachedExecResult struct {
	Upgraded []CachedUpgradeTarget
	Failed   []string
	Err      error
	// Set when the user stopped the batch.
	Unknown    []string // being upgraded at that moment
	NotStarted []string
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
	StartTask             func(ctx context.Context, req TaskRequest) (*TaskHandle, error)
	PinItem               func(kind, name string) (string, error)
	LoadRules             func() *state.RuleSet
	UpdateRules           func(edit func(*state.RuleSet) error) error
	PreloadedAutopilot    *AutopilotSnapshot
	Autopilot             AutopilotActions
	LoadRollbacks         func() ([]*state.RollbackRecord, []state.QuarantineEntry)
	ClearQuarantine       func(key string) error
	ScanApps              func(force bool) []state.UnmanagedApp
	DetectRunningApps     func() map[string]bool
	LoadHistory           func() []*state.RunRecord
	RunDoctor             func() DoctorReport
	PersistRun            func(rec *state.RunRecord)
	RecordAction          func(rec *state.RunRecord) // save a change that belongs to no run
	LoadSettings          func() AppSettings
	SaveSettings          func(AppSettings) (string, error)
	HasReleaseNotesTarget func(state.ReleaseNoteRequest) bool
	FetchReleaseNotes     func(context.Context, state.ReleaseNoteRequest) state.ReleaseNoteResult
	LoadProviders         func() []ProviderRow
	LoadSnapshotDiff      func() (state.SnapshotDiff, bool)
	PreloadedApps         []state.UnmanagedApp
	ScheduleHint          string // optional background schedule summary for All-Clean banner
	ConfigNotice          string // shown for a few seconds when the report opens
	Standalone            bool   // true when opened via `macup report` / `macup last`
	CanRelaunch           bool   // true when host loop can relaunch a fresh Live DAG / check / Step Picker
}

type toastClearMsg struct{ seq int }
type toastMsg struct {
	text string
	warn bool
}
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
	confirmPolicy
	confirmRollback
	confirmPin
	confirmRelaunch
	confirmUnpin
	confirmUpdateAll
)

type confirmState struct {
	kind          confirmKind
	prompt        string
	appName       string
	appPath       string
	cask          string
	pkgKind       string // "cask" | "formula" | "app"
	adoptPrimary  adoptExecOpts
	adoptAltKey   string // "" | "u" | "f"
	adoptAlt      adoptExecOpts
	mayReplace    bool // linking can fall back to a forced install
	targets       []AdoptTarget
	checkNote     bool // the session is a check: say the change is real
	securityFix   bool // the rollback removes a security fix
	olderRun      string
	cachedTargets []CachedUpgradeTarget
	reviewCur     int // selected row in the batch checklist
	stepIDs       []string
	altStepIDs    []string
	trustTeamID   bool
	pinGroup      string
	pinKind       string
	pinPkg        string
	migrateOld    string
	migrateNew    string
	snoozeKey     string
	snoozeLabel   string
	snoozeVer     string
	policyNow     state.AutoPolicy
	rollbackRec   *state.RollbackRecord
	cmdPreview    string
	authBadge     string
	openWarning   string
	runMenuCur    int
	unpinTargets  []string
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
		// Other items of the step carry its commands too.
		it.FixCommands = dropUpgradeCommands(it.FixCommands, kind, matches)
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
		clearFailedPackageOnRecord(m.rec, step, matches, kind)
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
	} else if m.digest.Incomplete {
		m.digest.VerdictStatus, m.digest.VerdictText = state.StatusWarn, partialVerdict(m.rec)
		m.digest.VerdictPillText = partialPill(m.digest.VerdictText)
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
	if m.actions.StartTask == nil {
		return m.setToast("Retry action unavailable in this mode", true)
	}
	title := "Retry step"
	if len(stepIDs) == 1 {
		title = "Retry " + stepIDs[0]
	} else if len(stepIDs) > 1 {
		title = "Retry " + pluralStr(len(stepIDs), "step", "steps")
	}
	return m.startTask(TaskRequest{
		Kind:           TaskRetry,
		Title:          title,
		StepIDs:        append([]string(nil), stepIDs...),
		DryRun:         m.isDryRun(),
		TrustTeamID:    trustTeamID,
		TargetRunStart: m.activeTaskRunStart(),
	})
}

func (m *ReportModel) openRelaunchConfirm() {
	m.searching = false
	m.searchIn.Blur()
	prompt := "Run macup again?  [u] update all  [c] check (dry-run)  [i] pick steps  [Esc] cancel"
	if m.isDryRun() {
		prompt = "Run macup now?  [u] update all  [c] re-check  [i] pick steps  [Esc] cancel"
	}
	m.confirm = confirmState{
		kind:       confirmRelaunch,
		prompt:     prompt,
		runMenuCur: 1, // the highlighted choice is always the read-only one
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
	// Updating everything is the largest batch there is, so it asks for y first.
	if mode == RelaunchUpdate && m.confirm.kind != confirmUpdateAll {
		scope := "Runs every step."
		if r := m.rec; r != nil && r.SelectedSteps < r.TotalSteps {
			scope = fmt.Sprintf("Runs all %s. This run covered %d.", pluralStr(r.TotalSteps, "step", "steps"), r.SelectedSteps)
		}
		m.confirm = confirmState{kind: confirmUpdateAll, prompt: scope}
		return nil
	}
	m.confirm = confirmState{}
	m.relaunch = mode
	m.quitting = true
	return tea.Quit
}

func (m ReportModel) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	c := m.promptState()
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
			if strings.TrimSpace(c.snoozeVer) == "" {
				return m, nil
			}
			m.confirm = confirmState{}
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

	if c.kind == confirmPolicy {
		return m.handlePolicyKey(c, key)
	}

	// Floating Run Menu popover: ↑/↓ + Enter, direct [u]/[c]/[i], [Esc] cancel
	if c.kind == confirmRelaunch {
		switch key {
		case "esc", "n", "N":
			m.confirm = confirmState{}
			return m, nil
		case "up", "k":
			m.confirm.runMenuCur = (m.confirm.runMenuCur + 2) % 3
			return m, nil
		case "down", "j":
			m.confirm.runMenuCur = (m.confirm.runMenuCur + 1) % 3
			return m, nil
		case "u", "U":
			return m, m.requestRelaunch(RelaunchUpdate)
		case "enter":
			return m, m.requestRelaunch(relaunchModeForIndex(c.runMenuCur))
		case "c", "C":
			return m, m.requestRelaunch(RelaunchCheck)
		case "i", "I":
			return m, m.requestRelaunch(RelaunchPicker)
		}
		return m, nil
	}

	if c.reviewKey(key) {
		m.confirm = c
		return m, nil
	}

	switch key {
	case "esc", "n", "N":
		m.confirm = confirmState{}
		return m, nil
	case "y", "Y", "enter":
		if key == "enter" && c.needsExplicitYes() {
			return m, nil
		}
		if c.kind == confirmBatchCached && len(includedTargets(c.cachedTargets)) == 0 {
			return m, nil
		}
		if c.kind == confirmUpdateAll {
			return m, m.requestRelaunch(RelaunchUpdate)
		}
		m.confirm = confirmState{}
		switch c.kind {
		case confirmAdopt, confirmBatchAdopt:
			return m.dispatchAdoptConfirm(c, c.adoptPrimary)
		case confirmRetry, confirmRetryAll:
			return m, m.execRetryCmdWithTrust(c.stepIDs, c.kind == confirmRetry && c.trustTeamID)
		case confirmDeferredUpgrade:
			if m.actions.StartTask == nil {
				return m, m.setToast("Upgrade action unavailable in this mode", true)
			}
			kind := fallbackStr(c.pkgKind, "cask")
			lbl := fallbackStr(c.appName, c.cask)
			target := CachedUpgradeTarget{AppName: c.appName, Name: c.cask, Kind: kind}
			if len(c.cachedTargets) == 1 {
				target.OldVer, target.NewVer = c.cachedTargets[0].OldVer, c.cachedTargets[0].NewVer
			}
			return m, m.startTask(TaskRequest{
				Kind:           TaskUpgrade,
				Title:          "Upgrade " + lbl,
				CachedTargets:  []CachedUpgradeTarget{target},
				PkgKind:        kind,
				TargetRunStart: m.activeTaskRunStart(),
			})
		case confirmBatchCached:
			if m.actions.StartTask == nil {
				return m, m.setToast("Batch cached upgrade unavailable in this mode", true)
			}
			targets := includedTargets(c.cachedTargets)
			return m, m.startTask(TaskRequest{
				Kind:           TaskUpgrade,
				Title:          "Apply " + pluralStr(len(targets), "cached update", "cached updates"),
				CachedTargets:  targets,
				TargetRunStart: m.activeTaskRunStart(),
			})
		case confirmMigrate:
			if m.actions.StartTask == nil {
				return m, m.setToast("Migrate action unavailable in this mode", true)
			}
			kind := fallbackStr(c.pkgKind, "formula")
			return m, m.startTask(TaskRequest{
				Kind:           TaskMigrate,
				Title:          "Migrate " + c.migrateOld + " -> " + c.migrateNew,
				OldPkg:         c.migrateOld,
				Replacement:    c.migrateNew,
				PkgKind:        kind,
				TargetRunStart: m.activeTaskRunStart(),
			})
		case confirmRollback:
			if c.rollbackRec == nil || m.actions.StartTask == nil {
				return m, m.setToast("Rollback action unavailable in this mode", true)
			}
			return m, m.startTask(TaskRequest{
				Kind:           TaskRollback,
				Title:          "Rollback " + c.rollbackRec.Name,
				RollbackRec:    c.rollbackRec,
				TargetRunStart: m.activeTaskRunStart(),
			})
		case confirmUnpin:
			if len(c.unpinTargets) == 0 {
				return m, m.setToast("No pinned formulae to unpin", true)
			}
			if m.actions.StartTask == nil {
				return m, m.setToast("Run 'brew unpin "+strings.Join(c.unpinTargets, " ")+"' from your shell", false)
			}
			return m, m.startTask(TaskRequest{
				Kind:           TaskUnpin,
				Title:          "Unpin " + strings.Join(c.unpinTargets, ", "),
				UnpinTokens:    append([]string(nil), c.unpinTargets...),
				StepIDs:        append([]string(nil), c.stepIDs...),
				TargetRunStart: m.activeTaskRunStart(),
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

func (m ReportModel) activeTaskRunStart() time.Time {
	if m.viewingLatest && m.rec != nil && !m.rec.Start.IsZero() {
		return m.rec.Start
	}
	if len(m.histRuns) > 0 && m.histRuns[0] != nil && !m.histRuns[0].Start.IsZero() {
		return m.histRuns[0].Start
	}
	if m.rec != nil {
		return m.rec.Start
	}
	return time.Time{}
}

func (m *ReportModel) startTask(req TaskRequest) tea.Cmd {
	if m.actions.StartTask == nil {
		return m.setToast("Action unavailable in this mode", true)
	}
	if req.TargetRunStart.IsZero() {
		req.TargetRunStart = m.activeTaskRunStart()
	}
	ctx, cancel := context.WithCancel(context.Background())
	handle, err := m.actions.StartTask(ctx, req)
	if err != nil || handle == nil {
		cancel()
		msg := "Failed to start task"
		if err != nil {
			msg = "Failed to start task: " + err.Error()
		}
		return m.setToast(msg, true)
	}
	m.taskSeq++
	m.taskModal = newTaskModalState(m.taskSeq, req, handle, cancel)
	return tea.Batch(
		waitTaskEventCmd(m.taskModal.id, handle.Events),
		taskSpinTickCmd(m.taskModal.id),
	)
}

func (m ReportModel) handleTaskModalUpdate(msg tea.Msg) (ReportModel, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case taskSpinTickMsg:
		if m.taskModal != nil && msg.taskID == m.taskModal.id && m.taskModal.done == nil {
			m.taskModal.spinFrame++
			return m, taskSpinTickCmd(m.taskModal.id), true
		}
		return m, nil, true

	case taskEventMsg:
		if m.taskModal == nil || msg.taskID != m.taskModal.id {
			return m, nil, true
		}
		m.taskModal.applyEvent(msg.ev, msg.closed, m.theme.IsASCII())
		var cmds []tea.Cmd
		if m.taskModal.done != nil && !m.taskModal.reconciled {
			m.taskModal.reconciled = true
			if rcmd := m.reconcileTaskOutcome(m.taskModal.req, m.taskModal.done); rcmd != nil {
				cmds = append(cmds, rcmd)
			}
		}
		if m.taskModal.done == nil && !msg.closed && m.taskModal.handle != nil {
			cmds = append(cmds, waitTaskEventCmd(m.taskModal.id, m.taskModal.handle.Events))
		}
		return m, tea.Batch(cmds...), true

	case tea.KeyMsg:
		if m.taskModal == nil {
			return m, nil, false
		}
		act, arg := m.taskModal.handleKey(msg, m.frameHeight())
		return m.applyTaskModalActionWithCmd(act, arg)

	case tea.MouseMsg:
		if m.taskModal == nil {
			return m, nil, false
		}
		act, arg := m.taskModal.handleMouse(msg, m.theme, ShellWidth(m.width), m.frameHeight(), ShellMarginCols(m.width))
		return m.applyTaskModalActionWithCmd(act, arg)
	}
	return m, nil, false
}

func (m ReportModel) applyTaskModalActionWithCmd(act taskModalAction, arg string) (ReportModel, tea.Cmd, bool) {
	switch act {
	case taskActionClose:
		if m.taskModal != nil {
			m.taskModal.clearSecrets()
			m.taskModal.releaseCtx()
			m.taskModal = nil
		}
		if m.toastText != "" {
			seq := m.toastSeq
			return m, tea.Tick(4*time.Second, func(time.Time) tea.Msg {
				return toastClearMsg{seq: seq}
			}), true
		}
		return m, nil, true
	case taskActionRetry:
		if m.taskModal == nil {
			return m, nil, true
		}
		req, ok, emptyMsg := narrowRetryTaskRequest(m.taskModal.req, m.taskModal.done)
		m.taskModal.clearSecrets()
		m.taskModal.releaseCtx()
		m.taskModal = nil
		if !ok {
			return m, m.setToast(emptyMsg, false), true
		}
		return m, m.startTask(req), true
	case taskActionRetryStep:
		if m.taskModal != nil {
			m.taskModal.clearSecrets()
			m.taskModal.releaseCtx()
			m.taskModal = nil
		}
		return m, m.execRetryCmd([]string{arg}), true
	case taskActionCopyError:
		return m, copyToClipboardCmd(arg, "✔ Copied error details to clipboard"), true
	default:
		return m, nil, true
	}
}

func (m *ReportModel) findTargetRunRecord(targetStart time.Time) *state.RunRecord {
	if targetStart.IsZero() {
		return m.rec
	}
	if m.rec != nil && m.rec.Start.Equal(targetStart) {
		return m.rec
	}
	for _, r := range m.histRuns {
		if r != nil && r.Start.Equal(targetStart) {
			return r
		}
	}
	return nil
}

func (m *ReportModel) reconcileTaskOutcome(req TaskRequest, out *TaskOutcome) tea.Cmd {
	if out == nil {
		return nil
	}
	cancelled := isTaskCancelled(m.taskModal, out)
	targetRec := m.findTargetRunRecord(req.TargetRunStart)
	isViewed := targetRec != nil && targetRec == m.rec
	persistTarget := false

	switch out.Kind {
	case TaskRetry:
		appliedN := 0
		if out.Retry != nil && len(out.Retry.Records) > 0 && targetRec != nil {
			appliedN = len(out.Retry.Records)
			patchRunRecordForRetry(targetRec, out.Retry.Records)
			if isViewed {
				m.ensureLogsLoaded()
				if m.logsByStep == nil {
					m.logsByStep = make(map[string][]string)
				}
				for _, nr := range out.Retry.Records {
					if len(nr.LogLines) > 0 {
						m.logsByStep[nr.ID] = append([]string(nil), nr.LogLines...)
					}
				}
				m.rebuildAllLogsFromSteps()
				if !cancelled {
					pastVerb, dryTag := "Retried", ""
					if m.isDryRun() {
						pastVerb, dryTag = "Re-checked", " (dry-run)"
					}
					if len(out.Retry.Records) == 1 {
						nr := out.Retry.Records[0]
						if nr.Status == state.StatusOK {
							m.setPendingToast(fmt.Sprintf("✔ %s %s%s — ok (%s)", pastVerb, nr.ShortName, dryTag, FormatDur(nr.DurationSec)), false)
						} else {
							m.setPendingToast(fmt.Sprintf("! %s %s%s — %s (%s)", pastVerb, nr.ShortName, dryTag, nr.Status, nr.Summary), true)
						}
					} else {
						if note := retryWarning(req, out); note != "" {
							m.setPendingToast(fmt.Sprintf("! %s%s — %s", pastVerb, dryTag, note), true)
						} else {
							m.setPendingToast(fmt.Sprintf("✔ %s %s%s", pastVerb, pluralStr(len(out.Retry.Records), "step", "steps"), dryTag), false)
						}
					}
				}
			}
			persistTarget = true
		} else if !cancelled && out.Retry != nil && out.Retry.Err != nil {
			m.setPendingToast("Retry failed: "+out.Retry.Err.Error(), true)
		}
		if cancelled {
			m.setCancelledToast("applied", appliedN)
		}

	case TaskUpgrade:
		appliedN := 0
		if out.Deferred != nil && out.Deferred.Err == nil {
			appliedN++
			if targetRec != nil {
				markPackageResolvedOnRecord(targetRec, out.Deferred.Kind, out.Deferred.Cask)
				persistTarget = true
			}
			if isViewed {
				m.markPackageResolved(out.Deferred.Kind, out.Deferred.Cask, "")
			}
		}
		if out.BatchCached != nil && len(out.BatchCached.Upgraded) > 0 {
			appliedN += len(out.BatchCached.Upgraded)
			for _, pkg := range out.BatchCached.Upgraded {
				if targetRec != nil {
					markPackageResolvedOnRecord(targetRec, pkg.Kind, pkg.Name)
					persistTarget = true
				}
				if isViewed {
					m.markPackageResolved(pkg.Kind, pkg.Name, "")
				}
			}
		}
		if cancelled {
			m.setCancelledToast("applied", appliedN)
		}

	case TaskMigrate:
		appliedN := 0
		if out.Migrate != nil && out.Migrate.Err == nil {
			appliedN = 1
			if targetRec != nil {
				markPackageResolvedOnRecord(targetRec, out.Migrate.Kind, out.Migrate.OldPkg)
				persistTarget = true
			}
			if isViewed {
				m.markPackageResolved(out.Migrate.Kind, out.Migrate.OldPkg, out.Migrate.Replacement)
			}
		}
		if cancelled {
			m.setCancelledToast("applied", appliedN)
		}

	case TaskRollback:
		if cancelled {
			m.setCancelledToast("applied", 0)
		}

	case TaskAdopt:
		if m.reconcileAdoptOutcome(out, targetRec, isViewed, cancelled) {
			persistTarget = true
		}
		m.dropReplacedVersions(req)

	case TaskUnpin:
		if out.Err == nil && len(out.Unpinned) > 0 && targetRec != nil {
			if clearFormulaPinnedOnRecord(targetRec, out.Unpinned) {
				persistTarget = true
			}
		}
		if cancelled {
			m.setCancelledToast("applied", 0)
		}
	}

	// After the cases above: they redraw the viewed run before it gains rows.
	if m.recordApplied(targetRec, appliedChanges(req, out), out.Notice) {
		persistTarget = true
	}
	if persistTarget && m.actions.PersistRun != nil && targetRec != nil {
		m.actions.PersistRun(targetRec)
	}
	// A task can add or undo an update in a saved run: read history again.
	m.histLoaded = false
	return tea.Batch(m.reconcilePostExecCmd(), m.ensureHistoryLoadedCmd())
}

func (m *ReportModel) setPendingToast(text string, warn bool) {
	m.toastSeq++
	m.toastText = text
	m.toastWarn = warn
}

func (m *ReportModel) markAdoptedBookkeeping(cask string) {
	if cask == "" {
		return
	}
	if m.appsAdopted == nil {
		m.appsAdopted = make(map[string]bool)
	}
	m.appsAdopted[cask] = true
	delete(m.appsSelected, cask)
	delete(m.appsOutcomes, cask)
}

func patchRunRecordForRetry(rec *state.RunRecord, records []state.StepRecord) {
	byID := make(map[string]state.StepRecord, len(records))
	for _, nr := range records {
		byID[nr.ID] = nr
	}
	for i, old := range rec.Steps {
		if nr, ok := byID[old.ID]; ok {
			nr.Index = old.Index
			nr.Lane = old.Lane
			rec.Steps[i] = nr
		}
	}
	rec.Warnings = []string{}
	rec.Failures = []string{}
	rec.TotalChanges = 0
	for _, st := range rec.Steps {
		for _, ch := range st.Changes {
			if !ch.RolledBack {
				rec.TotalChanges++
			}
		}
		for _, p := range st.Problems {
			if p.Severity == state.StatusFail {
				rec.Failures = append(rec.Failures, p.Message)
			} else if p.Severity == state.StatusWarn {
				rec.Warnings = append(rec.Warnings, p.Message)
			}
		}
	}
	rec.PromoteFailedOperations()
	switch {
	case len(rec.Failures) > 0:
		rec.Result = "failed"
	case len(rec.Warnings) > 0:
		rec.Result = "warnings"
	default:
		rec.Result = "ok"
	}
}

func markPackageResolvedOnRecord(rec *state.RunRecord, kind, pkg string) {
	if rec == nil || pkg == "" || (kind != "formula" && kind != "cask") {
		return
	}
	matches := func(name string) bool {
		if strings.EqualFold(name, pkg) {
			return true
		}
		return kind == "formula" && (!strings.Contains(name, "/") || !strings.Contains(pkg, "/")) &&
			triage.NormalizeFormulaKey(name) == triage.NormalizeFormulaKey(pkg)
	}
	for si := range rec.Steps {
		step := &rec.Steps[si]
		var kept []state.DeferredCask
		for _, dc := range step.DeferredCasks {
			if dc.EffectiveKind() != kind || !matches(dc.Cask) {
				kept = append(kept, dc)
			}
		}
		step.DeferredCasks = kept
		clearFailedPackageOnRecord(rec, step, matches, kind)
		if kind == "formula" {
			for vi := range step.FormulaVulns {
				if matches(step.FormulaVulns[vi].Formula) {
					step.FormulaVulns[vi].ResolvedInRun = true
				}
			}
		}
	}
}

func clearFormulaPinnedOnRecord(rec *state.RunRecord, tokens []string) bool {
	if rec == nil || len(tokens) == 0 {
		return false
	}
	mutated := false
	for si := range rec.Steps {
		step := &rec.Steps[si]
		for vi := range step.FormulaVulns {
			if !step.FormulaVulns[vi].Pinned {
				continue
			}
			fName := step.FormulaVulns[vi].Formula
			for _, tok := range tokens {
				if tok == "" {
					continue
				}
				if strings.EqualFold(fName, tok) ||
					((!strings.Contains(fName, "/") || !strings.Contains(tok, "/")) &&
						triage.NormalizeFormulaKey(fName) == triage.NormalizeFormulaKey(tok)) {
					step.FormulaVulns[vi].Pinned = false
					mutated = true
					break
				}
			}
		}
	}
	return mutated
}

func markCaskAdoptedOnRecord(rec *state.RunRecord, cask string) {
	if rec == nil || cask == "" {
		return
	}
	for si := range rec.Steps {
		step := &rec.Steps[si]
		before := len(step.SparkleUpdates)
		if before == 0 {
			continue
		}
		var kept []state.SparkleUpdate
		for _, sp := range step.SparkleUpdates {
			if sp.HomebrewCask != cask {
				kept = append(kept, sp)
			}
		}
		step.SparkleUpdates = kept
		// A count left behind would be saved as an update with no name.
		step.PendingUpdates = max(0, step.PendingUpdates-(before-len(kept)))
		if len(kept) == 0 {
			var keptProbs []state.Problem
			for _, p := range step.Problems {
				if p.Severity == state.StatusWarn && strings.Contains(p.Message, "outside Brew/MAS") {
					continue
				}
				keptProbs = append(keptProbs, p)
			}
			step.Problems = keptProbs
			if len(keptProbs) == 0 && step.Status == state.StatusWarn {
				step.Status = state.StatusOK
			}
		}
	}
}

// promptState is the open dialog as it should be drawn in this session.
func (m ReportModel) promptState() confirmState {
	c := m.confirm
	c.checkNote = m.isDryRun()
	if !m.viewingLatest && m.rec != nil {
		c.olderRun = m.rec.Start.Format("2 Jan 15:04")
	}
	return c
}
