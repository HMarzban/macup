package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

// Ctrl+C at the upfront password box must end the program. The run never
// started, so there is no engine result to wait for.
func TestCtrlCAtUpfrontPasswordPromptExits(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	dir := t.TempDir()
	prompted := filepath.Join(dir, "prompted")
	fakeSudo := filepath.Join(dir, "sudo")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then exit 1; fi\nif [ \"$1\" = \"-k\" ]; then exit 0; fi\nprintf '%%s\\n' '%s' >&2\n: > '%s'\nIFS= read -r _ || exit 1\nexit 1\n",
		runner.SudoAuthSentinel, prompted)
	if err := os.WriteFile(fakeSudo, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var engCalls atomic.Int32
	var out, errOut bytes.Buffer
	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
		Fl: cliFlags{subcmd: "run"}, Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII), Host: "m", MacOS: "15.4",
	})
	h.stdout, h.stderr, h.isTTY = &out, &errOut, func() bool { return false }
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.newSudoManager = func(p string, r, tid, a bool) *runner.SudoManager {
		sm := runner.NewSudoManager(p, r, tid, a)
		sm.SetExecPathForTesting(fakeSudo)
		return sm
	}
	h.buildSteps = func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "brew-upgrade", ShortName: "Homebrew", NeedsSudo: true, Lane: state.LaneBrew}}, nil
	}
	h.executeEngine = func(context.Context, engine.Options) *state.RunRecord {
		engCalls.Add(1)
		return &state.RunRecord{Version: "6.4.0", Result: "ok"}
	}

	var hung atomic.Bool
	h.runProgram = func(ctx context.Context, m ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
		in, keys := io.Pipe()
		defer in.Close()
		prog := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(io.Discard), tea.WithContext(ctx))
		done := make(chan struct{})
		defer close(done)
		go func() {
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(prompted); err == nil {
					break
				}
			}
			time.Sleep(150 * time.Millisecond) // let the model receive the prompt event
			_, _ = keys.Write([]byte{3})
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				hung.Store(true)
				prog.Kill()
			}
		}()
		return prog.Run()
	}

	code := h.run(context.Background())
	if hung.Load() {
		t.Fatal("program kept running after Ctrl+C at the password prompt")
	}
	if code != 130 {
		t.Errorf("exit = %d, want 130", code)
	}
	if engCalls.Load() != 0 {
		t.Errorf("engine ran %d times after a cancelled prompt", engCalls.Load())
	}
	if got := out.String() + errOut.String(); !strings.Contains(got, "Cancelled before any change. Nothing was updated.") {
		t.Errorf("missing cancel message, got:\n%s", got)
	}
	assertLockFree(t, store, "after cancelled password prompt")
}

// A step that asks for sudo only when it has sudo work must not make the run
// prompt, keep a ticket alive or revoke one before anything needs it.
func TestOnDemandSudoStepLeavesSudoUntouched(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fakeSudo := filepath.Join(dir, "sudo")
	if err := os.WriteFile(fakeSudo, []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
		Fl: cliFlags{subcmd: "run"}, Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII), Host: "m", MacOS: "15.4",
	})
	h.isTTY = func() bool { return false }
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.newSudoManager = func(p string, r, tid, a bool) *runner.SudoManager {
		sm := runner.NewSudoManager(p, r, tid, a)
		sm.SetExecPathForTesting(fakeSudo)
		return sm
	}
	h.buildSteps = func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "brew-upgrade", ShortName: "Homebrew", NeedsSudo: true, SudoOnDemand: true, Lane: state.LaneBrew}}, nil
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
	if data, err := os.ReadFile(calls); err == nil {
		t.Errorf("sudo was called: %s", data)
	}
}
