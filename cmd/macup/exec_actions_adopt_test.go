package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

func withStubAppOps(t *testing.T, fn func(*appProcessOps)) {
	t.Helper()
	prev := execAppOps
	ops := defaultAppProcessOps()
	ops.pollTimeout = 30 * time.Millisecond
	ops.pollInterval = 2 * time.Millisecond
	ops.getUID = func() int { return 501 }
	ops.getPID = func() int { return 99999 }
	fakeHome := evalTempDir(t)
	ops.homeDir = func() (string, error) { return fakeHome, nil }
	ops.psComm = func(context.Context) (string, error) { return "", nil }
	ops.psTable = func(context.Context) (string, error) { return "99999 1 501 /usr/local/bin/macup\n", nil }
	ops.signalTerm = func(int) error { return nil }
	ops.reopenCmd = func(...string) error { return nil }
	if fn != nil {
		fn(&ops)
	}
	execAppOps = ops
	t.Cleanup(func() { execAppOps = prev })
}

func writeFakeBrew(t *testing.T, body string) (brewBin, callsLog string) {
	t.Helper()
	tmp := t.TempDir()
	brewBin = filepath.Join(tmp, "brew")
	callsLog = filepath.Join(tmp, "calls.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"PWD=$(pwd) CLEANUP=${HOMEBREW_NO_INSTALL_CLEANUP:-} ARGS=$*\" >> %q\n%s\n", callsLog, body)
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

func TestDetectOpenAppSetAndIsCaskAppRunning(t *testing.T) {
	withStubAppOps(t, func(ops *appProcessOps) {
		ops.psComm = func(context.Context) (string, error) {
			return strings.Join([]string{
				"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
				"/Applications/Stats.app/Contents/MacOS/Stats",
				"/Applications/Dropbox.app/Contents/PlugIns/FinderSync.appex/Contents/MacOS/FinderSync",
				"/Applications/Raycast.app/Contents/XPCServices/Helper.xpc/Contents/MacOS/Helper",
				"/Applications/Tools/Custom App.app/Contents/MacOS/Custom App",
			}, "\n"), nil
		}
	})

	running := detectOpenAppSet()
	if !running["google chrome"] || !running["stats"] || !running["custom app"] {
		t.Fatalf("expected main apps detected without .app suffix, got %+v", running)
	}
	if running["dropbox"] || running["raycast"] {
		t.Fatalf("expected .appex and XPCServices to be ignored, got %+v", running)
	}

	// Checks appPath basename & appName, and does NOT fall back to cask when appName/appPath are set.
	if !isCaskAppRunning("unrelated-token", "Not Running", "/Applications/Tools/Custom App.app", running) {
		t.Fatal("expected appPath basename match to detect running app")
	}
	if isCaskAppRunning("stats", "Different App", "/Applications/Different App.app", running) {
		t.Fatal("must not fall back to cask token when appName/appPath are present")
	}
	if !isCaskAppRunning("google-chrome", "", "", running) {
		expected := "fallback to cask token when both appName and appPath are empty"
		t.Fatalf("expected %s", expected)
	}
}

func TestResolveAppBundlePathAndReopenSafety(t *testing.T) {
	tmp := evalTempDir(t)
	realApp := filepath.Join(tmp, "Stats.app")
	if err := os.MkdirAll(realApp, 0o755); err != nil {
		t.Fatal(err)
	}
	linkApp := filepath.Join(tmp, "Link.app")
	if err := os.Symlink(realApp, linkApp); err != nil {
		t.Fatal(err)
	}
	// Symlinked parent directory containing a real .app bundle (like symlinked ~/Applications or /var -> /private/var).
	realParent := filepath.Join(tmp, "real-apps")
	parentApp := filepath.Join(realParent, "LinkedParent.app")
	if err := os.MkdirAll(parentApp, 0o755); err != nil {
		t.Fatal(err)
	}
	symParent := filepath.Join(tmp, "sym-apps")
	if err := os.Symlink(realParent, symParent); err != nil {
		t.Fatal(err)
	}
	homeApps := filepath.Join(tmp, "home", "Applications")
	homeApp := filepath.Join(homeApps, "HomeTool.app")
	if err := os.MkdirAll(homeApp, 0o755); err != nil {
		t.Fatal(err)
	}

	var reopenCalls [][]string
	withStubAppOps(t, func(ops *appProcessOps) {
		ops.homeDir = func() (string, error) { return filepath.Join(tmp, "home"), nil }
		ops.reopenCmd = func(args ...string) error {
			reopenCalls = append(reopenCalls, append([]string(nil), args...))
			return nil
		}
	})

	if got := resolveAppBundlePath("Stats", realApp); got != realApp {
		t.Fatalf("resolveAppBundlePath(realApp) = %q, want %q", got, realApp)
	}
	if got := resolveAppBundlePath("LinkedParent", filepath.Join(symParent, "LinkedParent.app")); got != parentApp {
		t.Fatalf("resolveAppBundlePath(symlinked parent) = %q, want canonical %q", got, parentApp)
	}
	if got := resolveAppBundlePath("Link", linkApp); got != "" {
		t.Fatalf("resolveAppBundlePath must reject symlink .app, got %q", got)
	}
	if got := resolveAppBundlePath("HomeTool", ""); got != homeApp {
		t.Fatalf("resolveAppBundlePath(~/Applications) = %q, want %q", got, homeApp)
	}
	for _, bad := range []string{"-evil", "../Stats", "Foo/Bar", ".."} {
		if got := resolveAppBundlePath(bad, ""); got != "" {
			t.Fatalf("resolveAppBundlePath(%q) = %q, want empty", bad, got)
		}
	}

	// Reopen with resolved path uses `-g -- <path>`.
	reopenAppDetached("Stats", realApp)
	// Reopen without bundle on disk falls back to `-g -a <name>`.
	reopenAppDetached("UnlistedApp", "")
	// Dangerous names must never invoke open.
	reopenAppDetached("-flag", "")
	reopenAppDetached("bad/name", "")

	if len(reopenCalls) != 2 {
		t.Fatalf("expected exactly 2 reopen calls, got %d: %+v", len(reopenCalls), reopenCalls)
	}
	if strings.Join(reopenCalls[0], " ") != "-g -- "+realApp {
		t.Fatalf("first reopen args = %v, want [-g -- %s]", reopenCalls[0], realApp)
	}
	if strings.Join(reopenCalls[1], " ") != "-g -a UnlistedApp" {
		t.Fatalf("second reopen args = %v, want [-g -a UnlistedApp]", reopenCalls[1])
	}
}

func TestQuitAppAndVerifyBranches(t *testing.T) {
	t.Run("immediate exit on SIGTERM via symlinked parent and prints Quitting", func(t *testing.T) {
		tmp := evalTempDir(t)
		realDir := filepath.Join(tmp, "real")
		realApp := filepath.Join(realDir, "Stats.app")
		_ = os.MkdirAll(realApp, 0o755)
		symDir := filepath.Join(tmp, "sym")
		_ = os.Symlink(realDir, symDir)
		symApp := filepath.Join(symDir, "Stats.app")

		var signaled []int
		alive := true
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.psTable = func(context.Context) (string, error) {
				if alive {
					return fmt.Sprintf("4101 1 501 %s/Contents/MacOS/Stats\n4102 1 0 %s/Contents/MacOS/Stats\n99999 1 501 /usr/local/bin/macup\n", realApp, realApp), nil
				}
				return "99999 1 501 /usr/local/bin/macup\n", nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				alive = false
				return nil
			}
		})

		var buf bytes.Buffer
		didQuit, exited, _ := quitAppAndVerify("Stats", symApp, &buf)
		if !didQuit || !exited {
			t.Fatalf("got (didQuit=%v, exited=%v), want (true, true)", didQuit, exited)
		}
		if len(signaled) != 1 || signaled[0] != 4101 {
			t.Fatalf("expected SIGTERM strictly to UID-owned main PID 4101, got %v", signaled)
		}
		if !strings.Contains(buf.String(), "==> Quitting Stats cleanly") {
			t.Fatalf("expected Quitting message before SIGTERM, got %q", buf.String())
		}
	})

	t.Run("multi-tick wait until Frameworks helper exits", func(t *testing.T) {
		tmp := evalTempDir(t)
		appPath := filepath.Join(tmp, "Google Chrome.app")
		_ = os.MkdirAll(appPath, 0o755)

		var signaled []int
		pollCount := 0
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.psTable = func(context.Context) (string, error) {
				pollCount++
				switch pollCount {
				case 1:
					return fmt.Sprintf("5101 1 501 %s/Contents/MacOS/Google Chrome\n5102 5101 501 %s/Contents/Frameworks/Helper.app/Contents/MacOS/Helper\n", appPath, appPath), nil
				case 2, 3:
					return fmt.Sprintf("5102 1 501 %s/Contents/Frameworks/Helper.app/Contents/MacOS/Helper\n", appPath), nil
				default:
					return "", nil
				}
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		didQuit, exited, _ := quitAppAndVerify("Google Chrome", appPath, io.Discard)
		if !didQuit || !exited {
			t.Fatalf("got (didQuit=%v, exited=%v), want (true, true)", didQuit, exited)
		}
		if len(signaled) != 1 || signaled[0] != 5101 {
			t.Fatalf("must only SIGTERM main PID 5101 (never helper 5102), got %v", signaled)
		}
		if pollCount < 4 {
			t.Fatalf("expected multi-tick polling until helper exited, got pollCount=%d", pollCount)
		}
	})

	t.Run("fail-closed timeout refusal when still running", func(t *testing.T) {
		var signaled []int
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.pollTimeout = 10 * time.Millisecond
			ops.pollInterval = 2 * time.Millisecond
			ops.psTable = func(context.Context) (string, error) {
				return "6101 1 501 /Applications/Stubborn.app/Contents/MacOS/Stubborn\n", nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		didQuit, exited, reason := quitAppAndVerify("Stubborn", "", io.Discard)
		if !didQuit || exited || !strings.Contains(reason, "still running") {
			t.Fatalf("got (didQuit=%v, exited=%v, reason=%q), want (true, false, still running)", didQuit, exited, reason)
		}
		if len(signaled) != 1 || signaled[0] != 6101 {
			t.Fatalf("expected SIGTERM to 6101, got %v", signaled)
		}
	})

	t.Run("fail-closed when psTable fails", func(t *testing.T) {
		var signaled []int
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.psTable = func(context.Context) (string, error) { return "", errors.New("ps failed") }
			ops.signalTerm = func(pid int) error { signaled = append(signaled, pid); return nil }
		})
		didQuit, exited, reason := quitAppAndVerify("Stats", "", io.Discard)
		if didQuit || exited || !strings.Contains(reason, "could not inspect running processes") {
			t.Fatalf("expected fail-closed ps error, got (didQuit=%v, exited=%v, reason=%q)", didQuit, exited, reason)
		}
		if len(signaled) != 0 {
			t.Fatalf("must not signal on ps error, got %v", signaled)
		}
	})

	t.Run("ignores appex and XPCServices so already-closed returns (false, true) silently", func(t *testing.T) {
		var signaled []int
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.psTable = func(context.Context) (string, error) {
				return strings.Join([]string{
					"7101 1 501 /Applications/Dropbox.app/Contents/PlugIns/FinderSync.appex/Contents/MacOS/FinderSync",
					"7102 1 501 /Applications/Dropbox.app/Contents/XPCServices/Helper.xpc/Contents/MacOS/Helper",
				}, "\n"), nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		var buf bytes.Buffer
		didQuit, exited, _ := quitAppAndVerify("Dropbox", "", &buf)
		if didQuit || !exited {
			t.Fatalf("got (didQuit=%v, exited=%v), want (false, true)", didQuit, exited)
		}
		if len(signaled) != 0 {
			t.Fatalf("must not signal anything for already-closed app, got %v", signaled)
		}
		if buf.Len() != 0 {
			t.Fatalf("must NOT print Quitting message for already-closed app, got %q", buf.String())
		}
	})

	t.Run("helper without main executable fails closed (false, false)", func(t *testing.T) {
		var signaled []int
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.psTable = func(context.Context) (string, error) {
				return "7201 1 501 /Applications/Orphan.app/Contents/Frameworks/Helper.app/Contents/MacOS/Helper\n", nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		didQuit, exited, reason := quitAppAndVerify("Orphan", "", io.Discard)
		if didQuit || exited || !strings.Contains(reason, "helper process") {
			t.Fatalf("got (didQuit=%v, exited=%v, reason=%q), want (false, false, helper process)", didQuit, exited, reason)
		}
		if len(signaled) != 0 {
			t.Fatalf("must not signal unknown helper, got %v", signaled)
		}
	})

	t.Run("refuses to quit current ancestor terminal or host IDE in single ps snapshot", func(t *testing.T) {
		var signaled []int
		psCalls := 0
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.getPID = func() int { return 8300 }
			ops.psTable = func(context.Context) (string, error) {
				psCalls++
				return strings.Join([]string{
					"8300 8200 501 /usr/local/bin/macup",
					"8200 8100 501 /bin/zsh",
					"8100 1 501 /Applications/Ghostty.app/Contents/MacOS/ghostty",
				}, "\n"), nil
			}
			ops.signalTerm = func(pid int) error {
				signaled = append(signaled, pid)
				return nil
			}
		})

		var buf bytes.Buffer
		didQuit, exited, reason := quitAppAndVerify("Ghostty", "", &buf)
		if didQuit || exited || !strings.Contains(reason, "cannot quit current terminal") {
			t.Fatalf("expected ancestor guard refusal, got (didQuit=%v, exited=%v, reason=%q)", didQuit, exited, reason)
		}
		if len(signaled) != 0 {
			t.Fatalf("must NEVER SIGTERM an ancestor terminal/host IDE, got %v", signaled)
		}
		if psCalls != 1 {
			t.Fatalf("expected single psTable snapshot, got %d calls", psCalls)
		}
		if buf.Len() != 0 {
			t.Fatalf("must NOT print Quitting when ancestor guard refuses, got %q", buf.String())
		}
	})
}

