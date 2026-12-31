package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestStatusNamesFormulaeTheCVECheckCannotCover(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir, dir, 5, 5)
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	now := time.Now().UTC()
	ok := state.SourceStatus{State: state.SourceOK, CheckedAt: now}
	security := ok
	security.Uncovered = []string{"node@24", "sqlite"}
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt: now, Mode: "check", SecurityChecksEnabled: true,
		Sources: map[string]state.SourceStatus{
			state.SourceHomebrew: ok, state.SourceHomebrewSecurity: security, state.SourceApps: ok,
		},
	}); err != nil {
		t.Fatal(err)
	}
	const note = "2 formulae are not covered by the CVE check: node@24, sqlite"

	_, js := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{jsonOut: true}) })
	if !strings.Contains(js, note) || strings.Contains(js, "security check failed") {
		t.Errorf("status --json:\n%s", js)
	}
	_, md := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{md: true}) })
	if !strings.Contains(md, "## Not Covered") || !strings.Contains(md, "node@24, sqlite") {
		t.Errorf("status --md:\n%s", md)
	}
}
