package providers

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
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

			nvmCmd := func(script string, timeout time.Duration, extraArgs ...string) runner.Result {
				args := []string{"-c", `export NVM_DIR="$1"; . "$2" --no-use; ` + script, "_", sc.Config.NVMDir, nvmSh}
				args = append(args, extraArgs...)
				return sc.RunCmd(ctx, runner.CmdSpec{
					Name:    "/bin/bash",
					Args:    args,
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
					Name:    "/bin/bash",
					Args:    []string{"-c", `export NVM_DIR="$1"; . "$2" --no-use; ` + remoteCmd, "_", sc.Config.NVMDir, nvmSh},
					Timeout: 30 * time.Second,
				}).Output)
			}
			if target == "" || target == "N/A" || !IsValidNodeVersion(target) {
				sc.Warn("Couldn't reach Node release list (offline?); nvm left as is")
				sc.SetHeadline("release list unreachable")
				return
			}

			before := ResolveNVMDefaultVersion(sc.Config.NVMDir)
			if before == "" {
				before = lastNonEmptyLine(sc.Runner.Run(ctx, runner.CmdSpec{
					Name:    "/bin/bash",
					Args:    []string{"-c", `export NVM_DIR="$1"; . "$2" --no-use; nvm version default`, "_", sc.Config.NVMDir, nvmSh},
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
					Name:    "/bin/bash",
					Args:    []string{"-c", `export NVM_DIR="$1"; . "$2" --no-use; nvm ls "$3"`, "_", sc.Config.NVMDir, nvmSh, target},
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
					res := nvmCmd(`nvm install "$3"`, 300*time.Second, target)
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
					latestNPM, npmOK := FetchLatestNPMVersion(ctx, cacheDir)
					if localNPM != "" && npmOK && localNPM == latestNPM {
						sc.OK(fmt.Sprintf("npm for Node %s is %s (latest)", target, localNPM))
						sc.AddCurrent("npm (nvm)", localNPM)
						hl += " · npm " + localNPM
					} else {
						// Prepend target nvm Node bin dir to PATH so Homebrew's /opt/homebrew/bin/npm
						// never shadows nvm's own npm during `nvm install-latest-npm`!
						const npmScript = `nvm use "$3" >/dev/null && export PATH="$NVM_DIR/versions/node/$3/bin:$PATH" && hash -r && npm0=$(npm -v 2>/dev/null) && echo "MACUP_NPM0=$npm0" && nvm install-latest-npm && npm1=$(npm -v 2>/dev/null) && echo "MACUP_NPM1=$npm1"`
						res := nvmCmd(npmScript, 180*time.Second, target)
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
		Autonomy:  engine.AutonomySafe,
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
		Autonomy:  engine.AutonomySafe,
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
		Autonomy:  engine.AutonomySafe,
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

// GoToolInfo holds dynamically discovered metadata from debug/buildinfo (or `go version -m`).
type GoToolInfo struct {
	Binary  string
	PkgPath string // e.g. golang.org/x/tools/gopls
	ModPath string
	Version string
	Arch    string // e.g. "arm64" | "amd64"
}

// ReadGoBinaryInfo extracts module path, version, and GOARCH directly from a compiled Go binary
// via stdlib debug/buildinfo.ReadFile (<0.2ms/bin, zero `go version -m` subprocesses!).
func ReadGoBinaryInfo(binName, fullPath string) (GoToolInfo, bool) {
	bi, err := buildinfo.ReadFile(fullPath)
	if err != nil || bi == nil {
		return GoToolInfo{}, false
	}
	info := GoToolInfo{
		Binary:  binName,
		PkgPath: strings.TrimSpace(bi.Path),
		ModPath: strings.TrimSpace(bi.Main.Path),
		Version: strings.TrimSpace(bi.Main.Version),
	}
	for _, s := range bi.Settings {
		if s.Key == "GOARCH" {
			info.Arch = strings.TrimSpace(s.Value)
			break
		}
	}
	if info.Arch == "" {
		info.Arch = InspectMachOArch(fullPath)
	}
	// Skip local dev binaries (version "(devel)") or invalid module/package paths.
	if info.Version == "" || info.Version == "(devel)" || !IsValidGoModulePath(info.PkgPath) {
		return info, false
	}
	if info.ModPath != "" && !IsValidGoModulePath(info.ModPath) {
		return info, false
	}
	return info, true
}

type goEnvInfo struct {
	gobin     string
	goPrivate string
	goNoProxy string
	goNoSumDB string
	goProxy   string
}

func resolveGoEnvFast(ctx context.Context, r runner.Runner) goEnvInfo {
	env := goEnvInfo{
		gobin:     strings.TrimSpace(os.Getenv("GOBIN")),
		goPrivate: strings.TrimSpace(os.Getenv("GOPRIVATE")),
		goNoProxy: strings.TrimSpace(os.Getenv("GONOPROXY")),
		goNoSumDB: strings.TrimSpace(os.Getenv("GONOSUMDB")),
		goProxy:   strings.TrimSpace(os.Getenv("GOPROXY")),
	}
	if env.gobin == "" {
		if gp := strings.TrimSpace(os.Getenv("GOPATH")); gp != "" {
			if first, _, _ := strings.Cut(gp, ":"); first != "" {
				env.gobin = filepath.Join(first, "bin")
			}
		}
	}
	// Always query `go env -json` once when runner is available so persisted `go env -w GOPRIVATE/GONOPROXY/GOPROXY`
	// settings in ~/Library/Application Support/go/env are never silently skipped!
	if r != nil {
		res := r.Run(ctx, runner.CmdSpec{
			Name:    "go",
			Args:    []string{"env", "-json", "GOBIN", "GOPATH", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOPROXY"},
			Timeout: 5 * time.Second,
		})
		if res.ExitCode == 0 {
			var parsed struct {
				GOBIN     string `json:"GOBIN"`
				GOPATH    string `json:"GOPATH"`
				GOPRIVATE string `json:"GOPRIVATE"`
				GONOPROXY string `json:"GONOPROXY"`
				GONOSUMDB string `json:"GONOSUMDB"`
				GOPROXY   string `json:"GOPROXY"`
			}
			if json.Unmarshal([]byte(res.Output), &parsed) == nil {
				if parsed.GOPRIVATE != "" {
					env.goPrivate = strings.TrimSpace(parsed.GOPRIVATE)
				}
				if parsed.GONOPROXY != "" {
					env.goNoProxy = strings.TrimSpace(parsed.GONOPROXY)
				}
				if parsed.GONOSUMDB != "" {
					env.goNoSumDB = strings.TrimSpace(parsed.GONOSUMDB)
				}
				if parsed.GOPROXY != "" {
					env.goProxy = strings.TrimSpace(parsed.GOPROXY)
				}
				if env.gobin == "" {
					if strings.TrimSpace(parsed.GOBIN) != "" {
						env.gobin = strings.TrimSpace(parsed.GOBIN)
					} else if first, _, _ := strings.Cut(strings.TrimSpace(parsed.GOPATH), ":"); first != "" {
						env.gobin = filepath.Join(first, "bin")
					}
				}
			}
		}
	}
	if env.gobin == "" {
		if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
			cand := filepath.Join(home, "go", "bin")
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				env.gobin = cand
			}
		}
	}
	return env
}

func goProxyAllowsPublic(goProxy string) bool {
	goProxy = strings.TrimSpace(goProxy)
	if goProxy == "" {
		return true
	}
	low := strings.ToLower(goProxy)
	if low == "off" || low == "direct" {
		return false
	}
	return strings.Contains(low, "https://proxy.golang.org")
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
	// Skip local dev binaries (version "(devel)") or invalid module/package paths.
	if info.Version == "" || info.Version == "(devel)" || !IsValidGoModulePath(info.PkgPath) {
		return info, false
	}
	if info.ModPath != "" && !IsValidGoModulePath(info.ModPath) {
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
		Autonomy:  engine.AutonomySafe,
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
			goEnv := resolveGoEnvFast(ctx, sc.Runner)
			gobin := goEnv.gobin
			if gobin == "" {
				sc.Note("No GOBIN/GOPATH configured")
				sc.SetHeadline("no GOBIN")
				return
			}
			allowPublicProxy := goProxyAllowsPublic(goEnv.goProxy)
			privatePatterns := strings.Join([]string{goEnv.goPrivate, goEnv.goNoProxy, goEnv.goNoSumDB}, ",")

			// Dynamically discover EVERY Go module binary in $GOBIN via pure-Go debug/buildinfo (0 forks!).
			entries, err := os.ReadDir(gobin)
			if err != nil {
				sc.Note("No Go binaries in " + state.ShortPath(gobin))
				sc.SetHeadline("no Go tools")
				return
			}
			var tools []GoToolInfo
			var rosettaBins []string
			for _, e := range entries {
				if e.IsDir() || sc.Config.IsIgnored(sc.Config.IgnoreGoTools, e.Name()) {
					continue
				}
				full := filepath.Join(gobin, e.Name())
				info, err := os.Stat(full)
				if err != nil || info.Mode()&0o111 == 0 {
					continue
				}
				if t, ok := ReadGoBinaryInfo(e.Name(), full); ok {
					tools = append(tools, t)
					if runtime.GOARCH == "arm64" && (t.Arch == "amd64" || t.Arch == "x86_64") {
						rosettaBins = append(rosettaBins, t.Binary)
					}
				}
			}
			if len(rosettaBins) > 0 {
				sort.Strings(rosettaBins)
				sc.Note(fmt.Sprintf("Rosetta (amd64) Go binaries in $GOBIN: %s (reinstall for native arm64)", strings.Join(rosettaBins, ", ")))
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
					if allowPublicProxy {
						if latest, ok := FetchGoLatestVersion(ctx, tool.ModPath, privatePatterns); ok {
							if latest == tool.Version {
								results[idx] = goRes{tool: tool, after: tool.Version}
								return
							}
							if sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && state.IsMajorBump(tool.Version, latest) {
								results[idx] = goRes{tool: tool, after: tool.Version, deferred: true}
								sc.Note(fmt.Sprintf("Deferred major Go tool bump %s %s -> %s (smart-apply)", tool.Binary, tool.Version, latest))
								return
							}
						}
					}
					sc.SetActivity("go install " + tool.Binary + "@latest")
					r := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name:    "go",
						Args:    []string{"install", "--", tool.PkgPath + "@latest"},
						Timeout: 300 * time.Second,
					})
					if r.ExitCode != 0 {
						results[idx] = goRes{tool: tool, failed: true, errMsg: firstErrorLine(r.Output, r.ExitCode)}
						return
					}
					after := tool.Version
					if parsed, ok := ReadGoBinaryInfo(tool.Binary, filepath.Join(gobin, tool.Binary)); ok {
						after = parsed.Version
					}
					results[idx] = goRes{tool: tool, after: after}
				}(i, t)
			}
			wg.Wait()

			var upd, cur, deferredNames, failNames []string
			for _, r := range results {
				if r.tool.Binary == "" {
					continue
				}
				if r.deferred {
					deferredNames = append(deferredNames, r.tool.Binary)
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
					if r.tool.Version != "" && r.tool.PkgPath != "" {
						sc.AddDetail(fmt.Sprintf("undo %s: go install %s@%s", r.tool.Binary, r.tool.PkgPath, r.tool.Version))
					}
					upd = append(upd, fmt.Sprintf("%s %s -> %s", r.tool.Binary, r.tool.Version, r.after))
				} else {
					sc.AddCurrent(r.tool.Binary, r.after)
					cur = append(cur, fmt.Sprintf("%s %s", r.tool.Binary, r.after))
				}
			}

			// Honest headline: never claims "3 current" when tools failed or were deferred.
			var parts []string
			if len(upd) > 0 {
				parts = append(parts, "updated: "+strings.Join(upd, ", "))
			}
			if len(cur) > 0 {
				parts = append(parts, fmt.Sprintf("%d current: %s", len(cur), strings.Join(cur, ", ")))
			}
			if len(deferredNames) > 0 {
				parts = append(parts, fmt.Sprintf("%d deferred: %s", len(deferredNames), strings.Join(deferredNames, ", ")))
			}
			if len(failNames) > 0 {
				parts = append(parts, fmt.Sprintf("%d failed: %s", len(failNames), strings.Join(failNames, ", ")))
			}
			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}
