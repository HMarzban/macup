package automate

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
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
	EvictedStaged  []string
	RanHygiene     bool
	Notified       bool
	ExitCode       int
}

// RunTick executes one complete autonomous daemon fast-tick:
// fast no-op check -> proxy/guard evaluation -> staged cask hysteresis apply (tracking
// evictedThisTick to prevent same-tick re-staging) -> scan/smart-apply pass -> weekly
// idle hygiene -> unified pending.json sync & zero-spam notifications -> state save.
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
		res.SkippedReason = "cannot read daemon-state.json"
		if rulesErr != nil {
			res.SkippedReason = "cannot read rules.json"
		}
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
	if !deps.Force && !scanDue && (!hasStaged || now.Before(ds.NextEligibleAt)) {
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
		if err := RecordGuardSkipPending(deps.Store, prevPending, daemonMode, guard.Reason, now); err != nil {
			res.ExitCode = 1
			fmt.Fprintln(logW, "macup daemon: cannot save guard status")
		}
		_, _ = fmt.Fprintf(logW, "[%s] macup daemon (%s): skipped by guard — %s (backoff %s)\n", now.Format(time.RFC3339), daemonMode, guard.Reason, delay)
		res.SkippedReason = guard.Reason
		return finish()
	}
	ds.LastTickAt = now
	// Retry incomplete work on a later tick without consuming the scan slot.
	failScan := func(reason string) {
		res.ExitCode = 1
		res.SkippedReason = reason
		delay := ds.RecordBackoff(nowFn(), reason, false)
		fmt.Fprintf(logW, "macup daemon: %s (backoff %s)\n", reason, delay)
	}

	_, _ = fmt.Fprintf(logW, "[%s] macup daemon starting (mode=%s, reason=%s)\n", now.Format(time.RFC3339), daemonMode, dueReason)

	var (
		stagedApplied   []state.Change
		rolledBackAll   []string
		failuresAll     []string
		evictedThisTick = make(map[string]bool)
	)
	markEvicted := func(tok string) {
		if tok == "" {
			return
		}
		evictedThisTick[tok] = true
		evictedThisTick[strings.ToLower(tok)] = true
		res.EvictedStaged = append(res.EvictedStaged, tok)
	}

	// 1. Opportunistic app-quit apply for staged pure-.app casks (5m hysteresis or immediate when screen-locked).
	// Any cask evicted/applied/rolled back here is tracked in evictedThisTick so Phase 2 cannot re-stage it on the same tick.
	if daemonMode == "smart-apply" && (deps.BrewBin != "" || deps.Tx != nil) && len(ds.StagedCasks) > 0 && (deps.Force || guard.ApplyAllowed) {
		readyCasks := UpdateStagedCasks(now, ds, guard.Context.RunningApps, cfg.Schedule.AppQuitGraceMin, guard.ScreenLocked)
		for _, sc := range readyCasks {
			if ctx.Err() != nil {
				break
			}
			rk := state.RuleKey("cask", sc.Token)
			if cfg.IsIgnored(cfg.IgnoreCasks, sc.Token) ||
				(rules != nil && (rules.IsSnoozed(rk, sc.NewVer, now) || rules.PolicyFor(rk) == state.PolicyManualOnly)) {
				delete(ds.StagedCasks, sc.Token)
				markEvicted(sc.Token)
				continue
			}
			if deps.ValidateStaged != nil {
				if ok, reason := deps.ValidateStaged(ctx, sc, rules, ds, now); !ok {
					delete(ds.StagedCasks, sc.Token)
					markEvicted(sc.Token)
					_, _ = fmt.Fprintf(logW, "[%s] macup daemon: staged cask %s evicted (%s)\n", nowFn().Format(time.RFC3339), sc.Token, reason)
					continue
				}
			}

			var applied, rb bool
			var aerr error
			if deps.Tx != nil {
				tx := &TxManager{
					Store:         deps.Store,
					Runner:        deps.Tx.Runner,
					AppSys:        deps.Tx.AppSys,
					BrewPrefix:    deps.Tx.BrewPrefix,
					BrewBin:       deps.Tx.BrewBin,
					RetentionDays: deps.Tx.RetentionDays,
					DaemonState:   ds,
					TrustTeamID:   deps.Tx.TrustTeamID,
					GreedyCasks:   deps.Tx.GreedyCasks,
					LookupCask:    deps.Tx.LookupCask,
					ValidateCask:  deps.Tx.ValidateCask,
					ValidateAdopt: deps.Tx.ValidateAdopt,
					BrewExec:      deps.Tx.BrewExec,
					Now:           nowFn,
					statfs:        deps.Tx.statfs,
					rename:        deps.Tx.rename,
				}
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
				applied, rb, aerr = cres.Upgraded, cres.RolledBack, cres.Err
			} else {
				applied, rb, aerr = ApplyStagedCaskWithGreedy(ctx, deps.Runner, deps.Store, deps.BrewPrefix, deps.BrewBin, "", sc, cfg.Schedule.RollbackRetentionDays, cfg.GreedyCasks, ds, now)
			}

			// If the cask was removed from ds.StagedCasks during apply (applied, rolled back,
			// skipped on-disk, quarantined, or CoW-evicted), block same-tick re-staging.
			if _, stillStaged := ds.StagedCasks[sc.Token]; !stillStaged {
				markEvicted(sc.Token)
			}
			if applied {
				stagedApplied = append(stagedApplied, state.Change{
					Group: "Casks", Name: sc.Token, Old: sc.OldVer, New: sc.NewVer,
					Display: fmt.Sprintf("%s %s -> %s", sc.Token, sc.OldVer, sc.NewVer), AutoApplied: true,
				})
				_, _ = fmt.Fprintf(logW, "[%s] macup daemon: staged cask auto-applied %s (%s -> %s)\n", nowFn().Format(time.RFC3339), sc.Token, sc.OldVer, sc.NewVer)
			} else if rb {
				rolledBackAll = append(rolledBackAll, sc.Token)
				_, _ = fmt.Fprintf(logW, "[%s] macup daemon: staged cask %s rolled back (%v)\n", nowFn().Format(time.RFC3339), sc.Token, aerr)
			} else if aerr != nil {
				_, _ = fmt.Fprintf(logW, "[%s] macup daemon: staged cask %s skipped (%v)\n", nowFn().Format(time.RFC3339), sc.Token, aerr)
			}
		}
	}

	isCoWEligible := deps.IsCoWEligible
	if isCoWEligible == nil && deps.Store != nil && deps.BrewPrefix != "" {
		isCoWEligible = func(tok, appName string) (bool, string) {
			_, appPath := ResolveInstalledCaskPath(deps.BrewPrefix, tok, appName, "")
			return IsCaskSafeForCoWBackup(appPath, deps.Store.RollbacksDir())
		}
	}

	// 2. Full scan or smart-apply pass when due (or forced).
	pending := prevPending
	if ctx.Err() != nil {
		failScan("cancelled")
	} else if scanDue || deps.Force {
		if deps.BrewPrefix != "" {
			if healed := HealStaleBrewLocks(deps.BrewPrefix, 30*time.Minute, now); len(healed) > 0 {
				_, _ = fmt.Fprintf(logW, "[%s] macup daemon: healed stale brew locks: %s\n", nowFn().Format(time.RFC3339), strings.Join(healed, ", "))
			}
		}

		effectiveRunMode := daemonMode
		if effectiveRunMode == "smart-apply" && !guard.ApplyAllowed && !deps.Force {
			_, _ = fmt.Fprintf(logW, "[%s] macup daemon: %s — running prefetch-only this tick\n", nowFn().Format(time.RFC3339), guard.ApplyReason)
			effectiveRunMode = "prefetch"
		}

		if effectiveRunMode == "prefetch" {
			if deps.RunPrefetch != nil {
				res.RanPrefetch = true
				pfRes := deps.RunPrefetch(ctx, rules)
				if ctx.Err() != nil {
					failScan("cancelled")
					return finish()
				}
				if pfRes.Plan != nil && pfRes.Plan.NetworkAborted {
					recordTickNetworkAbort(logW, ds, now, nowFn, "prefetch aborted", pfRes.Plan.CaptivePortal)
					res.NetworkAborted = true
					return finish()
				}
				if pfRes.Pending != nil {
					pending = pfRes.Pending
					pending.Mode = daemonMode
					pending.SkippedReason = ""
				}
				if err := deps.Store.SavePlan(pfRes.Plan); err != nil {
					failScan("cannot save cached plan")
					return finish()
				}
				if pending != nil {
					_, _ = fmt.Fprintf(logW, "[%s] macup daemon prefetch complete: %d pending (%d cached)\n",
						nowFn().Format(time.RFC3339), pending.TotalPending, pending.PrefetchedCount)
				}
			}
		} else if effectiveRunMode == "smart-apply" && deps.RunSmartApply != nil {
			res.RanSmartApply = true
			saRes := deps.RunSmartApply(ctx, rules, ds, guard, evictedThisTick, now)
			if len(saRes.DeferredCasks) > 0 {
				for _, u := range SyncStagedFromDeferred(ds, saRes.DeferredCasks, now, isCoWEligible, evictedThisTick) {
					_, _ = fmt.Fprintf(logW, "[%s] macup daemon: unstaging cask %s\n", nowFn().Format(time.RFC3339), u)
				}
			}
			rolledBackAll = append(rolledBackAll, saRes.RolledBack...)
			totalApplied := len(stagedApplied)
			if saRes.Record != nil {
				totalApplied += saRes.Record.TotalChanges
			}
			switch {
			case ctx.Err() != nil:
				failScan("cancelled")
			case saRes.NetworkAbort:
				res.NetworkAborted = true
				recordTickNetworkAbort(logW, ds, now, nowFn, fmt.Sprintf("smart-apply interrupted mid-run after %d update(s)", totalApplied), saRes.CaptivePortal)
			case saRes.Pending == nil:
				failScan("cannot complete smart-apply scan")
			}
			if res.NetworkAborted || res.ExitCode != 0 {
				if totalApplied == 0 && len(rolledBackAll) == 0 {
					return finish()
				}
				if saRes.Pending != nil && len(saRes.Pending.AutoAppliedRecent) > 0 {
					if pending == nil {
						pending = &state.PendingStatus{Mode: daemonMode}
					}
					pending.AutoAppliedRecent = append(saRes.Pending.AutoAppliedRecent, pending.AutoAppliedRecent...)
					pending.LastAutonomousAt = now
				}
				if totalApplied > 0 {
					ds.LastApplyAt = now
				}
			} else {
				if saRes.Record != nil {
					failuresAll = append(failuresAll, saRes.Record.Failures...)
				}
				pending = saRes.Pending
				ds.LastApplyAt = now
			}
		}
	}
	// Activity without a complete scan must not manufacture a fresh, clean report.
	res.StagedApplied = stagedApplied
	res.RolledBack = rolledBackAll
	sort.Strings(res.EvictedStaged)
	interrupted := res.NetworkAborted || res.ExitCode != 0
	if interrupted || (!res.RanSmartApply && (len(stagedApplied) > 0 || len(rolledBackAll) > 0)) {
		if pending == nil {
			pending = &state.PendingStatus{Mode: daemonMode}
		}
		pending.Incomplete = true
	}

	// 3. Weekly idle hygiene (prune expired rollbacks & snoozes once per 7d when idle),
	// plus expired rollback pruning on every completed scan tick so retention stays timely.
	triedPruneRollbacks := false
	if !interrupted && ShouldRunWeeklyHygiene(now, ds, guard.IsIdleWindow) {
		triedPruneRollbacks = true
		_, err := deps.Store.PruneRollbacks(now, false)
		if err == nil && rules != nil && rules.PruneExpired(now) > 0 {
			err = deps.Store.SaveRules(rules)
		}
		if err != nil {
			res.ExitCode = 1
			fmt.Fprintln(logW, "macup daemon: weekly cleanup incomplete, will retry during a later idle run")
		} else {
			ds.LastHygieneAt = now
			res.RanHygiene = true
		}
	}
	if !interrupted && !triedPruneRollbacks && (res.RanPrefetch || res.RanSmartApply) {
		if _, err := deps.Store.PruneRollbacks(now, false); err != nil {
			fmt.Fprintln(logW, "macup daemon: expired rollback cleanup incomplete, will retry on next scan")
		}
	}

	// 4. Unified pending.json update (single atomic write) & zero-spam Notification Center engine.
	if pending != nil {
		syncedPending, proj, err := SyncDaemonPending(deps.Store, pending, rules, ds, stagedApplied, rolledBackAll, now)
		if err != nil {
			failScan("cannot save cached status")
			return finish()
		}
		if !interrupted {
			ds.ResetBackoff()
			if res.RanPrefetch || res.RanSmartApply {
				ds.LastScanAt = now
			}
		}
		if ctx.Err() != nil || res.SkippedReason != "" {
			return finish()
		}
		actionable, _ := ActionableFromProjection(proj)
		notifyAt := nowFn()
		nd := DecideNotification(NotifyInput{
			Policy:           cfg.Schedule.NotifyPolicy,
			QuietStart:       cfg.Schedule.QuietStart,
			QuietEnd:         cfg.Schedule.QuietEnd,
			Now:              notifyAt,
			LastHash:         ds.LastNotifyHash,
			LastNotifyAt:     ds.LastNotifyAt,
			AutoAppliedCount: len(syncedPending.AutoAppliedRecent),
			ActionableItems:  actionable,
			RolledBack:       rolledBackAll,
			Failures:         failuresAll,
		})
		if nd.Send {
			sendFn := deps.SendNotify
			if sendFn == nil {
				sendFn = SendRichNotification
			}
			nctx, ncancel := context.WithTimeout(ctx, 25*time.Second)
			usedApp, serr := sendFn(nctx, deps.Runner, Notification{
				Title:    nd.Title,
				Subtitle: nd.Subtitle,
				Body:     nd.Body,
				DeepLink: nd.DeepLink,
			}, deps.Notifier)
			ncancel()
			// A sent banner must stay deduplicated even if saving its destination failed.
			if usedApp || serr == nil {
				ds.LastNotifyHash = nd.Hash
				ds.LastNotifyAt = notifyAt
				res.Notified = true
			}
		}
	} else if !interrupted {
		ds.ResetBackoff()
	}

	return finish()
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
