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

func TestPersistRunPreservesStaleCheckedAtAndSyncsDryRun(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 10, 10)
	cfg := config.Default()
	cfg.StateDir = dir
	cfg.LogDir = dir
	cfg.Team.MaxCheckAgeHours = 24

	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-48 * time.Hour)

	// 1. 48h-old live run: resolving an item updates pending.json WITHOUT spoofing CheckedAt to now.
	oldRec := &state.RunRecord{
		Version:               "6.3.0",
		Trigger:               "manual",
		SecurityChecksEnabled: true,
		Start:                 oldEnd.Add(-10 * time.Second),
		End:                   oldEnd,
		Result:                "warnings",
		TotalSteps:            2,
		SelectedSteps:         2,
		Steps: []state.StepRecord{{
			ID: "brew-upgrade",
			DeferredCasks: []state.DeferredCask{
				{Cask: "curl", Kind: "formula", Old: "8.11.0", New: "8.12.1", Reason: "manual-only"},
			},
		}},
	}
	if err := persistRunAndSyncPending(store, oldRec, now); err != nil {
		t.Fatalf("initial persistRunAndSyncPending: %v", err)
	}
	oldRec.Steps[0].DeferredCasks = nil
	if err := persistRunAndSyncPending(store, oldRec, now); err != nil {
		t.Fatalf("resolved persistRunAndSyncPending: %v", err)
	}
	p, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	if !p.CheckedAt.Equal(oldEnd) || p.TotalPending != 0 {
		t.Fatalf("48h report resolution spoofed CheckedAt or kept item: checked=%s want=%s pending=%d", p.CheckedAt, oldEnd, p.TotalPending)
	}
	rc, out := captureStdout(t, func() int {
		return cmdFleet(cfg, store, cliFlags{subArgs: []string{"report", "lab"}, jsonOut: true, exitCode: true}, nil)
	})
	if rc != 10 || !strings.Contains(out, "stale check") {
		t.Fatalf("fleet should still flag 48h-old scan as stale: rc=%d out=%s", rc, out)
	}

	// 2. Older report resolution must NOT overwrite a newer pending.json from a recent check.
	recentCheck := now.Add(-5 * time.Minute)
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt:             recentCheck,
		Mode:                  "check",
		SecurityChecksEnabled: true,
		Entries:               []state.PendingEntry{{Kind: "formula", Name: "jq", Version: "1.8.0", Installable: true}},
		TotalPending:          1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := persistRunAndSyncPending(store, oldRec, now); err != nil {
		t.Fatalf("older report persist failed: %v", err)
	}
	p2, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	if !p2.CheckedAt.Equal(recentCheck) || p2.TotalPending != 1 || len(p2.Entries) != 1 || p2.Entries[0].Name != "jq" {
		t.Fatalf("older report clobbered newer pending.json: %+v", p2)
	}

	// 3. Dry-run check report resolution updates pending.json using scan timestamp without overwriting last-run.json.
	realRun := &state.RunRecord{
		Version:      "6.3.0",
		Trigger:      "manual",
		Start:        now.Add(-2 * time.Hour),
		End:          now.Add(-2*time.Hour + 10*time.Second),
		Result:       "ok",
		TotalChanges: 3,
	}
	persistRunRecord(store, realRun, true)

	// An older historical live report must NOT overwrite newer last-run.json either.
	if err := persistRunAndSyncPending(store, oldRec, now); err != nil {
		t.Fatalf("historical live report persist failed: %v", err)
	}
	if latestAfterOld, err := store.LoadRun(1); err != nil || !latestAfterOld.Start.Equal(realRun.Start) || latestAfterOld.TotalChanges != 3 {
		t.Fatalf("older historical report overwrote newer last-run.json: rec=%+v err=%v", latestAfterOld, err)
	}

	checkEnd := now.Add(-1 * time.Hour)
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt:             checkEnd,
		Mode:                  "check",
		SecurityChecksEnabled: true,
		Entries:               []state.PendingEntry{{Kind: "formula", Name: "curl", Version: "8.12.1", Installable: true}},
		TotalPending:          1,
	}); err != nil {
		t.Fatal(err)
	}
	dryRec := &state.RunRecord{
		Version:               "6.3.0",
		Trigger:               "check",
		DryRun:                true,
		SecurityChecksEnabled: true,
		Start:                 checkEnd.Add(-5 * time.Second),
		End:                   checkEnd,
		Result:                "ok",
		TotalSteps:            2,
		SelectedSteps:         2,
		Steps:                 []state.StepRecord{{ID: "brew-upgrade"}},
	}
	if err := persistRunAndSyncPending(store, dryRec, now); err != nil {
		t.Fatalf("dry-run persistRunAndSyncPending: %v", err)
	}
	lastRun, err := store.LoadRun(1)
	if err != nil || lastRun.DryRun || lastRun.TotalChanges != 3 {
		t.Fatalf("dry-run PersistRun overwrote real last-run.json: rec=%+v err=%v", lastRun, err)
	}
	p3, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	if !p3.CheckedAt.Equal(checkEnd) || p3.TotalPending != 0 || p3.Mode != "check" {
		t.Fatalf("dry-run resolution failed to sync pending.json cleanly: %+v", p3)
	}

	// 4. Partial --only dry-run does not overwrite full pending.json.
	partialRec := &state.RunRecord{
		Version:       "6.3.0",
		DryRun:        true,
		Start:         now.Add(-2 * time.Minute),
		End:           now.Add(-time.Minute),
		TotalSteps:    10,
		SelectedSteps: 1,
		Steps:         []state.StepRecord{{ID: "brew-upgrade", DeferredCasks: []state.DeferredCask{{Cask: "git", Kind: "formula"}}}},
	}
	if err := persistRunAndSyncPending(store, partialRec, now); err != nil {
		t.Fatalf("partial persistRunAndSyncPending: %v", err)
	}
	p4, err := store.LoadPending()
	if err != nil || !p4.CheckedAt.Equal(checkEnd) || p4.TotalPending != 0 {
		t.Fatalf("partial --only run overwrote full pending.json: %+v err=%v", p4, err)
	}
}
