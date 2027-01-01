package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

// Sanitize complete documents before rendering each line, keeping indentation
// and line breaks intact for configuration and legacy text reports.
func displayDocument(data []byte, plain bool) string {
	text := state.SanitizeMultilineText(string(data))
	if !plain {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = ui.SanitizeText(line, true)
	}
	return strings.Join(lines, "\n")
}

func cmdConfig(cfg *config.Config, fl cliFlags) int {
	sub := "show"
	if len(fl.subArgs) > 0 {
		sub = fl.subArgs[0]
	}
	mode, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	path := ui.StripTerminalControl(cfg.ConfigPath)
	if fl.plain {
		path = ui.SanitizeText(path, true)
	}
	shortPath := state.ShortPath(path)
	switch sub {
	case "path":
		fmt.Println(path)
		return 0
	case "init":
		if _, err := os.Stat(cfg.ConfigPath); err == nil {
			fmt.Printf("Config already exists at %s\n", shortPath)
			return 0
		}
		if err := state.CreateSafeAtomic(cfg.ConfigPath, []byte(config.DefaultTOML())); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't write %s: %v\n", cfg.ConfigPath, err)
			return 1
		}
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines := []string{
			gs.Render(g) + " Created " + theme.Cyan.Render(shortPath),
			theme.Dim.Render("Edit anytime with: ") + theme.Cyan.Render("macup config edit"),
		}
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard("macup config init", "TOML", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	case "edit":
		if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
			if werr := state.CreateSafeAtomic(cfg.ConfigPath, []byte(config.DefaultTOML())); werr != nil {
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
			// A missing file is valid on first run, but not after an edit.
			var saved *config.Config
			_, err := os.Stat(cfg.ConfigPath)
			if err == nil {
				saved, err = config.Load()
			}
			if err != nil {
				fg, fgs := theme.StatusGlyph(state.StatusFail)
				fmt.Fprintf(os.Stderr, "\n%s Invalid configuration in %s:\n  %s\n", fgs.Render(fg), shortPath, ui.SanitizeText(err.Error(), fl.plain))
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
			if warnings := configWarnings(saved); len(warnings) > 0 {
				wg, wgs := theme.StatusGlyph(state.StatusWarn)
				fmt.Printf("%s Saved %s. %s will have no effect:\n", wgs.Render(wg), shortPath, countOf(len(warnings), "setting", "settings"))
				for _, warning := range warnings {
					fmt.Printf("  %-23s %s\n", warning.Setting, warning.Problem)
				}
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return 0
				}
				fmt.Print("Edit again? [Y/n] ")
				ans, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
				ans = strings.TrimSpace(strings.ToLower(ans))
				if readErr == nil && (ans == "" || ans == "y" || ans == "yes" || ans == "e") {
					continue
				}
				return 0
			}
			og, ogs := theme.StatusGlyph(state.StatusOK)
			fmt.Printf("%s Saved and validated %s\n", ogs.Render(og), shortPath)
			return 0
		}
	default:
		if fl.jsonOut {
			return printJSON(cfg)
		}
		if data, err := os.ReadFile(cfg.ConfigPath); err == nil {
			doc := displayDocument(data, fl.plain)
			if mode == ui.ModeASCII {
				fmt.Print(doc)
				return 0
			}
			rawLines := strings.Split(strings.TrimRight(doc, "\n"), "\n")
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
			fmt.Println(ui.ShellMargin(ui.RenderTitledCard("macup config", shortPath, styled, w, 0, theme.Border, theme.BorderFg, theme), cols))
		} else {
			fmt.Printf("# No config file at %s yet (using built-in defaults).\n# Run 'macup config init' or 'macup config edit' to create one.\n\n%s", path, config.DefaultTOML())
		}
		return 0
	}
}

