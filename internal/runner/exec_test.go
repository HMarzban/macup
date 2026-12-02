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
