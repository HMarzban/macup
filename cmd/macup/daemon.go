package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// explainDaemonPolicy evaluates every currently outdated Homebrew formula & cask through
// automate.EvaluatePolicy without making any system mutations (used by `--explain`).
func explainDaemonPolicy(ctx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner, brew *providers.BrewEnv) ([]automate.PolicyDecision, error) {
	if brew == nil {
		return nil, fmt.Errorf("Homebrew not found")
	}
	now := time.Now()
	rules, _ := store.LoadRules()
	ds, _ := store.LoadDaemonState()

	var out *providers.BrewOutdatedJSON
	if plan, err := store.LoadPlan(); err == nil && plan != nil && len(plan.BrewOutdated) > 0 &&
		plan.IsBrewFresh(now, providers.CurrentPlanFingerprint(cfg, brew), 30*time.Minute) {
		var cached providers.BrewOutdatedJSON
		if json.Unmarshal(plan.BrewOutdated, &cached) == nil {
			out = &cached
		}
	}
	if out == nil {
		args := []string{"outdated", "--json=v2"}
		switch cfg.GreedyCasks {
		case "all":
			args = append(args, "--greedy")
		case "auto-updates":
			args = append(args, "--greedy-auto-updates")
		}
		res := r.Run(ctx, runner.CmdSpec{
			Name:    brew.Bin,
			Args:    args,
			Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
			Timeout: 30 * time.Second,
		})
		parsed, err := providers.ParseBrewOutdatedJSON(res.Output)
		if err != nil {
			return nil, err
		}
		out = parsed
	}

	cat := providers.LoadBrew7Catalog()
	graph := providers.LoadCellarGraph(brew.Prefix)
	running := providers.DetectRunningApps(ctx, r)

	var decisions []automate.PolicyDecision
	for _, f := range out.Formulae {
		if f.Pinned {
			continue
		}
		oldV, newV, _ := providers.FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
		var dep, dis bool
		var repl string
		if cat != nil {
			if m, ok := cat.Formulae[f.Name]; ok {
				dep, dis, repl = m.Deprecated, m.Disabled, m.Replacement
			}
		}
		depsCnt := 0
		if graph != nil {
			depsCnt = graph.DependentsCount(f.Name)
		}
		decisions = append(decisions, automate.EvaluatePolicy(automate.PolicyInput{
			Name: f.Name, Kind: "formula", OldVer: oldV, NewVer: newV,
			Deprecated: dep, Disabled: dis, DependentsCount: depsCnt, Replacement: repl,
			Schedule: cfg.Schedule, Rules: rules, Daemon: ds, Now: now,
		}))
	}
	for _, c := range out.Casks {
		if cfg.IsIgnored(cfg.IgnoreCasks, c.Name) {
			continue
		}
		oldV, newV, _ := providers.FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
		var sudo, pureApp, dep, dis, isRun bool
		var repl string
		if cat != nil {
			if m, ok := cat.Casks[c.Name]; ok {
				sudo, pureApp, dep, dis, repl = m.NeedsSudo, m.PureAppSafe, m.Deprecated, m.Disabled, m.Replacement
				for _, app := range m.AppNames {
					if running[strings.ToLower(app)] {
						isRun = true
						break
					}
				}
			}
		}
		decisions = append(decisions, automate.EvaluatePolicy(automate.PolicyInput{
			Name: c.Name, Kind: "cask", OldVer: oldV, NewVer: newV,
			NeedsSudo: sudo, PureAppSafe: pureApp, RunningApp: isRun,
			Deprecated: dep, Disabled: dis, Replacement: repl,
			Schedule: cfg.Schedule, Rules: rules, Daemon: ds, Now: now,
		}))
	}
	return decisions, nil
}