func cmdLastOrReport(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) (int, ui.RelaunchMode) {
	if fl.tab != "" {
		var probe ui.ReportModel
		if !probe.SetInitialTab(fl.tab) {
			fmt.Fprintf(os.Stderr, "macup report: unknown --tab %q (valid tabs: overview, changes, attention, steps, logs, apps, history)\n", fl.tab)
			return 1, ui.RelaunchNone
		}
	}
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
		// Asking for a run by number that is not there is an error.
		missing := 0
		if len(fl.subArgs) > 0 || n > 1 {
			missing = 1
		}
		if fl.jsonOut {
			return max(printJSON(map[string]any{"runs": 0, "record": nil}), missing), ui.RelaunchNone
		}
		if n == 1 {
			if legacy, lerr := state.ReadSafeFile(store.StateDir, filepath.Base(store.LastSummaryPath()), 8<<20); lerr == nil && len(legacy) > 0 {
				fmt.Print(displayDocument(legacy, fl.plain))
				return 0, ui.RelaunchNone
			}
			if fl.md {
				fmt.Println("# macup report\n\nNo macup runs recorded yet.")
				return missing, ui.RelaunchNone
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
		return missing, ui.RelaunchNone
	}
	if fl.jsonOut {
		return printJSON(rec), ui.RelaunchNone
	}
	staticRequested := fl.md || fl.plain || fl.full || fl.noStay || fl.cardMode != "auto"
	canInteractive := mode != ui.ModeASCII && !staticRequested &&
		term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))

	if canInteractive {
		code := runUnifiedTUI(ctx, cfg, store, execRunner, brew, unifiedTUIOptions{
			InitialReport: rec,
			InitialTab:    fl.tab,
			Fl:            fl,
			Mode:          mode,
			IconRes:       iconRes,
			Theme:         theme,
			Host:          readHostName(),
			MacOS:         readMacOSVersion(),
		})
		return code, ui.RelaunchNone
	}

	liveRules, _ := store.LoadRules()
	if fl.md {
		fmt.Print(ui.RenderReport(rec, ui.ReportOptions{Mode: ui.ModeMD, Rules: liveRules}))
		return 0, ui.RelaunchNone
	}
	card := ui.RenderReport(rec, ui.ReportOptions{
		Width:    w,
		Mode:     mode,
		Icons:    iconRes.Effective,
		Full:     fl.full,
		CardMode: fl.cardMode,
		Rules:    liveRules,
	})
	fmt.Print(ui.ShellMargin(card, cols))
	return 0, ui.RelaunchNone
}

func runReportProgram(ctx context.Context, rm ui.ReportModel, opts ...tea.ProgramOption) (int, ui.RelaunchMode) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0, ui.RelaunchNone
	}
	opts = append(append([]tea.ProgramOption(nil), opts...), tea.WithContext(ctx))
	prog := tea.NewProgram(rm, opts...)
	finalModel, err := prog.Run()
	if errors.Is(err, tea.ErrProgramKilled) || ctx.Err() != nil {
		return 0, ui.RelaunchNone
	}
	if fm, ok := finalModel.(ui.ReportModel); ok && fm.RelaunchMode() != ui.RelaunchNone {
		return 0, fm.RelaunchMode()
	}
	return 0, ui.RelaunchNone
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
		if fl.md {
			fmt.Println("# macup history\n\nNo macup runs recorded yet.")
			return 0
		}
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
		fmt.Printf("# macup history (%s)\n\n", lastRuns(len(runs)))
		fmt.Println("| # | When | Result | Time | Changes | Issues |")
		fmt.Println("|---|---|---|---|---|---|")
		for i, rec := range runs {
			issues := "-"
			if len(rec.Failures) > 0 || len(rec.Warnings) > 0 {
				issues = fmt.Sprintf("%d fail, %d warn", len(rec.Failures), len(rec.Warnings))
			}
			fmt.Printf("| #%d | %s | %s | %s | %d | %s |\n",
				i+1, rec.Start.Format("2006-01-02 15:04"), ui.EscapeMarkdownCell(rec.Result), ui.FormatDur(rec.DurationSec), rec.TotalChanges, issues)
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
	inspect := "macup report"
	if len(runs) > 1 {
		inspect += " 2" // the run before the last one
	}
	lines = append(lines, "", theme.Dim.Render("Inspect any run: ")+theme.Cyan.Render(inspect)+
		theme.Dim.Render(ui.SanitizeText(" · Diff changes: ", ascii))+theme.Cyan.Render("macup diff --since 7d"))
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabHistory, "macup history"), lastRuns(len(runs)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}

