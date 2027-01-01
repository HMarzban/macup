package automate

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// CaskMeta supplies optional Homebrew catalog metadata to TxManager without importing internal/providers.
type CaskMeta struct {
	AppName        string
	AppNames       []string
	Version        string
	NeedsSudo      bool
	PureAppSafe    bool
	AutoUpdates    bool
	KnownBundleIDs []string
	QuitBundleIDs  []string
}

// BrewExecFunc invokes a brew subcommand and returns captured output, exit code, and timeout state.
type BrewExecFunc func(ctx context.Context, args []string, extraEnv []string) (output string, exitCode int, timedOut bool)

// TxManager is the single atomic transaction coordinator for all Homebrew package
// mutations (formula upgrades, cask upgrades, adoptions, migrations, and rollbacks).
type TxManager struct {
	Store         *state.Store
	Runner        runner.Runner
	AppSys        *MacAppSystem
	BrewPrefix    string
	BrewBin       string
	RetentionDays int
	DaemonState   *state.DaemonState // optional in-memory daemon state (mutated under mu)
	TrustTeamID   bool
	GreedyCasks   string // "none" | "auto-updates" | "all"
	LookupCask    func(token string) (CaskMeta, bool)
	ValidateCask  func(token, appPath string) error
	ValidateAdopt func(token, appPath string) error
	BrewExec      BrewExecFunc
	Now           func() time.Time

	// Optional test fault-injection seams (fall back to package-level statfsFn/renameFn).
	statfs func(string, *syscall.Statfs_t) error
	rename func(string, string) error

	mu         sync.Mutex
	rbMu       sync.Mutex // serializes brew unlink/link/pin and CoW rollback mutations
	rolledBack []string
}

// cloneForTick returns a fresh TxManager copying all config and hook fields
// (never copying sync.Mutex fields mu/rbMu or rolledBack), binding tick-scoped
// Store/DaemonState/Now, and filling zero Runner/BrewPrefix/BrewBin/RetentionDays/
// GreedyCasks defaults from deps/cfg without mutating the receiver.
func (tm *TxManager) cloneForTick(deps TickDeps, cfg *config.Config, ds *state.DaemonState, nowFn func() time.Time) *TxManager {
	clone := &TxManager{}
	if tm != nil {
		clone.Store = tm.Store
		clone.Runner = tm.Runner
		clone.AppSys = tm.AppSys
		clone.BrewPrefix = tm.BrewPrefix
		clone.BrewBin = tm.BrewBin
		clone.RetentionDays = tm.RetentionDays
		clone.TrustTeamID = tm.TrustTeamID
		clone.GreedyCasks = tm.GreedyCasks
		clone.LookupCask = tm.LookupCask
		clone.ValidateCask = tm.ValidateCask
		clone.ValidateAdopt = tm.ValidateAdopt
		clone.BrewExec = tm.BrewExec
		clone.Now = tm.Now
		clone.statfs = tm.statfs
		clone.rename = tm.rename
	}
	if deps.Store != nil {
		clone.Store = deps.Store
	}
	clone.DaemonState = ds
	if nowFn != nil {
		clone.Now = nowFn
	}
	if clone.Runner == nil {
		clone.Runner = deps.Runner
	}
	if clone.BrewPrefix == "" {
		clone.BrewPrefix = deps.BrewPrefix
	}
	if clone.BrewBin == "" {
		clone.BrewBin = deps.BrewBin
	}
	if cfg != nil {
		if clone.RetentionDays <= 0 {
			clone.RetentionDays = cfg.Schedule.RollbackRetentionDays
		}
		if strings.TrimSpace(clone.GreedyCasks) == "" {
			clone.GreedyCasks = cfg.GreedyCasks
		}
	}
	return clone
}

// FormulaTarget describes one formula scheduled for transactional upgrade.
type FormulaTarget struct {
	Name   string
	OldVer string
	NewVer string
	// Dependent marks a plan entry Homebrew listed only as a dependent: its dry
	// run does not expand that formula's own dependencies.
	Dependent bool
}

