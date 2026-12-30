package triage

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestRecommendationsRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{DryRun: true, Steps: []state.StepRecord{
		{ID: "brew-upgrade", PendingUpdates: 4,
			Details: []string{"formula foo: 1.2 -> 1.3", "formula go: 1.25 -> 1.26", "cask chat: 3.0 -> 3.1", "cask managed: 2.0 -> 3.0"},
			BrewImpact: map[string]state.BrewImpact{
				"formula:go":   {RiskTier: state.RiskHigh, DependentsCount: 8, RiskTags: []state.RiskTag{state.TagCriticalRuntime}},
				"cask:chat":    {RiskTier: state.RiskMedium, RiskTags: []state.RiskTag{state.TagRunningApp}},
				"cask:managed": {RiskTags: []state.RiskTag{state.TagMDMManaged}},
			}},
		{ID: "macos-updates", MacOSUpdates: []state.MacOSUpdate{{Name: "macOS", Version: "15.3", Restart: true, ActivelyExploitedCVEs: []string{"CVE-EXAMPLE"}}}},
	}}
	pr := FromRun(rec, nil, now)
	plan := pr.Recommendations(nil)
	if len(plan) != 4 || len(pr.Blocked()) != 1 {
		t.Fatalf("wrong disposition or duplicate: %+v", plan)
	}
	if plan[0].Priority != "security" || !strings.Contains(plan[0].Advice, "restart") || plan[0].Rollback != "No macup rollback" {
		t.Errorf("macOS: %+v", plan[0])
	}
	if plan[1].Risk != "high" || !strings.Contains(plan[1].Impact, "8") || !strings.Contains(plan[1].Rollback, "previous Homebrew") {
		t.Errorf("runtime: %+v", plan[1])
	}
	if !strings.Contains(plan[2].Advice, "quit") || !strings.Contains(plan[2].Rollback, "APFS") {
		t.Errorf("app: %+v", plan[2])
	}
	if plan[3].Name != "foo" || plan[3].Priority != "routine" {
		t.Errorf("routine: %+v", plan[3])
	}
	if after := throughCache(t, pr, nil).Recommendations(nil); !reflect.DeepEqual(plan, after) {
		t.Fatalf("cache changed advice: %+v vs %+v", plan, after)
	}
}

func throughCache(t *testing.T, pr *Projection, rules *state.RuleSet) *Projection {
	t.Helper()
	raw, err := json.Marshal(pr.ToPendingStatus(PendingOpts{CheckedAt: pr.Now}))
	if err != nil {
		t.Fatal(err)
	}
	var p state.PendingStatus
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return FromPending(&p, rules, pr.Now)
}

func TestBlockedUpdatesExcludedFromCheckAndCache(t *testing.T) {
	for _, tag := range []state.RiskTag{state.TagMinMacOS, state.TagBundleIDMismatch, state.TagMDMManaged, state.TagDisabled} {
		t.Run(string(tag), func(t *testing.T) {
			tags := []state.RiskTag{tag}
			rec := &state.RunRecord{DryRun: true, Steps: []state.StepRecord{{
				ID: "brew-upgrade", PendingUpdates: 1, Details: []string{"cask tool: 1.0 -> 1.1"},
				BrewImpact: map[string]state.BrewImpact{"cask:tool": {RiskTags: tags}},
			}}}
			p := &state.PendingStatus{Entries: []state.PendingEntry{{Kind: KindCask, Name: "tool", Installable: true, RiskTags: tags}}}
			for _, pr := range []*Projection{FromRun(rec, nil, time.Time{}), FromPending(p, nil, time.Time{})} {
				if len(pr.Blocked()) != 1 || pr.HasInstallableUpdates(true) || len(pr.Recommendations(nil)) != 0 {
					t.Errorf("blocked item leaked through: %+v", pr.Items)
				}
			}
		})
	}
}

