package automate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func cachedUpdates(t *testing.T, at time.Time) *state.Store {
	t.Helper()
	dir := t.TempDir()
	store := state.NewStore(filepath.Join(dir, "state"), dir, 10, 10)
	ok := state.SourceStatus{State: state.SourceOK, CheckedAt: at}
	err := store.SavePending(&state.PendingStatus{
		CheckedAt: at,
		Sources:   map[string]state.SourceStatus{state.SourceHomebrew: ok, state.SourceMAS: ok},
		Entries: []state.PendingEntry{
			{Kind: "formula", Name: "openssl@3", OldVer: "3.0", Version: "3.1", Source: state.SourceHomebrew, HighCVE: true, Critical: true},
			{Kind: "mas", Name: "Keynote", Version: "14.1", Source: state.SourceMAS},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func syncedNames(t *testing.T, store *state.Store, rec *state.RunRecord) (map[string]bool, *state.PendingStatus) {
	t.Helper()
	saved, _, err := SyncPendingFromRun(store, rec, state.NewRuleSet(), "check", false, rec.End, SyncOpts{})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, e := range saved.Entries {
		names[e.Name] = true
	}
	return names, saved
}

// A check on a run that found neither Homebrew nor mas.
func bareCheck(at time.Time) *state.RunRecord {
	return &state.RunRecord{Start: at, End: at, DryRun: true, Result: "ok", TotalSteps: 1, SelectedSteps: 1,
		Steps: []state.StepRecord{{ID: "rust", ShortName: "Rust", Status: state.StatusOK}}}
}

func TestSyncKeepsWhatAnUnfoundToolReported(t *testing.T) {
	mas := filepath.Join(t.TempDir(), "mas")
	if err := os.WriteFile(mas, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		masAt   []string
		keepMAS bool
	}{
		{"mas is installed out of reach", []string{mas}, true},
		{"mas is gone", []string{mas + "-absent"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := masBinaries
			masBinaries = tc.masAt
			t.Cleanup(func() { masBinaries = saved })
			now := time.Now()
			names, status := syncedNames(t, cachedUpdates(t, now.Add(-time.Hour)), bareCheck(now))
			if !names["openssl@3"] || names["Keynote"] != tc.keepMAS || !status.Incomplete {
				t.Fatalf("entries %v, incomplete %v, sources %+v", names, status.Incomplete, status.Sources)
			}
		})
	}
}

// A change made from a report is saved as its own run of one step. It scanned
// nothing, so it says nothing about which tools there are.
func TestSyncOfAReportEntryChangesNoFindings(t *testing.T) {
	now := time.Now()
	rec := &state.RunRecord{Trigger: "report", Start: now, End: now, Result: "ok", TotalSteps: 1, SelectedSteps: 1,
		Steps: []state.StepRecord{{ID: "report-actions", Status: state.StatusOK}}}
	names, status := syncedNames(t, cachedUpdates(t, now.Add(-time.Hour)), rec)
	if !names["openssl@3"] || !names["Keynote"] || status.Incomplete {
		t.Fatalf("entries %v, incomplete %v, sources %+v", names, status.Incomplete, status.Sources)
	}
}
