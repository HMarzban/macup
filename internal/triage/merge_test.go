package triage

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

var (
	mergeT0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	mergeT1 = mergeT0.Add(24 * time.Hour)
)

// mergeRecord is a check in which every source finds one item.
func mergeRecord() *state.RunRecord {
	return &state.RunRecord{
		DryRun: true, Result: "ok", SecurityChecksEnabled: true, SelectedSteps: 5, TotalSteps: 5,
		Steps: []state.StepRecord{
			{ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusOK,
				Details:      []string{"formula curl: 8.1.0 -> 8.2.0", "cask iterm2: 3.4.0 -> 3.5.0"},
				FormulaVulns: []state.FormulaVuln{{Formula: "curl", InstalledVer: "8.1.0", FixAvailable: true, FixedInVersion: "8.2.0", MaxSeverity: state.SeverityCritical}}},
			{ID: "apps-audit", Status: state.StatusWarn, SparkleUpdates: []state.SparkleUpdate{{AppName: "Raycast", Current: "1.80", Latest: "1.81"}}},
			{ID: "macos-updates", Status: state.StatusWarn, MacOSUpdates: []state.MacOSUpdate{{Name: "macOS Tahoe", Version: "26.4.1"}}},
			{ID: "mas", Status: state.StatusOK, PendingUpdates: 1, Details: []string{"Keynote (14.1)"}},
			{ID: "npm-global", Status: state.StatusOK},
		},
	}
}

// emptyRecord is a check in which every source completed and found nothing.
func emptyRecord() *state.RunRecord {
	rec := mergeRecord()
	for i := range rec.Steps {
		rec.Steps[i] = state.StepRecord{ID: rec.Steps[i].ID, Status: state.StatusOK}
	}
	return rec
}

func scanStatus(rec *state.RunRecord, at time.Time) *state.PendingStatus {
	rec.End = at
	return FromRun(rec, nil, at).ToPendingStatus(PendingOpts{Mode: "check", CheckedAt: at})
}

func skipSteps(rec *state.RunRecord, summary string, ids ...string) *state.RunRecord {
	for i := range rec.Steps {
		if len(ids) == 0 || slices.Contains(ids, rec.Steps[i].ID) {
			rec.Steps[i] = state.StepRecord{ID: rec.Steps[i].ID, Status: state.StatusSkip, Summary: summary}
			rec.SelectedSteps--
		}
	}
	return rec
}

func entryNames(p *state.PendingStatus) []string {
	var out []string
	for _, e := range p.Entries {
		out = append(out, e.Kind+":"+e.Name)
	}
	slices.Sort(out)
	return out
}

func findEntry(p *state.PendingStatus, kind, name string) *state.PendingEntry {
	for i := range p.Entries {
		if p.Entries[i].Kind == kind && p.Entries[i].Name == name {
			return &p.Entries[i]
		}
	}
	return nil
}

