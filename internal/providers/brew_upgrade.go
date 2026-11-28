package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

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
		Run: func(ctx context.Context, sc *engine.StepContext) {
			out, err := loadOrQueryOutdated(ctx, sc, brew)
			if err != nil {
				sc.Warn("Couldn't list outdated Homebrew packages: " + err.Error())
				sc.AddFix("brew outdated --greedy")
				return
			}

			cat := LoadBrew7Catalog()
			formulae, casks := partitionBrewOutdated(ctx, sc, brew, out, cat)
			total := len(formulae) + len(casks)
			if total == 0 {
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

			// 1. Sliding-window fetch pool: casks FIRST (heaviest downloads begin immediately!),
			//    then formulae fill spare worker slots with zero head-of-line blocking!
			fetchQueue := make([]brewPkg, 0, total)
			fetchQueue = append(fetchQueue, casks...)
			fetchQueue = append(fetchQueue, formulae...)
			fetchTimedOut, fetchFailed := fetchPool(ctx, sc, brew, fetchQueue)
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

			// 2. Formulae (safe-mode major deferral + batched/individual upgrade).
			if sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && len(formulae) > 0 {
				formulae = deferSafeModeFormulae(sc, formulae, fetchFailSet, tr)
			}
			if len(formulae) > 0 {
				upgradeBrewFormulae(ctx, sc, brew, formulae, tr)
			}

			// 3. Casks (safe-mode deferral / running-app guard / local sudo detection).
			if len(casks) > 0 && ctx.Err() == nil {
				upgradeBrewCasks(ctx, sc, brew, casks, cat, fetchFailSet, tr)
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
	out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks == "all")
	if err != nil {
		return nil, err
	}
	publishOutdated(sc, out)
	return out, nil
}

func partitionBrewOutdated(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, out *BrewOutdatedJSON, cat *Brew7Catalog) (formulae, casks []brewPkg) {
	nonGreedyCasks := make(map[string]bool)
	if sc.Config.GreedyCasks == "all" && len(out.Casks) > 0 && cat == nil {
		if ng, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, false); err == nil {
			for _, c := range ng.Casks {
				nonGreedyCasks[c.Name] = true
			}
		}
	}

	for _, f := range out.Formulae {
		if f.Pinned {
			sc.Note(fmt.Sprintf("Skipping pinned formula %s (%s)", f.Name, f.PinnedVersion))
			continue
		}
		formulae = append(formulae, brewPkg{Kind: "formula", Name: f.Name, Installed: f.InstalledVersions, Current: f.CurrentVersion})
	}
	for _, c := range out.Casks {
		if sc.Config.IsIgnored(sc.Config.IgnoreCasks, c.Name) {
			sc.Note(fmt.Sprintf("Skipping ignored cask %s", c.Name))
			continue
		}
		var greedy bool
		if sc.Config.GreedyCasks == "all" {
			if cat != nil {
				if meta, ok := cat.Casks[c.Name]; ok {
					greedy = meta.AutoUpdates
				}
			} else {
				greedy = !nonGreedyCasks[c.Name]
			}
		}
		casks = append(casks, brewPkg{Kind: "cask", Name: c.Name, Installed: c.InstalledVersions, Current: c.CurrentVersion, Greedy: greedy})
	}
	return formulae, casks
}

func deferSafeModeFormulae(sc *engine.StepContext, formulae []brewPkg, fetchFailSet map[string]bool, tr *brewUpgradeTracker) []brewPkg {
	var safe []brewPkg
	for _, f := range formulae {
		oldV, newV, _ := FormatBrewVersionBump(f.Installed, f.Current)
		if state.IsMajorBump(oldV, newV) {
			sc.Shared.MarkDeferredCask(f.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:   f.Name,
				Old:    oldV,
				New:    newV,
				Reason: "major version bump (deferred in safe-apply)",
				Cached: !fetchFailSet[f.Name],
			})
			sc.Note(fmt.Sprintf("Deferred major bump formula %s (%s -> %s; cached)", f.Name, oldV, newV))
			sc.AddFix("brew upgrade --formula " + f.Name)
			tr.deferred = append(tr.deferred, f.Name)
			tr.doneInstall++
			continue
		}
		safe = append(safe, f)
	}
	return safe
}

