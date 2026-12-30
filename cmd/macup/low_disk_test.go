package main

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func stubFreeDisk(t *testing.T, gb int64) {
	t.Helper()
	orig := freeDiskKiBFn
	freeDiskKiBFn = func() int64 { return gb * 1024 * 1024 }
	t.Cleanup(func() { freeDiskKiBFn = orig })
}

func TestInteractiveRunWarnsOnLowDisk(t *testing.T) {
	const want = "macup: low disk space (2.0 GB free, under 5 GB); updates may fail"
	for name, tc := range map[string]struct {
		gb   int64
		dry  bool
		warn bool
	}{
		"low":       {2, false, true},
		"enough":    {40, false, false},
		"low check": {2, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
			addFakeMas(t)
			cfg.Schedule.MinFreeDiskGB = 5
			stubFreeDisk(t, tc.gb)
			stubSudoHooks(t,
				func(*runner.SudoManager) bool { return false },
				func(*runner.SudoManager) bool { return false },
				nil,
			)
			fl := cliFlags{only: "mas", force: true, plain: true, noStay: true, dryRun: tc.dry}
			_, stderr := captureStderr(t, func() int {
				c, _ := captureStdout(t, func() int {
					c, _ := runInteractivePipeline(context.Background(), cfg, store, runner.NewExecRunner(nil), brew, fl)
					return c
				})
				return c
			})
			if got := strings.Contains(stderr, want); got != tc.warn {
				t.Fatalf("warned = %v, want %v:\n%s", got, tc.warn, stderr)
			}
		})
	}
}

func TestTUIRunCarriesLowDiskWarning(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	cfg.Schedule.MinFreeDiskGB = 5
	stubFreeDisk(t, 2)
	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
		Fl: cliFlags{subcmd: "run"}, Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII), Host: "m", MacOS: "15.4",
	})
	h.isTTY = func() bool { return false }
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.buildSteps = func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "mas", ShortName: "App Store", Lane: state.LaneBrew}}, nil
	}
	h.executeEngine = func(context.Context, engine.Options) *state.RunRecord {
		return &state.RunRecord{Version: "6.4.0", Result: "ok"}
	}
	sess, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatal(err)
	}
	for range sess.AuthEvents {
	}
	<-sess.EngDone
	if sess.DiskWarning != "LOW DISK: 2.0 GB FREE" {
		t.Fatalf("DiskWarning = %q", sess.DiskWarning)
	}
}