func TestSnoozedDryRunPreservesRestrictionsOnUnsnooze(t *testing.T) {
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "cask:tool", IgnoreVersion: "1.1"})
	rec := &state.RunRecord{DryRun: true, Steps: []state.StepRecord{{
		ID:            "brew-upgrade",
		DeferredCasks: []state.DeferredCask{{Kind: KindCask, Cask: "tool", Old: "1.0", New: "1.1", Reason: "snoozed by user rule"}},
		BrewImpact:    map[string]state.BrewImpact{"cask:tool": {RiskTier: state.RiskHigh, RiskTags: []state.RiskTag{state.TagNeedsSudo}}},
	}}}
	pr := FromRun(rec, rules, time.Time{})
	if len(pr.Recommendations(nil)) != 0 || len(pr.Snoozed()) != 1 {
		t.Fatalf("snoozed package surfaced: %+v", pr.Items)
	}
	got := throughCache(t, pr, nil).Recommendations(nil)
	if len(got) != 1 || got[0].Risk != "high" || !strings.Contains(got[0].Advice, "manually") || strings.Contains(got[0].Rollback, "APFS") {
		t.Fatalf("lost admin restriction after unsnoozing: %+v", got)
	}
}

func TestFleetSecurityCountsIncludeSnoozesAndUnabridgedTotals(t *testing.T) {
	var ids []string
	for i := range 24 {
		ids = append(ids, fmt.Sprintf("CVE-2026-%04d", 1000+i))
	}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "macos:15.5", IgnoreVersion: "15.5"})
	rec := &state.RunRecord{Steps: []state.StepRecord{{
		MacOSUpdates: []state.MacOSUpdate{{Version: "15.5", ActivelyExploitedCVEs: ids}},
		DeferredCasks: []state.DeferredCask{
			{Kind: KindFormula, Cask: "foo", SecuritySeverity: state.SeverityHigh},
			{Kind: KindFormula, Cask: "homebrew/core/foo", SecuritySeverity: state.SeverityHigh},
		},
	}}}
	pr := FromRun(rec, rules, time.Time{})
	for _, p := range []*Projection{pr, throughCache(t, pr, rules)} {
		if got := p.FleetSecurityFindings(); got != 25 {
			t.Errorf("fleet findings = %d, want one formula and 24 KEVs", got)
		}
		if high, kev, _, _, _, _ := p.SecurityCounts(); high != 1 || kev != 0 {
			t.Errorf("fleet counts changed interactive findings: high=%d kev=%d", high, kev)
		}
	}
}

func TestRecommendationRestrictions(t *testing.T) {
	ds := state.NewDaemonState()
	ds.Quarantine["formula:lib"] = state.QuarantineEntry{BadVersion: "1.2", Quarantined: true}
	for _, tc := range []struct {
		item Item
		want string
	}{
		{Item{Kind: KindFormula, Name: "lib", NewVer: "1.2", RuleKeys: []string{"formula:lib"}, HasHighCVE: true}, "failed version"},
		{Item{Kind: KindFormula, Name: "lib", Pinned: true, HasHighCVE: true}, "pin"},
		{Item{Kind: KindMacOS, HasKEV: true, AdvisoryOnly: true}, "administrator"},
		{Item{Kind: KindCask, NeedsSudo: true}, "manually"},
		{Item{Kind: KindCask, BundleIDMismatch: true}, "blocked"},
		{Item{Kind: KindFormula, Policy: state.PolicyManualOnly}, "manually"},
	} {
		got := Recommend(tc.item, ds)
		if !strings.Contains(got.Advice, tc.want) {
			t.Errorf("%+v: %q", tc.item, got.Advice)
		}
	}
	pr := &Projection{Items: []Item{{Kind: KindApp, Disposition: DispSnoozed}, {Kind: KindFormula, Disposition: DispBlocked}, {Kind: KindProblem, Disposition: DispDiagnostic}, {Kind: KindCask, Name: "test\x1b[31m\n\u202e", Reason: "\x1b[0m\u2028"}}}
	got := pr.Recommendations(ds)
	if len(got) != 1 || got[0].Name != "test" || got[0].Risk != "unknown" {
		t.Fatalf("unexpected legacy advice: %+v", got)
	}
}

func TestRecommendationRejectsStaleSafePatchDowngrade(t *testing.T) {
	it := Item{Kind: KindFormula, Name: "tool", OldVer: "1.2.3", NewVer: "1.2.1", Installable: true, RiskTier: state.RiskLow}
	got := Recommend(it, nil)
	if got.Priority != "review" || got.Risk == "low" || !strings.Contains(got.Impact, "downgrade") {
		t.Fatalf("stale cached assessment accepted for a downgrade: %+v", got)
	}
}

