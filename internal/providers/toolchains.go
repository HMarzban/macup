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
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func nvmStep() *engine.Step {
	return &engine.Step{
		ID:        "nvm",
		Name:      "Node via nvm",
		ShortName: "Node (nvm)",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			nvmSh := filepath.Join(sc.Config.NVMDir, "nvm.sh")
			if _, err := os.Stat(nvmSh); err != nil {
				sc.Note("nvm not found at " + sc.Config.NVMDir)
				sc.SetHeadline("not installed")
				return
			}
			safeNvmSh, okSafe := resolveSafeNVMScript(nvmSh, sc.Config.NVMDir)
			if !okSafe {
				sc.MarkIncomplete()
				sc.Warn("Refused to source unsafe nvm.sh (must be user-owned regular file or Homebrew Cellar symlink): " + nvmSh)
				sc.SetHeadline("unsafe nvm.sh")
				return
			}
			nvmSh = safeNvmSh

			nvmCmd := func(script string, timeout time.Duration, extraArgs ...string) runner.Result {
				return sc.RunCmd(ctx, nvmCmdSpec(sc.Config.NVMDir, nvmSh, script, timeout, extraArgs...))
			}
			nvmNetCmd := func(script string, timeout time.Duration, extraArgs ...string) runner.Result {
				spec := nvmCmdSpec(sc.Config.NVMDir, nvmSh, script, timeout, extraArgs...)
				spec.DisableStall = true
				return sc.RunCmdSmart(ctx, spec)
			}

			aliasTo := "lts/*"
			remoteCmd := "nvm version-remote --lts"
			if sc.Config.NodeChannel == "current" {
				aliasTo = "node"
				remoteCmd = "nvm version-remote node"
			}

			before := ResolveNVMDefaultVersion(sc.Config.NVMDir)
			if aborted, captive := sc.NetworkAborted(); aborted {
				reason := offlineReason(captive)
				sc.MarkIncomplete()
				sc.MarkNetworkError()
				if before != "" {
					sc.Warn(fmt.Sprintf("Skipped Node release check (%s); nvm left on %s", reason, before))
					sc.SetHeadline(reason + ", on " + before)
				} else {
					sc.Warn(fmt.Sprintf("Skipped Node release check (%s); nvm left as is", reason))
					sc.SetHeadline(reason)
				}
				return
			}

			// Fast path (~150ms HTTP + ETag): avoid spawning bash + sourcing nvm.sh just to check versions!
			target, ok := FetchLatestNodeVersion(ctx, sc.Feeds, sc.Config.NodeChannel)
			if !ok || target == "" {
				spec := nvmCmdSpec(sc.Config.NVMDir, nvmSh, remoteCmd, 30*time.Second)
				spec.SeparateStreams = true
				res := sc.Runner.Run(ctx, spec)
				target = lastNonEmptyLine(res.Stdout)
				ok = probeSucceeded(res)
			}
			if !ok || !IsValidNodeVersion(target) {
				sc.MarkIncomplete()
				sc.Warn("Couldn't reach Node release list (offline?); nvm left as is")
				sc.SetHeadline("release list unreachable")
				return
			}

			if before == "" {
				before = resolveNVMDefaultWithFallback(ctx, sc.Runner, sc.Config.NVMDir, nvmSh, 15*time.Second)
			}

			if sc.DryRun {
				if before == target {
					sc.OK(fmt.Sprintf("Node %s already default", target))
					sc.SetHeadline(target + " (current)")
				} else {
					sc.AddPendingUpdates(1)
					sc.OK(fmt.Sprintf("Node %s -> %s available", fallbackStr(before, "none"), target))
					sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", fallbackStr(before, "none"), target))
				}
				return
			}

			hasTarget := NVMHasVersion(sc.Config.NVMDir, target)
			if !hasTarget {
				hasTarget = sc.Runner.Run(ctx, nvmCmdSpec(sc.Config.NVMDir, nvmSh, `nvm ls "$3"`, 15*time.Second, target)).ExitCode == 0
			}

			var hl string
			installedOK := true
			fastCurrent := false
			if hasTarget && before == target {
				localNPM := ReadLocalNPMVersion(sc.Config.NVMDir, target)
				if ab, _ := sc.NetworkAborted(); !ab {
					if latestNPM, npmOK := FetchLatestNPMVersion(ctx, sc.Feeds); npmOK && localNPM != "" && localNPM == latestNPM {
						sc.OK(fmt.Sprintf("Node %s (default) and npm %s already latest", target, localNPM))
						sc.AddCurrent("Node (nvm)", target)
						sc.AddCurrent("npm (nvm)", localNPM)
						hl = fmt.Sprintf("%s (%s, default) · npm %s", target, sc.Config.NodeChannel, localNPM)
						fastCurrent = true
					}
				}
			}

			if !fastCurrent {
				if hasTarget {
					sc.OK(fmt.Sprintf("Node %s already installed", target))
					sc.AddCurrent("Node (nvm)", target)
					hl = fmt.Sprintf("%s (%s, default)", target, sc.Config.NodeChannel)
				} else if sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && state.IsMajorBump(before, target) {
					installedOK = false
					sc.Note(fmt.Sprintf("Deferred major Node bump %s -> %s in safe-apply", before, target))
					hl = fmt.Sprintf("%s -> %s deferred (major)", before, target)
				} else {
					res := nvmNetCmd(`nvm install "$3"`, 300*time.Second, target)
					if res.ExitCode == 0 {
						sc.OK("Installed Node " + target)
						sc.AddChange(state.Change{Group: "Node (nvm)", Old: fallbackStr(before, "none"), New: target})
						if before != "" {
							hl = fmt.Sprintf("%s -> %s (%s, default)", before, target, sc.Config.NodeChannel)
						} else {
							hl = fmt.Sprintf("%s (%s, default)", target, sc.Config.NodeChannel)
						}
					} else {
						installedOK = false
						sc.Fail(fmt.Sprintf("nvm install %s failed", target))
						sc.AddFix("nvm install " + target)
						hl = fmt.Sprintf("nvm install %s failed", target)
					}
				}

				// Only alias & update npm if the target version is actually installed (fixes v3.1 cascade bug).
				if installedOK {
					if before != target {
						if res := nvmCmd(`nvm alias default "$3"`, 15*time.Second, aliasTo); res.ExitCode == 0 {
							sc.OK("nvm default -> " + target)
						} else {
							sc.Fail("Couldn't set nvm default to " + aliasTo)
						}
					}

					// Check npm version via fast HTTP before spawning `nvm install-latest-npm`.
					localNPM := ReadLocalNPMVersion(sc.Config.NVMDir, target)
					var latestNPM string
					var npmOK bool
					if ab, _ := sc.NetworkAborted(); !ab {
						latestNPM, npmOK = FetchLatestNPMVersion(ctx, sc.Feeds)
					}
					if localNPM != "" && npmOK && localNPM == latestNPM {
						sc.OK(fmt.Sprintf("npm for Node %s is %s (latest)", target, localNPM))
						sc.AddCurrent("npm (nvm)", localNPM)
						hl += " · npm " + localNPM
					} else {
						// Prepend target nvm Node bin dir to PATH so Homebrew's /opt/homebrew/bin/npm
						// never shadows nvm's own npm during `nvm install-latest-npm`!
						const npmScript = `nvm use "$3" >/dev/null && export PATH="$NVM_DIR/versions/node/$3/bin:$PATH" && hash -r && npm0=$(npm -v 2>/dev/null) && echo "MACUP_NPM0=$npm0" && nvm install-latest-npm && npm1=$(npm -v 2>/dev/null) && echo "MACUP_NPM1=$npm1"`
						res := nvmNetCmd(npmScript, 180*time.Second, target)
						npm0 := extractKV(res.Output, "MACUP_NPM0=")
						npm1 := extractKV(res.Output, "MACUP_NPM1=")
						if res.ExitCode == 0 && npm1 != "" {
							sc.OK(fmt.Sprintf("npm for Node %s is %s", target, npm1))
							if npm0 != "" && npm0 != npm1 {
								sc.AddChange(state.Change{Group: "npm (nvm)", Old: npm0, New: npm1})
								hl += fmt.Sprintf(" · npm %s -> %s", npm0, npm1)
							} else {
								sc.AddCurrent("npm (nvm)", npm1)
								hl += " · npm " + npm1
							}
						} else {
							sc.Warn("Couldn't update npm inside nvm's Node " + target)
							sc.AddFix("nvm use " + target + " && nvm install-latest-npm")
						}
					}
				}
			}

			// Detect (and optionally prune) superseded patch Node versions within same major.
			pruneable := FindSupersededNvmVersions(sc.Config.NVMDir, target)
			if len(pruneable) > 0 {
				if sc.Config.NvmPruneOld {
					pruned := 0
					for _, ver := range pruneable {
						if !IsValidNodeVersion(ver) {
							continue
						}
						if r := nvmCmd(`nvm uninstall "$3"`, 30*time.Second, ver); r.ExitCode == 0 {
							pruned++
						}
					}
					if pruned > 0 {
						sc.AddDetail(fmt.Sprintf("Pruned %d superseded nvm patch versions: %s", pruned, strings.Join(pruneable, ", ")))
					}
				} else {
					sc.AddDetail(fmt.Sprintf("%d superseded nvm patch versions installed (%s); set nvm_prune_old = true in config.toml to auto-prune", len(pruneable), strings.Join(pruneable, ", ")))
				}
			}

			sc.SetHeadline(hl)
		},
	}
}

