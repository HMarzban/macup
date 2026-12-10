package automate

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/plist"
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

// FormulaTarget describes one formula scheduled for transactional upgrade.
type FormulaTarget struct {
	Name   string
	OldVer string
	NewVer string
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
}

// FormulaUpgradeResult aggregates all per-formula outcomes from UpgradeFormulae.
type FormulaUpgradeResult struct {
	Outcomes []FormulaOutcome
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

func (tm *TxManager) execBrew(ctx context.Context, override BrewExecFunc, args, extraEnv []string) (string, int, bool) {
	if override != nil {
		return override(ctx, args, extraEnv)
	}
	if tm != nil && tm.BrewExec != nil {
		return tm.BrewExec(ctx, args, extraEnv)
	}
	if tm == nil || tm.Runner == nil || tm.BrewBin == "" {
		return "Homebrew runner unavailable", 1, false
	}
	env := append([]string{"SUDO_ASKPASS=/usr/bin/false"}, extraEnv...)
	res := tm.Runner.Run(ctx, runner.CmdSpec{
		Name:    tm.BrewBin,
		Args:    args,
		Env:     env,
		Timeout: 180 * time.Second,
	})
	return res.Output, res.ExitCode, res.TimedOut
}

func (tm *TxManager) recordStrike(key, badVer, reason string, immediate bool) state.QuarantineEntry {
	now := tm.now()
	if tm.DaemonState != nil {
		tm.mu.Lock()
		entry := tm.DaemonState.RecordStrike(key, badVer, reason, immediate, now)
		tm.mu.Unlock()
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

// IsAppBundleIntact verifies that appPath is a real non-symlink .app directory with a valid
// Contents/Info.plist and (when declared) an existing regular CFBundleExecutable binary.
func IsAppBundleIntact(appPath string) bool {
	if strings.TrimSpace(appPath) == "" {
		return false
	}
	info, err := os.Lstat(appPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	dict, ok := plist.ParseFile(plistPath, "CFBundleExecutable", "CFBundleIdentifier", "CFBundleShortVersionString")
	if !ok {
		return false
	}
	if execName := strings.TrimSpace(plist.String(dict, "CFBundleExecutable")); execName != "" {
		if !isSafePathComponent(execName) {
			return false
		}
		binInfo, berr := os.Stat(filepath.Join(appPath, "Contents", "MacOS", execName))
		if berr != nil || !binInfo.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func isTransientBrewFailure(ctx context.Context, output string, timedOut bool, isNetAborted func() bool) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	if isNetAborted != nil && isNetAborted() {
		return true
	}
	return state.IsTransientError(output, timedOut)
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

	captureIntent := func(t FormulaTarget) *state.RollbackRecord {
		if tm.Store == nil || tm.BrewPrefix == "" {
			return nil
		}
		short := BrewShortToken(t.Name)
		if short == "" {
			return nil
		}
		rec, err := CaptureFormulaIntent(tm.Store, tm.BrewPrefix, short, t.NewVer, tm.retentionDays(), tm.now())
		if err != nil {
			if req.OnLog != nil {
				req.OnLog(fmt.Sprintf("   pre-upgrade intent warning for %s: %v", t.Name, err))
			}
			return nil
		}
		return rec
	}

	verifyOne := func(t FormulaTarget, rec *state.RollbackRecord) FormulaOutcome {
		out := FormulaOutcome{Name: t.Name, OldVer: t.OldVer, NewVer: t.NewVer}
		// P0-2 Ctrl+C safety: never run VerifyFormula on a canceled context (0 strikes).
		if ctx.Err() != nil {
			out.Err = ctx.Err()
			return out
		}
		short := BrewShortToken(t.Name)
		actualVer := DetectCurrentFormulaVersion(tm.BrewPrefix, short)
		if actualVer == "" {
			actualVer = t.NewVer
		}
		if rec != nil && actualVer != "" {
			rec.NewVer = actualVer
		}
		if tm.Store != nil && tm.Runner != nil && tm.BrewPrefix != "" {
			v := VerifyFormula(ctx, tm.Runner, tm.BrewPrefix, tm.BrewBin, short, actualVer)
			if ctx.Err() != nil {
				out.Err = ctx.Err()
				return out
			}
			if v.HardFailure {
				var rbErr error
				if rec != nil {
					rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
					tm.rbMu.Lock()
					rbErr = RollbackFormula(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, tm.BrewBin, rec, true)
					tm.rbMu.Unlock()
					rbCancel()
					if rbErr != nil {
						rec.Status = "failed"
						rec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
					} else {
						rec.Error = v.FailureReason
					}
					_ = tm.Store.SaveRollback(rec)
				}
				tm.recordStrike(state.RuleKey("formula", t.Name), t.NewVer, v.FailureReason, true)
				if rec == nil {
					out.RollbackNote = fmt.Sprintf("%s (no prior keg available for auto-rollback)", v.FailureReason)
				} else if rbErr != nil {
					out.RollbackNote = fmt.Sprintf("%s (auto-rollback failed: %v — manual restore required)", v.FailureReason, rbErr)
				} else {
					tm.recordRolledBack(t.Name)
					out.RolledBack = true
					out.RollbackNote = v.FailureReason + " — rolled back to " + rec.OldVer
				}
				out.Err = fmt.Errorf("%s", out.RollbackNote)
				return out
			}
			if rec != nil {
				_ = MarkRollbackActive(tm.Store, rec)
			}
		} else if rec != nil {
			_ = MarkRollbackActive(tm.Store, rec)
		}
		tm.clearQuarantine(state.RuleKey("formula", t.Name))
		out.Upgraded = true
		return out
	}

	upgradeSingle := func(t FormulaTarget, label string, preRec *state.RollbackRecord) FormulaOutcome {
		if req.OnProgress != nil {
			req.OnProgress(t.Name, label)
		}
		rec := preRec
		if rec == nil {
			rec = captureIntent(t)
		}
		output, exitCode, timedOut := tm.execBrew(ctx, req.BrewExec, []string{"upgrade", "--formula", "--", t.Name}, env)
		if exitCode == 0 {
			return verifyOne(t, rec)
		}
		tm.cleanupRollbackRecord(rec)
		if !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
			tm.recordStrike(state.RuleKey("formula", t.Name), t.NewVer, "upgrade failed", false)
		}
		tri := ClassifyBrewError(t.Name, "formula", output, exitCode)
		return FormulaOutcome{
			Name:        t.Name,
			OldVer:      t.OldVer,
			NewVer:      t.NewVer,
			ErrorTriage: tri,
			Err:         fmt.Errorf("%s", tri.Summary),
		}
	}

	if !req.Batch || len(req.Targets) <= 1 {
		for _, t := range req.Targets {
			if ctx.Err() != nil {
				break
			}
			result.Outcomes = append(result.Outcomes, upgradeSingle(t, "Upgrading", nil))
		}
		tm.invalidatePlanIfAnyUpgraded(result.Outcomes)
		return result
	}

	// Batched formula upgrade: capture intents pre-batch, run single brew upgrade, verify concurrently.
	intents := make(map[string]*state.RollbackRecord, len(req.Targets))
	names := make([]string, 0, len(req.Targets))
	for _, t := range req.Targets {
		names = append(names, t.Name)
		if rec := captureIntent(t); rec != nil {
			intents[t.Name] = rec
		}
	}
	if req.OnProgress != nil {
		req.OnProgress(fmt.Sprintf("%d formulae (batched)", len(names)), "Upgrading formulae")
	}
	batchExec := req.BatchBrewExec
	if batchExec == nil {
		batchExec = req.BrewExec
	}
	_, exitCode, _ := tm.execBrew(ctx, batchExec, append([]string{"upgrade", "--formula", "--"}, names...), env)

	verifyBatch := func(batch []FormulaTarget) []FormulaOutcome {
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
					outcomes[idx] = verifyOne(t, intents[t.Name])
				}
			}()
		}
		wg.Wait()
		return outcomes
	}

	if exitCode == 0 {
		result.Outcomes = verifyBatch(req.Targets)
		tm.invalidatePlanIfAnyUpgraded(result.Outcomes)
		return result
	}

	// Partial failure: partition upgraded vs still-outdated and retry remaining individually.
	stillOut := make(map[string]bool)
	if req.QueryStillOutdated != nil {
		if m, err := req.QueryStillOutdated(ctx); err == nil {
			stillOut = m
		} else {
			for _, t := range req.Targets {
				stillOut[t.Name] = true
			}
		}
	} else {
		for _, t := range req.Targets {
			stillOut[t.Name] = true
		}
	}
	var upgradedBatch, retryBatch []FormulaTarget
	for _, t := range req.Targets {
		if !stillOut[t.Name] {
			upgradedBatch = append(upgradedBatch, t)
		} else {
			retryBatch = append(retryBatch, t)
		}
	}
	result.Outcomes = append(result.Outcomes, verifyBatch(upgradedBatch)...)
	for _, t := range retryBatch {
		if ctx.Err() != nil {
			tm.cleanupRollbackRecord(intents[t.Name])
			continue
		}
		result.Outcomes = append(result.Outcomes, upgradeSingle(t, "Retrying formula", intents[t.Name]))
	}
	tm.invalidatePlanIfAnyUpgraded(result.Outcomes)
	return result
}

func (tm *TxManager) invalidatePlanIfAnyUpgraded(outcomes []FormulaOutcome) {
	if tm.Store == nil {
		return
	}
	for _, o := range outcomes {
		if o.Upgraded {
			_ = tm.Store.InvalidatePlan()
			return
		}
	}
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

	var err error
	tm.rbMu.Lock()
	if req.Record.Kind == "cask" {
		err = RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, req.Record.AppDir, req.Record, req.ForceIfRunning)
	} else {
		err = RollbackFormula(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, tm.BrewBin, req.Record, req.PinFormula)
	}
	tm.rbMu.Unlock()
	if err != nil {
		res.Err = err
		return res
	}

	_ = tm.Store.InvalidatePlan()
	var rules *state.RuleSet
	if req.SnoozeCask && req.Record.Kind == "cask" && strings.TrimSpace(req.Record.NewVer) != "" {
		rs, rerr := tm.Store.LoadRules()
		if rerr != nil || rs == nil {
			rs = state.NewRuleSet()
		}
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
