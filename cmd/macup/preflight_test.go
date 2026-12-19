package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func savePreflightHooks(t *testing.T) {
	t.Helper()
	origCheck := preflightRouteCheck
	origPoll := preflightPollInterval
	origGrace := preflightGraceWait
	t.Cleanup(func() {
		preflightRouteCheck = origCheck
		preflightPollInterval = origPoll
		preflightGraceWait = origGrace
	})
}

func preflightNetworkCheck(ctx context.Context, r runner.Runner, selected []*engine.Step, fl cliFlags, isTTY bool, stderr io.Writer) (exitCode int, offlineDryRun bool, stop bool) {
	theme := ui.NewTheme(ui.ModeASCII)
	if isTTY && !fl.plain && !fl.jsonOut && !fl.md {
		theme = ui.NewThemeWithIcons(ui.ModeColor, ui.IconUnicode)
	}
	return preflightNetworkCheckWithTheme(ctx, r, selected, fl, isTTY, theme, stderr)
}

func TestPreflightNetworkCheck(t *testing.T) {
	netSteps := []*engine.Step{
		{ID: "brew-update", ShortName: "Homebrew update"},
		{ID: "housekeeping", ShortName: "Housekeeping", LocalOnly: true},
	}
	localSteps := []*engine.Step{
		{ID: "housekeeping", ShortName: "Housekeeping", LocalOnly: true},
		{ID: "final-check", ShortName: "Final check", LocalOnly: true},
	}

	t.Run("online_fast", func(t *testing.T) {
		savePreflightHooks(t)
		var calls int32
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			atomic.AddInt32(&calls, 1)
			return true, "online"
		}
		var errBuf bytes.Buffer
		start := time.Now()
		code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{}, true, &errBuf)
		elapsed := time.Since(start)
		if code != 0 || offlineDry || stop {
			t.Fatalf("got (%d, %v, %v), want (0, false, false)", code, offlineDry, stop)
		}
		if atomic.LoadInt32(&calls) != 1 {
			t.Fatalf("expected 1 probe call, got %d", calls)
		}
		if errBuf.Len() != 0 {
			t.Fatalf("expected empty stderr when online, got %q", errBuf.String())
		}
		if elapsed > 100*time.Millisecond {
			t.Fatalf("online preflight took too long: %v", elapsed)
		}
	})

	t.Run("tty_offline_recovers_during_grace", func(t *testing.T) {
		savePreflightHooks(t)
		preflightPollInterval = 10 * time.Millisecond
		preflightGraceWait = 500 * time.Millisecond
		var calls int32
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			n := atomic.AddInt32(&calls, 1)
			if n >= 3 {
				return true, "online"
			}
			return false, "no active network route"
		}
		var errBuf bytes.Buffer
		code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{}, true, &errBuf)
		if code != 0 || offlineDry || stop {
			t.Fatalf("got (%d, %v, %v), want (0, false, false)", code, offlineDry, stop)
		}
		if got := atomic.LoadInt32(&calls); got != 3 {
			t.Fatalf("expected 3 probe calls before recovery, got %d", got)
		}
		msg := errBuf.String()
		if !strings.Contains(msg, "Network offline") || !strings.Contains(msg, "Network connected") {
			t.Fatalf("unexpected recovery stderr:\n%s", msg)
		}
	})

	t.Run("tty_offline_exhausted_exit_1", func(t *testing.T) {
		savePreflightHooks(t)
		preflightPollInterval = 10 * time.Millisecond
		preflightGraceWait = 45 * time.Millisecond
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			return false, "no active network route"
		}
		var errBuf bytes.Buffer
		code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{}, true, &errBuf)
		if code != 1 || offlineDry || !stop {
			t.Fatalf("got (%d, %v, %v), want (1, false, true)", code, offlineDry, stop)
		}
		msg := errBuf.String()
		if !strings.Contains(msg, "waiting up to") || !strings.Contains(msg, "Reconnect to Wi-Fi/VPN") || !strings.Contains(msg, "--force") {
			t.Fatalf("unexpected exhausted stderr:\n%s", msg)
		}
	})

	t.Run("nontty_and_plain_fail_fast_ascii", func(t *testing.T) {
		cases := []struct {
			name  string
			isTTY bool
			fl    cliFlags
		}{
			{name: "non-tty", isTTY: false, fl: cliFlags{}},
			{name: "plain", isTTY: true, fl: cliFlags{plain: true}},
			{name: "json", isTTY: true, fl: cliFlags{jsonOut: true}},
			{name: "md", isTTY: true, fl: cliFlags{md: true}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				savePreflightHooks(t)
				preflightPollInterval = 1 * time.Second
				preflightGraceWait = 5 * time.Second
				var calls int32
				preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
					atomic.AddInt32(&calls, 1)
					return false, "no active network route — Wi-Fi\x1b[31m"
				}
				var errBuf bytes.Buffer
				start := time.Now()
				code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, netSteps, tc.fl, tc.isTTY, &errBuf)
				elapsed := time.Since(start)
				if code != 1 || offlineDry || !stop {
					t.Fatalf("got (%d, %v, %v), want (1, false, true)", code, offlineDry, stop)
				}
				if elapsed > 100*time.Millisecond {
					t.Fatalf("expected fail-fast (<100ms), took %v", elapsed)
				}
				if atomic.LoadInt32(&calls) != 1 {
					t.Fatalf("expected 1 probe call on fail-fast, got %d", calls)
				}
				msg := errBuf.String()
				if !strings.Contains(msg, "macup: network offline") || !strings.Contains(msg, "--force") {
					t.Fatalf("unexpected fail-fast stderr: %q", msg)
				}
				assertPure7BitASCII(t, "preflight "+tc.name, msg)
			})
		}
	})

	t.Run("force_bypass", func(t *testing.T) {
		savePreflightHooks(t)
		var calls int32
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			atomic.AddInt32(&calls, 1)
			return false, "offline"
		}
		code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{force: true}, true, &bytes.Buffer{})
		if code != 0 || offlineDry || stop {
			t.Fatalf("got (%d, %v, %v), want (0, false, false)", code, offlineDry, stop)
		}
		if atomic.LoadInt32(&calls) != 0 {
			t.Fatalf("expected --force to skip route probe, got %d calls", calls)
		}
	})

	t.Run("local_only_bypass", func(t *testing.T) {
		savePreflightHooks(t)
		var calls int32
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			atomic.AddInt32(&calls, 1)
			return false, "offline"
		}
		code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, localSteps, cliFlags{}, true, &bytes.Buffer{})
		if code != 0 || offlineDry || stop {
			t.Fatalf("got (%d, %v, %v), want (0, false, false)", code, offlineDry, stop)
		}
		if atomic.LoadInt32(&calls) != 0 {
			t.Fatalf("expected LocalOnly steps to skip route probe, got %d calls", calls)
		}
	})

	t.Run("dry_run_non_blocking_offline", func(t *testing.T) {
		savePreflightHooks(t)
		preflightGraceWait = 5 * time.Second
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			return false, "no active network route"
		}

		var ttyBuf bytes.Buffer
		start := time.Now()
		code, offlineDry, stop := preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{dryRun: true}, true, &ttyBuf)
		if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
			t.Fatalf("dry-run preflight stalled: %v", elapsed)
		}
		if code != 0 || !offlineDry || stop {
			t.Fatalf("got (%d, %v, %v), want (0, true, false)", code, offlineDry, stop)
		}
		if !strings.Contains(ttyBuf.String(), "Network offline") {
			t.Fatalf("expected concise TTY offline check notice, got %q", ttyBuf.String())
		}

		var plainBuf bytes.Buffer
		code, offlineDry, stop = preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{dryRun: true, plain: true}, true, &plainBuf)
		if code != 0 || !offlineDry || stop {
			t.Fatalf("plain dry-run got (%d, %v, %v), want (0, true, false)", code, offlineDry, stop)
		}
		assertPure7BitASCII(t, "dry-run plain notice", plainBuf.String())

		var jsonBuf bytes.Buffer
		code, offlineDry, stop = preflightNetworkCheck(context.Background(), nil, netSteps, cliFlags{dryRun: true, jsonOut: true}, true, &jsonBuf)
		if code != 0 || !offlineDry || stop || jsonBuf.Len() != 0 {
			t.Fatalf("json dry-run got (%d, %v, %v, stderr=%q), want (0, true, false, empty)", code, offlineDry, stop, jsonBuf.String())
		}
	})

	t.Run("ctrl_c_cancel_during_grace_poll", func(t *testing.T) {
		savePreflightHooks(t)
		preflightPollInterval = 1 * time.Second
		preflightGraceWait = 10 * time.Second
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			return false, "no active network route"
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancelledAt := make(chan time.Time, 1)
		go func() {
			time.Sleep(15 * time.Millisecond)
			cancelledAt <- time.Now()
			cancel()
		}()
		var errBuf bytes.Buffer
		code, offlineDry, stop := preflightNetworkCheck(ctx, nil, netSteps, cliFlags{}, true, &errBuf)
		wakeLatency := time.Since(<-cancelledAt)
		if code != 130 || offlineDry || !stop {
			t.Fatalf("got (%d, %v, %v), want (130, false, true)", code, offlineDry, stop)
		}
		if wakeLatency > 50*time.Millisecond {
			t.Fatalf("Ctrl+C wake latency too slow: %v (want <50ms)", wakeLatency)
		}
	})
}

