package automate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// TickPrefetchResult holds the outcome of the DAG-bridged prefetch pass.
type TickPrefetchResult struct {
	Pending *state.PendingStatus
	Plan    *state.PrefetchPlan
}

// TickSmartApplyResult holds the outcome of the DAG-bridged smart-apply pass.
type TickSmartApplyResult struct {
	Record        *state.RunRecord
	Pending       *state.PendingStatus // nil if the scan could not run
	RolledBack    []string
	DeferredCasks []state.DeferredCask
	NetworkAbort  bool
	CaptivePortal bool
}

// TickDeps wires real state/runtime dependencies, 2 DAG-bridge callbacks (RunPrefetch &
// RunSmartApply), and optional nil-defaulted test hooks into RunTick.
type TickDeps struct {
	Config      *config.Config
	Store       *state.Store
	Tx          *TxManager // optional; if nil, staged apply constructs a TxManager from Runner/Brew*
	Runner      runner.Runner
	Notifier    NotifierConfig
	Log         io.Writer // defaults to io.Discard
	Mode        string    // normalized schedule mode (defaults to Config.Schedule.Mode)
	Force       bool
	BrewPrefix  string
	BrewBin     string
	AcquireLock bool

	// Optional hooks for proxy adoption, staged-cask policy re-verification, and CoW eligibility.
	ApplyProxyEnv  func(proxyEnv []string)
	ValidateStaged func(ctx context.Context, sc state.StagedCask, rules *state.RuleSet, ds *state.DaemonState, now time.Time) (ok bool, reason string)
	IsCoWEligible  func(tok, appName string) (ok bool, reason string)

	// 2 DAG-bridge callbacks connecting automate -> providers/engine without import cycles.
	RunPrefetch   func(ctx context.Context, rules *state.RuleSet) TickPrefetchResult
	RunSmartApply func(ctx context.Context, rules *state.RuleSet, ds *state.DaemonState, guard GuardResult, evictedThisTick map[string]bool, now time.Time) TickSmartApplyResult

	// BeforeApply runs once, ahead of the first change a tick makes (the pre_run
	// hook). An error blocks every change for this tick.
	BeforeApply func(ctx context.Context) error

	// Nil-defaulted test hooks.
	Now        func() time.Time
	EvalGuards func(ctx context.Context, r runner.Runner, sc config.ScheduleConfig) GuardResult
	SendNotify func(ctx context.Context, r runner.Runner, n Notification, cfg NotifierConfig) (bool, error)
}

// TickResult summarizes what one autonomous daemon fast-tick executed.
type TickResult struct {
	SkippedReason  string
	RanPrefetch    bool
	RanSmartApply  bool
	NetworkAborted bool
	StagedApplied  []state.Change
	RolledBack     []string
	// StagedRolledBack is the part of RolledBack that came from staged app updates.
	StagedRolledBack []string
	EvictedStaged    []string
	RanHygiene       bool
	Notified         bool
	BlockedBy        error // BeforeApply's error, when it stopped this tick's changes
	ExitCode         int
}

type tickExec struct {
	deps                TickDeps
	cfg                 *config.Config
	logW                io.Writer
	nowFn               func() time.Time
	now                 time.Time
	daemonMode          string
	ds                  *state.DaemonState
	rules               *state.RuleSet
	guard               GuardResult
	res                 *TickResult
	stagedFailedNoEvict bool
	askedToApply        bool
}

// mayApply asks BeforeApply before the first change. A refusal backs off, so a
// broken hook is not run again on every tick.
func (te *tickExec) mayApply(ctx context.Context) bool {
	if te.askedToApply {
		return te.res.BlockedBy == nil
	}
	te.askedToApply = true
	if te.deps.BeforeApply == nil {
		return true
	}
	err := te.deps.BeforeApply(ctx)
	if err == nil {
		return true
	}
	te.res.BlockedBy, te.res.ExitCode = err, 1
	delay := te.ds.RecordBackoff(te.nowFn(), "pre_run hook failed", false)
	_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: pre_run hook failed, nothing was changed (backoff %s)\n", te.nowFn().Format(time.RFC3339), delay)
	return false
}

