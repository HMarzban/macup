package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type brewPkg struct {
	Kind      string // "formula" | "cask"
	Name      string
	Installed []string
	Current   string
	Greedy    bool
}

type brewUpgradeTracker struct {
	total         int
	doneInstall   int
	nFormulaUp    int
	nCaskUp       int
	upgraded      []string
	failed        []string
	deferred      []string
	noRecord      []string // upgraded, but cannot be rolled back
	vulnByFormula map[string]state.FormulaVuln
	holdReasons   map[string]string // formula -> why it was deferred in this run
}

func brewUpgradeStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:           "brew-upgrade",
		Name:         "Homebrew: upgrade formulae & casks",
		ShortName:    "Homebrew upgrade",
		Lane:         state.LaneBrew,
		DependsOn:    []string{"brew-update"},
		NeedsSudo:    true,
		SudoOnDemand: true,
		Autonomy:     engine.AutonomySafe,
		// A long background upgrade must not be cut off by the default ceiling.
		SafeBudget: func(s *engine.SharedState) time.Duration {
			return min(15*time.Minute+time.Duration(s.OutdatedCount())*2*time.Minute, 2*time.Hour)
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			// Only brew-update publishes the outdated list ahead of this step.
			refreshed := sc.Shared.OutdatedPublished()
			if sc.DryRun {
				reportUnsettledCasks(sc, brew)
			} else {
				reconcileBrew(ctx, sc, brew)
				defer pruneExpiredRollbacks(sc)
			}
			out, err := loadOrQueryOutdated(ctx, sc, brew)
			if err != nil {
				sc.MarkIncomplete()
				sc.SetScan(state.SourceStatus{State: state.SourceFailed, Reason: err.Error()})
				sc.AddFailedPackage(state.FailedPackage{Name: "brew outdated", Reason: err.Error()})
				sc.Warn("Couldn't list outdated Homebrew packages: " + err.Error())
				sc.AddFix("brew outdated --greedy")
				return
			}

			sc.SetScan(state.SourceStatus{State: state.SourceOK})
			cat := LoadBrew7Catalog()
			graph := LoadCellarGraph(brew.Prefix)

			// Start scoped `brew vulns` across ALL outdated formulae (including pinned/snoozed)
			// before early returns and strictly joined BEFORE Cellar mutation.
			var (
				vulnsWg      sync.WaitGroup
				scannedVulns []state.FormulaVuln
				vulnsStarted bool
				uncovered    []string
				unavailable  bool
				unconfirmed  []string
			)
			netAborted, _ := sc.NetworkAborted()
			checkVulns := sc.Config.CheckSecurityAdvisories && len(out.Formulae) > 0
			switch {
			case checkVulns && netAborted:
				sc.MarkIncomplete()
				sc.SetAdvisory(state.SourceStatus{State: state.SourceFailed, Reason: "network unavailable"})
			case sc.Config.CheckSecurityAdvisories && !checkVulns:
				sc.SetAdvisory(state.SourceStatus{State: state.SourceOK})
			}
			if checkVulns && !netAborted {
				vulnsStarted = true
				workDir := sc.NeutralWorkDir()
				outFormulae := append([]BrewOutdatedFormula(nil), out.Formulae...)
				vulnsWg.Add(1)
				go func() {
					defer vulnsWg.Done()
					scannedVulns, uncovered, unavailable, unconfirmed = scanBrewFormulaVulns(ctx, sc.Runner, brew, outFormulae, cat, workDir, newVulnsCache(resolveStateDir(sc.Store, sc.Config), sc.DryRun))
					if unavailable {
						sc.MarkIncomplete()
					}
					if note := unverifiedFixNote(scannedVulns); note != "" {
						sc.Note(note)
					}
				}()
			}
			waitVulns := func() map[string]state.FormulaVuln {
				if vulnsStarted {
					vulnsWg.Wait()
					vulnsStarted = false
					reportVulnScan(sc, brew, out.Formulae, cat, uncovered, unavailable, unconfirmed)
				}
				if len(scannedVulns) == 0 {
					return nil
				}
				m := make(map[string]state.FormulaVuln, len(scannedVulns))
				for _, fv := range scannedVulns {
					m[normalizeBrewFormulaName(fv.Formula)] = fv
				}
				return m
			}
			defer func() {
				if vulnsStarted {
					vulnsWg.Wait()
				}
			}()

			holds := make(map[string]string)
			formulae, casks := partitionBrewOutdated(ctx, sc, brew, out, cat, graph, holds)
			total := len(formulae) + len(casks)
			if total == 0 {
				waitVulns()
				if len(scannedVulns) > 0 {
					sc.SetFormulaVulns(scannedVulns)
				}
				if sc.Shared.DeferredCount() > 0 {
					sc.OK("No immediate Homebrew upgrades (remaining items deferred/snoozed)")
					sc.SetHeadline(fmt.Sprintf("%d deferred", sc.Shared.DeferredCount()))
					return
				}
				if n := pinnedOutdated(out); n > 0 {
					sc.OK(fmt.Sprintf("Nothing to upgrade; %d pinned package(s) are outdated", n))
					sc.SetHeadline(fmt.Sprintf("%d pinned", n))
					return
				}
				msg, headline := "All formulae and casks up to date", "nothing outdated"
				if !refreshed {
					sentence, short := staleIndexNote(brew.Prefix)
					msg, headline = msg+sentence, headline+short
				}
				sc.OK(msg)
				sc.SetHeadline(headline)
				return
			}

			if sc.DryRun {
				waitVulns()
				if len(scannedVulns) > 0 {
					sc.SetFormulaVulns(scannedVulns)
				}
				sc.AddPendingUpdates(total)
				for _, list := range [][]brewPkg{formulae, casks} {
					for _, p := range list {
						_, _, disp := FormatBrewVersionBump(p.Installed, p.Current)
						sc.AddDetail(fmt.Sprintf("%s %s: %s", p.Kind, p.Name, disp))
					}
				}
				msg := fmt.Sprintf("%d outdated (%d formulae, %d casks)", total, len(formulae), len(casks))
				sc.OK(msg)
				sc.SetHeadline(msg)
				return
			}

			primeSudoForCasks(ctx, sc, brew, casks, cat)

			// 1. Sliding-window fetch pool: casks FIRST, skipping packages already confirmed
			//    pre-fetched in a fresh validated PrefetchPlan!
			planReused := sc.Shared.GetExtra("brew_plan_reused") == "1" && sc.Plan != nil
			fetchQueue := make([]brewPkg, 0, total)
			skippedPrefetch := 0
			appendIfNeeded := func(pkgs []brewPkg) {
				for _, p := range pkgs {
					if planReused && sc.Plan.Fetched[p.Kind+":"+p.Name] {
						skippedPrefetch++
						continue
					}
					fetchQueue = append(fetchQueue, p)
				}
			}
			appendIfNeeded(casks)
			appendIfNeeded(formulae)
			if skippedPrefetch > 0 {
				sc.Logf("   reusing %d pre-fetched downloads from fresh prefetch plan", skippedPrefetch)
			}

			var fetchTimedOut, fetchFailed []string
			if len(fetchQueue) > 0 {
				fetchTimedOut, fetchFailed = fetchPool(ctx, sc, brew, fetchQueue)
			}
			fetchFailSet := make(map[string]bool, len(fetchTimedOut)+len(fetchFailed))
			for _, n := range fetchTimedOut {
				fetchFailSet[n] = true
			}
			for _, n := range fetchFailed {
				fetchFailSet[n] = true
			}
			if len(fetchTimedOut) > 0 {
				sc.Warn(fmt.Sprintf("Download timed out after %ds for %s; retried during install", sc.Config.FetchTimeoutSec, strings.Join(fetchTimedOut, ", ")))
			}
			if len(fetchFailed) > 0 {
				sc.Warn(fmt.Sprintf("Download failed for %s; retried during install", strings.Join(fetchFailed, ", ")))
			}
			if ctx.Err() != nil {
				sc.RecordStopped(nil, brewNames(formulae, casks))
				return
			}

			// Join `brew vulns` strictly BEFORE Cellar mutation so installed versions are accurate.
			vulnByFormula := waitVulns()
			tr := &brewUpgradeTracker{total: total, vulnByFormula: vulnByFormula, holdReasons: holds}

			// 2. Formulae (safe-mode policy deferral + rollback keg preservation + upgrade).
			if sc.SafeMode && len(formulae) > 0 {
				formulae = deferSafeModeFormulae(sc, formulae, cat, graph, fetchFailSet, tr)
			}
			if len(formulae) > 0 {
				upgradeBrewFormulae(ctx, sc, brew, formulae, heldBrewFormulae(out, formulae, tr), cat, graph, tr)
			}

			// Mark cleanly upgraded formulae as resolved before persisting FormulaVulns.
			if len(scannedVulns) > 0 {
				upSet := make(map[string]bool, len(tr.upgraded))
				for _, u := range tr.upgraded {
					upSet[normalizeBrewFormulaName(u)] = true
				}
				for i := range scannedVulns {
					if upSet[normalizeBrewFormulaName(scannedVulns[i].Formula)] {
						scannedVulns[i].ResolvedInRun = true
					}
				}
				sc.SetFormulaVulns(scannedVulns)
			}

			// 3. Casks (safe-mode deferral w/ rich risk & PureAppSafe metadata / running-app guard / local sudo detection).
			if ctx.Err() != nil {
				sc.RecordStopped(nil, brewNames(casks))
			} else if len(casks) > 0 {
				upgradeBrewCasks(ctx, sc, brew, casks, cat, fetchFailSet, tr)
			}

			// Background runs hold back what they cannot record; a manual run says so.
			if !sc.SafeMode && sc.Store != nil && len(tr.noRecord) > 0 {
				sc.WarnNoRetry(NoRollbackWarning(tr.noRecord))
			}

			// Invalidate plan.json after any mutating package upgrade so stale plans are never reused.
			if len(tr.upgraded) > 0 && sc.Store != nil {
				_ = sc.Store.InvalidatePlan()
			}

			if len(tr.upgraded) > 0 {
				sc.OK(fmt.Sprintf("Upgraded %d/%d: %s", len(tr.upgraded), total, strings.Join(tr.upgraded, ", ")))
			} else if len(tr.deferred) > 0 && len(tr.failed) == 0 {
				sc.OK(fmt.Sprintf("Pre-fetched & deferred %d: %s", len(tr.deferred), strings.Join(tr.deferred, ", ")))
			}
			sc.SetHeadline(formatBrewUpgradeHeadline(tr))
		},
	}
}

