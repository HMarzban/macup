package providers

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func finalCheckStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "final-check",
		Name:      "Final check",
		ShortName: "Final check",
		Lane:      state.LaneWrapup,
		DependsOn: []string{"housekeeping"},
		LocalOnly: true,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			// Verify Claude Code runs (if installed via Homebrew or native binary).
			cv := ""
			claudePath := ""
			if brew != nil && brew.Claude != "" {
				if _, err := os.Stat(brew.Claude); err == nil {
					claudePath = brew.Claude
				}
			}
			if claudePath == "" {
				if nativeBin, ok := resolveNativeClaudeBin(sc.Runner, brew); ok {
					claudePath = nativeBin
				}
			}
			if claudePath != "" {
				cv = claudeVersion(ctx, sc.Runner, claudePath)
				if cv != "" {
					sc.OK("Claude Code " + cv + " runs")
					sc.AddHealth("Claude Code", cv)
				} else {
					sc.Fail("Claude Code doesn't run (" + claudePath + " --version failed)")
					sc.AddFix("macup --only claude-code")
					sc.AddHealth("Claude Code", "doesn't run")
				}
			}

			// Capture Node/npm versions ONCE each (zero-bash fast path via $NVM_DIR/alias!).
			nvmVer := resolveNVMDefaultWithFallback(ctx, sc.Runner, sc.Config.NVMDir, "", 10*time.Second)
			hbNodeVer, hbNpmVer := "", ""
			if brew != nil {
				if _, err := os.Stat(brew.Node); err == nil {
					hbNodeVer = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.Node, Args: []string{"-v"}, Timeout: 5 * time.Second}).Output)
				}
				if _, err := os.Stat(brew.NPM); err == nil {
					hbNpmVer = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"-v"}, Timeout: 5 * time.Second}).Output)
				}
			}
			var rtParts []string
			if nvmVer != "" {
				sc.AddHealth("Node (nvm)", nvmVer)
				rtParts = append(rtParts, "Node (nvm) "+nvmVer)
			}
			if hbNodeVer != "" {
				sc.AddHealth("Node (brew)", hbNodeVer)
				rtParts = append(rtParts, "Homebrew node "+hbNodeVer)
			}
			if hbNpmVer != "" {
				sc.AddHealth("npm (brew)", hbNpmVer)
				rtParts = append(rtParts, "npm "+hbNpmVer)
			}
			if len(rtParts) > 0 {
				sc.OK(strings.Join(rtParts, ", "))
			}

			// Always perform a FRESH Homebrew outdated check (excluding safely deferred running apps).
			nl := 0
			brewUnknown := false
			deferredCnt := sc.Shared.DeferredCount()
			if brew != nil {
				if out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks); err != nil {
					brewUnknown = true
					sc.MarkIncomplete()
					sc.Warn("Couldn't verify Homebrew: " + err.Error())
				} else {
					var left []string
					for _, f := range out.Formulae {
						if !f.Pinned && !sc.Shared.IsDeferred("formula", f.Name) {
							left = append(left, f.Name)
						}
					}
					for _, c := range out.Casks {
						if !c.Pinned && !sc.Config.IsIgnored(sc.Config.IgnoreCasks, c.Name) && !sc.Shared.IsDeferred("cask", c.Name) {
							left = append(left, c.Name)
						}
					}
					nl = len(left)
					if nl == 0 {
						if deferredCnt > 0 {
							sc.OK(fmt.Sprintf("Nothing unexpected outdated (%d safely deferred while running)", deferredCnt))
							sc.AddHealth("Homebrew", fmt.Sprintf("0 outdated (%d deferred)", deferredCnt))
						} else {
							sc.OK("Nothing in Homebrew is outdated")
							sc.AddHealth("Homebrew", "0 outdated")
						}
					} else {
						// Never name a raw brew command here: it would also upgrade held
						// packages and skip running-app deferral and rollback backups.
						if sc.DryRun {
							sc.OK(fmt.Sprintf("%d outdated in Homebrew (nothing was changed): %s", nl, strings.Join(left, ", ")))
						} else {
							sc.Warn("Still outdated in Homebrew: " + strings.Join(left, ", "))
							sc.AddFix("macup plan")
						}
						sc.AddHealth("Homebrew", fmt.Sprintf("%d outdated: %s", nl, strings.Join(left, " ")))
					}
				}
			}

			var hlParts []string
			if cv != "" {
				hlParts = append(hlParts, "Claude Code "+cv+" runs")
			} else if claudePath != "" {
				hlParts = append(hlParts, "Claude Code broken")
			}
			if brewUnknown {
				hlParts = append(hlParts, "Homebrew: not verified")
			} else if brew != nil {
				hlParts = append(hlParts, fmt.Sprintf("Homebrew: %d outdated", nl))
			} else if len(hlParts) == 0 {
				hlParts = append(hlParts, "system verified")
			}
			sc.SetHeadline(strings.Join(hlParts, " · "))
		},
	}
}
