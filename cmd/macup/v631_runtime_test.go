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

func TestLockHolderSudoPrimeLockPolicy(t *testing.T) {
	t.Run("releaseAroundPrime_unlocks_primes_and_reacquires", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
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

		var lh lockHolder
		if err := lh.acquire(store); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		assertLockHeld(t, store, "after acquire")

		if err := lh.releaseAroundPrime(context.Background(), store, sudoMgr, io.Discard); err != nil {
			t.Fatalf("releaseAroundPrime: %v", err)
		}
		if !primeCalled || !lockWasFreeDuringPrime {
			t.Fatalf("expected Prime with released lock (primeCalled=%v, lockFree=%v)", primeCalled, lockWasFreeDuringPrime)
		}
		assertLockHeld(t, store, "after releaseAroundPrime re-acquire")

		env := assembleBrewActionEnv(cfg, nil, sudoMgr)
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
		lh.releaseActive()
		assertLockFree(t, store, "after releaseActive")
	})

	t.Run("reacquire_contention_fails_closed", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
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

		var lh lockHolder
		if err := lh.acquire(store); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		err := lh.releaseAroundPrime(context.Background(), store, sudoMgr, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("expected lock contention error, got %v", err)
		}
		lh.releaseActive()
		assertLockHeld(t, store, "competitor lock after releaseActive")
		competitorLock.Release()
		competitorLock = nil
		assertLockFree(t, store, "after competitor release")
	})

	t.Run("concurrent_lockHolder_release_race_free", func(t *testing.T) {
		_, store, _, _ := newIsolatedRuntimeFixture(t)
		var lh lockHolder
		if err := lh.acquire(store); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lh.releaseActive()
			}()
		}
		wg.Wait()
		assertLockFree(t, store, "after concurrent releaseActive")
	})
}

