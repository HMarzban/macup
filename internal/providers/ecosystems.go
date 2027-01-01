package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func hasPNPMGlobalDeps() bool {
	home := userHomeDir()
	var bases []string
	if ph := strings.TrimSpace(os.Getenv("PNPM_HOME")); ph != "" && filepath.IsAbs(ph) {
		bases = append(bases, filepath.Join(filepath.Clean(ph), "global"))
	}
	if home != "" {
		bases = append(bases,
			filepath.Join(home, "Library", "pnpm", "global"),
			filepath.Join(home, ".local", "share", "pnpm", "global"),
		)
	}
	for _, base := range bases {
		// pnpm 10 and older keep one project per store version; pnpm 11 and newer
		// give every global install its own directory under v<n>.
		matches, _ := filepath.Glob(filepath.Join(base, "*", "package.json"))
		isolated, _ := filepath.Glob(filepath.Join(base, "v*", "*", "package.json"))
		for _, m := range append(matches, isolated...) {
			if hasJSONObjectKey(m, "dependencies") {
				return true
			}
		}
	}
	return false
}

func hasNonHiddenSubdir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			return true
		}
	}
	return false
}

func ghExtensionsDir() string {
	return xdgOrHomeDir("", "XDG_DATA_HOME", []string{"gh", "extensions"}, ".local", "share", "gh", "extensions")
}

func isYarnBerryVersion(raw string) bool {
	ver := strings.TrimPrefix(sanitizeVersion(raw), "v")
	if ver == "" {
		return false
	}
	end := strings.IndexAny(ver, ".- \t")
	if end >= 0 {
		ver = ver[:end]
	}
	major, err := strconv.Atoi(ver)
	return err == nil && major >= 2
}

func parseMiseOutdated(out string) []string {
	var tools []string
	seen := make(map[string]bool)
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "up to date") || strings.HasPrefix(low, "mise warn") ||
			strings.HasPrefix(low, "mise info") || strings.HasPrefix(low, "mise error") {
			continue
		}
		if isDashedTableSep(line) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.EqualFold(fields[0], "tool") {
			continue
		}
		if isValidToolName(fields[0]) && !seen[fields[0]] {
			seen[fields[0]] = true
			tools = append(tools, fields[0])
		}
	}
	return tools
}

func isGcloudUpdaterDisabled(binPath string) bool {
	for _, p := range resolvedAndRawPaths(binPath) {
		sdkDir := filepath.Dir(filepath.Dir(p))
		for _, cfgPath := range []string{
			filepath.Join(sdkDir, "lib", "googlecloudsdk", "core", "config.json"),
			filepath.Join(sdkDir, "share", "google-cloud-sdk", "lib", "googlecloudsdk", "core", "config.json"),
		} {
			data, ok := readBoundedRegularFile(cfgPath, 64*1024)
			if !ok {
				continue
			}
			var doc struct {
				DisableUpdater bool `json:"disable_updater"`
			}
			if json.Unmarshal(data, &doc) == nil && doc.DisableUpdater {
				return true
			}
		}
	}
	return false
}

func hasMiseState() bool {
	if configBase := xdgOrHomeDir("", "XDG_CONFIG_HOME", nil, ".config"); configBase != "" {
		for _, f := range []string{
			filepath.Join(configBase, "mise", "config.toml"),
			filepath.Join(configBase, "mise", "config.local.toml"),
		} {
			if st, err := os.Stat(f); err == nil && !st.IsDir() {
				return true
			}
		}
	}
	if home := userHomeDir(); home != "" {
		if st, err := os.Stat(filepath.Join(home, ".tool-versions")); err == nil && !st.IsDir() {
			return true
		}
	}
	if dataDir := miseDataDir(); dataDir != "" {
		if hasNonHiddenSubdir(filepath.Join(dataDir, "installs")) ||
			hasNonHiddenSubdir(filepath.Join(dataDir, "shims")) ||
			hasAnyRegularFile(filepath.Join(dataDir, "shims")) {
			return true
		}
	}
	return false
}

