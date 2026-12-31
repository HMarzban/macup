package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// kill -9 leaves a formula's record unchecked and writes no run history.
func TestStatusAndPlanShowAnInterruptedFormulaUpgrade(t *testing.T) {
	const fix = "macup --only brew-upgrade"
	for _, tc := range []struct {
		name, installed string
		want            bool
	}{
		{"brew finished", "1.1", true},
		{"nothing changed", "1.0", true},
		{"changed since", "1.2", false},
		{"removed since", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolatedCLIHome(t)
			store := state.NewStore(dir, dir, 5, 5)
			cfg := config.Default()
			cfg.StateDir, cfg.LogDir = dir, dir
			prefix := filepath.Join(dir, "brew")
			cfg.BrewBin = filepath.Join(prefix, "bin", "brew")
			if err := os.MkdirAll(filepath.Join(prefix, "Cellar"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.installed != "" {
				if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "toylib", tc.installed), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.SaveRollback(&state.RollbackRecord{
				ID: "rb-toylib", Timestamp: time.Now(), Kind: "formula", Name: "lab/tap/toylib", OldVer: "1.0", NewVer: "1.1",
				BrewPrefix: prefix, Status: "intent", ExpiresAt: time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			for label, fl := range map[string]cliFlags{
				"card": {plain: true}, "markdown": {md: true}, "json": {jsonOut: true},
				"greeting": {greeting: true, plain: true, dryRun: true},
			} {
				_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, fl) })
				if got := strings.Contains(out, "toylib"); got != tc.want {
					t.Errorf("status %s names it: %v, want %v\n%s", label, got, tc.want, out)
				}
			}
			_, out := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{plain: true}) })
			if strings.Contains(out, fix) != tc.want {
				t.Errorf("plan:\n%s", out)
			}
			// Unchecked is not the same as broken.
			_, badge := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{prompt: true, plain: true}) })
			if badge != "" {
				t.Errorf("prompt = %q", badge)
			}

			// A run in progress is still working on its own records.
			lock, err := store.AcquireLock()
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Release()
			if alerts := currentAlerts(cfg, store); len(alerts) != 0 {
				t.Errorf("during a run: %+v", alerts)
			}
		})
	}
}
