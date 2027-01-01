package main

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// Expiry must not depend on a Homebrew upgrade step having run.
func TestEveryFinishedRunExpiresOldSnapshots(t *testing.T) {
	_, _, store := rollbackFixture(t)
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "old", Timestamp: time.Now().Add(-10 * 24 * time.Hour), Kind: "cask", Name: "demo",
		Status: "active", ExpiresAt: time.Now().Add(-3 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	rec := &state.RunRecord{Result: "ok", Trigger: "check"}
	persistRunRecord(store, rec, false)
	if got := store.ListRollbacks(); len(got) != 1 {
		t.Fatalf("a check removed a snapshot: %v", got)
	}
	// Report actions save records after the run has released its lock, when
	// another macup may be using the snapshots.
	rec.Trigger = "report"
	persistRunRecord(store, rec, true)
	if err := persistRunAndSyncPending(store, rec, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := store.ListRollbacks(); len(got) != 1 {
		t.Fatalf("pruned without the run lock: %v", got)
	}
	lock, err := store.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	rec.Trigger = "manual"
	persistRunRecord(store, rec, true)
	if got := store.ListRollbacks(); len(got) != 0 {
		t.Fatalf("expired snapshot kept: %+v", got[0])
	}
}
