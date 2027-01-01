package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func evalTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if real, err := filepath.EvalSymlinks(d); err == nil {
		return real
	}
	return d
}

type stubAppOpts struct {
	psComm       func(ctx context.Context) (string, error)
	psTable      func(ctx context.Context) (string, error)
	signalTerm   func(pid int) error
	reopenCmd    func(args ...string) error
	getUID       func() int
	getPID       func() int
	homeDir      string
	pollTimeout  time.Duration
	pollInterval time.Duration
}

func newStubAppSystem(t *testing.T, fn func(*stubAppOpts)) *automate.MacAppSystem {
	t.Helper()
	opts := stubAppOpts{
		psComm:       func(context.Context) (string, error) { return "", nil },
		psTable:      func(context.Context) (string, error) { return "99999 1 501 /usr/local/bin/macup\n", nil },
		signalTerm:   func(int) error { return nil },
		reopenCmd:    func(...string) error { return nil },
		getUID:       func() int { return 501 },
		getPID:       func() int { return 99999 },
		homeDir:      evalTempDir(t),
		pollTimeout:  30 * time.Millisecond,
		pollInterval: 2 * time.Millisecond,
	}
	if fn != nil {
		fn(&opts)
	}
	r := &stubFnRunner{run: func(ctx context.Context, spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/ps" {
			if len(spec.Args) >= 2 && spec.Args[1] == "comm=" {
				out, err := opts.psComm(ctx)
				if err != nil {
					return runner.Result{ExitCode: 1, Err: err}
				}
				return runner.Result{ExitCode: 0, Output: out}
			}
			out, err := opts.psTable(ctx)
			if err != nil {
				return runner.Result{ExitCode: 1, Err: err}
			}
			return runner.Result{ExitCode: 0, Output: out}
		}
		return runner.Result{ExitCode: 0}
	}}
	return &automate.MacAppSystem{
		Runner:       r,
		HomeDir:      opts.homeDir,
		GetUID:       opts.getUID,
		GetPID:       opts.getPID,
		SignalTerm:   opts.signalTerm,
		Reopen:       opts.reopenCmd,
		PollTimeout:  opts.pollTimeout,
		PollInterval: opts.pollInterval,
	}
}

func writeFakeBrew(t *testing.T, body string) (brewBin, callsLog string) {
	t.Helper()
	tmp := t.TempDir()
	brewBin = filepath.Join(tmp, "brew")
	callsLog = filepath.Join(tmp, "calls.log")
	// Like Homebrew, the fake knows a (newer) version for every cask it is asked about.
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in 'info --cask --json=v2 '*) echo '{\"casks\":[{\"version\":\"999999.0\"}]}'; exit 0 ;; esac\necho \"PWD=$(pwd) CLEANUP=${HOMEBREW_NO_INSTALL_CLEANUP:-} ARGS=$*\" >> %q\n%s\n", callsLog, body)
	if err := os.WriteFile(brewBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake brew: %v", err)
	}
	return brewBin, callsLog
}