func upgradeBrewFormulae(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, formulae []brewPkg, tr *brewUpgradeTracker) {
	upgradeOne := func(f brewPkg, label string) {
		tr.doneInstall++
		sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: label, Active: []string{f.Name}})
		res := sc.RunCmdSmart(ctx, runner.CmdSpec{
			Name: brew.Bin,
			Args: []string{"upgrade", "--formula", f.Name},
			Env:  []string{"SUDO_ASKPASS=/usr/bin/false"},
		})
		if res.ExitCode == 0 {
			recordBrewChange(sc, f)
			tr.upgraded = append(tr.upgraded, f.Name)
			tr.nFormulaUp++
		} else {
			tr.failed = append(tr.failed, f.Name)
			sc.Warn(fmt.Sprintf("%s upgrade failed: %s", f.Name, firstErrorLine(res.Output, res.ExitCode)))
			sc.AddFix("brew upgrade --formula " + f.Name)
		}
	}

	if !sc.Config.BatchBrewFormulae || len(formulae) <= 1 {
		for _, f := range formulae {
			if ctx.Err() != nil {
				return
			}
			upgradeOne(f, "Upgrading")
		}
		return
	}

	names := make([]string, len(formulae))
	for i, f := range formulae {
		names[i] = f.Name
	}
	sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: "Upgrading formulae", Active: []string{fmt.Sprintf("%d formulae (batched)", len(formulae))}})
	args := append([]string{"upgrade", "--formula"}, names...)
	res := sc.RunCmd(ctx, runner.CmdSpec{
		Name: brew.Bin,
		Args: args,
		Env:  []string{"SUDO_ASKPASS=/usr/bin/false"},
	})
	if res.ExitCode == 0 {
		for _, f := range formulae {
			recordBrewChange(sc, f)
			tr.upgraded = append(tr.upgraded, f.Name)
			tr.nFormulaUp++
			tr.doneInstall++
		}
		return
	}

	// Partial failure: check which formulae actually upgraded vs still outdated.
	stillOut := make(map[string]bool)
	if after, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, false); err == nil {
		for _, af := range after.Formulae {
			stillOut[af.Name] = true
		}
	} else {
		for _, f := range formulae {
			stillOut[f.Name] = true
		}
	}
	for _, f := range formulae {
		if !stillOut[f.Name] {
			recordBrewChange(sc, f)
			tr.upgraded = append(tr.upgraded, f.Name)
			tr.nFormulaUp++
			tr.doneInstall++
			continue
		}
		if ctx.Err() != nil {
			return
		}
		upgradeOne(f, "Retrying formula")
	}
}

func upgradeBrewCasks(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, casks []brewPkg, cat *Brew7Catalog, fetchFailSet map[string]bool, tr *brewUpgradeTracker) {
	if sc.SafeMode {
		for _, c := range casks {
			oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
			appName := firstCaskAppName(cat, brew, c.Name)
			sc.Shared.MarkDeferredCask(c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:    c.Name,
				AppName: strings.TrimSuffix(appName, ".app"),
				Old:     oldV,
				New:     newV,
				Reason:  "GUI cask pre-fetched (safe-apply)",
				Cached:  !fetchFailSet[c.Name],
			})
			sc.Note(fmt.Sprintf("Pre-fetched cask %s (%s -> %s); deferred in safe-apply", c.Name, oldV, newV))
			tr.deferred = append(tr.deferred, c.Name)
			tr.doneInstall++
		}
		return
	}

	var runningApps map[string]bool
	if sc.Config.DeferRunningApps {
		runningApps = DetectRunningApps(ctx, sc.Runner)
	}

	// Filter out running GUI casks first so we don't even query sudo metadata for them.
	var toInstall []brewPkg
	for _, c := range casks {
		if runningApp := findRunningAppForCask(cat, brew, c.Name, runningApps); runningApp != "" {
			oldV, newV, _ := FormatBrewVersionBump(c.Installed, c.Current)
			sc.Shared.MarkDeferredCask(c.Name)
			sc.AddDeferredCask(state.DeferredCask{
				Cask:    c.Name,
				AppName: strings.TrimSuffix(runningApp, ".app"),
				Old:     oldV,
				New:     newV,
				Reason:  runningApp + " is running",
				Cached:  !fetchFailSet[c.Name],
			})
			sc.Note(fmt.Sprintf("Deferred %s (%s is running; cached & ready)", c.Name, runningApp))
			sc.AddFix("brew upgrade --cask " + c.Name)
			tr.deferred = append(tr.deferred, c.Name)
			tr.doneInstall++
			continue
		}
		toInstall = append(toInstall, c)
	}

	sudoCasks := resolveSudoCasks(ctx, sc.Runner, brew.Bin, toInstall, cat)

	for _, c := range toInstall {
		if ctx.Err() != nil {
			return
		}
		tr.doneInstall++
		sc.SetProgress(engine.Progress{Current: tr.doneInstall, Total: tr.total, Label: "Upgrading cask", Active: []string{c.Name}})
		args := []string{"upgrade", "--cask"}
		if c.Greedy {
			args = append(args, "--greedy")
		}
		args = append(args, c.Name)

		var res runner.Result
		if sudoCasks[c.Name] {
			res = runSudoCask(ctx, sc, brew.Bin, c.Name, args)
		} else {
			env := []string{"SUDO_ASKPASS=/usr/bin/false"}
			if sc.Sudo != nil && sc.Sudo.Valid() && !sc.Config.BrewSudoReset {
				env = append(env, "HOMEBREW_SUDO_CHECKED=1")
			}
			res = sc.RunCmdSmart(ctx, runner.CmdSpec{Name: brew.Bin, Args: args, Env: env})
		}

		if res.ExitCode == 0 {
			recordBrewChange(sc, c)
			tr.upgraded = append(tr.upgraded, c.Name)
			tr.nCaskUp++
		} else {
			tr.failed = append(tr.failed, c.Name)
			if res.Output != "no terminal for sudo" {
				sc.Warn(fmt.Sprintf("%s upgrade failed: %s", c.Name, firstErrorLine(res.Output, res.ExitCode)))
				sc.AddFix("brew " + strings.Join(args, " "))
			}
		}
	}
}

