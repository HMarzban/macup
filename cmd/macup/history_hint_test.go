package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// "macup report 2" opens the run before the last one, so it needs two runs.
func TestHistoryHintNamesARunThatExists(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	save := func(at time.Time) {
		if err := store.SaveRun(&state.RunRecord{Version: config.Version, Start: at, End: at, Result: "ok"}, "s", "f", "m"); err != nil {
			t.Fatal(err)
		}
	}
	history := func() string {
		_, out := captureStdout(t, func() int { return cmdHistory(cfg, store, cliFlags{}) })
		return out
	}
	save(time.Now().Add(-time.Hour))
	if out := history(); strings.Contains(out, "report 2") || !strings.Contains(out, "macup report") {
		t.Fatalf("one run:\n%s", out)
	}
	save(time.Now())
	if out := history(); !strings.Contains(out, "report 2") {
		t.Fatalf("two runs:\n%s", out)
	}
}