func TestMalformedLegacyCountsAreIncomplete(t *testing.T) {
	for _, p := range []state.PendingStatus{
		{SparkleUpdates: 10001}, {MASUpdates: 10001}, {TotalPending: 10001}, {CLTUpdates: -1}, {MacOSUpdates: -1},
	} {
		pr := FromPending(&p, nil, time.Time{})
		if !pr.Incomplete || len(pr.Items) != 0 {
			t.Fatalf("malformed legacy cache accepted: %+v", p)
		}
	}
}

func TestPlanUsesRebuiltVersionForQuarantine(t *testing.T) {
	rec := &state.RunRecord{DryRun: true, Steps: []state.StepRecord{{ID: "brew-upgrade", Details: []string{"cask tool: 1.2 (rebuilt)"}}}}
	ds := state.NewDaemonState()
	ds.Quarantine["cask:tool"] = state.QuarantineEntry{BadVersion: "1.1", Quarantined: true}
	got := throughCache(t, FromRun(rec, nil, time.Time{}), nil).Recommendations(ds)
	if len(got) != 1 || got[0].From != "1.2" || got[0].To != "1.2" || strings.Contains(got[0].Impact, "quarantined") {
		t.Fatalf("stale version quarantine applied to a rebuild: %+v", got)
	}
}

func TestPlanNeverDisplaysLegacyCountsAsVersions(t *testing.T) {
	pr := FromPending(&state.PendingStatus{MacOSUpdates: 1, CLTUpdates: 2, DeprecatedCount: 3}, nil, time.Time{})
	items := pr.Recommendations(nil)
	if len(items) != 3 {
		t.Fatalf("lost legacy categories: %+v", items)
	}
	for _, r := range items {
		if r.To != "" {
			t.Errorf("legacy count became a version: %+v", r)
		}
	}
}

func TestCLTSnoozeSurvivesPendingRoundTrip(t *testing.T) {
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "clt:26.1", IgnoreVersion: "26.1"})
	rec := &state.RunRecord{Steps: []state.StepRecord{{MacOSUpdates: []state.MacOSUpdate{
		{Name: "macOS", Version: "26.1"},
		{Name: "Command Line Tools for Xcode", Version: "26.1"},
	}}}}
	pr := FromRun(rec, rules, time.Time{})
	for _, p := range []*Projection{pr, throughCache(t, pr, rules)} {
		if len(p.Snoozed()) != 1 || p.Snoozed()[0].RuleKey != "clt:26.1" || len(p.Actionable()) != 1 || p.Actionable()[0].Kind != KindMacOS {
			t.Fatalf("lost distinct CLT snooze: %+v", p.Items)
		}
	}
}

func TestSecurityKeyIncludesFindingsBeyondSummaryLimit(t *testing.T) {
	p := &Projection{}
	var ids []string
	for i := range 21 {
		p.Items = append(p.Items, Item{Kind: KindFormula, Name: fmt.Sprintf("pkg%02d", i), HasHighCVE: true})
		ids = append(ids, fmt.Sprintf("CVE-2026-%04d", 1000+i))
	}
	p.Items = append(p.Items, Item{Kind: KindMacOS, NewVer: "26.1", HasKEV: true, KEVCount: len(ids), ActivelyExploitedCVEs: ids})
	prev := throughCache(t, p, nil)
	if prev.SecurityKey() != p.SecurityKey() {
		t.Fatal("unchanged findings must not trigger a new report")
	}
	p.Items[20].Name = "zzz"
	if prev.SecurityKey() == p.SecurityKey() {
		t.Error("missed a new formula outside the 20-name summary")
	}
	p.Items[20].Name = "pkg20"
	p.Items[21].KEVCount++
	if prev.SecurityKey() == p.SecurityKey() {
		t.Error("missed an additional KEV outside the 20-ID summary")
	}
}

