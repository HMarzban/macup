package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const helperArgsEnv = "MACUP_TEST_RUNMAIN_ARGS"

// TestRunMainHelperProcess is not a test: it runs macup as a child process for
// the signal tests, with HOME and MACUP_CONFIG already pointing into a temp dir.
func TestRunMainHelperProcess(t *testing.T) {
	args := os.Getenv(helperArgsEnv)
	if args == "" {
		t.Skip("helper process only")
	}
	code := runMain(strings.Fields(args))
	// Under -cover the test binary still writes to the closed pipe on exit.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(code)
}

// Closing the terminal mid-update sends SIGHUP and breaks stdout/stderr. macup
// must stop its child cleanly, finish its bookkeeping and exit on its own.
func TestHangupMidRunStopsChildAndExitsCleanly(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	terminated := filepath.Join(dir, "terminated")
	brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`case "$1" in
  update)
    trap ': > %q; exit 143' INT TERM
    : > %q
    i=0; while [ $i -lt 200 ]; do /bin/sleep 0.1; i=$((i+1)); done ;;
  outdated) printf '{"formulae":[],"casks":[]}\n' ;;
esac
exit 0`, terminated, started))

	cfgPath := filepath.Join(dir, "config.toml")
	stateDir := filepath.Join(dir, "state")
	cfg := fmt.Sprintf("brew_bin = %q\nnotify = false\nauto_snapshot = false\ncheck_security_advisories = false\nauto_discover_ecosystems = false\n",
		brewBin)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestRunMainHelperProcess$")
	cmd.Env = []string{
		"HOME=" + dir, "MACUP_CONFIG=" + cfgPath, "PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"MACUP_STATE_DIR=" + stateDir, "MACUP_LOG_DIR=" + filepath.Join(dir, "logs"),
		helperArgsEnv + "=--plain --force --only brew-update",
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake brew update never started")
		}
	}

	// The terminal is gone: nothing reads the pipes any more.
	_ = stdout.Close()
	_ = stderr.Close()
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}

	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()
	select {
	case <-waitErr:
	case <-time.After(15 * time.Second):
		t.Fatal("macup did not exit after SIGHUP")
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		t.Fatalf("macup was killed by %v instead of shutting down", ws.Signal())
	}
	if code := cmd.ProcessState.ExitCode(); code != 130 {
		t.Errorf("exit = %d, want 130", code)
	}
	if _, err := os.Stat(terminated); err != nil {
		t.Error("child brew was left running")
	}
	if runs, _ := filepath.Glob(filepath.Join(stateDir, "runs", "*.json")); len(runs) != 1 {
		t.Errorf("run records = %v, want the interrupted run saved", runs)
	}
}
