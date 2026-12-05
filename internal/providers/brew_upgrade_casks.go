package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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

func partitionBrewOutdatedCasks(sc *engine.StepContext, brew *BrewEnv, outCasks []BrewOutdatedCask, cat *Brew7Catalog, greedyMode string, nonGreedyCasks map[string]bool, curMacOS string, now time.Time, enforceInteractiveSnooze bool) []brewPkg {
	var casks []brewPkg
	for _, c := range outCasks {
		if sc.Config.IsIgnored(sc.Config.IgnoreCasks, c.Name) {
			sc.Note(fmt.Sprintf("Skipping ignored cask %s", c.Name))
			continue
		}
		oldV, newV, _ := FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
		meta, hasMeta := caskMeta(cat, c.Name)
		// Zero-network depends_on :macos guard before downloading.
		if hasMeta && meta.MinMacOS != "" && !MacOSVersionSatisfies(curMacOS, meta.MinMacOS) {
			reason := fmt.Sprintf("requires macOS %s+ (this Mac runs macOS %s)", meta.MinMacOS, curMacOS)
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(FirstCaskAppName(cat, brew, c.Name), ".app"),
				Old:      oldV,
				New:      newV,
				Reason:   reason,
				MinMacOS: "macOS " + meta.MinMacOS + "+",
				RiskTags: []state.RiskTag{state.TagMinMacOS},
			}, fmt.Sprintf("Skipped cask %s: %s", c.Name, reason), "")
			continue
		}
		if enforceInteractiveSnooze && sc.Rules.IsSnoozed(state.RuleKey("cask", c.Name), newV, now) {
			deferBrewPkg(sc, nil, state.DeferredCask{
				Cask:    c.Name,
				Kind:    "cask",
				AppName: strings.TrimSuffix(FirstCaskAppName(cat, brew, c.Name), ".app"),
				Old:     oldV,
				New:     newV,
				Reason:  "snoozed by user rule",
			}, fmt.Sprintf("Skipping snoozed cask %s (%s -> %s)", c.Name, oldV, newV), "")
			continue
		}
		if appName := FirstCaskAppName(cat, brew, c.Name); appName != "" {
			bundlePath := resolveInstalledCaskBundlePath(brew, c.Name, appName)
			if idErr := ValidateCaskBundleIdentity(cat, c.Name, bundlePath); idErr != nil {
				deferBrewPkg(sc, nil, state.DeferredCask{
					Cask:     c.Name,
					Kind:     "cask",
					AppName:  strings.TrimSuffix(appName, ".app"),
					Old:      oldV,
					New:      newV,
					Reason:   idErr.Error(),
					RiskTier: state.RiskHigh,
					RiskTags: []state.RiskTag{state.TagBundleIDMismatch},
				}, fmt.Sprintf("Skipped cask %s: %v", c.Name, idErr), "")
				continue
			}
		}
		var greedy bool
		if greedyMode == "all" {
			greedy = true
		} else if greedyMode != "none" {
			if hasMeta {
				greedy = meta.AutoUpdates
			} else if cat == nil {
				greedy = !nonGreedyCasks[c.Name]
			}
		}
		casks = append(casks, brewPkg{Kind: "cask", Name: c.Name, Installed: c.InstalledVersions, Current: c.CurrentVersion, Greedy: greedy})
	}
	return casks
}

