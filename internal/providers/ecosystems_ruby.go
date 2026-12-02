package providers

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func rubyGemShimPaths(brew *BrewEnv) []string {
	paths := versionManagerShimPaths("gem", true)
	if brew != nil && strings.TrimSpace(brew.Prefix) != "" {
		paths = append(paths, filepath.Join(brew.Prefix, "opt", "ruby", "bin", "gem"))
	}
	paths = append(paths, "/opt/homebrew/opt/ruby/bin/gem", "/usr/local/opt/ruby/bin/gem")
	if home := userHomeDir(); home != "" {
		if entries, err := os.ReadDir(filepath.Join(home, ".rubies")); err == nil {
			var rubies []string
			for _, e := range entries {
				if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					rubies = append(rubies, e.Name())
				}
			}
			sort.Sort(sort.Reverse(sort.StringSlice(rubies)))
			for _, name := range rubies {
				paths = append(paths, filepath.Join(home, ".rubies", name, "bin", "gem"))
			}
		}
	}
	return paths
}

func isRbenvShimPath(binPath, root string) bool {
	for _, p := range resolvedAndRawPaths(binPath) {
		if strings.Contains(p, "/.rbenv/shims/") {
			return true
		}
		if root != "" && hasPathPrefix(p, filepath.Join(root, "shims")) {
			return true
		}
	}
	return false
}

func isRbenvSystemRuby(gemBin, root string) bool {
	if rv := strings.TrimSpace(os.Getenv("RBENV_VERSION")); rv != "" {
		return rv == "system"
	}
	var versionDirs []string
	if root != "" {
		versionDirs = append(versionDirs, root)
	}
	if parent := filepath.Dir(filepath.Dir(filepath.Clean(gemBin))); parent != "" && parent != root {
		versionDirs = append(versionDirs, parent)
	}
	for _, dir := range versionDirs {
		data, ok := readBoundedRegularFile(filepath.Join(dir, "version"), 4096)
		if !ok {
			continue
		}
		v := strings.TrimSpace(string(data))
		return v == "" || v == "system"
	}
	return true
}

// classifyUserGemInstall reports whether gemBin can safely update gems in user space
// and whether `--user-install` is needed because only ~/.local/share/gem or ~/.gem is writable.
func classifyUserGemInstall(gemBin string, brew *BrewEnv) (writable bool, useUserInstall bool) {
	root := rbenvRoot()
	if isRbenvShimPath(gemBin, root) && isRbenvSystemRuby(gemBin, root) {
		return false, false
	}
	if gh := strings.TrimSpace(os.Getenv("GEM_HOME")); gh != "" && filepath.IsAbs(gh) {
		if isUserWritableDir(filepath.Join(gh, "gems")) {
			return true, false
		}
	}
	for _, p := range resolvedAndRawPaths(gemBin) {
		prefix := filepath.Dir(filepath.Dir(p))
		if isUserWritableDir(filepath.Join(prefix, "lib", "ruby", "gems")) {
			return true, false
		}
	}
	var rubyInstallDirs []string
	if root != "" {
		rubyInstallDirs = append(rubyInstallDirs, filepath.Join(root, "versions"))
	}
	home := userHomeDir()
	if home != "" {
		rubyInstallDirs = append(rubyInstallDirs, filepath.Join(home, ".rubies"))
	}
	if ad := asdfDataDir(); ad != "" {
		rubyInstallDirs = append(rubyInstallDirs, filepath.Join(ad, "installs", "ruby"))
	}
	if md := miseDataDir(); md != "" {
		rubyInstallDirs = append(rubyInstallDirs, filepath.Join(md, "installs", "ruby"))
	}
	for _, dir := range rubyInstallDirs {
		if isUserWritableDir(dir) && hasNonHiddenSubdir(dir) {
			return true, false
		}
	}
	if brew != nil && strings.TrimSpace(brew.Prefix) != "" && isBrewManagedBinary(gemBin, brew) {
		if isUserWritableDir(filepath.Join(brew.Prefix, "lib", "ruby", "gems")) {
			return true, false
		}
	}
	if home != "" {
		if isUserWritableDir(filepath.Join(home, ".local", "share", "gem")) ||
			isUserWritableDir(filepath.Join(home, ".gem")) {
			return true, true
		}
	}
	return false, false
}

