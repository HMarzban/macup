package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

// cmdInit runs a concise, zero-bloat first-run setup wizard:
// detects the Mac's tools, initializes config.toml if absent, and offers opt-in setup
// for Nerd Font icons, native shell completions, Touch ID sudo (macOS 14+), and background prefetch.
func cmdInit(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	mode, iconRes, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	isTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) && !fl.plain

	steps, _ := providers.BuildSteps(ctx, cfg, r, brew)
	shellName := detectUserShell()
	macosVer := readMacOSVersion()
	brewDesc := "not installed"
	if brew != nil {
		brewDesc = brew.Prefix
	}
	cols := termWidth()
	w := ui.StaticWidth(cols)

	// Build a scannable preview of detected providers.
	stepNames := make([]string, 0, len(steps))
	for _, st := range steps {
		stepNames = append(stepNames, st.ShortName)
	}
	stepPreview := fmt.Sprintf("%d active providers", len(steps))
	if len(stepNames) > 0 {
		shown := stepNames
		suffix := ""
		if len(shown) > 5 {
			suffix = fmt.Sprintf(", +%d more", len(shown)-5)
			shown = shown[:5]
		}
		stepPreview = fmt.Sprintf("%d active (%s%s)", len(steps), strings.Join(shown, ", "), suffix)
	}

	fmt.Println()
	banner := ui.RenderBrandBanner(theme, config.Version, "FIRST-RUN SETUP", theme.PillInfo,
		"Tailoring macup to your Mac — zero silent system edits",
		fmt.Sprintf("%s · macOS %s · %s", readHostName(), macosVer, shellName), w)
	fmt.Println(ui.ShellMargin(banner, cols))

	envLines := []string{
		theme.Dim.Render("Homebrew         ") + brewDesc,
		theme.Dim.Render("Detected steps   ") + stepPreview,
		theme.Dim.Render("Terminal icons   ") + fmt.Sprintf("%s (%s)", iconRes.Effective.String(), iconRes.Detection.Terminal),
		theme.Dim.Render("Shell            ") + shellName,
		theme.Dim.Render("Config path      ") + theme.Cyan.Render(state.ShortPath(cfg.ConfigPath)),
	}
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Apple, "Environment"), "auto-discovered", envLines, w, 0, theme.Border, theme.BorderFg, theme), cols))

	var summary []string
	okLine := func(msg string) {
		g, gs := theme.StatusGlyph(state.StatusOK)
		summary = append(summary, gs.Render(g)+" "+msg)
	}
	skipLine := func(msg string) {
		summary = append(summary, theme.Dim.Render("  "+msg))
	}

	// Config file (~/.config/macup/config.toml) — never overwrites existing config.
	if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
		if err := state.WriteAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "macup init: couldn't create %s: %v\n", cfg.ConfigPath, err)
			return 1
		}
		okLine("Created starter config at " + state.ShortPath(cfg.ConfigPath))
	} else {
		okLine("Kept existing config at " + state.ShortPath(cfg.ConfigPath))
	}

	if !isTTY {
		skipLine("Terminal icons:      macup icons setup")
		skipLine("Shell completions:   macup completion install " + shellName)
		skipLine("Touch ID for sudo:   macup touchid --enable")
		skipLine("Background pre-warm: macup schedule install --mode prefetch --every 6h")
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard("macup init", "non-interactive", summary, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}

	rd := bufio.NewReader(os.Stdin)
	askYN := func(stepNum, total int, prompt string, defaultYes bool) bool {
		hint := "[y/N]"
		if defaultYes {
			hint = "[Y/n]"
		}
		prefix := theme.CyanBold.Render(fmt.Sprintf("[%d/%d]", stepNum, total))
		fmt.Printf("\n  %s %s %s ", prefix, prompt, theme.Dim.Render(hint))
		ans, _ := rd.ReadString('\n')
		ans = strings.TrimSpace(strings.ToLower(ans))
		if ans == "" {
			return defaultYes
		}
		return ans == "y" || ans == "yes"
	}

	// Step [1/4]: Terminal Icons (Nerd Font / Unicode) — zero prompt if already Nerd or explicitly configured.
	if iconRes.Effective == ui.IconNerd {
		okLine(fmt.Sprintf("Terminal icons: Nerd Font active (%s)", iconRes.Detail))
	} else if cfg.Icons != "auto" {
		okLine(fmt.Sprintf("Terminal icons: %s (configured in config.toml)", cfg.Icons))
	} else if askYN(1, 4, "Set up Nerd Font icons for richer glyphs (optional, ~1.9 MB fallback font)?", false) {
		chosen, _ := runIconsSetupInteractive(ctx, cfg, fl, rd)
		theme = ui.NewThemeWithIcons(mode, chosen)
		okLine("Terminal icons configured (" + chosen.String() + ")")
	} else {
		skipLine("Keeping safe Standard Unicode icons (upgrade anytime: macup icons setup)")
	}

	// Step [2/4]: Shell completion
	if compPath, compSh, ok := findShellCompletion(); ok {
		okLine(fmt.Sprintf("Shell completion already installed (%s: %s)", compSh, state.ShortPath(compPath)))
	} else if askYN(2, 4, fmt.Sprintf("Install native %s tab completions?", shellName), true) {
		if dest, note, err := installShellCompletion(shellName); err == nil {
			reloadCue := ""
			if shellName == "zsh" {
				reloadCue = " · run 'exec zsh' to reload"
			}
			okLine(fmt.Sprintf("Installed %s completion (%s · %s%s)", shellName, state.ShortPath(dest), note, reloadCue))
		} else {
			skipLine("Couldn't install completion: " + err.Error())
		}
	} else {
		skipLine("Skipped shell completion (run anytime: macup completion install)")
	}

	// Step [3/4]: Touch ID for sudo (macOS 14+ local sessions only)
	if runner.TouchIDEnabled(cfg.PAMDir) {
		okLine("Touch ID for sudo is already active (/etc/pam.d/sudo_local)")
	} else if os.Getenv("SSH_CONNECTION") != "" {
		skipLine("Touch ID skipped (SSH session)")
	} else if ok14, ver := runner.SupportsSudoLocal(); !ok14 {
		skipLine(fmt.Sprintf("Touch ID requires macOS 14+ (detected macOS %s)", ver))
	} else {
		if askYN(3, 4, "Enable Touch ID first (password fallback) for sudo?", true) {
			if err := runner.EnableTouchID(ctx, cfg.PAMDir, os.Stdout); err == nil {
				okLine("Enabled Touch ID for sudo in /etc/pam.d/sudo_local")
			} else {
				skipLine("Touch ID not enabled: " + err.Error())
			}
		} else {
			// Persist user's refusal so macup stops asking on every future run!
			_ = config.SetTOMLBool(cfg.ConfigPath, "prefer_touchid", false)
			skipLine("Skipped Touch ID (saved prefer_touchid = false; enable anytime: macup touchid --enable)")
		}
	}

	// Step [4/4]: Autonomous background pre-warm schedule (explicit opt-in: default No)
	agentInfo := automate.InspectAgent(ctx, r, cfg.LogDir)
	cadenceDesc := fmt.Sprintf("every %dh", cfg.Schedule.IntervalHours)
	if cfg.Schedule.Hour >= 0 {
		cadenceDesc = fmt.Sprintf("daily at %02d:%02d", cfg.Schedule.Hour, cfg.Schedule.Minute)
	}
	if agentInfo.Installed {
		okLine(fmt.Sprintf("Background schedule already configured (%s · %s)", agentInfo.Mode, agentInfo.Schedule))
	} else if askYN(4, 4, fmt.Sprintf("Enable zero-disruption background cache pre-warming (%s · %s)?", cfg.Schedule.Mode, cadenceDesc), false) {
		binPath, _ := os.Executable()
		if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" {
			binPath = resolved
		}
		if err := automate.InstallAgent(ctx, r, binPath, cfg.Schedule, cfg.LogDir); err == nil {
			okLine(fmt.Sprintf("Installed launchd agent dev.macup.agent (%s · %s)", cfg.Schedule.Mode, cadenceDesc))
		} else {
			skipLine("Couldn't install schedule: " + err.Error())
		}
	} else {
		skipLine("Background schedule off (enable anytime: macup schedule install)")
	}

	summary = append(summary, "",
		theme.Dim.Render("Next  ")+theme.Cyan.Render("macup check")+
			theme.Dim.Render(ui.SanitizeText("  ·  ", ascii))+theme.Cyan.Render("macup")+
			theme.Dim.Render(ui.SanitizeText("  ·  ", ascii))+theme.Cyan.Render("macup doctor"))

	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.StatusOK, "Setup complete"), "ready", summary, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}
