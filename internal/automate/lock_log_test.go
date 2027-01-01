package automate

import (
	"bytes"
	"testing"
)

// Homebrew leaves a lock file behind after every run; removing one is routine.
func TestBrewLockCleanupIsNotReportedAsARepair(t *testing.T) {
	var log bytes.Buffer
	logBrewLockCleanup(&log, "T", []string{"jq.formula.lock", "update"})
	if got, want := log.String(), "[T] macup daemon: removed 2 unused Homebrew lock files\n"; got != want {
		t.Errorf("log = %q, want %q", got, want)
	}
	log.Reset()
	logBrewLockCleanup(&log, "T", nil)
	if log.Len() != 0 {
		t.Errorf("logged %q for nothing removed", log.String())
	}
}
