package providers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestRunSudoCaskInTUIModeNeverCallsWithTTYOrFakesSuccess(t *testing.T) {
	tmp := t.TempDir()
	fakeSudo := filepath.Join(tmp, "fake-sudo")
	if err := os.WriteFile(fakeSudo, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatalf("write fake sudo: %v", err)
	}

	sudoMgr := runner.NewSudoManager(tmp, false, false, true)
	defer sudoMgr.Stop()
	sudoMgr.SetExecPathForTesting(fakeSudo)

	withTTYCalled := false
	sudoMgr.SetTUIHooks(
		func() { withTTYCalled = true },
		func() {},
	)

	authCalled := false
	tuiClosed := make(chan struct{})
	sudoMgr.SetInTUIAuth(tuiClosed, func(ctx context.Context, reason string) bool {
		authCalled = true
		return false
	})

	runnerCalled := false
	mockRun := &ecoMockRunner{
		allFound: true,
		runFn: func(spec runner.CmdSpec) runner.Result {
			runnerCalled = true
			return runner.Result{ExitCode: 0}
		},
	}

	var res runner.Result
	args := []string{"upgrade", "--cask", "--", "anydesk"}
	step := &engine.Step{
		ID:        "brew-upgrade",
		Name:      "Homebrew upgrade",
		ShortName: "Homebrew upgrade",
		Lane:      state.LaneBrew,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			res = runSudoCask(ctx, sc, "/fake/brew", "anydesk", args)
		},
	}

	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{step},
		Config: testIsolatedConfig(t),
		Runner: mockRun,
		Sudo:   sudoMgr,
	})

	if !authCalled {
		t.Fatal("expected in-TUI auth callback to be invoked by RefreshIfNeeded")
	}
	if withTTYCalled {
		t.Fatal("runSudoCask MUST NEVER call WithTTY when Sudo.InTUIMode() is true")
	}
	if runnerCalled {
		t.Fatal("runSudoCask MUST NOT invoke brew without valid sudo in TUI mode")
	}
	if res.ExitCode != 1 {
		t.Fatalf("expected real non-zero ExitCode 1, got %d (output=%q)", res.ExitCode, res.Output)
	}
	if res.Output != "sudo authentication cancelled or unavailable in TUI" {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	if len(rec.Steps) != 1 || len(rec.Steps[0].Problems) == 0 {
		t.Fatalf("expected warning problem recorded on step result, got %+v", rec.Steps)
	}
	wantFix := "brew upgrade --cask -- anydesk"
	if !slices.Contains(rec.Steps[0].FixHints, wantFix) {
		t.Fatalf("expected fix hint %q, got %v", wantFix, rec.Steps[0].FixHints)
	}
}

func TestRunSudoCaskInTUIModeSucceedsAfterInTUIAuthRefresh(t *testing.T) {
	tmp := t.TempDir()
	ticketFile := filepath.Join(tmp, "ticket")
	fakeSudo := filepath.Join(tmp, "fake-sudo")
	script := fmt.Sprintf("#!/bin/sh\n[ -f %q ] && exit 0\nexit 1\n", ticketFile)
	if err := os.WriteFile(fakeSudo, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake sudo: %v", err)
	}

	sudoMgr := runner.NewSudoManager(tmp, false, false, true)
	defer sudoMgr.Stop()
	sudoMgr.SetExecPathForTesting(fakeSudo)

	withTTYCalled := false
	sudoMgr.SetTUIHooks(func() { withTTYCalled = true }, func() {})
	sudoMgr.SetInTUIAuth(make(chan struct{}), func(ctx context.Context, reason string) bool {
		return os.WriteFile(ticketFile, []byte("ok"), 0o600) == nil
	})

	var gotEnv []string
	mockRun := &ecoMockRunner{
		allFound: true,
		runFn: func(spec runner.CmdSpec) runner.Result {
			gotEnv = append([]string(nil), spec.Env...)
			return runner.Result{ExitCode: 0, Output: "upgraded"}
		},
	}

	var res runner.Result
	step := &engine.Step{
		ID:        "brew-upgrade",
		Name:      "Homebrew upgrade",
		ShortName: "Homebrew upgrade",
		Lane:      state.LaneBrew,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			res = runSudoCask(ctx, sc, "/fake/brew", "anydesk", []string{"upgrade", "--cask", "--", "anydesk"})
		},
	}

	engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{step},
		Config: testIsolatedConfig(t),
		Runner: mockRun,
		Sudo:   sudoMgr,
	})

	if withTTYCalled {
		t.Fatal("expected zero WithTTY calls")
	}
	if res.ExitCode != 0 || !strings.Contains(res.Output, "upgraded") {
		t.Fatalf("expected successful cask run after in-TUI refresh, got %+v", res)
	}
	if !slices.Contains(gotEnv, "HOMEBREW_SUDO_CHECKED=1") {
		t.Fatalf("expected HOMEBREW_SUDO_CHECKED=1 in env, got %v", gotEnv)
	}
}