func loadOrQueryOutdated(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) (*BrewOutdatedJSON, error) {
	if cached := sc.Shared.GetExtra("brew_outdated_json"); cached != "" {
		var out BrewOutdatedJSON
		if json.Unmarshal([]byte(cached), &out) == nil {
			return &out, nil
		}
	}
	out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks)
	if err != nil {
		return nil, err
	}
	publishOutdated(sc, out)
	return out, nil
}

func deferBrewPkg(sc *engine.StepContext, tr *brewUpgradeTracker, item state.DeferredCask, note, fix string) {
	sc.Shared.MarkDeferred(item.EffectiveKind(), item.Cask)
	sc.AddDeferredCask(item)
	if note != "" {
		sc.Note(note)
	}
	if fix != "" {
		sc.AddFix(fix)
	}
	if tr != nil {
		tr.deferred = append(tr.deferred, item.Cask)
		tr.doneInstall++
	}
}

// NoRollbackWarning names upgrades that were applied with nothing to undo them.
func NoRollbackWarning(names []string) string {
	return "Upgraded without a rollback record, so cannot be rolled back: " + strings.Join(names, ", ")
}

func finalizeFormulaUpgrade(sc *engine.StepContext, f brewPkg, cat *Brew7Catalog, graph *CellarGraph, tr *brewUpgradeTracker, rolledBack bool, note string) {
	if rolledBack {
		sc.AddFailedPackage(failedBrewPkg(f, "rolled back: "+fallbackStr(note, "health check failed")))
		sc.Shared.RecordRolledBack(f.Name)
		tr.failed = append(tr.failed, f.Name)
		sc.Warn(fmt.Sprintf("%s rolled back after verification failure: %s", f.Name, fallbackStr(note, "health check failed")))
		return
	}
	recordBrewChangeWithVuln(sc, f, cat, graph, tr.vulnByFormula)
	tr.upgraded = append(tr.upgraded, f.Name)
	tr.nFormulaUp++
}

