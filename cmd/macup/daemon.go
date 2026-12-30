package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// explainDaemonPolicy evaluates every currently outdated Homebrew formula & cask through
// providers.ExplainBrewPolicy plus active non-Brew Autopilot steps without mutating the system.
func explainDaemonPolicy(ctx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner, brew *providers.BrewEnv) ([]automate.PolicyDecision, error) {
	now := time.Now()
	rules, err := store.LoadRules()
	if err != nil {
		return nil, err
	}
	ds, err := store.LoadDaemonState()
	if err != nil {
		return nil, err
	}

	decisions, err := providers.ExplainBrewPolicy(ctx, cfg, store, r, brew, rules, ds, now)
	if err != nil {
		return nil, err
	}

	activeSteps, _ := providers.BuildStepsForMode(ctx, cfg, r, brew, true)
	if brew == nil && len(activeSteps) == 0 {
		return nil, fmt.Errorf("Homebrew not found")
	}
	decisions = append(decisions, explainNonBrewSteps(activeSteps, cfg.Schedule.Mode)...)
	return decisions, nil
}

func explainNonBrewSteps(activeSteps []*engine.Step, rawMode string) []automate.PolicyDecision {
	mode := config.NormalizeScheduleMode(rawMode)
	var safeSteps, idleSteps []string
	interactiveCount := 0
	for _, st := range activeSteps {
		if st == nil || st.ID == "brew-update" || st.ID == "brew-upgrade" || st.ID == "brew-cleanup" {
			continue
		}
		eff := st.Autonomy
		if eff > engine.AutonomySafe || st.NeedsSudo {
			eff = engine.AutonomyInteractiveOnly
		}
		switch eff {
		case engine.AutonomySafe:
			safeSteps = append(safeSteps, st.ID)
		case engine.AutonomyIdleOnly:
			idleSteps = append(idleSteps, st.ID)
		default:
			interactiveCount++
		}
	}

	var out []automate.PolicyDecision
	modePrefix := ""
	autoAct := automate.ActionAutoApply
	switch mode {
	case "smart-apply":
		autoAct = automate.ActionAutoApply
	case "off":
		autoAct = automate.ActionDefer
		modePrefix = "autopilot off; "
	default:
		autoAct = automate.ActionDefer
		modePrefix = "prefetch mode; "
	}

	for _, id := range safeSteps {
		out = append(out, automate.PolicyDecision{
			Name:        id,
			Kind:        "step",
			Action:      autoAct,
			Assessment:  state.RiskAssessment{Tier: state.RiskLow, SafeForAuto: mode == "smart-apply", Reason: "safe step"},
			Explanation: modePrefix + "Safe (anytime; no offline rollback)",
		})
	}
	for _, id := range idleSteps {
		out = append(out, automate.PolicyDecision{
			Name:        id,
			Kind:        "step",
			Action:      autoAct,
			Assessment:  state.RiskAssessment{Tier: state.RiskMedium, SafeForAuto: mode == "smart-apply", Reason: "idle-only step"},
			Explanation: modePrefix + "IdleOnly (idle >=5m / locked; no offline rollback)",
		})
	}
	if interactiveCount > 0 {
		out = append(out, automate.PolicyDecision{
			Name:        "interactive-only",
			Kind:        "step",
			Action:      automate.ActionDefer,
			Assessment:  state.RiskAssessment{Tier: state.RiskHigh, SafeForAuto: false, Reason: "interactive-only"},
			Explanation: fmt.Sprintf("%d InteractiveOnly step(s) skipped in background", interactiveCount),
		})
	}
	return out
}

