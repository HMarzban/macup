package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func cmdConfig(cfg *config.Config, fl cliFlags) int {
	sub := "show"
	if len(fl.subArgs) > 0 {
		sub = fl.subArgs[0]
	}
	mode, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	switch sub {
	case "path":
		fmt.Println(cfg.ConfigPath)
		return 0
	case "init":
		if _, err := os.Stat(cfg.ConfigPath); err == nil {
			fmt.Printf("Config already exists at %s\n", state.ShortPath(cfg.ConfigPath))
			return 0
		}
		if err := state.WriteAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't write %s: %v\n", cfg.ConfigPath, err)
			return 1
		}
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines := []string{
			gs.Render(g) + " Created " + theme.Cyan.Render(state.ShortPath(cfg.ConfigPath)),
			theme.Dim.Render("Edit anytime with: ") + theme.Cyan.Render("macup config edit"),
		}
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard("macup config init", "TOML", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	case "edit":
		if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
			if werr := state.WriteAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()), 0o600); werr != nil {
				fmt.Fprintf(os.Stderr, "macup: couldn't create %s: %v\n", cfg.ConfigPath, werr)
				return 1
			}
		}
		editor := strings.TrimSpace(os.Getenv("VISUAL"))
		if editor == "" {
			editor = strings.TrimSpace(os.Getenv("EDITOR"))
		}
		if editor == "" {
			if _, err := exec.LookPath("nano"); err == nil {
				editor = "nano"
			} else {
				editor = "vi"
			}
		}
		for {
			parts := strings.Fields(editor)
			if len(parts) == 0 {
				parts = []string{"vi"}
			}
			edCmd := exec.Command(parts[0], append(parts[1:], cfg.ConfigPath)...)
			edCmd.Stdin = os.Stdin
			edCmd.Stdout = os.Stdout
			edCmd.Stderr = os.Stderr
			if err := edCmd.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "macup config edit: editor failed: %v\n", err)
				return 1
			}
			var check config.Config
			if _, err := toml.DecodeFile(cfg.ConfigPath, &check); err != nil {
				fg, fgs := theme.StatusGlyph(state.StatusFail)
				fmt.Fprintf(os.Stderr, "\n%s Invalid TOML in %s:\n  %v\n", fgs.Render(fg), state.ShortPath(cfg.ConfigPath), err)
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return 1
				}
				fmt.Print("Re-edit now? [Y/n] ")
				ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				ans = strings.TrimSpace(strings.ToLower(ans))
				if ans == "" || ans == "y" || ans == "yes" || ans == "e" {
					continue
				}
				return 1
			}
			og, ogs := theme.StatusGlyph(state.StatusOK)
			fmt.Printf("%s Saved and validated %s\n", ogs.Render(og), state.ShortPath(cfg.ConfigPath))
			return 0
		}
	default:
		if fl.jsonOut {
			return printJSON(cfg)
		}
		if data, err := os.ReadFile(cfg.ConfigPath); err == nil {
			if mode == ui.ModeASCII {
				fmt.Print(string(data))
				return 0
			}
			rawLines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
			styled := make([]string, 0, len(rawLines))
			for _, ln := range rawLines {
				t := strings.TrimSpace(ln)
				if strings.HasPrefix(t, "#") {
					styled = append(styled, theme.Subtle.Render(ln))
				} else if strings.HasPrefix(t, "[") {
					styled = append(styled, theme.CyanBold.Render(ln))
				} else {
					styled = append(styled, ln)
				}
			}
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderTitledCard("macup config", state.ShortPath(cfg.ConfigPath), styled, w, 0, theme.Border, theme.BorderFg, theme), cols))
		} else {
			fmt.Printf("# No config file at %s yet (using built-in defaults).\n# Run 'macup config init' or 'macup config edit' to create one.\n\n%s", cfg.ConfigPath, config.DefaultTOML())
		}
		return 0
	}
}