func partitionBrewOutdated(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, out *BrewOutdatedJSON, cat *Brew7Catalog, graph *CellarGraph, holds map[string]string) (formulae, casks []brewPkg) {
	greedyMode := config.NormalizeGreedyCasks(sc.Config.GreedyCasks)
	nonGreedyCasks := loadNonGreedyCaskSet(ctx, sc.Runner, brew.Bin, greedyMode, out.Casks, cat)

	now := time.Now()
	curMacOS := currentMacOSVersion(ctx, sc.Runner)
	enforceInteractiveSnooze := !sc.SafeMode && !sc.IncludeSnoozed && sc.Rules != nil

	var running automate.RunningSet
	if sc.DryRun && len(out.Casks) > 0 {
		running = automate.DetectRunningApps(ctx, sc.Runner)
	}
	cls := ClassifyBrewOutdated(BrewClassifyInput{
		Graph:          graph,
		Running:        running,
		Outdated:       out,
		Config:         sc.Config,
		Brew:           brew,
		Catalog:        cat,
		Rules:          sc.Rules,
		CurMacOS:       curMacOS,
		NonGreedyCasks: nonGreedyCasks,
		Now:            now,
	})

	daemonState := brewDaemonState(sc)
	if sc.DryRun {
		recordBrewImpacts(ctx, sc, brew, cls, daemonState)
	}
	for _, f := range cls.Formulae {
		if f.SkipReason == BrewSkipPinned {
			notePinned(sc, f)
			continue
		}
		// Safe mode defers every quarantined version through the risk policy.
		if !sc.SafeMode && failedHealthCheck(daemonState, f.Name, f.NewVer) {
			holds[f.Name] = "quarantined"
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:   f.Name,
				Kind:   "formula",
				Old:    f.OldVer,
				New:    f.NewVer,
				Reason: "quarantined: this version failed its health check; waiting for a newer release",
			}, fmt.Sprintf("Skipping quarantined formula %s (%s -> %s); it failed its health check", f.Name, f.OldVer, f.NewVer), "brew upgrade --formula "+f.Name)
			continue
		}
		if enforceInteractiveSnooze && f.Snoozed {
			holds[f.Name] = "snoozed"
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:   f.Name,
				Kind:   "formula",
				Old:    f.OldVer,
				New:    f.NewVer,
				Reason: "snoozed by user rule",
			}, fmt.Sprintf("Skipping snoozed formula %s (%s -> %s)", f.Name, f.OldVer, f.NewVer), "")
			continue
		}
		noteQuarantineRetry(sc, daemonState, "formula", f.Name, f.NewVer)
		formulae = append(formulae, brewPkg{Kind: "formula", Name: f.Name, Installed: f.Installed, Current: f.Current})
	}
	casks = partitionClassifiedCasks(sc, cls.Casks, enforceInteractiveSnooze)
	return formulae, casks
}

