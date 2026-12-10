package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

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
	vulnByFormula map[string]state.FormulaVuln
}

func brewUpgradeStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-upgrade",
		Name:      "Homebrew: upgrade formulae & casks",
		ShortName: "Homebrew upgrade",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-update"},
		NeedsSudo: true,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			out, err := loadOrQueryOutdated(ctx, sc, brew)
			if err != nil {
				sc.Warn("Couldn't list outdated Homebrew packages: " + err.Error())
				sc.AddFix("brew outdated --greedy")
				return
			}

			cat := LoadBrew7Catalog()
			graph := LoadCellarGraph(brew.Prefix)

			// Start scoped `brew vulns` across ALL outdated formulae (including pinned/snoozed)
			// before early returns and strictly joined BEFORE Cellar mutation.
			var (
				vulnsWg      sync.WaitGroup
				scannedVulns []state.FormulaVuln
				vulnsStarted bool
			)
			netAborted, _ := sc.NetworkAborted()
			if sc.Config.CheckSecurityAdvisories && len(out.Formulae) > 0 && !netAborted {
				vulnsStarted = true
				workDir := sc.NeutralWorkDir()
				outFormulae := append([]BrewOutdatedFormula(nil), out.Formulae...)
				vulnsWg.Add(1)
				go func() {
					defer vulnsWg.Done()
					scannedVulns, _ = scanBrewFormulaVulns(ctx, sc.Runner, brew, outFormulae, cat, workDir)
				}()
			}
			waitVulns := func() map[string]state.FormulaVuln {
				if vulnsStarted {
					vulnsWg.Wait()
					vulnsStarted = false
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

			formulae, casks := partitionBrewOutdated(ctx, sc, brew, out, cat)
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
				sc.OK("All formulae and casks up to date")
				sc.SetHeadline("nothing outdated")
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
				return
			}

			// Join `brew vulns` strictly BEFORE Cellar mutation so installed versions are accurate.
			vulnByFormula := waitVulns()
			tr := &brewUpgradeTracker{total: total, vulnByFormula: vulnByFormula}

			// 2. Formulae (safe-mode policy deferral + rollback keg preservation + upgrade).
			if sc.SafeMode && len(formulae) > 0 {
				formulae = deferSafeModeFormulae(sc, formulae, cat, graph, fetchFailSet, tr)
			}
			if len(formulae) > 0 {
				upgradeBrewFormulae(ctx, sc, brew, formulae, cat, graph, tr)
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
			if len(casks) > 0 && ctx.Err() == nil {
				upgradeBrewCasks(ctx, sc, brew, casks, cat, fetchFailSet, tr)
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

func finalizeFormulaUpgrade(sc *engine.StepContext, f brewPkg, cat *Brew7Catalog, graph *CellarGraph, tr *brewUpgradeTracker, rolledBack bool, note string) {
	if rolledBack {
		sc.Shared.RecordRolledBack(f.Name)
		tr.failed = append(tr.failed, f.Name)
		sc.Warn(fmt.Sprintf("%s rolled back after verification failure: %s", f.Name, fallbackStr(note, "health check failed")))
		return
	}
	recordBrewChangeWithVuln(sc, f, cat, graph, tr.vulnByFormula)
	tr.upgraded = append(tr.upgraded, f.Name)
	tr.nFormulaUp++
}

func partitionBrewOutdated(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, out *BrewOutdatedJSON, cat *Brew7Catalog) (formulae, casks []brewPkg) {
	greedyMode := config.NormalizeGreedyCasks(sc.Config.GreedyCasks)
	nonGreedyCasks := loadNonGreedyCaskSet(ctx, sc.Runner, brew.Bin, greedyMode, out.Casks, cat)

	now := time.Now()
	curMacOS := currentMacOSVersion(ctx, sc.Runner)
	enforceInteractiveSnooze := !sc.SafeMode && !sc.IncludeSnoozed && sc.Rules != nil

	for _, f := range out.Formulae {
		if f.Pinned {
			sc.Note(fmt.Sprintf("Skipping pinned formula %s (%s)", f.Name, f.PinnedVersion))
			continue
		}
		oldV, newV, _ := FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
		if enforceInteractiveSnooze && sc.Rules.IsSnoozed(state.RuleKey("formula", f.Name), newV, now) {
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:   f.Name,
				Kind:   "formula",
				Old:    oldV,
				New:    newV,
				Reason: "snoozed by user rule",
			}, fmt.Sprintf("Skipping snoozed formula %s (%s -> %s)", f.Name, oldV, newV), "")
			continue
		}
		formulae = append(formulae, brewPkg{Kind: "formula", Name: f.Name, Installed: f.InstalledVersions, Current: f.CurrentVersion})
	}
	casks = partitionBrewOutdatedCasks(sc, brew, out.Casks, cat, greedyMode, nonGreedyCasks, curMacOS, now, enforceInteractiveSnooze)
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

func afterUpgradeCtx(ctx context.Context, sc *engine.StepContext, res runner.Result, upgradeOK bool) context.Context {
	if !upgradeOK && (engine.IsNetworkError(res.Output, res.TimedOut) ||
		(sc != nil && sc.NetworkGate != nil && sc.NetworkGate.HasOutageFailure())) {
		return engine.WithTransientFailure(ctx)
	}
	return ctx
}

func upgradeBrewFormulae(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, formulae []brewPkg, cat *Brew7Catalog, graph *CellarGraph, tr *brewUpgradeTracker) {
	upgradeEnv := brewFormulaUpgradeEnv(sc)

	upgradeOne := func(f brewPkg, label string, preCaptured bool) {
		if !IsValidBrewToken(f.Name) {
			return
		}
		tr.doneInstall++
		sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: label, Active: []string{f.Name}})
		oldV, newV, _ := FormatBrewVersionBump(f.Installed, f.Current)
		if !preCaptured && sc.BeforePkgUpgrade != nil {
			if err := sc.BeforePkgUpgrade(ctx, "formula", f.Name, oldV, newV); err != nil {
				sc.Logf("   pre-upgrade hook warning for %s: %v", f.Name, err)
			}
		}
		res := sc.RunCmdSmart(ctx, runner.CmdSpec{
			Name: brew.Bin,
			Args: []string{"upgrade", "--formula", "--", f.Name},
			Env:  upgradeEnv,
		})
		ok := res.ExitCode == 0
		if sc.AfterPkgUpgrade != nil {
			afterCtx := afterUpgradeCtx(ctx, sc, res, ok)
			if rolledBack, note := sc.AfterPkgUpgrade(afterCtx, "formula", f.Name, oldV, newV, ok); rolledBack {
				finalizeFormulaUpgrade(sc, f, cat, graph, tr, true, note)
				return
			}
		}
		if ok {
			finalizeFormulaUpgrade(sc, f, cat, graph, tr, false, "")
			return
		}
		tr.failed = append(tr.failed, f.Name)
		tri := ClassifyBrewError(f.Name, "formula", res.Output, res.ExitCode)
		sc.Warn(tri.Summary)
		sc.AddFix(fallbackStr(tri.FixHint, "brew upgrade --formula "+f.Name))
	}

	if !sc.Config.BatchBrewFormulae || len(formulae) <= 1 {
		for _, f := range formulae {
			if ctx.Err() != nil {
				return
			}
			upgradeOne(f, "Upgrading", false)
		}
		return
	}

	// Capture rollback intents pre-batch, run one batched brew upgrade, then verify concurrently.
	captured := make(map[string]bool, len(formulae))
	names := make([]string, 0, len(formulae))
	for _, f := range formulae {
		if !IsValidBrewToken(f.Name) {
			continue
		}
		names = append(names, f.Name)
		if sc.BeforePkgUpgrade != nil {
			oldV, newV, _ := FormatBrewVersionBump(f.Installed, f.Current)
			if err := sc.BeforePkgUpgrade(ctx, "formula", f.Name, oldV, newV); err != nil {
				sc.Logf("   pre-upgrade hook warning for %s: %v", f.Name, err)
			} else {
				captured[f.Name] = true
			}
		}
	}
	sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: "Upgrading formulae", Active: []string{fmt.Sprintf("%d formulae (batched)", len(names))}})
	res := sc.RunCmd(ctx, runner.CmdSpec{
		Name: brew.Bin,
		Args: append([]string{"upgrade", "--formula", "--"}, names...),
		Env:  upgradeEnv,
	})

	verifyUpgraded := func(batch []brewPkg) {
		if len(batch) == 0 {
			return
		}
		if sc.AfterPkgUpgrade == nil {
			for _, f := range batch {
				finalizeFormulaUpgrade(sc, f, cat, graph, tr, false, "")
				tr.doneInstall++
			}
			return
		}
		type verifyOutcome struct {
			pkg        brewPkg
			rolledBack bool
			note       string
		}
		outcomes := make([]verifyOutcome, len(batch))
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
					f := batch[idx]
					oldV, newV, _ := FormatBrewVersionBump(f.Installed, f.Current)
					rb, note := sc.AfterPkgUpgrade(ctx, "formula", f.Name, oldV, newV, true)
					outcomes[idx] = verifyOutcome{pkg: f, rolledBack: rb, note: note}
				}
			}()
		}
		wg.Wait()
		for _, o := range outcomes {
			tr.doneInstall++
			finalizeFormulaUpgrade(sc, o.pkg, cat, graph, tr, o.rolledBack, o.note)
		}
	}

	if res.ExitCode == 0 {
		verifyUpgraded(formulae)
		return
	}

	// Partial failure: check which formulae actually upgraded vs still outdated.
	stillOut := make(map[string]bool)
	if after, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, "none"); err == nil {
		for _, af := range after.Formulae {
			stillOut[af.Name] = true
		}
	} else {
		for _, f := range formulae {
			stillOut[f.Name] = true
		}
	}
	var upgradedBatch, retryBatch []brewPkg
	for _, f := range formulae {
		if !stillOut[f.Name] {
			upgradedBatch = append(upgradedBatch, f)
		} else {
			retryBatch = append(retryBatch, f)
		}
	}
	verifyUpgraded(upgradedBatch)
	for _, f := range retryBatch {
		if ctx.Err() != nil {
			return
		}
		upgradeOne(f, "Retrying formula", captured[f.Name])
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
