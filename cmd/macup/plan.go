package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// A missing check is distinct from a completed check with no pending items.
func loadCachedStatus(store *state.Store) (*state.PendingStatus, *state.RuleSet, error) {
	p, err := store.LoadPending()
	if os.IsNotExist(err) {
		p = &state.PendingStatus{}
	} else if err != nil {
		return nil, nil, err
	}
	rules, err := store.LoadRules()
	if err != nil {
		return nil, nil, err
	}
	return p, rules, nil
}

func cachedFindings(store *state.Store, now time.Time) (*state.PendingStatus, *triage.Projection, error) {
	p, rules, err := loadCachedStatus(store)
	if err != nil {
		return nil, nil, err
	}
	return p, triage.FromPending(p, rules, now), nil
}

func cmdPlan(cfg *config.Config, store *state.Store, fl cliFlags) int {
	now := time.Now()
	p, proj, err := cachedFindings(store, now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "macup plan:", err)
		return 1
	}
	ds, err := store.LoadDaemonState()
	if err != nil {
		fmt.Fprintln(os.Stderr, "macup plan:", err)
		return 1
	}
	items := proj.Recommendations(ds)
	alerts := append([]state.Alert{}, currentAlerts(cfg, store)...)
	ageReason := cfg.Team.CheckAgeReason(p.CheckedAt, now)
	unverified := []string{}
	if sec := proj.UnsnoozedSecurity(); sec != nil {
		unverified = append(unverified, sec.UnverifiedFormulae...)
	}
	if fl.jsonOut {
		return printJSON(map[string]any{
			"schema_version":  1,
			"last_checked":    p.CheckedAt,
			"age_warning":     ageReason,
			"incomplete":      proj.Incomplete,
			"recommendations": items,
			"alerts":          alerts,
			"coverage":        append([]string{}, proj.CoverageNotes()...),
			"snoozed":         len(proj.Snoozed()),

			"unverified_advisories": unverified,
		})
	}
	if p.CheckedAt.IsZero() {
		fmt.Println("No check time available. Run macup check to refresh.")
	} else {
		fmt.Printf("Last checked %s | %d pending | %d snoozed\n", p.CheckedAt.Local().Format("2006-01-02 15:04 -0700"), len(proj.Actionable()), len(proj.Snoozed()))
		if ageReason != "" {
			fmt.Println("Check time is stale or in the future. Run macup check to refresh.")
		}
	}
	if proj.Incomplete && !triage.OnlyUnconfirmed(proj.Sources) {
		fmt.Println("Partial results. Run macup check for a full plan.")
	}
	for _, note := range proj.CoverageNotes() {
		fmt.Println("Not covered: " + note)
	}
	for _, a := range alerts {
		label := "[HELD] "
		if a.Critical {
			label = "[REPAIR] "
		}
		fmt.Println("\n" + label + state.ToASCIIPlain(a.Line()))
	}
	for _, r := range items {
		version := ""
		if r.From != "" && r.To != "" {
			version = " " + r.From + " -> " + r.To
		} else if r.To != "" {
			version = " " + r.To
		}
		label := r.Name
		if r.Kind != "" && !strings.EqualFold(r.Kind, label) && r.Kind != triage.KindOther {
			label += " (" + r.Kind + ")"
		}
		fmt.Printf("\n[%s] %s%s | upgrade risk %s\n  %s\n  Impact: %s\n  Rollback: %s\n", strings.ToUpper(r.Priority), label, version, r.Risk, r.Advice, r.Impact, r.Rollback)
	}
	if len(items) > 0 {
		fmt.Println("\nBased on cached results. Check available backups with macup rollback --list.")
	}
	if len(unverified) > 0 {
		fmt.Println("\nFix unverified (HIGH/CRITICAL): " + state.ToASCIIPlain(unverifiedAdvisoryNote(unverified)))
	}
	return 0
}