func TestBatchAdoptSingleAdoptAndBatchCachedAbortOnLockLoss(t *testing.T) {
	newContentionSudo := func(t *testing.T, cfg *config.Config, store *state.Store) (*runner.SudoManager, func(ev ui.TaskEvent, h *ui.TaskHandle), func()) {
		t.Helper()
		ticketFile := filepath.Join(t.TempDir(), "ticket")
		fakeSudo, _ := writeFakeSudoScript(t, `
if [ "$1" = "-n" ]; then
  [ -f "`+ticketFile+`" ] && exit 0
  exit 1
fi
printf "`+runner.SudoAuthSentinel+`\n" >&2
IFS= read -r pw || exit 1
touch "`+ticketFile+`"
exit 0
`)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sudoMgr.SetExecPathForTesting(fakeSudo)
		t.Cleanup(sudoMgr.Stop)

		var competitor *state.Lock
		cleanup := func() {
			if competitor != nil {
				competitor.Release()
				competitor = nil
			}
		}
		t.Cleanup(cleanup)
		onEv := func(ev ui.TaskEvent, h *ui.TaskHandle) {
			if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
				var err error
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor failed to acquire lock during auth: %v", err)
				}
				h.SendAuth(ui.AuthResponse{Password: []byte("ok")})
			}
		}
		return sudoMgr, onEv, cleanup
	}

	cat := &providers.Brew7Catalog{
		Casks: map[string]providers.Brew7CaskMeta{
			"app-one": {Token: "app-one", NeedsSudo: true},
			"app-two": {Token: "app-two", NeedsSudo: true},
			"iterm2":  {Token: "iterm2", NeedsSudo: true},
		},
	}

	t.Run("batch_adopt_with_quitOpen_aborts_on_upfront_lock_loss_never_quitting_targets", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr, onEv, releaseCompetitor := newContentionSudo(t, cfg, store)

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

		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, appSys: sys, brew: brew, sudoMgr: sudoMgr, catalog: cat,
		}, nil, ui.NewTheme(ui.ModeASCII))
		h, err := starter(context.Background(), ui.TaskRequest{
			Kind:  ui.TaskAdopt,
			Title: "Approve 2 apps",
			Targets: []ui.AdoptTarget{
				{AppName: "AppOne", Cask: "app-one"},
				{AppName: "AppTwo", Cask: "app-two", Path: app2, Outdated: true},
			},
			QuitOpen: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out *ui.TaskOutcome
		for ev := range h.Events {
			onEv(ev, h)
			if ev.Done != nil {
				c := *ev.Done
				out = &c
			}
		}
		<-h.Done

		if out == nil || out.BatchAdopt == nil || out.BatchAdopt.Err == nil || !strings.Contains(out.BatchAdopt.Err.Error(), "already running") {
			t.Fatalf("batch adopt err = %+v, want lock contention error", out)
		}
		if len(signaled) != 0 {
			t.Fatalf("running app must NEVER be signalled after lock loss, signaled=%v", signaled)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER run after lock loss, calls=%q", calls)
		}
		assertLockHeld(t, store, "competitor lock after batch adopt abort")
		releaseCompetitor()
	})

	t.Run("single_adopt_surfaces_lock_loss_on_res_err", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr, onEv, releaseCompetitor := newContentionSudo(t, cfg, store)

		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, appSys: newStubAppSystem(t, nil), brew: brew, sudoMgr: sudoMgr, catalog: cat,
		}, nil, ui.NewTheme(ui.ModeASCII))
		h, err := starter(context.Background(), ui.TaskRequest{
			Kind:    ui.TaskAdopt,
			Title:   "Adopt AppOne",
			Targets: []ui.AdoptTarget{{AppName: "AppOne", Cask: "app-one"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out *ui.TaskOutcome
		for ev := range h.Events {
			onEv(ev, h)
			if ev.Done != nil {
				c := *ev.Done
				out = &c
			}
		}
		<-h.Done

		if out == nil || out.Adopt == nil || out.Adopt.Err == nil || !strings.Contains(out.Adopt.Err.Error(), "already running") {
			t.Fatalf("adopt task err = %+v, want lock contention error", out)
		}
		if out.Adopt.Outcome.Status != ui.AdoptStatusFailed || !strings.Contains(out.Adopt.Outcome.Reason, "already running") {
			t.Fatalf("adopt outcome = %+v, want failed with contention reason", out.Adopt.Outcome)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER run after lock loss, calls=%q", calls)
		}
		releaseCompetitor()
	})

	t.Run("batch_cached_aborts_immediately_on_lock_loss_never_touching_targets", func(t *testing.T) {
		cfg, store, brew, callsLog := newIsolatedRuntimeFixture(t)
		sudoMgr, onEv, releaseCompetitor := newContentionSudo(t, cfg, store)

		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr, catalog: cat,
		}, nil, ui.NewTheme(ui.ModeASCII))
		h, err := starter(context.Background(), ui.TaskRequest{
			Kind: ui.TaskUpgrade,
			CachedTargets: []ui.CachedUpgradeTarget{
				{Kind: "formula", Name: "jq"},
				{Kind: "cask", Name: "iterm2", AppName: "iTerm"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out *ui.TaskOutcome
		for ev := range h.Events {
			onEv(ev, h)
			if ev.Done != nil {
				c := *ev.Done
				out = &c
			}
		}
		<-h.Done

		if out == nil || out.BatchCached == nil || out.BatchCached.Err == nil || !strings.Contains(out.BatchCached.Err.Error(), "already running") {
			t.Fatalf("batch cached err = %+v, want lock contention error", out)
		}
		if len(out.BatchCached.Upgraded) != 0 || len(out.BatchCached.Failed) != 0 {
			t.Fatalf("expected zero targets executed on lock loss, upgraded=%v failed=%v", out.BatchCached.Upgraded, out.BatchCached.Failed)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER run after lock loss, calls=%q", calls)
		}
		assertLockHeld(t, store, "competitor lock after batch cached abort")
		releaseCompetitor()
	})
}

func TestRetryTaskSudoAuthLockPolicy(t *testing.T) {
	t.Run("warm_ticket_keeps_lock_and_runs_step", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		fakeSudo, _ := writeFakeSudoScript(t, "exit 0")
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sudoMgr.SetExecPathForTesting(fakeSudo)
		defer sudoMgr.Stop()

		lockHeldInStep := false
		stepRan := false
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

		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
		}, []*engine.Step{step}, ui.NewTheme(ui.ModeASCII))
		out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:    ui.TaskRetry,
			StepIDs: []string{"sudo-step"},
		})
		if out.Err != nil || !stepRan || !lockHeldInStep {
			t.Fatalf("unexpected result: out=%+v stepRan=%v lockHeldInStep=%v", out, stepRan, lockHeldInStep)
		}
		assertLockFree(t, store, "after retry task finishes")
	})

	t.Run("reacquire_contention_sets_retry_err_and_skips_step", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		ticketFile := filepath.Join(t.TempDir(), "ticket")
		fakeSudo, _ := writeFakeSudoScript(t, `
if [ "$1" = "-n" ]; then
  [ -f "`+ticketFile+`" ] && exit 0
  exit 1
fi
printf "`+runner.SudoAuthSentinel+`\n" >&2
IFS= read -r pw || exit 1
touch "`+ticketFile+`"
exit 0
`)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sudoMgr.SetExecPathForTesting(fakeSudo)
		defer sudoMgr.Stop()

		stepRan := false
		step := &engine.Step{
			ID: "sudo-step", Name: "Sudo Step", ShortName: "Sudo Step", Lane: state.LaneSystem, NeedsSudo: true, LocalOnly: true,
			Run: func(_ context.Context, sc *engine.StepContext) {
				stepRan = true
				sc.OK("ok")
			},
		}

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
		}, []*engine.Step{step}, ui.NewTheme(ui.ModeASCII))
		h, err := starter(context.Background(), ui.TaskRequest{
			Kind:    ui.TaskRetry,
			StepIDs: []string{"sudo-step"},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out *ui.TaskOutcome
		for ev := range h.Events {
			if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
				competitor, err = store.AcquireLock()
				if err != nil {
					t.Errorf("competitor AcquireLock: %v", err)
				}
				h.SendAuth(ui.AuthResponse{Password: []byte("ok")})
			}
			if ev.Done != nil {
				c := *ev.Done
				out = &c
			}
		}
		<-h.Done

		if out == nil || out.Retry == nil || out.Retry.Err == nil || !strings.Contains(out.Retry.Err.Error(), "already running") || stepRan {
			t.Fatalf("expected contention error and step skipped (out=%+v, stepRan=%v)", out, stepRan)
		}
		assertLockHeld(t, store, "competitor lock after retry contention")
		competitor.Release()
		competitor = nil
	})

	t.Run("ctx_cancelled_during_auth_aborts_cleanly", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		fakeSudo, _ := writeFakeSudoScript(t, `
if [ "$1" = "-n" ]; then exit 1; fi
printf "`+runner.SudoAuthSentinel+`\n" >&2
IFS= read -r pw || exit 1
exit 0
`)
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sudoMgr.SetExecPathForTesting(fakeSudo)
		defer sudoMgr.Stop()

		stepRan := false
		step := &engine.Step{
			ID: "sudo-step", Name: "Sudo Step", ShortName: "Sudo Step", Lane: state.LaneSystem, NeedsSudo: true, LocalOnly: true,
			Run: func(_ context.Context, sc *engine.StepContext) {
				stepRan = true
				sc.OK("ok")
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
		}, []*engine.Step{step}, ui.NewTheme(ui.ModeASCII))
		h, err := starter(ctx, ui.TaskRequest{
			Kind:    ui.TaskRetry,
			StepIDs: []string{"sudo-step"},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out *ui.TaskOutcome
		for ev := range h.Events {
			if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
				cancel()
			}
			if ev.Done != nil {
				c := *ev.Done
				out = &c
			}
		}
		<-h.Done
		if out == nil || !errors.Is(out.Err, context.Canceled) || stepRan {
			t.Fatalf("expected clean cancel without running step (out=%+v, stepRan=%v)", out, stepRan)
		}
		assertLockFree(t, store, "after retry ctx cancel")
	})
}

