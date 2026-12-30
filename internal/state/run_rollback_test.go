package state

import (
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	return NewStore(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), 0, 0)
}

func saveUpgradeRun(t *testing.T, s *Store, start time.Time, changes ...Change) {
	t.Helper()
	rec := &RunRecord{
		Version: "6.5.0", Start: start, End: start.Add(time.Minute), Result: "ok",
		TotalChanges: len(changes),
		Steps:        []StepRecord{{ID: "brew-upgrade", ShortName: "Brew", Status: StatusOK, Changes: changes}},
	}
	if err := s.SaveRun(rec, "", "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestMarkRolledBackStopsDiffAndHistoryClaimingTheUpdate(t *testing.T) {
	s := testStore(t)
	start := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	saveUpgradeRun(t, s, start,
		Change{Group: "Casks", Name: "editor", Old: "1.0", New: "1.2", Display: "editor 1.0 -> 1.2"},
		Change{Group: "Formulae", Name: "jq", Old: "1.7", New: "1.8", Display: "jq 1.7 -> 1.8"},
	)

	// The snapshot keeps the full cask version, the run record the short one.
	err := s.MarkRolledBack(&RollbackRecord{Kind: "cask", Name: "editor", OldVer: "1.0,7", NewVer: "1.2,9"})
	if err != nil {
		t.Fatal(err)
	}

	for n, rec := range map[string]*RunRecord{"latest": mustLoadRun(t, s, 1), "file": s.LoadRecentRuns(0)[0]} {
		if rec.TotalChanges != 1 {
			t.Errorf("%s: TotalChanges = %d, want 1", n, rec.TotalChanges)
		}
		got := rec.Steps[0].Changes[0]
		if !got.RolledBack || got.Display != "editor 1.0 -> 1.2 (rolled back)" {
			t.Errorf("%s: change = %+v, want it marked rolled back", n, got)
		}
		if rec.Steps[0].Changes[1].RolledBack {
			t.Errorf("%s: jq was not rolled back", n)
		}
	}
	diff := ComputeRunDiff(s.LoadRecentRuns(0), 1, 1)
	if diff.TotalUpdates != 1 || diff.UniqueItems != 1 || len(diff.ByGroup["Casks"]) != 0 {
		t.Errorf("diff = %d updates, casks %v; the rolled back cask must be gone", diff.TotalUpdates, diff.ByGroup["Casks"])
	}
}

func TestMarkRolledBackMarksOnlyTheNewestMatchingRun(t *testing.T) {
	s := testStore(t)
	start := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	saveUpgradeRun(t, s, start,
		Change{Group: "Formulae", Name: "jq", Old: "1.6", New: "1.7", Display: "jq 1.6 -> 1.7"})
	saveUpgradeRun(t, s, start.Add(time.Hour),
		Change{Group: "Formulae", Name: "jq", Old: "1.7", New: "1.8", Display: "jq 1.7 -> 1.8"})
	saveUpgradeRun(t, s, start.Add(2*time.Hour))

	// A tap-qualified snapshot name still matches the short name in the run.
	if err := s.MarkRolledBack(&RollbackRecord{Kind: "formula", Name: "homebrew/core/jq", OldVer: "1.7", NewVer: "1.8"}); err != nil {
		t.Fatal(err)
	}

	runs := s.LoadRecentRuns(0)
	if runs[0].TotalChanges != 0 || runs[1].TotalChanges != 0 || runs[2].TotalChanges != 1 {
		t.Fatalf("TotalChanges = %d, %d, %d; want only the 1.8 run lowered",
			runs[0].TotalChanges, runs[1].TotalChanges, runs[2].TotalChanges)
	}
	if latest := mustLoadRun(t, s, 1); !latest.Start.Equal(start.Add(2 * time.Hour)) {
		t.Errorf("latest run is now %v; marking an older run must not replace it", latest.Start)
	}
	diff := ComputeRunDiff(runs, 1, 3)
	if got := diff.ByGroup["Formulae"]; len(got) != 1 || got[0].New != "1.7" {
		t.Errorf("diff = %+v, want jq to end at 1.7", got)
	}
}

func mustLoadRun(t *testing.T, s *Store, n int) *RunRecord {
	t.Helper()
	rec, err := s.LoadRun(n)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}
