package main

import (
	"context"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// captureRunSnapshot records the machine after a full run and warns in the run
// record when parts of it could not be read.
func captureRunSnapshot(store *state.Store, rec *state.RunRecord, cfg *config.Config, brew *providers.BrewEnv, neutralDir, host, macos string, unmanaged []state.UnmanagedApp) {
	brewBin, opts := "", state.SnapshotOptions{NeutralDir: neutralDir}
	if brew != nil {
		brewBin, opts.BrewPrefix = brew.Bin, brew.Prefix
		formulae, casks := providers.UntrustedInstalled(context.Background(), runner.NewExecRunner(nil), brew)
		opts.Untrusted = append(formulae, casks...)
	}
	snap, err := state.CaptureSnapshot(context.Background(), store, brewBin, cfg.NVMDir, host, macos, unmanaged, opts)
	message := ""
	switch {
	case err != nil:
		message = "snapshot was not saved: " + err.Error()
	case len(snap.Failed) > 0:
		rec.SnapshotPath = state.ShortPath(store.SnapshotPath())
		message = "snapshot is incomplete, could not read: " + strings.Join(snap.Failed, ", ")
	default:
		rec.SnapshotPath = state.ShortPath(store.SnapshotPath())
		if len(snap.BrewfileLeftOut) > 0 {
			message = brewfileLeftOutNote(snap.BrewfileLeftOut)
		}
	}
	if message != "" {
		rec.Warnings = append(rec.Warnings, message)
		if rec.Result == "ok" {
			rec.Result = "warnings"
		}
	}
}

func brewfileLeftOutNote(names []string) string {
	return "the Brewfile leaves out packages from untrusted taps (see macup doctor): " + strings.Join(names, ", ")
}
