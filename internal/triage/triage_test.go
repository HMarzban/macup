package triage

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func assertPureASCII(t *testing.T, label, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			t.Errorf("%s contains non-7-bit-ASCII byte 0x%02x at offset %d: %q", label, s[i], i, s)
			return
		}
	}
}

func TestFromRunExitCodeElevenRowMatrix(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	snoozedRule := state.NewRuleSet()
	snoozedRule.SetSnooze(state.SnoozeRule{Key: state.RuleKey("cask", "raycast"), IgnoreVersion: "1.81.0"})
	snoozedRule.SetSnooze(state.SnoozeRule{Key: state.RuleKey("macos", "26.4.1"), IgnoreVersion: "26.4.1"})

	cases := []struct {
		name               string
		rec                *state.RunRecord
		rules              *state.RuleSet
		wantActionable     int
		wantInstallDefault bool
		wantInstallSnoozed bool
	}{
		{
			name: "1_outdated_brew_formula_and_cask_dry_run_details",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID:      "brew-upgrade",
					Details: []string{"formula git: 2.48 -> 2.49", "cask docker: 4.38 -> 4.39"},
				}},
			},
			wantActionable:     2,
			wantInstallDefault: true,
			wantInstallSnoozed: true,
		},
		{
			name: "2_pinned_formula_high_cve_actionable_but_not_installable",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "brew-upgrade",
					FormulaVulns: []state.FormulaVuln{{
						Formula:        "jq",
						InstalledVer:   "1.7.0",
						FixAvailable:   true,
						FixedInVersion: "1.7.1",
						MaxSeverity:    state.SeverityCritical,
						Pinned:         true,
					}},
				}},
			},
			wantActionable:     1,
			wantInstallDefault: false,
			wantInstallSnoozed: false,
		},
		{
			name: "3_mdm_hidden_macos_kev_actionable_but_not_installable",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "macos-updates",
					MacOSAdvisory: &state.MacOSSecurityAdvisory{
						CurrentVersion:        "26.4",
						LatestVersion:         "26.4.1",
						UniqueCVECount:        12,
						ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
					},
				}},
			},
			wantActionable:     1,
			wantInstallDefault: false,
			wantInstallSnoozed: false,
		},
		{
			name: "4_blocked_casks_min_os_mdm_bundle_mismatch_disabled",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "brew-upgrade",
					DeferredCasks: []state.DeferredCask{
						{Cask: "futureapp", MinMacOS: "macOS 28+", Reason: "requires macOS 28+"},
						{Cask: "falcon", RiskTags: []state.RiskTag{state.TagMDMManaged}, Reason: "MDM"},
						{Cask: "impostor", RiskTags: []state.RiskTag{state.TagBundleIDMismatch}, Reason: "does not match Homebrew cask"},
						{Cask: "deadcask", RiskTags: []state.RiskTag{state.TagDisabled}, Reason: "disabled"},
					},
				}},
			},
			wantActionable:     0,
			wantInstallDefault: false,
			wantInstallSnoozed: false,
		},
		{
			name: "5_snoozed_cask_excluded_by_default_included_with_flag",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "brew-upgrade",
					DeferredCasks: []state.DeferredCask{
						{Cask: "raycast", Kind: "cask", Old: "1.80.0", New: "1.81.0", Reason: "running"},
					},
				}},
			},
			rules:              snoozedRule,
			wantActionable:     0,
			wantInstallDefault: false,
			wantInstallSnoozed: true,
		},
		{
			name: "6_mas_update_installable",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID:             "mas",
					PendingUpdates: 1,
					Details:        []string{"Xcode (16.2 -> 16.3)"},
				}},
			},
			wantActionable:     1,
			wantInstallDefault: true,
			wantInstallSnoozed: true,
		},
		{
			name: "7_macos_os_update_installable",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "macos-updates",
					MacOSUpdates: []state.MacOSUpdate{
						{Label: "macOS 26.4.1", Name: "macOS 26.4.1", Version: "26.4.1"},
					},
				}},
			},
			wantActionable:     1,
			wantInstallDefault: true,
			wantInstallSnoozed: true,
		},
		{
			name: "8_xcode_clt_update_installable",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "macos-updates",
					MacOSUpdates: []state.MacOSUpdate{
						{Label: "Command Line Tools", Name: "Command Line Tools", IsCLT: true},
					},
				}},
			},
			wantActionable:     1,
			wantInstallDefault: true,
			wantInstallSnoozed: true,
		},
		{
			name: "9_sparkle_update_installable_and_snoozable_via_cask_key",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID: "apps-audit",
					SparkleUpdates: []state.SparkleUpdate{
						{AppName: "Raycast", Current: "1.80.0", Latest: "1.81.0", HomebrewCask: "raycast"},
					},
				}},
			},
			rules:              snoozedRule,
			wantActionable:     0,
			wantInstallDefault: false,
			wantInstallSnoozed: true,
		},
		{
			name: "10_non_brew_dry_run_pending_updates",
			rec: &state.RunRecord{
				DryRun: true,
				Steps: []state.StepRecord{{
					ID:             "rust",
					PendingUpdates: 2,
				}},
			},
			wantActionable:     2,
			wantInstallDefault: true,
			wantInstallSnoozed: true,
		},
		{
			name: "11_diagnostic_problems_and_reboot_not_installable",
			rec: &state.RunRecord{
				DryRun:       true,
				RebootNotice: "Restart required for macOS",
				Steps: []state.StepRecord{{
					ID: "brew-upgrade",
					Problems: []state.Problem{
						{Severity: state.StatusFail, Message: "network connection reset"},
					},
				}},
			},
			wantActionable:     0,
			wantInstallDefault: false,
			wantInstallSnoozed: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pr := FromRun(tc.rec, tc.rules, now)
			if got := len(pr.Actionable()); got != tc.wantActionable {
				t.Errorf("len(Actionable) = %d, want %d (items=%+v)", got, tc.wantActionable, pr.Items)
			}
			if got := pr.HasInstallableUpdates(false); got != tc.wantInstallDefault {
				t.Errorf("HasInstallableUpdates(false) = %v, want %v", got, tc.wantInstallDefault)
			}
			if got := pr.HasInstallableUpdates(true); got != tc.wantInstallSnoozed {
				t.Errorf("HasInstallableUpdates(true) = %v, want %v", got, tc.wantInstallSnoozed)
			}
		})
	}
}

