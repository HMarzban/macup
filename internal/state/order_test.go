package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Flying west makes a later run carry an earlier local time in its file name.
func TestHistoryIsOrderedByRecordedTimeNotFileName(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, filepath.Join(dir, "logs"), 10, 10)
	tokyo := time.FixedZone("tokyo", 9*3600)
	newYork := time.FixedZone("new-york", -5*3600)
	older := time.Date(2026, 12, 1, 12, 0, 0, 0, tokyo)  // 03:00 UTC, named 120000
	newer := time.Date(2026, 12, 1, 8, 0, 0, 0, newYork) // 13:00 UTC, named 080000

	for _, at := range []time.Time{older, newer} {
		if err := s.SaveRun(&RunRecord{Version: "6.5.0", Start: at}, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	runs := s.LoadRecentRuns(0)
	if len(runs) != 2 || !runs[0].Start.Equal(newer) {
		t.Fatalf("runs are not newest first: %v", runs)
	}

	if err := os.MkdirAll(s.SnapshotsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{older, newer} {
		data, err := json.Marshal(&MachineSnapshot{GeneratedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		name := "snapshot-" + at.Format("20060102-150405") + ".json"
		if err := WriteAtomic(filepath.Join(s.SnapshotsDir(), name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := s.LoadSnapshot(1)
	if err != nil || !snap.GeneratedAt.Equal(newer) {
		t.Fatalf("latest snapshot = %v, %v", snap.GeneratedAt, err)
	}
}