func deferSafeModeCasks(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, casks []brewPkg, cat *Brew7Catalog, fetchFailSet map[string]bool, tr *brewUpgradeTracker) {
	runningApps := DetectRunningApps(ctx, sc.Runner)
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
		isMDM := !meta.NeedsSudo && appName != "" && IsMDMOrRootOwnedApp(bundlePath)
		in := engine.PolicyCheckInput{
			Kind:        "cask",
			Name:        c.Name,
			OldVer:      oldV,
			NewVer:      newV,
			NeedsSudo:   meta.NeedsSudo || isMDM,
			RunningApp:  runningApp != "",
			SafeCask:    meta.PureAppSafe && !isMDM,
			Deprecated:  meta.Deprecated,
			Disabled:    meta.Disabled,
			Replacement: meta.Replacement,
		}
		assessment := sc.AssessUpdate(in)
		reason := fallbackStr(assessment.Reason, "GUI cask pre-fetched (smart-apply)")
		tags := assessment.Tags
		if isMDM {
			reason = "MDM / root-owned app — excluded from automatic modification"
			tags = append(append([]state.RiskTag(nil), tags...), state.TagMDMManaged)
		}
		// SafeAutoApply marks pure-.app non-sudo casks eligible for daemon app-quit hysteresis apply.
		safeStage := meta.PureAppSafe && !meta.NeedsSudo && !isMDM && !meta.Disabled && !meta.Deprecated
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
			NeedsSudo:     meta.NeedsSudo || isMDM,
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

	var runningApps map[string]bool
	if sc.Config.DeferRunningApps {
		runningApps = DetectRunningApps(ctx, sc.Runner)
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

	sudoCasks := resolveSudoCasks(ctx, sc.Runner, brew.Bin, toInstall, cat)
	greedyFlag := brewGreedyFlag(sc.Config.GreedyCasks)

	for _, c := range toInstall {
		if ctx.Err() != nil {
			return
		}
		oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
		meta, _ := caskMeta(cat, c.Name)
		appName := FirstCaskAppName(cat, brew, c.Name)
		// Re-check live running state right before upgrading this cask to close mid-run TOCTOU.
		if sc.Config.DeferRunningApps {
			liveRunning := DetectRunningApps(ctx, sc.Runner)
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
		if !sudoCasks[c.Name] && appName != "" && IsMDMOrRootOwnedApp(bundlePath) {
			deferBrewPkg(sc, tr, state.DeferredCask{
				Cask:     c.Name,
				Kind:     "cask",
				AppName:  strings.TrimSuffix(appName, ".app"),
				Old:      oldV,
				New:      newV,
				Reason:   "MDM / root-owned app — excluded from automatic modification",
				Cached:   !fetchFailSet[c.Name],
				RiskTags: []state.RiskTag{state.TagMDMManaged},
			}, fmt.Sprintf("Skipped MDM/root-owned cask %s (%s)", c.Name, appName), "")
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
			afterCtx := afterUpgradeCtx(ctx, sc, res, ok)
			if rolledBack, note := sc.AfterPkgUpgrade(afterCtx, "cask", c.Name, oldV, newV, ok); rolledBack {
				sc.Shared.RecordRolledBack(c.Name)
				tr.failed = append(tr.failed, c.Name)
				msg := fmt.Sprintf("%s (%s -> %s) rolled back: %s", c.Name, oldV, newV, fallbackStr(note, "verification failed"))
				if containsAny(strings.ToLower(note), "team-id!", "teamid", "team id", "bundleid") {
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
			continue
		}
		tr.failed = append(tr.failed, c.Name)
		if res.Output != "no terminal for sudo" {
			tri := ClassifyBrewError(c.Name, "cask", res.Output, res.ExitCode)
			sc.Warn(tri.Summary)
			sc.AddFix(fallbackStr(tri.FixHint, "brew "+strings.Join(args, " ")))
		}
	}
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
	if appName == "" {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(appName), ".app") {
		appName += ".app"
	}
	if brew != nil && brew.Prefix != "" && IsValidBrewToken(token) {
		short := token
		if idx := strings.LastIndex(short, "/"); idx >= 0 {
			short = short[idx+1:]
		}
		caskRoot := filepath.Join(brew.Prefix, "Caskroom", short)
		if matches, _ := filepath.Glob(filepath.Join(caskRoot, "*", appName)); len(matches) > 0 {
			for _, m := range matches {
				if target, err := os.Readlink(m); err == nil && target != "" {
					if !filepath.IsAbs(target) {
						target = filepath.Clean(filepath.Join(filepath.Dir(m), target))
					} else {
						target = filepath.Clean(target)
					}
					if info, serr := os.Lstat(target); serr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
						return target
					}
				}
			}
		}
		if cfgBytes, err := os.ReadFile(filepath.Join(caskRoot, ".metadata", "config.json")); err == nil {
			var parsed struct {
				Explicit map[string]string `json:"explicit"`
				Default  map[string]string `json:"default"`
			}
			if json.Unmarshal(cfgBytes, &parsed) == nil {
				for _, raw := range []string{parsed.Explicit["appdir"], parsed.Default["appdir"]} {
					if dir := expandHomePath(strings.TrimSpace(raw)); dir != "" {
						cand := filepath.Join(dir, appName)
						if info, serr := os.Lstat(cand); serr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
							return cand
						}
					}
				}
			}
		}
	}
	return resolveInstalledAppBundlePath(appName)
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
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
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
	return filepath.Join("/Applications", appName)
}

func parseBrewCaskAppDirEnv(opts string) string {
	fields := splitBrewOptsWords(opts)
	for i := 0; i < len(fields); i++ {
		if v, ok := strings.CutPrefix(fields[i], "--appdir="); ok {
			return expandHomePath(strings.Trim(v, `"'`))
		}
		if fields[i] == "--appdir" && i+1 < len(fields) {
			return expandHomePath(strings.Trim(fields[i+1], `"'`))
		}
	}
	return ""
}

func splitBrewOptsWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inTok := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inTok = true
		case r == ' ' || r == '\t' || r == '\n':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}

func findRunningAppForCask(cat *Brew7Catalog, brew *BrewEnv, token string, running map[string]bool) string {
	if len(running) == 0 {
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
		if running[strings.ToLower(app)] {
			return app
		}
	}
	return ""
}