// cmdDaemon runs one autonomous fast-tick background pass (invoked by launchd every 15m or manually).
func cmdDaemon(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	daemonMode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
	force := fl.force
	explain := fl.explain
	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "--force":
			force = true
		case a == "--explain":
			explain = true
		case a == "--mode" && i+1 < len(fl.subArgs):
			i++
			daemonMode = config.NormalizeScheduleMode(fl.subArgs[i])
		case strings.HasPrefix(a, "--mode="):
			daemonMode = config.NormalizeScheduleMode(strings.TrimPrefix(a, "--mode="))
		}
	}

	if explain {
		cfgCopy := *cfg
		cfgCopy.Schedule.Mode = daemonMode
		decs, err := explainDaemonPolicy(ctx, &cfgCopy, store, execRunner, brew)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup daemon --explain: %v\n", err)
			return 1
		}
		if fl.jsonOut {
			return printJSON(decs)
		}
		fmt.Print(automate.FormatPolicyExplain(decs))
		return 0
	}

	_, _ = automate.RotateDaemonLog(filepath.Join(cfg.LogDir, "daemon.log"), automate.DefaultDaemonLogMaxBytes)

	now := time.Now()
	if daemonMode == "off" && !force {
		return 0
	}

	lock, err := store.AcquireLock()
	if err != nil {
		fmt.Printf("[%s] macup daemon: skipped (%v)\n", now.Format(time.RFC3339), err)
		return 0
	}
	defer lock.Release()

	ds, _ := store.LoadDaemonState()
	rules, _ := store.LoadRules()
	prevPending, _ := store.LoadPending()

	// Ultra-fast (~5ms, 0-subprocess) no-op fast-tick exit when nothing is due and no casks are staged.
	scEffective := cfg.Schedule
	scEffective.Mode = daemonMode
	scanDue, _, dueReason := automate.ShouldRunScan(now, scEffective, ds, force)
	hasStaged := daemonMode == "smart-apply" && len(ds.StagedCasks) > 0
	if !force && !scanDue && !hasStaged {
		ds.LastTickAt = now
		_ = store.SaveDaemonState(ds)
		return 0
	}

	// Probe TCC-free macOS SystemContext & evaluate guards.
	guard := automate.EvaluateGuards(ctx, execRunner, scEffective)
	if ds.WasOffline && guard.Online {
		ds.ResetBackoff()
		scanDue, _, dueReason = automate.ShouldRunScan(now, scEffective, ds, force)
	}
	if !force && !guard.Allowed {
		delay := ds.RecordBackoff(now, guard.Reason, !guard.Online)
		ds.LastTickAt = now
		_ = store.SaveDaemonState(ds)
		if prevPending == nil {
			prevPending = &state.PendingStatus{}
		}
		prevPending.RecordGuardSkip(daemonMode, guard.Reason, now)
		_ = store.SavePending(prevPending)
		fmt.Printf("[%s] macup daemon (%s): skipped by guard — %s (backoff %s)\n", now.Format(time.RFC3339), daemonMode, guard.Reason, delay)
		return 0
	}
	ds.ResetBackoff()
	ds.LastTickAt = now

	fmt.Printf("[%s] macup daemon starting (mode=%s, reason=%s)\n", now.Format(time.RFC3339), daemonMode, dueReason)

	var (
		stagedApplied []state.Change
		rolledBackAll []string
		failuresAll   []string
	)

	// 1. Opportunistic app-quit apply for staged pure-.app casks (5m hysteresis or immediate when screen-locked).
	// Re-verify Smart Rules (snooze / manual-only), ignore_casks, and fresh Homebrew 7 catalog policy before apply!
	if daemonMode == "smart-apply" && brew != nil && len(ds.StagedCasks) > 0 && (force || guard.ApplyAllowed) {
		cat := providers.LoadBrew7Catalog()
		readyCasks := automate.UpdateStagedCasks(now, ds, guard.Context.RunningApps, cfg.Schedule.AppQuitGraceMin, guard.ScreenLocked)
		for _, sc := range readyCasks {
			rk := state.RuleKey("cask", sc.Token)
			if cfg.IsIgnored(cfg.IgnoreCasks, sc.Token) ||
				(rules != nil && (rules.IsSnoozed(rk, sc.NewVer, now) || rules.PolicyFor(rk) == state.PolicyManualOnly)) {
				delete(ds.StagedCasks, sc.Token)
				continue
			}
			// Re-verify fresh Brew 7 metadata so a newly added pkg/sudo/major-bump never slips through.
			if cat != nil {
				if meta, ok := cat.Casks[strings.ToLower(sc.Token)]; ok {
					dec := automate.EvaluatePolicy(automate.PolicyInput{
						Name: sc.Token, Kind: "cask", OldVer: sc.OldVer, NewVer: meta.Version,
						NeedsSudo: meta.NeedsSudo, RunningApp: false, PureAppSafe: meta.PureAppSafe,
						Deprecated: meta.Deprecated, Disabled: meta.Disabled,
						Schedule: cfg.Schedule, Rules: rules, Daemon: ds, Now: now,
					})
					if dec.Action != automate.ActionAutoApply {
						delete(ds.StagedCasks, sc.Token)
						continue
					}
				}
			}
			applied, rb, aerr := automate.ApplyStagedCask(ctx, execRunner, store, brew.Prefix, brew.Bin, "", sc, cfg.Schedule.RollbackRetentionDays, ds, now)
			if applied {
				stagedApplied = append(stagedApplied, state.Change{
					Group: "Casks", Name: sc.Token, Old: sc.OldVer, New: sc.NewVer,
					Display: fmt.Sprintf("%s %s -> %s", sc.Token, sc.OldVer, sc.NewVer), AutoApplied: true,
				})
				fmt.Printf("[%s] macup daemon: staged cask auto-applied %s (%s -> %s)\n", time.Now().Format(time.RFC3339), sc.Token, sc.OldVer, sc.NewVer)
			} else if rb {
				rolledBackAll = append(rolledBackAll, sc.Token)
				fmt.Printf("[%s] macup daemon: staged cask %s rolled back (%v)\n", time.Now().Format(time.RFC3339), sc.Token, aerr)
			}
		}
	}

	// 2. Full scan or smart-apply pass when due (or forced).
	pending := prevPending
	if scanDue || force {
		if brew != nil {
			if healed := automate.HealStaleBrewLocks(brew.Prefix, 30*time.Minute, now); len(healed) > 0 {
				fmt.Printf("[%s] macup daemon: healed stale brew locks: %s\n", time.Now().Format(time.RFC3339), strings.Join(healed, ", "))
			}
		}

		effectiveRunMode := daemonMode
		if effectiveRunMode == "smart-apply" && !guard.ApplyAllowed && !force {
			fmt.Printf("[%s] macup daemon: %s — running prefetch-only this tick\n", time.Now().Format(time.RFC3339), guard.ApplyReason)
			effectiveRunMode = "prefetch"
		}

		if effectiveRunMode == "prefetch" {
			var plan *state.PrefetchPlan
			pending, plan = providers.RunPrefetchPlan(ctx, cfg, execRunner, brew, rules)
			pending.Mode = daemonMode
			pending.SkippedReason = ""
			if len(stagedApplied) > 0 {
				pending.AutoAppliedRecent = append(stagedApplied, pending.AutoAppliedRecent...)
				pending.LastAutonomousAt = now
			}
			_ = store.SavePlan(plan)
			_ = store.SavePending(pending)
			ds.LastScanAt = now
			fmt.Printf("[%s] macup daemon prefetch complete: %d pending (%d cached)\n",
				time.Now().Format(time.RFC3339), pending.TotalPending, pending.PrefetchedCount)
		} else {
			rec, runPending, runRB := runDaemonSmartApply(ctx, cfg, store, execRunner, brew, rules, ds, guard, now)
			rolledBackAll = append(rolledBackAll, runRB...)
			if rec != nil {
				failuresAll = append(failuresAll, rec.Failures...)
			}
			if len(stagedApplied) > 0 {
				runPending.AutoAppliedRecent = append(stagedApplied, runPending.AutoAppliedRecent...)
				runPending.LastAutonomousAt = now
			}
			if len(rolledBackAll) > 0 {
				runPending.LastRollbackNote = strings.Join(rolledBackAll, ", ") + " rolled back & quarantined"
			}
			pending = runPending
			_ = store.SavePending(pending)
			ds.LastScanAt = now
			ds.LastApplyAt = now
		}
	} else if len(stagedApplied) > 0 || len(rolledBackAll) > 0 {
		if pending == nil {
			pending = &state.PendingStatus{CheckedAt: now, Mode: daemonMode}
		}
		if len(stagedApplied) > 0 {
			pending.AutoAppliedRecent = append(stagedApplied, pending.AutoAppliedRecent...)
			pending.LastAutonomousAt = now
		}
		if len(rolledBackAll) > 0 {
			pending.LastRollbackNote = strings.Join(rolledBackAll, ", ") + " rolled back & quarantined"
		}
		_ = store.SavePending(pending)
	}

	if pending != nil {
		pending.StagedReady = stagedTokens(ds)
		_ = store.SavePending(pending)
	}

	// 3. Weekly idle hygiene (prune expired rollbacks & snoozes once per 7d when idle).
	if automate.ShouldRunWeeklyHygiene(now, ds, guard.IsIdleWindow) {
		store.PruneExpiredRollbacks(now)
		if rules != nil && rules.PruneExpired(now) > 0 {
			_ = store.SaveRules(rules)
		}
		ds.LastHygieneAt = now
	}

	// 4. Zero-spam Notification Center engine (quiet hours + SHA-256 unsnoozed dedup + policy tier).
	if pending != nil {
		actionable, snoozedN := automate.FilterUnsnoozedActionable(pending, rules, now)
		pending.SnoozedCount = snoozedN
		_ = store.SavePending(pending)
		nd := automate.DecideNotification(automate.NotifyInput{
			Policy:           cfg.Schedule.NotifyPolicy,
			QuietStart:       cfg.Schedule.QuietStart,
			QuietEnd:         cfg.Schedule.QuietEnd,
			Now:              now,
			LastHash:         ds.LastNotifyHash,
			LastNotifyAt:     ds.LastNotifyAt,
			AutoAppliedCount: len(pending.AutoAppliedRecent),
			ActionableItems:  actionable,
			RolledBack:       rolledBackAll,
			Failures:         failuresAll,
		})
		if nd.Send {
			if serr := automate.SendNotification(ctx, execRunner, nd.Title, nd.Body); serr == nil {
				ds.LastNotifyHash = nd.Hash
				ds.LastNotifyAt = now
			}
		}
	}

	_ = store.SaveDaemonState(ds)
	return 0
}

