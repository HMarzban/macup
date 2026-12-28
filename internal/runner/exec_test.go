package runner

import (
	"context"
	"testing"
	"time"
)

func TestExecRunnerCancelReturnsPromptlyWithoutHang(t *testing.T) {
	r := NewExecRunner(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	res := r.Run(ctx, CmdSpec{
		Name: "sleep",
		Args: []string{"30"},
	})
	elapsed := time.Since(start)
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("expected timeout exit 124, got exit=%d timedOut=%v", res.ExitCode, res.TimedOut)
	}
	// Prior to Pass 1 fix, killProcessGroup unconditionally slept 3s even after SIGTERM terminated the process.
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("ExecRunner cancel hung for %v (expected <1.5s)", elapsed)
	}
}

func TestShellQuote(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple", "'simple'"},
		{"/Applications/Google Chrome.app", "'/Applications/Google Chrome.app'"},
		{"it's $(rm -rf /) `id` $HOME", `'it'"'"'s $(rm -rf /) ` + "`id`" + ` $HOME'`},
		{"'''", `''"'"''"'"''"'"''`},
	}
	for _, tc := range cases {
		if got := ShellQuote(tc.in); got != tc.want {
			t.Errorf("ShellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExecRunnerSlowOnLineDoesNotTriggerWaitDelay(t *testing.T) {
	r := NewExecRunner(nil)
	var lines []string
	// Child emits 16 lines and exits 0 immediately; OnLine spends ~2.4s total (> 2s WaitDelay).
	// A slow OnLine consumer must never cause cmd.Wait() to abort with exec.ErrWaitDelay (exit 1).
	res := r.Run(context.Background(), CmdSpec{
		Name: "/bin/sh",
		Args: []string{"-c", `i=1; while [ "$i" -le 16 ]; do printf 'line-%d\n' "$i"; i=$((i+1)); done; exit 0`},
		OnLine: func(line string) {
			time.Sleep(150 * time.Millisecond)
			lines = append(lines, line)
		},
	})
	if res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("expected clean exit 0 despite slow OnLine, got exit=%d err=%v", res.ExitCode, res.Err)
	}
	if len(lines) != 16 || lines[0] != "line-1" || lines[15] != "line-16" {
		t.Fatalf("expected all 16 lines delivered in order before Run returns, got %d lines: %v", len(lines), lines)
	}
}
