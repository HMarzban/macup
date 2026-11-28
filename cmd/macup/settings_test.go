package main

import (
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/ui"
)

func TestSettingsCLIAndSaveAppSettings(t *testing.T) {
	origPrefs := ui.ActiveUIPrefs()
	t.Cleanup(func() { ui.SetUIPrefs(origPrefs) })

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	t.Setenv("MACUP_CONFIG", cfgPath)

	cfg := config.Default()
	cfg.ConfigPath = cfgPath

	// Verify parseFlags recognizes `settings` and its sub-arguments.
	fl, err := parseFlags([]string{"settings", "theme", "tokyo"})
	if err != nil || fl.subcmd != "settings" || len(fl.subArgs) != 2 || fl.subArgs[0] != "theme" || fl.subArgs[1] != "tokyo" {
		t.Fatalf("parseFlags settings failed: fl=%+v err=%v", fl, err)
	}

	// Run CLI setters in TempDir and verify persistence to config.toml.
	if code := cmdSettings(cfg, fl); code != 0 {
		t.Fatalf("cmdSettings theme tokyo returned %d", code)
	}
	flBrand, _ := parseFlags([]string{"settings", "brand", "rocket"})
	if code := cmdSettings(cfg, flBrand); code != 0 {
		t.Fatalf("cmdSettings brand rocket returned %d", code)
	}
	flWidth, _ := parseFlags([]string{"settings", "width", "120"})
	if code := cmdSettings(cfg, flWidth); code != 0 {
		t.Fatalf("cmdSettings width 120 returned %d", code)
	}
	flBad, _ := parseFlags([]string{"settings", "theme", "nonexistent"})
	if code := cmdSettings(cfg, flBad); code != 2 {
		t.Fatalf("expected exit 2 for unknown theme, got %d", code)
	}

	// Reload from disk and verify values persisted intact.
	reloaded, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if reloaded.Theme != "tokyo" || reloaded.BrandIcon != "rocket" || reloaded.MaxWidth != 120 {
		t.Fatalf("reloaded settings mismatch: theme=%q brand=%q width=%d", reloaded.Theme, reloaded.BrandIcon, reloaded.MaxWidth)
	}

	// Exercise saveAppSettings batch updater (string + bool + int fields).
	next := ui.AppSettingsFromConfig(reloaded)
	next.Theme = "gruvbox"
	next.UIDensity = "compact"
	next.BrandIcon = "bolt"
	next.MaxParallelSteps = 6
	next.AutoRemoveOrphans = false
	if err := saveAppSettings(reloaded, next); err != nil {
		t.Fatalf("saveAppSettings failed: %v", err)
	}

	reloaded2, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load 2 failed: %v", err)
	}
	if reloaded2.Theme != "gruvbox" || reloaded2.UIDensity != "compact" || reloaded2.BrandIcon != "bolt" || reloaded2.MaxParallelSteps != 6 || reloaded2.AutoRemoveOrphans {
		t.Fatalf("saveAppSettings reload mismatch: %+v", reloaded2)
	}
}