func mixArchivesDir() string {
	if mh := envOrHomeDir("MIX_HOME", ".mix"); mh != "" {
		return filepath.Join(mh, "archives")
	}
	return ""
}

func parseMixVersion(out string) string {
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		if strings.HasPrefix(line, "Mix ") {
			if fields := strings.Fields(line); len(fields) >= 2 {
				return fields[0] + " " + fields[1]
			}
			return line
		}
	}
	return sanitizeVersion(out)
}

// ParseGemOutdated parses `name (old < new)` lines from `gem outdated`.
func ParseGemOutdated(out string) map[string][2]string {
	outdated := make(map[string][2]string)
	for _, rawLine := range strings.Split(out, "\n") {
		line := runner.CleanActivityLine(rawLine)
		openIdx := strings.IndexByte(line, '(')
		closeIdx := strings.LastIndexByte(line, ')')
		if openIdx <= 0 || closeIdx <= openIdx {
			continue
		}
		name := strings.TrimSpace(line[:openIdx])
		if !isValidToolName(name) {
			continue
		}
		oldPart, newPart, ok := strings.Cut(strings.TrimSpace(line[openIdx+1:closeIdx]), "<")
		if !ok {
			continue
		}
		// RubyGems lists the newest installed local version first when multiple versions exist.
		oldV := strings.TrimSpace(strings.Split(oldPart, ",")[0])
		newV := strings.TrimSpace(newPart)
		if oldV == "" || newV == "" || oldV == newV || !isValidToolName(oldV) || !isValidToolName(newV) {
			continue
		}
		outdated[name] = [2]string{oldV, newV}
	}
	return outdated
}