func readFileText(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func TestAdoptSingleAndBatchScenarios(t *testing.T) {
	isolatedCLIHome(t)
	t.Run("open outdated app with quitOpen=false skips without calling brew", func(t *testing.T) {
		brewBin, callsLog := writeFakeBrew(t, "exit 0")
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psComm = func(context.Context) (string, error) {
				return "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome\n", nil
			}
		})
		cfg := config.Default()
		cfg.StateDir = t.TempDir()
		starter := startReportTask(execActionBase{
			cfg:    cfg,
			store:  state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5),
			appSys: sys,
			brew:   &providers.BrewEnv{Bin: brewBin},
		}, nil, ui.NewTheme(ui.ModeASCII))
		out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:     ui.TaskAdopt,
			Title:    "Approve 1 app",
			Targets:  []ui.AdoptTarget{{AppName: "Google Chrome", Cask: "google-chrome", Outdated: true}},
			QuitOpen: false,
		})
		res := out.BatchAdopt
		if res == nil || len(res.Outcomes) != 1 || res.Outcomes[0].Status != ui.AdoptStatusSkippedOpen || res.Outcomes[0].ManualClose {
			t.Fatalf("expected AdoptStatusSkippedOpen with ManualClose=false, got %+v", res)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must NEVER be invoked when skipping open app, got %q", calls)
		}
		if res.RunningApps == nil || !res.RunningApps["google chrome"] {
			t.Fatalf("expected RunningApps populated on BatchAdoptExecResult, got %+v", res.RunningApps)
		}
	})

	t.Run("open outdated app with quitOpen=true quits runs --force adopts and reopens", func(t *testing.T) {
		tmp := evalTempDir(t)
		appPath := filepath.Join(tmp, "Stats.app")
		_ = os.MkdirAll(filepath.Join(appPath, "Contents", "MacOS"), 0o755)
		_ = os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>Stats</string>
  <key>CFBundleIdentifier</key><string>eu.exelban.Stats</string>
  <key>CFBundleShortVersionString</key><string>2.11.0</string>
</dict></plist>`), 0o644)
		_ = os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", "Stats"), []byte("#!/bin/sh\necho ok\n"), 0o755)
		brewBin, callsLog := writeFakeBrew(t, "echo 'Stats installed'; exit 0")

		var signaled []int
		var reopened [][]string
		var mu sync.Mutex
		alive := true
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psComm = func(context.Context) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				if alive {
					return appPath + "/Contents/MacOS/Stats\n", nil
				}
				return "", nil
			}
			ops.psTable = func(context.Context) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				if alive {
					return fmt.Sprintf("8101 1 501 %s/Contents/MacOS/Stats\n", appPath), nil
				}
				return "", nil
			}
			ops.signalTerm = func(pid int) error {
				mu.Lock()
				defer mu.Unlock()
				signaled = append(signaled, pid)
				alive = false
				return nil
			}
			ops.reopenCmd = func(args ...string) error {
				mu.Lock()
				defer mu.Unlock()
				reopened = append(reopened, append([]string(nil), args...))
				alive = true
				return nil
			}
		})

		cfg := config.Default()
		cfg.StateDir = t.TempDir()
		cfg.Schedule.RollbackRetentionDays = 7
		starter := startReportTask(execActionBase{
			cfg:        cfg,
			store:      state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5),
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin", "MACUP_TEST_ENV=1"}),
			appSys:     sys,
			brew:       &providers.BrewEnv{Bin: brewBin},
		}, nil, ui.NewTheme(ui.ModeASCII))
		out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:     ui.TaskAdopt,
			Title:    "Adopt Stats",
			Targets:  []ui.AdoptTarget{{AppName: "Stats", Cask: "stats", Path: appPath}},
			Force:    true,
			QuitOpen: true,
		})
		res := out.Adopt
		if res == nil || res.Err != nil || res.Outcome.Status != ui.AdoptStatusAdopted {
			t.Fatalf("expected adopted outcome, got out=%+v res=%+v", out, res)
		}
		if len(signaled) != 1 || signaled[0] != 8101 {
			t.Fatalf("expected SIGTERM to 8101, got %v", signaled)
		}
		calls := readFileText(callsLog)
		wantArgs := "ARGS=install --cask --appdir=" + tmp + " --force -- stats"
		if !strings.Contains(calls, wantArgs) {
			t.Fatalf("expected %q, got %q", wantArgs, calls)
		}
		if !strings.Contains(calls, "CLEANUP=1") {
			t.Fatalf("expected HOMEBREW_NO_INSTALL_CLEANUP=1, got %q", calls)
		}
		if len(reopened) != 1 || strings.Join(reopened[0], " ") != "-g -- "+appPath {
			t.Fatalf("expected reopen -g -- %s, got %+v", appPath, reopened)
		}
		if res.RunningApps == nil || !res.RunningApps["stats"] {
			t.Fatalf("expected RunningApps populated on AdoptExecResult, got %+v", res.RunningApps)
		}
	})

	t.Run("open outdated app with quitOpen=true sets ManualClose and refuses brew on quit timeout", func(t *testing.T) {
		brewBin, callsLog := writeFakeBrew(t, "exit 0")
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.pollTimeout = 10 * time.Millisecond
			ops.pollInterval = 2 * time.Millisecond
			ops.psComm = func(context.Context) (string, error) {
				return "/Applications/Stubborn.app/Contents/MacOS/Stubborn\n", nil
			}
			ops.psTable = func(context.Context) (string, error) {
				return "8201 1 501 /Applications/Stubborn.app/Contents/MacOS/Stubborn\n", nil
			}
		})

		cfg := config.Default()
		cfg.StateDir = t.TempDir()
		starter := startReportTask(execActionBase{
			cfg: cfg, appSys: sys, brew: &providers.BrewEnv{Bin: brewBin},
		}, nil, ui.NewTheme(ui.ModeASCII))
		out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:     ui.TaskAdopt,
			Title:    "Adopt Stubborn",
			Targets:  []ui.AdoptTarget{{AppName: "Stubborn", Cask: "stubborn"}},
			Force:    true,
			QuitOpen: true,
		})
		res := out.Adopt
		if res == nil || res.Outcome.Status != ui.AdoptStatusSkippedOpen || !res.Outcome.ManualClose || res.Err == nil {
			t.Fatalf("expected SkippedOpen + ManualClose=true + non-nil Err, got outcome=%+v err=%v", res, out.Err)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must be refused when app does not exit, got %q", calls)
		}
	})

	t.Run("disabled cask returns AdoptStatusDisabled without --force retry and reopens intact app", func(t *testing.T) {
		tmp := evalTempDir(t)
		appPath := filepath.Join(tmp, "Muse.app")
		writeMinimalTestBundle(t, appPath, "Muse", "com.example.muse", "1.0")
		brewBin, callsLog := writeFakeBrew(t, `
echo "Error: Cask 'muse' has been disabled because it is discontinued upstream! It was disabled on 2026-10-01. bundle short version" >&2
exit 1
`)
		var reopened [][]string
		alive := true
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psComm = func(context.Context) (string, error) {
				if alive {
					return appPath + "/Contents/MacOS/Muse\n", nil
				}
				return "", nil
			}
			ops.psTable = func(context.Context) (string, error) {
				if alive {
					return fmt.Sprintf("8301 1 501 %s/Contents/MacOS/Muse\n", appPath), nil
				}
				return "", nil
			}
			ops.signalTerm = func(int) error { alive = false; return nil }
			ops.reopenCmd = func(args ...string) error {
				reopened = append(reopened, append([]string(nil), args...))
				return nil
			}
		})

		outcome := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brewBin},
			appSys:      sys,
			target:      ui.AdoptTarget{AppName: "Muse", Cask: "muse", Path: appPath, Outdated: false},
			runningApps: automate.RunningSet{},
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if outcome.Status != ui.AdoptStatusDisabled {
			t.Fatalf("expected AdoptStatusDisabled, got %+v", outcome)
		}
		if !strings.Contains(outcome.Reason, "2026-10-01") {
			t.Fatalf("expected disable date in summary, got %q", outcome.Reason)
		}
		if lines := strings.Split(strings.TrimSpace(readFileText(callsLog)), "\n"); len(lines) != 1 {
			t.Fatalf("disabled cask must NOT retry with --force, got %d brew calls:\n%s", len(lines), readFileText(callsLog))
		}

		// Also verify pre-install disabled failure after verified quit reopens the untouched bundle.
		outcome2 := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brewBin},
			store:       state.NewStore(tmp, tmp, 5, 5),
			execRunner:  runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:      sys,
			target:      ui.AdoptTarget{AppName: "Muse", Cask: "muse", Path: appPath, Outdated: true},
			quitOpen:    true,
			runningApps: automate.NewRunningSet("Muse"),
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if outcome2.Status != ui.AdoptStatusDisabled {
			t.Fatalf("expected AdoptStatusDisabled, got %+v", outcome2)
		}
		if len(reopened) != 1 || strings.Join(reopened[0], " ") != "-g -- "+appPath {
			t.Fatalf("expected intact app reopened after disabled pre-install failure, got %+v", reopened)
		}
	})

	t.Run("secrets in brew stderr are scrubbed before entering AdoptOutcome.Reason", func(t *testing.T) {
		ghTok := "ghp_1234567890abcdefghijklmnop123456"
		bearerTok := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.supersecretpayload999"
		brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`
echo "Error: download failed with token %s and Authorization: Bearer %s" >&2
exit 1
`, ghTok, bearerTok))

		outcome := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brewBin},
			appSys:      newStubAppSystem(t, nil),
			target:      ui.AdoptTarget{AppName: "SecretApp", Cask: "secret-app"},
			runningApps: automate.RunningSet{},
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if outcome.Status != ui.AdoptStatusFailed {
			t.Fatalf("expected AdoptStatusFailed, got %+v", outcome)
		}
		if strings.Contains(outcome.Reason, ghTok) || strings.Contains(outcome.Reason, "1234567890") ||
			strings.Contains(outcome.Reason, bearerTok) || strings.Contains(outcome.Reason, "supersecretpayload") {
			t.Fatalf("secret leaked into AdoptOutcome.Reason: %q", outcome.Reason)
		}
		if !strings.Contains(outcome.Reason, "[REDACTED") {
			t.Fatalf("expected redacted placeholder in AdoptOutcome.Reason, got %q", outcome.Reason)
		}
	})

	t.Run("invalid cask token is rejected BEFORE touching any running app", func(t *testing.T) {
		brewBin, callsLog := writeFakeBrew(t, "exit 0")
		var signaled []int
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psTable = func(context.Context) (string, error) {
				return "9101 1 501 /Applications/Chrome.app/Contents/MacOS/Chrome\n", nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		outcome := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brewBin},
			appSys:      sys,
			target:      ui.AdoptTarget{AppName: "Chrome", Cask: "--evil", Outdated: true},
			forceAll:    true,
			quitOpen:    true,
			runningApps: automate.NewRunningSet("Chrome"),
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if outcome.Status != ui.AdoptStatusFailed {
			t.Fatalf("expected AdoptStatusFailed for invalid token, got %+v", outcome)
		}
		if len(signaled) != 0 {
			t.Fatalf("invalid cask token must NEVER signal running apps, got %v", signaled)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("invalid cask token must NEVER run brew, got %q", calls)
		}
	})

	t.Run("smart version-mismatch retry works on closed app and skips when open without quitOpen", func(t *testing.T) {
		brewBin, callsLog := writeFakeBrew(t, `
case "$*" in
  *"--adopt"*)
    echo "Error: It seems there is already an App at '/Applications/Tool.app' with bundle short version 1.0." >&2
    exit 1
    ;;
  *"--force"*)
    echo "upgraded via force"
    exit 0
    ;;
