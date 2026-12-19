package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
)

// cmdStatus reads ~/.local/share/macup/pending.json, rules.json, and daemon-state.json
// without a network request or subprocess.
func cmdStatus(cfg *config.Config, store *state.Store, fl cliFlags) int {
	now := time.Now()
	p, rules, err := loadCachedStatus(store)
	if err != nil {
		if !fl.prompt && !fl.greeting {
			fmt.Fprintln(os.Stderr, "macup status:", err)
		}
		return 1
	}
	mode := cfg.Team.EffectiveMode(cfg.Schedule.Mode)
	if p.Mode == "" {
		p.Mode = mode
	}
	proj := triage.FromPending(p, rules, now)
	ageReason := cfg.Team.CheckAgeReason(p.CheckedAt, now)
	refresh := proj.Incomplete || ageReason != ""
	unsnoozed, snoozedCount := automate.ActionableFromProjection(proj)
	bd := proj.Breakdown()
	secHigh, macosKEV, macosCVEs, _, _, _ := proj.SecurityCounts()
	unsnoozedSec := proj.UnsnoozedSecurity()

	pView := *p
	pView.Incomplete = proj.Incomplete
	pView.SnoozedCount = snoozedCount
	pView.TotalPending = len(unsnoozed)
	pView.Security = unsnoozedSec

	// Ambient shell prompt badge: ↑N / ↑N! (^N / ^N! in --plain), excluding snoozed items.
	if fl.prompt {
		if badge := proj.PromptBadge(p.LastRollbackNote, fl.plain); badge != "" {
			fmt.Print(badge)
		}
		return 0
	}

	ds, err := store.LoadDaemonState()
	if err != nil {
		if !fl.greeting {
			fmt.Fprintln(os.Stderr, "macup status: cannot read quarantine state")
		}
		return 1
	}

	// Opt-in 1-line deduplicated shell greeting (<= 90 chars, 0 bytes if spotless or unchanged).
	if fl.greeting {
		line, hash := automate.BuildGreetingLine(p, rules, ds, now, fl.plain)
		if line == "" {
			return 0
		}
		if hash != "" && !fl.dryRun {
			show := false
			err := store.UpdateDaemonState(func(current *state.DaemonState) {
				if current.LastGreetingHash != hash {
					current.LastGreetingHash = hash
					current.LastGreetingAt = now
					show = true
				}
			})
			if err != nil {
				return 1
			}
			if !show {
				return 0
			}
		}
		fmt.Println(line)
		return 0
	}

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
		criticalCount := proj.CriticalCount()
		if p.LastRollbackNote != "" {
			criticalCount++
		}
		severity := "ok"
		switch {
		case criticalCount > 0:
			severity = "critical"
		case len(unsnoozed) > 0 || refresh:
			severity = "warn"
		case p.HasAutonomousActivity():
			severity = "info"
		}
		badge := proj.PromptBadge(p.LastRollbackNote, fl.plain)
		headline := "Up to date"
		updWord := "updates"
		if len(unsnoozed) == 1 {
			updWord = "update"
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
		case proj.Incomplete:
			headline = "Partial results. Run macup check."
		case refresh:
			headline = "Run macup check to refresh."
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
			"age_warning":     ageReason,
			"next_run":        nextRun,
			"rollback_note":   p.LastRollbackNote,
			"counts": map[string]int{
				"formulae":      bd.Formulae,
				"casks":         bd.Casks,
				"apps":          bd.Apps,
				"macos":         bd.MacOS,
				"clt":           bd.CLT,
				"mas":           bd.MAS,
				"deprecated":    bd.Deprecated,
				"snoozed":       snoozedCount,
				"prefetched":    p.PrefetchedCount,
				"staged":        len(p.StagedReady),
				"auto_applied":  len(p.AutoAppliedRecent),
				"security_high": secHigh,
				"macos_kev":     macosKEV,
				"macos_cves":    macosCVEs,
			},
			"items":           unsnoozed,
			"recommendations": proj.Recommendations(ds),
		}
		if unsnoozedSec != nil && !unsnoozedSec.IsEmpty() {
			payload["security"] = unsnoozedSec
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
		if refresh {
			fmt.Println("- Results need a refresh. Run `macup check`.")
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
			if !refresh {
				fmt.Println("- Up to date (0 unsnoozed actions pending)")
			} else {
				fmt.Println("- No pending actions in the cached results.")
			}
		} else {
			fmt.Printf("- **Pending:** %d (%d formulae, %d casks, %d apps, %d macOS, %d CLT)\n",
				len(unsnoozed), bd.Formulae, bd.Casks, bd.Apps, bd.MacOS, bd.CLT)
			if len(bd.MajorBumps) > 0 {
				fmt.Printf("- **Major bumps:** %s\n", ui.EscapeMarkdown(strings.Join(bd.MajorBumps, ", ")))
			}
			if len(bd.RunningApps) > 0 {
				fmt.Printf("- **Running apps:** %s\n", ui.EscapeMarkdown(strings.Join(bd.RunningApps, ", ")))
			}
			if unsnoozedSec != nil && !unsnoozedSec.IsEmpty() {
				sample := func(items []string, total int) string {
					label := ui.EscapeMarkdown(strings.Join(items, ", "))
					if total > len(items) {
						label += fmt.Sprintf(" and %d more", total-len(items))
					}
					return label
				}
				if len(unsnoozedSec.MacOSKEVs) > 0 {
					fmt.Printf("- **macOS KEV alert:** macOS %s patches %d actively exploited CVE(s) (%s)\n",
						ui.EscapeMarkdown(unsnoozedSec.MacOSLatest), macosKEV, sample(unsnoozedSec.MacOSKEVs, macosKEV))
				}
				if len(unsnoozedSec.HighFormulae) > 0 {
					fmt.Printf("- **Security fixes (HIGH/CRITICAL):** %s\n", sample(unsnoozedSec.HighFormulae, secHigh))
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
		Projection:  proj,
		Refresh:     refresh,
		Mode:        mode,
		AgentActive: mode != "off",
		NextRun:     nextStr,
		Now:         now,
	}, theme, w)
	fmt.Println()
	fmt.Println(ui.ShellMargin(card, cols))
	return 0
}