// cmdDaemon runs one autonomous fast-tick background pass (invoked by launchd every 15m or manually).
func cmdDaemon(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	if fl.dryRun && !fl.explain {
		fmt.Fprintln(os.Stderr, "macup daemon: use --explain to preview a run")
		return 2
	}
	daemonMode := cfg.Team.EffectiveMode(cfg.Schedule.Mode)
	force := fl.force
	explain := fl.explain
	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "--force":
			force = true
		case a == "--explain":
			explain = true
		case a == "--mode" || strings.HasPrefix(a, "--mode="):
			val, _ := consumeFlagVal(fl.subArgs, &i, "--mode")
			if err := cfg.Team.CheckMode(val); err != nil {
				fmt.Fprintln(os.Stderr, "macup daemon:", err)
				return 2
			}
			daemonMode = config.NormalizeScheduleMode(val)
		default:
			fmt.Fprintf(os.Stderr, "macup daemon: unknown argument %+q\n", a)
			return 2
		}
	}

	printConfigWarnings(os.Stderr, cfg)

	// Use the same mode for policy evaluation and execution without editing user settings.
	cfgCopy := *cfg
	cfgCopy.Schedule.Mode = daemonMode
	cfg = &cfgCopy
	if explain {
		decs, err := explainDaemonPolicy(ctx, cfg, store, execRunner, brew)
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

	brewPrefix, brewBin := "", ""
	if brew != nil {
		brewPrefix = brew.Prefix
		brewBin = brew.Bin
	}
	var cat *providers.Brew7Catalog
	loadCat := func() *providers.Brew7Catalog {
		if cat == nil {
			cat = providers.LoadBrew7Catalog()
		}
		return cat
	}
	isCoWEligible := func(tok, appName string) (bool, string) {
		if store == nil {
			return false, "store unavailable"
		}
		_, appPath := automate.ResolveInstalledCaskPath(brewPrefix, tok, appName, "")
		return automate.IsCaskSafeForCoWBackup(appPath, store.RollbacksDir())
	}

	hooks := &daemonHooks{cfg: cfg, store: store, runner: execRunner}
	// Held only once a tick has work, so an idle tick stays free of subprocesses.
	stopAwake := func() {}
	holdAwake := sync.OnceFunc(func() { stopAwake = keepAwake() })
	defer func() { stopAwake() }()
	start := time.Now()
	tickRes := automate.RunTick(ctx, automate.TickDeps{
		Config:      cfg,
		Store:       store,
		Runner:      execRunner,
		Notifier:    notifierConfigFor(cfg, store),
		Log:         os.Stdout,
		Mode:        daemonMode,
		Force:       force,
		BrewPrefix:  brewPrefix,
		BrewBin:     brewBin,
		AcquireLock: true,
		BeforeApply: func(c context.Context) error {
			holdAwake()
			return hooks.beforeApply(c)
		},
		ApplyProxyEnv: func(proxyEnv []string) {
			applyProxyEnv(execRunner, proxyEnv)
		},
		ValidateStaged: func(_ context.Context, sc state.StagedCask, rules *state.RuleSet, ds *state.DaemonState, now time.Time) (bool, string) {
			return providers.ValidateStagedCaskPolicy(cfg, brew, loadCat(), sc, rules, ds, now)
		},
		IsCoWEligible: isCoWEligible,
		RunPrefetch: func(c context.Context, rules *state.RuleSet) automate.TickPrefetchResult {
			holdAwake()
			pfPending, plan := providers.RunPrefetchPlan(c, cfg, execRunner, brew, rules)
			noteBrewMissing(store, pfPending, brew)
			return automate.TickPrefetchResult{Pending: pfPending, Plan: plan}
		},
		RunSmartApply: func(c context.Context, rules *state.RuleSet, ds *state.DaemonState, guard automate.GuardResult, evicted map[string]bool, now time.Time) automate.TickSmartApplyResult {
			holdAwake()
			return runDaemonSmartApply(c, cfg, store, execRunner, brew, rules, ds, guard, isCoWEligible, evicted, now, hooks)
		},
	})
	recordStagedApply(context.Background(), store, hooks, start, tickRes.StagedApplied, tickRes.StagedRolledBack)
	hooks.close(context.Background())
	return tickRes.ExitCode
}