// FindSupersededNvmVersions returns older patch/minor installs within any major line
// that already has a newer installed version (never returns the active version).
func FindSupersededNvmVersions(nvmDir, keepVer string) []string {
	entries, err := os.ReadDir(filepath.Join(nvmDir, "versions", "node"))
	if err != nil {
		return nil
	}
	byMajor := make(map[string][]string)
	for _, e := range entries {
		if !e.IsDir() || !IsValidNodeVersion(e.Name()) {
			continue
		}
		major := strings.SplitN(strings.TrimPrefix(e.Name(), "v"), ".", 2)[0]
		byMajor[major] = append(byMajor[major], e.Name())
	}
	var old []string
	for _, vers := range byMajor {
		if len(vers) <= 1 {
			continue
		}
		sort.Slice(vers, func(i, j int) bool { return CompareSemver(vers[i], vers[j]) < 0 })
		for _, v := range vers[:len(vers)-1] {
			if v != keepVer {
				old = append(old, v)
			}
		}
	}
	sort.Strings(old)
	return old
}

func rustStep() *engine.Step {
	return &engine.Step{
		ID:        "rust",
		Name:      "Rust & Cargo crates",
		ShortName: "Rust",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateRust {
				sc.Note("Skipped (update_rust = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("rustup"); err != nil {
				sc.Note("rustup not installed")
				sc.SetHeadline("not installed")
				return
			}
			rustcVer := func() string {
				res := sc.Runner.Run(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"run", "stable", "rustc", "--version"}, Timeout: 10 * time.Second})
				if fields := strings.Fields(firstLine(res.Output)); len(fields) >= 2 {
					return fields[1]
				}
				res = sc.Runner.Run(ctx, runner.CmdSpec{Name: "rustc", Args: []string{"--version"}, Timeout: 10 * time.Second})
				if fields := strings.Fields(firstLine(res.Output)); len(fields) >= 2 {
					return fields[1]
				}
				return ""
			}
			before := rustcVer()
			if sc.DryRun {
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"check"}, Timeout: 30 * time.Second})
				if strings.Contains(res.Output, "Update available") {
					sc.AddPendingUpdates(1)
					sc.OK("rustup update available (on " + fallbackStr(before, "?") + ")")
					sc.SetHeadline("update available (dry-run)")
				} else {
					sc.OK("rustc " + fallbackStr(before, "?") + " up to date")
					sc.SetHeadline("rustc " + fallbackStr(before, "?"))
				}
				return
			}

			var hl string
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"update"}, Timeout: 300 * time.Second, DisableStall: true})
			after := rustcVer()
			if res.ExitCode == 0 {
				sc.OK("rustc " + fallbackStr(after, "?"))
				if before != "" && after != "" && before != after {
					sc.AddChange(state.Change{Group: "Rust", Name: "rustc", Old: before, New: after})
					hl = fmt.Sprintf("rustc %s -> %s", before, after)
				} else {
					sc.AddCurrent("rustc", fallbackStr(after, before))
					hl = "rustc " + fallbackStr(after, before)
				}
			} else {
				sc.Warn("rustup update failed: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("rustup update")
				hl = "rustup update failed"
			}

			if _, err := sc.Runner.LookPath("cargo-install-update"); err == nil {
				cres := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "cargo", Args: []string{"install-update", "-a"}, Timeout: 600 * time.Second, DisableStall: true})
				if cres.ExitCode == 0 {
					ups := ParseCargoUpdates(cres.Output)
					for _, u := range ups {
						sc.AddChange(u)
					}
					sc.OK(fmt.Sprintf("cargo crates: %d updated", len(ups)))
					if len(ups) == 0 {
						sc.AddCurrent("cargo crates", "all current")
						hl += " · crates current"
					} else {
						hl += " · " + plural(len(ups), "crate", "crates") + " updated"
					}
				} else {
					sc.Warn("cargo install-update failed: " + firstErrorLine(cres.Output, cres.ExitCode))
					sc.AddFix("cargo install-update -a")
					hl += " · crate update failed"
				}
			} else if n := countCargoInstalledCrates(); n > 0 {
				sc.Note(fmt.Sprintf("%s installed; run 'cargo install cargo-update' to auto-update them", plural(n, "global cargo crate", "global cargo crates")))
			}
			sc.SetHeadline(hl)
		},
	}
}

