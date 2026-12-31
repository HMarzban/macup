package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestStatusSaysWhatTheSecurityCountDoesNotCover(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 5, 5)
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	ok := state.SourceStatus{State: state.SourceOK, CheckedAt: now}
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt: old, Mode: "check", SecurityChecksEnabled: true, Incomplete: true,
		Entries: []state.PendingEntry{{Kind: "cask", Name: "editor", Version: "2", Installable: true, Source: "homebrew"}},
		Sources: map[string]state.SourceStatus{
			state.SourceHomebrew:         {State: state.SourceOK, CheckedAt: now, Skipped: 0},
			state.SourceHomebrewSecurity: {State: state.SourceFailed, CheckedAt: old, Reason: "brew vulns did not finish", Skipped: 3},
			state.SourceApps:             ok,
		},
	}); err != nil {
		t.Fatal(err)
	}

	_, js := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{jsonOut: true}) })
	for _, want := range []string{
		`"headline": "1 update available (security check failed)"`,
		`Homebrew CVE check failed: brew vulns did not finish`,
		`3 formulae are not covered by the CVE check`,
		`"homebrew-security"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("status --json is missing %q:\n%s", want, js)
		}
	}

	_, md := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{md: true}) })
	for _, want := range []string{"## Not Covered", "Homebrew CVE check failed", "3 formulae are not covered"} {
		if !strings.Contains(md, want) {
			t.Errorf("status --md is missing %q:\n%s", want, md)
		}
	}

	_, fleet := captureStdout(t, func() int {
		return cmdFleet(cfg, store, cliFlags{subArgs: []string{"report", "lab"}, jsonOut: true}, nil)
	})
	if !strings.Contains(fleet, `"security_check_incomplete": true`) || !strings.Contains(fleet, `"security check did not complete"`) {
		t.Errorf("a failed lookup must not read as a confirmed security check:\n%s", fleet)
	}
}
