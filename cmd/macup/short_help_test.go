package main

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/ui"
)

// The first help screen fits a default terminal and leads with looking, not changing.
func TestShortHelpFitsOneScreen(t *testing.T) {
	for _, mode := range []ui.RenderMode{ui.ModeASCII, ui.ModeColor} {
		_, out := captureStdout(t, func() int { printUsage(mode, ui.NewTheme(mode)); return 0 })
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 23 {
			t.Errorf("mode %v: %d lines:\n%s", mode, len(lines), out)
		}
		for _, want := range []string{"Start here", "macup check", "Changes nothing.", "macup rollback", "macup autopilot", "macup help all"} {
			if !strings.Contains(out, want) {
				t.Errorf("mode %v: missing %q:\n%s", mode, want, out)
			}
		}
		if mode == ui.ModeASCII {
			assertPure7BitASCII(t, "short help", out)
		}
		if strings.Index(out, "macup check") > strings.Index(out, "Update everything now") {
			t.Errorf("mode %v: updating is listed before looking", mode)
		}
	}
}

func TestHelpAllListsEveryCommand(t *testing.T) {
	code, out := captureStdout(t, func() int { return runMain([]string{"help", "all", "--plain"}) })
	if code != 0 || !strings.Contains(out, "daemon [--explain]") || !strings.Contains(out, "--force") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestEveryCommandHasItsOwnHelp(t *testing.T) {
	for _, cmd := range []string{"report", "daemon", "history", "completion"} {
		_, out := captureStdout(t, func() int { return runMain([]string{cmd, "--help", "--plain"}) })
		if !strings.Contains(out, "Usage: macup "+cmd) {
			t.Errorf("%s --help shows no usage of its own:\n%s", cmd, out)
		}
	}
}
