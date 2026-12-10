package automate

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

func TestRunningSetNormalizationAndCaskMatching(t *testing.T) {
	t.Parallel()
	psOut := strings.Join([]string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Stats.APP/Contents/MacOS/Stats",
		"/Applications/Dropbox.app/Contents/PlugIns/FinderSync.appex/Contents/MacOS/FinderSync",
		"/Applications/Raycast.app/Contents/XPCServices/Helper.xpc/Contents/MacOS/Helper",
		"/Applications/Tools/Custom App.app/Contents/MacOS/Custom App",
	}, "\n")

	rs := ParseRunningApps(psOut)
	if !rs.IsRunning("Google Chrome") || !rs.IsRunning("google chrome.app") || !rs.IsRunning("Stats.APP") || !rs.IsRunning("Custom App") {
		t.Fatalf("expected canonical RunningSet matches, got %+v", rs.RawKeys())
	}
	if rs.IsRunning("Dropbox") || rs.IsRunning("Raycast.app") {
		t.Fatalf("expected PlugIns/XPCServices excluded, got %+v", rs.RawKeys())
	}
	if !rs.IsCaskRunning("unrelated-token", "Not Running", "/Applications/Tools/Custom App.app") {
		t.Fatal("expected appPath basename match")
	}
	if rs.IsCaskRunning("stats", "Different App", "/Applications/Different App.app") {
		t.Fatal("must not fall back to cask token when appName/appPath are set")
	}
	if !rs.IsCaskRunning("google-chrome", "", "") {
		t.Fatal("expected cask-token fallback when appName and appPath are empty")
	}
}

