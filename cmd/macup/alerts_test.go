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

// brokenAppHome is what kill -9 leaves mid-upgrade: an empty app folder and an
// unverified record. No check has been run since.
func brokenAppHome(t *testing.T) (*config.Config, *state.Store) {
	t.Helper()
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 5, 5)
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	prefix := filepath.Join(dir, "brew")
	cfg.BrewBin = filepath.Join(prefix, "bin", "brew")
	appDir := filepath.Join(dir, "apps")
	backup := filepath.Join(dir, "backups", "demo")
	for _, d := range []string{
		filepath.Join(prefix, "Caskroom", "demo", "2.0"),
		filepath.Join(appDir, "Demo.app"),
		filepath.Join(backup, "Demo.app", "Contents"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-demo", Timestamp: time.Now(), Kind: "cask", Name: "demo", OldVer: "1.0", NewVer: "2.0",
		AppDir: appDir, AppName: "Demo.app", BackupPath: backup, Status: "intent", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	return cfg, store
}

func TestStatusAndPlanShowABrokenApp(t *testing.T) {
	cfg, store := brokenAppHome(t)
	const fix = "macup rollback demo"

	// Before the first check, and after one that found nothing outdated.
	for _, checked := range []bool{false, true} {
		if checked {
			if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		for label, fl := range map[string]cliFlags{
			"card": {plain: true}, "markdown": {md: true}, "json": {jsonOut: true},
			"greeting": {greeting: true, plain: true, dryRun: true},
		} {
			_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, fl) })
			if !strings.Contains(out, fix) {
				t.Errorf("checked=%v: status %s does not offer %q:\n%s", checked, label, fix, out)
			}
			if strings.Contains(out, "Up to date") {
				t.Errorf("checked=%v: status %s says up to date:\n%s", checked, label, out)
			}
			if label == "json" && !strings.Contains(out, `"severity": "critical"`) {
				t.Errorf("checked=%v: severity:\n%s", checked, out)
			}
		}
		_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{prompt: true, plain: true}) })
		if out != "^!" {
			t.Errorf("checked=%v: prompt = %q", checked, out)
		}
		for label, fl := range map[string]cliFlags{"text": {plain: true}, "json": {jsonOut: true}} {
			_, out := captureStdout(t, func() int { return cmdPlan(cfg, store, fl) })
			if !strings.Contains(out, fix) {
				t.Errorf("checked=%v: plan %s does not offer %q:\n%s", checked, label, fix, out)
			}
		}
		view, err := menuStatus(cfg, store, time.Now())
		if err != nil || !strings.Contains(view.Headline, "demo") || !strings.HasSuffix(view.Badge, "!") {
			t.Errorf("checked=%v: menu bar = %+v, %v", checked, view, err)
		}
	}
}

func TestStatusPlanAndDoctorNameAPinAnOldRollbackLeft(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 5, 5)
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	prefix := filepath.Join(dir, "brew")
	cfg.BrewBin = filepath.Join(prefix, "bin", "brew")
	pinned := filepath.Join(prefix, "var", "homebrew", "pinned")
	for _, d := range []string{pinned, filepath.Join(prefix, "Cellar", "toylib", "1.0")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../../../Cellar/toylib/1.0", filepath.Join(pinned, "toylib")); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDaemonState(func(ds *state.DaemonState) {
		ds.Quarantine = map[string]state.QuarantineEntry{
			"formula:toylib": {Key: "formula:toylib", BadVersion: "1.1", FailCount: 1, Quarantined: true},
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	const fix = "brew unpin toylib"
	for label, fl := range map[string]cliFlags{"card": {plain: true}, "markdown": {md: true}, "json": {jsonOut: true}} {
		_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, fl) })
		if !strings.Contains(out, fix) {
			t.Errorf("status %s does not offer %q:\n%s", label, fix, out)
		}
	}
	_, out := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{plain: true}) })
	if !strings.Contains(out, fix) {
		t.Errorf("plan:\n%s", out)
	}
	// A pin is not damage: the prompt badge stays quiet about it.
	_, out = captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{prompt: true, plain: true}) })
	if out != "" {
		t.Errorf("prompt = %q", out)
	}
	check := stateDoctorCheck(cfg, store, prefix)
	if check.Status != state.StatusWarn || !strings.Contains(check.Detail+check.Fix, fix) {
		t.Errorf("doctor = %+v", check)
	}
}

// Rolling back is the repair for a damaged app, not for one that only needs
// its check.
func TestDoctorSuggestsTheCommandThatFitsTheApp(t *testing.T) {
	cfg, store := brokenAppHome(t)
	rec := store.ListRollbacks()[0]
	rec.Status = "failed"
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	prefix, app := brewPrefixOnDisk(cfg), filepath.Join(rec.AppDir, rec.AppName)
	fix := func() string {
		_, _, fix := rollbackHealth(store, prefix, rec.AppDir, false)
		return fix
	}
	if got := fix(); got != "macup rollback demo" {
		t.Fatalf("damaged app: fix = %q", got)
	}
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>Demo</string></dict></plist>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "MacOS", "Demo"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := fix(); got != "macup --only brew-upgrade" {
		t.Fatalf("healthy app: fix = %q", got)
	}
}
