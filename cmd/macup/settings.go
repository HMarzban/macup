package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// saveAppSettings atomically persists changed AppSettings keys to ~/.config/macup/config.toml
// without disturbing user comments, [schedule], [hooks], or [[custom_steps]] sections.
func saveAppSettings(cfg *config.Config, s ui.AppSettings) error {
	if cfg == nil {
		return fmt.Errorf("config unavailable")
	}
	if s.ScheduleMode != "" {
		if err := cfg.Team.CheckMode(s.ScheduleMode); err != nil {
			return err
		}
	}
	p := cfg.ConfigPath
	type strEdit struct {
		key string
		cur *string
		val string
	}
	strEdits := []strEdit{
		{"theme", &cfg.Theme, s.Theme},
		{"brand_icon", &cfg.BrandIcon, s.BrandIcon},
		{"icons", &cfg.Icons, s.Icons},
		{"ui_density", &cfg.UIDensity, s.UIDensity},
		{"greedy_casks", &cfg.GreedyCasks, s.GreedyCasks},
		{"node_channel", &cfg.NodeChannel, s.NodeChannel},
	}
	for _, e := range strEdits {
		if *e.cur != e.val {
			if err := config.SetTOMLString(p, e.key, e.val); err != nil {
				return err
			}
			*e.cur = e.val
		}
	}
	type boolEdit struct {
		key string
		cur *bool
		val bool
	}
	boolEdits := []boolEdit{
		{"defer_running_apps", &cfg.DeferRunningApps, s.DeferRunningApps},
		{"defer_major_casks", &cfg.DeferMajorCasks, s.DeferMajorCasks},
		{"prefer_touchid", &cfg.PreferTouchID, s.PreferTouchID},
		{"check_sparkle_updates", &cfg.CheckSparkleUpdates, s.CheckSparkleUpdates},
		{"auto_retry_transient", &cfg.AutoRetryTransient, s.AutoRetryTransient},
		{"auto_remove_orphans", &cfg.AutoRemoveOrphans, s.AutoRemoveOrphans},
		{"notify", &cfg.Notify, s.Notify},
		{"nvm_prune_old", &cfg.NvmPruneOld, s.NvmPruneOld},
	}
	for _, e := range boolEdits {
		if *e.cur != e.val {
			if err := config.SetTOMLBool(p, e.key, e.val); err != nil {
				return err
			}
			*e.cur = e.val
		}
	}
	type intEdit struct {
		key string
		cur *int
		val int
	}
	intEdits := []intEdit{
		{"max_width", &cfg.MaxWidth, s.MaxWidth},
		{"max_parallel_steps", &cfg.MaxParallelSteps, s.MaxParallelSteps},
		{"fetch_jobs", &cfg.FetchJobs, s.FetchJobs},
	}
	for _, e := range intEdits {
		if *e.cur != e.val {
			if err := config.SetTOMLInt(p, e.key, e.val); err != nil {
				return err
			}
			*e.cur = e.val
		}
	}

	// Persist [schedule] Autopilot & Notification Studio knobs cleanly inside the [schedule] section.
	if normMode := config.NormalizeScheduleMode(s.ScheduleMode); s.ScheduleMode != "" && cfg.Schedule.Mode != normMode {
		if err := config.SetTOMLSectionString(p, "schedule", "mode", normMode); err != nil {
			return err
		}
		cfg.Schedule.Mode = normMode
	}
	if s.ScheduleIntervalHours > 0 && cfg.Schedule.IntervalHours != s.ScheduleIntervalHours {
		if err := config.SetTOMLSectionInt(p, "schedule", "interval_hours", s.ScheduleIntervalHours); err != nil {
			return err
		}
		cfg.Schedule.IntervalHours = s.ScheduleIntervalHours
		if cfg.Schedule.Hour >= 0 {
			if err := config.SetTOMLSectionInt(p, "schedule", "hour", -1); err != nil {
				return err
			}
			cfg.Schedule.Hour = -1
		}
	}
	if normPolicy := config.NormalizeNotifyPolicy(s.NotifyPolicy); s.NotifyPolicy != "" && cfg.Schedule.NotifyPolicy != normPolicy {
		if err := config.SetTOMLSectionString(p, "schedule", "notify_policy", normPolicy); err != nil {
			return err
		}
		cfg.Schedule.NotifyPolicy = normPolicy
		wantNotify := normPolicy != "off"
		if cfg.Schedule.NotifyOnUpdates != wantNotify {
			if err := config.SetTOMLSectionBool(p, "schedule", "notify_on_updates", wantNotify); err != nil {
				return err
			}
			cfg.Schedule.NotifyOnUpdates = wantNotify
		}
	}
	if s.QuietStart != "" && cfg.Schedule.QuietStart != s.QuietStart {
		if err := config.SetTOMLSectionString(p, "schedule", "quiet_start", s.QuietStart); err != nil {
			return err
		}
		cfg.Schedule.QuietStart = s.QuietStart
	}
	if s.QuietEnd != "" && cfg.Schedule.QuietEnd != s.QuietEnd {
		if err := config.SetTOMLSectionString(p, "schedule", "quiet_end", s.QuietEnd); err != nil {
			return err
		}
		cfg.Schedule.QuietEnd = s.QuietEnd
	}
	if s.MinBatteryPct > 0 && cfg.Schedule.MinBatteryPct != s.MinBatteryPct {
		if err := config.SetTOMLSectionInt(p, "schedule", "min_battery_pct", s.MinBatteryPct); err != nil {
			return err
		}
		cfg.Schedule.MinBatteryPct = s.MinBatteryPct
	}

	ui.SetUIPrefs(ui.UIPrefs{
		Theme:     cfg.Theme,
		Density:   cfg.UIDensity,
		MaxWidth:  cfg.MaxWidth,
		BrandIcon: cfg.BrandIcon,
	})
	return nil
}