func TestQuitAndVerifySecurityAndLifecycleGuarantees(t *testing.T) {
	t.Parallel()

	t.Run("Fast User Switching: fails closed on other-user UID running same bundle", func(t *testing.T) {
		t.Parallel()
		tmp := evalRealTempDir(t)
		appPath := filepath.Join(tmp, "Slack.app")
		_ = os.MkdirAll(appPath, 0o755)
		var signaled []int
		sys := &MacAppSystem{
			Runner: &mockRunner{handler: func(runner.CmdSpec) runner.Result {
				return runner.Result{Output: fmt.Sprintf("4102 1 502 %s/Contents/MacOS/Slack\n9999 1 501 /usr/local/bin/macup\n", appPath)}
			}},
			HomeDir:      tmp,
			GetUID:       func() int { return 501 },
			GetPID:       func() int { return 9999 },
			SignalTerm:   func(pid int) error { signaled = append(signaled, pid); return nil },
			PollTimeout:  20 * time.Millisecond,
			PollInterval: 2 * time.Millisecond,
		}
		didQuit, exited, reason := sys.QuitAndVerify(context.Background(), "Slack", appPath, io.Discard)
		if didQuit || exited || !strings.Contains(reason, "another macOS user") {
			t.Fatalf("expected Fast User Switching refusal, got (%v, %v, %q)", didQuit, exited, reason)
		}
		if len(signaled) != 0 {
			t.Fatalf("must never signal other-user PID, got %v", signaled)
		}
	})

	t.Run("Squirrel alternate path caught even when appName is empty AND on post-SIGTERM handoff", func(t *testing.T) {
		t.Parallel()
		tmp := evalRealTempDir(t)
		appPath := filepath.Join(tmp, "Discord.app")
		_ = os.MkdirAll(appPath, 0o755)

		// Case A: empty appName with Squirrel instance running from Application Support.
		sysA := &MacAppSystem{
			Runner: &mockRunner{handler: func(runner.CmdSpec) runner.Result {
				return runner.Result{Output: "9123 1 501 /Users/test/Library/Application Support/discord/app-0.0.424/Discord.app/Contents/MacOS/Discord\n"}
			}},
			HomeDir:      tmp,
			GetUID:       func() int { return 501 },
			GetPID:       func() int { return 9999 },
			PollTimeout:  15 * time.Millisecond,
			PollInterval: 2 * time.Millisecond,
		}
		if didQuit, exited, reason := sysA.QuitAndVerify(context.Background(), "", appPath, io.Discard); didQuit || exited || !strings.Contains(reason, "another path") {
			t.Fatalf("empty appName must still catch Squirrel alternate path, got (%v, %v, %q)", didQuit, exited, reason)
		}

		// Case B: main app exits after SIGTERM, but Squirrel updater copy appears during poll!
		poll := 0
		sysB := &MacAppSystem{
			Runner: &mockRunner{handler: func(runner.CmdSpec) runner.Result {
				poll++
				if poll == 1 {
					return runner.Result{Output: fmt.Sprintf("9201 1 501 %s/Contents/MacOS/Discord\n", appPath)}
				}
				return runner.Result{Output: "9202 1 501 /Users/test/Library/Application Support/discord/app-0.0.425/Discord.app/Contents/MacOS/Discord\n"}
			}},
			HomeDir:      tmp,
			GetUID:       func() int { return 501 },
			GetPID:       func() int { return 9999 },
			SignalTerm:   func(int) error { return nil },
			PollTimeout:  12 * time.Millisecond,
			PollInterval: 2 * time.Millisecond,
		}
		if didQuit, exited, _ := sysB.QuitAndVerify(context.Background(), "Discord", appPath, io.Discard); !didQuit || exited {
			t.Fatalf("post-SIGTERM Squirrel handoff must keep exited=false, got (%v, %v)", didQuit, exited)
		}
	})

	t.Run("ancestor terminal guard refuses SIGTERM in single ps snapshot", func(t *testing.T) {
		t.Parallel()
		var signaled []int
		psCalls := 0
		sys := &MacAppSystem{
			Runner: &mockRunner{handler: func(runner.CmdSpec) runner.Result {
				psCalls++
				return runner.Result{Output: strings.Join([]string{
					"8300 8200 501 /usr/local/bin/macup",
					"8200 8100 501 /bin/zsh",
					"8100 1 501 /Applications/Ghostty.app/Contents/MacOS/ghostty",
				}, "\n")}
			}},
			HomeDir:      t.TempDir(),
			GetUID:       func() int { return 501 },
			GetPID:       func() int { return 8300 },
			SignalTerm:   func(pid int) error { signaled = append(signaled, pid); return nil },
			PollTimeout:  15 * time.Millisecond,
			PollInterval: 2 * time.Millisecond,
		}
		var buf bytes.Buffer
		didQuit, exited, reason := sys.QuitAndVerify(context.Background(), "Ghostty", "", &buf)
		if didQuit || exited || !strings.Contains(reason, "cannot quit current terminal") || len(signaled) != 0 || psCalls != 1 || buf.Len() != 0 {
			t.Fatalf("ancestor guard failed: didQuit=%v exited=%v reason=%q sig=%v ps=%d buf=%q", didQuit, exited, reason, signaled, psCalls, buf.String())
		}
	})

	t.Run("immediate exit on SIGTERM via symlinked parent and multi-tick Frameworks helper wait", func(t *testing.T) {
		t.Parallel()
		tmp := evalRealTempDir(t)
		realDir := filepath.Join(tmp, "real")
		realApp := filepath.Join(realDir, "Stats.app")
		_ = os.MkdirAll(realApp, 0o755)
		symDir := filepath.Join(tmp, "sym")
		_ = os.Symlink(realDir, symDir)
		symApp := filepath.Join(symDir, "Stats.app")

		var signaled []int
		poll := 0
		sys := &MacAppSystem{
			Runner: &mockRunner{handler: func(runner.CmdSpec) runner.Result {
				poll++
				switch poll {
				case 1:
					return runner.Result{Output: fmt.Sprintf("4101 1 501 %s/Contents/MacOS/Stats\n4102 4101 501 %s/Contents/Frameworks/Helper.app/Contents/MacOS/Helper\n", realApp, realApp)}
				case 2:
					return runner.Result{Output: fmt.Sprintf("4102 1 501 %s/Contents/Frameworks/Helper.app/Contents/MacOS/Helper\n", realApp)}
				default:
					return runner.Result{Output: "9999 1 501 /usr/local/bin/macup\n"}
				}
			}},
			HomeDir:      tmp,
			GetUID:       func() int { return 501 },
			GetPID:       func() int { return 9999 },
			SignalTerm:   func(pid int) error { signaled = append(signaled, pid); return nil },
			PollTimeout:  30 * time.Millisecond,
			PollInterval: 2 * time.Millisecond,
		}
		var buf bytes.Buffer
		didQuit, exited, _ := sys.QuitAndVerify(context.Background(), "Stats", symApp, &buf)
		if !didQuit || !exited || len(signaled) != 1 || signaled[0] != 4101 || poll < 3 || !strings.Contains(buf.String(), "==> Quitting Stats cleanly") {
			t.Fatalf("unexpected quit result: didQuit=%v exited=%v sig=%v poll=%d out=%q", didQuit, exited, signaled, poll, buf.String())
		}
	})
}
