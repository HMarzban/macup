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
// for native shell completions, Touch ID sudo (macOS 14+), and background prefetch schedule.
func cmdInit(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	ascii := theme.IsASCII()
	isTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) && !fl.plain

	steps, _ := providers.BuildSteps(ctx, cfg, r, brew)
	shellName := detectUserShell()
	macosVer := readMacOSVersion()
	brewDesc := "not installed"
	if brew != nil {
		brewDesc = brew.Prefix
	}
	w := termWidth() - 1

	fmt.Println()
	fmt.Println(ui.RenderShellMasthead(theme, config.Version, "FIRST-RUN SETUP", theme.TabActive, "", fmt.Sprintf("%s · macOS %s", readHostName(), macosVer), w))

	envLines := []string{
		theme.Dim.Render("Homebrew         ") + brewDesc,
		theme.Dim.Render("Detected steps   ") + fmt.Sprintf("%d active providers tailored to this Mac", len(steps)),
		theme.Dim.Render("Shell            ") + shellName,
		theme.Dim.Render("Config path      ") + theme.Cyan.Render(state.ShortPath(cfg.ConfigPath)),
	}
	fmt.Println(ui.RenderTitledCard("Environment", "auto-discovered", envLines, w, 0, theme.Border, theme.BorderFg, theme))

	var summary []string
	okLine := func(msg string) {
		g, gs := theme.StatusGlyph(state.StatusOK)
		summary = append(summary, gs.Render(g)+" "+msg)
	}
	skipLine := func(msg string) {
		summary = append(summary, theme.Dim.Render("  "+msg))
	}

	// 1. Config file (~/.config/macup/config.toml) — never overwrites existing config.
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
		// Non-interactive safe mode: print optional setup commands without blocking stdin.
		skipLine("Shell completions:   macup completion install " + shellName)
		skipLine("Touch ID for sudo:   macup touchid --enable")
		skipLine("Background pre-warm: macup schedule install --mode prefetch --every 6h")
		fmt.Println(ui.RenderTitledCard("macup init", "non-interactive", summary, w, 0, theme.Border, theme.BorderFg, theme))
		return 0
	}

	rd := bufio.NewReader(os.Stdin)
	askYN := func(prompt string, defaultYes bool) bool {
		hint := "[y/N]"
		if defaultYes {
			hint = "[Y/n]"
		}
		fmt.Printf("\n  %s %s ", prompt, theme.Dim.Render(hint))
		ans, _ := rd.ReadString('\n')
		ans = strings.TrimSpace(strings.ToLower(ans))
		if ans == "" {
			return defaultYes
		}
		return ans == "y" || ans == "yes"
	}

	// 2. Shell completion
	if compPath, compSh, ok := findShellCompletion(); ok {
		okLine(fmt.Sprintf("Shell completion already installed (%s: %s)", compSh, state.ShortPath(compPath)))
	} else if askYN(fmt.Sprintf("Install native %s tab completions?", shellName), true) {
		if dest, note, err := installShellCompletion(shellName); err == nil {
			okLine(fmt.Sprintf("Installed %s completion (%s · %s)", shellName, state.ShortPath(dest), note))
		} else {
			skipLine("Couldn't install completion: " + err.Error())
		}
	} else {
		skipLine("Skipped shell completion (run anytime: macup completion install)")
	}

	// 3. Touch ID for sudo (macOS 14+ local sessions only)
	if runner.TouchIDEnabled(cfg.PAMDir) {
		okLine("Touch ID for sudo is already active (/etc/pam.d/sudo_local)")
	} else if ok14, _ := runner.SupportsSudoLocal(); ok14 && os.Getenv("SSH_CONNECTION") == "" {
		if askYN("Enable Touch ID first (password fallback) for sudo?", true) {
			if err := runner.EnableTouchID(ctx, cfg.PAMDir, os.Stdout); err == nil {
				okLine("Enabled Touch ID for sudo in /etc/pam.d/sudo_local")
			} else {
				skipLine("Touch ID not enabled: " + err.Error())
			}
		} else {
			skipLine("Skipped Touch ID (run anytime: macup touchid --enable)")
		}
	}

	// 4. Autonomous background pre-warm schedule (explicit opt-in: default No)
	agentInfo := automate.InspectAgent(ctx, r, cfg.LogDir)
	if agentInfo.Installed {
		okLine(fmt.Sprintf("Background schedule already configured (%s · %s)", agentInfo.Mode, agentInfo.Schedule))
	} else if askYN("Enable zero-disruption background cache pre-warming every 6h?", false) {
		binPath, _ := os.Executable()
		if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" {
			binPath = resolved
		}
		if err := automate.InstallAgent(ctx, r, binPath, cfg.Schedule, cfg.LogDir); err == nil {
			okLine("Installed launchd agent dev.macup.agent (prefetch · every 6h)")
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
	fmt.Println(ui.RenderTitledCard("Setup complete", "ready", summary, w, 0, theme.Border, theme.BorderFg, theme))
	return 0
}