// FormulaUpgradeReq configures TxManager.UpgradeFormulae.
type FormulaUpgradeReq struct {
	Targets            []FormulaTarget
	Batch              bool
	KeepRollbackKegs   bool
	IsNetworkAborted   func() bool
	ExtraEnv           []string
	BrewExec           BrewExecFunc
	BatchBrewExec      BrewExecFunc // optional override for the batched multi-formula invocation
	QueryStillOutdated func(ctx context.Context) (map[string]bool, error)
	OnProgress         func(name, label string)
	OnLog              func(msg string)
	// Held names formulae that must not change (formula -> why). Targets whose
	// QueryPlan would change one are dropped instead of upgraded.
	Held      map[string]string
	QueryPlan FormulaPlanFunc
	// RequireRollback drops the upgrade when no rollback record can be saved.
	RequireRollback bool
}

// FormulaOutcome captures the verified outcome of one formula in UpgradeFormulae.
type FormulaOutcome struct {
	Name         string
	OldVer       string
	NewVer       string
	Upgraded     bool
	RolledBack   bool
	RollbackNote string
	ErrorTriage  BrewErrorTriage
	Err          error
	Extra        bool // changed by Homebrew as a dependency or dependent, not requested
	NoRecord     bool // upgraded, with no rollback record to undo it
}

// FormulaUpgradeResult aggregates all per-formula outcomes from UpgradeFormulae.
type FormulaUpgradeResult struct {
	Outcomes []FormulaOutcome
	Dropped  []DroppedTarget
}

// RollbackReq configures TxManager.Rollback.
type RollbackReq struct {
	Record         *state.RollbackRecord
	ForceIfRunning bool
	PinFormula     bool
	SnoozeCask     bool
	Out            io.Writer
}

// RollbackResult describes the outcome of TxManager.Rollback.
type RollbackResult struct {
	SnoozedCask bool
	Err         error
}

func (tm *TxManager) appSys() *MacAppSystem {
	if tm != nil && tm.AppSys != nil {
		return tm.AppSys
	}
	var r runner.Runner
	if tm != nil {
		r = tm.Runner
	}
	return DefaultMacAppSystem(r)
}

func (tm *TxManager) now() time.Time {
	if tm != nil && tm.Now != nil {
		return tm.Now()
	}
	return time.Now()
}

func (tm *TxManager) retentionDays() int {
	if tm != nil && tm.RetentionDays > 0 {
		return tm.RetentionDays
	}
	return 7
}

func (tm *TxManager) greedyFlag(override string) string {
	if override != "" {
		return override
	}
	mode := "auto-updates"
	if tm != nil && strings.TrimSpace(tm.GreedyCasks) != "" {
		mode = config.NormalizeGreedyCasks(tm.GreedyCasks)
	}
	switch mode {
	case "none":
		return ""
	case "all":
		return "--greedy"
	default:
		return "--greedy-auto-updates"
	}
}

func (tm *TxManager) execBrew(ctx context.Context, override BrewExecFunc, args, extraEnv []string, warn func(string)) (output string, exitCode int, timedOut bool) {
	if err := ctx.Err(); err != nil {
		return err.Error(), 130, false
	}
	// Even an interrupted mutation can change the installed inventory.
	if tm != nil && tm.Store != nil {
		if err := tm.Store.InvalidatePlan(); err != nil && warn != nil {
			warn("could not invalidate the cached Homebrew plan: " + err.Error())
		}
	}
	if override == nil && tm != nil {
		override = tm.BrewExec
	}
	if override != nil {
		output, exitCode, timedOut = override(ctx, args, extraEnv)
	} else {
		if tm == nil || tm.Runner == nil || tm.BrewBin == "" {
			return "Homebrew runner unavailable", 1, false
		}
		res := tm.Runner.Run(ctx, runner.CmdSpec{
			Name:    tm.BrewBin,
			Args:    args,
			Env:     append([]string{"SUDO_ASKPASS=/usr/bin/false"}, extraEnv...),
			Timeout: 180 * time.Second,
		})
		output, exitCode, timedOut = res.Output, res.ExitCode, res.TimedOut || res.Stalled
	}
	if timedOut {
		if exitCode == 0 {
			exitCode = 124
		}
		if strings.TrimSpace(output) == "" {
			output = "Homebrew command timed out"
		}
	}
	return output, exitCode, timedOut
}

