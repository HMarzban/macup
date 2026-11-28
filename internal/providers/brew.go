package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const claudePkg = "@anthropic-ai/claude-code"

// BrewEnv holds resolved Homebrew paths and base environment.
type BrewEnv struct {
	Bin    string
	Prefix string
	NPM    string
	Node   string
	Claude string
}

// FindBrew locates Homebrew and builds a deterministic environment.
func FindBrew(cfg *config.Config, r runner.Runner) (*BrewEnv, []string, error) {
	bin := cfg.BrewBin
	if bin == "" {
		for _, cand := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				bin = cand
				break
			}
		}
	}
	if bin == "" {
		if p, err := r.LookPath("brew"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		return nil, nil, fmt.Errorf("Homebrew not found")
	}

	res := r.Run(context.Background(), runner.CmdSpec{Name: bin, Args: []string{"--prefix"}, Timeout: 10 * time.Second})
	prefix := strings.TrimSpace(res.Output)
	if prefix == "" {
		prefix = filepath.Dir(filepath.Dir(bin))
	}

	home, _ := os.UserHomeDir()
	origPath := os.Getenv("PATH")
	newPath := strings.Join([]string{
		filepath.Join(prefix, "bin"),
		filepath.Join(prefix, "sbin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".local", "bin"),
		origPath,
	}, ":")

	// Start from os.Environ(), strip HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK so linkage
	// breakage is caught, and enforce non-interactive deterministic Homebrew flags.
	var env []string
	overrides := map[string]string{
		"PATH":                     newPath,
		"NONINTERACTIVE":           "1",
		"HOMEBREW_NO_ASK":          "1",
		"HOMEBREW_NO_AUTO_UPDATE":  "1",
		"HOMEBREW_NO_ENV_HINTS":    "1",
		"NVM_DIR":                  cfg.NVMDir,
		"LC_CTYPE":                 "en_US.UTF-8",
	}
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK" {
			continue
		}
		if _, ov := overrides[k]; ov {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}

	return &BrewEnv{
		Bin:    bin,
		Prefix: prefix,
		NPM:    filepath.Join(prefix, "bin", "npm"),
		Node:   filepath.Join(prefix, "bin", "node"),
		Claude: filepath.Join(prefix, "bin", "claude"),
	}, env, nil
}

// BrewOutdatedJSON matches `brew outdated --json=v2 [--greedy]`.
type BrewOutdatedJSON struct {
	Formulae []BrewOutdatedFormula `json:"formulae"`
	Casks    []BrewOutdatedCask    `json:"casks"`
}

type BrewOutdatedFormula struct {
	Name              string   `json:"name"`
	InstalledVersions []string `json:"installed_versions"`
	CurrentVersion    string   `json:"current_version"`
	Pinned            bool     `json:"pinned"`
	PinnedVersion     string   `json:"pinned_version"`
}

type BrewOutdatedCask struct {
	Name              string   `json:"name"`
	InstalledVersions []string `json:"installed_versions"`
	CurrentVersion    string   `json:"current_version"`
}

