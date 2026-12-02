package providers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func opamRoot() string { return envOrHomeDir("OPAMROOT", ".opam") }
func elanHome() string { return envOrHomeDir("ELAN_HOME", ".elan") }

func extractLeanVersion(s string) string {
	s = strings.TrimSpace(runner.CleanActivityLine(s))
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if idx := strings.Index(low, "lean (version "); idx >= 0 {
		rest := s[idx+len("lean (version "):]
		if end := strings.IndexAny(rest, ",) \t"); end >= 0 {
			rest = rest[:end]
		}
		rest = strings.TrimSpace(rest)
		if isValidToolName(rest) && versionHasDigit(rest) {
			return rest
		}
	}
	if fields := strings.Fields(s); len(fields) > 0 {
		tok := strings.Trim(fields[0], "(),;")
		if isValidToolName(tok) && versionHasDigit(tok) {
			return tok
		}
	}
	return ""
}

func parseElanLeanVersion(showOut string) string {
	inActive := false
	var activeToolchain string
	for _, rawLine := range strings.Split(showOut, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "lean (version ") {
			if v := extractLeanVersion(line); v != "" {
				return v
			}
		}
		if low == "active toolchain" {
			inActive = true
			continue
		}
		if inActive && !isDashedTableSep(line) && activeToolchain == "" {
			if fields := strings.Fields(line); len(fields) > 0 && isValidToolName(fields[0]) {
				activeToolchain = fields[0]
			}
		}
	}
	return activeToolchain
}

func parseElanUpdates(out string) []state.Change {
	var changes []state.Change
	seen := make(map[string]bool)
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		if line == "" || strings.HasPrefix(strings.ToLower(line), "info:") {
			continue
		}
		var name, rest string
		var ok bool
		if name, rest, ok = strings.Cut(line, " updated - "); !ok {
			if name, rest, ok = strings.Cut(line, " updated: "); !ok {
				continue
			}
		}
		name = strings.TrimSpace(name)
		rest = strings.TrimSpace(rest)
		if !isValidToolName(name) || seen[name] {
			continue
		}
		seen[name] = true

		var oldV, newV string
		if newPart, fromPart, hasFrom := strings.Cut(rest, "(from "); hasFrom {
			newV = extractLeanVersion(newPart)
			oldV = extractLeanVersion(fromPart)
		} else if left, right, hasArrow := strings.Cut(rest, "->"); hasArrow {
			oldV = extractLeanVersion(left)
			newV = extractLeanVersion(right)
		} else if left, right, hasUni := strings.Cut(rest, "\u2192"); hasUni {
			oldV = extractLeanVersion(left)
			newV = extractLeanVersion(right)
		} else {
			newV = extractLeanVersion(rest)
		}

		if oldV != "" && newV != "" && oldV == newV {
			continue
		}
		ch := state.Change{Group: "Elan", Name: name, Old: oldV, New: newV}
		if ch.Old == "" && ch.New == "" {
			ch.Display = name + " updated"
		}
		changes = append(changes, ch)
	}
	return changes
}

