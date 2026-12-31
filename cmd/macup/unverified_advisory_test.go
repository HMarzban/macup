package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/state"
)

func TestStatusAndPlanShowAdvisoriesWithNoVerifiedFix(t *testing.T) {
	_, cfg, store := rollbackFixture(t)
	if err := store.SavePending(&state.PendingStatus{
		Mode: "check", CheckedAt: time.Now(), SecurityChecksEnabled: true,
		Security: &state.PendingSecurity{UnverifiedFormulae: []string{"openssl@3"}},
	}); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() int{
		"status card": func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", plain: true}) },
		"status md":   func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", md: true}) },
		"status json": func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", jsonOut: true}) },
		"plan":        func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan"}) },
		"plan json":   func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan", jsonOut: true}) },
	} {
		code, out := captureStdout(t, run)
		if code != 0 || !strings.Contains(out, "openssl@3") || !strings.Contains(strings.ToLower(out), "unverified") {
			t.Errorf("%s: code %d\n%s", name, code, out)
		}
	}
}

// A pinned formula whose HIGH advisory has no confirmed fix is never an update,
// and must never make the status read as up to date.
func TestPinnedUnverifiedAdvisoryNeverReadsUpToDate(t *testing.T) {
	_, cfg, store := rollbackFixture(t)
	rec := &state.RunRecord{
		DryRun: true, SecurityChecksEnabled: true, SelectedSteps: 1, TotalSteps: 1, End: time.Now(),
		Steps: []state.StepRecord{{
			ID: "brew-upgrade", Status: state.StatusWarn, Incomplete: true,
			Scan: &state.SourceStatus{State: state.SourceOK},
			Advisory: &state.SourceStatus{State: state.SourceFailed, Reason: "fix not confirmed for openssl@3",
				Unconfirmed: []string{"openssl@3"}},
			FormulaVulns: []state.FormulaVuln{{Formula: "openssl@3", Pinned: true, MaxSeverity: state.SeverityHigh,
				Vulnerabilities: []state.VulnEntry{{ID: "CVE-2026-1", Severity: state.SeverityHigh, FixUnverified: true}}}},
		}},
	}
	if _, _, err := automate.SyncPendingFromRun(store, rec, nil, "check", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() int{
		"status card": func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", plain: true}) },
		"status md":   func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", md: true}) },
		"status json": func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", jsonOut: true}) },
		"plan":        func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan"}) },
		"plan json":   func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan", jsonOut: true}) },
	} {
		code, out := captureStdout(t, run)
		if code != 0 || !strings.Contains(out, "openssl@3") || strings.Contains(out, "Up to date") {
			t.Errorf("%s: code %d\n%s", name, code, out)
		}
		// Another check would answer the same, so none is suggested.
		if strings.Contains(out, "Run macup check") || strings.Contains(out, "Run `macup check`") ||
			strings.Contains(out, "with macup check.") {
			t.Errorf("%s suggests a check that cannot help:\n%s", name, out)
		}
		if strings.Contains(out, "did not finish") || strings.Contains(out, "check failed") {
			t.Errorf("%s calls a lookup that answered a failure:\n%s", name, out)
		}
	}
	_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", jsonOut: true}) })
	if !strings.Contains(out, "(security fix not confirmed)") || !strings.Contains(out, `"severity": "warn"`) {
		t.Errorf("status json:\n%s", out)
	}
}