func cmdLastOrReport(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	n := fl.lastN
	if n < 1 {
		n = 1
	}
	if len(fl.subArgs) > 0 {
		if parsed, err := strconv.Atoi(fl.subArgs[0]); err == nil && parsed >= 1 {
			n = parsed
		}
	}
	mode, iconRes, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)

	rec, err := store.LoadRun(n)
	if err != nil {
		if fl.jsonOut {
			return printJSON(map[string]any{"runs": 0, "record": nil})
		}
		if n == 1 {
			if legacy, lerr := os.ReadFile(store.LastSummaryPath()); lerr == nil && len(legacy) > 0 {
				fmt.Print(string(legacy))
				return 0
			}
			lines := []string{
				theme.Dim.Render("No macup runs recorded yet."),
				"",
				theme.Dim.Render("Preview updates  ") + theme.Cyan.Render("macup check"),
				theme.Dim.Render("Run full update  ") + theme.Cyan.Render("macup"),
			}
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabOverview, "macup report"), "0 runs", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		} else {
			fmt.Printf("No run #%d recorded (macup keeps the last %d).\n", n, store.RunsKeep)
		}
		return 0
	}
	if fl.jsonOut {
		return printJSON(rec)
	}
	if fl.md {
		fmt.Print(ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true}))
		return 0
	}

	staticRequested := fl.plain || fl.full || fl.noStay || fl.cardMode != "auto"
	canInteractive := mode != ui.ModeASCII && !staticRequested &&
		term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))

	if canInteractive {
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, false)
		defer sudoMgr.Stop()
		actions := buildReportActions(cfg, store, execRunner, brew, nil, sudoMgr, nil)
		actions.Standalone = true
		if n != 1 {
			actions.PersistRun = nil
		}
		tw, th, _ := term.GetSize(int(os.Stdout.Fd()))
		rm := ui.NewReportModel(rec, theme, tw, th, actions)
		prog := tea.NewProgram(rm, tea.WithAltScreen(), tea.WithMouseCellMotion())
		_, _ = prog.Run()
		return 0
	}

	card := ui.RenderReport(rec, ui.ReportOptions{
		Width:    w,
		Mode:     mode,
		Icons:    iconRes.Effective,
		Full:     fl.full,
		CardMode: fl.cardMode,
	})
	fmt.Print(ui.ShellMargin(card, cols))
	return 0
}

func cmdHistory(cfg *config.Config, store *state.Store, fl cliFlags) int {
	runs := store.LoadRecentRuns(0)
	if fl.jsonOut {
		type histRow struct {
			Number   int       `json:"n"`
			Start    time.Time `json:"start"`
			Result   string    `json:"result"`
			Duration int       `json:"duration_secs"`
			Changes  int       `json:"total_changes"`
			Warnings int       `json:"warnings"`
			Failures int       `json:"failures"`
		}
		out := make([]histRow, 0, len(runs))
		for i, r := range runs {
			out = append(out, histRow{
				Number: i + 1, Start: r.Start, Result: r.Result,
				Duration: r.DurationSec, Changes: r.TotalChanges,
				Warnings: len(r.Warnings), Failures: len(r.Failures),
			})
		}
		return printJSON(out)
	}
	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	if len(runs) == 0 {
		lines := []string{
			theme.Dim.Render("No macup runs recorded yet (dry-runs with 'macup check' are not saved to history)."),
			"",
			theme.Dim.Render("Start your first update  ") + theme.Cyan.Render("macup"),
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabHistory, "macup history"), "0 runs", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}
	if fl.md {
		fmt.Printf("# macup history (last %d runs)\n\n", len(runs))
		fmt.Println("| # | When | Result | Time | Changes | Issues |")
		fmt.Println("|---|---|---|---|---|---|")
		for i, rec := range runs {
			issues := "-"
			if len(rec.Failures) > 0 || len(rec.Warnings) > 0 {
				issues = fmt.Sprintf("%d fail, %d warn", len(rec.Failures), len(rec.Warnings))
			}
			fmt.Printf("| #%d | %s | %s | %s | %d | %s |\n",
				i+1, rec.Start.Format("2006-01-02 15:04"), rec.Result, ui.FormatDur(rec.DurationSec), rec.TotalChanges, issues)
		}
		return 0
	}

	ascii := theme.IsASCII()
	var lines []string
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%-4s  %-16s  %-11s  %-7s  %-8s  %s", "#", "When", "Result", "Time", "Changes", "Issues")))
	for i, rec := range runs {
		st := state.StatusOK
		if rec.Result == "failed" || rec.Result == "interrupted" {
			st = state.StatusFail
		} else if rec.Result == "warnings" {
			st = state.StatusWarn
		}
		g, gs := theme.StatusGlyph(st)
		issues := "-"
		if len(rec.Failures) > 0 || len(rec.Warnings) > 0 {
			issues = fmt.Sprintf("%d fail, %d warn", len(rec.Failures), len(rec.Warnings))
		}
		updSty := theme.Dim
		if rec.TotalChanges > 0 {
			updSty = theme.Green
		}
		lines = append(lines, fmt.Sprintf("%s  %-16s  %s %-9s %-7s  %s  %s",
			theme.Subtle.Render(ui.PadRightRunes(fmt.Sprintf("#%d", i+1), 4, ascii)),
			rec.Start.Format("2006-01-02 15:04"),
			gs.Render(g), ui.PadRightRunes(rec.Result, 9, ascii),
			ui.PadRightRunes(ui.FormatDur(rec.DurationSec), 7, ascii),
			updSty.Render(ui.PadRightRunes(fmt.Sprintf("%d", rec.TotalChanges), 8, ascii)),
			theme.Dim.Render(issues)))
	}
	lines = append(lines, "", theme.Dim.Render("Inspect any run: ")+theme.Cyan.Render("macup report 2")+
		theme.Dim.Render(ui.SanitizeText(" · Diff changes: ", ascii))+theme.Cyan.Render("macup diff --since 7d"))
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabHistory, "macup history"), fmt.Sprintf("last %d runs", len(runs)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}

