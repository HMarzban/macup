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

func nvmStep() *engine.Step {
	return &engine.Step{
		ID:        "nvm",
		Name:      "Node via nvm",
		ShortName: "Node (nvm)",
		Lane:      state.LaneToolchains,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			nvmSh := filepath.Join(sc.Config.NVMDir, "nvm.sh")
			if _, err := os.Stat(nvmSh); err != nil {
				sc.Note("nvm not found at " + sc.Config.NVMDir)
				sc.SetHeadline("not installed")
				return
			}

			nvmCmd := func(script string, timeout time.Duration) runner.Result {
				full := fmt.Sprintf("export NVM_DIR=%q; . %q --no-use; %s", sc.Config.NVMDir, nvmSh, script)
				return sc.RunCmd(ctx, runner.CmdSpec{
					Name:    "bash",
					Args:    []string{"-c", full},
					Timeout: timeout,
				})
			}

			aliasTo := "lts/*"
			remoteCmd := "nvm version-remote --lts"
			if sc.Config.NodeChannel == "current" {
				aliasTo = "node"
				remoteCmd = "nvm version-remote node"
			}

			cacheDir := filepath.Join(sc.Config.StateDir, "cache")
			// Fast path (~150ms HTTP + ETag): avoid spawning bash + sourcing nvm.sh just to check versions!
			target, ok := FetchLatestNodeVersion(ctx, cacheDir, sc.Config.NodeChannel)
			if !ok || target == "" {
				target = lastNonEmptyLine(sc.Runner.Run(ctx, runner.CmdSpec{
					Name:    "bash",
					Args:    []string{"-c", fmt.Sprintf("export NVM_DIR=%q; . %q --no-use; %s", sc.Config.NVMDir, nvmSh, remoteCmd)},
					Timeout: 30 * time.Second,
				}).Output)
			}
			if target == "" || target == "N/A" {
				sc.Warn("Couldn't reach Node release list (offline?); nvm left as is")
				sc.SetHeadline("release list unreachable")
				return
			}

			before := ResolveNVMDefaultVersion(sc.Config.NVMDir)
			if before == "" {
				before = lastNonEmptyLine(sc.Runner.Run(ctx, runner.CmdSpec{
					Name:    "bash",
					Args:    []string{"-c", fmt.Sprintf("export NVM_DIR=%q; . %q --no-use; nvm version default", sc.Config.NVMDir, nvmSh)},
					Timeout: 15 * time.Second,
				}).Output)
				if before == "N/A" {
					before = ""
				}
			}

			if sc.DryRun {
				if before == target {
					sc.OK(fmt.Sprintf("Node %s already default", target))
					sc.SetHeadline(target + " (current)")
				} else {
					sc.OK(fmt.Sprintf("Node %s -> %s available", fallbackStr(before, "none"), target))
					sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", fallbackStr(before, "none"), target))
				}
				return
			}

			hasTarget := NVMHasVersion(sc.Config.NVMDir, target)
			if !hasTarget {
				hasTarget = sc.Runner.Run(ctx, runner.CmdSpec{
					Name:    "bash",
					Args:    []string{"-c", fmt.Sprintf("export NVM_DIR=%q; . %q --no-use; nvm ls %q", sc.Config.NVMDir, nvmSh, target)},
					Timeout: 15 * time.Second,
				}).ExitCode == 0
			}

			var hl string
			installedOK := true
			fastCurrent := false
			if hasTarget && before == target {
				localNPM := ReadLocalNPMVersion(sc.Config.NVMDir, target)
				if latestNPM, npmOK := FetchLatestNPMVersion(ctx, cacheDir); npmOK && localNPM != "" && localNPM == latestNPM {
					sc.OK(fmt.Sprintf("Node %s (default) and npm %s already latest", target, localNPM))
					sc.AddCurrent("Node (nvm)", target)
					sc.AddCurrent("npm (nvm)", localNPM)
					hl = fmt.Sprintf("%s (%s, default) · npm %s", target, sc.Config.NodeChannel, localNPM)
					fastCurrent = true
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
					res := nvmCmd(fmt.Sprintf("nvm install %q", target), 300*time.Second)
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
						if res := nvmCmd(fmt.Sprintf("nvm alias default %q", aliasTo), 15*time.Second); res.ExitCode == 0 {
							sc.OK("nvm default -> " + target)
						} else {
							sc.Fail("Couldn't set nvm default to " + aliasTo)
						}
					}

					// Check npm version via fast HTTP before spawning `nvm install-latest-npm`.
					localNPM := ReadLocalNPMVersion(sc.Config.NVMDir, target)
					latestNPM, npmOK := FetchLatestNPMVersion(ctx, cacheDir)
					if localNPM != "" && npmOK && localNPM == latestNPM {
						sc.OK(fmt.Sprintf("npm for Node %s is %s (latest)", target, localNPM))
						sc.AddCurrent("npm (nvm)", localNPM)
						hl += " · npm " + localNPM
					} else {
						// Prepend target nvm Node bin dir to PATH so Homebrew's /opt/homebrew/bin/npm
						// never shadows nvm's own npm during `nvm install-latest-npm`!
						npmScript := fmt.Sprintf(`nvm use %q >/dev/null && export PATH="$NVM_DIR/versions/node/%s/bin:$PATH" && hash -r && npm0=$(npm -v 2>/dev/null) && echo "MACUP_NPM0=$npm0" && nvm install-latest-npm && npm1=$(npm -v 2>/dev/null) && echo "MACUP_NPM1=$npm1"`, target, target)
						res := nvmCmd(npmScript, 180*time.Second)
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
						if r := nvmCmd(fmt.Sprintf("nvm uninstall %q", ver), 30*time.Second); r.ExitCode == 0 {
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
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "v") {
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
					sc.OK("rustup update available (on " + fallbackStr(before, "?") + ")")
					sc.SetHeadline("update available (dry-run)")
				} else {
					sc.OK("rustc " + fallbackStr(before, "?") + " up to date")
					sc.SetHeadline("rustc " + fallbackStr(before, "?"))
				}
				return
			}

			var hl string
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "rustup", Args: []string{"update"}, Timeout: 300 * time.Second})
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
				cres := sc.RunCmd(ctx, runner.CmdSpec{Name: "cargo", Args: []string{"install-update", "-a"}, Timeout: 600 * time.Second})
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
			}
			sc.SetHeadline(hl)
		},
	}
}

