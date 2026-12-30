package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// wrappedBrewHome has brew_bin pointing at a wrapper script, whose folders say
// nothing about where Homebrew is. The upgraded app is gone.
func wrappedBrewHome(t *testing.T) (cfg *config.Config, store *state.Store, prefix string) {
	t.Helper()
	dir := isolatedCLIHome(t)
	store = state.NewStore(dir, dir, 5, 5)
	cfg = config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	cfg.BrewBin = filepath.Join(dir, "company", "scripts", "brew")
	prefix = filepath.Join(dir, "homebrew")
	for _, d := range []string{filepath.Dir(cfg.BrewBin), filepath.Join(prefix, "Cellar"), filepath.Join(prefix, "Caskroom", "demo", "2.0")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(cfg.BrewBin, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	usual := standardBrewPrefixes
	standardBrewPrefixes = []string{filepath.Join(dir, "no-homebrew-here")}
	t.Cleanup(func() { standardBrewPrefixes = usual })
	t.Setenv("HOMEBREW_PREFIX", "")
	return cfg, store, prefix
}

func saveFailedCask(t *testing.T, store *state.Store, recordedPrefix string) {
	t.Helper()
	dir := store.StateDir
	backup := filepath.Join(dir, "backups", "demo")
	if err := os.MkdirAll(filepath.Join(backup, "Demo.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-demo", Timestamp: time.Now(), Kind: "cask", Name: "demo", OldVer: "1.0", NewVer: "2.0",
		AppDir: filepath.Join(dir, "apps"), AppName: "Demo.app", BackupPath: backup, BrewPrefix: recordedPrefix,
		Status: "failed", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStatusNeverCallsAnAppUninstalledWithoutKnowingThePrefix(t *testing.T) {
	cfg, store, _ := wrappedBrewHome(t)
	saveFailedCask(t, store, "") // as 6.4.0 wrote it
	alerts := currentAlerts(cfg, store)
	if a, ok := criticalAlert(alerts); !ok || a.Fix != "macup rollback demo" {
		t.Fatalf("alerts = %+v", alerts)
	}
}

func TestStatusUsesThePrefixARunRecorded(t *testing.T) {
	cfg, store, prefix := wrappedBrewHome(t)
	saveFailedCask(t, store, prefix)
	if _, ok := criticalAlert(currentAlerts(cfg, store)); !ok {
		t.Fatal("the missing app is not reported")
	}
	// Removed with its cask: that is the user's choice, not damage.
	if err := os.RemoveAll(filepath.Join(prefix, "Caskroom", "demo")); err != nil {
		t.Fatal(err)
	}
	if alerts := currentAlerts(cfg, store); len(alerts) != 0 {
		t.Fatalf("alerts = %+v", alerts)
	}
}

func TestStatusFindsAnOldPinBehindAWrapper(t *testing.T) {
	for _, via := range []string{"HOMEBREW_PREFIX", "a usual prefix", "a recorded prefix"} {
		t.Run(via, func(t *testing.T) {
			cfg, store, prefix := wrappedBrewHome(t)
			switch via {
			case "HOMEBREW_PREFIX":
				t.Setenv("HOMEBREW_PREFIX", prefix)
			case "a usual prefix":
				standardBrewPrefixes = []string{prefix}
			case "a recorded prefix":
				saveFailedCask(t, store, prefix)
			}
			pinned := filepath.Join(prefix, "var", "homebrew", "pinned")
			if err := os.MkdirAll(pinned, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../../../Cellar/toylib/1.0", filepath.Join(pinned, "toylib")); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveRollback(&state.RollbackRecord{
				ID: "rb-toylib", Timestamp: time.Now(), Kind: "formula", Name: "toylib", OldVer: "1.0", NewVer: "1.1",
				Status: "rolled_back", Error: "toylib crashed", ExpiresAt: time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, a := range currentAlerts(cfg, store) {
				if a.Fix == "brew unpin toylib" {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("pin reported %d times", count)
			}
		})
	}
}