// RunTick executes one complete autonomous daemon fast-tick:
// fast no-op check -> proxy/guard evaluation -> staged cask hysteresis apply (tracking
// evictedThisTick to prevent same-tick re-staging) -> scan/smart-apply pass -> hygiene
// & scan-tick rollback pruning -> unified pending.json sync & notifications -> state save.
func RunTick(ctx context.Context, deps TickDeps) TickResult {
	var res TickResult
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return TickResult{SkippedReason: "cancelled", ExitCode: 1}
	}
	logW := deps.Log
	if logW == nil {
		logW = io.Discard
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	cfg := deps.Config
	if cfg == nil {
		cfg = config.Default()
	}
	mode := deps.Mode
	if strings.TrimSpace(mode) == "" {
		mode = cfg.Schedule.Mode
	}
	daemonMode := cfg.Team.EffectiveMode(mode)

	if cfg.LogDir != "" {
		_, _ = RotateDaemonLog(filepath.Join(cfg.LogDir, "daemon.log"), DefaultDaemonLogMaxBytes)
	}
	// Force bypasses cadence and guards, but cannot enable a disabled schedule.
	if daemonMode == "off" {
		res.SkippedReason = "mode is off"
		return res
	}
	if deps.Store == nil {
		res.SkippedReason = "missing store"
		res.ExitCode = 1
		return res
	}

	if deps.AcquireLock {
		lock, err := deps.Store.AcquireLock()
		if err != nil {
			_, _ = fmt.Fprintf(logW, "[%s] macup daemon: skipped (%v)\n", now.Format(time.RFC3339), err)
			res.SkippedReason = err.Error()
			return res
		}
		defer lock.Release()
	}

	// Missing files have safe defaults. A read error could hide a quarantine or snooze.
	ds, dsErr := deps.Store.LoadDaemonState()
	rules, rulesErr := deps.Store.LoadRules()
	if dsErr != nil || rulesErr != nil {
		res.ExitCode = 1
		res.SkippedReason = errors.Join(rulesErr, dsErr).Error()
		_, _ = fmt.Fprintf(logW, "[%s] macup daemon: %s\n", now.Format(time.RFC3339), res.SkippedReason)
		return res
	}
	prevPending, _ := deps.Store.LoadPending()
	finish := func() TickResult {
		if err := deps.Store.SaveTickState(ds); err != nil {
			res.ExitCode = 1
			_, _ = fmt.Fprintf(logW, "[%s] macup daemon: cannot save daemon-state.json\n", nowFn().Format(time.RFC3339))
		}
		return res
	}

	// Ultra-fast (~5ms, 0-subprocess) no-op fast-tick exit when nothing is due and no casks are staged.
	scEffective := cfg.Schedule
	scEffective.Mode = daemonMode
	scanDue, _, dueReason := ShouldRunScan(now, scEffective, ds, deps.Force)
	hasStaged := daemonMode == "smart-apply" && len(ds.StagedCasks) > 0
	idle := !deps.Force && !scanDue && (!hasStaged || now.Before(ds.NextEligibleAt))
	if flushNotices(ctx, deps, cfg, ds, rules, prevPending, now, idle) {
		res.Notified = true
	}
	if idle {
		ds.LastTickAt = now
		res.SkippedReason = dueReason
		return finish()
	}

	// Detect live macOS SystemConfiguration proxy settings (office VPN <-> home Wi-Fi).
	if deps.ApplyProxyEnv != nil && deps.Runner != nil {
		if proxyEnv := DetectMacOSProxyEnv(ctx, deps.Runner); len(proxyEnv) > 0 {
			deps.ApplyProxyEnv(proxyEnv)
		}
	}

	evalGuards := deps.EvalGuards
	if evalGuards == nil {
		evalGuards = func(c context.Context, r runner.Runner, sc config.ScheduleConfig) GuardResult {
			return EvaluateGuards(c, r, sc)
		}
	}
	guard := evalGuards(ctx, deps.Runner, scEffective)
	if ctx.Err() != nil {
		return TickResult{SkippedReason: "cancelled", ExitCode: 1}
	}
	if ds.WasOffline && guard.Online {
		ds.ResetBackoff()
		scanDue, _, dueReason = ShouldRunScan(now, scEffective, ds, deps.Force)
	}
	if !deps.Force && !guard.Allowed {
		delay := ds.RecordBackoff(now, guard.Reason, !guard.Online)
		ds.LastTickAt = now
		if err := RecordGuardSkipPending(deps.Store, daemonMode, guard.Reason, now); err != nil {
			res.ExitCode = 1
			fmt.Fprintln(logW, "macup daemon: cannot save guard status")
		}
		_, _ = fmt.Fprintf(logW, "[%s] macup daemon (%s): skipped by guard — %s (backoff %s)\n", now.Format(time.RFC3339), daemonMode, guard.Reason, delay)
		res.SkippedReason = guard.Reason
		return finish()
	}
	ds.LastTickAt = now
	_, _ = fmt.Fprintf(logW, "[%s] macup daemon starting (mode=%s, reason=%s)\n", now.Format(time.RFC3339), daemonMode, dueReason)

	te := &tickExec{
		deps: deps, cfg: cfg, logW: logW, nowFn: nowFn, now: now,
		daemonMode: daemonMode, ds: ds, rules: rules, guard: guard, res: &res,
	}

	stagedApplied, rolledBackAll, evictedThisTick := te.applyReadyStagedCasks(ctx)
	res.StagedApplied, res.StagedRolledBack, res.RolledBack = stagedApplied, rolledBackAll, rolledBackAll
	pending, rolledBackAll, failuresAll, abortEarly := te.runDueTickScan(ctx, scanDue, prevPending, stagedApplied, rolledBackAll, evictedThisTick)
	if abortEarly {
		return finish()
	}

	// Activity without a complete scan must not manufacture a fresh, clean report.
	res.RolledBack = rolledBackAll
	sort.Strings(res.EvictedStaged)
	// A blocked tick changed and scanned nothing, so the cached check still holds.
	interrupted := res.NetworkAborted || (res.ExitCode != 0 && res.BlockedBy == nil)
	if res.BlockedBy != nil {
		failuresAll = append(failuresAll, "pre_run hook failed")
	}
	// A blocked tick with no cached check still needs a status to alert from.
	if interrupted || (res.BlockedBy != nil && pending == nil) ||
		(!res.RanSmartApply && (len(stagedApplied) > 0 || len(rolledBackAll) > 0)) {
		if pending == nil {
			pending = &state.PendingStatus{Mode: daemonMode}
		}
		if interrupted || len(rolledBackAll) > 0 || pending.CheckedAt.IsZero() {
			pending.Incomplete = true
		}
	}

	alerted := res.Notified
	res.Notified = false
	te.runTickHygieneAndNotify(ctx, pending, stagedApplied, rolledBackAll, failuresAll, interrupted)
	if len(stagedApplied) > 0 {
		if err := noteApplied(deps.Store, now, stagedApplied, res.Notified); err != nil {
			fmt.Fprintln(logW, "macup daemon: cannot keep the update summary for later")
		}
	}
	// An unfinished tick shows nothing more; what it held goes out next time.
	finished := ctx.Err() == nil && res.SkippedReason == ""
	if (finished && flushNotices(ctx, deps, cfg, ds, rules, pending, now, true)) || alerted {
		res.Notified = true
	}
	return finish()
}

