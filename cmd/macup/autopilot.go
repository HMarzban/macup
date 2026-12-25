package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func cmdAutopilot(ctx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	mode, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)

	if fl.explain {
		decisions, err := explainDaemonPolicy(ctx, cfg, store, r, brew)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup autopilot --explain: %v\n", err)
			return 1
		}
		if fl.jsonOut {
			return printJSON(decisions)
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(renderExplainPolicyCard(decisions, cfg, theme, w), cols))
		return 0
	}

	if len(fl.subArgs) > 0 {
		sub := strings.ToLower(strings.TrimSpace(fl.subArgs[0]))
		switch sub {
		case "off", "prefetch", "smart-apply", "safe-apply":
			target := config.NormalizeScheduleMode(sub)
			if err := applyScheduleMode(ctx, cfg, r, target); err != nil {
				fmt.Fprintf(os.Stderr, "macup autopilot: %v\n", err)
				return 1
			}
			if fl.jsonOut {
				return printJSON(map[string]any{"mode": target, "ok": true})
			}
			g, gs := theme.StatusGlyph(state.StatusOK)
			fmt.Printf(" %s Autopilot mode set to %s (%s)\n", gs.Render(g), theme.Bold.Render(target), state.ShortPath(cfg.ConfigPath))
			return 0

		case "pause":
			if err := automate.PauseAgent(ctx, r); err != nil {
				fmt.Fprintf(os.Stderr, "macup autopilot: %v\n", err)
				return 1
			}
			if fl.jsonOut {
				return printJSON(map[string]any{"paused": true})
			}
			fmt.Println(" Autopilot paused (resume anytime: macup autopilot resume)")
			return 0

		case "resume":
			if err := automate.ResumeAgent(ctx, r); err != nil {
				fmt.Fprintf(os.Stderr, "macup autopilot: %v\n", err)
				return 1
			}
			if fl.jsonOut {
				return printJSON(map[string]any{"paused": false})
			}
			fmt.Println(" Autopilot resumed")
			return 0

		case "run-now":
			if err := automate.KickstartAgent(ctx, r); err != nil {
				fmt.Fprintf(os.Stderr, "macup autopilot: %v\n", err)
				return 1
			}
			if fl.jsonOut {
				return printJSON(map[string]any{"triggered": true})
			}
			fmt.Println(" Triggered immediate Autopilot pass in background")
			return 0

		case "status", "show":
			snap := buildAutopilotSnapshot(ctx, cfg, store, r)
			if fl.jsonOut {
				return printJSON(snap)
			}
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderAutopilotCard(snap, theme, w), cols))
			return 0

		default:
			fmt.Fprintf(os.Stderr, "macup autopilot: unknown action %q (try: off, prefetch, smart-apply, pause, resume, run-now, status, --explain)\n", sub)
			return 2
		}
	}

	snap := buildAutopilotSnapshot(ctx, cfg, store, r)
	if fl.jsonOut {
		return printJSON(snap)
	}

	isTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	if mode == ui.ModeASCII || fl.plain || !isTTY {
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderAutopilotCard(snap, theme, w), cols))
		return 0
	}

	sudoMgr := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, false)
	defer sudoMgr.Stop()
	actions := buildAutopilotActions(ctx, cfg, store, r, brew, sudoMgr)
	am := ui.NewAutopilotModel(snap, theme, true, actions)
	return runAutopilotProgram(ctx, am, os.Stderr, tea.WithAltScreen(), tea.WithMouseCellMotion())
}

func runAutopilotProgram(ctx context.Context, am ui.AutopilotModel, stderr io.Writer, opts ...tea.ProgramOption) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0
	}
	opts = append(append([]tea.ProgramOption(nil), opts...), tea.WithContext(ctx))
	prog := tea.NewProgram(am, opts...)
	if _, err := prog.Run(); err != nil {
		if errors.Is(err, tea.ErrProgramKilled) || ctx.Err() != nil {
			return 0
		}
		if stderr != nil {
			fmt.Fprintf(stderr, "macup autopilot: %v\n", err)
		}
		return 1
	}
	return 0
}

func buildAutopilotActions(ctx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner, brew *providers.BrewEnv, sudoMgr *runner.SudoManager) ui.AutopilotActions {
	if ctx == nil {
		ctx = context.Background()
	}
	return ui.AutopilotActions{
		Refresh: func() ui.AutopilotSnapshot {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return buildAutopilotSnapshot(rctx, cfg, store, r)
		},
		SetMode: func(mode string) (string, error) {
			mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			target := config.NormalizeScheduleMode(mode)
			if err := applyScheduleMode(mctx, cfg, r, target); err != nil {
				return "", err
			}
			return fmt.Sprintf("Autopilot mode -> %s", target), nil
		},
		TogglePause: func(pause bool) (string, error) {
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if pause {
				if err := automate.PauseAgent(pctx, r); err != nil {
					return "", err
				}
				return "Autopilot paused", nil
			}
			if err := automate.ResumeAgent(pctx, r); err != nil {
				// If the agent isn't installed yet, reconcile the current mode to install & start it cleanly.
				mode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
				if mode == "off" {
					mode = "prefetch"
				}
				if ierr := applyScheduleMode(pctx, cfg, r, mode); ierr != nil {
					return "", err
				}
				return fmt.Sprintf("Autopilot installed & active (%s)", mode), nil
			}
			return "Autopilot resumed", nil
		},
		RunNow: func() (string, error) {
			kctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := automate.KickstartAgent(kctx, r); err != nil {
				return "", err
			}
			return "Triggered background Autopilot pass", nil
		},
		FlushCached: func() (tea.ExecCommand, *ui.BatchCachedExecResult) {
			targets := collectCachedTargetsFromStore(store, brew)
			if len(targets) == 0 {
				return nil, nil
			}
			res := &ui.BatchCachedExecResult{}
			cmd := &batchCachedExecCmd{
				execActionBase: execActionBase{cfg: cfg, store: store, execRunner: r, brew: brew, sudoMgr: sudoMgr},
				targets:        targets, res: res,
			}
			return cmd, res
		},
	}
}

