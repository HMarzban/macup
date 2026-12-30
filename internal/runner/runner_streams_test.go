package runner

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestExecRunnerSeparateStreamsIsolation(t *testing.T) {
	r := NewExecRunner(nil)
	res := r.Run(context.Background(), CmdSpec{
		Name:            "/bin/sh",
		Args:            []string{"-c", `printf '{"findings":[{"formula":"curl"}]}'; printf 'Warning: untrusted tap\n' >&2; exit 1`},
		Timeout:         5 * time.Second,
		DisableStall:    true,
		SeparateStreams: true,
	})
	if res.ExitCode != 1 {
		t.Fatalf("expected exit 1, got %d (err=%v)", res.ExitCode, res.Err)
	}
	if res.Stdout != `{"findings":[{"formula":"curl"}]}` {
		t.Fatalf("expected pure JSON on Stdout, got %q", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "Warning: untrusted tap") {
		t.Fatalf("expected warning on Stderr, got %q", res.Stderr)
	}
	if !strings.Contains(res.Output, "curl") || !strings.Contains(res.Output, "untrusted tap") {
		t.Fatalf("expected combined Output to contain both streams, got %q", res.Output)
	}
}

func TestExecRunnerSeparateStreamsLargeSingleLineNoDeadlock(t *testing.T) {
	// Emit >1.5 MiB on a single stdout line (exceeds bufio.Scanner's 1 MiB token limit)
	// alongside concurrent stderr output, verifying zero pipe deadlock and exact raw capture.
	r := NewExecRunner(nil)
	res2 := r.Run(context.Background(), CmdSpec{
		Name:            "/usr/bin/perl",
		Args:            []string{"-e", `print STDERR "Warning: untrusted\n"; print "{\"x\":\"" . ("a" x 1600000) . "\"}"`},
		Timeout:         10 * time.Second,
		DisableStall:    true,
		SeparateStreams: true,
	})
	if res2.ExitCode != 0 || res2.TimedOut {
		t.Fatalf("expected clean exit 0 without timeout, got rc=%d timedOut=%v err=%v", res2.ExitCode, res2.TimedOut, res2.Err)
	}
	if len(res2.Stdout) != 1600008 {
		t.Fatalf("expected exact 1600008 stdout bytes, got %d", len(res2.Stdout))
	}
	if !strings.Contains(res2.Stderr, "Warning: untrusted") {
		t.Fatalf("expected stderr warning, got %q", res2.Stderr)
	}
}

func TestExecRunnerSeparateStreamsOverflowCapAndTimeout(t *testing.T) {
	// Exceed 4 MiB stdout cap and verify child is NOT deadlocked (Write always returns len(p), nil).
	r := NewExecRunner(nil)
	res := r.Run(context.Background(), CmdSpec{
		Name:            "/usr/bin/perl",
		Args:            []string{"-e", `print "x" x 5242880; print STDERR "e" x 1310720`},
		Timeout:         10 * time.Second,
		DisableStall:    true,
		SeparateStreams: true,
	})
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("expected clean exit 0 even past capture caps, got rc=%d timedOut=%v", res.ExitCode, res.TimedOut)
	}
	// These streams have no line breaks, so only the head can be kept whole.
	if n := len(res.Stdout); n > 4*1024*1024 || n < 2*1024*1024 {
		t.Fatalf("expected stdout capped at 4 MiB, got %d", n)
	}
	if n := len(res.Stderr); n > 1*1024*1024 || n < 512*1024 {
		t.Fatalf("expected stderr capped at 1 MiB, got %d", n)
	}

	// Verify Timeout kills hung SeparateStreams process cleanly.
	resTO := r.Run(context.Background(), CmdSpec{
		Name:            "/bin/sleep",
		Args:            []string{"10"},
		Timeout:         150 * time.Millisecond,
		DisableStall:    true,
		SeparateStreams: true,
	})
	if !resTO.TimedOut || resTO.ExitCode != 124 {
		t.Fatalf("expected TimedOut=true ExitCode=124, got timedOut=%v rc=%d", resTO.TimedOut, resTO.ExitCode)
	}
}

func TestExecRunnerCombinedStreamLargeSingleLineNoDeadlock(t *testing.T) {
	r := NewExecRunner(nil)
	var lines []string
	res := r.Run(context.Background(), CmdSpec{
		Name:         "/usr/bin/perl",
		Args:         []string{"-e", `print "before\n"; print "a" x 1400000; print "\n"`},
		Dir:          t.TempDir(),
		Timeout:      5 * time.Second,
		StallTimeout: 2 * time.Second,
		OnLine: func(line string) {
			lines = append(lines, line)
		},
	})
	if res.ExitCode != 0 || res.TimedOut || res.Stalled || res.Err != nil {
		t.Fatalf("expected clean exit without deadlock/timeout, got rc=%d timedOut=%v stalled=%v err=%v", res.ExitCode, res.TimedOut, res.Stalled, res.Err)
	}
	if len(lines) == 0 || lines[0] != "before" {
		t.Fatalf("expected first line before oversized line to be delivered, got %q", lines)
	}
	if !strings.Contains(res.Output, "before\n") {
		t.Fatalf("expected combined Output to retain prefix line, got %q", res.Output)
	}
}
