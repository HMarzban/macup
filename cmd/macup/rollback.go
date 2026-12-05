package main

import (
	"context"
	"fmt"
	"os"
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
	cols := termWidth()
	w := ui.StaticWidth(cols)
	okG, okSty := theme.StatusGlyph(state.StatusOK)
	okMark := okSty.Render(okG)

	// 1. Prune expired rollback manifests and APFS CoW backup directories.
	if pruneMode {
		if fl.dryRun {
			recs := store.ListRollbacks()
			exp := 0
			for _, rec := range recs {
				if (!rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt)) || rec.Status == "pruned" {
					exp++
				}
			}
			fmt.Printf("Would prune %d expired rollback snapshot(s).\n", exp)
			return 0
		}
		pruned := store.PruneExpiredRollbacks(now)
		if fl.jsonOut {
			return printJSON(map[string]any{"pruned": pruned})
		}
		fmt.Printf("%s Pruned %d expired rollback snapshot(s).\n", okMark, pruned)
		return 0
	}

	// 2. Un-quarantine a package from the 3-strike circuit breaker.
	if unquarantine != "" {
		ds, _ := store.LoadDaemonState()
		cleared := false
		for _, k := range []string{
			strings.ToLower(unquarantine),
			state.RuleKey("formula", unquarantine),
			state.RuleKey("cask", unquarantine),
		} {
			if ds.ClearQuarantine(k) {
				cleared = true
			}
		}
		if cleared {
			_ = store.SaveDaemonState(ds)
		}
		if fl.jsonOut {
			return printJSON(map[string]any{"package": unquarantine, "cleared": cleared})
		}
		if cleared {
			fmt.Printf("%s Cleared quarantine for %s.\n", okMark, unquarantine)
		} else {
			fmt.Printf("No quarantine entry found for %s.\n", unquarantine)
		}
		return 0
	}

	records := store.ListRollbacks()
	ds, _ := store.LoadDaemonState()
	quarantined := ds.ActiveQuarantined(now)

	// 3. Default / --list view.
	if listMode || (!lastMode && targetPkg == "") {
		if fl.jsonOut {
			return printJSON(map[string]any{
				"snapshots":   records,
				"quarantined": quarantined,
			})
		}
		if fl.md {
			fmt.Printf("# macup rollback (%d snapshots)\n\n", len(records))
			if len(records) == 0 {
				fmt.Println("No rollback snapshots recorded yet.")
				fmt.Printf("\n%s\n", rollbackScopeHint)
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
		return 0
	}

	// 4. Find target reversible snapshot (--last or <pkg>).
	var target *state.RollbackRecord
	for _, rec := range records {
		if rec.Status != "active" && rec.Status != "intent" && rec.Status != "failed" {
			continue
		}
		if lastMode {
			target = rec
			break
		}
		if strings.EqualFold(rec.Name, targetPkg) {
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

	if fl.dryRun {
		fmt.Printf("Would roll back %s %s (%s -> %s) offline.\n", target.Kind, target.Name, target.NewVer, target.OldVer)
		return 0
	}

	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup rollback: Homebrew not found")
		return 1
	}

	releaseLock, lockErr := acquireExecLock(store)
	if lockErr != nil {
		fmt.Fprintf(os.Stderr, "macup rollback %s: %v\n", target.Name, lockErr)
		return 1
	}
	defer releaseLock()

	var rbErr error
	if target.Kind == "cask" {
		rbErr = automate.RollbackCask(ctx, r, store, brew.Prefix, target.AppDir, target, force)
	} else {
		rbErr = automate.RollbackFormula(ctx, r, store, brew.Prefix, brew.Bin, target, !noPin)
	}
	if rbErr != nil {
		fmt.Fprintf(os.Stderr, "macup rollback %s: %v\n", target.Name, rbErr)
		return 1
	}

	_ = store.InvalidatePlan()
	snoozed := snoozeRolledBackCask(store, target)
	if p, err := store.LoadPending(); err == nil && p != nil {
		p.LastRollbackNote = fmt.Sprintf("%s restored to %s", target.Name, target.OldVer)
		_ = store.SavePending(p)
	}
	if fl.jsonOut {
		return printJSON(target)
	}
	fmt.Printf("%s Rolled back %s %s (%s -> %s) offline.\n", okMark, target.Kind, target.Name, target.NewVer, target.OldVer)
	if snoozed {
		fmt.Printf("  Snoozed %s %s so future runs skip this version (clear in macup report or rules.json).\n", target.Name, target.NewVer)
	}
	return 0
}

// snoozeRolledBackCask records an IgnoreVersion snooze for rec.NewVer on manual cask
// rollback (mirroring `brew pin` for formulae) so the next run won't immediately re-upgrade.
func snoozeRolledBackCask(store *state.Store, rec *state.RollbackRecord) bool {
	if store == nil || rec == nil || rec.Kind != "cask" || strings.TrimSpace(rec.NewVer) == "" {
		return false
	}
	rs, err := store.LoadRules()
	if err != nil || rs == nil {
		rs = state.NewRuleSet()
	}
	rs.SetSnooze(state.SnoozeRule{
		Key:           state.RuleKey("cask", rec.Name),
		IgnoreVersion: strings.TrimSpace(rec.NewVer),
		CreatedAt:     time.Now(),
	})
	return store.SaveRules(rs) == nil
}