func (te *tickExec) failScan(reason string) {
	te.res.ExitCode = 1
	te.res.SkippedReason = reason
	delay := te.ds.RecordBackoff(te.nowFn(), reason, false)
	fmt.Fprintf(te.logW, "macup daemon: %s (backoff %s)\n", reason, delay)
}

// Phase 1: opportunistic app-quit apply for staged pure-.app casks (5m hysteresis or immediate
// when screen-locked). Any cask evicted/applied/rolled back here is recorded in evictedThisTick
// so Phase 2 cannot re-stage it on the same tick.
func (te *tickExec) applyReadyStagedCasks(ctx context.Context) (stagedApplied []state.Change, rolledBack []string, evictedThisTick map[string]bool) {
	evictedThisTick = make(map[string]bool)
	if te.daemonMode != "smart-apply" || (te.deps.BrewBin == "" && te.deps.Tx == nil) ||
		len(te.ds.StagedCasks) == 0 || (!te.deps.Force && !te.guard.ApplyAllowed) {
		return nil, nil, evictedThisTick
	}

	markEvicted := func(tok string) {
		if tok == "" {
			return
		}
		evictedThisTick[tok] = true
		evictedThisTick[strings.ToLower(tok)] = true
		te.res.EvictedStaged = append(te.res.EvictedStaged, tok)
	}

	readyCasks := UpdateStagedCasks(te.now, te.ds, te.guard.Context.RunningApps, te.cfg.Schedule.AppQuitGraceMin, te.guard.ScreenLocked)
	for _, sc := range readyCasks {
		if ctx.Err() != nil {
			break
		}
		rk := state.RuleKey("cask", sc.Token)
		if te.cfg.IsIgnored(te.cfg.IgnoreCasks, sc.Token) ||
			(te.rules != nil && (te.rules.IsSnoozed(rk, sc.NewVer, te.now) || te.rules.PolicyFor(rk) == state.PolicyManualOnly)) {
			delete(te.ds.StagedCasks, sc.Token)
			markEvicted(sc.Token)
			continue
		}
		if te.deps.ValidateStaged != nil {
			if ok, reason := te.deps.ValidateStaged(ctx, sc, te.rules, te.ds, te.now); !ok {
				delete(te.ds.StagedCasks, sc.Token)
				markEvicted(sc.Token)
				_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: staged cask %s evicted (%s)\n", te.nowFn().Format(time.RFC3339), sc.Token, reason)
				continue
			}
		}

		if !te.mayApply(ctx) {
			break
		}
		applied, rb, aerr := te.applyOneStagedCask(ctx, sc)
		// If the cask was removed from ds.StagedCasks during apply (applied, rolled back,
		// skipped on-disk, quarantined, or CoW-evicted), block same-tick re-staging.
		_, stillStaged := te.ds.StagedCasks[sc.Token]
		if !stillStaged {
			markEvicted(sc.Token)
		} else if !applied && aerr != nil {
			te.stagedFailedNoEvict = true
		}
		if applied {
			stagedApplied = append(stagedApplied, state.Change{
				Group: "Casks", Name: sc.Token, Old: sc.OldVer, New: sc.NewVer,
				Display: fmt.Sprintf("%s %s -> %s", sc.Token, sc.OldVer, sc.NewVer), AutoApplied: true,
			})
			_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: staged cask auto-applied %s (%s -> %s)\n", te.nowFn().Format(time.RFC3339), sc.Token, sc.OldVer, sc.NewVer)
		} else if rb {
			rolledBack = append(rolledBack, sc.Token)
			_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: staged cask %s rolled back (%v)\n", te.nowFn().Format(time.RFC3339), sc.Token, aerr)
		} else if aerr != nil {
			_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: staged cask %s skipped (%v)\n", te.nowFn().Format(time.RFC3339), sc.Token, aerr)
		}
	}
	return stagedApplied, rolledBack, evictedThisTick
}