// saveAppSettingsAndSync persists config.toml AND reconciles the launchd agent whenever
// [schedule] mode or cadence changed so Settings Studio and Autopilot never drift.
func saveAppSettingsAndSync(ctx context.Context, r runner.Runner, cfg *config.Config, s ui.AppSettings) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("config unavailable")
	}
	prevMode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
	prevInterval := cfg.Schedule.IntervalHours
	if err := saveAppSettings(cfg, s); err != nil {
		return "", err
	}
	newMode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
	scheduleChanged := prevMode != newMode || prevInterval != cfg.Schedule.IntervalHours
	if !scheduleChanged || r == nil || (prevMode == "off" && newMode == "off") {
		return "✔ Saved preferences to " + cfg.ConfigPath, nil
	}
	sctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if newMode == "off" {
		store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
		if err := stopAgent(sctx, cfg, store, r, automate.UninstallAgent); err != nil {
			return "✔ Saved config.toml — LaunchAgent unload failed (run 'macup schedule uninstall')", nil
		}
		return "✔ Saved config.toml & unloaded LaunchAgent (autopilot off)", nil
	}
	info := automate.InspectAgent(sctx, r, cfg.LogDir, cfg.Schedule)
	var syncErr error
	if !info.Installed || info.StalePath {
		extraEnv, _ := automate.CaptureLaunchdEnv(os.Environ())
		syncErr = automate.InstallAgent(sctx, r, "", cfg.LogDir, extraEnv)
	} else if info.Paused || !info.Loaded {
		syncErr = automate.ResumeAgent(sctx, r)
	}
	if syncErr != nil {
		return "✔ Saved config.toml — LaunchAgent sync failed (run 'macup schedule install')", nil
	}
	return fmt.Sprintf("✔ Saved config.toml & synced LaunchAgent (%s · %s)", newMode, automate.FormatScheduleCadence(cfg.Schedule)), nil
}