func collectCachedTargetsFromStore(store *state.Store, brew *providers.BrewEnv) []ui.CachedUpgradeTarget {
	if store == nil {
		return nil
	}
	var cat *providers.Brew7Catalog
	byKey := make(map[string]ui.CachedUpgradeTarget)
	add := func(kind, name, app string) {
		k := strings.ToLower(strings.TrimSpace(kind))
		if k != "formula" && k != "cask" {
			return
		}
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		if k == "cask" && app == "" && brew != nil {
			if cat == nil {
				cat = providers.LoadBrew7Catalog()
			}
			app = strings.TrimSuffix(providers.FirstCaskAppName(cat, brew, n), ".app")
		}
		key := k + ":" + strings.ToLower(n)
		cur, exists := byKey[key]
		if !exists {
			byKey[key] = ui.CachedUpgradeTarget{Kind: k, Name: n, AppName: app}
		} else if cur.AppName == "" && app != "" {
			cur.AppName = app
			byKey[key] = cur
		}
	}
	if plan, _ := store.LoadPlan(); plan != nil && len(plan.Fetched) > 0 {
		for rawKey, ok := range plan.Fetched {
			if !ok {
				continue
			}
			kind, name, found := strings.Cut(rawKey, ":")
			if found {
				add(kind, name, "")
			}
		}
	}
	if ds, _ := store.LoadDaemonState(); ds != nil {
		for _, sc := range ds.StagedCasks {
			add("cask", sc.Token, automate.TrimAppSuffix(sc.AppName))
		}
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ui.CachedUpgradeTarget, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out
}

func renderExplainPolicyCard(decisions []automate.PolicyDecision, cfg *config.Config, theme ui.Theme, w int) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := ui.CardInnerWidth(w, theme)
	mode := "prefetch"
	if cfg != nil {
		mode = config.NormalizeScheduleMode(cfg.Schedule.Mode)
	}
	var lines []string
	if len(decisions) == 0 {
		lines = append(lines,
			theme.Dim.Render("No pending Homebrew packages to evaluate right now."),
			theme.Subtle.Render("Run 'macup check' or 'macup autopilot run-now' to refresh pending updates."),
		)
		return ui.RenderTitledCard(ui.IconPrefix(ic.Autopilot, "macup autopilot --explain"), "mode:"+mode, lines, w, 0, theme.Border, theme.BorderFg, theme)
	}

	lines = append(lines, theme.Subtle.Render("  PACKAGE              VERSION                 RISK      VERDICT          REASON"))
	lines = append(lines, ui.RenderHairline(theme, iw))
	autoN, stageN, deferN := 0, 0, 0
	for _, d := range decisions {
		switch d.Action {
		case automate.ActionAutoApply:
			autoN++
		case automate.ActionStageForQuit:
			stageN++
		default:
			deferN++
		}
		ver := fmt.Sprintf("%s -> %s", d.OldVer, d.NewVer)
		if d.OldVer == "" && d.NewVer == "" {
			ver = "-"
		}
		riskSty := theme.Dim
		switch d.Assessment.Tier {
		case state.RiskLow:
			riskSty = theme.Green
		case state.RiskMedium:
			riskSty = theme.Yellow
		case state.RiskHigh:
			riskSty = theme.Red
		}
		actSty := theme.Dim
		switch d.Action {
		case automate.ActionAutoApply:
			actSty = theme.GreenBold
		case automate.ActionStageForQuit:
			actSty = theme.Cyan
		case automate.ActionDefer:
			actSty = theme.Yellow
		}
		row := fmt.Sprintf("  %s  %s  %s  %s  %s",
			theme.Bold.Render(ui.PadRightRunes(ui.SanitizeText(d.Name, ascii), 19, ascii)),
			ui.ColorizeArrows(ui.PadRightRunes(ui.SanitizeText(ver, ascii), 22, ascii), theme, theme.Dim),
			riskSty.Render(ui.PadRightRunes(string(d.Assessment.Tier), 8, ascii)),
			actSty.Render(ui.PadRightRunes(string(d.Action), 15, ascii)),
			theme.Dim.Render(ui.SanitizeText(d.Explanation, ascii)),
		)
		lines = append(lines, ui.TruncateStyled(row, iw, ascii))
	}
	lines = append(lines, ui.RenderHairline(theme, iw))
	summary := fmt.Sprintf("mode:%s  ·  %d auto-apply  ·  %d stage-for-quit  ·  %d defer/skip  ·  read-only dry-run", mode, autoN, stageN, deferN)
	lines = append(lines, theme.Subtle.Render(ui.SanitizeText(summary, ascii)))
	return ui.RenderTitledCard(ui.IconPrefix(ic.Autopilot, "macup autopilot --explain"), fmt.Sprintf("%d packages", len(decisions)), lines, w, 0, theme.BorderFocus, theme.BorderFocusC, theme)
}