func TestStreamPlainEventsNetworkResilienceASCII(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-upgrade", ShortName: "Homebrew upgrade"},
		{ID: "rust", ShortName: "Rust & Cargo"},
	}
	events := make(chan engine.Event, 32)

	// 1. Spurious initial online state must NOT print "reconnected".
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkOnline},
	}
	// 2. Initial offline + duplicate before 30s + 30s heartbeat + duplicate at 35s.
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkReconnecting, Elapsed: 0},
	}
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkReconnecting, Elapsed: 10 * time.Second},
	}
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkReconnecting, Elapsed: 30 * time.Second},
	}
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkReconnecting, Elapsed: 35 * time.Second},
	}
	// 3. Reconnect (Elapsed == 0 mirrors NetworkGate snapshot after clearing session) + duplicate online.
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkOnline, Elapsed: 0},
	}
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkOnline, Elapsed: 0},
	}
	// 4. NetWaiting pause activity must NOT emit a premature retry line.
	events <- engine.Event{
		Kind:         engine.EventStepActivity,
		StepID:       "rust",
		NetWaiting:   true,
		RetryAttempt: 2,
		RetryMax:     3,
		RetryCause:   "connection reset",
	}
	// 5. Step retry (with ANSI + Unicode in cause) + duplicate attempt 2 + attempt 3 with wait=0.
	events <- engine.Event{
		Kind:         engine.EventStepActivity,
		StepID:       "rust",
		RetryAttempt: 2,
		RetryMax:     3,
		RetryWaitSec: 5,
		RetryCause:   "connection reset — \x1b[31mdrop",
	}
	events <- engine.Event{
		Kind:         engine.EventStepActivity,
		StepID:       "rust",
		RetryAttempt: 2,
		RetryMax:     3,
		RetryWaitSec: 5,
		RetryCause:   "connection reset",
	}
	events <- engine.Event{
		Kind:         engine.EventStepActivity,
		StepID:       "rust",
		RetryAttempt: 3,
		RetryMax:     3,
		RetryWaitSec: 0,
		RetryCause:   "DNS lookup",
	}
	// 6. Fetch retry pass progress (must emit once per step).
	events <- engine.Event{
		Kind:     engine.EventStepProgress,
		StepID:   "brew-upgrade",
		Progress: &engine.Progress{Current: 4, Total: 9, Retrying: 2},
	}
	events <- engine.Event{
		Kind:     engine.EventStepProgress,
		StepID:   "brew-upgrade",
		Progress: &engine.Progress{Current: 5, Total: 9, Retrying: 1},
	}
	// 7. Offline exhaustion + duplicate.
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkOffline, Elapsed: 45 * time.Second},
	}
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkOffline, Elapsed: 45 * time.Second},
	}
	// 8. Captive portal + duplicate.
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkCaptive},
	}
	events <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkCaptive},
	}
	close(events)

	var buf bytes.Buffer
	streamPlainEventsTo(&buf, events, steps, ui.NewTheme(ui.ModeASCII), false, false)
	out := buf.String()

	assertPure7BitASCII(t, "streamPlainEvents", out)

	expectedOnce := []string{
		" -- [NET] offline - waiting for network route...",
		" -- [NET] still offline (30s elapsed)...",
		" OK [NET] reconnected after 35s - resuming",
		" !! 02 Rust & Cargo         retry 2/3 in 5s (connection reset - drop)",
		" !! 02 Rust & Cargo         retry 3/3 (DNS lookup)",
		" !! 01 Homebrew upgrade     Downloading 4/9 (retrying 2 dropped)",
		" !! [NET] still offline after 45s - skipping remaining retries",
		" !! [NET] captive portal detected - sign in in browser, then retry",
	}
	for _, want := range expectedOnce {
		if cnt := strings.Count(out, want); cnt != 1 {
			t.Errorf("expected %q exactly once, got %d in:\n%s", want, cnt, out)
		}
	}
	if strings.Contains(out, "Downloading 5/9") {
		t.Errorf("expected duplicate fetch retry progress to be suppressed, got:\n%s", out)
	}
	if strings.Contains(out, "still offline (10s elapsed)") || strings.Contains(out, "still offline (35s elapsed)") {
		t.Errorf("expected sub-30s heartbeats to be suppressed, got:\n%s", out)
	}

	// Verify silent=true emits nothing.
	silentCh := make(chan engine.Event, 2)
	silentCh <- engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkReconnecting},
	}
	close(silentCh)
	var silentBuf bytes.Buffer
	streamPlainEventsTo(&silentBuf, silentCh, steps, ui.NewTheme(ui.ModeASCII), false, true)
	if silentBuf.Len() != 0 {
		t.Fatalf("expected empty output when silent=true, got %q", silentBuf.String())
	}
}

