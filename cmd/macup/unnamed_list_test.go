package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func TestPlanAndStatusListUnnamedUpdatesOnce(t *testing.T) {
	isolatedCLIHome(t)
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	pr := triage.FromRun(&state.RunRecord{DryRun: true, Steps: []state.StepRecord{
		{ID: "ruby-gems", ShortName: "RubyGems", Status: state.StatusOK, PendingUpdates: 57},
	}}, nil, time.Now())
	if err := store.SavePending(pr.ToPendingStatus(triage.PendingOpts{CheckedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}

	_, plan := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{plain: true}) })
	if !strings.Contains(plan, "57 pending |") || strings.Count(plan, "RubyGems") != 1 || !strings.Contains(plan, "57 pending updates") {
		t.Errorf("plan:\n%s", plan)
	}
	_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{jsonOut: true}) })
	var got struct {
		Count int `json:"pending_count"`
		Items []struct {
			Name, Reason string
		} `json:"items"`
		Recs []triage.Recommendation `json:"recommendations"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 57 || len(got.Items) != 1 || got.Items[0].Reason != "57 pending updates" || len(got.Recs) != 1 {
		t.Errorf("count %d, items %+v, recommendations %d", got.Count, got.Items, len(got.Recs))
	}
}
