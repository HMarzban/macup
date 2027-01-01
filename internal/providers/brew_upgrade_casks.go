package providers

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func caskMeta(cat *Brew7Catalog, token string) (Brew7CaskMeta, bool) {
	if cat == nil {
		return Brew7CaskMeta{}, false
	}
	m, ok := cat.Casks[token]
	return m, ok
}

func isCaskIdentityMismatch(res automate.CaskUpgradeResult) bool {
	if res.TeamIDMismatch {
		return true
	}
	low := strings.ToLower(res.RollbackNote)
	for _, marker := range []string{"team-id!", "teamid", "team id", "bundleid"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func loadNonGreedyCaskSet(ctx context.Context, r runner.Runner, brewBin, greedyMode string, casks []BrewOutdatedCask, cat *Brew7Catalog) map[string]bool {
	nonGreedyCasks := make(map[string]bool)
	if greedyMode == "none" || len(casks) == 0 || cat != nil {
		return nonGreedyCasks
	}
	if ng, err := queryBrewOutdated(ctx, r, brewBin, "none"); err == nil {
		for _, c := range ng.Casks {
			nonGreedyCasks[c.Name] = true
		}
	}
	return nonGreedyCasks
}

func partitionClassifiedCasks(sc *engine.StepContext, classified []ClassifiedBrewItem, enforceInteractiveSnooze bool) []brewPkg {
	var casks []brewPkg
	for _, c := range classified {
		switch c.SkipReason {
		case BrewSkipPinned:
			sc.Note(fmt.Sprintf("Skipping pinned cask %s (%s)", c.Name, c.PinnedVersion))
			continue
		case BrewSkipIgnored:
			sc.Note(fmt.Sprintf("Skipping ignored cask %s", c.Name))
			continue
		case BrewSkipMinMacOS:
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(c.AppName, ".app"),
				Old:      c.OldVer,
				New:      c.NewVer,
				Reason:   c.SkipDetail,
				MinMacOS: c.MinMacOS,
				RiskTags: []state.RiskTag{state.TagMinMacOS},
			}, fmt.Sprintf("Skipped cask %s: %s", c.Name, c.SkipDetail), "")
			continue
		case BrewSkipBundleIDMismatch:
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(c.AppName, ".app"),
				Old:      c.OldVer,
				New:      c.NewVer,
				Reason:   c.SkipDetail,
				RiskTier: state.RiskHigh,
				RiskTags: []state.RiskTag{state.TagBundleIDMismatch},
			}, fmt.Sprintf("Skipped cask %s: %s", c.Name, c.SkipDetail), "")
			continue
		case BrewSkipOnDiskNewer:
			sc.Note(fmt.Sprintf("Skipped cask %s: %s", c.Name, c.SkipDetail))
			continue
		}
		if enforceInteractiveSnooze && c.Snoozed {
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:    c.Name,
				Kind:    "cask",
				AppName: strings.TrimSuffix(c.AppName, ".app"),
				Old:     c.OldVer,
				New:     c.NewVer,
				Reason:  "snoozed by user rule",
			}, fmt.Sprintf("Skipping snoozed cask %s (%s -> %s)", c.Name, c.OldVer, c.NewVer), "")
			continue
		}
		casks = append(casks, brewPkg{Kind: "cask", Name: c.Name, Installed: c.Installed, Current: c.Current, Greedy: c.Greedy})
	}
	return casks
}