func TestSparkleCanonicalKeyUnifiesAppAndCaskRules(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	rec := &state.RunRecord{
		Steps: []state.StepRecord{{
			ID: "apps-audit",
			SparkleUpdates: []state.SparkleUpdate{
				{AppName: "Raycast", Current: "1.80.0", Latest: "1.81.0", HomebrewCask: "raycast"},
			},
		}},
	}

	// Snooze written as app:raycast matches adoptable Sparkle item.
	appRules := state.NewRuleSet()
	appRules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("app", "Raycast"), IgnoreVersion: "1.81.0"})
	if pr := FromRun(rec, appRules, now); len(pr.Actionable()) != 0 || len(pr.Snoozed()) != 1 {
		t.Fatalf("expected app:raycast rule to snooze Sparkle item, got act=%d snz=%d", len(pr.Actionable()), len(pr.Snoozed()))
	}

	// Snooze written as cask:raycast (as Tab 3 writes) also matches!
	caskRules := state.NewRuleSet()
	caskRules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("cask", "raycast"), IgnoreVersion: "1.81.0"})
	if pr := FromRun(rec, caskRules, now); len(pr.Actionable()) != 0 || len(pr.Snoozed()) != 1 {
		t.Fatalf("expected cask:raycast rule to snooze Sparkle item, got act=%d snz=%d", len(pr.Actionable()), len(pr.Snoozed()))
	}
}

func TestSOFAMatchesOnlyOfferedMacOSRelease(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	rec := &state.RunRecord{
		Steps: []state.StepRecord{{
			ID: "macos-updates",
			MacOSUpdates: []state.MacOSUpdate{
				{Name: "Command Line Tools", Version: "26.4.1", IsCLT: true},
				{Name: "macOS", Version: "26.4.1 (a)"},
				{Name: "macOS", Version: "27.0"},
			},
			MacOSAdvisory: &state.MacOSSecurityAdvisory{
				CurrentVersion:        "26.4",
				LatestVersion:         "26.4.1",
				UniqueCVECount:        14,
				ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
			},
		}},
	}
	for _, offered := range []bool{false, true} {
		if offered {
			rec.Steps[0].MacOSUpdates = append(rec.Steps[0].MacOSUpdates, state.MacOSUpdate{Name: "macOS", Version: "26.4.1"})
		}
		pr := FromRun(rec, nil, now)
		cached := FromPending(pr.ToPendingStatus(PendingOpts{CheckedAt: now}), nil, now)
		for _, projection := range []*Projection{pr, cached} {
			_, kev, cves, _, _, latest := projection.SecurityCounts()
			if len(projection.Actionable()) != 4 || kev != 1 || cves != 14 || latest != "26.4.1" {
				t.Fatalf("offered=%v: count=%d kev=%d cves=%d latest=%q", offered, len(projection.Actionable()), kev, cves, latest)
			}
			for _, it := range projection.Items {
				match := it.Kind == KindMacOS && it.NewVer == latest
				if it.HasKEV != match || it.HasHighCVE != match || (it.CVECount > 0) != match ||
					it.AdvisoryOnly != (match && !offered) || it.Installable == it.AdvisoryOnly {
					t.Fatalf("offered=%v: incorrect advisory attribution: %+v", offered, it)
				}
			}
		}
	}
}