func TestAdoptSingleAndBatchScenarios(t *testing.T) {
	t.Run("open outdated app with quitOpen=false skips without calling brew", func(t *testing.T) {
		brewBin, callsLog := writeFakeBrew(t, "exit 0")
		withStubAppOps(t, func(ops *appProcessOps) {
			ops.psComm = func(context.Context) (string, error) {
				return "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome\n", nil
			}
		})
		res := &ui.BatchAdoptExecResult{}
		cfg := config.Default()
		cfg.StateDir = t.TempDir()
		cmd := &batchAdoptExecCmd{
			cfg:      cfg,
			store:    state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5),
			brew:     &providers.BrewEnv{Bin: brewBin},
			targets:  []ui.AdoptTarget{{AppName: "Google Chrome", Cask: "google-chrome", Outdated: true}},
			quitOpen: false,
			res:      res,
		}
		cmd.SetStdin(strings.NewReader("\n"))
		cmd.SetStdout(&bytes.Buffer{})
		if err := cmd.Run(); err != nil {
			t.Fatalf("Run() err: %v", err)
		}
		if len(res.Outcomes) != 1 || res.Outcomes[0].Status != ui.AdoptStatusSkippedOpen || res.Outcomes[0].ManualClose {
			t.Fatalf("expected AdoptStatusSkippedOpen with ManualClose=false, got %+v", res.Outcomes)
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
		withStubAppOps(t, func(ops *appProcessOps) {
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
		res := &ui.AdoptExecResult{AppName: "Stats", Cask: "stats"}
		cmd := &adoptExecCmd{
			cfg:        cfg,
			store:      state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5),
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin", "MACUP_TEST_ENV=1"}),
			brew:       &providers.BrewEnv{Bin: brewBin},
			appName:    "Stats",
			cask:       "stats",
			appPath:    appPath,
			force:      true,
			quitOpen:   true,
			res:        res,
		}
		cmd.SetStdin(strings.NewReader("\n"))
		cmd.SetStdout(&bytes.Buffer{})
		if err := cmd.Run(); err != nil {
			t.Fatalf("Run() err: %v", err)
		}
		if res.Err != nil || res.Outcome.Status != ui.AdoptStatusAdopted {
			t.Fatalf("expected adopted outcome, got err=%v outcome=%+v", res.Err, res.Outcome)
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
		withStubAppOps(t, func(ops *appProcessOps) {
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
		res := &ui.AdoptExecResult{AppName: "Stubborn", Cask: "stubborn"}
		cmd := &adoptExecCmd{
			cfg:      cfg,
			brew:     &providers.BrewEnv{Bin: brewBin},
			appName:  "Stubborn",
			cask:     "stubborn",
			force:    true,
			quitOpen: true,
			res:      res,
		}
		cmd.SetStdin(strings.NewReader("\n"))
		cmd.SetStdout(&bytes.Buffer{})
		_ = cmd.Run()
		if res.Outcome.Status != ui.AdoptStatusSkippedOpen || !res.Outcome.ManualClose || res.Err == nil {
			t.Fatalf("expected SkippedOpen + ManualClose=true + non-nil Err, got outcome=%+v err=%v", res.Outcome, res.Err)
		}
		if calls := readFileText(callsLog); calls != "" {
			t.Fatalf("brew must be refused when app does not exit, got %q", calls)
		}
	})

	t.Run("disabled cask returns AdoptStatusDisabled without --force retry and reopens intact app", func(t *testing.T) {
		tmp := evalTempDir(t)
		appPath := filepath.Join(tmp, "Muse.app")
		_ = os.MkdirAll(appPath, 0o755)
		brewBin, callsLog := writeFakeBrew(t, `
echo "Error: Cask 'muse' has been disabled because it is discontinued upstream! It was disabled on 2026-10-01. bundle short version" >&2
exit 1
`)
		var reopened [][]string
		alive := true
		withStubAppOps(t, func(ops *appProcessOps) {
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
			target:      ui.AdoptTarget{AppName: "Muse", Cask: "muse", Path: appPath, Outdated: false},
			runningApps: map[string]bool{},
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
			target:      ui.AdoptTarget{AppName: "Muse", Cask: "muse", Path: appPath, Outdated: true},
			quitOpen:    true,
			runningApps: map[string]bool{"muse": true},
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
			target:      ui.AdoptTarget{AppName: "SecretApp", Cask: "secret-app"},
			runningApps: map[string]bool{},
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
		withStubAppOps(t, func(ops *appProcessOps) {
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
			target:      ui.AdoptTarget{AppName: "Chrome", Cask: "--evil", Outdated: true},
			forceAll:    true,
			quitOpen:    true,
			runningApps: map[string]bool{"chrome": true},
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
		var mismatch bool
		o1 := adoptSingleCask(adoptCaskParams{
			brew:            &providers.BrewEnv{Bin: brewBin},
			target:          ui.AdoptTarget{AppName: "Tool", Cask: "tool"},
			runningApps:     map[string]bool{},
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
			target:      ui.AdoptTarget{AppName: "Tool", Cask: "tool"},
			quitOpen:    false,
			runningApps: map[string]bool{"tool": true},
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
		withStubAppOps(t, nil)
		cfg := config.Default()
		cfg.StateDir = tmp
		brewEnv := &providers.BrewEnv{Bin: brewBin}

		aRes := &ui.AdoptExecResult{AppName: "Stats", Cask: "stats"}
		aCmd := &adoptExecCmd{cfg: cfg, store: store, brew: brewEnv, appName: "Stats", cask: "stats", res: aRes}
		aCmd.SetStdout(&bytes.Buffer{})
		_ = aCmd.Run()
		if aRes.Err == nil || !strings.Contains(aRes.Err.Error(), "already running") {
			t.Fatalf("adoptExecCmd expected lock error, got %v", aRes.Err)
		}

		dRes := &ui.DeferredUpgradeExecResult{AppName: "Stats", Cask: "stats", Kind: "cask"}
		dCmd := &deferredUpgradeExecCmd{cfg: cfg, store: store, brew: brewEnv, appName: "Stats", cask: "stats", pkgKind: "cask", res: dRes}
		dCmd.SetStdout(&bytes.Buffer{})
		_ = dCmd.Run()
		if dRes.Err == nil || !strings.Contains(dRes.Err.Error(), "already running") {
			t.Fatalf("deferredUpgradeExecCmd expected lock error, got %v", dRes.Err)
		}

		bRes := &ui.BatchCachedExecResult{}
		bCmd := &batchCachedExecCmd{cfg: cfg, store: store, brew: brewEnv, targets: []ui.CachedUpgradeTarget{{Name: "jq", Kind: "formula"}}, res: bRes}
		bCmd.SetStdout(&bytes.Buffer{})
		_ = bCmd.Run()
		if bRes.Err == nil || !strings.Contains(bRes.Err.Error(), "already running") {
			t.Fatalf("batchCachedExecCmd expected lock error, got %v", bRes.Err)
		}

		mRes := &ui.MigrateExecResult{OldPkg: "oldpkg", Replacement: "newpkg", Kind: "formula"}
		mCmd := &migrateExecCmd{cfg: cfg, store: store, brew: brewEnv, oldPkg: "oldpkg", replacement: "newpkg", pkgKind: "formula", res: mRes}
		mCmd.SetStdout(&bytes.Buffer{})
		_ = mCmd.Run()
		if mRes.Err == nil || !strings.Contains(mRes.Err.Error(), "already running") {
			t.Fatalf("migrateExecCmd expected lock error, got %v", mRes.Err)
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
		_ = os.MkdirAll(appPath, 0o755)

		brew403, _ := writeFakeBrew(t, `echo "curl: (22) The requested URL returned error: 403" >&2; exit 1`)
		brewUnknown, _ := writeFakeBrew(t, `echo "Error: Permission denied moving app bundle" >&2; exit 1`)

		var reopened [][]string
		alive := true
		withStubAppOps(t, func(ops *appProcessOps) {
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
			target:      ui.AdoptTarget{AppName: "VendorApp", Cask: "vendor-app", Path: appPath, Outdated: true},
			quitOpen:    true,
			runningApps: map[string]bool{"vendorapp": true},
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
			target:      ui.AdoptTarget{AppName: "VendorApp", Cask: "vendor-app", Path: appPath, Outdated: true},
			quitOpen:    true,
			runningApps: map[string]bool{"vendorapp": true},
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
	// 1. buildReportActions wires DetectRunningApps.
	actions := buildReportActions(config.Default(), nil, nil, nil, nil, nil, nil)
	if actions.DetectRunningApps == nil {
		t.Fatal("buildReportActions must wire DetectRunningApps")
	}

	// 2. deferredUpgradeExecCmd & batchCachedExecCmd refuse brew on quit timeout AND surface triage.Summary on 403.
	brewBin, callsLog := writeFakeBrew(t, "exit 0")
	withStubAppOps(t, func(ops *appProcessOps) {
		ops.pollTimeout = 10 * time.Millisecond
		ops.pollInterval = 2 * time.Millisecond
		ops.psTable = func(context.Context) (string, error) {
			return "9201 1 501 /Applications/BusyApp.app/Contents/MacOS/BusyApp\n", nil
		}
	})
	cfg := config.Default()
	cfg.StateDir = t.TempDir()

	dRes := &ui.DeferredUpgradeExecResult{AppName: "BusyApp", Cask: "busy-app", Kind: "cask"}
	dCmd := &deferredUpgradeExecCmd{cfg: cfg, brew: &providers.BrewEnv{Bin: brewBin}, appName: "BusyApp", cask: "busy-app", pkgKind: "cask", res: dRes}
	dCmd.SetStdin(strings.NewReader("\n"))
	dCmd.SetStdout(&bytes.Buffer{})
	_ = dCmd.Run()
	if dRes.Err == nil || !strings.Contains(dRes.Err.Error(), "still running") {
		t.Fatalf("expected deferredUpgradeExecCmd refusal error, got %v", dRes.Err)
	}

	bRes := &ui.BatchCachedExecResult{}
	bCmd := &batchCachedExecCmd{cfg: cfg, brew: &providers.BrewEnv{Bin: brewBin}, targets: []ui.CachedUpgradeTarget{{AppName: "BusyApp", Name: "busy-app", Kind: "cask"}}, res: bRes}
	bCmd.SetStdin(strings.NewReader("\n"))
	bCmd.SetStdout(&bytes.Buffer{})
	_ = bCmd.Run()
	if len(bRes.Failed) != 1 || bRes.Failed[0] != "busy-app" {
		t.Fatalf("expected batchCachedExecCmd to record busy-app failed on quit timeout, got %+v", bRes)
	}
	if calls := readFileText(callsLog); calls != "" {
		t.Fatalf("brew upgrade must NEVER run when app refused to quit, got %q", calls)
	}

	// Triaged 403 error replaces raw "exit status 1" on deferredUpgradeExecCmd.
	brew403, _ := writeFakeBrew(t, `echo "curl: (22) The requested URL returned error: 403" >&2; exit 1`)
	withStubAppOps(t, nil)
	d403 := &ui.DeferredUpgradeExecResult{AppName: "ClosedApp", Cask: "closed-app", Kind: "cask"}
	dCmd403 := &deferredUpgradeExecCmd{cfg: cfg, brew: &providers.BrewEnv{Bin: brew403}, appName: "ClosedApp", cask: "closed-app", pkgKind: "cask", res: d403}
	dCmd403.SetStdin(strings.NewReader("\n"))
	var d403Out bytes.Buffer
	dCmd403.SetStdout(&d403Out)
	_ = dCmd403.Run()
	if d403.Err == nil || !strings.Contains(d403.Err.Error(), "403") {
		t.Fatalf("expected triaged 403 summary in Err, got %v", d403.Err)
	}
	if strings.Contains(d403Out.String(), "Quitting") {
		t.Fatalf("closed app must NOT print Quitting, got:\n%s", d403Out.String())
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
		adopted, skipped, failed = runAdoptTargets(context.Background(), cfg, store, mr, &providers.BrewEnv{Bin: "/opt/homebrew/bin/brew"}, []state.UnmanagedApp{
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
