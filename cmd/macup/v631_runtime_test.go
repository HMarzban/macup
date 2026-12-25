package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func stubSudoHooks(
	t *testing.T,
	isTTY func(*runner.SudoManager) bool,
	valid func(*runner.SudoManager) bool,
	prime func(context.Context, *runner.SudoManager, io.Writer),
) {
	t.Helper()
	origIsTTY := sudoIsTTYFn
	origValid := sudoValidFn
	origPrime := primeSudoFn
	sudoIsTTYFn = isTTY
	sudoValidFn = valid
	primeSudoFn = prime
	t.Cleanup(func() {
		sudoIsTTYFn = origIsTTY
		sudoValidFn = origValid
		primeSudoFn = origPrime
	})
}

func assertLockFree(t *testing.T, store *state.Store, label string) {
	t.Helper()
	lk, err := store.AcquireLock()
	if err != nil {
		t.Fatalf("%s: expected macup.lock to be free, got error: %v", label, err)
	}
	lk.Release()
}

func assertLockHeld(t *testing.T, store *state.Store, label string) {
	t.Helper()
	lk, err := store.AcquireLock()
	if err == nil {
		lk.Release()
		t.Fatalf("%s: expected macup.lock to be held, but AcquireLock succeeded", label)
	}
}

func newIsolatedRuntimeFixture(t *testing.T) (*config.Config, *state.Store, *providers.BrewEnv, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	cfg := config.Default()
	cfg.StateDir = filepath.Join(dir, "state")
	cfg.LogDir = filepath.Join(dir, "logs")
	cfg.ConfigPath = filepath.Join(dir, "config.toml")
	cfg.PAMDir = filepath.Join(dir, "pam.d")
	cfg.Notify = false
	cfg.AutoSnapshot = false
	cfg.PreferTouchID = false
	cfg.BrewSudoReset = false
	cfg.Schedule.RollbackRetentionDays = 0

	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	brewBin, callsLog := writeFakeBrew(t, `case "$*" in
  *outdated*--json=v2*) printf '{"formulae":[],"casks":[]}\n' ;;
esac
exit 0`)
	brew := &providers.BrewEnv{
		Bin:    brewBin,
		Prefix: filepath.Dir(brewBin),
	}
	return cfg, store, brew, callsLog
}

