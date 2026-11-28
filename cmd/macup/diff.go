package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func cmdDiff(store *state.Store, fl cliFlags) int {
	runs := store.LoadRecentRuns(0)
	if len(runs) == 0 {
		fmt.Println("No macup v4 runs recorded yet.")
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
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(diff)
		return 0
	}
	if fl.md {
		fmt.Print(ui.RenderDiffMarkdown(diff))
		return 0
	}

	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	fmt.Println()
	fmt.Println(ui.RenderDiffCard(diff, title, termWidth()-1, true, theme))
	return 0
}