func (te *tickExec) applyOneStagedCask(ctx context.Context, sc state.StagedCask) (applied, rb bool, err error) {
	if te.deps.Tx != nil {
		tx := te.deps.Tx.cloneForTick(te.deps, te.cfg, te.ds, te.nowFn)
		cres := tx.UpgradeCask(ctx, CaskUpgradeReq{
			Token:                     sc.Token,
			AppName:                   sc.AppName,
			OldVer:                    sc.OldVer,
			NewVer:                    sc.NewVer,
			RequireCoWBackup:          true,
			CheckOnDiskVersion:        true,
			CheckRunningBeforeUpgrade: true,
			EvictStaged:               true,
		})
		return cres.Upgraded, cres.RolledBack, cres.Err
	}
	return ApplyStagedCaskWithGreedy(ctx, te.deps.Runner, te.deps.Store, te.deps.BrewPrefix, te.deps.BrewBin, "", sc, te.cfg.Schedule.RollbackRetentionDays, te.cfg.GreedyCasks, te.ds, te.now)
}

// Phase 2: full prefetch or smart-apply pass when due (or forced).
func (te *tickExec) runDueTickScan(ctx context.Context, scanDue bool, prevPending *state.PendingStatus, stagedApplied []state.Change, rolledBackAll []string, evictedThisTick map[string]bool) (pending *state.PendingStatus, rolledBack []string, failures []string, abortEarly bool) {
	pending = prevPending
	rolledBack = rolledBackAll
	if ctx.Err() != nil {
		te.failScan("cancelled")
		return pending, rolledBack, nil, false
	}
	if !scanDue && !te.deps.Force {
		return pending, rolledBack, nil, false
	}

	if te.deps.BrewPrefix != "" {
		logBrewLockCleanup(te.logW, te.nowFn().Format(time.RFC3339), HealStaleBrewLocks(te.deps.BrewPrefix, 30*time.Minute, te.now))
	}

	effectiveRunMode := te.daemonMode
	if effectiveRunMode == "smart-apply" && !te.guard.ApplyAllowed && !te.deps.Force {
		_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: %s — running prefetch-only this tick\n", te.nowFn().Format(time.RFC3339), te.guard.ApplyReason)
		effectiveRunMode = "prefetch"
	}

	if effectiveRunMode == "prefetch" {
		if te.deps.RunPrefetch == nil {
			return pending, rolledBack, nil, false
		}
		te.res.RanPrefetch = true
		pfRes := te.deps.RunPrefetch(ctx, te.rules)
		if ctx.Err() != nil {
			te.failScan("cancelled")
			return pending, rolledBack, nil, true
		}
		if pfRes.Plan != nil && pfRes.Plan.NetworkAborted {
			recordTickNetworkAbort(te.logW, te.ds, te.now, te.nowFn, "prefetch aborted", pfRes.Plan.CaptivePortal)
			te.res.NetworkAborted = true
			return pending, rolledBack, nil, true
		}
		if pfRes.Pending != nil {
			pfRes.Pending.Mode = te.daemonMode
			pending = te.mergeScan(prevPending, pfRes.Pending, nil)
			pending.SkippedReason = ""
		}
		if err := te.deps.Store.SavePlan(pfRes.Plan); err != nil {
			te.failScan("cannot save cached plan")
			return pending, rolledBack, nil, true
		}
		if pending != nil {
			_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon prefetch complete: %d pending (%d cached)\n",
				te.nowFn().Format(time.RFC3339), pending.TotalPending, pending.PrefetchedCount)
		}
		return pending, rolledBack, nil, false
	}

	if effectiveRunMode != "smart-apply" || te.deps.RunSmartApply == nil {
		return pending, rolledBack, nil, false
	}
	isCoWEligible := te.deps.IsCoWEligible
	if isCoWEligible == nil && te.deps.Store != nil && te.deps.BrewPrefix != "" {
		isCoWEligible = func(tok, appName string) (bool, string) {
			_, appPath := ResolveInstalledCaskPath(te.deps.BrewPrefix, tok, appName, "")
			return IsCaskSafeForCoWBackup(appPath, te.deps.Store.RollbacksDir())
		}
	}

	if !te.mayApply(ctx) {
		return pending, rolledBack, nil, false
	}
	te.res.RanSmartApply = true
	saRes := te.deps.RunSmartApply(ctx, te.rules, te.ds, te.guard, evictedThisTick, te.now)
	if len(saRes.DeferredCasks) > 0 {
		for _, u := range SyncStagedFromDeferred(te.ds, saRes.DeferredCasks, te.now, isCoWEligible, evictedThisTick) {
			_, _ = fmt.Fprintf(te.logW, "[%s] macup daemon: unstaging cask %s\n", te.nowFn().Format(time.RFC3339), u)
		}
	}
	rolledBack = append(rolledBack, saRes.RolledBack...)
	totalApplied := len(stagedApplied)
	if saRes.Record != nil {
		totalApplied += saRes.Record.TotalChanges
	}
	switch {
	case ctx.Err() != nil:
		te.failScan("cancelled")
	case saRes.NetworkAbort:
		te.res.NetworkAborted = true
		recordTickNetworkAbort(te.logW, te.ds, te.now, te.nowFn, fmt.Sprintf("smart-apply interrupted mid-run after %d update(s)", totalApplied), saRes.CaptivePortal)
	case saRes.Pending == nil:
		te.failScan("cannot complete smart-apply scan")
	}
	if te.res.NetworkAborted || te.res.ExitCode != 0 {
		if totalApplied == 0 && len(rolledBack) == 0 {
			return pending, rolledBack, nil, true
		}
		if saRes.Pending != nil {
			// Keep cached findings, minus what was installed before the abort.
			triage.MarkScanAborted(saRes.Pending, "the background run did not finish")
			if len(saRes.Pending.Sources) > 0 {
				pending = te.mergeScan(pending, saRes.Pending, saRes.Record)
			} else if len(saRes.Pending.AutoAppliedRecent) > 0 {
				if pending == nil {
					pending = &state.PendingStatus{Mode: te.daemonMode}
				}
				pending.AutoAppliedRecent = append(saRes.Pending.AutoAppliedRecent, pending.AutoAppliedRecent...)
			}
			if len(saRes.Pending.AutoAppliedRecent) > 0 {
				pending.LastAutonomousAt = te.now
			}
		}
		if totalApplied > 0 {
			te.ds.LastApplyAt = te.now
		}
		return pending, rolledBack, nil, false
	}
	if saRes.Record != nil {
		failures = append(failures, saRes.Record.Failures...)
	}
	pending = te.mergeScan(prevPending, saRes.Pending, saRes.Record)
	te.ds.LastApplyAt = te.now
	return pending, rolledBack, failures, false
}