func TestRollbackHooksTransientFailureSkipsQuarantineStrike(t *testing.T) {
	tmp := isolatedCLIHome(t)
	store := state.NewStore(tmp, tmp, 10, 10)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.LogDir = tmp

	brewPrefix := filepath.Join(tmp, "brew")
	brew := &providers.BrewEnv{
		Bin:    filepath.Join(brewPrefix, "bin", "brew"),
		Prefix: brewPrefix,
	}

	// Prepare fake Cellar formula keg so CaptureFormulaIntent writes an intent manifest.
	kegDir := filepath.Join(brewPrefix, "Cellar", "jq", "1.7")
	if err := os.MkdirAll(kegDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Prepare fake pure-.app cask inside isolated --appdir so BackupCaskCoW creates a CoW backup + intent.
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	if err := os.MkdirAll(filepath.Join(appPath, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>DemoApp</string>
  <key>CFBundleIdentifier</key><string>com.example.demo</string>
  <key>CFBundleShortVersionString</key><string>1.0</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(plistBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", "DemoApp"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed Caskroom/<token>/<ver>/DemoApp.app so FirstCaskAppName discovers DemoApp.app without touching real Brew cache.
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "demoapp", "1.0", "DemoApp.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	cowRunner := &fakeScriptRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" {
			return runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}).Run(context.Background(), spec)
		}
		return runner.Result{ExitCode: 0}
	}}
	ds := state.NewDaemonState()
	tx := newCLITxManager(cfg, store, cowRunner, nil, brew, nil, false)
	tx.DaemonState = ds
	baseCtx := context.Background()
	transientExec := func(context.Context, []string, []string) (string, int, bool) {
		return "curl: (56) Recv failure: Connection reset by peer", 1, false
	}
	permExec := func(context.Context, []string, []string) (string, int, bool) {
		return "Error: failed to build from source", 1, false
	}

	// 1. Formula: transient !upgradeOK cleans up intent AND skips quarantine strike.
	tx.UpgradeFormulae(baseCtx, automate.FormulaUpgradeReq{
		Targets:          []automate.FormulaTarget{{Name: "jq", OldVer: "1.7", NewVer: "1.8"}},
		KeepRollbackKegs: true,
		BrewExec:         transientExec,
	})
	if len(store.ListRollbacks()) != 0 {
		t.Fatalf("expected formula intent cleaned on transient failure, got %d", len(store.ListRollbacks()))
	}
	if q, ok := ds.Quarantine[state.RuleKey("formula", "jq")]; ok || q.FailCount != 0 {
		t.Fatalf("expected transient formula failure to skip quarantine strike, got %+v", q)
	}

	// 2. Formula: non-transient !upgradeOK STILL records quarantine strike.
	tx.UpgradeFormulae(baseCtx, automate.FormulaUpgradeReq{
		Targets:          []automate.FormulaTarget{{Name: "jq", OldVer: "1.7", NewVer: "1.8"}},
		KeepRollbackKegs: true,
		BrewExec:         permExec,
	})
	if q := ds.Quarantine[state.RuleKey("formula", "jq")]; q.FailCount != 1 {
		t.Fatalf("expected non-transient formula failure to record strike=1, got %+v", q)
	}

	// 3. Cask without CoW intent: transient skips strike, non-transient records strike.
	tx.UpgradeCask(baseCtx, automate.CaskUpgradeReq{Token: "no-intent-cask", OldVer: "1.0", NewVer: "1.1", BrewExec: transientExec})
	if q, ok := ds.Quarantine[state.RuleKey("cask", "no-intent-cask")]; ok || q.FailCount != 0 {
		t.Fatalf("expected transient cask (no-intent) failure to skip strike, got %+v", q)
	}
	tx.UpgradeCask(baseCtx, automate.CaskUpgradeReq{Token: "no-intent-cask", OldVer: "1.0", NewVer: "1.1", BrewExec: permExec})
	if q := ds.Quarantine[state.RuleKey("cask", "no-intent-cask")]; q.FailCount != 1 {
		t.Fatalf("expected non-transient cask (no-intent) failure to record strike=1, got %+v", q)
	}

	// 4. A network error cannot prove the cask was untouched. Keep a usable
	// snapshot through the normal retention period, without a strike.
	tx.UpgradeCask(baseCtx, automate.CaskUpgradeReq{
		Token: "demoapp", OldVer: "1.0", NewVer: "1.1", BrewExec: transientExec,
	})
	records := store.ListRollbacks()
	if len(records) != 1 || records[0].Status != "intent" || records[0].Error == "" || records[0].ExpiresAt.IsZero() ||
		!automate.IsAppBundleIntact(filepath.Join(records[0].BackupPath, records[0].AppName)) {
		t.Fatalf("missing recoverable cask after transient failure: %+v", records)
	}
	if count, err := store.PruneRollbacks(records[0].ExpiresAt.Add(time.Second), false); err != nil || count != 1 {
		t.Fatalf("expected snapshot to expire normally: pruned %d, err=%v", count, err)
	}
	if _, err := os.Stat(records[0].BackupPath); !os.IsNotExist(err) {
		t.Fatalf("expired backup directory still present: %v", err)
	}
	if q, ok := ds.Quarantine[state.RuleKey("cask", "demoapp")]; ok || q.FailCount != 0 {
		t.Fatalf("expected transient cask (with CoW) failure to skip strike, got %+v", q)
	}

	// 5. A non-transient failure with a healthy app records a strike.
	tx.UpgradeCask(baseCtx, automate.CaskUpgradeReq{Token: "demoapp", OldVer: "1.0", NewVer: "1.1", BrewExec: permExec})
	if q := ds.Quarantine[state.RuleKey("cask", "demoapp")]; q.FailCount != 1 {
		t.Fatalf("expected non-transient cask (with CoW) failure to record strike=1, got %+v", q)
	}

	// 6. Cask WITH CoW backup & corrupted .app (v.HardFailure) on transient error: rolls back via APFS CoW without quarantine strike.
	dsCorrupt := state.NewDaemonState()
	txCorrupt := newCLITxManager(cfg, store, cowRunner, nil, brew, nil, false)
	txCorrupt.DaemonState = dsCorrupt
	resCorrupt := txCorrupt.UpgradeCask(baseCtx, automate.CaskUpgradeReq{
		Token: "demoapp", OldVer: "1.0", NewVer: "1.1",
		BrewExec: func(ctx context.Context, args, env []string) (string, int, bool) {
			if err := os.Remove(filepath.Join(appPath, "Contents", "Info.plist")); err != nil {
				t.Errorf("remove Info.plist: %v", err)
			}
			return transientExec(ctx, args, env)
		},
	})
	if !resCorrupt.RolledBack {
		t.Fatalf("expected corrupted cask to trigger rollback even with transient error, got %+v", resCorrupt)
	}
	if q, ok := dsCorrupt.Quarantine[state.RuleKey("cask", "demoapp")]; ok || q.Quarantined || q.FailCount != 0 {
		t.Fatalf("expected transient corrupted cask HardFailure to skip quarantine strike, got %+v", q)
	}

	// 7. Cask WITH CoW backup & corrupted .app (v.HardFailure) on non-transient error: rolls back AND immediately quarantines.
	dsPermCorrupt := state.NewDaemonState()
	txPermCorrupt := newCLITxManager(cfg, store, cowRunner, nil, brew, nil, false)
	txPermCorrupt.DaemonState = dsPermCorrupt
	resPermCorrupt := txPermCorrupt.UpgradeCask(baseCtx, automate.CaskUpgradeReq{
		Token: "demoapp", OldVer: "1.0", NewVer: "1.1",
		BrewExec: func(ctx context.Context, args, env []string) (string, int, bool) {
			if err := os.Remove(filepath.Join(appPath, "Contents", "Info.plist")); err != nil {
				t.Errorf("remove Info.plist: %v", err)
			}
			return permExec(ctx, args, env)
		},
	})
	if !resPermCorrupt.RolledBack {
		t.Fatalf("expected non-transient corrupted cask to trigger rollback, got %+v", resPermCorrupt)
	}
	if q := dsPermCorrupt.Quarantine[state.RuleKey("cask", "demoapp")]; !q.Quarantined || q.FailCount != 1 {
		t.Fatalf("expected non-transient corrupted cask HardFailure to immediately quarantine, got %+v", q)
	}
}