func TestMergeKeepsWhatAScanDidNotCover(t *testing.T) {
	t.Parallel()
	all := []string{"app:Raycast", "cask:iterm2", "formula:curl", "macos:macOS", "mas:Keynote (14.1)"}

	cases := []struct {
		name           string
		fresh          func() *state.RunRecord
		resolved       []state.Change
		disabled       []string
		want           []string
		wantStates     map[string]state.SourceState
		wantIncomplete bool
		wantCheckedAt  time.Time
	}{
		{
			name:          "full clean run clears everything",
			fresh:         emptyRecord,
			want:          nil,
			wantStates:    map[string]state.SourceState{"homebrew": "ok", "apps": "ok", "macos": "ok", "mas": "ok"},
			wantCheckedAt: mergeT1,
		},
		{
			name: "--only one tool keeps every other finding",
			fresh: func() *state.RunRecord {
				return skipSteps(emptyRecord(), "not selected", "brew-upgrade", "apps-audit", "macos-updates", "mas")
			},
			want:          all,
			wantStates:    map[string]state.SourceState{"homebrew": "ok", "apps": "ok", "macos": "ok", "mas": "ok"},
			wantCheckedAt: mergeT0,
		},
		{
			name: "deselected apps step keeps only the apps finding",
			fresh: func() *state.RunRecord {
				return skipSteps(emptyRecord(), "not selected", "apps-audit")
			},
			want:          []string{"app:Raycast"},
			wantStates:    map[string]state.SourceState{"homebrew": "ok", "apps": "ok"},
			wantCheckedAt: mergeT0,
		},
		{
			name: "interrupted run keeps everything",
			fresh: func() *state.RunRecord {
				rec := skipSteps(emptyRecord(), "cancelled", "apps-audit", "macos-updates", "mas", "npm-global")
				rec.Steps[0] = state.StepRecord{ID: "brew-upgrade", Status: state.StatusFail, Summary: "interrupted"}
				rec.Result = "interrupted"
				return rec
			},
			want:           all,
			wantStates:     map[string]state.SourceState{"homebrew": "failed", "apps": "failed", "macos": "failed", "mas": "failed"},
			wantIncomplete: true,
			wantCheckedAt:  mergeT0,
		},
		{
			name: "incomplete brew listing keeps brew findings",
			fresh: func() *state.RunRecord {
				rec := emptyRecord()
				rec.Steps[0] = state.StepRecord{ID: "brew-upgrade", Status: state.StatusWarn, Incomplete: true}
				return rec
			},
			want:           []string{"cask:iterm2", "formula:curl"},
			wantStates:     map[string]state.SourceState{"homebrew": "failed", "apps": "ok"},
			wantIncomplete: true,
			wantCheckedAt:  mergeT0,
		},
		{
			name: "upgraded packages leave even when the source failed",
			fresh: func() *state.RunRecord {
				rec := emptyRecord()
				rec.Steps[0] = state.StepRecord{ID: "brew-upgrade", Status: state.StatusWarn, Incomplete: true}
				return rec
			},
			resolved:       []state.Change{{Group: "Formulae", Name: "curl", Old: "8.1.0", New: "8.2.0"}},
			want:           []string{"cask:iterm2"},
			wantIncomplete: true,
			wantCheckedAt:  mergeT0,
		},
		{
			name: "a source turned off in config drops its findings",
			fresh: func() *state.RunRecord {
				return skipSteps(emptyRecord(), "not selected", "apps-audit")
			},
			disabled:      []string{"apps"},
			want:          nil,
			wantStates:    map[string]state.SourceState{"apps": "not_checked"},
			wantCheckedAt: mergeT1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prev := Merge(nil, scanStatus(mergeRecord(), mergeT0), MergeOpts{Now: mergeT0})
			got := Merge(prev, scanStatus(tc.fresh(), mergeT1), MergeOpts{Now: mergeT1, Resolved: tc.resolved, Disabled: tc.disabled})
			if names := entryNames(got); !slices.Equal(names, tc.want) {
				t.Errorf("entries = %v, want %v", names, tc.want)
			}
			for src, want := range tc.wantStates {
				if got.Sources[src].State != want {
					t.Errorf("source %s = %+v, want %s", src, got.Sources[src], want)
				}
			}
			if got.Incomplete != tc.wantIncomplete {
				t.Errorf("incomplete = %v, want %v", got.Incomplete, tc.wantIncomplete)
			}
			if !got.CheckedAt.Equal(tc.wantCheckedAt) {
				t.Errorf("checked_at = %v, want %v", got.CheckedAt, tc.wantCheckedAt)
			}
			if got.TotalPending != len(tc.want) {
				t.Errorf("total_pending = %d, want %d", got.TotalPending, len(tc.want))
			}
			// Carried entries keep their age.
			if e := findEntry(got, "app", "Raycast"); e != nil && !e.SeenAt.Equal(mergeT0) {
				t.Errorf("carried entry seen_at = %v, want %v", e.SeenAt, mergeT0)
			}
		})
	}
}

func TestMergeKeepsSecurityFlagsWhenTheLookupFails(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(mergeRecord(), mergeT0), MergeOpts{Now: mergeT0})
	rec := mergeRecord()
	rec.Steps[0].FormulaVulns = nil
	rec.Steps[0].Advisory = &state.SourceStatus{State: state.SourceFailed, Reason: "brew vulns failed"}
	got := Merge(prev, scanStatus(rec, mergeT1), MergeOpts{Now: mergeT1})

	if e := findEntry(got, "formula", "curl"); e == nil || !e.HighCVE {
		t.Fatalf("curl lost its HIGH flag after a failed lookup: %+v", e)
	}
	if got.Security == nil || !slices.Contains(got.Security.HighFormulae, "curl") {
		t.Fatalf("security block = %+v, want curl", got.Security)
	}
	sec := got.Sources[state.SourceHomebrewSecurity]
	if sec.State != state.SourceFailed || !sec.CheckedAt.Equal(mergeT0) || sec.Reason != "brew vulns failed" {
		t.Fatalf("homebrew-security = %+v", sec)
	}
	if !got.Incomplete {
		t.Fatal("a failed security lookup must read as incomplete")
	}
}

