package triage

import (
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// unverifiedRecord is a check that finds one advisory no offered upgrade is
// known to fix, and nothing to update.
func unverifiedRecord() *state.RunRecord {
	rec := emptyRecord()
	rec.Steps[0].FormulaVulns = []state.FormulaVuln{{Formula: "openssl@3", InstalledVer: "3.0.0", MaxSeverity: state.SeverityHigh,
		Vulnerabilities: []state.VulnEntry{{ID: "CVE-2026-1", Severity: state.SeverityHigh, FixUnverified: true}}}}
	return rec
}

func TestUnverifiedAdvisoryIsKeptButIsNotAPendingUpdate(t *testing.T) {
	t.Parallel()
	proj := FromRun(unverifiedRecord(), nil, mergeT0)
	got := proj.ToPendingStatus(PendingOpts{Mode: "check", CheckedAt: mergeT0})
	if got.Security == nil || !slices.Equal(got.Security.UnverifiedFormulae, []string{"openssl@3"}) {
		t.Fatalf("security = %+v", got.Security)
	}
	if got.TotalPending != 0 || len(got.Security.HighFormulae) != 0 {
		t.Fatalf("counted as a pending security update: %d %+v", got.TotalPending, got.Security)
	}
	back := FromPending(got, nil, mergeT0).UnsnoozedSecurity()
	if back == nil || !slices.Equal(back.UnverifiedFormulae, []string{"openssl@3"}) {
		t.Fatalf("after reading the cache: %+v", back)
	}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "openssl@3"), Until: mergeT0.Add(24 * time.Hour)})
	if sec := FromPending(got, rules, mergeT0).UnsnoozedSecurity(); sec != nil {
		t.Fatalf("a snoozed package is still shown: %+v", sec)
	}
}

func TestMergeKeepsUnverifiedAdvisoriesUntilTheyAreLookedUpAgain(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(unverifiedRecord(), mergeT0), MergeOpts{Now: mergeT0})
	if prev.Security == nil || len(prev.Security.UnverifiedFormulae) != 1 {
		t.Fatalf("first merge: %+v", prev.Security)
	}
	failed := emptyRecord()
	failed.Steps[0].Advisory = &state.SourceStatus{State: state.SourceFailed, Reason: "brew vulns failed"}
	got := Merge(prev, scanStatus(failed, mergeT1), MergeOpts{Now: mergeT1})
	if got.Security == nil || len(got.Security.UnverifiedFormulae) != 1 {
		t.Fatalf("dropped by a lookup that failed: %+v", got.Security)
	}
	clean := Merge(prev, scanStatus(emptyRecord(), mergeT1), MergeOpts{Now: mergeT1})
	if clean.Security != nil && len(clean.Security.UnverifiedFormulae) != 0 {
		t.Fatalf("kept after a clean lookup: %+v", clean.Security)
	}
}

func TestMergeKeepsUnverifiedAdvisoriesWhenMacOSReportingIsOff(t *testing.T) {
	t.Parallel()
	off := func(rec *state.RunRecord, lookup state.SourceState) *state.RunRecord {
		rec.SecurityChecksEnabled = false
		rec.Steps[0].Advisory = &state.SourceStatus{State: lookup}
		return rec
	}
	prev := Merge(nil, scanStatus(off(unverifiedRecord(), state.SourceOK), mergeT0), MergeOpts{Now: mergeT0})
	got := Merge(prev, scanStatus(off(emptyRecord(), state.SourceFailed), mergeT1), MergeOpts{Now: mergeT1})
	if got.Security == nil || len(got.Security.UnverifiedFormulae) != 1 {
		t.Fatalf("dropped by a lookup that failed: %+v", got.Security)
	}
}