// daemonEngineOptions holds everything that keeps an unattended run safe: safe
// mode, the autonomy floor, rollback kegs and the per-package policy.
func daemonEngineOptions(cfg *config.Config, rules *state.RuleSet, ds *state.DaemonState, guard automate.GuardResult, now time.Time) engine.Options {
	floor := engine.AutonomySafe
	if guard.IsIdleWindow {
		floor = engine.AutonomyIdleOnly
	}
	return engine.Options{
		Parallel:         true,
		MaxWorkers:       cfg.MaxParallelSteps,
		SafeMode:         true,
		MinAutonomy:      floor,
		KeepRollbackKegs: true,
		Config:           cfg,
		Rules:            rules,
		DaemonState:      ds,
		CheckPolicy: func(in engine.PolicyCheckInput) state.RiskAssessment {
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
		},
	}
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
	isCoWEligible func(tok, appName string) (bool, string),
	evictedThisTick map[string]bool,
	now time.Time,
	hooks *daemonHooks,
) automate.TickSmartApplyResult {
	steps, _ := providers.BuildStepsForMode(ctx, cfg, execRunner, brew, true)
	sel := make(map[string]bool, len(steps))
	for _, st := range steps {
		sel[st.ID] = true
	}
	estMap := store.LoadEstimates()
	runStart := time.Now()
	diskBefore := state.FreeDiskKiB()
	logFile, logPath, lerr := store.CreateDaemonLogFile(runStart)
	if lerr != nil {
		fmt.Fprintf(os.Stderr, "macup daemon: couldn't create log: %v\n", lerr)
		return automate.TickSmartApplyResult{}
	}
	defer logFile.Close()

	shared := engine.NewSharedState()
	if brew != nil {
		shared.BrewBin = brew.Bin
		shared.BrewPrefix = brew.Prefix
	}
	cachedPlan, _ := store.LoadPlan()
	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(cfg.StateDir)
	defer cleanupNeutralDir()

	opts := daemonEngineOptions(cfg, rules, ds, guard, now)
	opts.Steps, opts.Selected, opts.Estimates = steps, sel, estMap
	opts.NeutralDir, opts.LogWriter, opts.RunStart = neutralDir, logFile, runStart
	opts.Shared, opts.Store, opts.Plan, opts.Runner = shared, store, cachedPlan, execRunner
	applyNetworkOptions(&opts, execRunner)
	rec := engine.Execute(ctx, opts)
	rec.Trigger = "daemon"
	rec.Host = readHostName()
	rec.MacOS = readMacOSVersion()
	rec.LogPath = logPath
	rec.LogShort = state.ShortPath(logPath)
	rec.MDPath = state.ShortPath(store.LastMDPath())
	rec.DiskBeforeKiB = diskBefore
	rec.DiskAfterKiB = state.FreeDiskKiB()

	var autoApplied []state.Change
	var allDeferred []state.DeferredCask
	for _, st := range rec.Steps {
		allDeferred = append(allDeferred, st.DeferredCasks...)
		for _, ch := range st.Changes {
			ch.AutoApplied = true
			autoApplied = append(autoApplied, ch)
		}
	}
	for _, u := range automate.SyncStagedFromDeferred(ds, allDeferred, now, isCoWEligible, evictedThisTick) {
		fmt.Printf("[%s] macup daemon: unstaging cask %s\n", time.Now().Format(time.RFC3339), u)
	}
	stagedCnt := 0
	if ds != nil {
		stagedCnt = len(ds.StagedCasks)
	}
	rolledBack := shared.GetRolledBack()
	rec.Autonomous = &state.AutonomousSummary{
		AutoApplied:   autoApplied,
		StagedCount:   stagedCnt,
		DeferredCount: len(allDeferred),
		RolledBack:    append([]string(nil), rolledBack...),
	}

	netAborted, netCaptive := shared.NetworkAborted()
	if netAborted && rec.TotalChanges == 0 && len(rolledBack) == 0 {
		return automate.TickSmartApplyResult{
			Record:        rec,
			RolledBack:    rolledBack,
			NetworkAbort:  true,
			CaptivePortal: netCaptive,
		}
	}

	proj := triage.FromRun(rec, rules, now)
	pending := proj.ToPendingStatus(triage.PendingOpts{Mode: "smart-apply", CheckedAt: now})
	noteBrewMissing(store, pending, brew)
	if len(autoApplied) > 0 {
		pending.LastAutonomousAt = now
		pending.AutoAppliedRecent = autoApplied
	}

	// Never clobber last-run.json or flood runsKeep=20 with 0-change no-op daemon runs
	// — EXCEPT when a new security advisory (KEV / HIGH+ Brew CVE) appears so clicking macup://attention
	// opens the actual alerts rather than a stale run!
	newSecAlert := false
	if !netAborted {
		curKey := proj.SecurityKey()
		if curKey != "" {
			prev, _ := store.LoadPending()
			prevKey := triage.FromPending(prev, rules, now).SecurityKey()
			if curKey != prevKey {
				newSecAlert = true
			}
		}
	}
	if rec.TotalChanges > 0 || (!netAborted && len(rec.Failures) > 0) || len(rolledBack) > 0 || newSecAlert {
		persistRunRecord(store, rec, true)
		hooks.report(ctx, rec)
	}
	// A cancelled run scanned nothing to the end, so it has no pending count.
	if ctx.Err() != nil {
		fmt.Printf("[%s] macup daemon smart-apply interrupted: %d updated, %d rolled back\n",
			time.Now().Format(time.RFC3339), rec.TotalChanges, len(rolledBack))
	} else {
		fmt.Printf("[%s] macup daemon smart-apply complete: %d updated, %d pending, %d rolled back\n",
			time.Now().Format(time.RFC3339), rec.TotalChanges, pending.TotalPending, len(rolledBack))
	}
	return automate.TickSmartApplyResult{
		Record:        rec,
		Pending:       pending,
		RolledBack:    rolledBack,
		NetworkAbort:  netAborted,
		CaptivePortal: netCaptive,
	}
}

