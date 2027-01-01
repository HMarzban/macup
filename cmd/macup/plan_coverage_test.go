package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestPlanSaysWhatTheLastCheckDidNotCover(t *testing.T) {
	isolatedCLIHome(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt: time.Now(),
		Sources: map[string]state.SourceStatus{
			state.SourceHomebrew: {State: state.SourceFailed, Reason: "brew outdated timed out"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	code, out := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{plain: true}) })
	assertPure7BitASCII(t, "plan", out)
	if code != 0 || !strings.Contains(out, "Homebrew check failed: brew outdated timed out") {
		t.Fatalf("code %d, plan does not say what failed:\n%s", code, out)
	}
	_, out = captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{jsonOut: true}) })
	if !strings.Contains(out, `"coverage"`) || !strings.Contains(out, "brew outdated timed out") {
		t.Fatalf("plan --json has no coverage:\n%s", out)
	}
}