// ParseCargoUpdates parses `cargo install-update -a` status table lines ending with "Yes".
func ParseCargoUpdates(out string) []state.Change {
	var changes []state.Change
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[len(f)-1] == "Yes" {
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
		ID:        "uv",
		Name:      "uv tools",
		ShortName: "uv tools",
		Lane:      state.LaneToolchains,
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
		ID:        "pipx",
		Name:      "pipx packages",
		ShortName: "pipx",
		Lane:      state.LaneToolchains,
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

func bunStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "bun",
		Name:      "bun & global packages",
		ShortName: "bun",
		Lane:      state.LaneToolchains,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateBun {
				sc.Note("Skipped (update_bun = false)")
				sc.SetHeadline("skipped")
				return
			}
			bunPath, err := sc.Runner.LookPath("bun")
			if err != nil {
				sc.Note("bun not installed")
				sc.SetHeadline("not installed")
				return
			}
			managedByBrew := brew != nil && bunPath == filepath.Join(brew.Prefix, "bin", "bun")
			before := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"--version"}, Timeout: 10 * time.Second}).Output)

			if sc.DryRun {
				sc.OK("bun " + before + " (dry-run)")
				sc.SetHeadline(before + " (dry-run)")
				return
			}

			var hl string
			if managedByBrew {
				sc.OK(fmt.Sprintf("bun %s (Homebrew-managed)", before))
				sc.AddCurrent("bun", before)
				hl = before + " (brew)"
			} else {
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"upgrade"}, Timeout: 180 * time.Second})
				after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"--version"}, Timeout: 10 * time.Second}).Output)
				switch {
				case res.ExitCode == 0 && after != "":
					if before != "" && before != after {
						sc.OK(fmt.Sprintf("bun %s -> %s", before, after))
						sc.AddChange(state.Change{Group: "bun", Old: before, New: after})
						hl = fmt.Sprintf("%s -> %s", before, after)
					} else {
						sc.OK(fmt.Sprintf("bun already latest (%s)", after))
						sc.AddCurrent("bun", after)
						hl = after + " (latest)"
					}
				case strings.Contains(res.Output, "HTTPForbidden") || strings.Contains(res.Output, "403"):
					sc.Warn(fmt.Sprintf("bun couldn't check for updates: GitHub rate limit (on %s)", before))
					hl = "rate limited, on " + before
				default:
					sc.Warn(fmt.Sprintf("bun upgrade failed (on %s): %s", before, firstErrorLine(res.Output, res.ExitCode)))
					sc.AddFix("bun upgrade")
					hl = "upgrade failed, on " + before
				}
			}

			// Future-proof: automatically update global bun packages if any exist!
			home, _ := os.UserHomeDir()
			gPkg := filepath.Join(home, ".bun", "install", "global", "package.json")
			if hasJSONDeps(gPkg) {
				gres := sc.RunCmd(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"update", "-g"}, Timeout: 120 * time.Second})
				if gres.ExitCode == 0 {
					hl += " · globals updated"
				} else {
					sc.Warn("bun global package update failed")
					sc.AddFix("bun update -g")
				}
			}
			sc.SetHeadline(hl)
		},
	}
}

