package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
)

func brokenSnapshotFixture(t *testing.T) (*config.Config, *state.Store, *providers.BrewEnv) {
	t.Helper()
	cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
	t.Setenv("PATH", "/bin:/usr/bin")
	t.Setenv("GOBIN", "")
	bin, _ := writeFakeBrew(t, `case "$1" in list|bundle) exit 1 ;; esac; exit 0`)
	brew.Bin, brew.Prefix = bin, filepath.Join(t.TempDir(), "prefix")
	cfg.NVMDir = filepath.Join(t.TempDir(), "nvm")
	return cfg, store, brew
}

func TestSnapshotCommandFailsWhenBrewCannotBeRead(t *testing.T) {
	cfg, store, brew := brokenSnapshotFixture(t)
	var code int
	_, errOut := captureStderr(t, func() int {
		code, _ = captureStdout(t, func() int {
			return cmdSnapshot(context.Background(), cfg, store, brew, &fakeScriptRunner{}, cliFlags{subcmd: "snapshot", plain: true})
		})
		return code
	})
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	wantAll(t, "snapshot", errOut, "incomplete", "Homebrew formulae", "Brewfile")
}

func TestRunReportsAnIncompleteSnapshot(t *testing.T) {
	cfg, store, brew := brokenSnapshotFixture(t)
	rec := &state.RunRecord{Result: "ok", Warnings: []string{}}
	captureRunSnapshot(store, rec, cfg, brew, "", "h", "15", nil)
	if rec.Result != "warnings" || len(rec.Warnings) != 1 {
		t.Fatalf("record: %+v", rec)
	}
	wantAll(t, "warning", rec.Warnings[0], "snapshot", "Homebrew formulae")
}
