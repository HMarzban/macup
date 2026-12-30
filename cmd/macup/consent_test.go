package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// The standalone Autopilot screen must offer the same list, under the same
// rules, as the report's batch dialog.
func TestStandaloneFlushCandidatesApplyRulesAndCarryFacts(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(filepath.Join(dir, "state"), filepath.Join(dir, "logs"), 5, 5)
	if err := store.SavePlan(&state.PrefetchPlan{
		Fetched: map[string]bool{
			"formula:jq": true, "formula:node": true, "formula:wget": true,
			"cask:firefox": true, "cask:zoom": true, "formula:pinned": true, "cask:gone": true,
		},
		BrewOutdated: json.RawMessage(`{"formulae":[{"name":"jq","installed_versions":["1.7"],"current_version":"1.8"},` +
			`{"name":"pinned","installed_versions":["1.0"],"current_version":"1.1","pinned":true}],"casks":[]}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePending(&state.PendingStatus{Entries: []state.PendingEntry{
		{Kind: "formula", Name: "node", OldVer: "22.1", Version: "22.2", DependentsCount: 3, Installable: true},
		{Kind: "formula", Name: "wget", OldVer: "1.0", Version: "1.1", Installable: true},
		{Kind: "cask", Name: "firefox", OldVer: "133.0", Version: "134.0", Running: true, NeedsSudo: true, Installable: true},
		{Kind: "cask", Name: "zoom", OldVer: "6.1", Version: "6.2", Installable: true},
	}}); err != nil {
		t.Fatal(err)
	}
	rules := state.NewRuleSet()
	rules.Policies[state.RuleKey("formula", "node")] = state.PolicyManualOnly
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "wget"), Until: time.Now().Add(time.Hour)})
	if err := store.SaveRules(rules); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDaemonState(&state.DaemonState{Quarantine: map[string]state.QuarantineEntry{
		"cask:zoom": {Key: "cask:zoom", BadVersion: "6.2", Quarantined: true},
	}}); err != nil {
		t.Fatal(err)
	}

	got := collectCachedTargetsFromStore(store, nil)
	byName := map[string]int{}
	for i, c := range got {
		byName[c.Name] = i
	}
	// "gone" is downloaded but no scan lists it as outdated any more.
	for _, absent := range []string{"wget", "zoom", "pinned", "gone"} {
		if _, ok := byName[absent]; ok {
			t.Errorf("%s must not be offered: %+v", absent, got)
		}
	}
	if len(got) != 3 {
		t.Fatalf("candidates = %+v", got)
	}
	jq, node, firefox := got[byName["jq"]], got[byName["node"]], got[byName["firefox"]]
	if jq.OldVer != "1.7" || jq.NewVer != "1.8" || jq.LeftOut {
		t.Errorf("jq = %+v", jq)
	}
	if !node.Manual || !node.LeftOut || node.Dependents != 3 {
		t.Errorf("node = %+v", node)
	}
	if !firefox.Major || !firefox.LeftOut || !firefox.Running || !firefox.NeedsSudo {
		t.Errorf("firefox = %+v", firefox)
	}
	if got[0].Name != "jq" {
		t.Errorf("included packages come first: %+v", got)
	}
}