func runDaemonSmartApply(
	ctx context.Context,
	cfg *config.Config,
	store *state.Store,
	execRunner *runner.ExecRunner,
	brew *providers.BrewEnv,
	rules *state.RuleSet,
	ds *state.DaemonState,
	guard automate.GuardResult,
	now time.Time,
) (*state.RunRecord, *state.PendingStatus, []string) {
	steps, _ := providers.BuildStepsForMode(ctx, cfg, execRunner, brew, true)
	sel := make(map[string]bool, len(steps))
	for _, st := range steps {
		sel[st.ID] = true
	}
	estMap := store.LoadEstimates()
	runStart := time.Now()
	diskBefore := state.FreeDiskKiB()
	logFile, logPath, lerr := store.CreateLogFile(runStart)
	if lerr != nil {
		fmt.Fprintf(os.Stderr, "macup daemon: couldn't create log: %v\n", lerr)
		return nil, &state.PendingStatus{CheckedAt: now, Mode: "smart-apply"}, nil
	}
	defer logFile.Close()

	shared := engine.NewSharedState()
	if brew != nil {
		shared.BrewBin = brew.Bin
		shared.BrewPrefix = brew.Prefix
	}
	cachedPlan, _ := store.LoadPlan()
	minAut := engine.AutonomySafe
	if guard.IsIdleWindow {
		minAut = engine.AutonomyIdleOnly
	}

	rbHooks := buildRollbackHooks(cfg, store, execRunner, brew, ds)

	checkPolicy := func(in engine.PolicyCheckInput) state.RiskAssessment {
		dec := automate.EvaluatePolicy(automate.PolicyInput{
			Name: in.Name, Kind: in.Kind, OldVer: in.OldVer, NewVer: in.NewVer,
			NeedsSudo: in.NeedsSudo, RunningApp: in.RunningApp, PureAppSafe: in.SafeCask,
			Deprecated: in.Deprecated, Disabled: in.Disabled, DependentsCount: in.DependentsCount,
			Replacement: in.Replacement, Schedule: cfg.Schedule, Rules: rules, Daemon: ds, Now: now,
		})
		a := dec.Assessment
		a.SafeForAuto = dec.Action == automate.ActionAutoApply
		a.Reason = dec.Explanation
		return a
	}

	beforeHook := rbHooks.Before
	afterHook := rbHooks.After

	rec := engine.Execute(ctx, engine.Options{
		Steps:            steps,
		Selected:         sel,
		Estimates:        estMap,
		Parallel:         true,
		MaxWorkers:       cfg.MaxParallelSteps,
		SafeMode:         true,
		MinAutonomy:      minAut,
		KeepRollbackKegs: true,
		LogWriter:        logFile,
		Shared:           shared,
		Store:            store,
		Plan:             cachedPlan,
		Rules:            rules,
		CheckPolicy:      checkPolicy,
		BeforePkgUpgrade: beforeHook,
		AfterPkgUpgrade:  afterHook,
		Config:           cfg,
		Runner:           execRunner,
		RunStart:         runStart,
	})
	rec.Trigger = "daemon"
	rec.Host = readHostName()
	rec.MacOS = readMacOSVersion()
	rec.LogPath = logPath
	rec.LogShort = state.ShortPath(logPath)
	rec.MDPath = state.ShortPath(store.LastMDPath())
	rec.DiskBeforeKiB = diskBefore
	rec.DiskAfterKiB = state.FreeDiskKiB()

	var autoApplied []state.Change
	deferredCnt := 0
	for _, st := range rec.Steps {
		automate.SyncStagedFromDeferred(ds, st.DeferredCasks, now)
		deferredCnt += len(st.DeferredCasks)
		for _, ch := range st.Changes {
			ch.AutoApplied = true
			autoApplied = append(autoApplied, ch)
		}
	}
	stagedCnt := 0
	if ds != nil {
		stagedCnt = len(ds.StagedCasks)
	}
	rolledBack := rbHooks.RolledBack()
	rec.Autonomous = &state.AutonomousSummary{
		AutoApplied:   autoApplied,
		StagedCount:   stagedCnt,
		DeferredCount: deferredCnt,
		RolledBack:    append([]string(nil), rolledBack...),
	}

	// Bug #5 fix: NEVER clobber last-run.json or flood runsKeep=20 with 0-change no-op daemon runs
	// (routine pending macOS/Sparkle warnings already persist cleanly in pending.json).
	if rec.TotalChanges > 0 || len(rec.Failures) > 0 || len(rolledBack) > 0 {
		persistRunRecord(store, rec, true)
		runPostHooks(ctx, cfg, execRunner, rec)
	}

	pending := buildPendingFromRun(rec, "smart-apply")
	if len(autoApplied) > 0 {
		pending.LastAutonomousAt = now
		pending.AutoAppliedRecent = autoApplied
	}
	fmt.Printf("[%s] macup daemon smart-apply complete: %d updated, %d pending, %d rolled back\n",
		time.Now().Format(time.RFC3339), rec.TotalChanges, pending.TotalPending, len(rolledBack))
	return rec, pending, rolledBack
}