func TestProjectionEnforcesPure7BitASCIIInvariant(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{
		RebootNotice: "Restart \x1b[31mnow\x1b[0m \u202e— required · macOS → 26.4",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew \x1b]8;;https://evil.test\x07click\x1b]8;;\x07",
			DeferredCasks: []state.DeferredCask{{
				Cask:   "evil\u202ecask",
				Kind:   "cask",
				Old:    "1.0",
				New:    "2.0",
				Reason: "App running — close first · 1.0 → 2.0\x1b[31m",
			}},
			Problems: []state.Problem{{
				Severity: state.StatusFail,
				Message:  "Failed \u2028newline \x9bCSI\x07",
			}},
		}},
	}
	pr := FromRun(rec, nil, now)
	for i, it := range pr.Items {
		assertPureASCII(t, "Name", it.Name)
		assertPureASCII(t, "StepName", it.StepName)
		assertPureASCII(t, "Reason", it.Reason)
		assertPureASCII(t, "OldVer", it.OldVer)
		assertPureASCII(t, "NewVer", it.NewVer)
		assertPureASCII(t, "SnoozeNote", it.SnoozeNote)
		if i == 0 && it.Reason == "" {
			t.Errorf("expected sanitized RebootNotice to remain non-empty")
		}
	}
}

func TestCheckRuleResolvesPolicyAndSnoozeAcrossAliases(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{Steps: []state.StepRecord{{
		ID: "apps-audit", SparkleUpdates: []state.SparkleUpdate{{AppName: "Editor", HomebrewCask: "editor", Current: "1.9", Latest: "2.0"}},
	}}}
	for _, tc := range []struct {
		name     string
		policies map[string]state.AutoPolicy
		want     state.AutoPolicy
	}{
		{"no overrides", nil, state.PolicyDefault},
		{"unrelated override", map[string]state.AutoPolicy{"formula:editor": state.PolicyAlwaysAuto}, state.PolicyDefault},
		{"fallback app", map[string]state.AutoPolicy{"app:editor": state.PolicyAlwaysAuto}, state.PolicyAlwaysAuto},
		{"primary cask", map[string]state.AutoPolicy{"cask:editor": state.PolicyManualOnly, "app:editor": state.PolicyAlwaysAuto}, state.PolicyManualOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := state.NewRuleSet()
			rules.Policies = tc.policies
			rules.Snoozes["app:editor"] = state.SnoozeRule{IgnoreVersion: "2.0"}
			live := FromRun(rec, rules, now)
			for _, p := range []*Projection{live, throughCache(t, live, rules)} {
				if len(p.Items) != 1 || p.Items[0].Policy != tc.want || p.Items[0].Disposition != DispSnoozed || p.Items[0].SnoozeNote == "" {
					t.Fatalf("expected snoozed with policy %q, got %+v", tc.want, p.Items)
				}
			}
		})
	}
	if p := FromRun(rec, nil, now); len(p.Items) != 1 || p.Items[0].Disposition != DispActionable || p.Items[0].Policy != state.PolicyDefault {
		t.Fatal("nil rule set changed the default policy")
	}
}

func TestRemoveAppliedCasksNilAndTapQualified(t *testing.T) {
	var nilProj *Projection
	if nilProj.RemoveAppliedCasks([]state.Change{{Name: "raycast", New: "1.81"}}) {
		t.Fatal("nil projection should return false")
	}
	pr := &Projection{
		PrefetchedCount: 2,
		Items: []Item{
			{Kind: KindCask, Name: "homebrew/cask/raycast", NewVer: "1.81", Cached: true},
			{Kind: KindCask, Name: "slack", NewVer: "4.41", Cached: true},
			{Kind: KindFormula, Name: "raycast", NewVer: "1.81"},
			{Kind: KindCask, Name: "homebrew/cask/cursor", NewVer: "2.0"},
		},
	}
	changed := pr.RemoveAppliedCasks([]state.Change{
		{Name: "raycast", New: "1.81"},
		{Name: "homebrew/cask/slack", New: "4.41"},
		{Name: "cursor", New: "1.9"}, // version mismatch must stay
	})
	if !changed {
		t.Fatal("expected tap-qualified casks to be removed")
	}
	if pr.PrefetchedCount != 0 || len(pr.Items) != 2 {
		t.Fatalf("unexpected remaining items=%+v prefetched=%d", pr.Items, pr.PrefetchedCount)
	}
	if pr.Items[0].Kind != KindFormula || pr.Items[1].Name != "homebrew/cask/cursor" {
		t.Fatalf("removed wrong items: %+v", pr.Items)
	}
}