func TestExecActionSessionSudoPrimeLockPolicy(t *testing.T) {
	t.Run("tty_cold_ticket_unlocks_primes_and_reacquires", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		valid := false
		primeCalled := false
		lockWasFreeDuringPrime := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return valid },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				primeCalled = true
				if probe, err := store.AcquireLock(); err == nil {
					lockWasFreeDuringPrime = true
					probe.Release()
				}
				valid = true
			},
		)

		base := execActionBase{cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr}
		sess, err := base.openSession(io.Discard)
		if err != nil {
			t.Fatalf("openSession: %v", err)
		}
		assertLockHeld(t, store, "after openSession")

		env := sess.brewEnv()
		if !primeCalled || !lockWasFreeDuringPrime {
			t.Fatalf("expected Prime with released lock (primeCalled=%v, lockFree=%v)", primeCalled, lockWasFreeDuringPrime)
		}
		if sess.lockError() != nil {
			t.Fatalf("unexpected lockError: %v", sess.lockError())
		}
		assertLockHeld(t, store, "after brewEnv re-acquire")

		foundChecked := false
		for _, kv := range env {
			if kv == "HOMEBREW_SUDO_CHECKED=1" {
				foundChecked = true
				break
			}
		}
		if !foundChecked {
			t.Fatalf("expected HOMEBREW_SUDO_CHECKED=1 after valid Prime, got env=%v", env)
		}
		sess.releaseLock()
		assertLockFree(t, store, "after explicit sess.releaseLock")
		sess.cleanup()
		assertLockFree(t, store, "after sess.cleanup")
	})

	t.Run("tty_warm_ticket_still_unlocks_around_prime", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		lockFreeInPrime := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return true },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				if probe, err := store.AcquireLock(); err == nil {
					lockFreeInPrime = true
					probe.Release()
				}
			},
		)

		base := execActionBase{cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr}
		sess, err := base.openSession(io.Discard)
		if err != nil {
			t.Fatalf("openSession: %v", err)
		}
		defer sess.cleanup()

		_ = sess.brewEnv()
		if !lockFreeInPrime {
			t.Fatal("warm-ticket TTY session must still unlock macup.lock around Prime")
		}
		assertLockHeld(t, store, "re-acquired after warm-ticket TTY Prime")
	})

	t.Run("non_tty_never_drops_lock_or_calls_prime", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		primeCalled := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return false },
			func(*runner.SudoManager) bool { return true },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				primeCalled = true
			},
		)

		base := execActionBase{cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr}
		sess, err := base.openSession(io.Discard)
		if err != nil {
			t.Fatalf("openSession: %v", err)
		}
		defer sess.cleanup()

		_ = sess.brewEnv()
		if primeCalled {
			t.Fatal("non-TTY session must not invoke Prime or drop macup.lock")
		}
		assertLockHeld(t, store, "non-TTY session keeps lock")
	})

	t.Run("reacquire_contention_fails_closed_without_sentinel_env", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		var competitorLock *state.Lock
		t.Cleanup(func() {
			if competitorLock != nil {
				competitorLock.Release()
			}
		})
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				var err error
				competitorLock, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock during Prime: %v", err)
				}
			},
		)

		base := execActionBase{cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr}
		sess, err := base.openSession(io.Discard)
		if err != nil {
			t.Fatalf("openSession: %v", err)
		}

		env := sess.brewEnv()
		if len(env) != 0 {
			t.Fatalf("expected nil/empty env on lock loss (no sentinel env hack), got %v", env)
		}
		if sess.lockError() == nil || !strings.Contains(sess.lockError().Error(), "already running") {
			t.Fatalf("expected lock contention error, got %v", sess.lockError())
		}

		outStr, code, _ := sess.brewExec()(context.Background(), []string{"upgrade"}, nil)
		if code != 3 || !strings.Contains(outStr, "already running") {
			t.Fatalf("brewExec() = (%q, %d), want exit 3 with contention message", outStr, code)
		}

		p := sess.upgradeParams()
		if err := upgradeManagedFormula(p, "curl", "1.0", "2.0"); err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("upgradeManagedFormula() err = %v, want contention error", err)
		}
		if err := upgradeManagedCask(p, "iterm2", "iTerm", "1.0", "2.0"); err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("upgradeManagedCask() err = %v, want contention error", err)
		}
		if readFileText(callsLog) != "" {
			t.Fatalf("expected brew not to run on lock contention, callsLog=%q", readFileText(callsLog))
		}

		sess.cleanup()
		assertLockHeld(t, store, "competitor lock after sess.cleanup")
		competitorLock.Release()
		competitorLock = nil
		assertLockFree(t, store, "after competitor release")
	})

	t.Run("concurrent_brewEnv_race_free", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				time.Sleep(5 * time.Millisecond)
			},
		)

		base := execActionBase{cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr}
		sess, err := base.openSession(io.Discard)
		if err != nil {
			t.Fatalf("openSession: %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = sess.brewEnv()
				_ = sess.lockError()
			}()
		}
		wg.Wait()
		sess.cleanup()
		assertLockFree(t, store, "after concurrent brewEnv cleanup")
	})
}