// noteBrewMissing marks cached Homebrew results as unchecked when this pass
// could not find the Homebrew that produced them.
func noteBrewMissing(store *state.Store, fresh *state.PendingStatus, brew *providers.BrewEnv) {
	if brew != nil || fresh == nil {
		return
	}
	prev, err := store.LoadPending()
	if err != nil || prev == nil {
		return
	}
	found := false
	for _, source := range []string{state.SourceHomebrew, state.SourceHomebrewSecurity} {
		if st := prev.Sources[source].State; st == "" || st == state.SourceNotChecked {
			continue
		}
		if fresh.Sources == nil {
			fresh.Sources = map[string]state.SourceStatus{}
		}
		fresh.Sources[source] = state.SourceStatus{State: state.SourceFailed, Reason: "Homebrew was not found by the background agent"}
		fresh.Incomplete, found = true, true
	}
	if found {
		fmt.Println("macup daemon: Homebrew was not found, its updates were not checked")
	}
}

// applyProxyEnv merges live macOS SystemConfiguration proxy variables into
// both the current process environment (for Go HTTP probes) and execRunner's base
// environment (for child CLI tools) without clobbering explicit user env overrides.
func applyProxyEnv(r *runner.ExecRunner, proxyEnv []string) {
	if len(proxyEnv) == 0 {
		return
	}
	overrides := make(map[string]string, len(proxyEnv))
	var orderedKeys []string
	for _, kv := range proxyEnv {
		k, v, ok := strings.Cut(kv, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.TrimSpace(v) == "" {
			continue
		}
		if strings.TrimSpace(os.Getenv(k)) != "" ||
			strings.TrimSpace(os.Getenv(strings.ToUpper(k))) != "" ||
			strings.TrimSpace(os.Getenv(strings.ToLower(k))) != "" {
			continue
		}
		if _, dup := overrides[k]; !dup {
			orderedKeys = append(orderedKeys, k)
		}
		overrides[k] = v
	}
	if len(overrides) == 0 {
		return
	}
	for _, k := range orderedKeys {
		_ = os.Setenv(k, overrides[k])
	}
	if r == nil {
		return
	}
	base := r.BaseEnv()
	merged := make([]string, 0, len(base)+len(orderedKeys))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && overrides[k] != "" {
			continue
		}
		merged = append(merged, kv)
	}
	for _, k := range orderedKeys {
		merged = append(merged, k+"="+overrides[k])
	}
	r.SetBaseEnv(merged)
}
