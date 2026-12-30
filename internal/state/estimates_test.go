package state

import (
	"path/filepath"
	"testing"
	"time"
)

func TestEstimatesComeFromRunsThatFinished(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, filepath.Join(dir, "logs"), 10, 10)
	save := func(i int, result string, status Status, secs int) {
		t.Helper()
		rec := &RunRecord{
			Version: "6.5.0", Start: time.Date(2026, 12, 1, i, 0, 0, 0, time.UTC), Result: result,
			Steps: []StepRecord{{ID: "brew-upgrade", Status: status, DurationSec: secs}},
		}
		if err := s.SaveRun(rec, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	save(1, "ok", StatusOK, 100)
	save(2, "interrupted", StatusOK, 3)
	save(3, "failed", StatusFail, 900)
	if got := s.LoadEstimates()["brew-upgrade"]; got != 100 {
		t.Fatalf("estimate = %d, want 100", got)
	}
}
