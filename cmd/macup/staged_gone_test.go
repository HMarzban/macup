package main

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestBatchApplyDropsStagedAppsANewerCheckNoLongerLists(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir+"/state", dir+"/logs", 5, 5)
	staged := time.Now().Add(-time.Hour)
	ds := state.NewDaemonState()
	for _, token := range []string{"here", "gone"} {
		ds.StagedCasks[token] = state.StagedCask{Token: token, OldVer: "1", NewVer: "2", StagedAt: staged}
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	pend := func(checked time.Time) []string {
		t.Helper()
		if err := store.SavePending(&state.PendingStatus{
			CheckedAt: checked,
			Sources:   map[string]state.SourceStatus{state.SourceHomebrew: {State: state.SourceOK, CheckedAt: checked}},
			Entries:   []state.PendingEntry{{Kind: "cask", Name: "here", OldVer: "1", Version: "2", Installable: true}},
		}); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range collectCachedTargetsFromStore(store, nil) {
			names = append(names, c.Name)
		}
		return names
	}
	if got := pend(time.Now()); len(got) != 1 || got[0] != "here" {
		t.Errorf("after a newer check: %v, want [here]", got)
	}
	if got := pend(staged.Add(-time.Hour)); len(got) != 2 {
		t.Errorf("an older check must not drop a download: %v", got)
	}
}
