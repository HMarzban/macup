package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// A successful rollback must stop the saved run claiming the update, from both
// `macup rollback` and the report screen.
func TestRollbackUpdatesTheSavedRun(t *testing.T) {
	for _, via := range []string{"cli", "report"} {
		t.Run(via, func(t *testing.T) {
			tmp := evalTempDir(t)
			t.Setenv("HOME", tmp)
			store := state.NewStore(tmp, tmp, 5, 5)
			cfg := config.Default()
			cfg.StateDir, cfg.LogDir = tmp, tmp

			appsDir := filepath.Join(tmp, "Applications")
			writeMinimalTestBundle(t, filepath.Join(appsDir, "DemoApp.app"), "DemoApp", "com.example.demo", "2.0.0")
			backup := filepath.Join(store.RollbacksDir(), "cow-demoapp-1")
			writeMinimalTestBundle(t, filepath.Join(backup, "DemoApp.app"), "DemoApp", "com.example.demo", "1.0.0")
			rb := &state.RollbackRecord{
				ID: "rb-demoapp-1", Timestamp: time.Now(), Kind: "cask", Name: "demoapp", AppName: "DemoApp.app",
				OldVer: "1.0.0", NewVer: "2.0.0", AppDir: appsDir, BackupPath: backup, Status: "active",
			}
			if err := store.SaveRollback(rb); err != nil {
				t.Fatal(err)
			}
			run := &state.RunRecord{
				Version: config.Version, Start: time.Now().Add(-time.Hour), Result: "ok", TotalChanges: 1,
				Steps: []state.StepRecord{{ID: "brew-upgrade-casks", Status: state.StatusOK, Changes: []state.Change{
					{Group: "Casks", Name: "demoapp", Old: "1.0.0", New: "2.0.0", Display: "demoapp 1.0.0 -> 2.0.0"},
				}}},
			}
			if err := store.SaveRun(run, "", "", ""); err != nil {
				t.Fatal(err)
			}

			brew := &providers.BrewEnv{Bin: "/usr/bin/true", Prefix: filepath.Join(tmp, "brew")}
			execR := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})
			if via == "cli" {
				rc := cmdRollback(context.Background(), cfg, store, execR, brew, cliFlags{subcmd: "rollback", plain: true, force: true, subArgs: []string{"demoapp"}})
				if rc != 0 {
					t.Fatalf("cmdRollback = %d", rc)
				}
			} else {
				start := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: execR, brew: brew}, nil, ui.NewTheme(ui.ModeASCII))
				out, _, _ := runTaskToOutcome(t, start, context.Background(), ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: rb})
				if out.Rollback == nil || out.Rollback.Err != nil {
					t.Fatalf("rollback task = %+v", out.Rollback)
				}
			}

			got, err := store.LoadRun(1)
			if err != nil {
				t.Fatal(err)
			}
			if got.TotalChanges != 0 || !got.Steps[0].Changes[0].RolledBack {
				t.Errorf("saved run = %d changes, %+v; want the update marked rolled back", got.TotalChanges, got.Steps[0].Changes[0])
			}
		})
	}
}
