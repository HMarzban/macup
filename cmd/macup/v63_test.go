package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestV63StatusJSONPromptAndPersistRunSync(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir, dir, 10, 10)
	cfg := config.Default()
	cfg.StateDir = dir
	cfg.LogDir = dir

	rec := &state.RunRecord{
		Version: "v6.3.0",
		Start:   time.Now().Add(-5 * time.Second),
		End:     time.Now(),
		Result:  "warnings",
		Steps: []state.StepRecord{
			{
				ID:        "brew-upgrade",
				ShortName: "Homebrew",
				Status:    state.StatusWarn,
				DeferredCasks: []state.DeferredCask{
					{Cask: "curl", Kind: "formula", Old: "8.11.0", New: "8.12.1", Reason: "manual-only"},
				},
				FormulaVulns: []state.FormulaVuln{
					{
						Formula:        "curl",
						InstalledVer:   "8.11.0",
						FixAvailable:   true,
						FixedInVersion: "8.12.1",
						MaxSeverity:    state.SeverityCritical,
						Vulnerabilities: []state.VulnEntry{
							{ID: "GHSA-1111-2222-3333", CVE: "CVE-2026-1234", Severity: state.SeverityCritical},
						},
					},
				},
			},
			{
				ID:        "macos-updates",
				ShortName: "macOS",
				Status:    state.StatusWarn,
				MacOSAdvisory: &state.MacOSSecurityAdvisory{
					CurrentVersion:        "26.4",
					LatestVersion:         "26.4.1",
					UniqueCVECount:        14,
					ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
					AdvisoryURL:           "https://support.apple.com/en-us/123456",
				},
			},
		},
	}

	actions := buildReportActions(cfg, store, nil, nil, nil, nil, nil)
	if actions.HasReleaseNotesTarget == nil || actions.FetchReleaseNotes == nil {
		t.Fatal("expected buildReportActions to wire HasReleaseNotesTarget and FetchReleaseNotes")
	}

	// PersistRun writes last-run.json AND syncs pending.json with security fields!
	actions.PersistRun(rec)

	rc, outJSON := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{jsonOut: true})
	})
	if rc != 0 {
		t.Fatalf("cmdStatus --json rc=%d", rc)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(outJSON), &payload); err != nil {
		t.Fatalf("invalid status json: %v\n%s", err, outJSON)
	}
	if payload["schema_version"] != float64(2) {
		t.Fatalf("schema_version = %v, want 2", payload["schema_version"])
	}
	if payload["severity"] != "critical" {
		t.Fatalf("severity = %v, want critical", payload["severity"])
	}
	counts, _ := payload["counts"].(map[string]any)
	if counts["security_high"] != float64(1) || counts["macos_kev"] != float64(1) || counts["macos_cves"] != float64(14) {
		t.Fatalf("unexpected security counts: %+v", counts)
	}
	if _, ok := payload["security"].(map[string]any); !ok {
		t.Fatalf("expected non-null security object in status json: %s", outJSON)
	}

	_, promptOut := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{prompt: true})
	})
	if promptOut != "↑2!" {
		t.Fatalf("prompt badge = %q, want ↑2!", promptOut)
	}

	// Plain status card must stay pure 7-bit ASCII even with security alerts!
	_, plainStatus := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{plain: true})
	})
	assertPure7BitASCII(t, "status --plain", plainStatus)
	if !strings.Contains(plainStatus, "Security") {
		t.Fatalf("expected Security row in status --plain:\n%s", plainStatus)
	}

	// Simulate patching curl and clearing macOS advisory -> PersistRun clears pending.json security!
	rec.Steps[0].DeferredCasks = nil
	rec.Steps[0].FormulaVulns[0].ResolvedInRun = true
	rec.Steps[1].MacOSAdvisory = nil
	actions.PersistRun(rec)

	_, outClean := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{jsonOut: true})
	})
	if strings.Contains(outClean, `"security"`) {
		t.Fatalf("clean status json must omit 'security' key (never null):\n%s", outClean)
	}
	_, promptClean := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{prompt: true})
	})
	if promptClean != "" {
		t.Fatalf("clean prompt badge = %q, want empty", promptClean)
	}
}

func TestV63DryRunExitCodeIgnoresPinnedAndMDMHiddenAdvisories(t *testing.T) {
	rec := &state.RunRecord{
		DryRun: true,
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade",
				FormulaVulns: []state.FormulaVuln{
					{Formula: "jq", FixAvailable: true, MaxSeverity: state.SeverityCritical, Pinned: true},
				},
			},
			{
				ID: "macos-updates",
				MacOSAdvisory: &state.MacOSSecurityAdvisory{
					CurrentVersion:        "26.4",
					LatestVersion:         "26.4.1",
					UniqueCVECount:        10,
					ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
				},
			},
		},
	}
	if hasPendingDryRunUpdates(rec) {
		t.Fatal("check --exit-code must NOT exit 10 for pinned-only or MDM-hidden advisories without installable updates")
	}
}

func TestStatusMarkdownUsesFullSecurityCounts(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 5, 5)
	p := &state.PendingStatus{
		CheckedAt: time.Now(),
		Entries:   []state.PendingEntry{{Kind: "macos", Version: "26.1", HasKEV: true, KEVCount: 24}},
		Security:  &state.PendingSecurity{MacOSKEVs: []string{"CVE-2026-1000"}},
	}
	if err := store.SavePending(p); err != nil {
		t.Fatal(err)
	}
	code, md := captureStdout(t, func() int {
		return cmdStatus(config.Default(), store, cliFlags{md: true})
	})
	if code != 0 || !strings.Contains(md, "24 actively exploited") || !strings.Contains(md, "23 more") {
		t.Fatalf("Markdown used the ID sample as the total: %q", md)
	}
}