func deferSafeModeFormulae(sc *engine.StepContext, formulae []brewPkg, cat *Brew7Catalog, graph *CellarGraph, fetchFailSet map[string]bool, tr *brewUpgradeTracker) []brewPkg {
	var safe []brewPkg
	now := time.Now()
	for _, f := range formulae {
		oldV, newV, _ := FormatBrewVersionBump(f.Installed, f.Current)
		var fmeta Brew7FormulaMeta
		if cat != nil {
			fmeta = cat.Formulae[f.Name]
		}
		depsCount := 0
		if graph != nil {
			depsCount = graph.DependentsCount(f.Name)
		}

		if sc.Rules != nil && sc.Rules.IsSnoozed(state.RuleKey("formula", f.Name), newV, now) {
			tr.hold(f.Name, "snoozed")
			deferBrewPkg(sc, tr, state.DeferredCask{
				Cask:            f.Name,
				Kind:            "formula",
				Old:             oldV,
				New:             newV,
				Reason:          "snoozed by user rule",
				Cached:          !fetchFailSet[f.Name],
				DependentsCount: depsCount,
				Replacement:     fmeta.Replacement,
			}, "", "")
			continue
		}

		assessment := sc.AssessUpdate(engine.PolicyCheckInput{
			Kind:            "formula",
			Name:            f.Name,
			OldVer:          oldV,
			NewVer:          newV,
			Deprecated:      fmeta.Deprecated,
			Disabled:        fmeta.Disabled,
			DependentsCount: depsCount,
			Replacement:     fmeta.Replacement,
		})
		if !assessment.SafeForAuto {
			tr.hold(f.Name, assessment.Reason)
			dc := state.DeferredCask{
				Cask:            f.Name,
				Kind:            "formula",
				Old:             oldV,
				New:             newV,
				Reason:          assessment.Reason,
				Cached:          !fetchFailSet[f.Name],
				RiskTier:        assessment.Tier,
				RiskTags:        assessment.Tags,
				DependentsCount: depsCount,
				Replacement:     fmeta.Replacement,
			}
			if tr != nil {
				if fv, ok := tr.vulnByFormula[normalizeBrewFormulaName(f.Name)]; ok && fv.HasHighOrCriticalFix() {
					dc.SecuritySeverity = fv.MaxSeverity
					dc.SecurityCVEs = fv.CVEs()
					dc.AdvisoryURL = fv.AdvisoryURL
				}
			}
			deferBrewPkg(sc, tr, dc, fmt.Sprintf("Deferred formula %s (%s -> %s; %s)", f.Name, oldV, newV, assessment.Reason), "brew upgrade --formula "+f.Name)
			continue
		}
		safe = append(safe, f)
	}
	return safe
}

