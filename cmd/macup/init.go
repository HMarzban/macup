package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

// quickSetup bypasses discovery, shell commands, and optional system integrations.
func quickSetup(cfg *config.Config, fl cliFlags) int {
	info, err := os.Lstat(cfg.ConfigPath)
	status := "kept"
	switch {
	case os.IsNotExist(err):
		status = "would create"
		if !fl.dryRun {
			err = state.CreateSafeAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()))
			if err != nil {
				fmt.Fprintln(os.Stderr, "macup init: cannot create the starter config")
				return 1
			}
			status = "created"
		}
	case err != nil:
		fmt.Fprintln(os.Stderr, "macup init: expected a regular config file")
		return 1
	case info.Mode()&os.ModeSymlink != 0:
		targetInfo, statErr := os.Stat(cfg.ConfigPath)
		if statErr != nil || !targetInfo.Mode().IsRegular() {
			fmt.Fprintln(os.Stderr, "macup init: config symlink must point to an existing regular file")
			return 1
		}
		status = "kept"
	case !info.Mode().IsRegular():
		fmt.Fprintln(os.Stderr, "macup init: expected a regular config file")
		return 1
	}
	if fl.jsonOut {
		return printJSON(map[string]any{"config": status, "dry_run": fl.dryRun, "next": []string{"macup check", "macup plan", "macup -i"}})
	}
	fmt.Printf("Starter config: %s %s\n", status, state.ToASCIIPlain(state.ShortPath(cfg.ConfigPath)))
	fmt.Println("No changes to shell setup, Touch ID or scheduling.")
	fmt.Println("1. macup check   Find available updates.")
	fmt.Println("2. macup plan    Review risks and rollback options.")
	fmt.Println("3. macup -i      Choose which steps to run.")
	return 0
}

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
		if err := state.CreateSafeAtomic(cfg.ConfigPath, []byte(config.DefaultTOML())); err != nil {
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

	prompt := &setupPrompt{ctx: ctx, rd: bufio.NewReader(os.Stdin)}
	askYN := func(stepNum, total int, question string, defaultYes bool) bool {
		prefix := theme.CyanBold.Render(fmt.Sprintf("[%d/%d]", stepNum, total))
		return prompt.ask(fmt.Sprintf("\n  %s %s", prefix, question), defaultYes)
	}
	done := map[string]bool{"starter config": true}
	stopped := func() int {
		fmt.Println("\n  " + setupStoppedLine(done))
		return 130
	}

	// Step [1/4]: Terminal Icons (Nerd Font / Unicode) — zero prompt if already Nerd or explicitly configured.
	if iconRes.Effective == ui.IconNerd {
		okLine(fmt.Sprintf("Terminal icons: Nerd Font active (%s)", iconRes.Detail))
		done["icons"] = true
	} else if cfg.Icons != "auto" {
		done["icons"] = true
		okLine(fmt.Sprintf("Terminal icons: %s (configured in config.toml)", cfg.Icons))
	} else if askYN(1, 4, "Set up Nerd Font icons for richer glyphs (optional, ~1.9 MB fallback font)?", false) {
		chosen, _ := runIconsSetupInteractive(ctx, cfg, fl, prompt)
		if prompt.stopped {
			return stopped()
		}
		theme = ui.NewThemeWithIcons(mode, chosen)
		okLine("Terminal icons configured (" + chosen.String() + ")")
		done["icons"] = true
	} else if prompt.stopped {
		return stopped()
	} else {
		skipLine("Keeping safe Standard Unicode icons (upgrade anytime: macup icons setup)")
	}

	// Step [2/4]: Shell completion
	if compPath, compSh, ok := findShellCompletion(); ok {
		okLine(fmt.Sprintf("Shell completion already installed (%s: %s)", compSh, state.ShortPath(compPath)))
		done["completions"] = true
	} else if askYN(2, 4, fmt.Sprintf("Install native %s tab completions?", shellName), false) {
		if dest, note, err := installShellCompletion(shellName); err == nil {
			reloadCue := ""
			if shellName == "zsh" {
				reloadCue = " · run 'exec zsh' to reload"
			}
			done["completions"] = true
			okLine(fmt.Sprintf("Installed %s completion (%s · %s%s)", shellName, state.ShortPath(dest), note, reloadCue))
			if shellName == "bash" {
				fmt.Println(bashSourceLine)
			}
		} else {
			skipLine("Couldn't install completion: " + err.Error())
		}
	} else if prompt.stopped {
		return stopped()
	} else {
		skipLine("Skipped shell completion (run anytime: macup completion install)")
	}

	// Step [3/4]: Touch ID for sudo (macOS 14+ local sessions only)
	initTouchID(ctx, cfg, func(question string, defaultYes bool) (bool, bool) {
		yes := askYN(3, 4, question, defaultYes)
		return yes, !prompt.stopped
	}, okLine, skipLine)
	if prompt.stopped {
		return stopped()
	}
	done["Touch ID"] = runner.TouchIDEnabled(cfg.PAMDir)

	// Step [4/4]: Autonomous background pre-warm schedule (explicit opt-in: default No)
	agentInfo := automate.InspectAgent(ctx, r, cfg.LogDir, cfg.Schedule)
	cadenceDesc := automate.FormatScheduleCadence(cfg.Schedule)
	if agentInfo.Installed {
		okLine(fmt.Sprintf("Background schedule already configured (%s · %s)", agentInfo.Mode, agentInfo.Schedule))
	} else if askYN(4, 4, fmt.Sprintf("Enable zero-disruption background cache pre-warming (%s · %s)?", cfg.Schedule.Mode, cadenceDesc), false) {
		binPath := automate.ResolveStableBinaryPath("")
		extraEnv, _ := automate.CaptureLaunchdEnv(os.Environ())
		if err := automate.InstallAgent(ctx, r, binPath, cfg.LogDir, extraEnv); err == nil {
			okLine(fmt.Sprintf("Installed launchd agent dev.macup.agent (%s · %s)", cfg.Schedule.Mode, cadenceDesc))
		} else {
			skipLine("Couldn't install schedule: " + err.Error())
		}
	} else if prompt.stopped {
		done["schedule"] = false
		return stopped()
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

// initTouchID is init's Touch ID step. ask shows one yes/no question and
// reports whether it was answered at all.
func initTouchID(ctx context.Context, cfg *config.Config, ask func(question string, defaultYes bool) (yes, answered bool), okLine, skipLine func(string)) {
	if runner.TouchIDEnabled(cfg.PAMDir) {
		okLine("Touch ID for sudo is already active (/etc/pam.d/sudo_local)")
	} else if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		skipLine("Touch ID skipped (SSH session)")
	} else if ok14, ver := runner.SupportsSudoLocal(); !ok14 {
		skipLine(fmt.Sprintf("Touch ID requires macOS 14+ (detected macOS %s)", ver))
	} else if yes, answered := ask("Enable Touch ID first (password fallback) for sudo?", false); !answered {
		return // stopped: not a refusal, so nothing is saved
	} else if yes {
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
