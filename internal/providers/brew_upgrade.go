package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	total       int
	doneInstall int
	nFormulaUp  int
	nCaskUp     int
	upgraded    []string
	failed      []string
	deferred    []string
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
			formulae, casks := partitionBrewOutdated(ctx, sc, brew, out, cat)
			total := len(formulae) + len(casks)
			if total == 0 {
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
				for _, f := range formulae {
					_, _, disp := FormatBrewVersionBump(f.Installed, f.Current)
					sc.AddDetail(fmt.Sprintf("formula %s: %s", f.Name, disp))
				}
				for _, c := range casks {
					_, _, disp := FormatBrewVersionBump(c.Installed, c.Current)
					sc.AddDetail(fmt.Sprintf("cask %s: %s", c.Name, disp))
				}
				sc.OK(fmt.Sprintf("%d outdated (%d formulae, %d casks)", total, len(formulae), len(casks)))
				sc.SetHeadline(fmt.Sprintf("%d outdated (%d formulae, %d casks)", total, len(formulae), len(casks)))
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

			tr := &brewUpgradeTracker{total: total}

			// 2. Formulae (safe-mode policy deferral + rollback keg preservation + upgrade).
			if sc.SafeMode && len(formulae) > 0 {
				formulae = deferSafeModeFormulae(sc, formulae, cat, graph, fetchFailSet, tr)
			}
			if len(formulae) > 0 {
				upgradeBrewFormulae(ctx, sc, brew, formulae, cat, graph, tr)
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

func partitionBrewOutdated(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, out *BrewOutdatedJSON, cat *Brew7Catalog) (formulae, casks []brewPkg) {
	greedyMode := config.NormalizeGreedyCasks(sc.Config.GreedyCasks)
	nonGreedyCasks := make(map[string]bool)
	if greedyMode != "none" && len(out.Casks) > 0 && cat == nil {
		if ng, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, "none"); err == nil {
			for _, c := range ng.Casks {
				nonGreedyCasks[c.Name] = true
			}
		}
	}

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
			sc.Shared.MarkDeferred("formula", f.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:   f.Name,
				Kind:   "formula",
				Old:    oldV,
				New:    newV,
				Reason: "snoozed by user rule",
			})
			sc.Note(fmt.Sprintf("Skipping snoozed formula %s (%s -> %s)", f.Name, oldV, newV))
			continue
		}
		formulae = append(formulae, brewPkg{Kind: "formula", Name: f.Name, Installed: f.InstalledVersions, Current: f.CurrentVersion})
	}
	for _, c := range out.Casks {
		if sc.Config.IsIgnored(sc.Config.IgnoreCasks, c.Name) {
			sc.Note(fmt.Sprintf("Skipping ignored cask %s", c.Name))
			continue
		}
		oldV, newV, _ := FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
		var meta Brew7CaskMeta
		hasMeta := false
		if cat != nil {
			meta, hasMeta = cat.Casks[c.Name]
		}
		// Zero-network depends_on :macos guard: skip incompatible casks upfront before downloading!
		if hasMeta && meta.MinMacOS != "" && !MacOSVersionSatisfies(curMacOS, meta.MinMacOS) {
			reason := fmt.Sprintf("requires macOS %s+ (this Mac runs macOS %s)", meta.MinMacOS, curMacOS)
			sc.Shared.MarkDeferred("cask", c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(FirstCaskAppName(cat, brew, c.Name), ".app"),
				Old:      oldV,
				New:      newV,
				Reason:   reason,
				MinMacOS: "macOS " + meta.MinMacOS + "+",
				RiskTags: []state.RiskTag{state.TagMinMacOS},
			})
			sc.Note(fmt.Sprintf("Skipped cask %s: %s", c.Name, reason))
			continue
		}
		if enforceInteractiveSnooze && sc.Rules.IsSnoozed(state.RuleKey("cask", c.Name), newV, now) {
			sc.Shared.MarkDeferred("cask", c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:    c.Name,
				Kind:    "cask",
				AppName: strings.TrimSuffix(FirstCaskAppName(cat, brew, c.Name), ".app"),
				Old:     oldV,
				New:     newV,
				Reason:  "snoozed by user rule",
			})
			sc.Note(fmt.Sprintf("Skipping snoozed cask %s (%s -> %s)", c.Name, oldV, newV))
			continue
		}
		var greedy bool
		if greedyMode != "none" {
			if hasMeta {
				greedy = meta.AutoUpdates
			} else if cat == nil {
				greedy = !nonGreedyCasks[c.Name]
			}
		}
		casks = append(casks, brewPkg{Kind: "cask", Name: c.Name, Installed: c.InstalledVersions, Current: c.CurrentVersion, Greedy: greedy})
	}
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
			sc.Shared.MarkDeferred("formula", f.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:            f.Name,
				Kind:            "formula",
				Old:             oldV,
				New:             newV,
				Reason:          "snoozed by user rule",
				Cached:          !fetchFailSet[f.Name],
				DependentsCount: depsCount,
				Replacement:     fmeta.Replacement,
			})
			tr.deferred = append(tr.deferred, f.Name)
			tr.doneInstall++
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
			sc.Shared.MarkDeferred("formula", f.Name)
			sc.AddDeferredCask(state.DeferredCask{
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
			})
			sc.Note(fmt.Sprintf("Deferred formula %s (%s -> %s; %s)", f.Name, oldV, newV, assessment.Reason))
			sc.AddFix("brew upgrade --formula " + f.Name)
			tr.deferred = append(tr.deferred, f.Name)
			tr.doneInstall++
			continue
		}
		safe = append(safe, f)
	}
	return safe
}