func printThemeList(cfg *config.Config, colorMode bool, theme ui.Theme, w, cols int) {
	bg := ui.DetectTerminalBgRGB(nil)
	var lines []string
	for _, name := range ui.ThemeNames {
		mark := "  "
		if name == cfg.Theme {
			mark = "* "
			if colorMode {
				mark = theme.GreenBold.Render("● ")
			}
		}
		dots := ""
		if colorMode {
			sw := ui.ThemeSwatches(name, bg)
			dots = "  " +
				lipgloss.NewStyle().Foreground(sw[0]).Render("●") + " " +
				lipgloss.NewStyle().Foreground(sw[1]).Render("●") + " " +
				lipgloss.NewStyle().Foreground(sw[2]).Render("●") + " " +
				lipgloss.NewStyle().Foreground(sw[3]).Render("●")
		}
		lines = append(lines, ui.SanitizeText(fmt.Sprintf("%s%-12s%s  %s", mark, name, dots, ui.ThemeDescription(name)), theme.IsASCII()))
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Brand, "Available Themes"), "macup settings theme <name>", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
}

func printBrandIconList(cfg *config.Config, theme ui.Theme, w, cols int) {
	var lines []string
	for _, name := range ui.BrandIconNames {
		mark := "  "
		if name == cfg.BrandIcon {
			mark = "* "
		}
		g := ui.BrandGlyphFor(name, theme.IconMode)
		lines = append(lines, ui.SanitizeText(fmt.Sprintf("%s%-10s  %s", mark, name, g), theme.IsASCII()))
	}
	lines = append(lines, "", ui.SanitizeText("Tip: click the top-left brand icon 5 times in 'macup report' for a hidden surprise!", theme.IsASCII()))
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Brand, "Custom Brand Icons"), "macup settings brand <name>", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
}