esac
`)
		// Closed app retries with --force and succeeds.
		tmp := evalTempDir(t)
		appPath := filepath.Join(tmp, "Tool.app")
		writeMinimalTestBundle(t, appPath, "Tool", "com.example.tool", "1.0")
		var mismatch bool
		o1 := adoptSingleCask(adoptCaskParams{
			brew:            &providers.BrewEnv{Bin: brewBin},
			store:           state.NewStore(tmp, tmp, 5, 5),
			execRunner:      runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:          newStubAppSystem(t, nil),
			target:          ui.AdoptTarget{AppName: "Tool", Cask: "tool", Path: appPath},
			runningApps:     automate.RunningSet{},
			neutralDir:      t.TempDir(),
			out:             &bytes.Buffer{},
			versionMismatch: &mismatch,
		})
		if o1.Status != ui.AdoptStatusAdopted || !mismatch {
			t.Fatalf("expected closed version-mismatch auto-retry to adopt, got outcome=%+v mismatch=%v", o1, mismatch)
		}
		calls := readFileText(callsLog)
		if !strings.Contains(calls, "--adopt -- tool") || !strings.Contains(calls, "--force -- tool") {
			t.Fatalf("expected --adopt followed by --force retry, got:\n%s", calls)
		}

		// Open app with quitOpen=false must NOT retry --force.
		brewBin2, callsLog2 := writeFakeBrew(t, `
