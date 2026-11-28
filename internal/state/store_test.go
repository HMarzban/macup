package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreSaveLoadRotateAndLock(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), 3, 2)

	// Acquire lock twice should fail for another PID; dead PID lock should recover.
	lock, err := st.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock failed: %v", err)
	}
	lock.Release()

	// Write a stale dead-PID lock and ensure recovery.
	_ = os.WriteFile(st.LockPath(), []byte("999999\n"), 0o600)
	lock, err = st.AcquireLock()
	if err != nil {
		t.Fatalf("stale lock should have been recovered: %v", err)
	}
	defer lock.Release()

	// Save 5 runs and verify rotation keeps newest 3.
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		rec := &RunRecord{
			Version:     "4.0.0",
			Start:       base.Add(time.Duration(i) * time.Hour),
			End:         base.Add(time.Duration(i)*time.Hour + 10*time.Second),
			DurationSec: 10 + i,
			Result:      "ok",
			Steps: []StepRecord{
				{Index: 1, ID: "rust", ShortName: "Rust", Status: StatusOK, DurationSec: 10 + i*2},
			},
		}
		if err := st.SaveRun(rec, "sum", "full", "# md"); err != nil {
			t.Fatalf("SaveRun %d failed: %v", i, err)
		}
	}
	files := st.ListRunFiles()
	if len(files) != 3 {
		t.Fatalf("expected 3 retained runs, got %d", len(files))
	}
	latest, err := st.LoadRun(1)
	if err != nil || latest.DurationSec != 14 {
		t.Fatalf("unexpected latest run: %+v err=%v", latest, err)
	}
	est := st.LoadEstimates()
	// Average of last 3 retained runs (14, 16, 18) = 16.
	if est["rust"] != 16 {
		t.Fatalf("expected rust estimate 16, got %d", est["rust"])
	}
}
