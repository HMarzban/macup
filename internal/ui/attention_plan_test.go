package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestAttentionPlanDenialsAndFiveSiteParity(t *testing.T) {
	theme := NewThemeWithIcons(ModeASCII, IconASCII)
	ctx := AttentionPlanContext{
		CanRetry:        true,
		HasRollbacks:    true,
		CanOpenNotes:    true,
		DirectUpgradeOK: true,
	}

	t.Run("BundleIDMismatch_blocks_u_m_t_and_batch_U", func(t *testing.T) {
		it := AttentionItem{
			Kind:             AttnDeferred,
			Title:            "Telegram (telegram)",
			PackageName:      "telegram",
			PackageKind:      "cask",
			AppName:          "Telegram",
			Cached:           true,
			BundleIDMismatch: true,
			Replacement:      "telegram-desktop",
			RuleKey:          "cask:telegram",
			StepID:           "brew-upgrade",
			FixCommands:      []string{"brew uninstall --cask telegram"},
		}
		plan := PlanAttentionActions(it, ctx)
		pri, ok := plan.Primary()
		if !ok || pri.Key != "y" {
			t.Fatalf("expected Primary='y' (copy unlink) on BundleIDMismatch, got %+v (ok=%v)", pri, ok)
		}
		for _, blockedKey := range []string{"u", "m", "t"} {
			act, found := plan.Find(blockedKey)
			if !found || act.DisabledMsg == "" {
				t.Fatalf("expected %q explicitly blocked on BundleIDMismatch, got %+v (found=%v)", blockedKey, act, found)
			}
		}

		// Verify live ReportModel key dispatch, footer, narrow accordion, wide Quick Actions, and [U] batch!
		rec := &state.RunRecord{
			Steps: []state.StepRecord{{
				ID:        "brew-upgrade",
				ShortName: "Homebrew",
				Status:    state.StatusWarn,
				DeferredCasks: []state.DeferredCask{{
					Cask:        "telegram",
					Kind:        "cask",
					AppName:     "Telegram",
					Old:         "1.0",
					New:         "2.0",
					Cached:      true,
					Replacement: "telegram-desktop",
					Reason:      "bundle ID mismatch",
					RiskTags:    []state.RiskTag{state.TagBundleIDMismatch},
				}},
			}},
		}
		rm := NewReportModel(rec, theme, 120, 36, ReportActions{
			BuildDeferredItemUpgradeExec: func(string, string, string) (tea.ExecCommand, *DeferredUpgradeExecResult) { return nil, nil },
			BuildMigrateExec:             func(string, string, string) (tea.ExecCommand, *MigrateExecResult) { return nil, nil },
			BuildBatchCachedExec:         func([]CachedUpgradeTarget) (tea.ExecCommand, *BatchCachedExecResult) { return nil, nil },
		})
		rm.activeTab = tabAttention
		rm.attnCursor = 0

		if targets := rm.collectCachedTargets(); len(targets) != 0 {
			t.Fatalf("collectCachedTargets ([U]) must exclude BundleIDMismatch cask, got %+v", targets)
		}
		for _, k := range []rune{'u', 'm', 't'} {
			mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{k}})
			next := mod.(ReportModel)
			if next.confirm.kind != confirmNone || next.toastText == "" {
				t.Fatalf("key %q on BundleIDMismatch must show block toast without confirm, confirm=%v toast=%q", string(k), next.confirm.kind, next.toastText)
			}
		}

		wide := stripANSI(rm.renderAttentionTab(118, 28))
		narrow := stripANSI(rm.renderAttentionTab(72, 28))
		foot := stripANSI(rm.renderBottomBar(118))
		for label, out := range map[string]string{"wide": wide, "narrow": narrow, "footer": foot} {
			if strings.Contains(out, "[u]") || strings.Contains(out, "[m]") {
				t.Errorf("%s view must not advertise dead [u]/[m] on BundleIDMismatch:\n%s", label, out)
			}
		}
	})

	t.Run("AdvisoryOnly_macOS_KEV_blocks_pin_and_policy_allows_snooze", func(t *testing.T) {
		it := AttentionItem{
			Kind:         AttnMacOS,
			Title:        "macOS 15.4 KEV",
			PackageKind:  "macos",
			AdvisoryOnly: true,
			AdvisoryURL:  "https://support.apple.com/en-us/123456",
			HasKEV:       true,
			RuleKey:      "macos:15.4",
		}
		plan := PlanAttentionActions(it, ctx)
		pri, ok := plan.Primary()
		if !ok || pri.Key != "o" {
			t.Fatalf("expected Primary='o' on AdvisoryOnly macOS KEV, got %+v (ok=%v)", pri, ok)
		}
		for _, blockedKey := range []string{"p", "t"} {
			act, found := plan.Find(blockedKey)
			if !found || act.DisabledMsg == "" {
				t.Fatalf("expected %q blocked on AdvisoryOnly macOS KEV, got %+v", blockedKey, act)
			}
		}
		if act, found := plan.Find("z"); !found || act.DisabledMsg != "" {
			t.Fatalf("expected 'z' (snooze) enabled on AdvisoryOnly macOS KEV, got %+v", act)
		}

		pinCalled := false
		rec := &state.RunRecord{
			Steps: []state.StepRecord{{
				ID:        "macos-update",
				ShortName: "macOS",
				Status:    state.StatusOK,
				MacOSAdvisory: &state.MacOSSecurityAdvisory{
					LatestVersion:         "15.4",
					ActivelyExploitedCVEs: []string{"CVE-2026-0001"},
					AdvisoryURL:           "https://support.apple.com/en-us/123456",
				},
			}},
		}
		rm := NewReportModel(rec, theme, 120, 36, ReportActions{
			PinItem: func(kind, name string) (string, error) {
				pinCalled = true
				return "", nil
			},
		})
		rm.activeTab = tabAttention
		rm.attnCursor = 0

		mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
		afterP := mod.(ReportModel)
		if pinCalled || afterP.confirm.kind != confirmNone || !strings.Contains(afterP.toastText, "only available") {
			t.Fatalf("pressing [p] on AdvisoryOnly macOS KEV must block without confirm/PinItem; pinCalled=%v confirm=%v toast=%q", pinCalled, afterP.confirm.kind, afterP.toastText)
		}
		modT, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
		afterT := modT.(ReportModel)
		if !strings.Contains(afterT.toastText, "only available") {
			t.Fatalf("pressing [t] on AdvisoryOnly macOS KEV must block; toast=%q", afterT.toastText)
		}
		modZ, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
		afterZ := modZ.(ReportModel)
		if afterZ.confirm.kind != confirmSnooze {
			t.Fatalf("pressing [z] on AdvisoryOnly macOS KEV must still open snooze confirm, got %v", afterZ.confirm.kind)
		}
	})

	t.Run("MinMacOS_blocks_u_m_t", func(t *testing.T) {
		it := AttentionItem{
			Kind:        AttnDeferred,
			PackageName: "futureapp",
			PackageKind: "cask",
			MinMacOS:    "macOS 28+",
			RuleKey:     "cask:futureapp",
			Replacement: "otherapp",
		}
		plan := PlanAttentionActions(it, ctx)
		for _, k := range []string{"u", "m", "t"} {
			if act, ok := plan.Find(k); !ok || act.DisabledMsg == "" {
				t.Fatalf("expected %q blocked on MinMacOS, got %+v (ok=%v)", k, act, ok)
			}
		}
	})
}