func TestSecurityKeyTracksFullKEVSetAcrossCacheAndSnoozes(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var ids []string
	for i := range 24 {
		ids = append(ids, fmt.Sprintf("CVE-2026-%04d", 1000+i))
	}
	rec := &state.RunRecord{Steps: []state.StepRecord{{
		MacOSUpdates: []state.MacOSUpdate{{Name: "macOS", Version: "26.1", ActivelyExploitedCVEs: ids}},
	}}}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "macos:26.1", IgnoreVersion: "26.1"})
	live := FromRun(rec, nil, now)
	snoozed := FromRun(rec, rules, now)
	for _, pr := range []*Projection{live, snoozed} {
		if got := throughCache(t, pr, nil).SecurityKey(); got != live.SecurityKey() {
			t.Errorf("full KEV identity lost after cache read or unsnooze: %s", got)
		}
		if got := throughCache(t, pr, rules).SecurityKey(); got != "" {
			t.Errorf("snoozed findings changed the active security key: %s", got)
		}
		p := pr.ToPendingStatus(PendingOpts{CheckedAt: now})
		if p.Security == nil || len(p.Security.MacOSKEVs) != 20 || p.Entries[0].KEVCount != len(ids) {
			t.Fatalf("public sample or full count changed: %+v", p)
		}
	}
	cached := throughCache(t, live, nil)
	ids[23] = "CVE-2026-9999"
	changed := FromRun(rec, nil, now)
	if changed.SecurityKey() == cached.SecurityKey() {
		t.Error("same-count replacement beyond the 20-ID summary did not refresh the report")
	}
	ids[0], ids[23] = ids[23], ids[0]
	if FromRun(rec, nil, now).SecurityKey() != changed.SecurityKey() {
		t.Error("reordering the same KEV set triggered a new report")
	}
}

func TestLegacyKEVKeySurvivesCacheRewrite(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	legacy := &state.PendingStatus{
		CheckedAt: now,
		Security:  &state.PendingSecurity{MacOSLatest: "26.1", MacOSKEVs: []string{"CVE-2026-1234"}},
	}
	for _, entries := range [][]state.PendingEntry{nil, {{Kind: KindMacOS, Version: "26.1", HasKEV: true, KEVCount: 24}}} {
		legacy.Entries = entries
		pr := FromPending(legacy, nil, now)
		if key := pr.SecurityKey(); key == "" || key != throughCache(t, pr, nil).SecurityKey() {
			t.Fatalf("legacy cache changed key across rewrite: %q", key)
		}
	}
}

func TestRecommendationHighCVEWithDependentsAndNilProjection(t *testing.T) {
	for _, tc := range []struct {
		name string
		item Item
	}{
		{
			name: "dependents",
			item: Item{Kind: KindFormula, Name: "openssl@3", OldVer: "3.4.0", NewVer: "3.4.1", Installable: true, HasHighCVE: true, DependentsCount: 12},
		},
		{
			name: "major-and-high-risk",
			item: Item{Kind: KindFormula, Name: "curl", OldVer: "8.11.0", NewVer: "9.0.0", Installable: true, HasHighCVE: true, Major: true, RiskTier: state.RiskHigh, DependentsCount: 4},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Recommend(tc.item, nil)
			if got.Priority != "security" {
				t.Errorf("Priority = %q, want security", got.Priority)
			}
			if got.Advice != "Prioritize this fix and verify dependent tools" {
				t.Errorf("Advice = %q, want high-CVE priority advice", got.Advice)
			}
		})
	}

	nonCVE := Recommend(Item{Kind: KindFormula, Name: "openssl@3", OldVer: "3.4.0", NewVer: "3.4.1", Installable: true, DependentsCount: 12}, nil)
	if nonCVE.Advice != "Check compatibility before updating" {
		t.Errorf("non-CVE with dependents Advice = %q, want compatibility check", nonCVE.Advice)
	}

	var nilProj *Projection
	recs := nilProj.Recommendations(nil)
	if recs == nil || len(recs) != 0 {
		t.Fatalf("nil Projection.Recommendations = %#v, want non-nil empty slice", recs)
	}
}

func TestRecommendationForAHeldDependency(t *testing.T) {
	got := Recommend(Item{Kind: KindFormula, Name: "dee", OldVer: "1.0", NewVer: "1.1", Installable: true,
		RiskTier: state.RiskLow, RiskTags: []state.RiskTag{state.TagSafeMinor, state.TagHeldDependency}}, state.NewDaemonState())
	if got.Priority != "review" || !strings.Contains(got.Advice, "automatic runs skip it") ||
		!strings.Contains(got.Impact, "needs a held package") {
		t.Fatalf("held dependency = %+v", got)
	}
}
