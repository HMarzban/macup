package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

const rollbackScopeHint = "Offline rollback covers Homebrew formulae and eligible pure-.app casks only."

// Formula snapshots are Homebrew's own old kegs, so the 7 days are not guaranteed.
const rollbackLimitHint = "A formula snapshot is lost if brew cleanup or a later upgrade removes the old version."

// markUnavailableSnapshots returns copies of records with those that can no
// longer be restored marked, and why. Nothing is saved.
func markUnavailableSnapshots(prefix string, records []*state.RollbackRecord) ([]*state.RollbackRecord, map[string]string) {
	reasons := map[string]string{}
	shown := slices.Clone(records)
	for i, rec := range shown {
		if reason := automate.SnapshotUnavailableReason(prefix, rec); reason != "" {
			reasons[rec.ID] = reason
			marked := *rec
			marked.Status = "unavailable"
			shown[i] = &marked
		} else if rec.Unverified() {
			marked := *rec
			marked.Status = "unverified"
			shown[i] = &marked
		}
	}
	return shown, reasons
}

// confirmRollbackLast asks before rollback --last restores a package. Only an
// explicit yes counts.
func confirmRollbackLast(rec *state.RollbackRecord, pin bool, in io.Reader, out io.Writer) bool {
	note := ""
	switch {
	case rec.Kind == "formula" && pin:
		note = " It will be pinned."
	case rec.Kind == "cask":
		note = " This version of the update will then be skipped."
	}
	_, _ = fmt.Fprintf(out, "Restore %s %s -> %s?%s [y/N] ", state.SanitizeSingleLine(rec.Name),
		state.SanitizeSingleLine(rec.NewVer), state.SanitizeSingleLine(rec.OldVer), note)
	answer, _ := bufio.NewReader(in).ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

// Clearing quarantine must not race a scheduled run that checkpoints its own map.
func clearQuarantine(store *state.Store, keys ...string) (bool, error) {
	release, err := acquireExecLock(store)
	if err != nil {
		return false, err
	}
	defer release()
	cleared := false
	err = store.UpdateDaemonState(func(ds *state.DaemonState) {
		for _, k := range keys {
			if ds.ClearQuarantine(k) {
				cleared = true
			}
		}
	})
	return cleared && err == nil, err
}

// rollbackCompletions prints the packages that still have a snapshot to restore.
func rollbackCompletions(store *state.Store) int {
	records, _ := store.LoadRollbacks()
	seen := map[string]bool{}
	for _, rec := range records {
		if !rec.CanRestore() {
			continue
		}
		name := rec.Name
		if rec.Kind == "formula" {
			name = automate.RollbackFormulaToken(name)
		}
		if providers.IsValidBrewToken(name) && !seen[name] {
			seen[name] = true
			fmt.Println(name)
		}
	}
	return 0
}

// cmdRollback inspects, prunes, un-quarantines, or executes offline rollbacks of
// Homebrew formulae (Cellar offline relink) and pure-.app casks (APFS CoW swap).
func cmdRollback(ctx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	listMode := fl.list
	pruneMode := fl.prune
	lastMode := fl.last
	force := fl.force
	unquarantine := strings.TrimSpace(fl.unquarantine)
	noPin := false
	var targetPkg string

	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "--list" || a == "list":
			listMode = true
		case a == "--prune" || a == "prune":
			pruneMode = true
		case a == "--last" || a == "last":
			lastMode = true
		case a == "--force":
			force = true
		case a == "--no-pin":
			noPin = true
		case a == "--unquarantine" || strings.HasPrefix(a, "--unquarantine="):
			if val, ok := consumeFlagVal(fl.subArgs, &i, "--unquarantine"); ok {
				unquarantine = strings.TrimSpace(val)
			}
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "macup rollback: unknown option %q (try 'macup rollback --help')\n", a)
			return 2
		default:
			if targetPkg == "" {
				targetPkg = strings.TrimSpace(a)
			}
		}
	}

	now := time.Now()
	_, _, theme := resolveUI(cfg, fl)
	display := state.SanitizeSingleLine
	if theme.IsASCII() {
		display = state.ToASCIIPlain
	}
	cols := termWidth()
	w := ui.StaticWidth(cols)
	okG, okSty := theme.StatusGlyph(state.StatusOK)
	okMark := okSty.Render(okG)

	// 1. Prune expired rollback manifests and APFS CoW backup directories.
	if pruneMode {
		if !fl.dryRun {
			release, err := acquireExecLock(store)
			if err != nil {
				fmt.Fprintln(os.Stderr, "macup rollback:", err)
				return 1
			}
			defer release()
		}
		pruned, err := store.PruneRollbacks(now, fl.dryRun)
		if err != nil {
			fmt.Fprintln(os.Stderr, "macup rollback: cannot safely prune snapshots")
			return 1
		}
		if fl.dryRun {
			if fl.jsonOut {
				return printJSON(map[string]any{"dry_run": true, "would_prune": pruned})
			}
			fmt.Printf("Would prune %d expired rollback snapshot(s).\n", pruned)
			return 0
		}
		if fl.jsonOut {
			return printJSON(map[string]any{"pruned": pruned})
		}
		fmt.Printf("%s Pruned %d expired rollback snapshot(s).\n", okMark, pruned)
		return 0
	}

	// 2. Un-quarantine a package from the 3-strike circuit breaker.
	if unquarantine != "" {
		if fl.dryRun {
			if fl.jsonOut {
				return printJSON(map[string]any{"package": unquarantine, "cleared": false, "dry_run": true})
			}
			fmt.Printf("Would clear any quarantine for %s.\n", display(unquarantine))
			return 0
		}
		cleared, err := clearQuarantine(store, unquarantine,
			state.RuleKey("formula", unquarantine), state.RuleKey("cask", unquarantine))
		if err != nil {
			fmt.Fprintln(os.Stderr, "macup rollback: cannot clear quarantine:", err)
			return 1
		}
		if fl.jsonOut {
			return printJSON(map[string]any{"package": unquarantine, "cleared": cleared})
		}
		if cleared {
			fmt.Printf("%s Cleared quarantine for %s.\n", okMark, display(unquarantine))
		} else {
			fmt.Printf("No quarantine entry found for %s.\n", display(unquarantine))
		}
		return 0
	}

	// Keep selection and restore under the same lock. An upgrade can otherwise
	// finish between reading --last and applying the selected snapshot.
	listMode = listMode || (!lastMode && targetPkg == "")
	if !listMode && !fl.dryRun {
		release, err := acquireExecLock(store)
		if err != nil {
			fmt.Fprintln(os.Stderr, "macup rollback:", err)
			return 1
		}
		defer release()
	}
	records, inventoryErr := store.LoadRollbacks()
	if inventoryErr != nil && lastMode && !listMode {
		fmt.Fprintln(os.Stderr, "macup rollback: cannot identify the latest snapshot. Review readable snapshots with 'macup rollback --list'.")
		return 1
	}
	if inventoryErr != nil {
		fmt.Fprintln(os.Stderr, "macup rollback: some snapshots could not be read")
	}

	// 3. Default / --list view.
	if listMode {
		ds, err := store.LoadDaemonState()
		if err != nil {
			fmt.Fprintln(os.Stderr, "macup rollback:", err)
			return 1
		}
		quarantined := ds.ActiveQuarantined(now)
		prefix := ""
		if brew != nil {
			prefix = brew.Prefix
		}
		shown, unavailable := markUnavailableSnapshots(prefix, records)
		if fl.jsonOut {
			return printJSON(map[string]any{
				"snapshots":   records,
				"quarantined": quarantined,
				"unavailable": unavailable,
			})
		}
		records = shown
		if fl.md {
			fmt.Printf("# macup rollback (%d snapshots)\n\n", len(records))
			if len(records) == 0 {
				fmt.Println("No rollback snapshots recorded yet.")
				fmt.Printf("\n%s\n%s\n", rollbackScopeHint, rollbackLimitHint)
				return 0
			}
			fmt.Println("| Package | Version | Kind | Status |")
			fmt.Println("|---|---|---|---|")
			for _, rec := range records {
				fmt.Printf("| `%s` | `%s -> %s` | %s | %s |\n",
					ui.EscapeMarkdownCell(rec.Name),
					ui.EscapeMarkdownCell(rec.NewVer),
					ui.EscapeMarkdownCell(rec.OldVer),
					ui.EscapeMarkdownCell(rec.Kind),
					ui.EscapeMarkdownCell(rec.Status))
			}
			return 0
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderRollbackCard(records, quarantined, theme, w), cols))
		if len(records) == 0 {
			fmt.Println(ui.ShellMargin(" "+theme.Dim.Render(rollbackScopeHint), cols))
		}
		fmt.Println(ui.ShellMargin(" "+theme.Dim.Render(rollbackLimitHint), cols))
		return 0
	}

	// 4. Find target reversible snapshot (--last or <pkg>).
	var target *state.RollbackRecord
	for _, rec := range records {
		if !rec.CanRestore() {
			continue
		}
		if lastMode || strings.EqualFold(rec.Name, targetPkg) ||
			(rec.Kind == "formula" && strings.EqualFold(automate.RollbackFormulaToken(rec.Name), targetPkg)) {
			target = rec
			break
		}
	}
	if target == nil {
		if lastMode {
			fmt.Fprintf(os.Stderr, "macup rollback: no active rollback snapshot available (%s)\n", rollbackScopeHint)
		} else {
			fmt.Fprintf(os.Stderr, "macup rollback: no active rollback snapshot found for %q (run 'macup rollback --list'; %s)\n", targetPkg, rollbackScopeHint)
		}
		return 1
	}

	if target.Kind == "formula" && automate.RollbackFormulaToken(target.Name) == "" {
		fmt.Fprintln(os.Stderr, "macup rollback: invalid formula name in snapshot")
		return 1
	}
	if fl.dryRun {
		prefix := ""
		if brew != nil {
			prefix = brew.Prefix
		}
		err := automate.RollbackRefusal(prefix, target, force)
		if err == nil {
			err = automate.RunningRefusal(ctx, realRunner(r), target, force)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup rollback %s: %s\n", display(target.Name), display(err.Error()))
			return 1
		}
		if fl.jsonOut {
			return printJSON(map[string]any{"dry_run": true, "snapshot": target})
		}
		fmt.Printf("Would roll back %s %s (%s -> %s) offline.\n", target.Kind, display(target.Name), display(target.NewVer), display(target.OldVer))
		return 0
	}

	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup rollback: Homebrew not found")
		return 1
	}

	// --last picks the package for you, so say which one before restoring it.
	// Scripts keep working: nothing is asked without a terminal.
	if lastMode && !fl.yes && !fl.jsonOut && isInteractiveTTYFn() && !confirmRollbackLast(target, !noPin, os.Stdin, os.Stdout) {
		fmt.Println("Nothing was changed.")
		return 0
	}

	tx := newCLITxManager(cfg, store, r, nil, brew, nil, false)
	rbRes := tx.Rollback(ctx, automate.RollbackReq{
		Record:         target,
		ForceIfRunning: force,
		PinFormula:     !noPin,
		SnoozeCask:     true,
	})
	if rbRes.Err != nil {
		fmt.Fprintf(os.Stderr, "macup rollback %s: %s\n", display(target.Name), display(rbRes.Err.Error()))
		return 1
	}
	if err := store.MarkRolledBack(target); err != nil {
		fmt.Fprintln(os.Stderr, "macup rollback: history still lists the update:", display(err.Error()))
	}

	if fl.jsonOut {
		return printJSON(target)
	}
	fmt.Printf("%s Rolled back %s %s (%s -> %s) offline.\n", okMark, target.Kind, display(target.Name), display(target.NewVer), display(target.OldVer))
	if target.Error != "" {
		fmt.Fprintln(os.Stderr, "macup rollback:", display(target.Error))
	}
	if target.Kind == "formula" && !noPin && target.Error == "" {
		fmt.Println("  " + manualPinNote(display(target.Name), display(target.OldVer)))
	}
	if rbRes.SnoozedCask {
		fmt.Printf("  Snoozed %s %s so future runs skip this version (clear in macup report or rules.json).\n", display(target.Name), display(target.NewVer))
	}
	return 0
}

func manualPinNote(name, version string) string {
	return fmt.Sprintf("Pinned %s at %s: it will not be upgraded until you run `brew unpin %s`.", name, version, name)
}