// mergeScan folds a background scan into the cache. What it did not scan stays,
// and unattended history stays until a person has run macup.
func (te *tickExec) mergeScan(prev, fresh *state.PendingStatus, rec *state.RunRecord) *state.PendingStatus {
	opts := triage.MergeOpts{
		Rules: te.rules, Now: te.now, Disabled: DisabledSources(te.cfg),
		Resolved: ResolvedChanges(rec), KeepHistory: true,
		Unbuilt:     customSources(te.cfg), // background runs build no custom step
		Unreachable: unreachableSources(),
	}
	if rec != nil {
		opts.FullRun = rec.SelectedSteps == rec.TotalSteps
	}
	return triage.Merge(prev, fresh, opts)
}

func (te *tickExec) hold(rolledBack, failures []string) {
	if err := holdNotice(te.deps.Store, te.now, rolledBack, failures); err != nil {
		_, _ = fmt.Fprintln(te.logW, "macup daemon: cannot keep this alert for later")
	}
}

// Phases 3 & 4: weekly idle hygiene + scan-tick expired rollback pruning, then unified
// pending.json sync, backoff reset, and zero-spam Notification Center dispatch.
func (te *tickExec) runTickHygieneAndNotify(ctx context.Context, pending *state.PendingStatus, stagedApplied []state.Change, rolledBackAll, failuresAll []string, interrupted bool) {
	triedPruneRollbacks := false
	if !interrupted && ShouldRunWeeklyHygiene(te.now, te.ds, te.guard.IsIdleWindow) {
		triedPruneRollbacks = true
		_, err := te.deps.Store.PruneRollbacks(te.now, false)
		if err == nil && te.rules != nil && te.rules.PruneExpired(te.now) > 0 {
			err = te.deps.Store.SaveRules(te.rules)
		}
		if err != nil {
			te.res.ExitCode = 1
			fmt.Fprintln(te.logW, "macup daemon: weekly cleanup incomplete, will retry during a later idle run")
		} else {
			te.ds.LastHygieneAt = te.now
			te.res.RanHygiene = true
		}
	}
	if !interrupted && !triedPruneRollbacks && (te.res.RanPrefetch || te.res.RanSmartApply) {
		if _, err := te.deps.Store.PruneRollbacks(te.now, false); err != nil {
			fmt.Fprintln(te.logW, "macup daemon: expired rollback cleanup incomplete, will retry on next scan")
		}
	}

	keepBackoff := te.res.BlockedBy != nil || (te.stagedFailedNoEvict && !te.res.RanPrefetch && !te.res.RanSmartApply)
	if pending == nil {
		if !interrupted && !keepBackoff {
			te.ds.ResetBackoff()
		}
		return
	}
	syncedPending, proj, err := SyncDaemonPending(te.deps.Store, pending, te.rules, te.ds, stagedApplied, rolledBackAll, te.now)
	if err != nil {
		te.failScan("cannot save cached status")
		return
	}
	if !interrupted {
		if !keepBackoff {
			te.ds.ResetBackoff()
		}
		if te.res.RanPrefetch || te.res.RanSmartApply {
			te.ds.LastScanAt = te.now
		}
	}
	if ctx.Err() != nil || te.res.SkippedReason != "" {
		if len(rolledBackAll) > 0 {
			te.hold(rolledBackAll, failuresAll)
		}
		return
	}
	actionable, _ := ActionableFromProjection(proj)
	notifyAt := te.nowFn()
	nd := DecideNotification(NotifyInput{
		Policy:           te.cfg.Schedule.NotifyPolicy,
		QuietStart:       te.cfg.Schedule.QuietStart,
		QuietEnd:         te.cfg.Schedule.QuietEnd,
		Now:              notifyAt,
		LastHash:         te.ds.LastNotifyHash,
		LastNotifyAt:     te.ds.LastNotifyAt,
		AutoAppliedCount: len(syncedPending.AutoAppliedRecent),
		ActionableItems:  actionable,
		RolledBack:       rolledBackAll,
		Failures:         failuresAll,
	})
	if !nd.Send {
		critical := slices.ContainsFunc(actionable, func(it ActionableItem) bool { return it.Critical })
		if nd.Reason == quietHoursReason && (critical || len(rolledBackAll) > 0 || len(failuresAll) > 0) {
			te.hold(rolledBackAll, failuresAll)
		}
		return
	}
	if sendTickNotification(ctx, te.deps, te.ds, nd, notifyAt) {
		te.res.Notified = true
	}
}