// GoToolInfo holds dynamically discovered metadata from `go version -m <binary>`.
type GoToolInfo struct {
	Binary  string
	PkgPath string // e.g. golang.org/x/tools/gopls
	ModPath string
	Version string
}

// ParseGoVersionM extracts package path and module version from `go version -m` output.
func ParseGoVersionM(binName, out string) (GoToolInfo, bool) {
	info := GoToolInfo{Binary: binName}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if f[0] == "path" && info.PkgPath == "" {
			info.PkgPath = f[1]
		}
		if f[0] == "mod" && len(f) >= 3 && info.ModPath == "" {
			info.ModPath = f[1]
			info.Version = f[2]
		}
	}
	// Skip local dev binaries (version "(devel)") or non-module paths (no domain dot).
	if info.PkgPath == "" || info.Version == "" || info.Version == "(devel)" || !strings.Contains(info.PkgPath, ".") {
		return info, false
	}
	return info, true
}

func goToolsStep() *engine.Step {
	return &engine.Step{
		ID:        "go-tools",
		Name:      "Go tools (auto-discovered)",
		ShortName: "Go tools",
		Lane:      state.LaneToolchains,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateGoTools {
				sc.Note("Skipped (update_go_tools = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("go"); err != nil {
				sc.Note("go not installed")
				sc.SetHeadline("not installed")
				return
			}
			gobin := strings.TrimSpace(sc.Runner.Run(ctx, runner.CmdSpec{Name: "go", Args: []string{"env", "GOBIN"}, Timeout: 5 * time.Second}).Output)
			if gobin == "" {
				gopath := strings.TrimSpace(sc.Runner.Run(ctx, runner.CmdSpec{Name: "go", Args: []string{"env", "GOPATH"}, Timeout: 5 * time.Second}).Output)
				if first, _, _ := strings.Cut(gopath, ":"); first != "" {
					gobin = filepath.Join(first, "bin")
				}
			}
			if gobin == "" {
				sc.Note("No GOBIN/GOPATH configured")
				sc.SetHeadline("no GOBIN")
				return
			}

			// Dynamically discover EVERY Go module binary installed in $GOBIN!
			entries, err := os.ReadDir(gobin)
			if err != nil {
				sc.Note("No Go binaries in " + state.ShortPath(gobin))
				sc.SetHeadline("no Go tools")
				return
			}
			var tools []GoToolInfo
			for _, e := range entries {
				if e.IsDir() || sc.Config.IsIgnored(sc.Config.IgnoreGoTools, e.Name()) {
					continue
				}
				full := filepath.Join(gobin, e.Name())
				info, err := os.Stat(full)
				if err != nil || info.Mode()&0o111 == 0 {
					continue
				}
				res := sc.Runner.Run(ctx, runner.CmdSpec{Name: "go", Args: []string{"version", "-m", full}, Timeout: 5 * time.Second})
				if t, ok := ParseGoVersionM(e.Name(), res.Output); ok {
					tools = append(tools, t)
				}
			}
			if len(tools) == 0 {
				sc.Note("No versioned Go CLI tools in " + state.ShortPath(gobin))
				sc.SetHeadline("no Go tools")
				return
			}
			if sc.DryRun {
				names := make([]string, len(tools))
				for i, t := range tools {
					names[i] = t.Binary + " " + t.Version
				}
				sc.OK(fmt.Sprintf("Discovered %d Go tools: %s", len(tools), strings.Join(names, ", ")))
				sc.SetHeadline(fmt.Sprintf("%d discovered (dry-run)", len(tools)))
				return
			}

			// Check proxy.golang.org/@latest concurrently first (~150ms); only invoke `go install`
			// when a newer release exists or the module isn't on the public proxy!
			goPrivate := strings.TrimSpace(sc.Runner.Run(ctx, runner.CmdSpec{Name: "go", Args: []string{"env", "GOPRIVATE"}, Timeout: 5 * time.Second}).Output)
			type goRes struct {
				tool     GoToolInfo
				after    string
				failed   bool
				deferred bool
				errMsg   string
			}
			results := make([]goRes, len(tools))
			sem := make(chan struct{}, 4)
			var wg sync.WaitGroup
			for i, t := range tools {
				wg.Add(1)
				go func(idx int, tool GoToolInfo) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					if ctx.Err() != nil {
						return
					}
					if latest, ok := FetchGoLatestVersion(ctx, tool.ModPath, goPrivate); ok {
						if latest == tool.Version {
							results[idx] = goRes{tool: tool, after: tool.Version}
							return
						}
						if sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && state.IsMajorBump(tool.Version, latest) {
							results[idx] = goRes{tool: tool, after: tool.Version, deferred: true}
							sc.Note(fmt.Sprintf("Deferred major Go tool bump %s %s -> %s (safe-apply)", tool.Binary, tool.Version, latest))
							return
						}
					}
					sc.SetActivity("go install " + tool.Binary + "@latest")
					r := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name:    "go",
						Args:    []string{"install", tool.PkgPath + "@latest"},
						Timeout: 300 * time.Second,
					})
					if r.ExitCode != 0 {
						results[idx] = goRes{tool: tool, failed: true, errMsg: firstErrorLine(r.Output, r.ExitCode)}
						return
					}
					vr := sc.Runner.Run(ctx, runner.CmdSpec{Name: "go", Args: []string{"version", "-m", filepath.Join(gobin, tool.Binary)}, Timeout: 5 * time.Second})
					after := tool.Version
					if parsed, ok := ParseGoVersionM(tool.Binary, vr.Output); ok {
						after = parsed.Version
					}
					results[idx] = goRes{tool: tool, after: after}
				}(i, t)
			}
			wg.Wait()

			var upd, cur, failNames []string
			for _, r := range results {
				if r.tool.Binary == "" {
					continue
				}
				if r.failed {
					sc.Warn(fmt.Sprintf("go install %s failed: %s", r.tool.Binary, r.errMsg))
					sc.AddFix("go install " + r.tool.PkgPath + "@latest")
					failNames = append(failNames, r.tool.Binary)
					continue
				}
				sc.OK(fmt.Sprintf("%s %s", r.tool.Binary, r.after))
				if r.after != r.tool.Version {
					sc.AddChange(state.Change{Group: "Go tools", Name: r.tool.Binary, Old: r.tool.Version, New: r.after})
					upd = append(upd, fmt.Sprintf("%s %s -> %s", r.tool.Binary, r.tool.Version, r.after))
				} else {
					sc.AddCurrent(r.tool.Binary, r.after)
					cur = append(cur, fmt.Sprintf("%s %s", r.tool.Binary, r.after))
				}
			}

			// Honest headline: never claims "3 current" when tools failed (fixes v3.1 bug!).
			var parts []string
			if len(upd) > 0 {
				parts = append(parts, "updated: "+strings.Join(upd, ", "))
			}
			if len(cur) > 0 {
				parts = append(parts, fmt.Sprintf("%d current: %s", len(cur), strings.Join(cur, ", ")))
			}
			if len(failNames) > 0 {
				parts = append(parts, fmt.Sprintf("%d failed: %s", len(failNames), strings.Join(failNames, ", ")))
			}
			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}

