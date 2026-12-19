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
		CanRetry:     true,
		HasRollbacks: true,
		CanOpenNotes: true,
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

func TestBlockedAttentionCannotReenterThroughStagedBatch(t *testing.T) {
	rec := &state.RunRecord{Steps: []state.StepRecord{{
		ID: "brew-upgrade",
		DeferredCasks: []state.DeferredCask{
			{Cask: "vendor/tap/future", Cached: true, RiskTags: []state.RiskTag{state.TagMinMacOS}, Replacement: "new"},
			{Cask: "disabled", Cached: true, RiskTags: []state.RiskTag{state.TagDisabled}, Replacement: "new"},
			{Cask: "managed", Cached: true, RiskTags: []state.RiskTag{state.TagMDMManaged}},
			{Cask: "mismatch", Cached: true, RiskTags: []state.RiskTag{state.TagBundleIDMismatch}},
			{Cask: "other", Kind: "formula", Cached: true},
		},
		FormulaVulns: []state.FormulaVuln{{Formula: "other", Pinned: true, MaxSeverity: state.SeverityHigh, FixAvailable: true}},
	}}}
	snap := &AutopilotSnapshot{Staged: []state.StagedCask{
		{Token: "Future"}, {Token: "disabled"}, {Token: "managed"}, {Token: "mismatch"}, {Token: "other"}, {Token: "ready"}, {Token: "ready"},
	}}
	m := NewReportModel(rec, NewTheme(ModeASCII), 130, 32, ReportActions{
		PreloadedAutopilot:           snap,
		BuildRetryExec:               func([]string, bool, bool) (tea.ExecCommand, *RetryExecResult) { return nil, nil },
		BuildBatchCachedExec:         func([]CachedUpgradeTarget) (tea.ExecCommand, *BatchCachedExecResult) { return nil, nil },
		BuildDeferredItemUpgradeExec: func(string, string, string) (tea.ExecCommand, *DeferredUpgradeExecResult) { return nil, nil },
	})
	m.activeTab = tabAttention
	if len(m.digest.AttentionItems) != 5 || m.digest.CachedReadyCount != 0 {
		t.Errorf("expected five findings and no eligible cached rows, got %d and %d", len(m.digest.AttentionItems), m.digest.CachedReadyCount)
	}
	for i, it := range m.digest.AttentionItems {
		m.attnCursor = i
		if it.canDirectUpgrade() {
			t.Errorf("direct upgrade enabled for %q", it.PackageName)
		}
		for _, action := range m.planForAttentionItem(it).Enabled() {
			switch action.Key {
			case "u", "t", "m", "r":
				t.Errorf("%s exposed for %s", action.Key, it.PackageName)
			}
		}
		for _, key := range []rune{'u', 'm', 't', 'r'} {
			model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{key}})
			if next := model.(ReportModel); next.confirm.kind != confirmNone || len(next.rules.Policies) > 0 {
				t.Errorf("%s accepted %c", it.PackageName, key)
			}
		}
		for _, cmd := range it.FixCommands {
			if strings.Contains(cmd, "brew upgrade") || strings.Contains(cmd, "brew install") {
				t.Errorf("blocked %s still suggests %q", it.PackageName, cmd)
			}
		}
	}
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'U'}})
	got := model.(ReportModel).confirm.cachedTargets
	if len(got) != 2 || got[0].Name != "other" || got[0].Kind != "cask" || got[1].Name != "ready" {
		t.Errorf("expected only two distinct, eligible staged casks, got %+v", got)
	}
	if foot := m.renderBottomBar(200); !strings.Contains(foot, "[U] apply 2") {
		t.Errorf("wrong batch size in footer %q", foot)
	}
}

func TestCaskResolutionPreservesSameNamedFormulaSecurity(t *testing.T) {
	for _, msg := range []tea.Msg{
		deferredUpgradeDoneMsg{res: &DeferredUpgradeExecResult{Cask: "curl", Kind: "cask"}},
		migrateDoneMsg{res: &MigrateExecResult{OldPkg: "curl", Kind: "cask", Replacement: "new"}},
		batchCachedDoneMsg{res: &BatchCachedExecResult{Upgraded: []CachedUpgradeTarget{{Name: "curl", Kind: "cask"}}, Failed: []string{"curl"}}},
	} {
		rec := buildV63SecurityRecord()
		rec.Steps[0].DeferredCasks = append(rec.Steps[0].DeferredCasks, state.DeferredCask{Cask: "curl", Kind: "cask"})
		m := NewReportModel(rec, NewTheme(ModeASCII), 120, 30, ReportActions{})
		model, _ := m.Update(msg)
		d := model.(ReportModel).digest
		if rec.Steps[0].FormulaVulns[0].ResolvedInRun || d.HighCVECount != 2 || DigestRun(rec).HighCVECount != 2 || len(rec.Steps[0].DeferredCasks) != 2 || rec.Steps[0].DeferredCasks[0].EffectiveKind() != "formula" {
			t.Errorf("%T cleared a same-named vulnerable formula or left the cask unresolved", msg)
		}
	}
}

func TestAttentionMacOSAndCLTUseDistinctSnoozes(t *testing.T) {
	rec := &state.RunRecord{Steps: []state.StepRecord{{ID: "macos-updates", MacOSUpdates: []state.MacOSUpdate{
		{Name: "macOS", Version: "26.1"}, {Name: "Command Line Tools", Version: "26.1"},
	}}}}
	rules := state.NewRuleSet()
	m := NewReportModel(rec, NewTheme(ModeASCII), 120, 30, ReportActions{
		LoadRules:   func() *state.RuleSet { return rules },
		UpdateRules: func(edit func(*state.RuleSet) error) error { return edit(rules) },
	})
	m.activeTab = tabAttention
	for _, want := range []string{"macos:26.1", "clt:26.1"} {
		model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
		next := model.(ReportModel)
		if next.confirm.kind != confirmSnooze || next.confirm.snoozeKey != want {
			t.Fatalf("expected snooze for %s, got %+v", want, next.confirm)
		}
		model, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
		m = model.(ReportModel)
	}
	if m.digest.SnoozedAttn != 2 || len(m.visibleAttentionItems()) != 0 {
		t.Fatal("version snoozes did not survive digest refresh")
	}
}

func TestDeferredSnoozeUsesRecordedBrewRestrictions(t *testing.T) {
	rec := &state.RunRecord{DryRun: true, Steps: []state.StepRecord{{
		ID:            "brew-upgrade",
		DeferredCasks: []state.DeferredCask{{Cask: "managed", Old: "1", New: "2", Reason: "snoozed by user rule"}},
		BrewImpact:    map[string]state.BrewImpact{"cask:managed": {RiskTier: state.RiskHigh, RiskTags: []state.RiskTag{state.TagMDMManaged}}},
	}}}
	m := NewReportModel(rec, NewTheme(ModeASCII), 120, 30, ReportActions{
		PreloadedAutopilot: &AutopilotSnapshot{Staged: []state.StagedCask{{Token: "managed"}}},
	})
	items := m.visibleAttentionItems()
	if len(items) != 1 || !items[0].MDMManaged || items[0].canDirectUpgrade() || len(items[0].FixCommands) != 0 || len(m.collectCachedTargets()) != 0 {
		t.Fatalf("expired snooze lost the recorded restriction: %+v", items)
	}
}