func (tm *TxManager) recordStrike(key, badVer, reason string, immediate bool) state.QuarantineEntry {
	badVer = strings.TrimSpace(badVer)
	if badVer == "" {
		return state.QuarantineEntry{}
	}
	now := tm.now()
	if tm.DaemonState != nil {
		tm.mu.Lock()
		entry := tm.DaemonState.RecordStrike(key, badVer, reason, immediate, now)
		tm.mu.Unlock()
		// The tick saves its state at the end; a kill before that must not lose this.
		if tm.Store != nil && entry.Key != "" {
			_ = tm.Store.UpdateDaemonState(func(cur *state.DaemonState) {
				if cur.Quarantine == nil {
					cur.Quarantine = make(map[string]state.QuarantineEntry)
				}
				cur.Quarantine[entry.Key] = entry
			})
		}
		return entry
	}
	var entry state.QuarantineEntry
	if tm.Store != nil {
		_ = tm.Store.UpdateDaemonState(func(cur *state.DaemonState) {
			entry = cur.RecordStrike(key, badVer, reason, immediate, now)
		})
	}
	return entry
}

func (tm *TxManager) clearQuarantine(key string) {
	if tm.DaemonState != nil {
		tm.mu.Lock()
		tm.DaemonState.ClearQuarantine(key)
		tm.mu.Unlock()
		return
	}
	if tm.Store != nil {
		_ = tm.Store.UpdateDaemonState(func(cur *state.DaemonState) {
			cur.ClearQuarantine(key)
		})
	}
}

func (tm *TxManager) evictStaged(tokens ...string) {
	if tm.DaemonState != nil {
		tm.mu.Lock()
		for _, tok := range tokens {
			if tok != "" {
				delete(tm.DaemonState.StagedCasks, tok)
			}
		}
		tm.mu.Unlock()
		return
	}
	if tm.Store != nil {
		_ = tm.Store.UpdateDaemonState(func(ds *state.DaemonState) {
			for _, tok := range tokens {
				if tok != "" {
					delete(ds.StagedCasks, tok)
				}
			}
		})
	}
}

func (tm *TxManager) recordRolledBack(name string) {
	if name == "" {
		return
	}
	tm.mu.Lock()
	tm.rolledBack = append(tm.rolledBack, name)
	tm.mu.Unlock()
}

// RolledBack returns a copy of all package names automatically rolled back by this TxManager.
func (tm *TxManager) RolledBack() []string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return append([]string(nil), tm.rolledBack...)
}

func (tm *TxManager) cleanupRollbackRecord(rec *state.RollbackRecord) {
	if rec == nil || tm.Store == nil {
		return
	}
	if rec.BackupPath != "" && isPathInsideDir(rec.BackupPath, tm.Store.RollbacksDir()) {
		_ = os.RemoveAll(rec.BackupPath)
	}
	_ = os.Remove(tm.Store.RollbackPath(rec.ID))
}

// restoreCask runs automatic recovery independently of the interrupted operation.
// A failed swap must keep the snapshot available for a later manual retry.
func (tm *TxManager) restoreCask(ctx context.Context, rec *state.RollbackRecord) error {
	tm.rbMu.Lock()
	defer tm.rbMu.Unlock()
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()
	// Only automatic recovery knows the identity of the replacement just
	// installed. A bundle ID change is itself a reason to restore the backup.
	target := filepath.Join(rec.AppDir, rec.AppName)
	if !protectedUserPath(rec.AppDir) && isRealAppBundleDir(target, tm.appSys().home()) {
		rec.BundleIDAfter = InspectAppSignature(rbCtx, nil, target).BundleID
	}
	err := RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, rec.AppDir, rec, true)
	if err != nil {
		if rec.Status != "failed" {
			rec.Status = "failed"
			rec.Error = err.Error()
		}
		// An app and cask already gone now were not removed by the user.
		rec.OwnRemoval = rec.OwnRemoval || CaskUninstalled(tm.BrewPrefix, rec)
		_ = tm.Store.SaveRollback(rec)
	}
	return err
}