echo "Error: bundle short version mismatch" >&2
exit 1
`)
		o2 := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brewBin2},
			appSys:      newStubAppSystem(t, nil),
			target:      ui.AdoptTarget{AppName: "Tool", Cask: "tool"},
			quitOpen:    false,
			runningApps: automate.NewRunningSet("Tool"),
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if o2.Status != ui.AdoptStatusSkippedOpen || o2.ManualClose {
			t.Fatalf("expected AdoptStatusSkippedOpen (ManualClose=false) on open version mismatch, got %+v", o2)
		}
		if strings.Contains(readFileText(callsLog2), "--force") {
			t.Fatalf("must never invoke --force on open app when quitOpen=false:\n%s", readFileText(callsLog2))
		}
	})

	t.Run("lock contention prevents concurrent adopt, deferred, batchCached, migrate, and cmdAdopt", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		held, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("AcquireLock: %v", err)
		}
		defer held.Release()

		brewBin, callsLog := writeFakeBrew(t, "exit 0")
		sys := newStubAppSystem(t, nil)
		cfg := config.Default()
		cfg.StateDir = tmp
		brewEnv := &providers.BrewEnv{Bin: brewBin}

		base := execActionBase{cfg: cfg, store: store, appSys: sys, brew: brewEnv}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))

		aOut, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind: ui.TaskAdopt, Title: "Adopt Stats",
			Targets: []ui.AdoptTarget{{AppName: "Stats", Cask: "stats"}},
		})
		if aOut.Adopt == nil || aOut.Adopt.Err == nil || !strings.Contains(aOut.Adopt.Err.Error(), "already running") {
			t.Fatalf("adopt task expected lock error, got %+v", aOut)
		}

		dOut, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind: ui.TaskUpgrade, PkgKind: "cask",
			CachedTargets: []ui.CachedUpgradeTarget{{AppName: "Stats", Name: "stats", Kind: "cask"}},
		})
		if dOut.Deferred == nil || dOut.Deferred.Err == nil || !strings.Contains(dOut.Deferred.Err.Error(), "already running") {
			t.Fatalf("deferred upgrade task expected lock error, got %+v", dOut)
		}

		bOut, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:          ui.TaskUpgrade,
			CachedTargets: []ui.CachedUpgradeTarget{{Name: "jq", Kind: "formula"}},
		})
		if bOut.BatchCached == nil || bOut.BatchCached.Err == nil || !strings.Contains(bOut.BatchCached.Err.Error(), "already running") {
			t.Fatalf("batch cached task expected lock error, got %+v", bOut)
		}

		mOut, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind: ui.TaskMigrate, OldPkg: "oldpkg", Replacement: "newpkg", PkgKind: "formula",
		})
		if mOut.Migrate == nil || mOut.Migrate.Err == nil || !strings.Contains(mOut.Migrate.Err.Error(), "already running") {
			t.Fatalf("migrate task expected lock error, got %+v", mOut)
		}

		prevScan := scanUnmanagedAppsFn
		scanUnmanagedAppsFn = func(context.Context, runner.Runner, *config.Config, *providers.BrewEnv, bool) []state.UnmanagedApp {
			return []state.UnmanagedApp{{Name: "Stats", HomebrewCask: "stats"}}
		}
		t.Cleanup(func() { scanUnmanagedAppsFn = prevScan })
		rc := cmdAdopt(context.Background(), cfg, store, &stubFnRunner{}, brewEnv, cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true})
		if rc != 3 {
			t.Fatalf("cmdAdopt under held lock = exit %d, want 3", rc)
		}

		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must not run when lock is held, got %q", calls)
		}
	})

	t.Run("safe reopen policy reopens on pre-install 403 but NOT on mid-install failure", func(t *testing.T) {
		tmp := evalTempDir(t)
		appPath := filepath.Join(tmp, "VendorApp.app")
		writeMinimalTestBundle(t, appPath, "VendorApp", "com.example.vendor", "1.0")
		store := state.NewStore(tmp, tmp, 5, 5)
		execRunner := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})

		brew403, _ := writeFakeBrew(t, `echo "curl: (22) The requested URL returned error: 403" >&2; exit 1`)
		brewUnknown, _ := writeFakeBrew(t, `echo "Error: Permission denied moving app bundle" >&2; exit 1`)

		var reopened [][]string
		alive := true
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psTable = func(context.Context) (string, error) {
				if alive {
					return fmt.Sprintf("9301 1 501 %s/Contents/MacOS/VendorApp\n", appPath), nil
				}
				return "", nil
			}
			ops.signalTerm = func(int) error { alive = false; return nil }
			ops.reopenCmd = func(args ...string) error {
				reopened = append(reopened, append([]string(nil), args...))
				return nil
			}
		})

		o1 := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brew403},
			store:       store,
			execRunner:  execRunner,
			appSys:      sys,
			target:      ui.AdoptTarget{AppName: "VendorApp", Cask: "vendor-app", Path: appPath, Outdated: true},
			quitOpen:    true,
			runningApps: automate.NewRunningSet("VendorApp"),
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if o1.Status != ui.AdoptStatusFailed {
			t.Fatalf("expected failed on 403, got %+v", o1)
		}
		if len(reopened) != 1 {
			t.Fatalf("expected untouched app reopened on pre-install 403, got %+v", reopened)
		}

		// Reset alive=true for unknown mid/post-install error: must NOT reopen!
		alive = true
		reopened = nil
		o2 := adoptSingleCask(adoptCaskParams{
			brew:        &providers.BrewEnv{Bin: brewUnknown},
			store:       store,
			execRunner:  execRunner,
			appSys:      sys,
			target:      ui.AdoptTarget{AppName: "VendorApp", Cask: "vendor-app", Path: appPath, Outdated: true},
			quitOpen:    true,
			runningApps: automate.NewRunningSet("VendorApp"),
			neutralDir:  t.TempDir(),
			out:         &bytes.Buffer{},
		})
		if o2.Status != ui.AdoptStatusFailed {
			t.Fatalf("expected failed on unknown error, got %+v", o2)
		}
		if len(reopened) != 0 {
			t.Fatalf("must NOT reopen app after non-pre-install failure, got %+v", reopened)
		}
	})
}

func TestDeferredBatchCachedAndCmdAdoptParity(t *testing.T) {
	isolatedCLIHome(t)
	// 1. buildReportActions wires DetectRunningApps.
	actions := buildReportActions(config.Default(), nil, nil, nil, nil, nil, nil)
	if actions.DetectRunningApps == nil {
		t.Fatal("buildReportActions must wire DetectRunningApps")
	}

	// 2. deferred & batch cached tasks refuse brew on quit timeout AND surface triage.Summary on 403.
	brewBin, callsLog := writeFakeBrew(t, "exit 0")
	busySys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.pollTimeout = 10 * time.Millisecond
		ops.pollInterval = 2 * time.Millisecond
		ops.psTable = func(context.Context) (string, error) {
			return "9201 1 501 /Applications/BusyApp.app/Contents/MacOS/BusyApp\n", nil
		}
	})
	cfg := config.Default()
	cfg.StateDir = t.TempDir()

	busyStarter := startReportTask(execActionBase{cfg: cfg, appSys: busySys, brew: &providers.BrewEnv{Bin: brewBin}}, nil, ui.NewTheme(ui.ModeASCII))
	dOut, _, _ := runTaskToOutcome(t, busyStarter, context.Background(), ui.TaskRequest{
		Kind: ui.TaskUpgrade, PkgKind: "cask",
		CachedTargets: []ui.CachedUpgradeTarget{{AppName: "BusyApp", Name: "busy-app", Kind: "cask"}},
	})
	if dOut.Deferred == nil || dOut.Deferred.Err == nil || !strings.Contains(dOut.Deferred.Err.Error(), "still running") {
		t.Fatalf("expected deferred upgrade refusal error, got %+v", dOut)
	}

	bOut, _, _ := runTaskToOutcome(t, busyStarter, context.Background(), ui.TaskRequest{
		Kind:          ui.TaskUpgrade,
		CachedTargets: []ui.CachedUpgradeTarget{{AppName: "BusyApp", Name: "busy-app", Kind: "cask"}},
	})
	if bOut.BatchCached == nil || len(bOut.BatchCached.Failed) != 1 || bOut.BatchCached.Failed[0] != "busy-app" {
		t.Fatalf("expected batch cached task to record busy-app failed on quit timeout, got %+v", bOut)
	}
	if calls := readFileText(callsLog); calls != "" {
		t.Fatalf("brew upgrade must NEVER run when app refused to quit, got %q", calls)
	}

	// Triaged 403 error replaces raw "exit status 1" on deferred upgrade task.
	brew403, _ := writeFakeBrew(t, `echo "curl: (22) The requested URL returned error: 403" >&2; exit 1`)
	starter403 := startReportTask(execActionBase{cfg: cfg, appSys: newStubAppSystem(t, nil), brew: &providers.BrewEnv{Bin: brew403}}, nil, ui.NewTheme(ui.ModeASCII))
	d403Out, _, d403Logs := runTaskToOutcome(t, starter403, context.Background(), ui.TaskRequest{
		Kind: ui.TaskUpgrade, PkgKind: "cask",
		CachedTargets: []ui.CachedUpgradeTarget{{AppName: "ClosedApp", Name: "closed-app", Kind: "cask"}},
	})
	if d403Out.Deferred == nil || d403Out.Deferred.Err == nil || !strings.Contains(d403Out.Deferred.Err.Error(), "403") {
		t.Fatalf("expected triaged 403 summary in Err, got %+v", d403Out)
	}
	if strings.Contains(d403Logs, "Quitting") {
		t.Fatalf("closed app must NOT print Quitting, got:\n%s", d403Logs)
	}

	// 3. CLI runAdoptTargets: per-cask DetectRunningApps refresh, disabled/403 triage, secret redaction, and InvalidatePlan.
	storeDir := t.TempDir()
	store := state.NewStore(storeDir, storeDir, 5, 5)
	_ = store.SavePlan(&state.PrefetchPlan{SchemaVersion: 1, BrewOutdated: []byte(`{}`), GeneratedAt: time.Now()})
	psCalls := 0
	ghTok := "ghp_1234567890abcdefghijklmnop123456"
	mr := &stubFnRunner{run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/ps" {
			psCalls++
			if psCalls == 2 {
				return runner.Result{Output: "/Applications/MidOpen.app/Contents/MacOS/MidOpen\n"}
			}
			return runner.Result{}
		}
		cask := spec.Args[len(spec.Args)-1]
		switch cask {
		case "good-app":
			return runner.Result{ExitCode: 0}
		case "dead-app":
			return runner.Result{ExitCode: 1, Output: "Error: Cask 'dead-app' has been disabled on 2026-10-01. bundle short version"}
		default:
			return runner.Result{ExitCode: 1, Output: "curl: (22) The requested URL returned error: 403 token=" + ghTok}
		}
	}}
	cfg.StateDir = storeDir
	var adopted, skipped, failed int
	_, out := captureStdout(t, func() int {
		adopted, skipped, _, failed = runAdoptTargets(context.Background(), cfg, store, mr, &providers.BrewEnv{Bin: "/opt/homebrew/bin/brew"}, []state.UnmanagedApp{
			{Name: "GoodApp", HomebrewCask: "good-app"},
			{Name: "MidOpen", HomebrewCask: "mid-open"},
			{Name: "DeadApp", HomebrewCask: "dead-app"},
			{Name: "DeniedApp", HomebrewCask: "denied-app"},
		}, false, nil, ui.NewTheme(ui.ModeASCII))
		return 0
	})
	if adopted != 1 || skipped != 1 || failed != 2 {
		t.Fatalf("runAdoptTargets counts = (%d,%d,%d), want (1,1,2); out:\n%s", adopted, skipped, failed, out)
	}
	if psCalls != 4 {
		t.Fatalf("expected per-cask DetectRunningApps (4 ps calls), got %d", psCalls)
	}
	if strings.Contains(out, ghTok) || strings.Contains(out, "macup adopt --force dead-app") {
		t.Fatalf("runAdoptTargets leaked secret or suggested --force for disabled cask:\n%s", out)
	}
	if !strings.Contains(out, "2026-10-01") || !strings.Contains(out, "HTTP 403") {
		t.Fatalf("runAdoptTargets missing disabled date or 403 triage:\n%s", out)
	}
	if plan, err := store.LoadPlan(); err == nil && plan != nil && len(plan.BrewOutdated) > 0 {
		t.Fatalf("expected store.InvalidatePlan() after adoption, still loaded %+v", plan)
	}
}