type funcReader func([]byte) (int, error)

func (f funcReader) Read(p []byte) (int, error) { return f(p) }

func TestRetryExecCmdDryRunLockNeutralDirAndNetEvents(t *testing.T) {
	t.Run("buildReportActions_propagates_dryRun", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		actions := buildReportActions(nil, store, nil, nil, nil, nil, nil)
		cmdDry, _ := actions.BuildRetryExec([]string{"rust"}, true, false)
		if rc, ok := cmdDry.(*retryExecCmd); !ok || !rc.dryRun || rc.trustTeamID {
			t.Fatalf("expected BuildRetryExec(..., true, false) to produce dryRun=true retryExecCmd, got %#v", cmdDry)
		}
		cmdLive, _ := actions.BuildRetryExec([]string{"rust"}, false, true)
		if rc, ok := cmdLive.(*retryExecCmd); !ok || rc.dryRun || !rc.trustTeamID {
			t.Fatalf("expected BuildRetryExec(..., false, true) to produce dryRun=false trustTeamID=true retryExecCmd, got %#v", cmdLive)
		}
	})

	t.Run("dry_run_fidelity", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp
		cfg.LogDir = tmp
		cfg.Schedule.RollbackRetentionDays = 7

		// Hold macup.lock to prove dry-run re-check does NOT acquire or block on it.
		heldLock, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("AcquireLock failed: %v", err)
		}
		defer heldLock.Release()

		sudoMgr := runner.NewSudoManager(tmp, false, false, true)
		defer sudoMgr.Stop()

		var (
			gotDryRun       bool
			gotSudoNil      bool
			gotTrustTeamID  bool
			gotKeepRollback bool
			gotNeutralDir   string
			neutralIsDir    bool
			neutralPerm     os.FileMode
			gotNetMaxWait   time.Duration
		)

		steps := []*engine.Step{{
			ID:        "rust",
			ShortName: "Rust & Cargo",
			Lane:      state.LaneToolchains,
			NeedsSudo: true, // verifies dry-run never primes sudo
			Run: func(ctx context.Context, sc *engine.StepContext) {
				gotDryRun = sc.DryRun
				gotSudoNil = sc.Sudo == nil
				gotTrustTeamID = sc.TrustTeamID
				gotKeepRollback = sc.KeepRollbackKegs
				gotNeutralDir = sc.NeutralDir
				if info, statErr := os.Stat(sc.NeutralDir); statErr == nil {
					neutralIsDir = info.IsDir()
					neutralPerm = info.Mode().Perm()
				}
				sc.OK("up to date")
			},
		}}

		res := &ui.RetryExecResult{StepIDs: []string{"rust"}}
		cmd := &retryExecCmd{
			cfg:      cfg,
			store:    store,
			allSteps: steps,
			sudoMgr:  sudoMgr,
			stepIDs:  []string{"rust"},
			dryRun:   true,
			res:      res,
			customizeOpts: func(opts *engine.Options) {
				gotNetMaxWait = opts.NetworkMaxWait
			},
		}
		var outBuf bytes.Buffer
		cmd.SetStdout(&outBuf)

		if err := cmd.Run(); err != nil {
			t.Fatalf("dry-run retryExecCmd.Run returned error: %v", err)
		}
		if res.Err != nil {
			t.Fatalf("dry-run res.Err = %v, want nil", res.Err)
		}
		if len(res.Records) != 1 || res.Records[0].Status != state.StatusOK {
			t.Fatalf("unexpected dry-run records: %+v", res.Records)
		}
		if !strings.Contains(outBuf.String(), "==> Re-checking rust (dry-run)") {
			t.Fatalf("expected dry-run header in stdout, got %q", outBuf.String())
		}
		if !gotDryRun || !gotSudoNil || gotTrustTeamID || gotKeepRollback {
			t.Fatalf("dry-run fidelity failed: dryRun=%v sudoNil=%v trustTeamID=%v keepRollback=%v",
				gotDryRun, gotSudoNil, gotTrustTeamID, gotKeepRollback)
		}
		if gotNetMaxWait != -1 {
			t.Fatalf("expected dry-run NetworkMaxWait=-1, got %v", gotNetMaxWait)
		}
		if gotNeutralDir == "" || !neutralIsDir || neutralPerm != 0o700 {
			t.Fatalf("expected 0700 NeutralDir, got dir=%q isDir=%v perm=%o", gotNeutralDir, neutralIsDir, neutralPerm)
		}
	})

	t.Run("live_mode_lock_contention_fails_fast", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp
		cfg.LogDir = tmp

		heldLock, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("AcquireLock failed: %v", err)
		}
		defer heldLock.Release()

		var stepRan atomic.Bool
		steps := []*engine.Step{{
			ID:        "rust",
			ShortName: "Rust & Cargo",
			Lane:      state.LaneToolchains,
			Run: func(ctx context.Context, sc *engine.StepContext) {
				stepRan.Store(true)
				sc.OK("should not run")
			},
		}}

		res := &ui.RetryExecResult{StepIDs: []string{"rust"}}
		cmd := &retryExecCmd{
			cfg:      cfg,
			store:    store,
			allSteps: steps,
			stepIDs:  []string{"rust"},
			dryRun:   false,
			res:      res,
		}
		var outBuf bytes.Buffer
		cmd.SetStdout(&outBuf)
		cmd.SetStdin(funcReader(func([]byte) (int, error) {
			t.Error("waitEnter must not be called when AcquireLock fails")
			return 0, io.EOF
		}))

		if err := cmd.Run(); err != nil {
			t.Fatalf("expected nil return from Run() on lock failure, got %v", err)
		}
		if res.Err == nil {
			t.Fatal("expected res.Err != nil when macup.lock is already held")
		}
		if stepRan.Load() {
			t.Fatal("expected zero step execution when macup.lock is already held")
		}
		if len(res.Records) != 0 {
			t.Fatalf("expected zero records on lock contention, got %+v", res.Records)
		}
	})

	t.Run("live_mode_lock_lifecycle_neutral_dir_and_net_events", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp
		cfg.LogDir = tmp
		cfg.Schedule.RollbackRetentionDays = 7

		sudoMgr := runner.NewSudoManager(tmp, false, false, true)
		defer sudoMgr.Stop()
		execRunner := runner.NewExecRunner(nil)

		var (
			gotDryRun          bool
			gotSudoMatch       bool
			gotStoreMatch      bool
			gotKeepRollback    bool
			gotNeutralDir      string
			neutralIsDir       bool
			neutralPerm        os.FileMode
			lockHeldDuringStep bool
			waitOutcome        engine.GateOutcome
		)

		steps := []*engine.Step{{
			ID:        "rust",
			ShortName: "Rust & Cargo",
			Lane:      state.LaneToolchains,
			Run: func(ctx context.Context, sc *engine.StepContext) {
				gotDryRun = sc.DryRun
				gotSudoMatch = sc.Sudo == sudoMgr
				gotStoreMatch = sc.Store == store
				gotKeepRollback = sc.KeepRollbackKegs
				gotNeutralDir = sc.NeutralDir
				if info, statErr := os.Stat(sc.NeutralDir); statErr == nil {
					neutralIsDir = info.IsDir()
					neutralPerm = info.Mode().Perm()
				}
				if l, lockErr := store.AcquireLock(); lockErr != nil {
					lockHeldDuringStep = true
				} else {
					l.Release()
				}
				waitOutcome = sc.WaitForNetwork(ctx)
				sc.Warn("network offline")
			},
		}}

		res := &ui.RetryExecResult{StepIDs: []string{"rust"}}
		cmd := &retryExecCmd{
			cfg:        cfg,
			store:      store,
			execRunner: execRunner,
			allSteps:   steps,
			sudoMgr:    sudoMgr,
			stepIDs:    []string{"rust"},
			dryRun:     false,
			res:        res,
			customizeOpts: func(opts *engine.Options) {
				opts.CheckRoute = func(context.Context) (bool, string) { return false, "no active route" }
				opts.CheckCaptive = nil
				opts.NetworkMaxWait = 15 * time.Millisecond
			},
		}
		var outBuf bytes.Buffer
		cmd.SetStdout(&outBuf)

		var lockReleasedBeforeEnter atomic.Bool
		var stdinReadDone atomic.Bool
		cmd.SetStdin(funcReader(func(p []byte) (int, error) {
			if stdinReadDone.Swap(true) {
				return 0, io.EOF
			}
			if l, lockErr := store.AcquireLock(); lockErr == nil {
				lockReleasedBeforeEnter.Store(true)
				l.Release()
			}
			n := copy(p, "\n")
			return n, nil
		}))

		if err := cmd.Run(); err != nil {
			t.Fatalf("live retryExecCmd.Run returned error: %v", err)
		}
		if res.Err != nil {
			t.Fatalf("live res.Err = %v, want nil", res.Err)
		}
		if len(res.Records) != 1 || res.Records[0].Status != state.StatusWarn {
			t.Fatalf("unexpected live records: %+v", res.Records)
		}
		if gotDryRun || !gotSudoMatch || !gotStoreMatch || !gotKeepRollback {
			t.Fatalf("live mode options mismatch: dryRun=%v sudoMatch=%v storeMatch=%v keepRollback=%v",
				gotDryRun, gotSudoMatch, gotStoreMatch, gotKeepRollback)
		}
		if gotNeutralDir == "" || !neutralIsDir || neutralPerm != 0o700 {
			t.Fatalf("expected 0700 NeutralDir, got dir=%q isDir=%v perm=%o", gotNeutralDir, neutralIsDir, neutralPerm)
		}
		if !lockHeldDuringStep {
			t.Fatal("expected macup.lock to be held during live retry step execution")
		}
		if !lockReleasedBeforeEnter.Load() {
			t.Fatal("expected macup.lock to be released BEFORE waitEnter prompt")
		}
		if l, lockErr := store.AcquireLock(); lockErr != nil {
			t.Fatalf("expected macup.lock to be released after Run(), got %v", lockErr)
		} else {
			l.Release()
		}
		if waitOutcome != engine.GateStillOffline {
			t.Fatalf("expected GateStillOffline, got %v", waitOutcome)
		}

		out := outBuf.String()
		if !strings.Contains(out, "==> Retrying rust") {
			t.Fatalf("expected live header in stdout, got %q", out)
		}
		if !strings.Contains(out, " -- [NET] offline - waiting for network route...") {
			t.Fatalf("expected [NET] offline line in stdout, got:\n%s", out)
		}
		if !strings.Contains(out, " !! [NET] still offline after ") {
			t.Fatalf("expected [NET] exhaustion line in stdout, got:\n%s", out)
		}
		netLines := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "[NET]") {
				netLines++
				assertPure7BitASCII(t, "retry [NET] line", line)
			}
		}
		if netLines < 2 {
			t.Fatalf("expected at least 2 [NET] lines, got %d in:\n%s", netLines, out)
		}
	})
}