func (tm *TxManager) withTempHooks(fn func()) {
	if tm.statfs == nil && tm.rename == nil {
		fn()
		return
	}
	tm.rbMu.Lock()
	origStatfs, origRename := statfsFn, renameFn
	if tm.statfs != nil {
		statfsFn = tm.statfs
	}
	if tm.rename != nil {
		renameFn = tm.rename
	}
	defer func() {
		statfsFn, renameFn = origStatfs, origRename
		tm.rbMu.Unlock()
	}()
	fn()
}

func isTransientBrewFailure(ctx context.Context, output string, timedOut bool, isNetAborted func() bool) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	if isNetAborted != nil && isNetAborted() {
		return true
	}
	return state.IsSudoRefusal(output) || state.IsTransientError(output, timedOut)
}

// Capture the link and the rack separately. Version detection alone falls back
// to a Cellar directory when Homebrew removes opt midway through an upgrade.
type formulaIntent struct {
	record *state.RollbackRecord
	opt    string
	kegs   map[string]bool
}

func (tm *TxManager) formulaInstallation(name string) (string, map[string]bool) {
	opt, err := os.Readlink(filepath.Join(tm.BrewPrefix, "opt", name))
	if err != nil && !os.IsNotExist(err) {
		return "", nil
	}
	entries, err := os.ReadDir(filepath.Join(tm.BrewPrefix, "Cellar", name))
	if err != nil {
		return opt, nil
	}
	kegs := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.IsDir() && isSafePathComponent(e.Name()) && !strings.HasPrefix(e.Name(), ".") {
			kegs[e.Name()] = true
		}
	}
	return opt, kegs
}

// Keep the previous keg recoverable unless the original installation is intact.
func (tm *TxManager) settleFailedFormula(intent formulaIntent, reason string) error {
	rec := intent.record
	if rec == nil {
		return nil
	}
	token := RollbackFormulaToken(rec.Name)
	if token == "" {
		token = BrewShortToken(rec.Name)
	}
	opt, kegs := tm.formulaInstallation(token)
	if kegs[rec.OldVer] && maps.Equal(kegs, intent.kegs) && opt == intent.opt && rec.WasLinked == isFormulaLinked(tm.BrewPrefix, token) {
		tm.cleanupRollbackRecord(rec)
		return nil
	}
	// Homebrew may stage a revision different from the catalog before relinking.
	if current := filepath.Base(opt); current != rec.OldVer && kegs[current] {
		rec.NewVer = current
	} else if intent.kegs != nil {
		var added string
		for ver := range kegs {
			if !intent.kegs[ver] {
				if added != "" {
					added = "" // Multiple new kegs: do not guess.
					break
				}
				added = ver
			}
		}
		if added != "" {
			rec.NewVer = added
		}
	}
	rec.Status, rec.Error = "failed", reason
	return tm.Store.SaveRollback(rec)
}

func brewInterruption(ctx context.Context, exitCode int, timedOut bool) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case timedOut:
		return context.DeadlineExceeded
	case exitCode == 130 || exitCode < 0: // exec.ExitError reports -1 for a process killed by a signal.
		return context.Canceled
	default:
		return nil
	}
}

