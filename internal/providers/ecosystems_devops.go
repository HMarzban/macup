package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const macPortsBin = "/opt/local/bin/port"

func validToolSubdirs(accept func(full string) bool, dirs ...string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\") || !isValidToolName(name) || seen[name] {
				continue
			}
			full := filepath.Join(dir, name)
			if accept(full) {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func krewRoot() string { return envOrHomeDir("KREW_ROOT", ".krew") }

func hasKrewInstalled(r runner.Runner) bool {
	kr := krewRoot()
	var cands []string
	if kr != "" {
		cands = append(cands, filepath.Join(kr, "bin", "kubectl-krew"))
	}
	cands = append(cands, ".krew/bin/kubectl-krew")
	_, ok := resolveUserToolBin(r, "kubectl-krew", cands...)
	return ok
}

func krewEnv(r runner.Runner) []string {
	kr := krewRoot()
	if kr == "" {
		return nonInteractiveEnv()
	}
	if r != nil {
		if _, err := r.LookPath("kubectl-krew"); err == nil {
			return nonInteractiveEnv()
		}
	}
	krewBinDir := filepath.Join(kr, "bin")
	if !isExecutableRegularFile(filepath.Join(krewBinDir, "kubectl-krew")) {
		return nonInteractiveEnv()
	}
	return withPrependPath(r, krewBinDir)
}

func countKrewPlugins(out string) int {
	n := 0
	for _, rawLine := range nonEmptyLines(out) {
		fields := strings.Fields(runner.CleanActivityLine(rawLine))
		if len(fields) == 0 || strings.EqualFold(fields[0], "PLUGIN") {
			continue
		}
		n++
	}
	return n
}

func isGitHelmPluginDir(full string) bool {
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	_, err = os.Stat(filepath.Join(full, ".git"))
	return err == nil
}

func discoverHelmPlugins() []string {
	var dirs []string
	if hp := strings.TrimSpace(os.Getenv("HELM_PLUGINS")); hp != "" {
		for _, d := range filepath.SplitList(hp) {
			if d = strings.TrimSpace(d); d != "" && filepath.IsAbs(d) {
				dirs = append(dirs, filepath.Clean(d))
			}
		}
		return validToolSubdirs(isGitHelmPluginDir, dirs...)
	}
	if home := userHomeDir(); home != "" {
		dirs = append(dirs, filepath.Join(home, "Library", "helm", "plugins"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		dirs = append(dirs, filepath.Join(filepath.Clean(xdg), "helm", "plugins"))
	}
	return validToolSubdirs(isGitHelmPluginDir, dirs...)
}

func hasHelmRepoConfig() bool {
	var paths []string
	if p := strings.TrimSpace(os.Getenv("HELM_REPOSITORY_CONFIG")); p != "" {
		if filepath.IsAbs(p) {
			paths = append(paths, filepath.Clean(p))
		}
	} else {
		if home := userHomeDir(); home != "" {
			paths = append(paths, filepath.Join(home, "Library", "Preferences", "helm", "repositories.yaml"))
		}
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" && filepath.IsAbs(xdg) {
			paths = append(paths, filepath.Join(filepath.Clean(xdg), "helm", "repositories.yaml"))
		}
	}
	for _, p := range paths {
		data, ok := readBoundedRegularFile(p, 64*1024)
		if ok && strings.Contains(string(data), "url:") {
			return true
		}
	}
	return false
}

func discoverAzureExtensions() []string {
	extDir := xdgOrHomeDir("AZURE_EXTENSION_DIR", "AZURE_CONFIG_DIR", []string{"cliextensions"}, ".azure", "cliextensions")
	return validToolSubdirs(func(full string) bool {
		if filepath.Base(full) == "__pycache__" {
			return false
		}
		st, err := os.Stat(full)
		return err == nil && st.IsDir()
	}, extDir)
}

func hasNonEmptyNixManifestElements(path string) bool {
	data, ok := readBoundedRegularFile(path, maxEcosystemJSONBytes)
	if !ok {
		return false
	}
	var doc struct {
		Elements json.RawMessage `json:"elements"`
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Elements) == 0 {
		return false
	}
	var elemMap map[string]json.RawMessage
	if json.Unmarshal(doc.Elements, &elemMap) == nil {
		return len(elemMap) > 0
	}
	var elemSlice []json.RawMessage
	if json.Unmarshal(doc.Elements, &elemSlice) == nil {
		return len(elemSlice) > 0
	}
	return false
}

func hasNixProfileManifest() bool {
	var paths []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		paths = append(paths, filepath.Join(filepath.Clean(xdg), "nix", "profiles", "profile", "manifest.json"))
	}
	if home := userHomeDir(); home != "" {
		paths = append(paths,
			filepath.Join(home, ".local", "state", "nix", "profiles", "profile", "manifest.json"),
			filepath.Join(home, ".nix-profile", "manifest.json"),
		)
	}
	for _, p := range paths {
		if hasNonEmptyNixManifestElements(p) {
			return true
		}
	}
	return false
}

func hasTLDRCacheDir() bool {
	var dirs []string
	if td := strings.TrimSpace(os.Getenv("TEALDEER_CACHE_DIR")); td != "" && filepath.IsAbs(td) {
		dirs = append(dirs, filepath.Clean(td))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		cleanXDG := filepath.Clean(xdg)
		dirs = append(dirs,
			filepath.Join(cleanXDG, "tealdeer"),
			filepath.Join(cleanXDG, "tlrc"),
			filepath.Join(cleanXDG, "tldr"),
		)
	}
	if home := userHomeDir(); home != "" {
		dirs = append(dirs,
			filepath.Join(home, "Library", "Caches", "tealdeer"),
			filepath.Join(home, "Library", "Caches", "tlrc"),
			filepath.Join(home, "Library", "Caches", "tldr"),
			filepath.Join(home, ".cache", "tealdeer"),
			filepath.Join(home, ".cache", "tlrc"),
			filepath.Join(home, ".cache", "tldr"),
			filepath.Join(home, ".tldr"),
		)
	}
	for _, dir := range dirs {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

func parseChezmoiVersion(out string) string {
	line := sanitizeVersion(out)
	if line == "" {
		return ""
	}
	for _, tok := range strings.Fields(line) {
		cand := strings.TrimRight(tok, ",;)")
		trimmed := strings.TrimPrefix(cand, "v")
		if len(trimmed) > 0 && trimmed[0] >= '0' && trimmed[0] <= '9' && strings.Contains(trimmed, ".") && isValidToolName(cand) {
			return cand
		}
	}
	return line
}

func countMacPortsOutdated(out string) int {
	if strings.Contains(strings.ToLower(out), "no installed ports are outdated") {
		return 0
	}
	n := 0
	for _, line := range nonEmptyLines(out) {
		low := strings.ToLower(line)
		if strings.HasPrefix(low, "the following") || strings.HasPrefix(low, "warning:") {
			continue
		}
		if strings.Contains(line, "<") {
			n++
		}
	}
	return n
}

func devopsEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		{
			ID:              "krew",
			Name:            "kubectl krew plugins",
			ShortName:       "kubectl krew",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"kubernetes-cli", "kubectl", "krew"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "kubectl")
				return ok && hasKrewInstalled(r)
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				env := krewEnv(sc.Runner)
				if sc.DryRun {
					res := sc.Runner.Run(ctx, runner.CmdSpec{Name: "kubectl", Args: []string{"krew", "list"}, Env: env, Timeout: 20 * time.Second})
					if res.ExitCode != 0 {
						sc.Warn("kubectl krew list failed: " + firstErrorLine(res.Output, res.ExitCode))
						sc.AddFix("kubectl krew list")
						sc.SetHeadline("couldn't check (dry-run)")
						return
					}
					n := countKrewPlugins(res.Output)
					sc.OK(fmt.Sprintf("%s installed (dry-run)", plural(n, "kubectl krew plugin", "kubectl krew plugins")))
					sc.SetHeadline(fmt.Sprintf("%s (dry-run)", plural(n, "plugin", "plugins")))
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: "kubectl", Args: []string{"krew", "upgrade"}, Env: env,
					Timeout: 180 * time.Second, DisableStall: true,
				})
				var upgraded []string
				for _, rawLine := range nonEmptyLines(res.Output) {
					line := runner.CleanActivityLine(rawLine)
					if rest, ok := strings.CutPrefix(line, "Upgraded plugin:"); ok {
						if name := sanitizeVersion(rest); isValidToolName(name) {
							upgraded = append(upgraded, name)
							sc.AddChange(state.Change{Group: "kubectl krew", Name: name, Display: name + " upgraded"})
						}
					}
				}
				if res.ExitCode != 0 {
					sc.Warn("kubectl krew upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("kubectl krew upgrade")
					if len(upgraded) > 0 {
						sc.SetHeadline(fmt.Sprintf("%s upgraded · partial failure", plural(len(upgraded), "plugin", "plugins")))
					} else {
						sc.SetHeadline("upgrade failed")
					}
					return
				}
				if len(upgraded) > 0 {
					sc.OK(fmt.Sprintf("Upgraded %s", plural(len(upgraded), "kubectl krew plugin", "kubectl krew plugins")))
					sc.SetHeadline(plural(len(upgraded), "plugin", "plugins") + " upgraded")
				} else {
					sc.OK("kubectl krew plugins up to date")
					sc.AddCurrent("kubectl krew", "all plugins current")
					sc.SetHeadline("all plugins current")
				}
			},
		},
		{
			ID:              "helm-plugins",
			Name:            "Helm repos & plugins",
			ShortName:       "Helm",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"helm"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "helm")
				return ok && (len(discoverHelmPlugins()) > 0 || hasHelmRepoConfig())
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				hasRepos, plugins := hasHelmRepoConfig(), discoverHelmPlugins()
				if !hasRepos && len(plugins) == 0 {
					sc.Note("No Helm repos or plugins configured")
					sc.SetHeadline("none configured")
					return
				}
				if sc.DryRun {
					var parts []string
					if hasRepos {
						parts = append(parts, "repos configured")
					}
					if len(plugins) > 0 {
						parts = append(parts, plural(len(plugins), "plugin", "plugins"))
					}
					summary := strings.Join(parts, " · ")
					sc.OK("Helm " + summary + " (dry-run)")
					sc.SetHeadline(summary + " (dry-run)")
					return
				}

				cmd, _, ok := resolveSafeToolCmd(sc.Runner, "helm")
				if !ok {
					sc.Note("Helm not found")
					sc.SetHeadline("not installed")
					return
				}
				var parts []string
				if hasRepos {
					res := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name: cmd, Args: []string{"repo", "update"}, Env: nonInteractiveEnv(),
						Timeout: 90 * time.Second, DisableStall: true,
					})
					if res.ExitCode == 0 {
						sc.OK("Helm repos updated")
						parts = append(parts, "repos updated")
					} else {
						sc.Warn("helm repo update failed: " + firstErrorLine(res.Output, res.ExitCode))
						sc.AddFix("helm repo update")
						parts = append(parts, "repos failed")
					}
				}
				plugOK, plugFail := 0, 0
				for i, name := range plugins {
					if ctx.Err() != nil {
						break
					}
					if !isValidToolName(name) {
						continue
					}
					sc.SetProgress(engine.Progress{Current: i + 1, Total: len(plugins), Label: "Updating", Active: []string{name}})
					res := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name: cmd, Args: []string{"plugin", "update", "--", name}, Env: nonInteractiveEnv(),
						Timeout: 90 * time.Second, DisableStall: true,
					})
					if res.ExitCode == 0 {
						plugOK++
					} else {
						plugFail++
						sc.Warn(fmt.Sprintf("helm plugin update %s failed: %s", name, firstErrorLine(res.Output, res.ExitCode)))
						sc.AddFix("helm plugin update -- " + name)
					}
				}
				if plugOK > 0 {
					sc.OK(fmt.Sprintf("Updated %s", plural(plugOK, "Helm plugin", "Helm plugins")))
					parts = append(parts, plural(plugOK, "plugin", "plugins")+" updated")
				}
				if plugFail > 0 {
					parts = append(parts, fmt.Sprintf("%d failed", plugFail))
				}
				sc.SetHeadline(strings.Join(parts, " · "))
			},
		},
		{
			ID:              "azure-cli",
			Name:            "Azure CLI extensions",
			ShortName:       "Azure CLI",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"azure-cli"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "az")
				return ok && len(discoverAzureExtensions()) > 0
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				exts := discoverAzureExtensions()
				if len(exts) == 0 {
					sc.Note("No Azure CLI extensions installed")
					sc.SetHeadline("none installed")
					return
				}
				if sc.DryRun {
					sc.OK(fmt.Sprintf("%s installed (dry-run)", plural(len(exts), "Azure CLI extension", "Azure CLI extensions")))
					sc.SetHeadline(fmt.Sprintf("%s (dry-run)", plural(len(exts), "extension", "extensions")))
					return
				}

				cmd, _, ok := resolveSafeToolCmd(sc.Runner, "az")
				if !ok {
					sc.Note("Azure CLI not found")
					sc.SetHeadline("not installed")
					return
				}
				updatedCount, currentCount, failed := 0, 0, 0
				for i, ext := range exts {
					if ctx.Err() != nil {
						break
					}
					if !isValidToolName(ext) {
						continue
					}
					sc.SetProgress(engine.Progress{Current: i + 1, Total: len(exts), Label: "Updating", Active: []string{ext}})
					res := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name: cmd, Args: []string{"extension", "update", "--name", ext},
						Env: nonInteractiveEnv("AZURE_CORE_NO_COLOR=true"), Timeout: 120 * time.Second, DisableStall: true,
					})
					if res.ExitCode != 0 {
						failed++
						sc.Warn(fmt.Sprintf("az extension update %s failed: %s", ext, firstErrorLine(res.Output, res.ExitCode)))
						sc.AddFix("az extension update --name " + ext)
						continue
					}
					low := strings.ToLower(res.Output)
					if strings.Contains(low, "is already installed") ||
						strings.Contains(low, "already up to date") ||
						strings.Contains(low, "already up-to-date") {
						currentCount++
						sc.AddCurrent("Azure CLI: "+ext, "current")
					} else {
						updatedCount++
						sc.AddChange(state.Change{Group: "Azure CLI", Name: ext, Display: ext + " updated"})
					}
				}
				var parts []string
				if updatedCount > 0 {
					sc.OK(fmt.Sprintf("Updated %s", plural(updatedCount, "Azure CLI extension", "Azure CLI extensions")))
					parts = append(parts, plural(updatedCount, "extension", "extensions")+" updated")
				}
				if currentCount > 0 {
					if updatedCount == 0 {
						sc.OK(fmt.Sprintf("%s current", plural(currentCount, "Azure CLI extension", "Azure CLI extensions")))
					}
					parts = append(parts, fmt.Sprintf("%d current", currentCount))
				}
				if failed > 0 {
					parts = append(parts, fmt.Sprintf("%d failed", failed))
				}
				sc.SetHeadline(strings.Join(parts, " · "))
			},
		},
		{
			ID:              "cocoapods",
			Name:            "CocoaPods specs repo",
			ShortName:       "CocoaPods",
			Lane:            state.LaneToolchains,
			DependsOn:       []string{"ruby-gems"},
			WaitForFormulae: []string{"cocoapods"},
			Autonomy:        engine.AutonomySafe,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "pod", versionManagerShimPaths("pod", true)...)
				home := userHomeDir()
				return ok && home != "" && hasNonHiddenSubdir(filepath.Join(home, ".cocoapods", "repos"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "pod", versionManagerShimPaths("pod", true)...)
				if !ok {
					sc.Note("CocoaPods (pod) not found")
					sc.SetHeadline("not installed")
					return
				}
				podEnv := withPrependPath(sc.Runner, filepath.Dir(resolvedPath))
				if sc.DryRun {
					ver := probeToolVersion(ctx, sc.Runner, cmdBin, podEnv)
					sc.OK("CocoaPods " + fallbackStr(ver, "installed") + " (dry-run)")
					sc.SetHeadline(fallbackStr(ver, "ready") + " (dry-run)")
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"repo", "update", "--silent"},
					Env: podEnv, Timeout: 180 * time.Second, DisableStall: true,
				})
				if res.ExitCode == 0 {
					sc.OK("CocoaPods specs repos updated")
					sc.SetHeadline("specs repos updated")
				} else {
					sc.Warn("pod repo update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("pod repo update")
					sc.SetHeadline("update failed")
				}
			},
		},
		{
			ID:             "nix-profile",
			Name:           "Nix user profile",
			ShortName:      "Nix",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomyInteractiveOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "nix", ".nix-profile/bin/nix", "/nix/var/nix/profiles/default/bin/nix")
				return ok && hasNixProfileManifest()
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "nix", ".nix-profile/bin/nix", "/nix/var/nix/profiles/default/bin/nix")
				if !ok {
					sc.Note("Nix not found")
					sc.SetHeadline("not installed")
					return
				}
				nixEnv := withPrependPath(sc.Runner, filepath.Dir(resolvedPath))
				if sc.DryRun {
					ver := probeToolVersion(ctx, sc.Runner, cmdBin, nixEnv)
					sc.OK("Nix " + fallbackStr(ver, "installed") + " (dry-run)")
					sc.SetHeadline(fallbackStr(ver, "ready") + " (dry-run)")
					return
				}
				runNixUpgrade := func(target string) runner.Result {
					args := []string{"--extra-experimental-features", "nix-command flakes", "--option", "accept-flake-config", "false", "profile", "upgrade", target}
					return sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name: cmdBin, Args: args, Env: nixEnv, Timeout: 300 * time.Second, DisableStall: true,
					})
				}
				res := runNixUpgrade("--all")
				fixCmd := "nix --extra-experimental-features 'nix-command flakes' --option accept-flake-config false profile upgrade --all"
				if res.ExitCode != 0 {
					low := strings.ToLower(res.Output)
					if strings.Contains(low, "unrecognised flag '--all'") ||
						strings.Contains(low, "unrecognized flag '--all'") ||
						strings.Contains(low, "unknown flag '--all'") {
						fixCmd = "nix --extra-experimental-features 'nix-command flakes' --option accept-flake-config false profile upgrade '.*'"
						res = runNixUpgrade(".*")
					}
				}
				if res.ExitCode == 0 {
					sc.OK("Nix user profile upgraded")
					sc.SetHeadline("profile upgraded")
				} else {
					sc.Warn("nix profile upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix(fixCmd)
					sc.SetHeadline("update failed")
				}
			},
		},
		{
			ID:             "macports",
			Name:           "MacPorts",
			ShortName:      "MacPorts",
			Lane:           state.LaneSystem,
			DependsOn:      []string{"brew-upgrade"},
			NeedsSudo:      true,
			Autonomy:       engine.AutonomyInteractiveOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, _ runner.Runner, cfg *config.Config) bool {
				return cfg != nil && cfg.UpdateMacPorts && isExecutableRegularFile(macPortsBin)
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.Config == nil || !sc.Config.UpdateMacPorts {
					sc.Note("MacPorts updates disabled (set update_macports = true to opt in)")
					sc.SetHeadline("disabled (opt-in)")
					return
				}
				if sc.DryRun {
					res := sc.Runner.Run(ctx, runner.CmdSpec{Name: macPortsBin, Args: []string{"outdated"}, Env: nonInteractiveEnv(), Timeout: 30 * time.Second})
					if res.ExitCode != 0 {
						sc.Warn("port outdated failed: " + firstErrorLine(res.Output, res.ExitCode))
						sc.AddFix("port outdated")
						sc.SetHeadline("couldn't check (dry-run)")
						return
					}
					if n := countMacPortsOutdated(res.Output); n == 0 {
						sc.OK("MacPorts up to date (dry-run)")
						sc.SetHeadline("up to date (dry-run)")
					} else {
						sc.AddPendingUpdates(n)
						sc.OK(fmt.Sprintf("%s outdated (dry-run)", plural(n, "MacPorts port", "MacPorts ports")))
						sc.SetHeadline(fmt.Sprintf("%d outdated (dry-run)", n))
					}
					return
				}

				if !isRootOwnedSafeBinary(macPortsBin, "/opt/local", "/opt/local/bin") {
					sc.Warn("MacPorts binary or parent directory failed root-ownership/permission check; refusing sudo execution")
					sc.SetHeadline("skipped (unsafe permissions)")
					return
				}

				if !ensurePrimedSudo(ctx, sc) {
					sc.Warn("MacPorts skipped (sudo not primed - run manually)")
					sc.AddFix("sudo port selfupdate && sudo port upgrade outdated")
					sc.SetHeadline("skipped (needs sudo)")
					return
				}

				sc.SetActivity("updating MacPorts tree...")
				selfRes := sc.RunCmd(ctx, sudoNonInteractiveSpec(macPortsBin, 180*time.Second, true, nonInteractiveEnv(), "-N", "selfupdate"))
				if selfRes.ExitCode != 0 {
					sc.Warn("port selfupdate failed: " + firstErrorLine(selfRes.Output, selfRes.ExitCode))
					sc.AddFix("sudo port selfupdate && sudo port upgrade outdated")
					sc.SetHeadline("selfupdate failed")
					return
				}
				if ctx.Err() != nil {
					return
				}
				ensurePrimedSudo(ctx, sc)
				sc.SetActivity("upgrading outdated MacPorts ports...")
				upRes := sc.RunCmd(ctx, sudoNonInteractiveSpec(macPortsBin, 600*time.Second, true, nonInteractiveEnv(), "-N", "upgrade", "outdated"))
				if isMacPortsUpgradeNoOp(upRes.Output) {
					sc.OK("MacPorts up to date")
					sc.AddCurrent("MacPorts", "up to date")
					sc.SetHeadline("up to date")
				} else if upRes.ExitCode == 0 {
					sc.OK("MacPorts updated and upgraded")
					sc.SetHeadline("upgraded")
				} else {
					sc.Warn("port upgrade outdated failed: " + firstErrorLine(upRes.Output, upRes.ExitCode))
					sc.AddFix("sudo port upgrade outdated")
					sc.SetHeadline("upgrade failed")
				}
			},
		},
		{
			ID:              "tldr",
			Name:            "tldr / tealdeer cache",
			ShortName:       "tldr",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"tealdeer", "tlrc", "tldr"},
			Autonomy:        engine.AutonomySafe,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "tldr")
				return ok && hasTLDRCacheDir()
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("tldr cache detected (dry-run)")
					sc.SetHeadline("cache ready (dry-run)")
					return
				}
				cmd, _, ok := resolveSafeToolCmd(sc.Runner, "tldr")
				if !ok {
					sc.Note("tldr not found")
					sc.SetHeadline("not installed")
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: cmd, Args: []string{"--update"}, Env: nonInteractiveEnv(), Timeout: 60 * time.Second})
				if res.ExitCode == 0 {
					sc.OK("tldr cache updated")
					sc.SetHeadline("cache updated")
				} else {
					sc.Warn("tldr --update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("tldr --update")
					sc.SetHeadline("update failed")
				}
			},
		},
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:              "chezmoi-self",
			name:            "chezmoi (standalone)",
			shortName:       "chezmoi",
			binName:         "chezmoi",
			homeRel:         []string{".local/bin/chezmoi"},
			group:           "chezmoi",
			waitForFormulae: []string{"chezmoi"},
			autonomy:        engine.AutonomyIdleOnly,
			parseVersion:    parseChezmoiVersion,
			updateArgs:      []string{"upgrade", "--no-tty"},
			fixCmd:          "chezmoi upgrade",
			timeout:         120 * time.Second,
			disableStall:    true,
		}),
	}
}

func isMacPortsUpgradeNoOp(output string) bool {
	low := strings.ToLower(output)
	return strings.Contains(low, "nothing to upgrade") ||
		strings.Contains(low, "none of the specified ports are outdated") ||
		strings.Contains(low, "no ports matched")
}