func brewFormulaUpgradeEnv(sc *engine.StepContext) []string {
	env := []string{"SUDO_ASKPASS=/usr/bin/false"}
	if sc.SafeMode || sc.KeepRollbackKegs || (sc.Config != nil && sc.Config.Schedule.RollbackRetentionDays > 0) {
		env = append(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}
	return env
}

func newBrewTxManager(sc *engine.StepContext, brew *BrewEnv, cat *Brew7Catalog) *automate.TxManager {
	retention := 0
	greedy := "auto-updates"
	if sc.Config != nil {
		retention = sc.Config.Schedule.RollbackRetentionDays
		greedy = sc.Config.GreedyCasks
	}
	if sc.SafeMode && retention <= 0 {
		retention = 7
	}
	return &automate.TxManager{
		Store:         sc.Store,
		Runner:        sc.Runner,
		BrewPrefix:    brew.Prefix,
		BrewBin:       brew.Bin,
		RetentionDays: retention,
		DaemonState:   sc.DaemonState,
		TrustTeamID:   sc.TrustTeamID,
		GreedyCasks:   greedy,
		LookupCask:    LookupCaskFunc(cat, brew),
	}
}

func scNetworkAbortedFn(sc *engine.StepContext) func() bool {
	return func() bool {
		return sc != nil && sc.NetworkGate != nil && sc.NetworkGate.HasOutageFailure()
	}
}

func upgradeBrewFormulae(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, formulae []brewPkg, held map[string]string, cat *Brew7Catalog, graph *CellarGraph, tr *brewUpgradeTracker) {
	upgradeEnv := brewFormulaUpgradeEnv(sc)
	pkgByName := make(map[string]brewPkg, len(formulae))
	targets := make([]automate.FormulaTarget, 0, len(formulae))
	for _, f := range formulae {
		if !IsValidBrewToken(f.Name) {
			continue
		}
		oldV, newV, _ := FormatBrewVersionBump(f.Installed, f.Current)
		pkgByName[f.Name] = f
		targets = append(targets, automate.FormulaTarget{Name: f.Name, OldVer: oldV, NewVer: newV})
	}
	if len(targets) == 0 {
		return
	}

	tx := newBrewTxManager(sc, brew, cat)
	watch := newFormulaWatch(targets)
	res := tx.UpgradeFormulae(ctx, automate.FormulaUpgradeReq{
		Targets:          targets,
		Batch:            sc.Config.BatchBrewFormulae && len(targets) > 1,
		KeepRollbackKegs: sc.SafeMode || sc.KeepRollbackKegs,
		IsNetworkAborted: scNetworkAbortedFn(sc),
		ExtraEnv:         upgradeEnv,
		Held:             held,
		RequireRollback:  sc.SafeMode,
		QueryPlan:        automate.BrewDryRunPlan(sc.Runner, brew.Bin, sc.NeutralWorkDir(), upgradeEnv),
		BrewExec: func(c context.Context, args, env []string) (string, int, bool) {
			r := sc.RunMutation(c, runner.CmdSpec{Name: brew.Bin, Args: args, Env: env, OnLine: watch.line})
			return r.Output, r.ExitCode, r.TimedOut
		},
		BatchBrewExec: func(c context.Context, args, env []string) (string, int, bool) {
			names := make([]string, len(targets))
			for i, target := range targets {
				names[i] = target.Name
			}
			before := tr.doneInstall
			count := countFinishedFormulae(names, func(done int, name string) {
				sc.SetProgress(engine.Progress{Current: before + done, Total: tr.total, Label: "Upgrading formulae", Active: []string{name}})
			})
			both := func(line string) { watch.line(line); count(line) }
			r := sc.RunMutation(c, runner.CmdSpec{Name: brew.Bin, Args: args, Env: env, OnLine: both})
			return r.Output, r.ExitCode, r.TimedOut
		},
		QueryStillOutdated: func(c context.Context) (map[string]bool, error) {
			after, err := queryBrewOutdated(c, sc.Runner, brew.Bin, "none")
			if err != nil {
				return nil, err
			}
			still := make(map[string]bool, len(after.Formulae))
			for _, af := range after.Formulae {
				still[af.Name] = true
			}
			return still, nil
		},
		OnProgress: func(name, label string) {
			sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: label, Active: []string{name}})
		},
		OnLog: func(msg string) { sc.Log(msg) },
	})

	for _, d := range res.Dropped {
		var tags []state.RiskTag
		if len(d.Blockers) > 0 {
			tags = []state.RiskTag{state.TagHeldDependency}
		}
		deferBrewPkg(sc, tr, state.DeferredCask{
			Cask:     d.Name,
			Kind:     "formula",
			Old:      d.OldVer,
			New:      d.NewVer,
			Reason:   d.Reason,
			Cached:   true,
			RiskTags: tags,
		}, fmt.Sprintf("Deferred formula %s (%s -> %s; %s)", d.Name, d.OldVer, d.NewVer, d.Reason), "brew upgrade --dry-run --formula "+d.Name)
	}

	for _, o := range res.Outcomes {
		if o.Err != nil {
			sc.MarkIncomplete()
		}
		f, ok := pkgByName[o.Name]
		if o.Extra {
			// Homebrew changed this one along with a requested formula.
			f, ok = brewPkg{Kind: "formula", Name: o.Name, Installed: []string{o.OldVer}, Current: o.NewVer}, true
			tr.total++
		}
		if !ok {
			continue
		}
		tr.doneInstall++
		switch {
		case o.RolledBack:
			finalizeFormulaUpgrade(sc, f, cat, graph, tr, true, o.RollbackNote)
		case o.RollbackNote != "":
			tr.failed = append(tr.failed, f.Name)
			sc.AddFailedPackage(failedBrewPkg(f, "verification failed: "+o.RollbackNote))
			sc.Warn(fmt.Sprintf("%s verification failed: %s", f.Name, o.RollbackNote))
		case o.Upgraded:
			finalizeFormulaUpgrade(sc, f, cat, graph, tr, false, "")
			if o.NoRecord {
				tr.noRecord = append(tr.noRecord, f.Name)
			}
		case ctx.Err() == nil:
			tr.failed = append(tr.failed, f.Name)
			sc.AddFailedPackage(failedBrewPkg(f, fallbackStr(o.ErrorTriage.Summary, "upgrade failed")))
			sc.Warn(o.ErrorTriage.Summary)
			sc.AddFix(fallbackStr(o.ErrorTriage.FixHint, "brew upgrade --formula "+f.Name))
		}
	}
	if ctx.Err() != nil {
		recordStoppedFormulae(ctx, sc, brew, targets, res, watch, func(name string) {
			finalizeFormulaUpgrade(sc, pkgByName[name], cat, graph, tr, false, "")
		})
	}
}

