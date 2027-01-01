package triage

import (
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func without(rec *state.RunRecord, ids ...string) *state.RunRecord {
	rec.Steps = slices.DeleteFunc(rec.Steps, func(s state.StepRecord) bool { return slices.Contains(ids, s.ID) })
	rec.TotalSteps, rec.SelectedSteps = len(rec.Steps), len(rec.Steps)
	return rec
}

func TestMergeDropsFindingsOfAToolThatIsGone(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(mergeRecord(), mergeT0), MergeOpts{Now: mergeT0})
	for _, tc := range []struct {
		name  string
		fresh func() *state.RunRecord
		gone  []string
	}{
		{
			name:  "mas removed: its step is not in a full run",
			fresh: func() *state.RunRecord { return without(emptyRecord(), "mas") },
			gone:  []string{"mas:Keynote (14.1)"},
		},
		{
			name: "a skip that settles the question",
			fresh: func() *state.RunRecord {
				rec := emptyRecord()
				rec.Steps[3] = state.StepRecord{ID: "mas", Status: state.StatusSkip, Summary: "mas not installed",
					Scan: &state.SourceStatus{State: state.SourceOK}}
				return rec
			},
			gone: []string{"mas:Keynote (14.1)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The tool that is gone reported something the last time.
			got := Merge(prev, scanStatus(tc.fresh(), mergeT1), MergeOpts{Now: mergeT1, FullRun: true})
			for _, e := range entryNames(got) {
				if slices.Contains(tc.gone, e) {
					t.Errorf("%s is still cached: %v", e, entryNames(got))
				}
			}
			if !got.CheckedAt.Equal(mergeT1) || got.Incomplete {
				t.Errorf("status stays stale: checked_at %v, incomplete %v, sources %+v", got.CheckedAt, got.Incomplete, got.Sources)
			}
		})
	}
}

func TestMergeKeepsFindingsOfAStepAPartialRunLeftOut(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(mergeRecord(), mergeT0), MergeOpts{Now: mergeT0})
	rec := without(emptyRecord(), "mas", "brew-upgrade")
	rec.TotalSteps = 5
	got := Merge(prev, scanStatus(rec, mergeT1), MergeOpts{Now: mergeT1})
	for _, want := range []string{"cask:iterm2", "formula:curl", "mas:Keynote (14.1)"} {
		if !slices.Contains(entryNames(got), want) {
			t.Errorf("%s was dropped: %v", want, entryNames(got))
		}
	}
}

// A mistyped brew_bin or a short PATH builds no Homebrew step. That is a check
// that did not happen, not a Mac without updates.
func TestMergeKeepsHomebrewFindingsWhenItCannotBeFound(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(mergeRecord(), mergeT0), MergeOpts{Now: mergeT0})
	got := Merge(prev, scanStatus(without(emptyRecord(), "brew-upgrade"), mergeT1), MergeOpts{Now: mergeT1, FullRun: true})

	for _, want := range []string{"cask:iterm2", "formula:curl"} {
		if !slices.Contains(entryNames(got), want) {
			t.Errorf("%s was dropped: %v", want, entryNames(got))
		}
	}
	if e := findEntry(got, KindFormula, "curl"); e == nil || !e.HighCVE {
		t.Errorf("the CVE flag was lost: %+v", e)
	}
	if !got.Incomplete {
		t.Error("the status reads as complete")
	}
	for _, name := range []string{state.SourceHomebrew, state.SourceHomebrewSecurity} {
		if s := got.Sources[name]; s.State != state.SourceFailed || s.Reason == "" || !s.CheckedAt.Equal(mergeT0) {
			t.Errorf("%s = %+v, want failed since %v", name, s, mergeT0)
		}
	}
}

// A Homebrew step that could not list anything says nothing about whether the
// tools installed through it are gone.
func TestMergeKeepsBrewToolFindingsWhenHomebrewWasNotChecked(t *testing.T) {
	t.Parallel()
	before := mergeRecord()
	before.Steps = append(before.Steps, state.StepRecord{ID: "brew-npm", Status: state.StatusOK, PendingUpdates: 1})
	prev := Merge(nil, scanStatus(before, mergeT0), MergeOpts{Now: mergeT0})
	after := emptyRecord()
	after.Steps[0] = state.StepRecord{ID: "brew-upgrade", Status: state.StatusWarn, Incomplete: true}
	got := Merge(prev, scanStatus(after, mergeT1), MergeOpts{Now: mergeT1, FullRun: true})
	if !slices.ContainsFunc(got.Entries, func(e state.PendingEntry) bool { return e.Source == "brew-npm" }) {
		t.Errorf("the brew-npm finding was dropped: %v", entryNames(got))
	}
}

func TestMergeMarksACleanHomebrewCacheWhenItCannotBeFound(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(emptyRecord(), mergeT0), MergeOpts{Now: mergeT0})
	got := Merge(prev, scanStatus(without(emptyRecord(), "brew-upgrade"), mergeT1), MergeOpts{Now: mergeT1, FullRun: true})
	if !got.Incomplete || got.Sources[state.SourceHomebrew].State != state.SourceFailed {
		t.Errorf("incomplete %v, sources %+v", got.Incomplete, got.Sources)
	}
}

func TestMergeDoesNotMissHomebrewOnAMacThatNeverHadIt(t *testing.T) {
	t.Parallel()
	bare := func() *state.RunRecord { return without(emptyRecord(), "brew-upgrade", "mas") }
	prev := Merge(nil, scanStatus(bare(), mergeT0), MergeOpts{Now: mergeT0, FullRun: true})
	got := Merge(prev, scanStatus(bare(), mergeT1), MergeOpts{Now: mergeT1, FullRun: true})
	if _, tracked := got.Sources[state.SourceHomebrew]; tracked || got.Incomplete {
		t.Errorf("incomplete %v, sources %+v", got.Incomplete, got.Sources)
	}
}

func TestMergeKeepsFindingsOfAnUnreachableTool(t *testing.T) {
	t.Parallel()
	prev := Merge(nil, scanStatus(mergeRecord(), mergeT0), MergeOpts{Now: mergeT0})
	got := Merge(prev, scanStatus(without(emptyRecord(), "mas"), mergeT1),
		MergeOpts{Now: mergeT1, FullRun: true, Unreachable: []string{state.SourceMAS}})
	if !slices.Contains(entryNames(got), "mas:Keynote (14.1)") || !got.Incomplete ||
		got.Sources[state.SourceMAS].State != state.SourceFailed {
		t.Errorf("entries %v, incomplete %v, sources %+v", entryNames(got), got.Incomplete, got.Sources)
	}
}