func cmdSettings(cfg *config.Config, fl cliFlags) int {
	mode, _, theme := resolveUI(cfg, fl)
	cur := ui.AppSettingsFromConfig(cfg)
	cols := termWidth()
	w := ui.StaticWidth(cols)

	if len(fl.subArgs) > 0 {
		sub := strings.ToLower(strings.TrimSpace(fl.subArgs[0]))
		hasVal := len(fl.subArgs) >= 2
		val := ""
		if hasVal {
			val = strings.ToLower(strings.TrimSpace(fl.subArgs[1]))
		}
		switch sub {
		case "show", "status":
			if len(fl.subArgs) > 1 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[1:], " "))
				return 2
			}
			if fl.jsonOut {
				return printJSON(cur)
			}
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderSettingsSummaryCard(cur, theme, w), cols))
			return 0
		case "theme":
			if len(fl.subArgs) > 2 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[2:], " "))
				return 2
			}
			if !hasVal {
				if fl.jsonOut {
					return printJSON(map[string]any{"key": "theme", "value": cfg.Theme, "valid": ui.ThemeNames})
				}
				printThemeList(cfg, mode == ui.ModeColor, theme, w, cols)
				return 0
			}
			if !slices.Contains(ui.ThemeNames, val) {
				fmt.Fprintf(os.Stderr, "macup settings: unknown theme %q (valid: %s)\n", val, strings.Join(ui.ThemeNames, ", "))
				return 2
			}
			if err := config.SetTOMLString(cfg.ConfigPath, "theme", val); err != nil {
				fmt.Fprintf(os.Stderr, "macup settings: %v\n", err)
				return 1
			}
			cfg.Theme = val
			if fl.jsonOut {
				return printJSON(map[string]any{"key": "theme", "value": val, "config_path": cfg.ConfigPath, "ok": true})
			}
			fmt.Printf("Theme set to %q in %s\n", val, cfg.ConfigPath)
			return 0
		case "brand", "icon", "emblem":
			if len(fl.subArgs) > 2 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[2:], " "))
				return 2
			}
			if !hasVal {
				if fl.jsonOut {
					return printJSON(map[string]any{"key": "brand_icon", "value": cfg.BrandIcon, "valid": ui.BrandIconNames})
				}
				printBrandIconList(cfg, theme, w, cols)
				return 0
			}
			if !slices.Contains(ui.BrandIconNames, val) {
				fmt.Fprintf(os.Stderr, "macup settings: unknown brand icon %q (valid: %s)\n", val, strings.Join(ui.BrandIconNames, ", "))
				return 2
			}
			if err := config.SetTOMLString(cfg.ConfigPath, "brand_icon", val); err != nil {
				fmt.Fprintf(os.Stderr, "macup settings: %v\n", err)
				return 1
			}
			cfg.BrandIcon = val
			if fl.jsonOut {
				return printJSON(map[string]any{"key": "brand_icon", "value": val, "config_path": cfg.ConfigPath, "ok": true})
			}
			fmt.Printf("Brand icon set to %q in %s\n", val, cfg.ConfigPath)
			return 0
		case "icons":
			if len(fl.subArgs) > 2 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[2:], " "))
				return 2
			}
			if !hasVal {
				if fl.jsonOut {
					return printJSON(map[string]any{"key": "icons", "value": cfg.Icons, "valid": []string{"auto", "nerd", "unicode", "ascii"}})
				}
				fmt.Printf("Current icon tier: %s (valid: auto, nerd, unicode, ascii)\n", cfg.Icons)
				return 0
			}
			if _, ok := ui.ParseIconMode(val); !ok {
				fmt.Fprintf(os.Stderr, "macup settings: invalid icon tier %q (valid: auto, nerd, unicode, ascii)\n", val)
				return 2
			}
			if err := config.SetTOMLString(cfg.ConfigPath, "icons", val); err != nil {
				fmt.Fprintf(os.Stderr, "macup settings: %v\n", err)
				return 1
			}
			cfg.Icons = val
			if fl.jsonOut {
				return printJSON(map[string]any{"key": "icons", "value": val, "config_path": cfg.ConfigPath, "ok": true})
			}
			fmt.Printf("Icon tier set to %q in %s\n", val, cfg.ConfigPath)
			return 0
		case "density":
			if len(fl.subArgs) > 2 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[2:], " "))
				return 2
			}
			if !hasVal {
				if fl.jsonOut {
					return printJSON(map[string]any{"key": "ui_density", "value": cfg.UIDensity, "valid": ui.DensityNames})
				}
				fmt.Printf("Current layout density: %s (valid: %s)\n", cfg.UIDensity, strings.Join(ui.DensityNames, ", "))
				return 0
			}
			if !slices.Contains(ui.DensityNames, val) {
				fmt.Fprintf(os.Stderr, "macup settings: invalid density %q (valid: %s)\n", val, strings.Join(ui.DensityNames, ", "))
				return 2
			}
			if err := config.SetTOMLString(cfg.ConfigPath, "ui_density", val); err != nil {
				fmt.Fprintf(os.Stderr, "macup settings: %v\n", err)
				return 1
			}
			cfg.UIDensity = val
			if fl.jsonOut {
				return printJSON(map[string]any{"key": "ui_density", "value": val, "config_path": cfg.ConfigPath, "ok": true})
			}
			fmt.Printf("Layout density set to %q in %s\n", val, cfg.ConfigPath)
			return 0
		case "width":
			if len(fl.subArgs) > 2 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[2:], " "))
				return 2
			}
			if !hasVal {
				if fl.jsonOut {
					return printJSON(map[string]any{"key": "max_width", "value": cfg.MaxWidth})
				}
				if cfg.MaxWidth == 0 {
					fmt.Println("Current max layout width: 0 (auto full width)")
				} else {
					fmt.Printf("Current max layout width: %d cols\n", cfg.MaxWidth)
				}
				return 0
			}
			if val == "auto" {
				val = "0"
			}
			n, err := strconv.Atoi(val)
			if err != nil || (n != 0 && (n < 80 || n > 220)) {
				fmt.Fprintf(os.Stderr, "macup settings: width must be 0 (auto) or 80..220\n")
				return 2
			}
			if err := config.SetTOMLInt(cfg.ConfigPath, "max_width", n); err != nil {
				fmt.Fprintf(os.Stderr, "macup settings: %v\n", err)
				return 1
			}
			cfg.MaxWidth = n
			if fl.jsonOut {
				return printJSON(map[string]any{"key": "max_width", "value": n, "config_path": cfg.ConfigPath, "ok": true})
			}
			fmt.Printf("Max layout width set to %d in %s\n", n, cfg.ConfigPath)
			return 0
		case "font", "fonts":
			if len(fl.subArgs) > 1 {
				fmt.Fprintf(os.Stderr, "macup settings %s: unexpected extra arguments: %s\n", sub, strings.Join(fl.subArgs[1:], " "))
				return 2
			}
			if fl.jsonOut {
				return printJSON(map[string]any{
					"terminal": cur.TerminalSummary,
					"font":     cur.FontSummary,
					"bg_hex":   cur.BgHex,
				})
			}
			ascii := theme.IsASCII()
			lines := []string{
				ui.SanitizeText(fmt.Sprintf("%-18s  %s", "Detected Terminal", cur.TerminalSummary), ascii),
				ui.SanitizeText(fmt.Sprintf("%-18s  %s", "Font / Nerd Tier", cur.FontSummary), ascii),
				ui.SanitizeText(fmt.Sprintf("%-18s  %s (auto WCAG border & glow adaptation)", "Terminal Bg RGB", cur.BgHex), ascii),
				"",
				ui.SanitizeText("Terminal font family & point size are controlled by your terminal emulator:", ascii),
				ui.SanitizeText("  iTerm2            Cmd+ / Cmd- to resize · Settings -> Profiles -> Text -> Font", ascii),
				ui.SanitizeText("  Ghostty           font-family & font-size in ~/.config/ghostty/config", ascii),
				ui.SanitizeText("  WezTerm / Kitty   Cmd+ / Cmd- or font_size in config", ascii),
				ui.SanitizeText("  Nerd Font Icons   Run 'macup icons setup' to install/test Symbols Nerd Font Mono", ascii),
			}
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Terminal, "Terminal Font & Appearance Telemetry"), "read-only guide", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
			return 0
		default:
			fmt.Fprintf(os.Stderr, "macup settings: unknown option %q (try: theme, brand, icons, density, width, font, show)\n", sub)
			return 2
		}
	}

	if fl.jsonOut {
		return printJSON(cur)
	}

	isTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	if mode == ui.ModeASCII || fl.plain || !isTTY {
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderSettingsSummaryCard(cur, theme, w), cols))
		return 0
	}

	ctx, stop := notifyRunContext(context.Background())
	defer stop()
	return runSettingsTUI(ctx, cfg, cur, theme, tea.WithAltScreen(), tea.WithMouseCellMotion())
}

func runSettingsTUI(ctx context.Context, cfg *config.Config, cur ui.AppSettings, theme ui.Theme, extraOpts ...tea.ProgramOption) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0
	}
	execRunner := runner.NewExecRunner(nil)
	sm := ui.NewSettingsModel(cur, theme, true, func(next ui.AppSettings) (string, error) {
		return saveAppSettingsAndSync(ctx, execRunner, cfg, next)
	})
	opts := append([]tea.ProgramOption{tea.WithContext(ctx)}, extraOpts...)
	prog := tea.NewProgram(sm, opts...)
	if _, err := prog.Run(); err != nil {
		if errors.Is(err, tea.ErrProgramKilled) || ctx.Err() != nil {
			return 0
		}
		fmt.Fprintf(os.Stderr, "macup settings: %v\n", err)
		return 1
	}
	return 0
}