func cargoHomeDir() string { return envOrHomeDir("CARGO_HOME", ".cargo") }

func countCargoInstalledCrates() int {
	ch := cargoHomeDir()
	if ch == "" {
		return 0
	}
	data, ok := readBoundedRegularFile(filepath.Join(ch, ".crates2.json"), 1024*1024)
	if !ok {
		return 0
	}
	var doc struct {
		Installs map[string]json.RawMessage `json:"installs"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return 0
	}
	return len(doc.Installs)
}

// ParseCargoUpdates parses `cargo install-update -a` status table lines ending with "Yes".
func ParseCargoUpdates(out string) []state.Change {
	var changes []state.Change
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[len(f)-1] == "Yes" {
			if seen[f[0]] {
				continue
			}
			seen[f[0]] = true
			oldV := strings.TrimPrefix(f[1], "v")
			newV := strings.TrimPrefix(f[2], "v")
			changes = append(changes, state.Change{
				Group: "Cargo crates",
				Name:  f[0],
				Old:   oldV,
				New:   newV,
			})
		}
	}
	return changes
}

func uvStep() *engine.Step {
	return &engine.Step{
		ID:              "uv",
		Name:            "uv tools",
		ShortName:       "uv tools",
		Lane:            state.LaneToolchains,
		DependsOn:       []string{"uv-python"},
		WaitForFormulae: []string{"uv"},
		Autonomy:        engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateUVTools {
				sc.Note("Skipped (update_uv_tools = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("uv"); err != nil {
				sc.Note("uv not installed")
				sc.SetHeadline("not installed")
				return
			}
			if sc.DryRun {
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "uv", Args: []string{"tool", "list"}, Timeout: 15 * time.Second})
				sc.OK("uv tools checked (dry-run)")
				sc.SetHeadline(fmt.Sprintf("%d uv tools installed", countNonIndented(res.Output)))
				return
			}
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "uv", Args: []string{"tool", "upgrade", "--all"}, Timeout: 300 * time.Second})
			if res.ExitCode != 0 {
				sc.Warn("uv tool upgrade --all failed: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("uv tool upgrade --all")
				sc.SetHeadline("upgrade failed")
				return
			}
			sc.OK("uv tools upgraded")
			changes, tools := ParseUVChanges(res.Output)
			for _, ch := range changes {
				sc.AddChange(ch)
			}
			if len(changes) == 0 {
				sc.AddCurrent("uv tools", "all current")
				sc.SetHeadline("all tools current")
			} else {
				sc.SetHeadline(fmt.Sprintf("%s in %s", plural(len(changes), "change", "changes"), strings.Join(tools, ", ")))
			}
		},
	}
}

var (
	reUVUpdated  = regexp.MustCompile(`^Updated (\S+) v?(\S+) -> v?(\S+)`)
	reUVModified = regexp.MustCompile(`^Modified (\S+) environment`)
	reUVDepDel   = regexp.MustCompile(`^ - ([^ =]+)==(\S+)`)
	reUVDepAdd   = regexp.MustCompile(`^ \+ ([^ =]+)==(\S+)`)
)

// ParseUVChanges parses `uv tool upgrade --all` output including transitive environment upgrades.
func ParseUVChanges(out string) ([]state.Change, []string) {
	var changes []state.Change
	toolSeen := make(map[string]bool)
	var tools []string
	addTool := func(t string) {
		if !toolSeen[t] {
			toolSeen[t] = true
			tools = append(tools, t)
		}
	}

	env := ""
	oldDeps := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		if m := reUVUpdated.FindStringSubmatch(line); len(m) == 4 {
			env = ""
			addTool(m[1])
			changes = append(changes, state.Change{Group: "uv tools", Name: m[1], Old: m[2], New: m[3]})
			continue
		}
		if m := reUVModified.FindStringSubmatch(line); len(m) == 2 {
			env = m[1]
			oldDeps = make(map[string]string)
			continue
		}
		if env != "" {
			if m := reUVDepDel.FindStringSubmatch(line); len(m) == 3 {
				oldDeps[m[1]] = m[2]
				continue
			}
			if m := reUVDepAdd.FindStringSubmatch(line); len(m) == 3 {
				oldV := oldDeps[m[1]]
				if oldV == "" {
					oldV = "?"
				}
				addTool(env)
				changes = append(changes, state.Change{
					Group:   "uv tools",
					Name:    env + ": " + m[1],
					Old:     oldV,
					New:     m[2],
					Display: fmt.Sprintf("%s: %s %s -> %s", env, m[1], oldV, m[2]),
				})
			}
		}
	}
	return changes, tools
}

func pipxStep() *engine.Step {
	return &engine.Step{
		ID:              "pipx",
		Name:            "pipx packages",
		ShortName:       "pipx",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"pipx", "python@"},
		Autonomy:        engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdatePipx {
				sc.Note("Skipped (update_pipx = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("pipx"); err != nil {
				sc.Note("pipx not installed")
				sc.SetHeadline("not installed")
				return
			}
			before := pipxVersions(ctx, sc.Runner)
			if len(before) == 0 {
				sc.OK("No pipx packages installed")
				sc.SetHeadline("none installed")
				return
			}
			if sc.DryRun {
				sc.OK(fmt.Sprintf("%d pipx packages installed (dry-run)", len(before)))
				sc.SetHeadline(fmt.Sprintf("%d installed (dry-run)", len(before)))
				return
			}
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "pipx", Args: []string{"upgrade-all"}, Timeout: 300 * time.Second})
			if res.ExitCode != 0 {
				sc.Warn("pipx upgrade-all failed: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("pipx upgrade-all")
				sc.SetHeadline("upgrade failed")
				return
			}
			after := pipxVersions(ctx, sc.Runner)
			var updated []string
			for name, newV := range after {
				oldV := before[name]
				if oldV != "" && oldV != newV {
					sc.AddChange(state.Change{Group: "pipx", Name: name, Old: oldV, New: newV})
					updated = append(updated, fmt.Sprintf("%s %s -> %s", name, oldV, newV))
				} else {
					sc.AddCurrent(name, newV)
				}
			}
			sort.Strings(updated)
			sc.OK("pipx packages checked")
			if len(updated) > 0 {
				sc.SetHeadline("updated: " + strings.Join(updated, ", "))
			} else {
				sc.SetHeadline(fmt.Sprintf("%d current", len(after)))
			}
		},
	}
}

func pipxVersions(ctx context.Context, r runner.Runner) map[string]string {
	res := r.Run(ctx, runner.CmdSpec{Name: "pipx", Args: []string{"list", "--json"}, Timeout: 15 * time.Second})
	out := make(map[string]string)
	start := strings.IndexByte(res.Output, '{')
	if start < 0 {
		return out
	}
	var parsed struct {
		Venvs map[string]struct {
			Metadata struct {
				MainPackage struct {
					PackageVersion string `json:"package_version"`
				} `json:"main_package"`
			} `json:"metadata"`
		} `json:"venvs"`
	}
	if json.Unmarshal([]byte(res.Output[start:]), &parsed) == nil {
		for k, v := range parsed.Venvs {
			out[k] = v.Metadata.MainPackage.PackageVersion
		}
	}
	return out
}