func hasJuliaupState() bool {
	if depot := strings.TrimSpace(os.Getenv("JULIA_DEPOT_PATH")); depot != "" {
		if first := strings.TrimSpace(filepath.SplitList(depot)[0]); first != "" && filepath.IsAbs(first) {
			if st, err := os.Stat(filepath.Join(filepath.Clean(first), "juliaup", "juliaup.json")); err == nil && !st.IsDir() {
				return true
			}
		}
	}
	if home := userHomeDir(); home != "" {
		if st, err := os.Stat(filepath.Join(home, ".julia", "juliaup", "juliaup.json")); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func hasOpamSwitchDir(root string) bool {
	if root == "" {
		return false
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	metaDirs := map[string]bool{
		"repo":           true,
		"download-cache": true,
		"opam-init":      true,
		"log":            true,
		"plugins":        true,
		"backup":         true,
		"cache":          true,
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || metaDirs[name] {
			continue
		}
		return true
	}
	return false
}

func systemsLangEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:           "ghcup",
			name:         "GHCup (Haskell)",
			shortName:    "GHCup",
			binName:      "ghcup",
			homeRel:      []string{".ghcup/bin/ghcup"},
			group:        "GHCup",
			autonomy:     engine.AutonomyIdleOnly,
			versionArgs:  []string{"--numeric-version"},
			parseVersion: sanitizeVersion,
			updateArgs:   []string{"upgrade"},
			fixCmd:       "ghcup upgrade",
			timeout:      300 * time.Second,
			disableStall: true,
		}),
		{
			ID:              "juliaup",
			Name:            "Juliaup (Julia)",
			ShortName:       "Juliaup",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"juliaup"},
			Autonomy:        engine.AutonomyIdleOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "juliaup", ".juliaup/bin/juliaup")
				return ok && hasJuliaupState()
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "juliaup", ".juliaup/bin/juliaup")
				if !ok {
					sc.Note("Juliaup not found")
					sc.SetHeadline("not installed")
					return
				}
				before := probeToolVersion(ctx, sc.Runner, cmdBin, nil)
				if sc.DryRun {
					v := fallbackStr(before, "installed")
					sc.OK("Juliaup " + v + " (dry-run)")
					sc.SetHeadline(v + " (dry-run)")
					return
				}

				var parts []string
				externallyManaged := isBrewManagedBinary(resolvedPath, brew) || isManagedByToolWrapper(resolvedPath)
				if !externallyManaged {
					selfRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name: cmdBin, Args: []string{"self", "update"}, Env: nonInteractiveEnv(),
						Timeout: 120 * time.Second, DisableStall: true,
					})
					after := probeToolVersion(ctx, sc.Runner, cmdBin, nil)
					if selfRes.ExitCode == 0 {
						if before != "" && after != "" && before != after {
							sc.OK(fmt.Sprintf("Juliaup %s -> %s", before, after))
							sc.AddChange(state.Change{Group: "Juliaup", Old: before, New: after})
							parts = append(parts, fmt.Sprintf("%s -> %s", before, after))
						} else {
							v := fallbackStr(after, before)
							sc.AddCurrent("Juliaup", fallbackStr(v, "current"))
							if v != "" {
								parts = append(parts, v)
							}
						}
					} else if low := strings.ToLower(selfRes.Output); !strings.Contains(low, "disabled") && !strings.Contains(low, "not supported") {
						sc.Warn("juliaup self update failed: " + firstErrorLine(selfRes.Output, selfRes.ExitCode))
						sc.AddFix("juliaup self update")
						parts = append(parts, "self update failed")
					}
				}

				upRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"update"}, Env: nonInteractiveEnv(),
					Timeout: 300 * time.Second, DisableStall: true,
				})
				if upRes.ExitCode == 0 {
					sc.OK("Julia channels updated")
					if externallyManaged {
						sc.AddCurrent("Juliaup", fallbackStr(before, "channels current"))
					}
					parts = append(parts, "channels updated")
				} else {
					sc.Warn("juliaup update failed: " + firstErrorLine(upRes.Output, upRes.ExitCode))
					sc.AddFix("juliaup update")
					parts = append(parts, "channel update failed")
				}
				sc.SetHeadline(strings.Join(parts, " · "))
			},
		},
		{
			ID:              "opam",
			Name:            "OPAM (OCaml)",
			ShortName:       "OPAM",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"opam", "ocaml"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "opam")
				return ok && hasOpamSwitchDir(opamRoot())
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, _, ok := resolveSafeToolCmd(sc.Runner, "opam")
				if !ok {
					sc.Note("OPAM not found")
					sc.SetHeadline("not installed")
					return
				}
				opamEnv := nonInteractiveEnv("OPAMYES=1", "OPAMCOLOR=never")
				if sc.DryRun {
					v := fallbackStr(probeToolVersion(ctx, sc.Runner, cmdBin, opamEnv), "installed")
					sc.OK("OPAM " + v + " (dry-run)")
					sc.SetHeadline(v + " (dry-run)")
					return
				}
				updRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"update"}, Env: opamEnv,
					Timeout: 120 * time.Second, DisableStall: true,
				})
				if updRes.ExitCode != 0 {
					sc.Warn("opam update failed: " + firstErrorLine(updRes.Output, updRes.ExitCode))
					sc.AddFix("opam update && opam upgrade --no-depexts")
					sc.SetHeadline("update failed")
					return
				}
				upgRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"upgrade", "--yes", "--no-depexts"}, Env: opamEnv,
					Timeout: 300 * time.Second, DisableStall: true,
				})
				if upgRes.ExitCode != 0 {
					sc.Warn("opam upgrade failed: " + firstErrorLine(upgRes.Output, upgRes.ExitCode))
					sc.AddFix("opam update && opam upgrade --no-depexts")
					sc.SetHeadline("upgrade failed")
					return
				}
				low := strings.ToLower(upgRes.Output)
				if strings.Contains(low, "nothing to do") ||
					strings.Contains(low, "already up-to-date") ||
					strings.Contains(low, "already up to date") ||
					strings.Contains(low, "as up-to-date as possible") {
					sc.OK("OPAM packages up to date")
					sc.AddCurrent("OPAM", "packages current")
					sc.SetHeadline("all current")
					return
				}
				sc.OK("OPAM packages upgraded")
				sc.SetHeadline("packages upgraded")
			},
		},
		{
			ID:              "elan",
			Name:            "Elan (Lean 4)",
			ShortName:       "Elan",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"elan-init"},
			Autonomy:        engine.AutonomyIdleOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "elan", ".elan/bin/elan")
				home := elanHome()
				return ok && home != "" &&
					hasNonHiddenSubdir(filepath.Join(home, "toolchains"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "elan", ".elan/bin/elan")
				if !ok {
					sc.Note("Elan not found")
					sc.SetHeadline("not installed")
					return
				}
				if sc.DryRun {
					showOut := probeToolOutput(ctx, sc.Runner, cmdBin, nil, 15*time.Second, "show")
					ver := parseElanLeanVersion(showOut)
					if ver == "" {
						ver = probeToolVersion(ctx, sc.Runner, cmdBin, nil)
					}
					v := fallbackStr(ver, "installed")
					sc.OK("Elan " + v + " (dry-run)")
					sc.SetHeadline(v + " (dry-run)")
					return
				}

				beforeShow := probeToolOutput(ctx, sc.Runner, cmdBin, nil, 15*time.Second, "show")
				beforeLean := parseElanLeanVersion(beforeShow)

				var parts []string
				selfChanged := false
				if !isBrewManagedBinary(resolvedPath, brew) && !isManagedByToolWrapper(resolvedPath) {
					beforeSelf := probeToolVersion(ctx, sc.Runner, cmdBin, nil)
					selfRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name: cmdBin, Args: []string{"self", "update"}, Env: nonInteractiveEnv(),
						Timeout: 60 * time.Second, DisableStall: true,
					})
					if selfRes.ExitCode == 0 {
						afterSelf := probeToolVersion(ctx, sc.Runner, cmdBin, nil)
						if beforeSelf != "" && afterSelf != "" && beforeSelf != afterSelf {
							sc.OK(fmt.Sprintf("Elan %s -> %s", beforeSelf, afterSelf))
							sc.AddChange(state.Change{Group: "Elan", Name: "elan", Old: beforeSelf, New: afterSelf})
							parts = append(parts, fmt.Sprintf("elan %s -> %s", beforeSelf, afterSelf))
							selfChanged = true
						}
					} else if !strings.Contains(strings.ToLower(selfRes.Output), "disabled") {
						sc.Warn("elan self update failed: " + firstErrorLine(selfRes.Output, selfRes.ExitCode))
						sc.AddFix("elan self update")
						parts = append(parts, "self update failed")
					}
				}

				upRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"update"}, Env: nonInteractiveEnv(),
					Timeout: 300 * time.Second, DisableStall: true,
				})
				if upRes.ExitCode != 0 {
					sc.Warn("elan update failed: " + firstErrorLine(upRes.Output, upRes.ExitCode))
					sc.AddFix("elan update")
					parts = append(parts, "update failed")
					sc.SetHeadline(strings.Join(parts, " · "))
					return
				}

				changes := parseElanUpdates(upRes.Output)
				afterShow := probeToolOutput(ctx, sc.Runner, cmdBin, nil, 15*time.Second, "show")
				afterLean := parseElanLeanVersion(afterShow)
				if len(changes) == 0 && beforeLean != "" && afterLean != "" && beforeLean != afterLean {
					changes = append(changes, state.Change{
						Group: "Elan", Name: "lean", Old: beforeLean, New: afterLean,
					})
				}
				if len(changes) > 0 {
					for _, ch := range changes {
						sc.AddChange(ch)
					}
					sc.OK(fmt.Sprintf("Elan updated %s", plural(len(changes), "toolchain", "toolchains")))
					parts = append(parts, plural(len(changes), "toolchain", "toolchains")+" updated")
					sc.SetHeadline(strings.Join(parts, " · "))
					return
				}
				if selfChanged {
					parts = append(parts, "toolchains current")
					sc.SetHeadline(strings.Join(parts, " · "))
					return
				}
				if v := fallbackStr(afterLean, beforeLean); v != "" {
					sc.OK("Elan up to date (" + v + ")")
					sc.AddCurrent("Elan", v)
					if len(parts) > 0 {
						sc.SetHeadline(strings.Join(append(parts, v+" current"), " · "))
					} else {
						sc.SetHeadline(v + " (latest)")
					}
					return
				}
				sc.OK("Elan toolchains up to date")
				sc.AddCurrent("Elan", "toolchains current")
				sc.SetHeadline(strings.Join(append(parts, "toolchains current"), " · "))
			},
		},
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:           "zvm",
			name:         "ZVM (Zig manager)",
			shortName:    "ZVM",
			binName:      "zvm",
			homeRel:      []string{".zvm/self/zvm"},
			group:        "ZVM",
			autonomy:     engine.AutonomyIdleOnly,
			parseVersion: sanitizeVersion,
			updateArgs:   []string{"upgrade"},
			fixCmd:       "zvm upgrade",
			timeout:      180 * time.Second,
			disableStall: true,
		}),
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:           "proto",
			name:         "proto (toolchain manager)",
			shortName:    "proto",
			binName:      "proto",
			homeRel:      []string{".proto/bin/proto"},
			group:        "proto",
			autonomy:     engine.AutonomyIdleOnly,
			parseVersion: sanitizeVersion,
			updateArgs:   []string{"upgrade"},
			fixCmd:       "proto upgrade",
			timeout:      180 * time.Second,
			disableStall: true,
		}),
	}
}