func formatBrewUpgradeHeadline(tr *brewUpgradeTracker) string {
	var hl string
	switch {
	case len(tr.upgraded) == 0 && len(tr.deferred) > 0:
		hl = fmt.Sprintf("%d deferred (cached): %s", len(tr.deferred), strings.Join(tr.deferred, ", "))
	case len(tr.upgraded) == 0:
		hl = "nothing upgraded"
	case len(tr.upgraded) <= 3:
		hl = fmt.Sprintf("%d upgraded: %s", len(tr.upgraded), strings.Join(tr.upgraded, ", "))
	default:
		var bp []string
		if tr.nFormulaUp > 0 {
			bp = append(bp, plural(tr.nFormulaUp, "formula", "formulae"))
		}
		if tr.nCaskUp > 0 {
			bp = append(bp, plural(tr.nCaskUp, "cask", "casks"))
		}
		hl = fmt.Sprintf("%d upgraded (%s)", len(tr.upgraded), strings.Join(bp, ", "))
	}
	if len(tr.upgraded) > 0 && len(tr.deferred) > 0 {
		hl += fmt.Sprintf(" · %d deferred", len(tr.deferred))
	}
	if len(tr.failed) > 0 {
		hl += fmt.Sprintf(", %d failed: %s", len(tr.failed), strings.Join(tr.failed, ", "))
	}
	return hl
}