// ParseBrewOutdatedJSON parses `brew outdated --json=v2` output safely.
func ParseBrewOutdatedJSON(raw string) (*BrewOutdatedJSON, error) {
	start := strings.IndexByte(raw, '{')
	if start < 0 {
		return &BrewOutdatedJSON{}, nil
	}
	var out BrewOutdatedJSON
	if err := json.Unmarshal([]byte(raw[start:]), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FormatBrewVersionBump formats old -> new cleanly without creating "0.0.424 -> 0.0.424".
func FormatBrewVersionBump(installed []string, current string) (oldV, newV, display string) {
	if len(installed) > 0 {
		oldV = installed[len(installed)-1]
	}
	newV = strings.TrimSpace(current)
	if oldV == "" && newV == "" {
		return "", "", "updated"
	}
	if oldV == "" {
		return "", newV, newV
	}
	if newV == "" {
		return oldV, "", "updated"
	}

	// Only strip build suffix (",abc123") when the stripped base versions actually differ.
	sOld := stripBuildSuffix(oldV)
	sNew := stripBuildSuffix(newV)
	if sOld != sNew {
		return sOld, sNew, fmt.Sprintf("%s -> %s", sOld, sNew)
	}
	if oldV != newV {
		return oldV, newV, fmt.Sprintf("%s -> %s", oldV, newV)
	}
	// Auto-updating cask where installed == current (e.g. ollama-app 0.40.18 != 0.40.18).
	return oldV, newV, fmt.Sprintf("%s (rebuilt)", newV)
}

func stripBuildSuffix(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		return v[:i]
	}
	return v
}

func queryBrewOutdated(ctx context.Context, r runner.Runner, brewBin string, greedy bool) (*BrewOutdatedJSON, error) {
	args := []string{"outdated", "--json=v2"}
	if greedy {
		args = append(args, "--greedy")
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    brewBin,
		Args:    args,
		Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
		Timeout: 45 * time.Second,
	})
	if res.ExitCode != 0 && strings.TrimSpace(res.Output) == "" {
		return nil, fmt.Errorf("brew outdated failed (exit %d)", res.ExitCode)
	}
	return ParseBrewOutdatedJSON(res.Output)
}

var (
	reBrewUpdated = regexp.MustCompile(`Updated Homebrew from (\S+).* to (\S+)`)
	reBrewTaps    = regexp.MustCompile(`(?m)^Updated (\d+) taps?`)
	reBrewFreed   = regexp.MustCompile(`freed approximately ([0-9.]+ ?[KMGT]?B)`)
	reVersionNum  = regexp.MustCompile(`^v?\d+\.\d+`)
)

func brewUpdateStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-update",
		Name:      "Homebrew: update & plan",
		ShortName: "Homebrew update",
		Lane:      state.LaneBrew,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			// Capture supabase CLI version before upgrades for accurate diff if needed.
			if _, err := sc.Runner.LookPath("supabase"); err == nil {
				sbRes := sc.Runner.Run(ctx, runner.CmdSpec{Name: "supabase", Args: []string{"--version"}, Timeout: 5 * time.Second})
				if v := firstLine(sbRes.Output); v != "" {
					sc.Shared.SetExtra("supabase_before", v)
				}
			}

			if sc.DryRun {
				sc.SetActivity("checking outdated Homebrew packages…")
				out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks == "all")
				if err != nil {
					sc.Warn("brew outdated check failed: " + err.Error())
					return
				}
				publishOutdated(sc, out)
				nf, nc := countUpgradeable(out, sc.Config)
				sc.OK(fmt.Sprintf("Planned %d formulae, %d casks", nf, nc))
				sc.SetHeadline(fmt.Sprintf("%d formulae, %d casks outdated (dry-run)", nf, nc))
				return
			}

			res := sc.RunCmdSmart(ctx, runner.CmdSpec{
				Name:    brew.Bin,
				Args:    []string{"update"},
				Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
				Timeout: 120 * time.Second,
			})

			var parts []string
			if m := reBrewUpdated.FindStringSubmatch(res.Output); len(m) == 3 {
				from := strings.TrimSuffix(m[1], ".")
				to := strings.TrimSuffix(m[2], ".")
				sc.AddChange(state.Change{Group: "Homebrew", Old: from, New: to})
				parts = append(parts, fmt.Sprintf("Homebrew %s -> %s", from, to))
			} else {
				verRes := sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"--version"}, Timeout: 5 * time.Second})
				if fields := strings.Fields(firstLine(verRes.Output)); len(fields) >= 2 {
					sc.AddCurrent("Homebrew", fields[1])
					parts = append(parts, "Homebrew "+fields[1])
				}
			}
			if m := reBrewTaps.FindStringSubmatch(res.Output); len(m) == 2 {
				n := m[1]
				word := "taps"
				if n == "1" {
					word = "tap"
				}
				parts = append(parts, fmt.Sprintf("%s %s updated", n, word))
			}
			if strings.Contains(res.Output, "Already up-to-date") {
				parts = append(parts, "already up to date")
			}

			if res.ExitCode == 0 {
				sc.OK("Homebrew and taps updated")
			} else {
				sc.Warn("brew update reported errors: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("brew update")
			}

			// Immediately query outdated JSON so downstream steps (orbstack, raycast, brew-upgrade)
			// know right away whether they need to wait or can start immediately!
			sc.SetActivity("checking outdated formulae and casks…")
			if out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks == "all"); err == nil {
				publishOutdated(sc, out)
			}

			if len(parts) > 0 {
				sc.SetHeadline(strings.Join(parts, " · "))
			}
		},
	}
}