func resolveSudoCasks(ctx context.Context, r runner.Runner, brewBin string, casks []brewPkg, cat *Brew7Catalog) map[string]bool {
	sudoCasks := make(map[string]bool, len(casks))
	var unknown []string
	for _, c := range casks {
		if cat != nil {
			if meta, ok := cat.Casks[c.Name]; ok {
				if meta.NeedsSudo {
					sudoCasks[c.Name] = true
				}
				continue
			}
		}
		unknown = append(unknown, c.Name)
	}
	if len(unknown) > 0 {
		for k, v := range DetectSudoCasks(ctx, r, brewBin, unknown) {
			if v {
				sudoCasks[k] = true
			}
		}
	}
	return sudoCasks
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

func recordBrewChange(sc *engine.StepContext, p brewPkg) {
	sc.Shared.MarkBrewUpgraded(p.Name)
	oldV, newV, disp := FormatBrewVersionBump(p.Installed, p.Current)
	group := "Formulae"
	if p.Kind == "cask" {
		if p.Greedy {
			group = "Greedy casks"
		} else {
			group = "Casks"
		}
	}
	sc.AddChange(state.Change{
		Group:   group,
		Name:    p.Name,
		Old:     oldV,
		New:     newV,
		Display: fmt.Sprintf("%s %s", p.Name, disp),
	})
}

func firstCaskAppName(cat *Brew7Catalog, brew *BrewEnv, token string) string {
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
	candidates = append(candidates, installedCaskAppsByToken(brew, token)...)
	for _, app := range candidates {
		if running[strings.ToLower(app)] {
			return app
		}
	}
	return ""
}

// fetchPool downloads all Homebrew formulae/casks with a sliding-window worker pool.
func fetchPool(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, pkgs []brewPkg) (timedOut, failed []string) {
	workers := sc.Config.FetchJobs
	if workers > len(pkgs) {
		workers = len(pkgs)
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan brewPkg, len(pkgs))
	for _, p := range pkgs {
		jobs <- p
	}
	close(jobs)

	var (
		mu       sync.Mutex
		active   = make(map[string]bool)
		done     = 0
		timeoutD = time.Duration(sc.Config.FetchTimeoutSec) * time.Second
	)

	updateProg := func() {
		names := make([]string, 0, len(active))
		for k := range active {
			names = append(names, k)
		}
		sort.Strings(names)
		sc.SetProgress(engine.Progress{
			Current: done,
			Total:   len(pkgs),
			Label:   "Downloading",
			Active:  names,
		})
		if len(names) > 0 {
			sc.SetActivity(fmt.Sprintf("Downloading %d/%d (%d active): %s", done, len(pkgs), len(names), strings.Join(names, ", ")))
		}
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				if ctx.Err() != nil {
					return
				}
				mu.Lock()
				active[p.Name] = true
				updateProg()
				mu.Unlock()

				flag := "--formula"
				if p.Kind == "cask" {
					flag = "--cask"
				}
				sc.Logf("==> downloading %s (%s)", p.Name, p.Kind)
				res := sc.Runner.Run(ctx, runner.CmdSpec{
					Name:    brew.Bin,
					Args:    []string{"fetch", "--retry", flag, p.Name},
					Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
					Timeout: timeoutD,
					OnLine: func(line string) {
						sc.Log("[" + p.Name + "] " + line)
					},
				})

				mu.Lock()
				delete(active, p.Name)
				done++
				if res.TimedOut {
					timedOut = append(timedOut, p.Name)
					sc.Logf("==> TIMEOUT downloading %s after %ds", p.Name, sc.Config.FetchTimeoutSec)
				} else if res.ExitCode != 0 && ctx.Err() == nil {
					failed = append(failed, p.Name)
					sc.Logf("==> download failed for %s (exit %d)", p.Name, res.ExitCode)
				}
				updateProg()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Strings(timedOut)
	sort.Strings(failed)
	return timedOut, failed
}

type brewInfoJSON struct {
	Casks []struct {
		Token     string                   `json:"token"`
		Artifacts []map[string]interface{} `json:"artifacts"`
	} `json:"casks"`
}

var sudoArtifactKeys = map[string]bool{
	"launchctl": true, "pkgutil": true, "script": true, "early_script": true,
	"delete": true, "kext": true, "pkg": true, "installer": true,
	"preflight": true, "postflight": true, "uninstall_preflight": true, "uninstall_postflight": true,
}

// DetectSudoCasks inspects Homebrew cask artifacts and returns tokens that may invoke sudo.
func DetectSudoCasks(ctx context.Context, r runner.Runner, brewBin string, casks []string) map[string]bool {
	out := make(map[string]bool, len(casks))
	if len(casks) == 0 {
		return out
	}
	markAll := func() map[string]bool {
		for _, c := range casks {
			out[c] = true
		}
		return out
	}
	args := append([]string{"info", "--cask", "--json=v2"}, casks...)
	res := r.Run(ctx, runner.CmdSpec{Name: brewBin, Args: args, Timeout: 30 * time.Second})
	if res.ExitCode != 0 {
		return markAll()
	}
	start := strings.IndexByte(res.Output, '{')
	if start < 0 {
		return markAll()
	}
	var parsed brewInfoJSON
	if err := json.Unmarshal([]byte(res.Output[start:]), &parsed); err != nil {
		return markAll()
	}
	for _, c := range parsed.Casks {
		if caskArtifactsNeedSudo(c.Artifacts) {
			out[c.Token] = true
		}
	}
	return out
}

func caskArtifactsNeedSudo(artifacts []map[string]interface{}) bool {
	for _, obj := range artifacts {
		for k, v := range obj {
			if sudoArtifactKeys[k] {
				return true
			}
			if k == "uninstall" || k == "zap" {
				if arr, ok := v.([]interface{}); ok {
					for _, item := range arr {
						if m, ok := item.(map[string]interface{}); ok {
							for uk := range m {
								if sudoArtifactKeys[uk] {
									return true
								}
							}
						}
					}
				}
			}
		}
	}
	return false
}

func runSudoCask(ctx context.Context, sc *engine.StepContext, brewBin, name string, args []string) runner.Result {
	if sc.Sudo != nil && sc.Sudo.IsTTY() {
		sc.Sudo.RefreshIfNeeded(ctx, os.Stdout)
	}
	validBefore := sc.Sudo != nil && sc.Sudo.Valid()
	if validBefore {
		var env []string
		if !sc.Config.BrewSudoReset {
			env = append(env, "HOMEBREW_SUDO_CHECKED=1")
		}
		res := sc.RunCmd(ctx, runner.CmdSpec{
			Name: brewBin,
			Args: args,
			Env:  env,
		})
		if sc.Sudo != nil && !sc.Sudo.Valid() {
			sc.Sudo.RecordMaybeReasked(name)
		}
		return res
	}
	if sc.Sudo == nil || !sc.Sudo.IsTTY() {
		sc.Warn(fmt.Sprintf("%s needs sudo (no terminal available)", name))
		sc.AddFix("brew " + strings.Join(args, " "))
		return runner.Result{ExitCode: 1, Output: "no terminal for sudo"}
	}
	var res runner.Result
	sc.Sudo.WithTTY(func() {
		tty, _ := os.Open("/dev/tty")
		if tty != nil {
			defer tty.Close()
		}
		res = sc.RunCmd(ctx, runner.CmdSpec{
			Name:      brewBin,
			Args:      args,
			Stdin:     tty,
			AttachTTY: true,
			RemoveEnv: []string{"SUDO_ASKPASS"},
		})
	})
	return res
}