func recordBrewChange(sc *engine.StepContext, p brewPkg, cat *Brew7Catalog, graph *CellarGraph) {
	recordBrewChangeWithVuln(sc, p, cat, graph, nil)
}

func recordBrewChangeWithVuln(sc *engine.StepContext, p brewPkg, cat *Brew7Catalog, graph *CellarGraph, vulnByFormula map[string]state.FormulaVuln) {
	sc.Shared.MarkBrewUpgraded(p.Name)
	oldV, newV, disp := FormatBrewVersionBump(p.Installed, p.Current)
	group := "Formulae"
	var depsCount int
	if p.Kind == "cask" {
		group = "Casks"
		if p.Greedy {
			group = "Greedy casks"
		}
	} else if graph != nil {
		depsCount = graph.DependentsCount(p.Name)
	}
	assess := sc.AssessUpdate(engine.PolicyCheckInput{
		Kind:            p.Kind,
		Name:            p.Name,
		OldVer:          oldV,
		NewVer:          newV,
		DependentsCount: depsCount,
	})
	ch := state.Change{
		Group:    group,
		Name:     p.Name,
		Old:      oldV,
		New:      newV,
		Display:  fmt.Sprintf("%s %s", p.Name, disp),
		RiskTier: assess.Tier,
		RiskTags: assess.Tags,
	}
	if p.Kind == "formula" && len(vulnByFormula) > 0 {
		if fv, ok := vulnByFormula[normalizeBrewFormulaName(p.Name)]; ok && fv.FixAvailable && fv.MaxSeverity.IsHighOrCritical() {
			ch.SecurityFix = true
			ch.FixedCVEs = fv.CVEs()
		}
	}
	sc.AddChange(ch)
}