func deferSafeModeCasks(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, casks []brewPkg, cat *Brew7Catalog, fetchFailSet map[string]bool, tr *brewUpgradeTracker) {
	runningApps := automate.DetectRunningApps(ctx, sc.Runner)
	for _, c := range casks {
		oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
		meta, _ := caskMeta(cat, c.Name)
		appName := FirstCaskAppName(cat, brew, c.Name)
		runningApp := findRunningAppForCask(cat, brew, c.Name, runningApps)
		if runningApp != "" {
			appName = runningApp
		}
		bundlePath := resolveInstalledCaskBundlePath(brew, c.Name, appName)
		if meta.AutoUpdates && appName != "" && newV != "" {
			if onDisk, skip := isOnDiskCaskAtOrNewer(bundlePath, newV); skip {
				sc.Note(fmt.Sprintf("Skipped cask %s: on-disk %s already >= Homebrew %s (self-updated in-app)", c.Name, onDisk, newV))
				continue
			}
		}
		rootOwned := !meta.NeedsSudo && appName != "" && appNeedsAdmin(bundlePath)
		in := engine.PolicyCheckInput{
			Kind:        "cask",
			Name:        c.Name,
			OldVer:      oldV,
			NewVer:      newV,
			NeedsSudo:   meta.NeedsSudo || rootOwned,
			RunningApp:  runningApp != "",
			SafeCask:    meta.PureAppSafe && !rootOwned,
			Deprecated:  meta.Deprecated,
			Disabled:    meta.Disabled,
			Replacement: meta.Replacement,
		}
		assessment := sc.AssessUpdate(in)
		reason := fallbackStr(assessment.Reason, "GUI cask pre-fetched (smart-apply)")
		tags := assessment.Tags
		if rootOwned {
			reason = rootOwnedReason
			tags = append(append([]state.RiskTag(nil), tags...), state.TagRootOwned)
		}
		// SafeAutoApply marks pure-.app non-sudo casks eligible for daemon app-quit hysteresis apply.
		safeStage := meta.PureAppSafe && !meta.NeedsSudo && !rootOwned && !meta.Disabled && !meta.Deprecated
		if safeStage {
			in.RunningApp = false
			safeStage = sc.AssessUpdate(in).SafeForAuto
		}
		deferBrewPkg(sc, tr, state.DeferredCask{
			Cask:          c.Name,
			Kind:          "cask",
			AppName:       strings.TrimSuffix(appName, ".app"),
			BundleIDs:     append([]string(nil), meta.QuitBundleIDs...),
			Old:           oldV,
			New:           newV,
			Reason:        reason,
			Cached:        !fetchFailSet[c.Name],
			NeedsSudo:     meta.NeedsSudo || rootOwned,
			SafeAutoApply: safeStage,
			RiskTier:      assessment.Tier,
			RiskTags:      tags,
			Replacement:   meta.Replacement,
		}, fmt.Sprintf("Pre-fetched cask %s (%s -> %s; %s)", c.Name, oldV, newV, reason), "")
	}
}

