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
	"golang.org/x/term"
)

type statusSnapshot struct {
	now          time.Time
	mode         string
	p            *state.PendingStatus
	pView        state.PendingStatus
	proj         *triage.Projection
	ds           *state.DaemonState
	ageReason    string
	refresh      bool
	unsnoozed    []automate.ActionableItem
	snoozedCount int
	bd           triage.PendingBreakdown
	secHigh      int
	macosKEV     int
	macosCVEs    int
	unsnoozedSec *state.PendingSecurity
	nextRun      time.Time
	nextStr      string
	agentWarning string
}

// checkWouldHelp reports whether to suggest running a check.
func (s statusSnapshot) checkWouldHelp() bool {
	return s.ageReason != "" || !triage.OnlyUnconfirmed(s.proj.Sources)
}

func buildStatusSnapshot(cfg *config.Config, p *state.PendingStatus, proj *triage.Projection, ds *state.DaemonState, mode string, now time.Time) statusSnapshot {
	ageReason := cfg.Team.CheckAgeReason(p.CheckedAt, now)
	refresh := proj.Incomplete || ageReason != ""
	unsnoozed, snoozedCount := automate.ActionableFromProjection(proj)
	secHigh, macosKEV, macosCVEs, _, _, _ := proj.SecurityCounts()
	unsnoozedSec := proj.UnsnoozedSecurity()

	pView := *p
	pView.Incomplete = proj.Incomplete
	pView.SnoozedCount = snoozedCount
	pView.TotalPending = len(unsnoozed)
	pView.Security = unsnoozedSec

	nextRun := automate.NextScheduledRun(now, cfg.Schedule, ds)
	nextStr := ""
	if !nextRun.IsZero() && mode != "off" {
		if nextRun.After(now) {
			nextStr = nextRun.Format("15:04")
		} else {
			nextStr = "due now"
		}
	}

	return statusSnapshot{
		now:          now,
		mode:         mode,
		p:            p,
		pView:        pView,
		proj:         proj,
		ds:           ds,
		ageReason:    ageReason,
		refresh:      refresh,
		unsnoozed:    unsnoozed,
		snoozedCount: snoozedCount,
		bd:           proj.Breakdown(),
		secHigh:      secHigh,
		macosKEV:     macosKEV,
		macosCVEs:    macosCVEs,
		unsnoozedSec: unsnoozedSec,
		nextRun:      nextRun,
		nextStr:      nextStr,
	}
}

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
	p.Alerts = currentAlerts(cfg, store)
	mode := cfg.Team.EffectiveMode(cfg.Schedule.Mode)
	// pending.json records "manual" or "check" after a run; views report the
	// configured mode.
	p.Mode = mode
	proj := triage.FromPending(p, rules, now)
	warning := cfg.Team.CheckAgeReason(p.CheckedAt, now)
	proj.Stale = warning != ""
	if warning == "" && proj.Incomplete {
		warning = "partial check"
	}

	// Ambient shell prompt badge: ↑N / ↑N! (^N / ^N! in --plain), excluding snoozed items.
	if fl.prompt {
		return printStatusPrompt(proj, promptNote(p), fl.plain)
	}

	ds, err := store.LoadDaemonState()
	if err != nil {
		if !fl.greeting {
			fmt.Fprintln(os.Stderr, "macup status:", err)
		}
		return 1
	}

	proj.ApplyQuarantine(ds)

	// Opt-in 1-line deduplicated shell greeting (<= 90 chars, 0 bytes if spotless or unchanged).
	if fl.greeting {
		return printStatusGreeting(store, p, rules, ds, now, fl, warning)
	}

	snap := buildStatusSnapshot(cfg, p, proj, ds, mode, now)
	if mode != "off" {
		if warn := automate.AgentBinaryWarning(); warn != "" {
			snap.agentWarning = warn + " (run: macup schedule install)"
		}
	}
	switch {
	case fl.jsonOut:
		return printStatusJSON(&snap, fl.plain)
	case fl.md:
		return printStatusMarkdown(&snap)
	default:
		return printStatusCard(cfg, fl, &snap)
	}
}

// promptNote is what turns the prompt badge into a warning: a rollback, or
// something broken.
func promptNote(p *state.PendingStatus) string {
	if a, ok := criticalAlert(p.Alerts); ok && p.LastRollbackNote == "" {
		return a.Line()
	}
	return p.LastRollbackNote
}