func TestBatchAdoptSingleAdoptAndBatchCachedAbortOnLockLoss(t *testing.T) {
	t.Run("batch_adopt_with_quitOpen_aborts_after_target1_lock_loss_never_quitting_target2", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				var err error
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock during Prime: %v", err)
				}
			},
		)

		// Target #2 is a running app with quitOpen=true; batch must abort on target #1 lock loss
		// and NEVER touch or signal target #2.
		tmp := evalTempDir(t)
		app2 := filepath.Join(tmp, "AppTwo.app")
		_ = os.MkdirAll(filepath.Join(app2, "Contents", "MacOS"), 0o755)
		_ = os.WriteFile(filepath.Join(app2, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>AppTwo</string>
  <key>CFBundleIdentifier</key><string>com.example.AppTwo</string>
</dict></plist>`), 0o644)
		_ = os.WriteFile(filepath.Join(app2, "Contents", "MacOS", "AppTwo"), []byte("#!/bin/sh\n"), 0o755)

		var signaled []int
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psComm = func(context.Context) (string, error) {
				return app2 + "/Contents/MacOS/AppTwo\n", nil
			}
			ops.psTable = func(context.Context) (string, error) {
				return "4242 1 501 " + app2 + "/Contents/MacOS/AppTwo\n", nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		res := &ui.BatchAdoptExecResult{}
		cmd := &batchAdoptExecCmd{
			execActionBase: execActionBase{cfg: cfg, store: store, appSys: sys, brew: brew, sudoMgr: sudoMgr},
			targets: []ui.AdoptTarget{
				{AppName: "AppOne", Cask: "app-one"},
				{AppName: "AppTwo", Cask: "app-two", Path: app2, Outdated: true},
			},
			quitOpen: true,
			res:      res,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("batchAdoptExecCmd.Run error: %v", err)
		}
		if res.Err == nil || !strings.Contains(res.Err.Error(), "already running") {
			t.Fatalf("batchAdoptExecCmd res.Err = %v, want lock contention error", res.Err)
		}
		if len(res.Outcomes) != 1 || res.Outcomes[0].Cask != "app-one" {
			t.Fatalf("expected batch adopt to abort after target #1 only, got outcomes=%+v", res.Outcomes)
		}
		if len(signaled) != 0 {
			t.Fatalf("target #2 running app must NEVER be signalled after lock loss, signaled=%v", signaled)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER run after lock loss, calls=%q", calls)
		}
		assertLockHeld(t, store, "competitor lock after batchAdoptExecCmd abort")
		competitor.Release()
		competitor = nil
	})

	t.Run("single_adopt_surfaces_lock_loss_on_res_err", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				var err error
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock during Prime: %v", err)
				}
			},
		)

		sys := newStubAppSystem(t, nil)
		res := &ui.AdoptExecResult{AppName: "AppOne", Cask: "app-one"}
		cmd := &adoptExecCmd{
			execActionBase: execActionBase{cfg: cfg, store: store, appSys: sys, brew: brew, sudoMgr: sudoMgr},
			appName:        "AppOne",
			cask:           "app-one",
			res:            res,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("adoptExecCmd.Run error: %v", err)
		}
		if res.Err == nil || !strings.Contains(res.Err.Error(), "already running") {
			t.Fatalf("adoptExecCmd res.Err = %v, want lock contention error", res.Err)
		}
		if res.Outcome.Status != ui.AdoptStatusFailed || !strings.Contains(res.Outcome.Reason, "already running") {
			t.Fatalf("adoptExecCmd outcome = %+v, want failed with contention reason", res.Outcome)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER run after lock loss, calls=%q", calls)
		}
		competitor.Release()
		competitor = nil
	})

	t.Run("batch_cached_aborts_immediately_on_lock_loss_never_touching_targets", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				var err error
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock during Prime: %v", err)
				}
			},
		)

		res := &ui.BatchCachedExecResult{}
		cmd := &batchCachedExecCmd{
			execActionBase: execActionBase{cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr},
			targets: []ui.CachedUpgradeTarget{
				{Kind: "formula", Name: "jq"},
				{Kind: "cask", Name: "iterm2", AppName: "iTerm"},
			},
			res: res,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("batchCachedExecCmd.Run error: %v", err)
		}
		if res.Err == nil || !strings.Contains(res.Err.Error(), "already running") {
			t.Fatalf("batchCachedExecCmd res.Err = %v, want lock contention error", res.Err)
		}
		if len(res.Upgraded) != 0 || len(res.Failed) != 0 {
			t.Fatalf("expected zero targets executed on lock loss, upgraded=%v failed=%v", res.Upgraded, res.Failed)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER run after lock loss, calls=%q", calls)
		}
		assertLockHeld(t, store, "competitor lock after batchCachedExecCmd abort")
		competitor.Release()
		competitor = nil
	})
}

func TestRetryExecCmdSudoPrimeLockPolicy(t *testing.T) {
	t.Run("tty_warm_ticket_still_unlocks_and_reacquires", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		lockFreeInPrime := false
		lockHeldInStep := false
		stepRan := false

		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return true },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				if probe, err := store.AcquireLock(); err == nil {
					lockFreeInPrime = true
					probe.Release()
				}
			},
		)

		step := &engine.Step{
			ID:        "sudo-step",
			Name:      "Sudo Step",
			ShortName: "Sudo Step",
			Lane:      state.LaneSystem,
			NeedsSudo: true,
			LocalOnly: true,
			Run: func(_ context.Context, sc *engine.StepContext) {
				stepRan = true
				if lk, err := store.AcquireLock(); err != nil {
					lockHeldInStep = true
				} else {
					lk.Release()
				}
				sc.OK("ok")
			},
		}

		res := &ui.RetryExecResult{StepIDs: []string{"sudo-step"}}
		cmd := &retryExecCmd{
			cfg: cfg, store: store, brew: brew, allSteps: []*engine.Step{step},
			sudoMgr: sudoMgr, theme: ui.NewTheme(ui.ModeASCII), stepIDs: []string{"sudo-step"}, res: res,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("retryExecCmd.Run error: %v", err)
		}
		if res.Err != nil || !lockFreeInPrime || !stepRan || !lockHeldInStep {
			t.Fatalf("unexpected result: res.Err=%v lockFreeInPrime=%v stepRan=%v lockHeldInStep=%v", res.Err, lockFreeInPrime, stepRan, lockHeldInStep)
		}
		assertLockFree(t, store, "after retryExecCmd finishes")
	})

	t.Run("non_tty_never_drops_lock_or_calls_prime", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		primeCalled := false
		lockHeldInStep := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return false },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { primeCalled = true },
		)

		step := &engine.Step{
			ID: "sudo-step", Name: "Sudo Step", ShortName: "Sudo Step", Lane: state.LaneSystem, NeedsSudo: true, LocalOnly: true,
			Run: func(_ context.Context, sc *engine.StepContext) {
				if lk, err := store.AcquireLock(); err != nil {
					lockHeldInStep = true
				} else {
					lk.Release()
				}
				sc.OK("ok")
			},
		}

		res := &ui.RetryExecResult{StepIDs: []string{"sudo-step"}}
		cmd := &retryExecCmd{
			cfg: cfg, store: store, brew: brew, allSteps: []*engine.Step{step},
			sudoMgr: sudoMgr, theme: ui.NewTheme(ui.ModeASCII), stepIDs: []string{"sudo-step"}, res: res,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("retryExecCmd.Run error: %v", err)
		}
		if primeCalled || !lockHeldInStep {
			t.Fatalf("non-TTY retryExecCmd must not call Prime or drop lock (primeCalled=%v lockHeldInStep=%v)", primeCalled, lockHeldInStep)
		}
		assertLockFree(t, store, "after non-TTY retryExecCmd")
	})

	t.Run("reacquire_contention_sets_res_err", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				var err error
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock: %v", err)
				}
			},
		)

		stepRan := false
		step := &engine.Step{
			ID: "sudo-step", Name: "Sudo Step", ShortName: "Sudo Step", Lane: state.LaneSystem, NeedsSudo: true, LocalOnly: true,
			Run: func(_ context.Context, sc *engine.StepContext) {
				stepRan = true
				sc.OK("ok")
			},
		}

		res := &ui.RetryExecResult{StepIDs: []string{"sudo-step"}}
		cmd := &retryExecCmd{
			cfg: cfg, store: store, brew: brew, allSteps: []*engine.Step{step},
			sudoMgr: sudoMgr, theme: ui.NewTheme(ui.ModeASCII), stepIDs: []string{"sudo-step"}, res: res,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("retryExecCmd.Run error: %v", err)
		}
		if res.Err == nil || !strings.Contains(res.Err.Error(), "already running") || stepRan {
			t.Fatalf("expected contention error and step skipped (res.Err=%v, stepRan=%v)", res.Err, stepRan)
		}
		assertLockHeld(t, store, "competitor lock after retryExecCmd contention")
		competitor.Release()
		competitor = nil
	})

	t.Run("ctx_cancelled_during_prime_aborts_cleanly", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		defer sudoMgr.Stop()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { cancel() },
		)

		stepRan := false
		step := &engine.Step{
			ID: "sudo-step", Name: "Sudo Step", ShortName: "Sudo Step", Lane: state.LaneSystem, NeedsSudo: true, LocalOnly: true,
			Run: func(_ context.Context, sc *engine.StepContext) {
				stepRan = true
				sc.OK("ok")
			},
		}

		res := &ui.RetryExecResult{StepIDs: []string{"sudo-step"}}
		cmd := &retryExecCmd{
			cfg: cfg, store: store, brew: brew, allSteps: []*engine.Step{step},
			sudoMgr: sudoMgr, theme: ui.NewTheme(ui.ModeASCII), stepIDs: []string{"sudo-step"}, res: res, parentCtx: ctx,
		}
		cmd.SetStdout(io.Discard)
		if err := cmd.Run(); err != nil {
			t.Fatalf("retryExecCmd.Run error: %v", err)
		}
		if res.Err != nil || stepRan {
			t.Fatalf("expected clean abort without running step (res.Err=%v, stepRan=%v)", res.Err, stepRan)
		}
		assertLockFree(t, store, "after retryExecCmd ctx cancel")
	})
}

func TestRunInteractivePipelineSudoPrimeLockLifecycle(t *testing.T) {
	t.Run("fast_fail_exit_3_on_initial_contention", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		execRunner := runner.NewExecRunner(nil)
		held, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("AcquireLock: %v", err)
		}
		defer held.Release()

		primeCalled := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { primeCalled = true },
		)

		fl := cliFlags{only: "brew-upgrade", force: true, plain: true, noStay: true}
		code, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, brew, fl)
		if code != 3 || primeCalled {
			t.Fatalf("code=%d primeCalled=%v, want exit 3 without calling Prime", code, primeCalled)
		}
	})

	t.Run("tty_warm_ticket_still_unlocks_around_prime_and_releases_on_exit", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		execRunner := runner.NewExecRunner(nil)

		primeCalled := false
		lockFreeInPrime := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return true },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				primeCalled = true
				if probe, err := store.AcquireLock(); err == nil {
					lockFreeInPrime = true
					probe.Release()
				}
			},
		)

		fl := cliFlags{only: "brew-upgrade", force: true, plain: true, noStay: true}
		code, _ := captureStdout(t, func() int {
			c, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, brew, fl)
			return c
		})
		if !primeCalled || !lockFreeInPrime || code == 3 {
			t.Fatalf("warm-ticket TTY must unlock around Prime (primeCalled=%v lockFreeInPrime=%v code=%d)", primeCalled, lockFreeInPrime, code)
		}
		assertLockFree(t, store, "after runInteractivePipeline completes")
	})

	t.Run("non_tty_never_drops_lock_or_calls_prime", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		execRunner := runner.NewExecRunner(nil)

		primeCalled := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return false },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { primeCalled = true },
		)

		fl := cliFlags{only: "brew-upgrade", force: true, plain: true, noStay: true}
		code, _ := captureStdout(t, func() int {
			c, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, brew, fl)
			return c
		})
		if primeCalled || code == 3 {
			t.Fatalf("non-TTY runInteractivePipeline must not call Prime or drop lock (primeCalled=%v code=%d)", primeCalled, code)
		}
		assertLockFree(t, store, "after non-TTY runInteractivePipeline completes")
	})

	t.Run("contention_on_reacquire_returns_exit_3", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		execRunner := runner.NewExecRunner(nil)

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) {
				var err error
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock during Prime: %v", err)
				}
			},
		)

		fl := cliFlags{only: "brew-upgrade", force: true, plain: true, noStay: true}
		code, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, brew, fl)
		if code != 3 {
			t.Fatalf("runInteractivePipeline code = %d, want 3 on re-acquire contention", code)
		}
		assertLockHeld(t, store, "competitor lock after re-acquire contention")
		competitor.Release()
		competitor = nil
	})

	t.Run("ctx_cancelled_during_prime_returns_cleanly", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		execRunner := runner.NewExecRunner(nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { cancel() },
		)

		fl := cliFlags{only: "brew-upgrade", force: true, plain: true, noStay: true}
		code, relaunch := runInteractivePipeline(ctx, cfg, store, execRunner, brew, fl)
		if code != 130 || relaunch != ui.RelaunchNone {
			t.Fatalf("runInteractivePipeline = (%d, %v), want (130, RelaunchNone)", code, relaunch)
		}
		assertLockFree(t, store, "after runInteractivePipeline ctx cancel during Prime")
	})
}

func TestTUISignalContextCancellationAcrossAllFourPrograms(t *testing.T) {
	theme := ui.NewTheme(ui.ModeASCII)

	t.Run("step_picker_returns_errCancelled", func(t *testing.T) {
		steps := []*engine.Step{{ID: "brew-update", Name: "Homebrew", ShortName: "Homebrew", Lane: state.LaneSystem}}
		preCtx, preCancel := context.WithCancel(context.Background())
		preCancel()
		if _, err := selectStepsWithContext(preCtx, steps, nil, nil, "mac", "15.0", theme, cliFlags{}); !errors.Is(err, errCancelled) {
			t.Fatalf("selectStepsWithContext(cancelled) err = %v, want errCancelled", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		defer pw.Close()
		defer pr.Close()

		pm := ui.NewPickerModel(ui.PickerConfig{
			Theme: theme, Steps: steps, Host: "mac", MacOS: "15.0", Width: 80, Height: 24,
		})
		go func() {
			time.Sleep(25 * time.Millisecond)
			cancel()
		}()
		_, err := runStepPicker(ctx, pm, tea.WithInput(pr), tea.WithOutput(io.Discard))
		if !errors.Is(err, errCancelled) {
			t.Fatalf("runStepPicker(cancelled) err = %v, want errCancelled", err)
		}
	})

	t.Run("autopilot_tui_exits_0_without_stderr_noise", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		defer pw.Close()
		defer pr.Close()

		am := ui.NewAutopilotModel(ui.AutopilotSnapshot{Mode: "prefetch"}, theme, true, ui.AutopilotActions{})
		var stderr bytes.Buffer
		go func() {
			time.Sleep(25 * time.Millisecond)
			cancel()
		}()
		code := runAutopilotProgram(ctx, am, &stderr, tea.WithInput(pr), tea.WithOutput(io.Discard))
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("runAutopilotProgram(cancelled) code=%d stderr=%q, want 0 and empty", code, stderr.String())
		}
	})

	t.Run("report_tui_returns_cleanly_without_relaunch", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pr, pw := io.Pipe()
		defer pw.Close()
		defer pr.Close()

		rec := &state.RunRecord{Version: "v6.3.1", Start: time.Now(), End: time.Now(), Result: "ok"}
		rm := ui.NewReportModel(rec, theme, 80, 24, ui.ReportActions{Standalone: true})
		go func() {
			time.Sleep(25 * time.Millisecond)
			cancel()
		}()
		code, relaunch := runReportProgram(ctx, rm, tea.WithInput(pr), tea.WithOutput(io.Discard))
		if code != 0 || relaunch != ui.RelaunchNone {
			t.Fatalf("runReportProgram(cancelled) = (%d, %v), want (0, RelaunchNone)", code, relaunch)
		}
	})

	t.Run("live_dag_tui_fires_cancelRun_on_ctx_cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		runCtx, cancelRun := context.WithCancel(ctx)
		defer cancelRun()

		pr, pw := io.Pipe()
		defer pw.Close()
		defer pr.Close()

		events := make(chan engine.Event, 1)
		readyCh := make(chan *state.RunRecord, 1)
		steps := []*engine.Step{{ID: "brew-update", Name: "Homebrew", ShortName: "Homebrew", Lane: state.LaneSystem}}
		model := ui.NewTUIModel(ui.TUIConfig{
			Theme: theme, Steps: steps, Selected: map[string]bool{"brew-update": true},
			Events: events, ReadyCh: readyCh, Cancel: cancelRun,
			RunStart: time.Now(), Host: "mac", MacOS: "15.0",
		})
		sudoMgr := runner.NewSudoManager(t.TempDir(), false, false, true)
		defer sudoMgr.Stop()

		cancelFired := false
		wrappedCancel := func() {
			cancelFired = true
			cancelRun()
		}
		go func() {
			time.Sleep(25 * time.Millisecond)
			cancel()
		}()
		_, err := runLiveTUIProgram(ctx, model, sudoMgr, wrappedCancel, tea.WithInput(pr), tea.WithOutput(io.Discard))
		if !errors.Is(err, tea.ErrProgramKilled) {
			t.Fatalf("runLiveTUIProgram(cancelled) err = %v, want tea.ErrProgramKilled", err)
		}
		if !cancelFired || runCtx.Err() == nil {
			t.Fatalf("expected cancelRun to fire on ctx cancel (cancelFired=%v, runCtx.Err=%v)", cancelFired, runCtx.Err())
		}
	})
}
