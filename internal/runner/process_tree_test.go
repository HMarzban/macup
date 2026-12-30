package runner

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A command that exits 0 and leaves a helper holding its pipes has succeeded.
func TestExecRunnerSuccessWithBackgroundChild(t *testing.T) {
	for name, separate := range map[string]bool{"combined": false, "separate": true} {
		t.Run(name, func(t *testing.T) {
			res := NewExecRunner(nil).Run(context.Background(), CmdSpec{
				Name: "/bin/sh", Args: []string{"-c", "sleep 4 & echo done"},
				DisableStall: true, SeparateStreams: separate,
			})
			if res.ExitCode != 0 || res.Err != nil {
				t.Fatalf("exit = %d, err = %v", res.ExitCode, res.Err)
			}
			if !strings.Contains(res.Output, "done") {
				t.Fatalf("output lost: %q", res.Output)
			}
		})
	}
}

func TestExecRunnerBackgroundChildKeepsFailureCode(t *testing.T) {
	res := NewExecRunner(nil).Run(context.Background(), CmdSpec{
		Name: "/bin/sh", Args: []string{"-c", "sleep 4 & exit 3"}, DisableStall: true,
	})
	if res.ExitCode != 3 {
		t.Fatalf("exit = %d, want 3", res.ExitCode)
	}
}

// Cancelling must also end a grandchild that ignores SIGTERM, whether or not it
// still holds the command's pipes.
func TestExecRunnerCancelKillsStubbornGrandchild(t *testing.T) {
	for name, redirect := range map[string]string{"holding pipes": "", "detached from pipes": ">/dev/null 2>&1"} {
		for stream, separate := range map[string]bool{"combined": false, "separate": true} {
			t.Run(name+" "+stream, func(t *testing.T) {
				t.Parallel()
				pidFile := t.TempDir() + "/pid"
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan Result, 1)
				go func() {
					done <- NewExecRunner(nil).Run(ctx, CmdSpec{
						Name:         "/bin/sh",
						Args:         []string{"-c", `(trap '' TERM; exec /bin/sleep 30) ` + redirect + ` & echo $! >"$1.tmp"; mv "$1.tmp" "$1"; wait`, "sh", pidFile},
						DisableStall: true, SeparateStreams: separate,
					})
				}()
				pid := waitForPID(t, pidFile)
				defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
				cancel()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Fatal("Run did not return after cancel")
				}
				for end := time.Now().Add(2 * time.Second); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); {
					if time.Now().After(end) {
						t.Fatalf("grandchild %d survived cancel", pid)
					}
					time.Sleep(20 * time.Millisecond)
				}
			})
		}
	}
}

func waitForPID(t *testing.T, path string) int {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return pid
			}
		}
	}
	t.Fatal("child never started")
	return 0
}
