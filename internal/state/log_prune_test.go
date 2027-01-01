package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackgroundPassesDoNotPushOutManualLogs(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), 5, 3)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * time.Hour) }
	create := func(make func(time.Time) (*os.File, string, error), ts time.Time) string {
		t.Helper()
		f, path, err := make(ts)
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		return path
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	// The oldest log belongs to a saved run; the next one does not.
	saved := create(s.CreateLogFile, at(0))
	if err := s.SaveRun(&RunRecord{Version: "6.5.0", Start: at(0), LogPath: saved}, "", "", ""); err != nil {
		t.Fatal(err)
	}
	orphan := create(s.CreateLogFile, at(1))
	manual := []string{create(s.CreateLogFile, at(2)), create(s.CreateLogFile, at(3))}
	var background []string
	for i := 4; i < 20; i++ {
		background = append(background, create(s.CreateDaemonLogFile, at(i)))
	}
	for _, path := range append(manual, saved, orphan) {
		if !exists(path) {
			t.Fatalf("background logs pushed out %s", filepath.Base(path))
		}
	}
	for i, path := range background {
		if exists(path) != (i >= len(background)-3) {
			t.Fatalf("background log %d: exists=%v", i, exists(path))
		}
	}

	create(s.CreateLogFile, at(20))
	if !exists(saved) {
		t.Fatal("a log that a saved run points at was removed")
	}
	if exists(orphan) {
		t.Fatal("unreferenced manual logs are still limited")
	}
}