// sendTickNotification delivers one alert and remembers it, so it is not repeated.
func sendTickNotification(ctx context.Context, deps TickDeps, ds *state.DaemonState, nd NotifyDecision, at time.Time) bool {
	if !deliverNotification(ctx, deps, nd) {
		return false
	}
	ds.LastNotifyHash = nd.Hash
	ds.LastNotifyAt = at
	return true
}

func deliverNotification(ctx context.Context, deps TickDeps, nd NotifyDecision) bool {
	sendFn := deps.SendNotify
	if sendFn == nil {
		sendFn = SendRichNotification
	}
	nctx, ncancel := context.WithTimeout(ctx, 25*time.Second)
	defer ncancel()
	usedApp, serr := sendFn(nctx, deps.Runner, Notification{
		Title:    nd.Title,
		Subtitle: nd.Subtitle,
		Body:     nd.Body,
		DeepLink: nd.DeepLink,
	}, deps.Notifier)
	// A sent banner must stay deduplicated even if saving its destination failed.
	return usedApp || serr == nil
}

func recordTickNetworkAbort(logW io.Writer, ds *state.DaemonState, now time.Time, nowFn func() time.Time, phase string, captive bool) {
	reason := "network dropped mid-run"
	if captive {
		reason = "captive portal detected mid-run"
	}
	delay := ds.RecordBackoff(now, reason, true)
	_, _ = fmt.Fprintf(logW, "[%s] macup daemon %s — %s (backoff %s)\n",
		nowFn().Format(time.RFC3339), phase, reason, delay)
}

func logBrewLockCleanup(w io.Writer, stamp string, removed []string) {
	if len(removed) > 0 {
		_, _ = fmt.Fprintf(w, "[%s] macup daemon: removed %d unused Homebrew lock files\n", stamp, len(removed))
	}
}