// UpgradeFormulae upgrades one or more Homebrew formulae with Cellar intent capture,
// Ctrl+C-safe verification, serialized 4-worker VerifyFormula + WithoutCancel offline
// rollback, and transient-aware quarantine strike management.
func (tm *TxManager) UpgradeFormulae(ctx context.Context, req FormulaUpgradeReq) FormulaUpgradeResult {
	var result FormulaUpgradeResult
	if len(req.Targets) == 0 {
		return result
	}
	if ctx == nil {
		ctx = context.Background()
	}

	env := append([]string(nil), req.ExtraEnv...)
	if req.KeepRollbackKegs || tm.RetentionDays > 0 {
		env = appendEnvIfMissing(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	targets, extras, dropped := planFormulae(ctx, req)
	result.Dropped = dropped
	if len(targets) == 0 {
		return result
	}
	// Record every formula before the first change: Homebrew may upgrade a later
	// target, or an unnamed package, while upgrading an earlier one.
	intents := make(map[string]formulaIntent, len(targets)+len(extras))
	if ctx.Err() == nil {
		unrecorded := make(map[string]error)
		for _, t := range append(append([]FormulaTarget(nil), targets...), extras...) {
			intent, err := tm.captureFormulaUpgradeIntent(t, req.OnLog)
			intents[t.Name] = intent
			if err != nil {
				unrecorded[t.Name] = err
			}
		}
		if req.RequireRollback && len(unrecorded) > 0 {
			var refused []DroppedTarget
			targets, extras, refused = tm.dropUnrecorded(ctx, req, targets, extras, intents, unrecorded)
			result.Dropped = append(result.Dropped, refused...)
			if len(targets) == 0 {
				return result
			}
		}
	}
	finish := func(outcomes []FormulaOutcome) FormulaUpgradeResult {
		result.Outcomes = append(outcomes, tm.verifyExtraFormulae(ctx, extras, intents)...)
		return result
	}

	if !req.Batch || len(targets) <= 1 || ctx.Err() != nil {
		var outcomes []FormulaOutcome
		for _, t := range targets {
			outcomes = append(outcomes, tm.upgradeSingleFormula(ctx, req, env, t, "Upgrading", intents[t.Name]))
		}
		return finish(outcomes)
	}

	// Batched formula upgrade: run a single brew upgrade, verify concurrently.
	names := targetNames(targets)
	if req.OnProgress != nil {
		req.OnProgress(fmt.Sprintf("%d formulae (batched)", len(names)), "Upgrading formulae")
	}
	batchExec := req.BatchBrewExec
	if batchExec == nil {
		batchExec = req.BrewExec
	}
	if ctx.Err() != nil {
		return finish(tm.unverifiedFormulaBatch(targets, intents, ctx.Err()).Outcomes)
	}
	_, exitCode, timedOut := tm.execBrew(ctx, batchExec, append([]string{"upgrade", "--formula", "--"}, names...), env, req.OnLog)
	if err := brewInterruption(ctx, exitCode, timedOut); err != nil {
		return finish(tm.unverifiedFormulaBatch(targets, intents, err).Outcomes)
	}
	if exitCode == 0 {
		return finish(tm.verifyFormulaBatch(ctx, targets, intents))
	}

	// Retry only formulae confirmed to be outstanding. An unavailable inventory
	// says nothing about which packages Homebrew already changed.
	if req.QueryStillOutdated == nil {
		return finish(tm.unverifiedFormulaBatch(targets, intents, fmt.Errorf("Homebrew inventory unavailable")).Outcomes)
	}
	stillOut, err := req.QueryStillOutdated(ctx)
	if ctx.Err() != nil {
		return finish(tm.unverifiedFormulaBatch(targets, intents, ctx.Err()).Outcomes)
	}
	if err != nil || stillOut == nil {
		return finish(tm.unverifiedFormulaBatch(targets, intents, fmt.Errorf("Homebrew inventory unavailable")).Outcomes)
	}
	var upgradedBatch, retryBatch []FormulaTarget
	for _, t := range targets {
		if stillOut[t.Name] || stillOut[BrewShortToken(t.Name)] {
			retryBatch = append(retryBatch, t)
		} else {
			upgradedBatch = append(upgradedBatch, t)
		}
	}
	outcomes := tm.verifyFormulaBatch(ctx, upgradedBatch, intents)
	for _, t := range retryBatch {
		outcomes = append(outcomes, tm.upgradeSingleFormula(ctx, req, env, t, "Retrying formula", intents[t.Name]))
	}
	return finish(outcomes)
}

func (tm *TxManager) unverifiedFormulaOutcome(t FormulaTarget, intent formulaIntent, cause error) FormulaOutcome {
	summary := state.UnverifiedUpgradePrefix + t.Name
	if err := tm.settleFailedFormula(intent, summary); err != nil {
		summary += "; could not save the recovery record"
	}
	return FormulaOutcome{
		Name: t.Name, OldVer: t.OldVer, NewVer: t.NewVer,
		ErrorTriage: BrewErrorTriage{Summary: summary, FixHint: "macup check"},
		Err:         fmt.Errorf("%s: %w", summary, cause),
	}
}

func (tm *TxManager) unverifiedFormulaBatch(targets []FormulaTarget, intents map[string]formulaIntent, cause error) FormulaUpgradeResult {
	var result FormulaUpgradeResult
	for _, t := range targets {
		result.Outcomes = append(result.Outcomes, tm.unverifiedFormulaOutcome(t, intents[t.Name], cause))
	}
	return result
}

// dropUnrecorded removes the targets that have no rollback record, then plans the
// rest with those held so Homebrew cannot move one as a dependency. A missing
// record for a package Homebrew would change on the side drops every target.
func (tm *TxManager) dropUnrecorded(ctx context.Context, req FormulaUpgradeReq, targets, extras []FormulaTarget, intents map[string]formulaIntent, unrecorded map[string]error) (keep, keepExtras []FormulaTarget, dropped []DroppedTarget) {
	var extraErr error
	for _, t := range extras {
		if err := unrecorded[t.Name]; err != nil {
			extraErr = fmt.Errorf("%s: %w", t.Name, err)
		}
	}
	for _, t := range targets {
		err := unrecorded[t.Name]
		if err == nil {
			err = extraErr
		}
		if err == nil {
			keep = append(keep, t)
			continue
		}
		dropped = append(dropped, DroppedTarget{FormulaTarget: t, Reason: "could not save a rollback record: " + err.Error()})
	}
	if len(keep) > 0 {
		held := make(map[string]string, len(req.Held)+len(dropped))
		maps.Copy(held, req.Held)
		for _, d := range dropped {
			held[d.Name] = "no rollback record"
		}
		req.Targets, req.Held = keep, held
		var blocked []DroppedTarget
		keep, keepExtras, blocked = planFormulae(ctx, req)
		dropped = append(dropped, blocked...)
	}
	stay := make(map[string]bool, len(keep)+len(keepExtras))
	for _, t := range append(append([]FormulaTarget(nil), keep...), keepExtras...) {
		stay[t.Name] = true
	}
	for name, intent := range intents {
		if !stay[name] {
			tm.cleanupRollbackRecord(intent.record)
		}
	}
	return keep, keepExtras, dropped
}

func (tm *TxManager) captureFormulaUpgradeIntent(t FormulaTarget, onLog func(string)) (formulaIntent, error) {
	if tm.Store == nil || tm.BrewPrefix == "" {
		return formulaIntent{}, nil
	}
	token := RollbackFormulaToken(t.Name)
	if token == "" {
		return formulaIntent{}, nil
	}
	rec, err := CaptureFormulaIntent(tm.Store, tm.BrewPrefix, t.Name, t.NewVer, tm.retentionDays(), tm.now())
	if err != nil {
		if onLog != nil {
			onLog(fmt.Sprintf("   no rollback record for %s, so it cannot be rolled back: %v", t.Name, err))
		}
		return formulaIntent{}, err
	}
	opt, kegs := tm.formulaInstallation(token)
	return formulaIntent{record: rec, opt: opt, kegs: kegs}, nil
}

func (tm *TxManager) verifyUpgradedFormula(ctx context.Context, t FormulaTarget, intent formulaIntent) FormulaOutcome {
	rec := intent.record
	out := FormulaOutcome{Name: t.Name, OldVer: t.OldVer, NewVer: t.NewVer}
	// Cancellation cannot establish a package health failure.
	if ctx.Err() != nil {
		return tm.unverifiedFormulaOutcome(t, intent, ctx.Err())
	}
	short := BrewShortToken(t.Name)
	actualVer := DetectCurrentFormulaVersion(tm.BrewPrefix, short)
	oldVer := t.OldVer
	if rec != nil {
		oldVer = rec.OldVer
	}
	if oldVer != "" && actualVer == oldVer && actualVer != t.NewVer {
		return tm.unverifiedFormulaOutcome(t, intent, fmt.Errorf("previous version still selected"))
	}
	if actualVer == "" {
		actualVer = t.NewVer
	}
	if rec != nil && isSafePathComponent(actualVer) {
		rec.NewVer = actualVer
	}
	if tm.Store != nil && tm.Runner != nil && tm.BrewPrefix != "" {
		v := VerifyFormula(ctx, tm.Runner, tm.BrewPrefix, tm.BrewBin, short, actualVer)
		if ctx.Err() != nil {
			return tm.unverifiedFormulaOutcome(t, intent, ctx.Err())
		}
		if v.HardFailure {
			var rbErr error
			if rec != nil {
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
				tm.rbMu.Lock()
				// No pin: it would also block the release that fixes this one.
				rbErr = RollbackFormula(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, tm.BrewBin, rec, false)
				tm.rbMu.Unlock()
				rbCancel()
				if rbErr != nil {
					rec.Status = "failed"
					rec.Error = v.FailureReason + state.RestoreFailedInfix + rbErr.Error()
				} else if rec.Error != "" {
					rec.Error = v.FailureReason + " — " + rec.Error
				} else {
					rec.Error = v.FailureReason
				}
				_ = tm.Store.SaveRollback(rec)
			}
			badVer := strings.TrimSpace(t.NewVer)
			if badVer == "" {
				badVer = strings.TrimSpace(actualVer)
			}
			tm.recordStrike(state.RuleKey("formula", t.Name), badVer, v.FailureReason, true)
			if rec == nil {
				out.RollbackNote = fmt.Sprintf("%s (no prior keg available for auto-rollback)", v.FailureReason)
			} else if rbErr != nil {
				out.RollbackNote = fmt.Sprintf("%s (auto-rollback failed: %v — manual restore required)", v.FailureReason, rbErr)
			} else {
				tm.recordRolledBack(t.Name)
				out.RolledBack = true
				out.RollbackNote = fmt.Sprintf("%s — rolled back to %s; %s is quarantined and a newer release will be tried", rec.Error, rec.OldVer, badVer)
			}
			out.Err = fmt.Errorf("%s", out.RollbackNote)
			return out
		}
	}
	if rec != nil {
		if err := MarkRollbackActive(tm.Store, rec); err != nil {
			return tm.unverifiedFormulaOutcome(t, intent, err)
		}
	}
	tm.clearQuarantine(state.RuleKey("formula", t.Name))
	out.Upgraded = true
	out.NoRecord = rec == nil
	return out
}

func (tm *TxManager) upgradeSingleFormula(ctx context.Context, req FormulaUpgradeReq, env []string, t FormulaTarget, label string, intent formulaIntent) FormulaOutcome {
	if ctx.Err() != nil {
		return tm.unverifiedFormulaOutcome(t, intent, ctx.Err())
	}
	if req.OnProgress != nil {
		req.OnProgress(t.Name, label)
	}
	output, exitCode, timedOut := tm.execBrew(ctx, req.BrewExec, []string{"upgrade", "--formula", "--", t.Name}, env, req.OnLog)
	if err := brewInterruption(ctx, exitCode, timedOut); err != nil {
		return tm.unverifiedFormulaOutcome(t, intent, err)
	}
	if exitCode == 0 {
		return tm.verifyUpgradedFormula(ctx, t, intent)
	}
	if !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
		tm.recordStrike(state.RuleKey("formula", t.Name), t.NewVer, "upgrade failed", false)
	}
	tri := ClassifyBrewError(t.Name, "formula", output, exitCode)
	if err := tm.settleFailedFormula(intent, tri.Summary); err != nil {
		tri.Summary += "; could not save the recovery record"
	}
	return FormulaOutcome{
		Name:        t.Name,
		OldVer:      t.OldVer,
		NewVer:      t.NewVer,
		ErrorTriage: tri,
		Err:         fmt.Errorf("%s", tri.Summary),
	}
}

func (tm *TxManager) verifyFormulaBatch(ctx context.Context, batch []FormulaTarget, intents map[string]formulaIntent) []FormulaOutcome {
	if len(batch) == 0 {
		return nil
	}
	outcomes := make([]FormulaOutcome, len(batch))
	ch := make(chan int, len(batch))
	for i := range batch {
		ch <- i
	}
	close(ch)
	var wg sync.WaitGroup
	for range min(len(batch), 4) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range ch {
				t := batch[idx]
				outcomes[idx] = tm.verifyUpgradedFormula(ctx, t, intents[t.Name])
			}
		}()
	}
	wg.Wait()
	return outcomes
}

