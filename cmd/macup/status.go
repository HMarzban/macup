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
		criticalCount := 0
		for _, it := range unsnoozed {
			if it.Critical {
				criticalCount++
			}
		}
		if p.LastRollbackNote != "" {
			criticalCount++
		}
		severity := "ok"
		switch {
		case criticalCount > 0:
			severity = "critical"
		case len(unsnoozed) > 0:
			severity = "warn"
		case p.HasAutonomousActivity():
			severity = "info"
		}
		badge := ""
		if len(unsnoozed) > 0 || p.LastRollbackNote != "" {
			bang := ""
			if criticalCount > 0 {
				bang = "!"
			}
			if len(unsnoozed) == 0 {
				badge = "↑!"
			} else {
				badge = fmt.Sprintf("↑%d%s", len(unsnoozed), bang)
			}
		}
		if unsnoozed == nil {
			unsnoozed = []automate.ActionableItem{}
		}
		headline := "Up to date"
		updWord := "updates"
		if len(unsnoozed) == 1 {
			updWord = "update"
		}
		secHigh, macosKEV, macosCVEs := 0, 0, 0
		if p.Security != nil {
			secHigh = len(p.Security.HighFormulae)
			macosKEV = len(p.Security.MacOSKEVs)
			macosCVEs = p.Security.MacOSCVECount
		}
		switch {
		case p.CheckedAt.IsZero() && !p.HasAutonomousActivity():
			headline = "Not checked yet"
		case p.LastRollbackNote != "":
			headline = "Auto-rollback: " + p.LastRollbackNote
		case macosKEV > 0:
			headline = fmt.Sprintf("%d actively exploited macOS CVE(s) + %d %s", macosKEV, len(unsnoozed), updWord)
		case secHigh > 0:
			headline = fmt.Sprintf("%d security fix(es) + %d %s", secHigh, len(unsnoozed), updWord)
		case len(unsnoozed) > 0 && p.PrefetchedCount > 0:
			headline = fmt.Sprintf("%d %s available (%d cached)", len(unsnoozed), updWord, p.PrefetchedCount)
		case len(unsnoozed) > 0:
			headline = fmt.Sprintf("%d %s available", len(unsnoozed), updWord)
		case len(p.AutoAppliedRecent) > 0:
			headline = fmt.Sprintf("%d silently updated", len(p.AutoAppliedRecent))
		}
		payload := map[string]any{
			"schema_version":  2,
			"pending":         &pView,
			"pending_count":   len(unsnoozed),
			"unsnoozed_count": len(unsnoozed),
			"critical_count":  criticalCount,
			"snoozed_count":   snoozedCount,
			"severity":        severity,
			"prompt_badge":    badge,
			"headline":        headline,
			"mode":            mode,
			"last_checked":    p.CheckedAt,
			"next_run":        nextRun,
			"rollback_note":   p.LastRollbackNote,
			"counts": map[string]int{
				"formulae":      len(p.OutdatedFormulae),
				"casks":         len(p.OutdatedCasks),
				"apps":          p.SparkleUpdates,
				"macos":         p.MacOSUpdates,
				"clt":           p.CLTUpdates,
				"deprecated":    p.DeprecatedCount,
				"snoozed":       snoozedCount,
				"prefetched":    p.PrefetchedCount,
				"staged":        len(p.StagedReady),
				"auto_applied":  len(p.AutoAppliedRecent),
				"security_high": secHigh,
				"macos_kev":     macosKEV,
				"macos_cves":    macosCVEs,
			},
			"items": unsnoozed,
		}
		if p.Security != nil && !p.Security.IsEmpty() {
			payload["security"] = p.Security
		}
		return printJSON(payload)
	}

	if fl.md {
		fmt.Printf("# macup status (%d pending)\n\n", len(unsnoozed))
		if p.CheckedAt.IsZero() && !p.HasAutonomousActivity() {
			fmt.Println("No cached status yet. Run `macup check` or `macup autopilot`.")
			return 0
		}
		if !p.CheckedAt.IsZero() {
			fmt.Printf("- **Checked:** %s (%s ago, mode `%s`)\n", p.CheckedAt.Format("2006-01-02 15:04"), ui.HumanAge(now.Sub(p.CheckedAt)), mode)
		}
		if p.SkippedReason != "" {
			fmt.Printf("- **Guard deferred:** %s\n", ui.EscapeMarkdown(p.SkippedReason))
		}
		if p.HasAutonomousActivity() || p.PrefetchedCount > 0 {
			fmt.Println("\n## While You Worked")
			if len(p.AutoAppliedRecent) > 0 {
				var names []string
				for _, ch := range p.AutoAppliedRecent {
					if ch.Name != "" {
						names = append(names, ui.EscapeMarkdown(ch.Name))
					} else {
						names = append(names, ui.EscapeMarkdown(ch.Display))
					}
				}
				fmt.Printf("- **Silently updated:** %d (%s)\n", len(p.AutoAppliedRecent), strings.Join(names, ", "))
			}
			if len(p.StagedReady) > 0 {
				fmt.Printf("- **Staged for app quit:** %s\n", ui.EscapeMarkdown(strings.Join(p.StagedReady, ", ")))
			}
			if p.PrefetchedCount > 0 {
				fmt.Printf("- **Pre-warmed in cache:** %d (~%ds to apply)\n", p.PrefetchedCount, p.EstApplySec)
			}
			if p.LastRollbackNote != "" {
				fmt.Printf("- **Auto-rollback:** %s\n", ui.EscapeMarkdown(p.LastRollbackNote))
			}
		}
		fmt.Println("\n## Needs Your Call")
		if len(unsnoozed) == 0 {
			fmt.Println("- Up to date (0 unsnoozed actions pending)")
		} else {
			fmt.Printf("- **Pending:** %d (%d formulae, %d casks, %d apps, %d macOS, %d CLT)\n",
				len(unsnoozed), len(p.OutdatedFormulae), len(p.OutdatedCasks), p.SparkleUpdates, p.MacOSUpdates, p.CLTUpdates)
			if len(p.MajorBumps) > 0 {
				fmt.Printf("- **Major bumps:** %s\n", ui.EscapeMarkdown(strings.Join(p.MajorBumps, ", ")))
			}
			if len(p.DeferredRunning) > 0 {
				fmt.Printf("- **Running apps:** %s\n", ui.EscapeMarkdown(strings.Join(p.DeferredRunning, ", ")))
			}
			if p.Security != nil && !p.Security.IsEmpty() {
				if len(p.Security.MacOSKEVs) > 0 {
					fmt.Printf("- **macOS KEV alert:** macOS %s patches %d actively exploited CVE(s) (%s)\n",
						ui.EscapeMarkdown(p.Security.MacOSLatest), len(p.Security.MacOSKEVs), ui.EscapeMarkdown(strings.Join(p.Security.MacOSKEVs, ", ")))
				}
				if len(p.Security.HighFormulae) > 0 {
					fmt.Printf("- **Security fixes (HIGH/CRITICAL):** %s\n", ui.EscapeMarkdown(strings.Join(p.Security.HighFormulae, ", ")))
				}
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
