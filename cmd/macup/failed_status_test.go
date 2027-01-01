package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestStatusAndPlanNameAFailedUpdate(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 5, 5)
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	broke := state.PendingEntry{Kind: "formula", Name: "toyfail", OldVer: "1.0", Version: "1.1", Installable: true}
	for _, tc := range []struct {
		name   string
		failed bool // by the last run; otherwise only quarantined
	}{{"failed", true}, {"quarantined", false}} {
		entry := broke
		entry.Failed = tc.failed
		if !tc.failed {
			if err := store.UpdateDaemonState(func(ds *state.DaemonState) {
				ds.Quarantine = map[string]state.QuarantineEntry{
					"formula:toyfail": {Key: "formula:toyfail", BadVersion: "1.1", FailCount: 3, Quarantined: true},
				}
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now(), Entries: []state.PendingEntry{entry}, TotalPending: 1, PrefetchedCount: 1}); err != nil {
			t.Fatal(err)
		}
		for label, fl := range map[string]cliFlags{
			"card": {plain: true}, "markdown": {md: true}, "json": {jsonOut: true},
			"greeting": {greeting: true, plain: true, dryRun: true},
		} {
			_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, fl) })
			if !strings.Contains(out, "toyfail") || !strings.Contains(strings.ToLower(out), "failed") {
				t.Errorf("%s: status %s does not name the failed update:\n%s", tc.name, label, out)
			}
			for _, wrong := range []string{"Up to date", "1 available", "1 update available", "1 ready", "pre-warmed"} {
				if strings.Contains(out, wrong) {
					t.Errorf("%s: status %s says %q:\n%s", tc.name, label, wrong, out)
				}
			}
		}
		_, out := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{plain: true}) })
		if !strings.Contains(out, "[REVIEW] toyfail") || !strings.Contains(out, "Review the failed version") {
			t.Errorf("%s: plan:\n%s", tc.name, out)
		}
	}
}
