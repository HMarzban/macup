package triage

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestFromPendingLegacyV0V1Compat(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. Legacy payload with TotalPending=2 and empty slices -> 2 "other" items.
	legacyOther := &state.PendingStatus{
		CheckedAt:    now,
		Mode:         "prefetch",
		TotalPending: 2,
	}
	prOther := FromPending(legacyOther, nil, now)
	bd := prOther.Breakdown()
	if bd.Total != 2 || bd.Other != 2 {
		t.Fatalf("expected legacy TotalPending=2 -> 2 other, got %+v", bd)
	}

	// 2. Legacy payload with SparkleUpdates=2 and TotalPending=0 -> 2 unnamed app items (zero "app-1").
	legacySparkle := &state.PendingStatus{SparkleUpdates: 2}
	prSp := FromPending(legacySparkle, nil, now)
	actSp := prSp.Actionable()
	if len(actSp) != 2 {
		t.Fatalf("expected 2 unnamed Sparkle items, got %d", len(actSp))
	}
	for _, it := range actSp {
		if it.Kind != KindApp || it.Name != "" {
			t.Errorf("expected unnamed KindApp item, got %+v", it)
		}
	}

	// 3. Legacy payload with snoozed KEV excludes it from SecurityCounts and UnsnoozedSecurity!
	legacyKEV := &state.PendingStatus{
		CheckedAt: now,
		Mode:      "check",
		Security: &state.PendingSecurity{
			MacOSLatest:   "26.4.1",
			MacOSCVECount: 14,
			MacOSKEVs:     []string{"CVE-2026-9999"},
		},
	}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("macos", "26.4.1"), IgnoreVersion: "26.4.1"})
	prSnoozed := FromPending(legacyKEV, rules, now)
	if len(prSnoozed.Actionable()) != 0 || len(prSnoozed.Snoozed()) != 1 {
		t.Fatalf("expected snoozed KEV: act=%d snz=%d", len(prSnoozed.Actionable()), len(prSnoozed.Snoozed()))
	}
	secHigh, macosKEV, macosCVEs, _, _, _ := prSnoozed.SecurityCounts()
	if secHigh != 0 || macosKEV != 0 || macosCVEs != 0 || prSnoozed.UnsnoozedSecurity() != nil {
		t.Fatalf("snoozed KEV leaked into SecurityCounts: high=%d kev=%d cves=%d", secHigh, macosKEV, macosCVEs)
	}
	if badge := prSnoozed.PromptBadge("", false); badge != "" {
		t.Fatalf("expected empty PromptBadge when only KEV is snoozed, got %q", badge)
	}
}

func TestPendingV2RoundTripUnsnoozeAndMAS(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	rec := &state.RunRecord{
		DryRun: true,
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade",
				DeferredCasks: []state.DeferredCask{
					{Cask: "curl", Kind: "formula", Old: "8.11.0", New: "8.12.1", Reason: "manual-only", Cached: true},
				},
				FormulaVulns: []state.FormulaVuln{{
					Formula:        "curl",
					InstalledVer:   "8.11.0",
					FixAvailable:   true,
					FixedInVersion: "8.12.1",
					MaxSeverity:    state.SeverityCritical,
				}},
			},
			{
				ID:             "mas",
				PendingUpdates: 1,
				Details:        []string{"Xcode (16.2 -> 16.3)"},
			},
			{
				ID: "apps-audit",
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: "Raycast", Current: "1.80.0", Latest: "1.81.0", HomebrewCask: "raycast"},
				},
			},
		},
	}

	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("cask", "raycast"), IgnoreVersion: "1.81.0"})

	pr1 := FromRun(rec, rules, now)
	pending := pr1.ToPendingStatus(PendingOpts{Mode: "check", CheckedAt: now})
	if pending.MASUpdates != 1 || pending.SnoozedCount != 1 || pending.TotalPending != 2 {
		t.Fatalf("unexpected v2 PendingStatus: mas=%d snz=%d total=%d", pending.MASUpdates, pending.SnoozedCount, pending.TotalPending)
	}
	if len(pending.Entries) != 3 {
		t.Fatalf("expected 3 structured entries (2 actionable + 1 rule-snoozed), got %d", len(pending.Entries))
	}

	// JSON round-trip.
	raw, err := json.Marshal(pending)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded state.PendingStatus
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	// With same rule: Raycast stays snoozed.
	pr2 := FromPending(&decoded, rules, now)
	if len(pr2.Actionable()) != 2 || len(pr2.Snoozed()) != 1 {
		t.Fatalf("after round-trip with rule: act=%d snz=%d", len(pr2.Actionable()), len(pr2.Snoozed()))
	}
	if badge := pr2.PromptBadge("", true); badge != "^2!" {
		t.Fatalf("plain PromptBadge = %q, want ^2!", badge)
	}

	// Un-snoozing Raycast in rules.json immediately restores it without re-scanning!
	pr3 := FromPending(&decoded, state.NewRuleSet(), now)
	if len(pr3.Actionable()) != 3 || len(pr3.Snoozed()) != 0 {
		t.Fatalf("after unsnooze: act=%d snz=%d, want 3 / 0", len(pr3.Actionable()), len(pr3.Snoozed()))
	}
	bd3 := pr3.Breakdown()
	if bd3.Formulae != 1 || bd3.MAS != 1 || bd3.Apps != 1 {
		t.Fatalf("unexpected breakdown after unsnooze: %+v", bd3)
	}
}