func TestMergeCarriesAFailedPackageUntilItChanges(t *testing.T) {
	t.Parallel()
	live := &state.RunRecord{
		Result: "failed", SecurityChecksEnabled: false, SelectedSteps: 1, TotalSteps: 1,
		Steps: []state.StepRecord{{ID: "brew-upgrade", Status: state.StatusWarn,
			FailedPackages: []state.FailedPackage{{Kind: "formula", Name: "summarize", OldVer: "0.29.1", NewVer: "0.31.2", Reason: "health check failed"}}}},
	}
	failed := Merge(nil, scanStatus(live, mergeT0), MergeOpts{Now: mergeT0})
	e := findEntry(failed, "formula", "summarize")
	if e == nil || !e.Failed || e.FailReason != "health check failed" || failed.TotalPending != 1 {
		t.Fatalf("failed package not carried: %+v", failed.Entries)
	}

	listing := func(ver string) *state.RunRecord {
		return &state.RunRecord{DryRun: true, Result: "ok", SelectedSteps: 1, TotalSteps: 1,
			Steps: []state.StepRecord{{ID: "brew-upgrade", Status: state.StatusOK, Details: []string{"formula summarize: 0.29.1 -> " + ver}}}}
	}
	same := Merge(failed, scanStatus(listing("0.31.2"), mergeT1), MergeOpts{Now: mergeT1})
	if e := findEntry(same, "formula", "summarize"); e == nil || !e.Failed || e.FailReason == "" {
		t.Fatalf("a later listing of the same version must stay failed: %+v", same.Entries)
	}
	newer := Merge(failed, scanStatus(listing("0.32.0"), mergeT1), MergeOpts{Now: mergeT1})
	if e := findEntry(newer, "formula", "summarize"); e == nil || e.Failed {
		t.Fatalf("a new upstream version clears the failure: %+v", newer.Entries)
	}
}

func TestMergeIgnoresAScanOlderThanTheCache(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(mergeRecord(), mergeT1), MergeOpts{Now: mergeT1})
	got := Merge(prev, scanStatus(emptyRecord(), mergeT0), MergeOpts{Now: mergeT1})
	if len(got.Entries) != len(prev.Entries) || !got.CheckedAt.Equal(mergeT1) {
		t.Fatalf("stale scan replaced a newer one: %v at %v", entryNames(got), got.CheckedAt)
	}
}

func TestMergeReadsCachesWrittenWithoutSources(t *testing.T) {
	t.Parallel()
	legacy := &state.PendingStatus{CheckedAt: mergeT0, Mode: "manual", TotalPending: 2,
		OutdatedFormulae: []string{"curl"}, OutdatedCasks: []string{"iterm2"}}
	only := skipSteps(emptyRecord(), "not selected", "brew-upgrade")
	got := Merge(legacy, scanStatus(only, mergeT1), MergeOpts{Now: mergeT1})
	if names := entryNames(got); !slices.Equal(names, []string{"cask:iterm2", "formula:curl"}) {
		t.Fatalf("legacy findings lost: %v", names)
	}
	if st := got.Sources[state.SourceHomebrew]; !st.CheckedAt.Equal(mergeT0) {
		t.Fatalf("legacy age lost: %+v", st)
	}
}

func TestMergeKeepsHistoryUntilAManualRunAcknowledgesIt(t *testing.T) {
	t.Parallel()
	prev := &state.PendingStatus{CheckedAt: mergeT0, LastRollbackNote: "curl rolled back", AutoAppliedRecent: []state.Change{{Name: "jq"}}}
	kept := Merge(prev, scanStatus(emptyRecord(), mergeT1), MergeOpts{Now: mergeT1, KeepHistory: true})
	if kept.LastRollbackNote == "" || len(kept.AutoAppliedRecent) != 1 {
		t.Fatalf("history dropped: %+v", kept)
	}
	seen := Merge(prev, scanStatus(emptyRecord(), mergeT1), MergeOpts{Now: mergeT1})
	if seen.LastRollbackNote != "" || len(seen.AutoAppliedRecent) != 0 {
		t.Fatalf("history not acknowledged: %+v", seen)
	}
}

