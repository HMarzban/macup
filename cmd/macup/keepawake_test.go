package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// Tests must not hold a real power assertion.
func init() { caffeinatePath = "/usr/bin/true" }

// fakeCaffeinate records how it was started and stays up until it is stopped.
func fakeCaffeinate(t *testing.T) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := filepath.Join(dir, "caffeinate")
	body := "#!/bin/sh\necho \"$$ $*\" >>'" + argsFile + "'\nexec /bin/sleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := caffeinatePath
	caffeinatePath = script
	t.Cleanup(func() { caffeinatePath = orig })
	return argsFile
}

func TestUpdateRunKeepsMacAwakeUntilItEnds(t *testing.T) {
	for name, dry := range map[string]bool{"live run": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
			addFakeMas(t)
			argsFile := fakeCaffeinate(t)
			if !dry {
				// Hold the step open until the fake has checked in.
				mas := t.TempDir()
				body := "#!/bin/sh\nfor i in $(seq 100); do [ -s '" + argsFile + "' ] && exit 0; sleep 0.05; done\n"
				if err := os.WriteFile(filepath.Join(mas, "mas"), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", mas+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			stubSudoHooks(t,
				func(*runner.SudoManager) bool { return false },
				func(*runner.SudoManager) bool { return false },
				nil,
			)
			fl := cliFlags{only: "mas", force: true, plain: true, noStay: true, dryRun: dry}
			captureStdout(t, func() int {
				c, _ := runInteractivePipeline(context.Background(), cfg, store, runner.NewExecRunner(nil), brew, fl)
				return c
			})
			data, err := os.ReadFile(argsFile)
			if dry {
				if err == nil {
					t.Fatalf("a dry run must not hold the Mac awake: %s", data)
				}
				return
			}
			fields := strings.Fields(string(data))
			want := fmt.Sprintf("-i -w %d", os.Getpid())
			if len(fields) < 2 || strings.Join(fields[1:], " ") != want {
				t.Fatalf("caffeinate args = %q, want %q", data, want)
			}
			pid, _ := strconv.Atoi(fields[0])
			if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				t.Fatalf("caffeinate (pid %d) still running after the run", pid)
			}
		})
	}
}

// waitForCaffeinate blocks until the fake has checked in and returns its PID.
func waitForCaffeinate(argsFile string) int {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if f := strings.Fields(readFileText(argsFile)); len(f) > 0 {
			pid, _ := strconv.Atoi(f[0])
			return pid
		}
	}
	return 0
}

func assertStopped(t *testing.T, pid int) {
	t.Helper()
	if pid == 0 {
		t.Fatal("nothing held the Mac awake")
	}
	if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("caffeinate (pid %d) still running", pid)
	}
}

func TestTUIUpdateRunKeepsMacAwake(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	argsFile := fakeCaffeinate(t)
	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
		Fl: cliFlags{subcmd: "run"}, Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII), Host: "m", MacOS: "15.4",
	})
	h.isTTY = func() bool { return false }
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.buildSteps = func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "mas", ShortName: "App Store", Lane: state.LaneBrew}}, nil
	}
	pid := 0
	h.executeEngine = func(context.Context, engine.Options) *state.RunRecord {
		pid = waitForCaffeinate(argsFile)
		return &state.RunRecord{Version: "6.4.0", Result: "ok"}
	}
	sess, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatal(err)
	}
	for range sess.AuthEvents {
	}
	<-sess.EngDone
	assertStopped(t, pid)
}

func TestReportTaskKeepsMacAwake(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	argsFile := fakeCaffeinate(t)
	// The fake brew stays up until the fake caffeinate has checked in.
	brewBin, _ := writeFakeBrew(t, fmt.Sprintf("for i in $(seq 100); do [ -s '%s' ] && exit 0; sleep 0.05; done", argsFile))
	starter := startReportTask(execActionBase{
		cfg: cfg, store: store,
		execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		brew:       &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)},
	}, nil, ui.NewTheme(ui.ModeASCII))
	runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{Kind: ui.TaskUnpin, UnpinTokens: []string{"ada-url"}})
	assertStopped(t, waitForCaffeinate(argsFile))
}
