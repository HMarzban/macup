package triage

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// unverifiedScan is a failed CVE lookup that found one HIGH advisory with no
// verified fix. unconfirmed says that was the only thing wrong with it.
func unverifiedScan(name string, unconfirmed bool, at time.Time) *state.PendingStatus {
	rec := unverifiedRecord()
	rec.Steps[0].FormulaVulns[0].Formula = name
	rec.Steps[0].Advisory = &state.SourceStatus{State: state.SourceFailed, Reason: "brew vulns did not finish"}
	if unconfirmed {
		rec.Steps[0].Advisory.Reason = "fix not confirmed for " + name
		rec.Steps[0].Advisory.Unconfirmed = []string{name}
	}
	return scanStatus(rec, at)
}

func unverifiedOf(p *state.PendingStatus) []string {
	if p.Security == nil {
		return nil
	}
	return p.Security.UnverifiedFormulae
}

func TestFailedLookupStillReportsTheUnverifiedAdvisoriesItFound(t *testing.T) {
	t.Parallel()
	for _, unconfirmed := range []bool{true, false} {
		first := Merge(nil, unverifiedScan("openssl@3", unconfirmed, mergeT0), MergeOpts{Now: mergeT0})
		if got := unverifiedOf(first); !slices.Equal(got, []string{"openssl@3"}) {
			t.Fatalf("unconfirmed=%v with an empty cache: %q", unconfirmed, got)
		}
		if first.Sources[state.SourceHomebrewSecurity].State != state.SourceFailed || !first.Incomplete {
			t.Fatalf("unconfirmed=%v must stay a failed lookup: %+v", unconfirmed, first.Sources)
		}
	}
}

func TestIncompleteLookupAddsToTheCachedUnverifiedAdvisories(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, unverifiedScan("curl", true, mergeT0), MergeOpts{Now: mergeT0})
	got := Merge(prev, unverifiedScan("openssl@3", false, mergeT1), MergeOpts{Now: mergeT1})
	if names := unverifiedOf(got); !slices.Equal(names, []string{"curl", "openssl@3"}) {
		t.Fatalf("incomplete lookup: %q", names)
	}
	if s := got.Sources[state.SourceHomebrewSecurity]; len(s.Unconfirmed) != 0 || s.Reason != "brew vulns did not finish" {
		t.Fatalf("kept the old reason: %+v", s)
	}
	// Only unconfirmed fixes: every formula was looked up, so curl is settled.
	got = Merge(got, unverifiedScan("openssl@3", true, mergeT1), MergeOpts{Now: mergeT1})
	if names := unverifiedOf(got); !slices.Equal(names, []string{"openssl@3"}) {
		t.Fatalf("lookup with unconfirmed fixes only: %q", names)
	}
}

// A listing that may be missing formulae cannot settle a cached advisory.
func TestUnconfirmedLookupOfAnIncompleteListDropsNothing(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, unverifiedScan("curl", true, mergeT0), MergeOpts{Now: mergeT0})
	fresh := unverifiedScan("openssl@3", true, mergeT1)
	fresh.Sources[state.SourceHomebrew] = state.SourceStatus{State: state.SourceFailed, Reason: "brew update failed"}
	if names := unverifiedOf(Merge(prev, fresh, MergeOpts{Now: mergeT1})); !slices.Equal(names, []string{"curl", "openssl@3"}) {
		t.Fatalf("names = %q", names)
	}
}

func TestUnverifiedAdvisoryBesideAVerifiedMinorFixIsReported(t *testing.T) {
	t.Parallel()
	rec := unverifiedRecord()
	fv := &rec.Steps[0].FormulaVulns[0]
	fv.FixAvailable, fv.MaxSeverity = true, state.SeverityLow
	fv.Vulnerabilities = append([]state.VulnEntry{{ID: "CVE-2026-2", Severity: state.SeverityLow}}, fv.Vulnerabilities...)
	if names := unverifiedOf(scanStatus(rec, mergeT0)); !slices.Equal(names, []string{"openssl@3"}) {
		t.Fatalf("names = %q", names)
	}
}

func TestUnconfirmedFixIsNotCalledAFailedCheck(t *testing.T) {
	t.Parallel()
	got := Merge(nil, unverifiedScan("openssl@3", true, mergeT0), MergeOpts{Now: mergeT0})
	notes := FromPending(got, nil, mergeT0).CoverageNotes()
	want := "Homebrew CVE check: fix not confirmed for openssl@3"
	if !slices.Contains(notes, want) {
		t.Fatalf("notes = %q, want %q", notes, want)
	}
	// A later failure for another reason must not keep the milder wording.
	got = Merge(got, unverifiedScan("openssl@3", false, mergeT1), MergeOpts{Now: mergeT1})
	notes = FromPending(got, nil, mergeT1).CoverageNotes()
	if !slices.ContainsFunc(notes, func(n string) bool {
		return strings.HasPrefix(n, "Homebrew CVE check failed: brew vulns did not finish")
	}) {
		t.Fatalf("notes = %q", notes)
	}
}

// With only unconfirmed fixes the lookup did run: its coverage and time are
// current, and running another check cannot change the answer.
func TestUnconfirmedLookupRefreshesCoverageAndTime(t *testing.T) {
	t.Parallel()
	before := unverifiedScan("curl", true, mergeT0)
	before.Sources[state.SourceHomebrewSecurity] = state.SourceStatus{
		State: state.SourceOK, CheckedAt: mergeT0, Skipped: 1, Uncovered: []string{"sqlite"}}
	prev := Merge(nil, before, MergeOpts{Now: mergeT0})
	got := Merge(prev, unverifiedScan("openssl@3", true, mergeT1), MergeOpts{Now: mergeT1})
	s := got.Sources[state.SourceHomebrewSecurity]
	if s.State != state.SourceFailed || !got.Incomplete {
		t.Fatalf("must stay a failed lookup: %+v", s)
	}
	if s.Skipped != 0 || len(s.Uncovered) != 0 || !s.CheckedAt.Equal(mergeT1) {
		t.Fatalf("coverage and time are stale: %+v", s)
	}
	if !OnlyUnconfirmed(got.Sources) {
		t.Fatalf("another check cannot confirm the fix: %+v", got.Sources)
	}
	other := Merge(got, unverifiedScan("openssl@3", false, mergeT1), MergeOpts{Now: mergeT1})
	if OnlyUnconfirmed(other.Sources) {
		t.Fatalf("a failed lookup is worth running again: %+v", other.Sources)
	}
	// An interrupted pass fails the sources that had completed.
	MarkScanAborted(got, "run was interrupted")
	if OnlyUnconfirmed(got.Sources) {
		t.Fatalf("interrupted results need a check: %+v", got.Sources)
	}
}