// Auto-discovered optional ecosystems: dormant (0 clutter) until the user installs them!
func autoDiscoveredEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		{
			ID:             "pnpm-global",
			Name:           "pnpm global packages",
			ShortName:      "pnpm global",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				if _, err := r.LookPath("pnpm"); err != nil {
					return false
				}
				res := r.Run(ctx, runner.CmdSpec{Name: "pnpm", Args: []string{"list", "-g", "--depth=0", "--json"}, Timeout: 5 * time.Second})
				var list []struct {
					Dependencies map[string]interface{} `json:"dependencies"`
				}
				if json.Unmarshal([]byte(strings.TrimSpace(res.Output)), &list) != nil {
					return false
				}
				for _, entry := range list {
					if len(entry.Dependencies) > 0 {
						return true
					}
				}
				return false
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("pnpm global packages present (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "pnpm", Args: []string{"update", "-g", "--latest"}, Timeout: 180 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("pnpm global packages updated")
					sc.SetHeadline("globals updated")
				} else {
					sc.Warn("pnpm update -g failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("pnpm update -g --latest")
				}
			},
		},
		{
			ID:             "gh-extensions",
			Name:           "GitHub CLI extensions",
			ShortName:      "gh extensions",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				if _, err := r.LookPath("gh"); err != nil {
					return false
				}
				res := r.Run(ctx, runner.CmdSpec{Name: "gh", Args: []string{"extension", "list"}, Timeout: 5 * time.Second})
				return res.ExitCode == 0 && strings.TrimSpace(res.Output) != ""
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("gh extensions present (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "gh", Args: []string{"extension", "upgrade", "--all"}, Timeout: 120 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("GitHub CLI extensions upgraded")
					sc.SetHeadline("extensions current")
				} else {
					sc.Warn("gh extension upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("gh extension upgrade --all")
				}
			},
		},
		{
			ID:             "composer-global",
			Name:           "Composer global packages",
			ShortName:      "Composer global",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				if _, err := r.LookPath("composer"); err != nil {
					return false
				}
				home, _ := os.UserHomeDir()
				return hasJSONRequire(filepath.Join(home, ".composer", "composer.json")) ||
					hasJSONRequire(filepath.Join(home, ".config", "composer", "composer.json"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("Composer global packages present (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "composer", Args: []string{"global", "update", "--no-interaction"}, Timeout: 180 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("Composer global packages updated")
					sc.SetHeadline("globals updated")
				} else {
					sc.Warn("composer global update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("composer global update")
				}
			},
		},
		{
			ID:             "mise",
			Name:           "mise tools",
			ShortName:      "mise",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				_, err := r.LookPath("mise")
				return err == nil
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					res := sc.RunCmd(ctx, runner.CmdSpec{Name: "mise", Args: []string{"outdated"}, Timeout: 30 * time.Second})
					sc.OK("mise checked: " + fallbackStr(firstLine(res.Output), "up to date"))
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "mise", Args: []string{"upgrade"}, Timeout: 300 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("mise tools upgraded")
					sc.SetHeadline("upgraded")
				} else {
					sc.Warn("mise upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("mise upgrade")
				}
			},
		},
		{
			ID:             "deno-self",
			Name:           "Deno (standalone)",
			ShortName:      "Deno",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				p, err := r.LookPath("deno")
				if err != nil {
					return false
				}
				return brew == nil || p != filepath.Join(brew.Prefix, "bin", "deno")
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				before := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "deno", Args: []string{"--version"}, Timeout: 5 * time.Second}).Output)
				if sc.DryRun {
					sc.OK(before + " (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "deno", Args: []string{"upgrade"}, Timeout: 180 * time.Second})
				after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "deno", Args: []string{"--version"}, Timeout: 5 * time.Second}).Output)
				if res.ExitCode == 0 {
					if before != "" && after != "" && before != after {
						sc.AddChange(state.Change{Group: "Deno", Old: before, New: after})
					} else {
						sc.AddCurrent("Deno", after)
					}
					sc.OK("Deno up to date")
				} else {
					sc.Warn("deno upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("deno upgrade")
				}
			},
		},
		{
			ID:             "flutter",
			Name:           "Flutter SDK",
			ShortName:      "Flutter",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				_, err := r.LookPath("flutter")
				return err == nil
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("Flutter detected (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "flutter", Args: []string{"upgrade"}, Timeout: 300 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("Flutter upgraded")
					sc.SetHeadline("upgraded")
				} else {
					sc.Warn("flutter upgrade failed")
					sc.AddFix("flutter upgrade")
				}
			},
		},
		{
			ID:             "agy-cli",
			Name:           "Antigravity CLI (agy)",
			ShortName:      "agy CLI",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				_, err := r.LookPath("agy")
				return err == nil
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				before := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "agy", Args: []string{"--version"}, Timeout: 10 * time.Second}).Output)
				if sc.DryRun {
					sc.OK("agy " + fallbackStr(before, "installed") + " (dry-run)")
					sc.SetHeadline(fallbackStr(before, "installed") + " (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "agy", Args: []string{"update"}, Timeout: 120 * time.Second})
				after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "agy", Args: []string{"--version"}, Timeout: 10 * time.Second}).Output)
				if res.ExitCode == 0 {
					if before != "" && after != "" && before != after {
						sc.OK(fmt.Sprintf("agy %s -> %s", before, after))
						sc.AddChange(state.Change{Group: "agy CLI", Old: before, New: after})
						sc.SetHeadline(fmt.Sprintf("%s -> %s", before, after))
					} else {
						v := fallbackStr(after, before)
						sc.OK("agy already latest (" + v + ")")
						sc.AddCurrent("agy CLI", v)
						sc.SetHeadline(v + " (latest)")
					}
				} else {
					sc.Warn("agy update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("agy update")
					sc.SetHeadline("update failed, on " + fallbackStr(before, "?"))
				}
			},
		},
		{
			ID:             "gcloud",
			Name:           "Google Cloud SDK",
			ShortName:      "gcloud",
			Lane:           state.LaneToolchains,
			AutoDiscovered: true,
			Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
				_, err := r.LookPath("gcloud")
				return err == nil
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("gcloud detected (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "gcloud", Args: []string{"components", "update", "--quiet"}, Timeout: 300 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("gcloud components updated")
					sc.SetHeadline("updated")
				} else {
					sc.Warn("gcloud components update failed")
					sc.AddFix("gcloud components update")
				}
			},
		},
	}
}