// Rollback performs a Ctrl+C-safe (WithoutCancel 3m timeout) offline formula or cask rollback,
// invalidates plan.json, optionally records an IgnoreVersion snooze for casks, and updates pending.json.
func (tm *TxManager) Rollback(ctx context.Context, req RollbackReq) RollbackResult {
	var res RollbackResult
	if req.Record == nil || tm.Store == nil {
		res.Err = fmt.Errorf("invalid rollback record")
		return res
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer rbCancel()

	// A version that never got installed must not be skipped later.
	snooze := req.SnoozeCask && req.Record.Kind == "cask" && strings.TrimSpace(req.Record.NewVer) != ""
	if snooze {
		installed := bundleVersions(filepath.Join(req.Record.AppDir, req.Record.AppName))
		snooze = installed == "" || installed != bundleVersions(filepath.Join(req.Record.BackupPath, req.Record.AppName))
	}

	finish := func(error) {}
	if req.Record.Kind == "cask" {
		if version, newer := updatedSince(req.Record); newer {
			if !req.ForceIfRunning {
				res.Err = caskMovedOn(req.Record, version)
				return res
			}
			var err error
			if finish, err = tm.keepDisplacedCask(rbCtx, req.Record, version); err != nil {
				res.Err = err
				return res
			}
		}
	}

	var err error
	tm.rbMu.Lock()
	if req.Record.Kind == "cask" {
		err = RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, req.Record.AppDir, req.Record, req.ForceIfRunning)
	} else {
		err = RollbackFormula(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, tm.BrewBin, req.Record, req.PinFormula)
	}
	tm.rbMu.Unlock()
	finish(err)
	if err != nil {
		res.Err = err
		return res
	}

	if req.Record.Kind == "cask" {
		_ = tm.Store.InvalidatePlan()
	}
	var rules *state.RuleSet
	if snooze {
		if rs, rerr := tm.Store.LoadRules(); rerr == nil {
			rs.SetSnooze(state.SnoozeRule{
				Key:           state.RuleKey("cask", req.Record.Name),
				IgnoreVersion: strings.TrimSpace(req.Record.NewVer),
				CreatedAt:     tm.now(),
			})
			if tm.Store.SaveRules(rs) == nil {
				res.SnoozedCask = true
				rules = rs
			}
		}
	}
	_ = RecordRollbackPending(tm.Store, rules, fmt.Sprintf("%s restored to %s", req.Record.Name, req.Record.OldVer), tm.now())
	return res
}

func appendEnvIfMissing(env []string, kv string) []string {
	k, _, ok := strings.Cut(kv, "=")
	if !ok {
		return env
	}
	prefix := k + "="
	for _, existing := range env {
		if strings.HasPrefix(existing, prefix) {
			return env
		}
	}
	return append(env, kv)
}
