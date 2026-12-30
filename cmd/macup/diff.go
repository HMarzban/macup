package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func cmdDiff(cfg *config.Config, store *state.Store, fl cliFlags) int {
	runs := store.LoadRecentRuns(0)
	if len(runs) == 0 {
		none := state.ComputeRunDiff(nil, 1, 1)
		if fl.jsonOut {
			return printJSON(none)
		}
		if fl.md {
			fmt.Print(ui.RenderDiffMarkdown(none))
			return 0
		}
		_, _, theme := resolveUI(cfg, fl)
		cols := termWidth()
		w := ui.StaticWidth(cols)
		lines := []string{
			theme.Dim.Render("No macup runs recorded yet."),
			"",
			theme.Dim.Render("Preview updates  ") + theme.Cyan.Render("macup check"),
			theme.Dim.Render("Run full update  ") + theme.Cyan.Render("macup"),
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabChanges, "macup diff"), "0 runs", lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}

	var diff state.RunDiff
	title := ""

	switch {
	case fl.since != "":
		dur, err := state.ParseSinceDuration(fl.since)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup diff: %v\n", err)
			return 2
		}
		diff = state.ComputeRunDiffSince(runs, dur, time.Now())
		title = fmt.Sprintf("macup diff · Last %s (%d runs)", fl.since, diff.RunCount)
	case len(fl.subArgs) >= 2:
		a, err1 := strconv.Atoi(fl.subArgs[0])
		b, err2 := strconv.Atoi(fl.subArgs[1])
		if err1 != nil || err2 != nil || a < 1 || b < 1 {
			fmt.Fprintln(os.Stderr, "macup diff: expected positive run numbers, e.g. 'macup diff 1 4' or 'macup diff --since 7d'")
			return 2
		}
		diff = state.ComputeRunDiff(runs, a, b)
	case len(fl.subArgs) == 1:
		n, err := strconv.Atoi(fl.subArgs[0])
		if err != nil || n < 1 {
			fmt.Fprintln(os.Stderr, "macup diff: expected a positive run number or --since 7d")
			return 2
		}
		diff = state.ComputeRunDiff(runs, 1, n)
	default:
		toIdx := 2
		if len(runs) < 2 {
			toIdx = 1
		}
		diff = state.ComputeRunDiff(runs, 1, toIdx)
	}

	if fl.jsonOut {
		return printJSON(diff)
	}
	if fl.md {
		fmt.Print(ui.RenderDiffMarkdown(diff))
		return 0
	}

	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderDiffCard(diff, title, w, true, theme), cols))
	sep := ui.SanitizeText("  ·  ", theme.IsASCII())
	hint := "  " + theme.Subtle.Render("more: ") + theme.Cyan.Render("macup diff --since 7d") +
		theme.Subtle.Render(sep) + theme.Cyan.Render("macup history") +
		theme.Subtle.Render(sep) + theme.Cyan.Render("macup report")
	fmt.Println(ui.ShellMargin(hint, cols))
	return 0
}