func publishOutdated(sc *engine.StepContext, out *BrewOutdatedJSON) {
	if out == nil {
		return
	}
	var fs, cs []string
	for _, f := range out.Formulae {
		if !f.Pinned {
			fs = append(fs, f.Name)
		}
	}
	for _, c := range out.Casks {
		if !sc.Config.IsIgnored(sc.Config.IgnoreCasks, c.Name) {
			cs = append(cs, c.Name)
		}
	}
	sc.Shared.SetOutdated(fs, cs)
	if raw, err := json.Marshal(out); err == nil {
		sc.Shared.SetExtra("brew_outdated_json", string(raw))
	}
}

func countUpgradeable(out *BrewOutdatedJSON, cfg *config.Config) (int, int) {
	nf, nc := 0, 0
	for _, f := range out.Formulae {
		if !f.Pinned {
			nf++
		}
	}
	for _, c := range out.Casks {
		if !cfg.IsIgnored(cfg.IgnoreCasks, c.Name) {
			nc++
		}
	}
	return nf, nc
}

type brewPkg struct {
	Kind      string // "formula" | "cask"
	Name      string
	Installed []string
	Current   string
	Greedy    bool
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
			// Load cached outdated plan from brew-update, or query fresh (e.g. --only brew-upgrade).
			var out *BrewOutdatedJSON
			if cached := sc.Shared.GetExtra("brew_outdated_json"); cached != "" {
				_ = json.Unmarshal([]byte(cached), &out)
			}
			if out == nil {
				var err error
				out, err = queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks == "all")
				if err != nil {
					sc.Warn("Couldn't list outdated Homebrew packages: " + err.Error())
					sc.AddFix("brew outdated --greedy")
					return
				}
				publishOutdated(sc, out)
			}

			// Identify greedy (auto_updates) casks via fast local Homebrew 7 catalog (zero extra brew call!),
			// falling back to a second `brew outdated` only if the local catalog isn't present.
			cat := LoadBrew7Catalog()
			nonGreedyCasks := make(map[string]bool)
			if sc.Config.GreedyCasks == "all" && len(out.Casks) > 0 && cat == nil {
				if ng, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, false); err == nil {
					for _, c := range ng.Casks {
						nonGreedyCasks[c.Name] = true
					}
				}
			}

			var formulae []brewPkg
			var casks []brewPkg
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

			var upgraded []string
			var failed []string
			var deferred []string
			nFormulaUp, nCaskUp := 0, 0
			doneInstall := 0

			// In unattended SafeMode, defer major-bump formulae when auto_apply_major is false.
			if sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && len(formulae) > 0 {
				var safeFormulae []brewPkg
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
						deferred = append(deferred, f.Name)
						doneInstall++
						continue
					}
					safeFormulae = append(safeFormulae, f)
				}
				formulae = safeFormulae
			}

			// 2. Install formulae: single batched `brew upgrade --formula` (1 Ruby boot + 1 dependents check!),
			//    falling back to one-by-one ONLY for remaining outdated formulae if the batch fails.
			if len(formulae) > 0 {
				if sc.Config.BatchBrewFormulae && len(formulae) > 1 {
					names := make([]string, len(formulae))
					for i, f := range formulae {
						names[i] = f.Name
					}
					sc.SetProgress(engine.Progress{Current: doneInstall, Total: total, Label: "Upgrading formulae", Active: []string{fmt.Sprintf("%d formulae (batched)", len(formulae))}})
					args := append([]string{"upgrade", "--formula"}, names...)
					res := sc.RunCmd(ctx, runner.CmdSpec{
						Name: brew.Bin,
						Args: args,
						Env:  []string{"SUDO_ASKPASS=/usr/bin/false"},
					})
					if res.ExitCode == 0 {
						for _, f := range formulae {
							recordBrewChange(sc, f)
							upgraded = append(upgraded, f.Name)
							nFormulaUp++
							doneInstall++
						}
					} else {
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
								upgraded = append(upgraded, f.Name)
								nFormulaUp++
								doneInstall++
								continue
							}
							if ctx.Err() != nil {
								break
							}
							doneInstall++
							sc.SetProgress(engine.Progress{Current: doneInstall, Total: total, Label: "Retrying formula", Active: []string{f.Name}})
							r2 := sc.RunCmdSmart(ctx, runner.CmdSpec{
								Name: brew.Bin,
								Args: []string{"upgrade", "--formula", f.Name},
								Env:  []string{"SUDO_ASKPASS=/usr/bin/false"},
							})
							if r2.ExitCode == 0 {
								recordBrewChange(sc, f)
								upgraded = append(upgraded, f.Name)
								nFormulaUp++
							} else {
								failed = append(failed, f.Name)
								sc.Warn(fmt.Sprintf("%s upgrade failed: %s", f.Name, firstErrorLine(r2.Output, r2.ExitCode)))
								sc.AddFix("brew upgrade --formula " + f.Name)
							}
						}
					}
				} else {
					for _, f := range formulae {
						if ctx.Err() != nil {
							break
						}
						doneInstall++
						sc.SetProgress(engine.Progress{Current: doneInstall, Total: total, Label: "Upgrading", Active: []string{f.Name}})
						res := sc.RunCmdSmart(ctx, runner.CmdSpec{
							Name: brew.Bin,
							Args: []string{"upgrade", "--formula", f.Name},
							Env:  []string{"SUDO_ASKPASS=/usr/bin/false"},
						})
						if res.ExitCode == 0 {
							recordBrewChange(sc, f)
							upgraded = append(upgraded, f.Name)
							nFormulaUp++
						} else {
							failed = append(failed, f.Name)
							sc.Warn(fmt.Sprintf("%s upgrade failed: %s", f.Name, firstErrorLine(res.Output, res.ExitCode)))
							sc.AddFix("brew upgrade --formula " + f.Name)
						}
					}
				}
			}

			// 3. Install casks:
			//    - In SafeMode: defer all GUI casks (already pre-fetched into local cache!)
			//    - When defer_running_apps is true: skip any cask whose .app is currently running
			//    - Resolve sudo casks locally via Homebrew 7 catalog (<25ms, zero Ruby!)
			if len(casks) > 0 && ctx.Err() == nil {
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
						deferred = append(deferred, c.Name)
						doneInstall++
					}
				} else {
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
							deferred = append(deferred, c.Name)
							doneInstall++
							continue
						}
						toInstall = append(toInstall, c)
					}

					// Resolve sudo requirements locally via Homebrew 7 catalog; fall back to `brew info`
					// only for tap/unknown casks not present in the local catalog.
					sudoCasks := make(map[string]bool, len(toInstall))
					var unknownCasks []string
					for _, c := range toInstall {
						if cat != nil {
							if meta, ok := cat.Casks[c.Name]; ok {
								if meta.NeedsSudo {
									sudoCasks[c.Name] = true
								}
								continue
							}
						}
						unknownCasks = append(unknownCasks, c.Name)
					}
					if len(unknownCasks) > 0 {
						for k, v := range DetectSudoCasks(ctx, sc.Runner, brew.Bin, unknownCasks) {
							if v {
								sudoCasks[k] = true
							}
						}
					}

					for _, c := range toInstall {
						if ctx.Err() != nil {
							break
						}
						doneInstall++
						sc.SetProgress(engine.Progress{Current: doneInstall, Total: total, Label: "Upgrading cask", Active: []string{c.Name}})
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
							upgraded = append(upgraded, c.Name)
							nCaskUp++
						} else {
							failed = append(failed, c.Name)
							if res.Output != "no terminal for sudo" {
								sc.Warn(fmt.Sprintf("%s upgrade failed: %s", c.Name, firstErrorLine(res.Output, res.ExitCode)))
								sc.AddFix("brew " + strings.Join(args, " "))
							}
						}
					}
				}
			}

			if len(upgraded) > 0 {
				sc.OK(fmt.Sprintf("Upgraded %d/%d: %s", len(upgraded), total, strings.Join(upgraded, ", ")))
			} else if len(deferred) > 0 && len(failed) == 0 {
				sc.OK(fmt.Sprintf("Pre-fetched & deferred %d: %s", len(deferred), strings.Join(deferred, ", ")))
			}

			// Headline summary.
			var hl string
			switch {
			case len(upgraded) == 0 && len(deferred) > 0:
				hl = fmt.Sprintf("%d deferred (cached): %s", len(deferred), strings.Join(deferred, ", "))
			case len(upgraded) == 0:
				hl = "nothing upgraded"
			case len(upgraded) <= 3:
				hl = fmt.Sprintf("%d upgraded: %s", len(upgraded), strings.Join(upgraded, ", "))
			default:
				var bp []string
				if nFormulaUp > 0 {
					bp = append(bp, plural(nFormulaUp, "formula", "formulae"))
				}
				if nCaskUp > 0 {
					bp = append(bp, plural(nCaskUp, "cask", "casks"))
				}
				hl = fmt.Sprintf("%d upgraded (%s)", len(upgraded), strings.Join(bp, ", "))
			}
			if len(upgraded) > 0 && len(deferred) > 0 {
				hl += fmt.Sprintf(" · %d deferred", len(deferred))
			}
			if len(failed) > 0 {
				hl += fmt.Sprintf(", %d failed: %s", len(failed), strings.Join(failed, ", "))
			}
			sc.SetHeadline(hl)
		},
	}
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
	args := append([]string{"info", "--cask", "--json=v2"}, casks...)
	res := r.Run(ctx, runner.CmdSpec{Name: brewBin, Args: args, Timeout: 30 * time.Second})
	if res.ExitCode != 0 {
		// Safe fallback: if brew info fails, assume every cask may need sudo (fixes v3.1 bug).
		for _, c := range casks {
			out[c] = true
		}
		return out
	}
	start := strings.IndexByte(res.Output, '{')
	if start < 0 {
		for _, c := range casks {
			out[c] = true
		}
		return out
	}
	var parsed brewInfoJSON
	if err := json.Unmarshal([]byte(res.Output[start:]), &parsed); err != nil {
		for _, c := range casks {
			out[c] = true
		}
		return out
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
		env := []string{}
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

func brewCleanupStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-cleanup",
		Name:      "Homebrew: cleanup",
		ShortName: "Homebrew cleanup",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade"},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.DryRun {
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"cleanup", "-n"}, Timeout: 60 * time.Second})
				if m := reBrewFreed.FindStringSubmatch(res.Output); len(m) == 2 {
					sc.OK("Would free " + m[1])
					sc.SetHeadline("would free " + m[1])
				} else {
					sc.OK("Nothing old to remove")
					sc.SetHeadline("nothing old to remove")
				}
				return
			}
			res := sc.RunCmd(ctx, runner.CmdSpec{
				Name:    brew.Bin,
				Args:    []string{"cleanup", "--prune=all"},
				Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
				Timeout: 180 * time.Second,
			})
			if res.ExitCode == 0 {
				sc.OK("Old versions and caches removed")
				if m := reBrewFreed.FindStringSubmatch(res.Output); len(m) == 2 {
					freed := normalizeSizeSpace(m[1])
					sc.AddHealth("brewfreed", freed)
					sc.SetHeadline("old versions removed, freed " + freed)
				} else {
					sc.SetHeadline("nothing old to remove")
				}
			} else {
				sc.Warn("brew cleanup reported errors: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("brew cleanup --prune=all")
			}
		},
	}
}

func brewNPMStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-npm",
		Name:      "Homebrew's npm",
		ShortName: "Homebrew npm",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade"},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if _, err := os.Stat(brew.NPM); err != nil {
				sc.Note("Homebrew npm not installed")
				sc.SetHeadline("not installed")
				return
			}
			cur := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"-v"}, Timeout: 10 * time.Second}).Output)
			latest, ok := FetchLatestNPMVersion(ctx, filepath.Join(sc.Config.StateDir, "cache"))
			if !ok || latest == "" {
				latest = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"view", "npm", "version"}, Timeout: 20 * time.Second}).Output)
			}
			if latest == "" {
				sc.Warn("npm registry unreachable; npm left at " + fallbackStr(cur, "unknown"))
				sc.SetHeadline("registry unreachable, on " + fallbackStr(cur, "?"))
				return
			}
			if cur == latest {
				sc.OK(fmt.Sprintf("npm already on latest (%s)", cur))
				sc.AddCurrent("npm (brew)", cur)
				sc.SetHeadline(cur + " (latest)")
				return
			}
			if sc.DryRun {
				sc.OK(fmt.Sprintf("npm %s -> %s available", cur, latest))
				sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", cur, latest))
				return
			}
			res := sc.RunCmd(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"install", "-g", "npm@latest"}, Timeout: 120 * time.Second})
			after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"-v"}, Timeout: 10 * time.Second}).Output)
			if res.ExitCode == 0 && after != "" && after != cur {
				sc.OK(fmt.Sprintf("npm %s -> %s", cur, after))
				sc.AddChange(state.Change{Group: "npm (brew)", Old: cur, New: after})
				sc.SetHeadline(fmt.Sprintf("%s -> %s", cur, after))
			} else {
				sc.Warn("npm update failed (still on " + fallbackStr(cur, "unknown") + ")")
				sc.AddFix(brew.NPM + " install -g npm@latest")
				sc.SetHeadline("update failed, on " + fallbackStr(cur, "?"))
			}
		},
	}
}