func TestPromptBadgeNeverReadsAPartialOrOldCacheAsClear(t *testing.T) {
	t.Parallel()
	update := []Item{{Disposition: DispActionable, Kind: KindFormula, Name: "curl"}}
	for _, tc := range []struct {
		name string
		pr   Projection
		want string
	}{
		{"clean and current", Projection{}, ""},
		{"partial and empty", Projection{Incomplete: true}, "?"},
		{"old and empty", Projection{Stale: true}, "?"},
		{"known updates still count", Projection{Incomplete: true, Stale: true, Items: update}, "^1"},
	} {
		if got := tc.pr.PromptBadge("", true); got != tc.want {
			t.Errorf("%s: badge = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// With report_macos = false the run does not count as doing every security
// check, but Homebrew's lookup still ran and its failure still matters.
func TestMergeKeepsSecurityFlagsWhenMacOSReportingIsOff(t *testing.T) {
	t.Parallel()
	without := func(advisory state.SourceState, vulns []state.FormulaVuln) *state.RunRecord {
		rec := mergeRecord()
		rec.SecurityChecksEnabled = false
		rec.Steps[0].FormulaVulns = vulns
		rec.Steps[0].Advisory = &state.SourceStatus{State: advisory, Reason: "brew vulns"}
		return rec
	}
	prev := Merge(nil, scanStatus(without(state.SourceOK, mergeRecord().Steps[0].FormulaVulns), mergeT0), MergeOpts{Now: mergeT0})
	if e := findEntry(prev, "formula", "curl"); e == nil || !e.HighCVE {
		t.Fatalf("setup: curl = %+v", e)
	}

	got := Merge(prev, scanStatus(without(state.SourceFailed, nil), mergeT1), MergeOpts{Now: mergeT1})

	if e := findEntry(got, "formula", "curl"); e == nil || !e.HighCVE {
		t.Fatalf("curl lost its HIGH flag after a failed lookup: %+v", e)
	}
	if got.Security == nil || !slices.Contains(got.Security.HighFormulae, "curl") {
		t.Fatalf("security block = %+v, want curl", got.Security)
	}
	if sec := got.Sources[state.SourceHomebrewSecurity]; sec.State != state.SourceFailed {
		t.Fatalf("homebrew-security = %+v", sec)
	}
	if badge := FromPending(got, nil, mergeT1).PromptBadge("", true); !strings.HasSuffix(badge, "!") {
		t.Fatalf("prompt badge = %q", badge)
	}
}

// A background run that installs a good release settles the rollback alert.
func TestMergeClearsARollbackNoteOnceItsPackagesInstall(t *testing.T) {
	t.Parallel()
	installed := []state.Change{{Group: "Formulae", Name: "lab/toys/curl", New: "2.1"}}
	for _, tc := range []struct {
		note  string
		keeps bool
	}{
		{"curl rolled back & quarantined", false},
		{"lab/toys/curl restored to 1.0", false},
		{"curl, jq rolled back & quarantined", true},
		{"wget rolled back & quarantined", true},
	} {
		prev := &state.PendingStatus{CheckedAt: mergeT0, LastRollbackNote: tc.note}
		got := Merge(prev, scanStatus(emptyRecord(), mergeT1), MergeOpts{Now: mergeT1, KeepHistory: true, Resolved: installed})
		if (got.LastRollbackNote != "") != tc.keeps {
			t.Errorf("%q: note = %q", tc.note, got.LastRollbackNote)
		}
	}
}

// A stopped run left "interrupted" on container steps. While the engine stays
// off, later runs skip them, and that note used to stay for good.
func TestMergeDropsAnOldStopOnceTheStepIsSkipped(t *testing.T) {
	stopped := mergeRecord()
	stopped.Steps = append(stopped.Steps,
		state.StepRecord{ID: "containers", Status: state.StatusSkip, Summary: "cancelled"},
		state.StepRecord{ID: "docker", Status: state.StatusFail, Summary: "interrupted"})
	prev := scanStatus(stopped, mergeT0)
	skipped := mergeRecord()
	skipped.Steps = append(skipped.Steps,
		state.StepRecord{ID: "containers", Status: state.StatusSkip, Summary: "skipped (engine not running)"},
		state.StepRecord{ID: "docker", Status: state.StatusSkip, Summary: "not running"})

	for _, full := range []bool{true, false} {
		got := Merge(prev, scanStatus(skipped, mergeT1), MergeOpts{Now: mergeT1, FullRun: full})
		for _, name := range []string{"containers", "docker"} {
			if failed := got.Sources[name].State == state.SourceFailed; failed == full {
				t.Errorf("full run %v: %s failed = %v (%+v)", full, name, failed, got.Sources[name])
			}
		}
		if got.Incomplete == full {
			t.Errorf("full run %v: incomplete = %v", full, got.Incomplete)
		}
	}
}
