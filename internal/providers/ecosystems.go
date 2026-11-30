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

func hasPNPMGlobalDeps() bool {
	home, _ := os.UserHomeDir()
	var bases []string
	if ph := strings.TrimSpace(os.Getenv("PNPM_HOME")); ph != "" {
		bases = append(bases, filepath.Join(ph, "global"))
	}
	if home != "" {
		bases = append(bases,
			filepath.Join(home, "Library", "pnpm", "global"),
			filepath.Join(home, ".local", "share", "pnpm", "global"),
		)
	}
	for _, base := range bases {
		matches, _ := filepath.Glob(filepath.Join(base, "*", "package.json"))
		for _, m := range matches {
			if hasJSONDeps(m) {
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
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "gh", "extensions")
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "gh", "extensions")
}

// Auto-discovered optional ecosystems: dormant (0 clutter, 0 startup forks) until installed!
func autoDiscoveredEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		{
			ID:             "pnpm-global",
			Name:           "pnpm global packages",
			ShortName:      "pnpm global",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				if _, err := r.LookPath("pnpm"); err != nil {
					return false
				}
				return hasPNPMGlobalDeps()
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
			ID:             "yarn-global",
			Name:           "Yarn global packages",
			ShortName:      "Yarn global",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				if _, err := r.LookPath("yarn"); err != nil {
					return false
				}
				home, _ := os.UserHomeDir()
				return hasJSONDeps(filepath.Join(home, ".config", "yarn", "global", "package.json"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("Yarn global packages present (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "yarn", Args: []string{"global", "upgrade"}, Timeout: 180 * time.Second})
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
			ID:             "gh-extensions",
			Name:           "GitHub CLI extensions",
			ShortName:      "gh extensions",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				if _, err := r.LookPath("gh"); err != nil {
					return false
				}
				return hasNonHiddenSubdir(ghExtensionsDir())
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
				} else if matched, sum, fix := ClassifyGitHubAuthError(res.Output); matched {
					sc.Warn("gh extension upgrade failed: " + sum)
					sc.AddFix(fix)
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
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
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
			ID:             "asdf",
			Name:           "asdf plugins",
			ShortName:      "asdf plugins",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				if _, err := r.LookPath("asdf"); err != nil {
					return false
				}
				dataDir := strings.TrimSpace(os.Getenv("ASDF_DATA_DIR"))
				if dataDir == "" {
					home, _ := os.UserHomeDir()
					dataDir = filepath.Join(home, ".asdf")
				}
				return hasNonHiddenSubdir(filepath.Join(dataDir, "plugins"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				if sc.DryRun {
					sc.OK("asdf plugins present (dry-run)")
					return
				}
				res := sc.RunCmd(ctx, runner.CmdSpec{Name: "asdf", Args: []string{"plugin", "update", "--all"}, Timeout: 120 * time.Second})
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
			ID:             "mise",
			Name:           "mise tools",
			ShortName:      "mise",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomyIdleOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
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
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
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
			Autonomy:       engine.AutonomyIdleOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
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
			Autonomy:       engine.AutonomySafe,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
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
			Autonomy:       engine.AutonomyIdleOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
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