func claudeVersion(ctx context.Context, r runner.Runner, claudeBin string) string {
	res := r.Run(ctx, runner.CmdSpec{Name: claudeBin, Args: []string{"--version"}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 {
		return ""
	}
	fields := strings.Fields(firstLine(res.Output))
	if len(fields) == 0 || !reVersionNum.MatchString(fields[0]) {
		return ""
	}
	return fields[0]
}

func claudeStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "claude-code",
		Name:      "Claude Code",
		ShortName: "Claude Code",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-npm"},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			// Check if managed by Homebrew cask.
			for _, cask := range []string{"claude-code@latest", "claude-code"} {
				r := sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"list", "--cask", cask}, Timeout: 10 * time.Second})
				if r.ExitCode == 0 {
					cur := claudeVersion(ctx, sc.Runner, brew.Claude)
					if cur == "" {
						sc.Warn(fmt.Sprintf("Homebrew cask %s installed, but claude doesn't run", cask))
						sc.AddFix("brew reinstall --cask " + cask)
						sc.SetHeadline("broken (Homebrew cask)")
						return
					}
					sc.OK(fmt.Sprintf("Managed via Homebrew cask %s (%s)", cask, cur))
					if !sc.Shared.WasBrewUpgraded(cask) {
						sc.AddCurrent("Claude Code", cur)
					}
					sc.SetHeadline(fmt.Sprintf("%s (Homebrew cask)", cur))
					return
				}
			}

			if _, err := os.Stat(brew.NPM); err != nil {
				sc.Note("Homebrew npm not installed")
				sc.SetHeadline("skipped")
				return
			}
			cur := claudeVersion(ctx, sc.Runner, brew.Claude)
			latest := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"view", claudePkg, "version"}, Timeout: 20 * time.Second}).Output)
			if latest == "" {
				if cur != "" {
					sc.Warn("npm registry unreachable; Claude Code stays on " + cur)
					sc.SetHeadline("registry unreachable, on " + cur)
				} else {
					sc.Warn("npm registry unreachable and Claude Code is broken")
					sc.SetHeadline("broken, registry unreachable")
				}
				return
			}
			if cur == latest {
				sc.OK(fmt.Sprintf("Already on latest (%s)", cur))
				sc.AddCurrent("Claude Code", cur)
				sc.SetHeadline(cur + " (latest)")
				return
			}
			if sc.DryRun {
				sc.OK(fmt.Sprintf("Claude Code %s -> %s available", fallbackStr(cur, "broken"), latest))
				sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", fallbackStr(cur, "broken"), latest))
				return
			}

			// Install via npm with --allow-scripts; verify version actually changed (fixes v3.1 false-positive bug).
			res := sc.RunCmd(ctx, runner.CmdSpec{
				Name:    brew.NPM,
				Args:    []string{"install", "-g", "--allow-scripts=" + claudePkg, claudePkg + "@latest"},
				Timeout: 180 * time.Second,
			})
			after := claudeVersion(ctx, sc.Runner, brew.Claude)
			if after != latest {
				root := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"root", "-g"}, Timeout: 10 * time.Second}).Output)
				cjs := filepath.Join(root, claudePkg, "install.cjs")
				if _, err := os.Stat(cjs); err == nil {
					sc.RunCmd(ctx, runner.CmdSpec{Name: brew.Node, Args: []string{cjs}, Timeout: 120 * time.Second})
					after = claudeVersion(ctx, sc.Runner, brew.Claude)
				}
			}

			if after == latest || (res.ExitCode == 0 && after != "" && after != cur) {
				sc.OK(fmt.Sprintf("Updated %s -> %s", fallbackStr(cur, "broken"), after))
				sc.AddChange(state.Change{Group: "Claude Code", Old: fallbackStr(cur, "broken"), New: after})
				sc.SetHeadline(fmt.Sprintf("%s -> %s", fallbackStr(cur, "broken"), after))
			} else {
				sc.Warn(fmt.Sprintf("Claude Code update failed (stayed on %s, wanted %s)", fallbackStr(cur, "broken"), latest))
				sc.AddFix(fmt.Sprintf("%s install -g --allow-scripts=%s %s@latest", brew.NPM, claudePkg, claudePkg))
				sc.SetHeadline("update failed, on " + fallbackStr(cur, "broken"))
			}
		},
	}
}

func supabaseCLIStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "supabase-cli",
		Name:      "Supabase CLI",
		ShortName: "Supabase CLI",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade"},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if _, err := sc.Runner.LookPath("supabase"); err != nil {
				sc.Note("Supabase CLI not installed (brew install supabase/tap/supabase)")
				sc.SetHeadline("not installed")
				return
			}
			before := sc.Shared.GetExtra("supabase_before")
			if before == "" {
				before = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "supabase", Args: []string{"--version"}, Timeout: 5 * time.Second}).Output)
			}

			alreadyUpgradedInBrew := sc.Shared.WasBrewUpgraded("supabase") || sc.Shared.WasBrewUpgraded("supabase/tap/supabase")
			if !alreadyUpgradedInBrew && !sc.DryRun {
				if out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, false); err == nil {
					for _, f := range out.Formulae {
						if f.Name == "supabase" || f.Name == "supabase/tap/supabase" {
							r := sc.RunCmd(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"upgrade", "supabase/tap/supabase"}, Timeout: 120 * time.Second})
							if r.ExitCode != 0 {
								sc.Warn("Supabase CLI upgrade failed: " + firstErrorLine(r.Output, r.ExitCode))
								sc.AddFix("brew upgrade supabase/tap/supabase")
							}
							break
						}
					}
				}
			}

			after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "supabase", Args: []string{"--version"}, Timeout: 5 * time.Second}).Output)
			if after == "" {
				sc.Fail("Supabase CLI doesn't run after upgrade")
				sc.SetHeadline("doesn't run")
				return
			}
			if before != "" && before != after {
				sc.OK(fmt.Sprintf("Supabase CLI %s -> %s", before, after))
				// Deduplicate: don't double-count in What changed if brew-upgrade already logged supabase!
				if !alreadyUpgradedInBrew {
					sc.AddChange(state.Change{Group: "Supabase CLI", Old: before, New: after})
				}
				sc.SetHeadline(fmt.Sprintf("%s -> %s", before, after))
			} else {
				sc.OK(fmt.Sprintf("Supabase CLI already latest (%s)", after))
				sc.AddCurrent("Supabase CLI", after)
				sc.SetHeadline(after + " (latest)")
			}
		},
	}
}
