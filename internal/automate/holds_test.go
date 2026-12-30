package automate

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestStoredFormulaHolds(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "sleepy"), Until: time.Now().Add(time.Hour)})
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "expired"), Until: time.Now().Add(-time.Hour)})
	rules.SetPolicy(state.RuleKey("formula", "byhand"), state.PolicyManualOnly)
	rules.SetPolicy(state.RuleKey("cask", "slack"), state.PolicyManualOnly)
	if err := store.SaveRules(rules); err != nil {
		t.Fatal(err)
	}
	ds := state.NewDaemonState()
	ds.RecordStrike(state.RuleKey("formula", "broken"), "2.0", "crashed", true, time.Now())
	ds.RecordStrike(state.RuleKey("formula", "once"), "2.0", "failed", false, time.Now())
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePending(&state.PendingStatus{Entries: []state.PendingEntry{
		{Kind: "formula", Name: "node", Version: "24.0.0", Major: true},
		{Kind: "formula", Name: "jq", Version: "1.8"},
		{Kind: "cask", Name: "zed", Version: "2.0", Major: true},
	}}); err != nil {
		t.Fatal(err)
	}

	got := StoredFormulaHolds(store, []string{"libfoo"})
	want := map[string]string{"sleepy": "snoozed", "byhand": "manual only", "broken": "quarantined", "node": "major version bump"}
	if len(got) != len(want) {
		t.Fatalf("holds = %v, want %v", got, want)
	}
	for name, why := range want {
		if got[name] != why {
			t.Fatalf("holds[%s] = %q, want %q (all: %v)", name, got[name], why, got)
		}
	}
	if got := StoredFormulaHolds(store, []string{"node", "sleepy"}); got["node"] != "" || got["sleepy"] != "" {
		t.Fatalf("a selected formula must not be held: %v", got)
	}
}
