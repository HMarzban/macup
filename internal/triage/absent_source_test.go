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
			name:  "Homebrew removed: its step is not in a full run",
			fresh: func() *state.RunRecord { return without(emptyRecord(), "brew-upgrade") },
			gone:  []string{"cask:iterm2", "formula:curl"},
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