func TestHelpUsageDocumentsForceAndStaysPlainASCII(t *testing.T) {
	_, plainOut := captureStdout(t, func() int {
		printUsage(ui.ModeASCII, ui.NewTheme(ui.ModeASCII))
		return 0
	})
	if !strings.Contains(plainOut, "--force") {
		t.Fatalf("plain usage missing --force:\n%s", plainOut)
	}
	assertPure7BitASCII(t, "printUsage --plain", plainOut)

	_, colorOut := captureStdout(t, func() int {
		printUsage(ui.ModeColor, ui.NewTheme(ui.ModeColor))
		return 0
	})
	if !strings.Contains(colorOut, "--force") {
		t.Fatalf("styled usage missing --force:\n%s", colorOut)
	}
}

func TestPreflightStyledCountdownAndRetrySummary(t *testing.T) {
	netSteps := []*engine.Step{{ID: "brew-update", ShortName: "Homebrew update"}}

	t.Run("styled_tty_live_countdown_and_reconnect", func(t *testing.T) {
		savePreflightHooks(t)
		preflightPollInterval = 25 * time.Millisecond
		preflightGraceWait = 1200 * time.Millisecond
		var calls int32
		preflightRouteCheck = func(context.Context, runner.Runner) (bool, string) {
			if atomic.AddInt32(&calls, 1) >= 28 {
				return true, "online"
			}
			return false, "no active network route"
		}
		var errBuf bytes.Buffer
		theme := ui.NewThemeWithIcons(ui.ModeColor, ui.IconUnicode)
		code, offlineDry, stop := preflightNetworkCheckWithTheme(context.Background(), nil, netSteps, cliFlags{}, true, theme, &errBuf)
		if code != 0 || offlineDry || stop {
			t.Fatalf("got (%d, %v, %v), want (0, false, false)", code, offlineDry, stop)
		}
		out := errBuf.String()
		if !strings.Contains(out, "\r\033[2K") {
			t.Fatalf("expected in-place TTY countdown/clear sequence in stderr, got %q", out)
		}
		if !strings.Contains(out, "Network offline") || !strings.Contains(out, "Network connected") {
			t.Fatalf("unexpected styled preflight output: %q", out)
		}
	})

	t.Run("styled_retryExecCmd_header_and_summary", func(t *testing.T) {
		tmp := t.TempDir()
		cfg := config.Default()
		cfg.StateDir = tmp
		store := state.NewStore(tmp, filepath.Join(tmp, "logs"), 5, 5)
		st := &engine.Step{
			ID:        "rust",
			ShortName: "Rust",
			Lane:      state.LaneToolchains,
			Run: func(ctx context.Context, sc *engine.StepContext) {
				sc.OK("up to date")
			},
		}
		theme := ui.NewThemeWithIcons(ui.ModeColor, ui.IconUnicode)
		actions := buildReportActions(cfg, store, nil, nil, []*engine.Step{st}, nil, nil, theme)
		execCmd, res := actions.BuildRetryExec([]string{"rust"}, true, false)
		var outBuf bytes.Buffer
		execCmd.SetStdout(&outBuf)
		execCmd.SetStderr(&outBuf)
		execCmd.SetStdin(strings.NewReader(""))
		if err := execCmd.Run(); err != nil {
			t.Fatalf("styled dry-run retryExecCmd error: %v", err)
		}
		if res.Err != nil || len(res.Records) != 1 {
			t.Fatalf("unexpected res: %+v", res)
		}
		out := outBuf.String()
		for _, want := range []string{"DRY RUN", "Re-checking rust", "Rust", "up to date"} {
			if !strings.Contains(out, want) {
				t.Errorf("styled retryExecCmd output missing %q:\n%s", want, out)
			}
		}
	})
}