func brewFormulaUpgradeEnv(sc *engine.StepContext) []string {
	env := []string{"SUDO_ASKPASS=/usr/bin/false"}
	keepKegs := sc.SafeMode || sc.KeepRollbackKegs || (sc.Config != nil && sc.Config.Schedule.RollbackRetentionDays > 0)
	if keepKegs {
		env = append(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}
	return env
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
			rolledBack, note := sc.AfterPkgUpgrade(ctx, "formula", f.Name, oldV, newV, ok)
			if rolledBack {
				sc.Shared.RecordRolledBack(f.Name)
				tr.failed = append(tr.failed, f.Name)
				sc.Warn(fmt.Sprintf("%s rolled back after verification failure: %s", f.Name, fallbackStr(note, "health check failed")))
				return
			}
		}
		if ok {
			recordBrewChange(sc, f, cat, graph)
			tr.upgraded = append(tr.upgraded, f.Name)
			tr.nFormulaUp++
		} else {
			tr.failed = append(tr.failed, f.Name)
			tri := ClassifyBrewError(f.Name, "formula", res.Output, res.ExitCode)
			sc.Warn(tri.Summary)
			if tri.FixHint != "" {
				sc.AddFix(tri.FixHint)
			} else {
				sc.AddFix("brew upgrade --formula " + f.Name)
			}
		}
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

	// Preserve batched speed while honoring BeforePkgUpgrade/AfterPkgUpgrade:
	// capture rollback intents pre-batch, run ONE batched brew upgrade, then verify concurrently (4 workers)!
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
	args := append([]string{"upgrade", "--formula", "--"}, names...)
	res := sc.RunCmd(ctx, runner.CmdSpec{
		Name: brew.Bin,
		Args: args,
		Env:  upgradeEnv,
	})

	verifyUpgraded := func(batch []brewPkg) {
		if len(batch) == 0 {
			return
		}
		if sc.AfterPkgUpgrade == nil {
			for _, f := range batch {
				recordBrewChange(sc, f, cat, graph)
				tr.upgraded = append(tr.upgraded, f.Name)
				tr.nFormulaUp++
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
		workers := 4
		if len(batch) < workers {
			workers = len(batch)
		}
		ch := make(chan int, len(batch))
		for i := range batch {
			ch <- i
		}
		close(ch)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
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
			if o.rolledBack {
				sc.Shared.RecordRolledBack(o.pkg.Name)
				tr.failed = append(tr.failed, o.pkg.Name)
				sc.Warn(fmt.Sprintf("%s rolled back after verification failure: %s", o.pkg.Name, fallbackStr(o.note, "health check failed")))
			} else {
				recordBrewChange(sc, o.pkg, cat, graph)
				tr.upgraded = append(tr.upgraded, o.pkg.Name)
				tr.nFormulaUp++
			}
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

func upgradeBrewCasks(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, casks []brewPkg, cat *Brew7Catalog, fetchFailSet map[string]bool, tr *brewUpgradeTracker) {
	if sc.SafeMode {
		runningApps := DetectRunningApps(ctx, sc.Runner)
		for _, c := range casks {
			oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
			var meta Brew7CaskMeta
			if cat != nil {
				meta = cat.Casks[c.Name]
			}
			appName := FirstCaskAppName(cat, brew, c.Name)
			runningApp := findRunningAppForCask(cat, brew, c.Name, runningApps)
			isRunning := runningApp != ""
			if runningApp != "" {
				appName = runningApp
			}
			isMDM := !meta.NeedsSudo && appName != "" && IsMDMOrRootOwnedApp(resolveInstalledAppBundlePath(appName))
			assessment := sc.AssessUpdate(engine.PolicyCheckInput{
				Kind:        "cask",
				Name:        c.Name,
				OldVer:      oldV,
				NewVer:      newV,
				NeedsSudo:   meta.NeedsSudo || isMDM,
				RunningApp:  isRunning,
				SafeCask:    meta.PureAppSafe && !isMDM,
				Deprecated:  meta.Deprecated,
				Disabled:    meta.Disabled,
				Replacement: meta.Replacement,
			})
			reason := assessment.Reason
			tags := assessment.Tags
			if isMDM {
				reason = "MDM / root-owned app — excluded from automatic modification"
				tags = append(append([]state.RiskTag(nil), tags...), state.TagMDMManaged)
			} else if reason == "" {
				reason = "GUI cask pre-fetched (smart-apply)"
			}
			// SafeAutoApply marks pure-.app non-sudo casks eligible for daemon app-quit hysteresis apply.
			safeStage := meta.PureAppSafe && !meta.NeedsSudo && !isMDM && !meta.Disabled && !meta.Deprecated
			if safeStage {
				closedAssessment := sc.AssessUpdate(engine.PolicyCheckInput{
					Kind:        "cask",
					Name:        c.Name,
					OldVer:      oldV,
					NewVer:      newV,
					NeedsSudo:   meta.NeedsSudo,
					RunningApp:  false,
					SafeCask:    meta.PureAppSafe,
					Deprecated:  meta.Deprecated,
					Disabled:    meta.Disabled,
					Replacement: meta.Replacement,
				})
				safeStage = closedAssessment.SafeForAuto
			}

			sc.Shared.MarkDeferred("cask", c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:          c.Name,
				Kind:          "cask",
				AppName:       strings.TrimSuffix(appName, ".app"),
				BundleIDs:     append([]string(nil), meta.QuitBundleIDs...),
				Old:           oldV,
				New:           newV,
				Reason:        reason,
				Cached:        !fetchFailSet[c.Name],
				NeedsSudo:     meta.NeedsSudo || isMDM,
				SafeAutoApply: safeStage,
				RiskTier:      assessment.Tier,
				RiskTags:      tags,
				Replacement:   meta.Replacement,
			})
			sc.Note(fmt.Sprintf("Pre-fetched cask %s (%s -> %s; %s)", c.Name, oldV, newV, reason))
			tr.deferred = append(tr.deferred, c.Name)
			tr.doneInstall++
		}
		return
	}

	var runningApps map[string]bool
	if sc.Config.DeferRunningApps {
		runningApps = DetectRunningApps(ctx, sc.Runner)
	}

	// Filter out running GUI casks and optional major-version casks before sudo detection.
	var toInstall []brewPkg
	for _, c := range casks {
		oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
		var meta Brew7CaskMeta
		if cat != nil {
			meta = cat.Casks[c.Name]
		}
		if runningApp := findRunningAppForCask(cat, brew, c.Name, runningApps); runningApp != "" {
			assessment := sc.AssessUpdate(engine.PolicyCheckInput{
				Kind:       "cask",
				Name:       c.Name,
				OldVer:     oldV,
				NewVer:     newV,
				NeedsSudo:  meta.NeedsSudo,
				RunningApp: true,
				SafeCask:   meta.PureAppSafe,
				Deprecated: meta.Deprecated,
				Disabled:   meta.Disabled,
			})
			sc.Shared.MarkDeferred("cask", c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:          c.Name,
				Kind:          "cask",
				AppName:       strings.TrimSuffix(runningApp, ".app"),
				BundleIDs:     append([]string(nil), meta.QuitBundleIDs...),
				Old:           oldV,
				New:           newV,
				Reason:        runningApp + " is running",
				Cached:        !fetchFailSet[c.Name],
				NeedsSudo:     meta.NeedsSudo,
				SafeAutoApply: meta.PureAppSafe && !meta.NeedsSudo,
				RiskTier:      assessment.Tier,
				RiskTags:      assessment.Tags,
				Replacement:   meta.Replacement,
			})
			sc.Note(fmt.Sprintf("Deferred %s (%s is running; cached & ready)", c.Name, runningApp))
			sc.AddFix("brew upgrade --cask " + c.Name)
			tr.deferred = append(tr.deferred, c.Name)
			tr.doneInstall++
			continue
		}
		if sc.Config.DeferMajorCasks && state.IsMajorBump(oldV, newV) {
			appName := FirstCaskAppName(cat, brew, c.Name)
			sc.Shared.MarkDeferred("cask", c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:        c.Name,
				Kind:        "cask",
				AppName:     strings.TrimSuffix(appName, ".app"),
				BundleIDs:   append([]string(nil), meta.QuitBundleIDs...),
				Old:         oldV,
				New:         newV,
				Reason:      "major bump (may include breaking changes or paid upgrade)",
				Cached:      !fetchFailSet[c.Name],
				NeedsSudo:   meta.NeedsSudo,
				RiskTier:    state.RiskHigh,
				RiskTags:    []state.RiskTag{state.TagMajorBreaking},
				Replacement: meta.Replacement,
			})
			sc.Note(fmt.Sprintf("Deferred major cask %s (%s -> %s; defer_major_casks=true)", c.Name, oldV, newV))
			sc.AddFix("brew upgrade --cask " + c.Name)
			tr.deferred = append(tr.deferred, c.Name)
			tr.doneInstall++
			continue
		}
		toInstall = append(toInstall, c)
	}

	sudoCasks := resolveSudoCasks(ctx, sc.Runner, brew.Bin, toInstall, cat)
	greedyFlag := brewGreedyFlag(sc.Config.GreedyCasks)

	for _, c := range toInstall {
		if ctx.Err() != nil {
			return
		}
		oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
		appName := FirstCaskAppName(cat, brew, c.Name)
		// Protect corporate MDM / root-owned non-sudo casks from failing mid-run.
		if !sudoCasks[c.Name] && appName != "" && IsMDMOrRootOwnedApp(resolveInstalledAppBundlePath(appName)) {
			sc.Shared.MarkDeferred("cask", c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(appName, ".app"),
				Old:      oldV,
				New:      newV,
				Reason:   "MDM / root-owned app — excluded from automatic modification",
				Cached:   !fetchFailSet[c.Name],
				RiskTags: []state.RiskTag{state.TagMDMManaged},
			})
			sc.Note(fmt.Sprintf("Skipped MDM/root-owned cask %s (%s)", c.Name, appName))
			tr.deferred = append(tr.deferred, c.Name)
			tr.doneInstall++
			continue
		}

		tr.doneInstall++
		sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: "Upgrading cask", Active: []string{c.Name}})
		args := []string{"upgrade", "--cask"}
		if c.Greedy && greedyFlag != "" {
			args = append(args, greedyFlag)
		}
		args = append(args, "--", c.Name)

		useHooks := !sudoCasks[c.Name] && (sc.BeforePkgUpgrade != nil || sc.AfterPkgUpgrade != nil)
		if useHooks && sc.BeforePkgUpgrade != nil {
			if err := sc.BeforePkgUpgrade(ctx, "cask", c.Name, oldV, newV); err != nil {
				sc.Logf("   pre-upgrade cask backup warning for %s: %v", c.Name, err)
			}
		}

		var res runner.Result
		if sudoCasks[c.Name] {
			res = runSudoCask(ctx, sc, brew.Bin, c.Name, args)
		} else {
			env := brewFormulaUpgradeEnv(sc)
			if sc.Sudo != nil && sc.Sudo.Valid() && !sc.Config.BrewSudoReset {
				env = append(env, "HOMEBREW_SUDO_CHECKED=1")
			}
			res = sc.RunCmdSmart(ctx, runner.CmdSpec{Name: brew.Bin, Args: args, Env: env})
		}

		ok := res.ExitCode == 0
		if useHooks && sc.AfterPkgUpgrade != nil {
			rolledBack, note := sc.AfterPkgUpgrade(ctx, "cask", c.Name, oldV, newV, ok)
			if rolledBack {
				sc.Shared.RecordRolledBack(c.Name)
				tr.failed = append(tr.failed, c.Name)
				msg := fmt.Sprintf("%s (%s -> %s) rolled back: %s", c.Name, oldV, newV, fallbackStr(note, "verification failed"))
				lowNote := strings.ToLower(note)
				if strings.Contains(lowNote, "team-id!") || strings.Contains(lowNote, "teamid") || strings.Contains(lowNote, "team id") || strings.Contains(lowNote, "bundleid") {
					sc.Fail(msg)
				} else {
					sc.Warn(msg)
				}
				continue
			}
		}

		if ok {
			recordBrewChange(sc, c, cat, nil)
			tr.upgraded = append(tr.upgraded, c.Name)
			tr.nCaskUp++
		} else {
			tr.failed = append(tr.failed, c.Name)
			if res.Output != "no terminal for sudo" {
				tri := ClassifyBrewError(c.Name, "cask", res.Output, res.ExitCode)
				sc.Warn(tri.Summary)
				if tri.FixHint != "" {
					sc.AddFix(tri.FixHint)
				} else {
					sc.AddFix("brew " + strings.Join(args, " "))
				}
			}
		}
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
	sc.Shared.MarkBrewUpgraded(p.Name)
	oldV, newV, disp := FormatBrewVersionBump(p.Installed, p.Current)
	group := "Formulae"
	var depsCount int
	if p.Kind == "cask" {
		if p.Greedy {
			group = "Greedy casks"
		} else {
			group = "Casks"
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
	sc.AddChange(state.Change{
		Group:    group,
		Name:     p.Name,
		Old:      oldV,
		New:      newV,
		Display:  fmt.Sprintf("%s %s", p.Name, disp),
		RiskTier: assess.Tier,
		RiskTags: assess.Tags,
	})
}

// FirstCaskAppName returns the primary .app bundle name for a Homebrew cask token.
func FirstCaskAppName(cat *Brew7Catalog, brew *BrewEnv, token string) string {
	if cat != nil {
		if meta, ok := cat.Casks[token]; ok && len(meta.AppNames) > 0 {
			return meta.AppNames[0]
		}
	}
	if apps := installedCaskAppsByToken(brew, token); len(apps) > 0 {
		return apps[0]
	}
	return ""
}

func resolveInstalledAppBundlePath(appName string) string {
	if appName == "" {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(appName), ".app") {
		appName += ".app"
	}
	var dirs []string
	if customDir := parseBrewCaskAppDirEnv(os.Getenv("HOMEBREW_CASK_OPTS")); customDir != "" {
		dirs = append(dirs, customDir)
	}
	dirs = append(dirs, "/Applications")
	if h := userHomeDir(); h != "" {
		dirs = append(dirs, filepath.Join(h, "Applications"))
	}
	for _, dir := range dirs {
		cand := filepath.Join(dir, appName)
		if info, err := os.Lstat(cand); err == nil && info.IsDir() {
			return cand
		}
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if !e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(e.Name(), ".app") {
					continue
				}
				subCand := filepath.Join(dir, e.Name(), appName)
				if info, serr := os.Lstat(subCand); serr == nil && info.IsDir() {
					return subCand
				}
			}
		}
	}
	return filepath.Join("/Applications", appName)
}

