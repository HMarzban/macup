package main

import (
	"os"
	"strings"
	"testing"
)

func asRoot(t *testing.T) {
	t.Helper()
	prev := geteuidFn
	geteuidFn = func() int { return 0 }
	t.Cleanup(func() { geteuidFn = prev })
}

// Only the refusal reaches runMain here: nothing is created before it.
func TestRootIsRefused(t *testing.T) {
	asRoot(t)
	for _, args := range [][]string{
		{"status"}, {"check", "--plain", "--only", "no-such-step"}, {"history"}, {"--touchid"}, {"completion", "install", "zsh"},
	} {
		home := isolatedCLIHome(t)
		code, stderr := captureStderr(t, func() int { return runMain(args) })
		if code != 2 || !strings.Contains(stderr, "sudo") || !strings.Contains(stderr, "Nothing changed.") {
			t.Errorf("runMain(%q) = %d %q, want a refusal", args, code, stderr)
		}
		if left, _ := os.ReadDir(home); len(left) != 0 {
			t.Errorf("runMain(%q) left %v", args, left)
		}
	}
}

func TestRootMayStillAskForHelpAndVersion(t *testing.T) {
	asRoot(t)
	isolatedCLIHome(t)
	for _, args := range [][]string{{"--version"}, {"completion", "zsh"}, {"--help", "--plain"}} {
		code, _ := captureStdout(t, func() int { return runMain(args) })
		if code != 0 {
			t.Errorf("runMain(%q) = %d, want 0", args, code)
		}
	}
}