func cmdProviders(cfg *config.Config, catalog []providers.ProviderInfo, fl cliFlags) int {
	if fl.jsonOut {
		return printJSON(catalog)
	}
	if fl.md {
		fmt.Println("# macup providers")
		fmt.Println("\n| ID | Status | Origin | Name |")
		fmt.Println("|---|---|---|---|")
		for _, p := range catalog {
			st := "dormant"
			if p.Active {
				st = "active"
			}
			origin := "built-in"
			if p.AutoDiscovered {
				origin = "auto-discovered"
			} else if p.Custom {
				origin = "config.toml"
			}
			fmt.Printf("| `%s` | %s | %s | %s |\n", p.ID, st, origin, p.Name)
		}
		return 0
	}

	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)
	activeN := 0
	for _, p := range catalog {
		if p.Active {
			activeN++
		}
	}
	var lines []string
	idColW := 22
	if ascii {
		idColW = 20
	}
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%s  %-10s  %-16s  %s", ui.PadRightRunes("ID", idColW, ascii), "Status", "Origin", "Name")))
	for _, p := range catalog {
		st := theme.Green.Render(ui.PadRightRunes("active", 10, ascii))
		if !p.Active {
			st = theme.Dim.Render(ui.PadRightRunes("dormant", 10, ascii))
		}
		origin := "built-in"
		if p.AutoDiscovered {
			origin = "auto-discovered"
		} else if p.Custom {
			origin = "config.toml"
		}
		idDisp := ui.IconPrefix(theme.Icons.Step(p.ID, state.LaneToolchains), p.ID)
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s",
			theme.Bold.Render(ui.PadRightRunes(idDisp, idColW, ascii)),
			st,
			theme.Dim.Render(ui.PadRightRunes(origin, 16, ascii)),
			p.Name))
	}
	lines = append(lines, "", theme.Dim.Render("Add any custom CLI or git repo via [[custom_steps]] in ~/.config/macup/config.toml (macup config edit)"))
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.LaneToolchains, "macup providers"), fmt.Sprintf("%d active · %d total", activeN, len(catalog)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}

