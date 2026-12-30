package triage

import (
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// A package held back because of a snoozed dependency or dependent is still
// waiting: only the packages the user snoozed are left out of the pending list.
func TestSnoozedNeighbourDoesNotSnoozeTheUpdate(t *testing.T) {
	now := time.Now()
	rules := state.NewRuleSet()
	for _, name := range []string{"toybase", "toytop"} {
		rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", name), Until: now.Add(time.Hour)})
	}
	deferred := func(name, reason string) state.DeferredCask {
		return state.DeferredCask{Cask: name, Kind: "formula", Old: "1.0", New: "1.1", Reason: reason}
	}
	rec := &state.RunRecord{Steps: []state.StepRecord{{
		ID: "brew-upgrade",
		DeferredCasks: []state.DeferredCask{
			deferred("toybase", "snoozed by user rule"),
			deferred("toytop", "snoozed by user rule"),
			deferred("toyapp", "upgrading it would also change toybase (snoozed)"),
			deferred("toydep", "upgrading it would also change toytop (snoozed)"),
		},
		FormulaVulns: []state.FormulaVuln{{
			Formula: "toyapp", InstalledVer: "1.0", FixedInVersion: "1.1", FixAvailable: true, MaxSeverity: state.SeverityHigh,
			Vulnerabilities: []state.VulnEntry{{ID: "CVE-2026-0001", Severity: state.SeverityHigh}},
		}},
	}}}

	first := FromRun(rec, rules, now).ToPendingStatus(PendingOpts{CheckedAt: now})
	// What status and plan read back.
	cached := FromPending(first, rules, now)

	var waiting []string
	for _, it := range cached.Actionable() {
		waiting = append(waiting, it.Name)
		if it.Name == "toyapp" && !it.HasHighCVE {
			t.Error("toyapp lost its high CVE flag")
		}
	}
	slices.Sort(waiting)
	if !slices.Equal(waiting, []string{"toyapp", "toydep"}) {
		t.Errorf("pending = %v, want toyapp and toydep", waiting)
	}
	if first.TotalPending != 2 || first.SnoozedCount != 2 || len(cached.Snoozed()) != 2 {
		t.Errorf("pending %d, snoozed %d (%d read back), want 2 and 2", first.TotalPending, first.SnoozedCount, len(cached.Snoozed()))
	}
}
