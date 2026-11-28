package providers

import (
	"context"
	"encoding/json"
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