// Auto-discovered optional ecosystems: dormant (0 clutter, 0 startup forks) until installed!
func autoDiscoveredEcosystemSteps(brew *BrewEnv) []*engine.Step {
	pnpmFallbacks := []string{"Library/pnpm/pnpm", ".local/share/pnpm/pnpm"}
	flutterFallbacks := []string{"development/flutter/bin/flutter", "flutter/bin/flutter", "fvm/default/bin/flutter"}
	gcloudFallbacks := []string{
		"google-cloud-sdk/bin/gcloud",
		"/usr/local/google-cloud-sdk/bin/gcloud",
		"/opt/homebrew/share/google-cloud-sdk/bin/gcloud",
	}

	return []*engine.Step{
		{
			ID:              "pnpm-global",
			Name:            "pnpm global packages",
			ShortName:       "pnpm global",
			Lane:            state.LaneToolchains,
			DependsOn:       []string{"npm-global"},
			WaitForFormulae: []string{"pnpm", "node", "node@"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "pnpm", pnpmFallbacks...)
				return ok && hasPNPMGlobalDeps()
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, _, ok := resolveSafeToolCmd(sc.Runner, "pnpm", pnpmFallbacks...)
				if !ok {
					sc.CheckedEmpty()
					sc.Note("pnpm not found")
					sc.SetHeadline("not installed")
					return
				}
				if sc.DryRun {
					sc.NotChecked()
					return
				}
				args := []string{"update", "-g", "--latest"}
				fixCmd := "pnpm update -g --latest"
				if sc.SafeMode && (sc.Config == nil || !sc.Config.Schedule.AutoApplyMajor) {
					args = []string{"update", "-g"}
					fixCmd = "pnpm update -g"
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         cmdBin,
					Args:         args,
					Env:          nonInteractiveEnv(),
					Timeout:      180 * time.Second,
					DisableStall: true,
				})
				if res.ExitCode == 0 {
					sc.OK("pnpm global packages updated")
					sc.SetHeadline("globals updated")
				} else {
					sc.Warn("pnpm update -g failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix(fixCmd)
				}
			},
		},
		{
			ID:              "yarn-global",
			Name:            "Yarn global packages",
			ShortName:       "Yarn global",
			Lane:            state.LaneToolchains,
			DependsOn:       []string{"npm-global"},
			WaitForFormulae: []string{"yarn", "node", "node@"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "yarn")
				if !ok {
					return false
				}
				home := userHomeDir()
				return home != "" && hasJSONObjectKey(filepath.Join(home, ".config", "yarn", "global", "package.json"), "dependencies")
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, _, ok := resolveSafeToolCmd(sc.Runner, "yarn")
				if !ok {
					sc.CheckedEmpty()
					sc.Note("Yarn not found")
					sc.SetHeadline("not installed")
					return
				}
				ver := probeToolOutput(ctx, sc.Runner, cmdBin, nil, 10*time.Second, "--version")
				if isYarnBerryVersion(ver) {
					sc.CheckedEmpty()
					sc.Note("Yarn Berry detected; 'yarn global' is Yarn v1 only")
					sc.SetHeadline("Yarn Berry (skipped)")
					return
				}
				if sc.DryRun {
					sc.NotChecked()
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         cmdBin,
					Args:         []string{"global", "upgrade"},
					Env:          nonInteractiveEnv(),
					Timeout:      180 * time.Second,
					DisableStall: true,
				})
				if res.ExitCode == 0 {
					sc.OK("Yarn global packages updated")
					sc.SetHeadline("globals updated")
				} else {
					sc.Warn("yarn global upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("yarn global upgrade")
				}
			},
		},
		{
			ID:              "gh-extensions",
			Name:            "GitHub CLI extensions",
			ShortName:       "gh extensions",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"gh"},
			Autonomy:        engine.AutonomyIdleOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "gh")
				return ok && hasNonHiddenSubdir(ghExtensionsDir())
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.NotChecked()
					return
				}
				cmds, res, checked := ghExtensionCommands(ctx, sc)
				if checked && len(cmds) == 0 {
					sc.SetHeadline("upgrades held")
					return
				}
				// retry is what the hint names: never more than this run would do.
				retry := [][]string{{"extension", "upgrade", "--all", "--dry-run"}}
				for i, args := range cmds {
					res = sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "gh", Args: args, Env: nonInteractiveEnv(), Timeout: 120 * time.Second})
					if res.ExitCode != 0 {
						retry = cmds[i:]
						break
					}
				}
				if checked && res.ExitCode == 0 {
					sc.OK("GitHub CLI extensions upgraded")
					sc.SetHeadline("extensions current")
				} else if matched, sum, fix := automate.ClassifyGitHubAuthError(res.Output); matched {
					sc.Warn("gh extension upgrade failed: " + sum)
					sc.AddFix(fix)
				} else {
					sc.Warn("gh extension upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					for _, args := range retry {
						sc.AddFix("gh " + strings.Join(args, " "))
					}
				}
			},
		},
		{
			ID:              "composer-global",
			Name:            "Composer global packages",
			ShortName:       "Composer global",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"composer", "php", "php@"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "composer")
				if !ok {
					return false
				}
				home := userHomeDir()
				return home != "" && (hasJSONObjectKey(filepath.Join(home, ".composer", "composer.json"), "require") ||
					hasJSONObjectKey(filepath.Join(home, ".config", "composer", "composer.json"), "require"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.NotChecked()
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         "composer",
					Args:         []string{"global", "update", "--no-interaction"},
					Env:          nonInteractiveEnv(),
					Timeout:      180 * time.Second,
					DisableStall: true,
				})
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
			ID:              "asdf",
			Name:            "asdf plugins",
			ShortName:       "asdf plugins",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"asdf"},
			Autonomy:        engine.AutonomySafe,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "asdf")
				dataDir := asdfDataDir()
				return ok && dataDir != "" && hasNonHiddenSubdir(filepath.Join(dataDir, "plugins"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.NotChecked()
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:    "asdf",
					Args:    []string{"plugin", "update", "--all"},
					Env:     nonInteractiveEnv(),
					Timeout: 120 * time.Second,
				})
				if res.ExitCode == 0 {
					sc.OK("asdf plugins updated")
					sc.SetHeadline("plugins updated")
				} else {
					sc.Warn("asdf plugin update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("asdf plugin update --all")
				}
			},
		},
		{
			ID:              "mise",
			Name:            "mise tools",
			ShortName:       "mise",
			Lane:            state.LaneToolchains,
			WaitForFormulae: []string{"mise"},
			Autonomy:        engine.AutonomyIdleOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "mise", ".local/bin/mise")
				return ok && hasMiseState()
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, _, ok := resolveSafeToolCmd(sc.Runner, "mise", ".local/bin/mise")
				if !ok {
					sc.CheckedEmpty()
					sc.Note("mise not found")
					sc.SetHeadline("not installed")
					return
				}
				if sc.DryRun {
					res := sc.RunCmd(ctx, runner.CmdSpec{
						Name:    cmdBin,
						Args:    []string{"outdated"},
						Env:     nonInteractiveEnv(),
						Timeout: 30 * time.Second,
					})
					if res.ExitCode != 0 {
						sc.Warn("mise outdated check failed: " + firstErrorLine(res.Output, res.ExitCode))
						sc.AddFix("mise outdated")
						sc.SetHeadline("check failed (dry-run)")
						return
					}
					outdated := parseMiseOutdated(res.Output)
					if len(outdated) == 0 {
						sc.OK("mise tools up to date (dry-run)")
						sc.SetHeadline("up to date (dry-run)")
					} else {
						sc.AddPendingUpdates(len(outdated))
						sc.OK(fmt.Sprintf("mise: %s outdated (dry-run)", plural(len(outdated), "tool", "tools")))
						sc.SetHeadline(fmt.Sprintf("%s outdated (dry-run)", plural(len(outdated), "tool", "tools")))
					}
					return
				}
				args := miseUpgradeArgs(ctx, sc, cmdBin)
				if args == nil {
					sc.SetHeadline("upgrades held")
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         cmdBin,
					Args:         args,
					Env:          nonInteractiveEnv(),
					Timeout:      300 * time.Second,
					DisableStall: true,
				})
				if res.ExitCode == 0 {
					sc.OK("mise tools upgraded")
					sc.SetHeadline("upgraded")
				} else {
					command := "mise " + strings.Join(args, " ")
					sc.Warn(command + " failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix(command)
					sc.SetHeadline("upgrade failed")
				}
			},
		},
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:              "deno-self",
			name:            "Deno (standalone)",
			shortName:       "Deno",
			binName:         "deno",
			homeRel:         []string{".deno/bin/deno"},
			group:           "Deno",
			waitForFormulae: []string{"deno"},
			autonomy:        engine.AutonomyIdleOnly,
			updateArgs:      []string{"upgrade"},
			fixCmd:          "deno upgrade",
			timeout:         180 * time.Second,
			disableStall:    true,
		}),
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:               "flutter",
			name:             "Flutter SDK",
			shortName:        "Flutter",
			binName:          "flutter",
			homeRel:          flutterFallbacks,
			autonomy:         engine.AutonomyIdleOnly,
			updateArgs:       []string{"upgrade"},
			fixCmd:           "flutter upgrade",
			timeout:          300 * time.Second,
			disableStall:     true,
			caskTokens:       []string{"flutter"},
			skipVersionProbe: true,
		}),
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:                "agy-cli",
			name:              "Antigravity CLI (agy)",
			shortName:         "agy CLI",
			binName:           "agy",
			group:             "agy CLI",
			autonomy:          engine.AutonomyIdleOnly,
			parseVersion:      sanitizeVersion,
			updateArgs:        []string{"update"},
			fixCmd:            "agy update",
			timeout:           120 * time.Second,
			skipExternalCheck: true,
		}),
		{
			ID:             "gcloud",
			Name:           "Google Cloud SDK",
			ShortName:      "gcloud",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomyIdleOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				p, ok := resolveUserToolBin(r, "gcloud", gcloudFallbacks...)
				return ok && !isManagedByToolWrapper(p) && !isGcloudUpdaterDisabled(p)
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "gcloud", gcloudFallbacks...)
				if !ok {
					sc.CheckedEmpty()
					sc.Note("gcloud not found")
					sc.SetHeadline("not installed")
					return
				}
				if isManagedByToolWrapper(resolvedPath) || isGcloudUpdaterDisabled(resolvedPath) {
					sc.CheckedEmpty()
					sc.Note("gcloud updater is disabled or managed externally; skipping")
					sc.SetHeadline("updater disabled")
					return
				}
				if sc.DryRun {
					sc.NotChecked()
					sc.SetHeadline("detected (dry-run)")
					return
				}
				if holdsMajors(sc) {
					sc.Note("Not updated unattended: every Google Cloud SDK release is a new major version. To apply: gcloud components update")
					sc.SetHeadline("major updates held")
					return
				}
				gcloudEnv := append(withPrependPath(sc.Runner, filepath.Dir(resolvedPath)), "CLOUDSDK_CORE_DISABLE_PROMPTS=1")
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         cmdBin,
					Args:         []string{"components", "update", "--quiet"},
					Env:          gcloudEnv,
					Timeout:      300 * time.Second,
					DisableStall: true,
				})
				if res.ExitCode == 0 {
					sc.OK("gcloud components updated")
					sc.SetHeadline("updated")
				} else {
					sc.Warn("gcloud components update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("gcloud components update")
					sc.SetHeadline("update failed")
				}
			},
		},
	}
}