func stagedTokens(ds *state.DaemonState) []string {
	if ds == nil || len(ds.StagedCasks) == 0 {
		return nil
	}
	out := make([]string, 0, len(ds.StagedCasks))
	for tok := range ds.StagedCasks {
		out = append(out, tok)
	}
	sort.Strings(out)
	return out
}

func isBlockedOrSnoozedDeferred(dc state.DeferredCask) bool {
	if strings.TrimSpace(dc.MinMacOS) != "" {
		return true
	}
	lowReason := strings.ToLower(dc.Reason)
	if strings.Contains(lowReason, "mdm") || strings.Contains(lowReason, "snoozed") {
		return true
	}
	for _, tag := range dc.RiskTags {
		if tag == state.TagMDMManaged || tag == state.TagMinMacOS {
			return true
		}
	}
	return false
}

func buildPendingFromRun(rec *state.RunRecord, mode string) *state.PendingStatus {
	p := &state.PendingStatus{
		CheckedAt: time.Now(),
		Mode:      mode,
	}
	if rec == nil {
		return p
	}
	seenF := make(map[string]bool)
	seenC := make(map[string]bool)
	addF := func(name string) {
		if name != "" && !seenF[name] {
			seenF[name] = true
			p.OutdatedFormulae = append(p.OutdatedFormulae, name)
		}
	}
	addC := func(name string) {
		if name != "" && !seenC[name] {
			seenC[name] = true
			p.OutdatedCasks = append(p.OutdatedCasks, name)
		}
	}
	for _, st := range rec.Steps {
		for _, dc := range st.DeferredCasks {
			if isBlockedOrSnoozedDeferred(dc) {
				continue
			}
			// Bug #3 fix: route deferred formulae vs casks accurately by EffectiveKind()!
			if dc.EffectiveKind() == "formula" {
				addF(dc.Cask)
			} else {
				addC(dc.Cask)
			}
			if dc.Cached {
				p.PrefetchedCount++
			}
			if strings.Contains(strings.ToLower(dc.Reason), "running") {
				p.DeferredRunning = append(p.DeferredRunning, dc.Cask)
			}
			if state.IsMajorBump(dc.Old, dc.New) {
				p.MajorBumps = append(p.MajorBumps, dc.Cask)
			}
		}
		// Dry-run (`macup check`) reports actionable outdated formulae/casks in brew-upgrade Details.
		if rec.DryRun && st.ID == "brew-upgrade" {
			for _, det := range st.Details {
				if rest, ok := strings.CutPrefix(det, "formula "); ok {
					if name, _, ok := strings.Cut(rest, ":"); ok {
						addF(strings.TrimSpace(name))
					}
				} else if rest, ok := strings.CutPrefix(det, "cask "); ok {
					if name, _, ok := strings.Cut(rest, ":"); ok {
						addC(strings.TrimSpace(name))
					}
				}
			}
		}
		p.SparkleUpdates += len(st.SparkleUpdates)
		for _, mu := range st.MacOSUpdates {
			if mu.IsCLT {
				p.CLTUpdates++
			} else {
				p.MacOSUpdates++
			}
		}
	}
	p.TotalPending = len(p.OutdatedFormulae) + len(p.OutdatedCasks) + p.SparkleUpdates + p.MacOSUpdates + p.CLTUpdates
	p.EstApplySec = len(p.OutdatedCasks)*5 + len(p.OutdatedFormulae)*3
	return p
}
