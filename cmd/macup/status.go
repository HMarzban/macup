package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// cmdStatus reads ~/.local/share/macup/pending.json, rules.json, and daemon-state.json
// in <1ms with zero network and zero subprocesses.
func cmdStatus(cfg *config.Config, store *state.Store, fl cliFlags) int {
	now := time.Now()
	p, err := store.LoadPending()
	if err != nil || p == nil {
		p = &state.PendingStatus{Mode: config.NormalizeScheduleMode(cfg.Schedule.Mode)}
	}
	rules, _ := store.LoadRules()
	ds, _ := store.LoadDaemonState()

	unsnoozed, snoozedCount := automate.FilterUnsnoozedActionable(p, rules, now)
	pView := *p
	pView.SnoozedCount = snoozedCount
	pView.TotalPending = len(unsnoozed)

	// Ambient shell prompt badge: ↑N / ↑N! (^N / ^N! in --plain), excluding snoozed items.
	if fl.prompt {
		if len(unsnoozed) == 0 && p.LastRollbackNote == "" {
			return 0
		}
		arrow := "↑"
		if fl.plain {
			arrow = "^"
		}
		bang := ""
		if p.LastRollbackNote != "" {
			bang = "!"
		} else {
			for _, it := range unsnoozed {
				if it.Critical {
					bang = "!"
					break
				}
			}
		}
		n := len(unsnoozed)
		if n == 0 && p.LastRollbackNote != "" {
			fmt.Printf("%s!", arrow)
			return 0
		}
		fmt.Printf("%s%d%s", arrow, n, bang)
		return 0
	}

	// Opt-in 1-line deduplicated shell greeting (<= 90 chars, 0 bytes if spotless or unchanged).
	if fl.greeting {
		line, hash := automate.BuildGreetingLine(p, rules, ds, now, fl.plain)
		if line == "" {
			return 0
		}
		if ds != nil && hash != "" {
			ds.LastGreetingHash = hash
			ds.LastGreetingAt = now
			_ = store.SaveDaemonState(ds)
		}
		fmt.Println(line)
		return 0
	}

	mode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
	nextRun := automate.NextScheduledRun(now, cfg.Schedule, ds)
	nextStr := ""
	if !nextRun.IsZero() && mode != "off" {
		if nextRun.After(now) {
			nextStr = nextRun.Format("15:04")
		} else {
			nextStr = "due now"
		}
	}

	if fl.jsonOut {
		return printJSON(map[string]any{
			"pending":         &pView,
			"unsnoozed_count": len(unsnoozed),
			"snoozed_count":   snoozedCount,
			"mode":            mode,
			"next_run":        nextRun,
		})
	}

	if fl.md {
		fmt.Printf("# macup status (%d pending)\n\n", len(unsnoozed))
		if p.CheckedAt.IsZero() && !p.HasAutonomousActivity() {
			fmt.Println("No cached status yet. Run `macup check` or `macup autopilot`.")
			return 0
		}
		if !p.CheckedAt.IsZero() {
			fmt.Printf("- **Checked:** %s (%s ago, mode `%s`)\n", p.CheckedAt.Format("2006-01-02 15:04"), humanAge(now.Sub(p.CheckedAt)), mode)
		}
		if p.SkippedReason != "" {
			fmt.Printf("- **Guard deferred:** %s\n", p.SkippedReason)
		}
		if p.HasAutonomousActivity() || p.PrefetchedCount > 0 {
			fmt.Println("\n## While You Worked")
			if len(p.AutoAppliedRecent) > 0 {
				var names []string
				for _, ch := range p.AutoAppliedRecent {
					if ch.Name != "" {
						names = append(names, ch.Name)
					} else {
						names = append(names, ch.Display)
					}
				}
				fmt.Printf("- **Silently updated:** %d (%s)\n", len(p.AutoAppliedRecent), strings.Join(names, ", "))
			}
			if len(p.StagedReady) > 0 {
				fmt.Printf("- **Staged for app quit:** %s\n", strings.Join(p.StagedReady, ", "))
			}
			if p.PrefetchedCount > 0 {
				fmt.Printf("- **Pre-warmed in cache:** %d (~%ds to apply)\n", p.PrefetchedCount, p.EstApplySec)
			}
			if p.LastRollbackNote != "" {
				fmt.Printf("- **Auto-rollback:** %s\n", p.LastRollbackNote)
			}
		}
		fmt.Println("\n## Needs Your Call")
		if len(unsnoozed) == 0 {
			fmt.Println("- Up to date (0 unsnoozed actions pending)")
		} else {
			fmt.Printf("- **Pending:** %d (%d formulae, %d casks, %d apps, %d macOS, %d CLT)\n",
				len(unsnoozed), len(p.OutdatedFormulae), len(p.OutdatedCasks), p.SparkleUpdates, p.MacOSUpdates, p.CLTUpdates)
			if len(p.MajorBumps) > 0 {
				fmt.Printf("- **Major bumps:** %s\n", strings.Join(p.MajorBumps, ", "))
			}
			if len(p.DeferredRunning) > 0 {
				fmt.Printf("- **Running apps:** %s\n", strings.Join(p.DeferredRunning, ", "))
			}
		}
		if snoozedCount > 0 {
			fmt.Printf("- **Snoozed:** %d\n", snoozedCount)
		}
		return 0
	}

	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	card := ui.RenderStatusCard(ui.StatusCardInput{
		Pending:     &pView,
		Rules:       rules,
		Mode:        mode,
		AgentActive: mode != "off",
		NextRun:     nextStr,
		Now:         now,
	}, theme, w)
	fmt.Println()
	fmt.Println(ui.ShellMargin(card, cols))
	return 0
}