// ParseDotnetToolList parses `dotnet tool list --global` table rows after the dashed separator.
func ParseDotnetToolList(out string) map[string]string {
	tools := make(map[string]string)
	inTable := false
	for _, rawLine := range strings.Split(out, "\n") {
		line := runner.CleanActivityLine(rawLine)
		if line == "" {
			continue
		}
		if !inTable {
			if isDashedTableSep(line) {
				inTable = true
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if isValidToolName(fields[0]) && isValidToolName(fields[1]) && versionHasDigit(fields[1]) {
			tools[fields[0]] = fields[1]
		}
	}
	return tools
}

func rubyAndDotnetEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		gitManagerStep("rbenv", "rbenv & ruby-build", "rbenv", []string{"rbenv", "ruby-build", "git"}, rbenvRoot),
		{
			ID:              "ruby-gems",
			Name:            "RubyGems (user-managed)",
			ShortName:       "RubyGems",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"ruby", "ruby@"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				p, ok := resolveUserToolBin(r, "gem", rubyGemShimPaths(brew)...)
				if !ok {
					return false
				}
				writable, _ := classifyUserGemInstall(p, brew)
				return writable
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "gem", rubyGemShimPaths(brew)...)
				if !ok {
					sc.Note("User-managed gem binary not found")
					sc.SetHeadline("not installed")
					return
				}
				_, useUserInstall := classifyUserGemInstall(resolvedPath, brew)
				gemEnv := withPrependPath(sc.Runner, filepath.Dir(resolvedPath))
				updateArgs := []string{"update", "--no-document"}
				fixCmd := "gem update --no-document"
				if useUserInstall {
					updateArgs = append(updateArgs, "--user-install")
					fixCmd += " --user-install"
				}

				beforeRes := sc.Runner.Run(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"outdated"}, Env: gemEnv, Timeout: 20 * time.Second,
				})
				before := ParseGemOutdated(beforeRes.Output)
				if sc.DryRun {
					if beforeRes.ExitCode != 0 && len(before) == 0 {
						sc.Warn("gem outdated failed: " + firstErrorLine(beforeRes.Output, beforeRes.ExitCode))
						sc.SetHeadline("check failed (dry-run)")
						return
					}
					if len(before) == 0 {
						sc.OK("RubyGems up to date (dry-run)")
						sc.SetHeadline("all gems current (dry-run)")
						return
					}
					sc.AddPendingUpdates(len(before))
					msg := plural(len(before), "gem", "gems") + " outdated (dry-run)"
					sc.OK(msg)
					sc.SetHeadline(msg)
					return
				}
				if beforeRes.ExitCode != 0 && len(before) == 0 {
					sc.Warn("gem outdated failed: " + firstErrorLine(beforeRes.Output, beforeRes.ExitCode))
					sc.AddFix(fixCmd)
					sc.SetHeadline("check failed")
					return
				}
				if len(before) == 0 {
					sc.OK("RubyGems up to date")
					sc.AddCurrent("RubyGems", "all current")
					sc.SetHeadline("all gems current")
					return
				}

				upRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: updateArgs, Env: gemEnv,
					Timeout: 300 * time.Second, DisableStall: true,
				})
				afterRes := sc.Runner.Run(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"outdated"}, Env: gemEnv, Timeout: 20 * time.Second,
				})
				var after map[string][2]string
				updated := 0
				if afterRes.ExitCode == 0 {
					after = ParseGemOutdated(afterRes.Output)
					for _, name := range slices.Sorted(maps.Keys(before)) {
						oldV, targetV := before[name][0], before[name][1]
						if afterPair, stillOutdated := after[name]; !stillOutdated {
							sc.AddChange(state.Change{Group: "RubyGems", Name: name, Old: oldV, New: targetV})
							updated++
						} else if afterPair[0] != oldV {
							sc.AddChange(state.Change{Group: "RubyGems", Name: name, Old: oldV, New: afterPair[0]})
							updated++
						}
					}
				}
				if upRes.ExitCode != 0 {
					sc.Warn("gem update failed: " + firstErrorLine(upRes.Output, upRes.ExitCode))
					sc.AddFix(fixCmd)
					if updated > 0 {
						sc.SetHeadline(fmt.Sprintf("%s updated · partial failure", plural(updated, "gem", "gems")))
					} else {
						sc.SetHeadline("update failed")
					}
					return
				}
				switch {
				case updated > 0 && len(after) > 0:
					sc.OK(fmt.Sprintf("%s updated (%d held back)", plural(updated, "gem", "gems"), len(after)))
					sc.SetHeadline(fmt.Sprintf("%s updated · %d held back", plural(updated, "gem", "gems"), len(after)))
				case updated > 0:
					msg := plural(updated, "gem", "gems") + " updated"
					sc.OK(msg)
					sc.SetHeadline(msg)
				case afterRes.ExitCode != 0:
					sc.OK("RubyGems updated")
					sc.SetHeadline("gems updated")
				case len(after) > 0:
					sc.Note(fmt.Sprintf("RubyGems: %s held back by dependency constraints", plural(len(after), "gem", "gems")))
					sc.SetHeadline(fmt.Sprintf("%s held back", plural(len(after), "gem", "gems")))
				default:
					sc.OK("RubyGems checked (no gems upgraded)")
					sc.AddCurrent("RubyGems", "all current")
					sc.SetHeadline("all gems current")
				}
			},
		},
		{
			ID:              "dotnet-tools",
			Name:            ".NET global tools",
			ShortName:       ".NET tools",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"dotnet", "dotnet@"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "dotnet", ".dotnet/dotnet", "/usr/local/share/dotnet/dotnet")
				home := userHomeDir()
				return ok && home != "" &&
					hasNonHiddenSubdir(filepath.Join(home, ".dotnet", "tools", ".store"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, _, ok := resolveSafeToolCmd(sc.Runner, "dotnet", ".dotnet/dotnet", "/usr/local/share/dotnet/dotnet")
				if !ok {
					sc.Note(".NET CLI not found")
					sc.SetHeadline("not installed")
					return
				}
				dotnetEnv := nonInteractiveEnv("DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1")
				beforeRes := sc.Runner.Run(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"tool", "list", "--global"}, Env: dotnetEnv, Timeout: 15 * time.Second,
				})
				before := ParseDotnetToolList(beforeRes.Output)
				if sc.DryRun {
					if beforeRes.ExitCode != 0 && len(before) == 0 {
						sc.Warn("dotnet tool list failed: " + firstErrorLine(beforeRes.Output, beforeRes.ExitCode))
						sc.SetHeadline("check failed (dry-run)")
						return
					}
					sc.OK(fmt.Sprintf("%s installed (dry-run)", plural(len(before), ".NET global tool", ".NET global tools")))
					sc.SetHeadline(fmt.Sprintf("%s (dry-run)", plural(len(before), "tool", "tools")))
					return
				}

				upRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"tool", "update", "--global", "--all"}, Env: dotnetEnv,
					Timeout: 300 * time.Second, DisableStall: true,
				})
				afterRes := sc.Runner.Run(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"tool", "list", "--global"}, Env: dotnetEnv, Timeout: 15 * time.Second,
				})
				after := ParseDotnetToolList(afterRes.Output)
				updated := 0
				for _, id := range slices.Sorted(maps.Keys(after)) {
					if oldV, existed := before[id]; existed && oldV != after[id] {
						sc.AddChange(state.Change{Group: ".NET tools", Name: id, Old: oldV, New: after[id]})
						updated++
					}
				}
				if upRes.ExitCode != 0 {
					sc.Warn("dotnet tool update failed: " + firstErrorLine(upRes.Output, upRes.ExitCode))
					sc.AddFix("dotnet tool update --global --all")
					if updated > 0 {
						sc.SetHeadline(fmt.Sprintf("%s updated · partial failure", plural(updated, "tool", "tools")))
					} else {
						sc.SetHeadline("update failed")
					}
					return
				}
				if updated > 0 {
					sc.OK(plural(updated, ".NET global tool", ".NET global tools") + " updated")
					sc.SetHeadline(plural(updated, "tool", "tools") + " updated")
					return
				}
				count := len(after)
				if count == 0 {
					count = len(before)
				}
				sc.OK(fmt.Sprintf(".NET global tools up to date (%d)", count))
				sc.AddCurrent(".NET tools", fmt.Sprintf("%d current", count))
				sc.SetHeadline(plural(count, "tool", "tools") + " current")
			},
		},
		{
			ID:              "elixir-mix",
			Name:            "Elixir Hex & Rebar",
			ShortName:       "Elixir Mix",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"elixir", "erlang"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "mix", versionManagerShimPaths("mix", false)...)
				d := mixArchivesDir()
				return ok && (hasNonHiddenSubdir(d) || hasFileWithSuffix(d, ".ez"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "mix", versionManagerShimPaths("mix", false)...)
				if !ok {
					sc.Note("Elixir mix not found")
					sc.SetHeadline("not installed")
					return
				}
				mixEnv := withPrependPath(sc.Runner, filepath.Dir(resolvedPath))
				if sc.DryRun {
					ver := parseMixVersion(probeToolOutput(ctx, sc.Runner, cmdBin, mixEnv, 15*time.Second, "--version"))
					if strings.HasPrefix(ver, "Mix ") {
						sc.OK("Elixir " + ver + " (dry-run)")
					} else {
						sc.OK("Elixir Mix " + fallbackStr(ver, "installed") + " (dry-run)")
					}
					sc.SetHeadline(fallbackStr(ver, "installed") + " (dry-run)")
					return
				}
				hexRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"local.hex", "--force"}, Env: mixEnv,
					Timeout: 120 * time.Second, DisableStall: true,
				})
				rebarRes := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"local.rebar", "--force"}, Env: mixEnv,
					Timeout: 120 * time.Second, DisableStall: true,
				})
				if hexRes.ExitCode == 0 && rebarRes.ExitCode == 0 {
					sc.OK("Elixir Hex and Rebar up to date")
					sc.AddCurrent("Elixir Mix", "hex + rebar current")
					sc.SetHeadline("hex + rebar current")
					return
				}
				var failed []string
				if hexRes.ExitCode != 0 {
					sc.Warn("mix local.hex failed: " + firstErrorLine(hexRes.Output, hexRes.ExitCode))
					sc.AddFix("mix local.hex --force")
					failed = append(failed, "hex")
				}
				if rebarRes.ExitCode != 0 {
					sc.Warn("mix local.rebar failed: " + firstErrorLine(rebarRes.Output, rebarRes.ExitCode))
					sc.AddFix("mix local.rebar --force")
					failed = append(failed, "rebar")
				}
				sc.SetHeadline(strings.Join(failed, " + ") + " failed")
			},
		},
	}
}

func jvmAndRubyEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return append(jvmEcosystemSteps(brew), rubyAndDotnetEcosystemSteps(brew)...)
}