func providerStatusInfo(p providers.ProviderInfo) (status string, rank int) {
	if p.Disabled {
		return "disabled", 2
	}
	if p.Active {
		return "active", 0
	}
	return "dormant", 1
}

func providerStatus(p providers.ProviderInfo) string {
	s, _ := providerStatusInfo(p)
	return s
}

func providerLaneRank(l state.Lane) int {
	for i, known := range state.LaneOrder {
		if l == known {
			return i
		}
	}
	return len(state.LaneOrder)
}

func providerAutonomyLabel(a engine.Autonomy) string {
	switch a {
	case engine.AutonomySafe:
		return "safe"
	case engine.AutonomyIdleOnly:
		return "idle-only"
	default:
		return "interactive"
	}
}

func providerOrigin(p providers.ProviderInfo) string {
	if p.AutoDiscovered {
		return "auto-discovered"
	}
	if p.Custom {
		return "config.toml"
	}
	return "built-in"
}

func sortProviders(catalog []providers.ProviderInfo) []providers.ProviderInfo {
	out := make([]providers.ProviderInfo, len(catalog))
	copy(out, catalog)
	sort.SliceStable(out, func(i, j int) bool {
		_, ri := providerStatusInfo(out[i])
		_, rj := providerStatusInfo(out[j])
		if ri != rj {
			return ri < rj
		}
		li, lj := providerLaneRank(out[i].Lane), providerLaneRank(out[j].Lane)
		if li != lj {
			return li < lj
		}
		idi, idj := strings.ToLower(out[i].ID), strings.ToLower(out[j].ID)
		if idi != idj {
			return idi < idj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func cmdProviders(cfg *config.Config, catalog []providers.ProviderInfo, fl cliFlags) int {
	activeOnly := false
	for _, a := range fl.subArgs {
		switch a {
		case "--active":
			activeOnly = true
		case "-h", "--help":
			_, _, theme := resolveUI(cfg, fl)
			printSubcmdUsage("providers", theme)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "macup providers: unknown option %q (try 'macup providers --help')\n", a)
			return 2
		}
	}

	sorted := sortProviders(catalog)
	activeN, dormantN, disabledN := 0, 0, 0
	for _, p := range sorted {
		switch providerStatus(p) {
		case "active":
			activeN++
		case "disabled":
			disabledN++
		default:
			dormantN++
		}
	}

	items := sorted
	if activeOnly {
		items = make([]providers.ProviderInfo, 0, activeN)
		for _, p := range sorted {
			if p.Active && !p.Disabled {
				items = append(items, p)
			}
		}
	}

	if fl.jsonOut {
		type providerJSON struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Lane           string `json:"lane"`
			Status         string `json:"status"`
			Active         bool   `json:"active"`
			Disabled       bool   `json:"disabled"`
			AutoDiscovered bool   `json:"auto_discovered"`
			Autonomy       string `json:"autonomy"`
			Origin         string `json:"origin"`
		}
		out := make([]providerJSON, 0, len(items))
		for _, p := range items {
			out = append(out, providerJSON{
				ID:             p.ID,
				Name:           p.Name,
				Lane:           string(p.Lane),
				Status:         providerStatus(p),
				Active:         p.Active && !p.Disabled,
				Disabled:       p.Disabled,
				AutoDiscovered: p.AutoDiscovered,
				Autonomy:       providerAutonomyLabel(p.Autonomy),
				Origin:         providerOrigin(p),
			})
		}
		return printJSON(out)
	}
	if fl.md {
		fmt.Println("# macup providers")
		fmt.Println("\n| ID | Status | Autonomy | Origin | Name |")
		fmt.Println("|---|---|---|---|---|")
		for _, p := range items {
			fmt.Printf("| `%s` | %s | %s | %s | %s |\n",
				ui.EscapeMarkdownCell(p.ID),
				ui.EscapeMarkdownCell(providerStatus(p)),
				ui.EscapeMarkdownCell(providerAutonomyLabel(p.Autonomy)),
				ui.EscapeMarkdownCell(providerOrigin(p)),
				ui.EscapeMarkdownCell(p.Name))
		}
		return 0
	}

	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)
	iw := ui.CardInnerWidth(w, theme)
	showOrigin := iw >= 88

	var lines []string
	idColW := 20
	if ascii {
		idColW = 18
	}
	originHdr := ""
	if showOrigin {
		originHdr = fmt.Sprintf("%-15s  ", "Origin")
	}
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%s  %-8s  %-11s  %s%s",
		ui.PadRightRunes("ID", idColW, ascii), "Status", "Autonomy", originHdr, "Name")))
	if len(items) == 0 && activeOnly {
		lines = append(lines, theme.Dim.Render("No active providers detected on this Mac (omit --active to view all)."))
	}
	for _, p := range items {
		stText := providerStatus(p)
		stSty := theme.Dim
		switch stText {
		case "active":
			stSty = theme.Green
		case "disabled":
			stSty = theme.Yellow
		}
		stCell := stSty.Render(ui.PadRightRunes(stText, 8, ascii))

		autText := providerAutonomyLabel(p.Autonomy)
		autSty := theme.Dim
		switch p.Autonomy {
		case engine.AutonomySafe:
			autSty = theme.Green
		case engine.AutonomyIdleOnly:
			autSty = theme.Cyan
		}
		autCell := autSty.Render(ui.PadRightRunes(autText, 11, ascii))

		idText := ui.SanitizeText(p.ID, ascii)
		idDisp := ui.IconPrefix(theme.Icons.Step(p.ID, p.Lane), idText)
		nameText := ui.SanitizeText(p.Name, ascii)
		originCol := ""
		if showOrigin {
			originCol = theme.Dim.Render(ui.PadRightRunes(providerOrigin(p), 15, ascii)) + "  "
		}
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s%s",
			theme.Bold.Render(ui.PadRightRunes(idDisp, idColW, ascii)),
			stCell,
			autCell,
			originCol,
			nameText))
	}
	lines = append(lines,
		"",
		theme.Dim.Render(`Disable a step via disable_steps = ["<id>"] in config.toml`),
		theme.Dim.Render("Add custom tools via [[custom_steps]] (macup config edit)"),
	)

	sep := " · "
	if ascii {
		sep = " | "
	}
	meta := fmt.Sprintf("%d active%s%d total", activeN, sep, len(sorted))
	if activeOnly {
		meta = fmt.Sprintf("%d active (of %d total)", activeN, len(sorted))
	} else if disabledN > 0 {
		meta = fmt.Sprintf("%d active%s%d dormant%s%d disabled", activeN, sep, dormantN, sep, disabledN)
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.LaneToolchains, "macup providers"), meta, lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}

// completionGroups are the group names --only completion may offer.
var completionGroups = []string{"brew", "python", "node", "go", "jvm", "ruby", "rust", "k8s", "editors", "shell", "docker", "apps", "macos", "clean"}

// listCompletions prints the --only values that select something on this Mac.
func listCompletions(steps []*engine.Step, catalog []providers.ProviderInfo) int {
	for _, g := range completionGroups {
		if len(matchOnlyToken(g, steps, catalog)) > 0 {
			fmt.Println(g)
		}
	}
	for _, st := range steps {
		if providers.IsValidBrewToken(st.ID) && !slices.Contains(completionGroups, st.ID) {
			fmt.Println(st.ID)
		}
	}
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

func lastRuns(n int) string {
	if n == 1 {
		return "last run"
	}
	return fmt.Sprintf("last %d runs", n)
}

// countOf is a number with the noun that agrees with it.
func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