func printStatusPrompt(proj *triage.Projection, lastRollbackNote string, plain bool) int {
	if badge := proj.PromptBadge(lastRollbackNote, plain); badge != "" {
		fmt.Print(badge)
	}
	return 0
}

// greetingOnTerminal reports whether someone can see the greeting. Hidden shells
// also source .zshrc and must not use it up.
var greetingOnTerminal = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }

func printStatusGreeting(store *state.Store, p *state.PendingStatus, rules *state.RuleSet, ds *state.DaemonState, now time.Time, fl cliFlags, warning string) int {
	line, hash := automate.BuildGreetingLine(p, rules, ds, now, fl.plain, warning)
	if line == "" {
		return 0
	}
	if hash != "" && !fl.dryRun && greetingOnTerminal() {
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

func printStatusJSON(s *statusSnapshot, plain bool) int {
	criticalCount := s.proj.CriticalCount()
	if s.p.LastRollbackNote != "" {
		criticalCount++
	}
	alerts := s.p.Alerts
	if alerts == nil {
		alerts = []state.Alert{}
	}
	for _, a := range alerts {
		if a.Critical {
			criticalCount++
		}
	}
	severity := "ok"
	switch {
	case criticalCount > 0:
		severity = "critical"
	case len(s.unsnoozed) > 0 || s.refresh || len(alerts) > 0:
		severity = "warn"
	case s.p.HasAutonomousActivity():
		severity = "info"
	}
	badge := s.proj.PromptBadge(promptNote(s.p), plain)
	headline := "Up to date"
	ready, cached := s.bd.Total, min(s.p.PrefetchedCount, s.bd.Total)
	updWord := "updates"
	if ready == 1 {
		updWord = "update"
	}
	switch {
	case s.p.CheckedAt.IsZero() && !s.p.HasAutonomousActivity():
		headline = "Not checked yet"
	case s.p.LastRollbackNote != "":
		headline = "Auto-rollback: " + s.p.LastRollbackNote
	case s.macosKEV > 0:
		headline = fmt.Sprintf("%d actively exploited macOS CVE(s) + %d %s", s.macosKEV, ready, updWord)
	case s.secHigh > 0:
		headline = fmt.Sprintf("%d HIGH/CRITICAL fix(es) + %d %s", s.secHigh, ready, updWord)
	case ready > 0 && cached > 0:
		headline = fmt.Sprintf("%d %s available (%d cached)", ready, updWord, cached)
	case ready > 0:
		headline = fmt.Sprintf("%d %s available", ready, updWord)
	case s.proj.Incomplete && s.checkWouldHelp():
		headline = "Partial results. Run macup check."
	case s.proj.Incomplete:
		headline = "Partial results"
	case s.refresh:
		headline = "Run macup check to refresh."
	case len(s.p.AutoAppliedRecent) > 0:
		headline = fmt.Sprintf("%d silently updated", len(s.p.AutoAppliedRecent))
	}
	failed := s.bd.Failed
	if failed == nil {
		failed = []string{}
	}
	if len(failed) > 0 {
		note := "failed to update: " + strings.Join(failed, ", ")
		if headline == "Up to date" {
			headline = note
		} else {
			headline += "; " + note
		}
	}
	switch {
	case len(s.proj.Sources[state.SourceHomebrewSecurity].Unconfirmed) > 0 &&
		s.proj.Sources[state.SourceMacOSSecurity].State != state.SourceFailed:
		headline += " (security fix not confirmed)"
	case s.proj.SecurityUnverified():
		headline += " (security check failed)"
	}
	// Something broken outranks what is waiting to be updated.
	if a, ok := criticalAlert(alerts); ok {
		headline = a.Line()
	} else if len(alerts) > 0 && len(s.unsnoozed) == 0 {
		headline = alerts[0].Line()
	}
	coverage := s.proj.CoverageNotes()
	if coverage == nil {
		coverage = []string{}
	}
	payload := map[string]any{
		"schema_version":  2,
		"pending":         &s.pView,
		"pending_count":   len(s.unsnoozed),
		"unsnoozed_count": len(s.unsnoozed),
		"critical_count":  criticalCount,
		"snoozed_count":   s.snoozedCount,
		"severity":        severity,
		"prompt_badge":    badge,
		"headline":        headline,
		"mode":            s.mode,
		"last_checked":    s.p.CheckedAt,
		"age_warning":     s.ageReason,
		"next_run":        s.nextRun,
		"rollback_note":   s.p.LastRollbackNote,
		"alerts":          alerts,
		"failed":          failed,
		"counts": map[string]int{
			"formulae":      s.bd.Formulae,
			"casks":         s.bd.Casks,
			"apps":          s.bd.Apps,
			"macos":         s.bd.MacOS,
			"clt":           s.bd.CLT,
			"mas":           s.bd.MAS,
			"deprecated":    s.bd.Deprecated,
			"failed":        len(failed),
			"snoozed":       s.snoozedCount,
			"prefetched":    s.p.PrefetchedCount,
			"staged":        len(s.p.StagedReady),
			"auto_applied":  len(s.p.AutoAppliedRecent),
			"security_high": s.secHigh,
			"macos_kev":     s.macosKEV,
			"macos_cves":    s.macosCVEs,
		},
		"agent_warning":   s.agentWarning,
		"coverage":        coverage,
		"items":           automate.ActionableItems(triage.FoldUnnamed(s.proj.Actionable())),
		"recommendations": s.proj.Recommendations(s.ds),
	}
	if s.unsnoozedSec != nil && !s.unsnoozedSec.IsEmpty() {
		payload["security"] = s.unsnoozedSec
	}
	return printJSON(payload)
}

func printStatusMarkdown(s *statusSnapshot) int {
	fmt.Printf("# macup status (%d pending)\n\n", len(s.unsnoozed))
	if len(s.p.Alerts) > 0 {
		fmt.Println("## Needs Attention")
		for _, a := range s.p.Alerts {
			fmt.Printf("- %s\n", ui.EscapeMarkdown(a.Line()))
		}
		fmt.Println()
	}
	if s.p.CheckedAt.IsZero() && !s.p.HasAutonomousActivity() {
		if s.agentWarning != "" {
			fmt.Printf("Warning: %s\n\n", ui.EscapeMarkdown(s.agentWarning))
		}
		fmt.Println("No cached status yet. Run `macup check` or `macup autopilot`.")
		return 0
	}
	if !s.p.CheckedAt.IsZero() {
		fmt.Printf("- **Checked:** %s (%s ago, mode `%s`)\n", s.p.CheckedAt.Format("2006-01-02 15:04"), ui.HumanAge(s.now.Sub(s.p.CheckedAt)), s.mode)
	}
	if s.refresh && s.checkWouldHelp() {
		fmt.Println("- Results need a refresh. Run `macup check`.")
	}
	if s.agentWarning != "" {
		fmt.Printf("- **Warning:** %s\n", ui.EscapeMarkdown(s.agentWarning))
	}
	if s.p.SkippedReason != "" {
		fmt.Printf("- **Guard deferred:** %s\n", ui.EscapeMarkdown(s.p.SkippedReason))
	}
	cached := min(s.p.PrefetchedCount, s.bd.Total)
	if s.p.HasAutonomousActivity() || cached > 0 {
		fmt.Println("\n## While You Worked")
		if len(s.p.AutoAppliedRecent) > 0 {
			var names []string
			for _, ch := range s.p.AutoAppliedRecent {
				if ch.Name != "" {
					names = append(names, ui.EscapeMarkdown(ch.Name))
				} else {
					names = append(names, ui.EscapeMarkdown(ch.Display))
				}
			}
			fmt.Printf("- **Silently updated:** %d (%s)\n", len(s.p.AutoAppliedRecent), strings.Join(names, ", "))
		}
		if len(s.p.StagedReady) > 0 {
			fmt.Printf("- **Staged for app quit:** %s\n", ui.EscapeMarkdown(strings.Join(s.p.StagedReady, ", ")))
		}
		if cached > 0 {
			fmt.Printf("- **Pre-warmed in cache:** %d (~%ds to apply)\n", cached, s.p.EstApplySec)
		}
		if s.p.LastRollbackNote != "" {
			fmt.Printf("- **Auto-rollback:** %s\n", ui.EscapeMarkdown(s.p.LastRollbackNote))
		}
	}
	fmt.Println("\n## Needs Your Call")
	if len(s.unsnoozed) == 0 {
		if !s.refresh && len(s.p.Alerts) == 0 {
			fmt.Println("- Up to date (0 unsnoozed actions pending)")
		} else {
			fmt.Println("- No pending actions in the cached results.")
		}
	} else {
		if len(s.bd.Failed) > 0 {
			fmt.Printf("- **Failed to update:** %s (see `macup report`)\n", ui.EscapeMarkdown(strings.Join(s.bd.Failed, ", ")))
		}
		if s.bd.Total > 0 {
			other := ""
			if n := s.bd.Total - s.bd.Formulae - s.bd.Casks - s.bd.Apps - s.bd.MacOS - s.bd.CLT; n > 0 {
				other = fmt.Sprintf(", %d other", n)
			}
			fmt.Printf("- **Pending:** %d (%d formulae, %d casks, %d apps, %d macOS, %d CLT%s)\n",
				s.bd.Total, s.bd.Formulae, s.bd.Casks, s.bd.Apps, s.bd.MacOS, s.bd.CLT, other)
		}
		if len(s.bd.MajorBumps) > 0 {
			fmt.Printf("- **Major bumps:** %s\n", ui.EscapeMarkdown(strings.Join(s.bd.MajorBumps, ", ")))
		}
		if len(s.bd.RunningApps) > 0 {
			fmt.Printf("- **Running apps:** %s\n", ui.EscapeMarkdown(strings.Join(s.bd.RunningApps, ", ")))
		}
		if s.unsnoozedSec != nil && !s.unsnoozedSec.IsEmpty() {
			sample := func(items []string, total int) string {
				label := ui.EscapeMarkdown(strings.Join(items, ", "))
				if total > len(items) {
					label += fmt.Sprintf(" and %d more", total-len(items))
				}
				return label
			}
			if len(s.unsnoozedSec.MacOSKEVs) > 0 {
				fmt.Printf("- **macOS KEV alert:** macOS %s patches %d actively exploited CVE(s) (%s)\n",
					ui.EscapeMarkdown(s.unsnoozedSec.MacOSLatest), s.macosKEV, sample(s.unsnoozedSec.MacOSKEVs, s.macosKEV))
			}
			if len(s.unsnoozedSec.HighFormulae) > 0 {
				fmt.Printf("- **Security fixes (HIGH/CRITICAL):** %s\n", sample(s.unsnoozedSec.HighFormulae, s.secHigh))
			}
		}
	}
	if s.unsnoozedSec != nil && len(s.unsnoozedSec.UnverifiedFormulae) > 0 {
		fmt.Printf("- **Fix unverified (HIGH/CRITICAL):** %s\n", ui.EscapeMarkdown(unverifiedAdvisoryNote(s.unsnoozedSec.UnverifiedFormulae)))
	}
	if s.snoozedCount > 0 {
		fmt.Printf("- **Snoozed:** %d\n", s.snoozedCount)
	}
	if notes := s.proj.CoverageNotes(); len(notes) > 0 {
		fmt.Println("\n## Not Covered")
		for _, note := range notes {
			fmt.Printf("- %s\n", ui.EscapeMarkdown(note))
		}
	}
	return 0
}

func printStatusCard(cfg *config.Config, fl cliFlags, s *statusSnapshot) int {
	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	card := ui.RenderStatusCard(ui.StatusCardInput{
		Pending:     &s.pView,
		Projection:  s.proj,
		Refresh:     s.refresh,
		Mode:        s.mode,
		AgentActive: s.mode != "off" && agentInstalled(),
		NextRun:     s.nextStr,
		Now:         s.now,
	}, theme, w)
	fmt.Println()
	fmt.Println(ui.ShellMargin(card, cols))
	if s.agentWarning != "" {
		fmt.Println()
		fmt.Println(ui.ShellMargin(theme.YellowB.Render("Warning   ")+ui.SanitizeText(s.agentWarning, theme.IsASCII()), cols))
	}
	if s.unsnoozedSec != nil && len(s.unsnoozedSec.UnverifiedFormulae) > 0 {
		fmt.Println()
		fmt.Println(ui.ShellMargin(theme.YellowB.Render("Security  ")+ui.SanitizeText("fix unverified: "+unverifiedAdvisoryNote(s.unsnoozedSec.UnverifiedFormulae), theme.IsASCII()), cols))
	}
	return 0
}

// unverifiedAdvisoryNote says what is known about advisories no offered upgrade
// is verified to fix.
func unverifiedAdvisoryNote(names []string) string {
	return strings.Join(names, ", ") + " (upgrading is not verified to fix the advisory)"
}

// agentInstalled reports whether the background agent's plist exists, without
// asking launchd: status has to stay instant.
func agentInstalled() bool {
	_, err := os.Stat(automate.PlistPath())
	return err == nil
}