func upgradeBrewCasks(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, casks []brewPkg, cat *Brew7Catalog, fetchFailSet map[string]bool, tr *brewUpgradeTracker) {
	if sc.SafeMode {
		deferSafeModeCasks(ctx, sc, brew, casks, cat, fetchFailSet, tr)
		return
	}

	var runningApps automate.RunningSet
	if sc.Config.DeferRunningApps {
		runningApps = automate.DetectRunningApps(ctx, sc.Runner)
	}

	var toInstall []brewPkg
	for _, c := range casks {
		oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
		meta, _ := caskMeta(cat, c.Name)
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
			deferBrewPkg(sc, tr, state.DeferredCask{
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
			}, fmt.Sprintf("Deferred %s (%s is running; cached & ready)", c.Name, runningApp), "brew upgrade --cask "+c.Name)
			continue
		}
		if sc.Config.DeferMajorCasks && state.IsMajorBump(oldV, newV) {
			appName := FirstCaskAppName(cat, brew, c.Name)
			deferBrewPkg(sc, tr, state.DeferredCask{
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
			}, fmt.Sprintf("Deferred major cask %s (%s -> %s; defer_major_casks=true)", c.Name, oldV, newV), "brew upgrade --cask "+c.Name)
			continue
		}
		toInstall = append(toInstall, c)
	}

	// An upgrade quits the running app. Remember which, so a later step reopens
	// only those. With DeferRunningApps on, running apps were deferred above.
	if !sc.Config.DeferRunningApps && len(toInstall) > 0 {
		running := automate.DetectRunningApps(ctx, sc.Runner)
		for _, c := range toInstall {
			if findRunningAppForCask(cat, brew, c.Name, running) != "" {
				sc.Shared.MarkAppClosing(c.Name)
			}
		}
	}

	sudoCasks := resolveSudoCasks(ctx, sc.Runner, brew.Bin, toInstall, cat)
	// Casks that need sudo go last, one after another, and the ticket is dropped
	// after them: it is shared with anything else on this terminal.
	slices.SortStableFunc(toInstall, func(a, b brewPkg) int {
		return cmp.Compare(btoi(sudoCasks[a.Name]), btoi(sudoCasks[b.Name]))
	})
	if len(sudoCasks) > 0 && !sc.OtherAdminSteps && sc.Sudo != nil {
		defer sc.Sudo.Stop()
	}
	greedyFlag := brewGreedyFlag(sc.Config.GreedyCasks)
	tx := newBrewTxManager(sc, brew, cat)

	var needAdmin []string
	defer func() {
		if n := len(needAdmin); n > 0 {
			sc.Warn(fmt.Sprintf("Skipped %s admin: %s",
				plural(n, "app that needs", "apps that need"), strings.Join(needAdmin, ", ")))
		}
	}()
	for i, c := range toInstall {
		if ctx.Err() != nil {
			sc.RecordStopped(nil, brewNames(toInstall[i:]))
			return
		}
		oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
		meta, _ := caskMeta(cat, c.Name)
		appName := FirstCaskAppName(cat, brew, c.Name)
		// UpgradeCask checks the primary app. Also check any other apps in this cask.
		if sc.Config.DeferRunningApps && len(meta.AppNames) != 1 {
			liveRunning := automate.DetectRunningApps(ctx, sc.Runner)
			if runningApp := findRunningAppForCask(cat, brew, c.Name, liveRunning); runningApp != "" {
				deferBrewPkg(sc, tr, state.DeferredCask{
					Cask:          c.Name,
					Kind:          "cask",
					AppName:       strings.TrimSuffix(runningApp, ".app"),
					BundleIDs:     append([]string(nil), meta.QuitBundleIDs...),
					Old:           oldV,
					New:           newV,
					Reason:        runningApp + " is running (opened mid-run)",
					Cached:        !fetchFailSet[c.Name],
					NeedsSudo:     meta.NeedsSudo,
					SafeAutoApply: meta.PureAppSafe && !meta.NeedsSudo,
					Replacement:   meta.Replacement,
				}, fmt.Sprintf("Deferred %s (%s opened mid-run; cached & ready)", c.Name, runningApp), "brew upgrade --cask "+c.Name)
				continue
			}
		}
		bundlePath := resolveInstalledCaskBundlePath(brew, c.Name, appName)
		if !sudoCasks[c.Name] && appName != "" && appNeedsAdmin(bundlePath) {
			deferBrewPkg(sc, tr, state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(appName, ".app"),
				Old:      oldV,
				New:      newV,
				Reason:   rootOwnedReason,
				Cached:   !fetchFailSet[c.Name],
				RiskTags: []state.RiskTag{state.TagRootOwned},
			}, fmt.Sprintf("Skipped root-owned cask %s (%s)", c.Name, appName), "")
			continue
		}
		// Prevent silently downgrading self-updating apps (Discord, Chrome, Slack, VS Code, Plex)
		// when their on-disk Info.plist is already at or newer than Homebrew's catalog version.
		if meta.AutoUpdates && appName != "" && newV != "" {
			if onDisk, skip := isOnDiskCaskAtOrNewer(bundlePath, newV); skip {
				sc.Note(fmt.Sprintf("Skipped cask %s: on-disk %s already >= Homebrew %s (self-updated in-app)", c.Name, onDisk, newV))
				continue
			}
		}

		noteQuarantineRetry(sc, brewDaemonState(sc), "cask", c.Name, newV)
		sc.SetProgress(engine.Progress{Current: tr.doneInstall + 1, Total: tr.total, Label: "Upgrading cask", Active: []string{c.Name}})
		gf := ""
		if c.Greedy && greedyFlag != "" {
			gf = greedyFlag
		}
		isSudo := sudoCasks[c.Name]
		if isSudo && sudoRefused(ctx, sc) {
			// Not attempted, so neither a failure nor a strike.
			deferBrewPkg(sc, tr, state.DeferredCask{
				Cask: c.Name, Kind: "cask", AppName: strings.TrimSuffix(appName, ".app"),
				Old: oldV, New: newV, Reason: "needs your admin password",
				Cached: !fetchFailSet[c.Name], NeedsSudo: true,
			}, "", "")
			needAdmin = append(needAdmin, c.Name)
			continue
		}
		noTermForSudo := false
		var brewExec automate.BrewExecFunc
		if isSudo {
			brewExec = func(cctx context.Context, args, _ []string) (string, int, bool) {
				r := runSudoCask(cctx, sc, brew.Bin, c.Name, args)
				if r.Output == "no terminal for sudo" {
					noTermForSudo = true
				}
				return r.Output, r.ExitCode, r.TimedOut
			}
		} else {
			brewExec = func(cctx context.Context, args, extraEnv []string) (string, int, bool) {
				r := sc.RunMutation(cctx, runner.CmdSpec{Name: brew.Bin, Args: args, Env: extraEnv})
				return r.Output, r.ExitCode, r.TimedOut
			}
		}
		extraEnv := brewFormulaUpgradeEnv(sc)
		// Only keep Homebrew from resetting the ticket when this run is holding one for
		// sudo casks; otherwise let it drop whatever is left over.
		if !isSudo && sc.Sudo != nil && sc.Sudo.Holding() && sc.Sudo.Valid() && !sc.Config.BrewSudoReset {
			extraEnv = append(extraEnv, "HOMEBREW_SUDO_CHECKED=1")
		}

		res := tx.UpgradeCask(ctx, automate.CaskUpgradeReq{
			Token:                     c.Name,
			AppName:                   appName,
			OldVer:                    oldV,
			NewVer:                    newV,
			GreedyFlag:                gf,
			RequireCoWBackup:          false,
			SkipCoWBackup:             isSudo,
			SkipQuarantineCheck:       true,
			CheckRunningBeforeUpgrade: sc.Config.DeferRunningApps && appName != "",
			IsNetworkAborted:          scNetworkAbortedFn(sc),
			ExtraEnv:                  extraEnv,
			BrewExec:                  brewExec,
			OnWarning:                 func(msg string) { sc.Log("   " + msg) },
		})

		if res.Deferred {
			deferBrewPkg(sc, tr, state.DeferredCask{
				Cask: c.Name, Kind: "cask", AppName: strings.TrimSuffix(appName, ".app"),
				Old: oldV, New: newV, Reason: res.Err.Error(), Cached: !fetchFailSet[c.Name],
				BundleIDs: append([]string(nil), meta.QuitBundleIDs...), NeedsSudo: meta.NeedsSudo,
				SafeAutoApply: meta.PureAppSafe && !meta.NeedsSudo, Replacement: meta.Replacement,
			}, fmt.Sprintf("Deferred %s (%s)", c.Name, res.Err), "brew upgrade --cask "+c.Name)
			continue
		}
		tr.doneInstall++
		switch {
		case res.RolledBack:
			sc.Shared.RecordRolledBack(c.Name)
			tr.failed = append(tr.failed, c.Name)
			sc.AddFailedPackage(failedBrewPkg(c, "rolled back: "+fallbackStr(res.RollbackNote, "verification failed")))
			msg := fmt.Sprintf("%s (%s -> %s) rolled back: %s", c.Name, oldV, newV, fallbackStr(res.RollbackNote, "verification failed"))
			if isCaskIdentityMismatch(res) {
				sc.Fail(msg)
			} else {
				sc.Warn(msg)
			}
		case res.RollbackNote != "":
			tr.failed = append(tr.failed, c.Name)
			sc.AddFailedPackage(failedBrewPkg(c, "verification failed: "+res.RollbackNote))
			msg := fmt.Sprintf("%s (%s -> %s) verification failed: %s", c.Name, oldV, newV, res.RollbackNote)
			if isCaskIdentityMismatch(res) {
				sc.Fail(msg)
			} else {
				sc.Warn(msg)
			}
			if res.FixHint != "" {
				sc.AddFix(res.FixHint)
			}
		case res.Upgraded:
			recordBrewChange(sc, c, cat, nil)
			tr.upgraded = append(tr.upgraded, c.Name)
			tr.nCaskUp++
			if res.NoRecord {
				tr.noRecord = append(tr.noRecord, c.Name)
			}
		case ctx.Err() == nil:
			tr.failed = append(tr.failed, c.Name)
			if !noTermForSudo {
				summary := res.ErrorTriage.Summary
				if summary == "" && res.Err != nil {
					summary = res.Err.Error()
				}
				sc.AddFailedPackage(failedBrewPkg(c, fallbackStr(summary, "upgrade failed")))
				sc.Warn(summary)
				fixArgs := []string{"upgrade", "--cask"}
				if gf != "" {
					fixArgs = append(fixArgs, gf)
				}
				fixArgs = append(fixArgs, "--", c.Name)
				sc.AddFix(fallbackStr(res.FixHint, fallbackStr(res.ErrorTriage.FixHint, "brew "+strings.Join(fixArgs, " "))))
			}
		default:
			sc.RecordStopped([]string{c.Name}, nil) // stopped while brew was changing it
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// FirstCaskAppName returns the primary .app bundle name for a Homebrew cask token.
func FirstCaskAppName(cat *Brew7Catalog, brew *BrewEnv, token string) string {
	if meta, ok := caskMeta(cat, token); ok && len(meta.AppNames) > 0 {
		return meta.AppNames[0]
	}
	if apps := installedCaskAppsByToken(brew, token); len(apps) > 0 {
		return apps[0]
	}
	return ""
}

func isOnDiskCaskAtOrNewer(bundlePath, targetVer string) (string, bool) {
	if bundlePath == "" || targetVer == "" {
		return "", false
	}
	dict, ok := plist.ParseFile(filepath.Join(bundlePath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion")
	if !ok {
		return "", false
	}
	short := strings.TrimSpace(plist.String(dict, "CFBundleShortVersionString"))
	build := strings.TrimSpace(plist.String(dict, "CFBundleVersion"))
	if !state.IsOnDiskAtOrNewer(short, build, targetVer) {
		return "", false
	}
	return fallbackStr(short, build), true
}

func resolveInstalledCaskBundlePath(brew *BrewEnv, token, appName string) string {
	if strings.TrimSpace(appName) == "" {
		return ""
	}
	prefix := ""
	if brew != nil {
		prefix = brew.Prefix
	}
	if resolved, ok := automate.DefaultMacAppSystem(nil).ResolveBundle(prefix, token, appName, "", ""); ok {
		return resolved
	}
	return ""
}

func findRunningAppForCask(cat *Brew7Catalog, brew *BrewEnv, token string, running automate.RunningSet) string {
	if running.Len() == 0 {
		return ""
	}
	var candidates []string
	if meta, ok := caskMeta(cat, token); ok {
		candidates = meta.AppNames
	}
	if len(candidates) == 0 {
		candidates = installedCaskAppsByToken(brew, token)
	}
	for _, app := range candidates {
		if running.IsRunning(app) {
			return app
		}
	}
	return ""
}