func parseBrewCaskAppDirEnv(opts string) string {
	fields := strings.Fields(opts)
	for i := 0; i < len(fields); i++ {
		if v, ok := strings.CutPrefix(fields[i], "--appdir="); ok {
			p := strings.Trim(v, `"'`)
			if strings.HasPrefix(p, "~/") {
				return filepath.Join(userHomeDir(), strings.TrimPrefix(p, "~/"))
			}
			return p
		}
		if fields[i] == "--appdir" && i+1 < len(fields) {
			p := strings.Trim(fields[i+1], `"'`)
			if strings.HasPrefix(p, "~/") {
				return filepath.Join(userHomeDir(), strings.TrimPrefix(p, "~/"))
			}
			return p
		}
	}
	return ""
}

func userHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func findRunningAppForCask(cat *Brew7Catalog, brew *BrewEnv, token string, running map[string]bool) string {
	if len(running) == 0 {
		return ""
	}
	var candidates []string
	if cat != nil {
		if meta, ok := cat.Casks[token]; ok {
			candidates = append(candidates, meta.AppNames...)
		}
	}
	if len(candidates) == 0 {
		candidates = append(candidates, installedCaskAppsByToken(brew, token)...)
	}
	for _, app := range candidates {
		if running[strings.ToLower(app)] {
			return app
		}
	}
	return ""
}
