package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// TestLockHolderHelper is not a test: it is the macup stand-in that gets killed.
func TestLockHolderHelper(t *testing.T) {
	dir := os.Getenv("MACUP_LOCK_HELPER_DIR")
	if dir == "" {
		t.Skip("helper process only")
	}
	lock, err := state.NewStore(dir, dir, 5, 5).AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	NewExecRunner(nil).Run(context.Background(), CmdSpec{Name: filepath.Join(dir, os.Getenv("MACUP_LOCK_HELPER_CMD"))})
}

// A brew left running after macup dies must keep the run lock, or the next run
// collides with it. Other commands must not inherit the lock.
func TestRunLockOutlivesAKilledMacupOnlyWhileBrewRuns(t *testing.T) {
	for name, held := range map[string]bool{"brew": true, "other-tool": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "child.pid")
			body := fmt.Sprintf("#!/bin/sh\necho $$ > %q\nexec /bin/sleep 30\n", pidFile)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			macup := exec.Command(os.Args[0], "-test.run=^TestLockHolderHelper$")
			macup.Env = append(os.Environ(), "MACUP_LOCK_HELPER_DIR="+dir, "MACUP_LOCK_HELPER_CMD="+name)
			if err := macup.Start(); err != nil {
				t.Fatal(err)
			}
			child := 0
			for end := time.Now().Add(10 * time.Second); child == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				data, _ := os.ReadFile(pidFile)
				child, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			}
			if child == 0 {
				_ = macup.Process.Kill()
				t.Fatal("the child never started")
			}
			t.Cleanup(func() { _ = syscall.Kill(-child, syscall.SIGKILL) })
			if err := macup.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = macup.Wait()

			store := state.NewStore(dir, dir, 5, 5)
			lock, err := store.AcquireLock()
			if held {
				if err == nil {
					lock.Release()
					t.Fatal("got the lock while the orphaned brew was still running")
				}
				if !strings.Contains(err.Error(), "brew") || strings.Contains(err.Error(), "kill "+strconv.Itoa(macup.Process.Pid)) {
					t.Errorf("unhelpful message: %v", err)
				}
				_ = syscall.Kill(-child, syscall.SIGKILL)
				for end := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
					lock, err = store.AcquireLock()
				}
			}
			if err != nil {
				t.Fatalf("lock not free: %v", err)
			}
			lock.Release()
		})
	}
}