func cmdList(cfg *config.Config, steps []*engine.Step, fl cliFlags) int {
	if fl.jsonOut {
		type stepItem struct {
			Index     int    `json:"n"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			ShortName string `json:"short"`
			Lane      string `json:"lane"`
			NeedsSudo bool   `json:"needs_sudo"`
		}
		out := make([]stepItem, 0, len(steps))
		for i, st := range steps {
			out = append(out, stepItem{Index: i + 1, ID: st.ID, Name: st.Name, ShortName: st.ShortName, Lane: string(st.Lane), NeedsSudo: st.NeedsSudo})
		}
		return printJSON(out)
	}
	mode, _, theme := resolveUI(cfg, fl)
	if mode == ui.ModeASCII {
		// Exact machine-friendly tabular format used by scripts and shell completion (sanitized against injection).
		for i, st := range steps {
			if !providers.IsValidBrewToken(st.ID) {
				continue
			}
			fmt.Printf("%2d  %-20s  %s\n", i+1, st.ID, ui.SanitizeText(st.Name, true))
		}
		return 0
	}
	cols := termWidth()
	w := ui.StaticWidth(cols)
	ic := theme.Icons
	var lines []string
	var lastLane state.Lane
	for i, st := range steps {
		if st.Lane != lastLane {
			if lastLane != "" {
				lines = append(lines, "")
			}
			lastLane = st.Lane
			lines = append(lines, theme.LaneHdr.Render(ui.IconPrefix(ic.Lane(st.Lane), st.Lane.Title())))
		}
		sudoTag := ""
		if st.NeedsSudo {
			sudoTag = "  " + theme.Yellow.Render(ui.IconPrefix(ic.Lock, "sudo"))
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  %s  %s%s",
			theme.Subtle.Render(fmt.Sprintf("%02d", i+1)),
			theme.Subtle.Render(ui.PadRightRunes(ic.Step(st.ID, st.Lane), 2, false)),
			theme.Cyan.Render(ui.PadRightRunes(st.ID, 20, false)),
			st.Name, sudoTag))
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(ic.TabSteps, "macup steps"), fmt.Sprintf("%d active", len(steps)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}

func cmdTouchID(cfg *config.Config, fl cliFlags) int {
	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	okGlyph, okSty := theme.StatusGlyph(state.StatusOK)

	doEnable := fl.enable
	doDisable := fl.disable
	for _, a := range fl.subArgs {
		switch a {
		case "enable", "--enable":
			doEnable = true
		case "disable", "--disable":
			doDisable = true
		}
	}
	if doEnable && doDisable {
		fmt.Fprintln(os.Stderr, "macup: cannot combine --enable and --disable")
		return 2
	}
	if doEnable {
		if runner.TouchIDEnabled(cfg.PAMDir) {
			fmt.Printf("%s Touch ID for sudo is already enabled (Touch ID first, password fallback).\n", okSty.Render(okGlyph))
			return 0
		}
		fmt.Println("Enabling Touch ID for sudo in /etc/pam.d/sudo_local (Touch ID first, password fallback)...")
		if err := runner.EnableTouchID(context.Background(), cfg.PAMDir, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't enable Touch ID: %v\n", err)
			return 1
		}
		fmt.Printf("%s Touch ID enabled! Next time macup (or sudo) needs admin auth, Touch ID will prompt first with password as fallback.\n", okSty.Render(okGlyph))
		if os.Getenv("TMUX") != "" {
			fmt.Println("  Note: inside tmux you may also want 'brew install pam-reattach'.")
		}
		return 0
	}
	if doDisable {
		if !runner.TouchIDEnabled(cfg.PAMDir) {
			fmt.Printf("%s Touch ID for sudo is already disabled.\n", okSty.Render(okGlyph))
			return 0
		}
		fmt.Println("Disabling Touch ID for sudo in /etc/pam.d/sudo_local...")
		if err := runner.DisableTouchID(context.Background(), cfg.PAMDir, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't disable Touch ID: %v\n", err)
			return 1
		}
		fmt.Printf("%s Touch ID disabled in /etc/pam.d/sudo_local.\n", okSty.Render(okGlyph))
		return 0
	}
	enabled := runner.TouchIDEnabled(cfg.PAMDir)
	if fl.jsonOut {
		return printJSON(map[string]any{
			"enabled":        enabled,
			"prefer_touchid": cfg.PreferTouchID,
			"pam_dir":        cfg.PAMDir,
			"enable_cmd":     "macup touchid --enable",
			"disable_cmd":    "macup touchid --disable",
		})
	}
	statusStr := theme.YellowB.Render("off")
	actionCmd := "macup touchid --enable"
	if enabled {
		statusStr = theme.GreenBold.Render("on (Touch ID first, password fallback)")
		actionCmd = "macup touchid --disable"
	}
	lines := []string{
		theme.Dim.Render("Status     ") + statusStr,
		theme.Dim.Render("Toggle     ") + theme.Cyan.Render(actionCmd),
		theme.Dim.Render("Safety     ") + "Writes /etc/pam.d/sudo_local safely (survives macOS updates)",
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TouchID, "macup touchid"), "sudo authentication", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}