// addFakeMas makes the App Store step available. It needs sudo and, unlike
// brew-upgrade, is primed before the run starts.
func addFakeMas(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mas"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRunInteractivePipelineSudoPrimeLockLifecycle(t *testing.T) {
	t.Run("fast_fail_exit_3_on_initial_contention", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		addFakeMas(t)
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

		fl := cliFlags{only: "mas", force: true, plain: true, noStay: true}
		code, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, brew, fl)
		if code != 3 || primeCalled {
			t.Fatalf("code=%d primeCalled=%v, want exit 3 without calling Prime", code, primeCalled)
		}
	})

	t.Run("tty_warm_ticket_still_unlocks_around_prime_and_releases_on_exit", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		addFakeMas(t)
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

		fl := cliFlags{only: "mas", force: true, plain: true, noStay: true}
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
		addFakeMas(t)
		execRunner := runner.NewExecRunner(nil)

		primeCalled := false
		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return false },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { primeCalled = true },
		)

		fl := cliFlags{only: "mas", force: true, plain: true, noStay: true}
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
		addFakeMas(t)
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

		fl := cliFlags{only: "mas", force: true, plain: true, noStay: true}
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
		addFakeMas(t)
		execRunner := runner.NewExecRunner(nil)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		stubSudoHooks(t,
			func(*runner.SudoManager) bool { return true },
			func(*runner.SudoManager) bool { return false },
			func(_ context.Context, _ *runner.SudoManager, _ io.Writer) { cancel() },
		)

		fl := cliFlags{only: "mas", force: true, plain: true, noStay: true}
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
