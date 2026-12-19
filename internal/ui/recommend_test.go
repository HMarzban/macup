package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestAttentionGuidanceRespectsAppOwnershipAndGuards(t *testing.T) {
	for _, tc := range []struct {
		it   AttentionItem
		want string
	}{
		{AttentionItem{Kind: AttnSparkle, PackageKind: "cask", HomebrewCask: "demo"}, "own updater"},
		{AttentionItem{Kind: AttnMacOS, Restart: true}, "restart"},
		{AttentionItem{Kind: AttnSecurity, PackageKind: "formula", Pinned: true}, "pin"},
		{AttentionItem{Kind: AttnDeferred, PackageKind: "cask", BundleIDMismatch: true}, ""},
		{AttentionItem{Kind: AttnDeferred, PackageKind: "formula", Snoozed: true}, ""},
		{AttentionItem{Kind: AttnDeferred, PackageKind: "formula", Resolved: true}, ""},
	} {
		lines := tc.it.recommendationLines()
		if tc.want == "" && len(lines) > 0 || tc.want != "" && (len(lines) != 2 || !strings.Contains(lines[0], tc.want)) {
			t.Errorf("expected %q in guidance, got %v", tc.want, lines)
		}
	}
}

func TestAttentionSelectionFitsCompactScreens(t *testing.T) {
	rec := buildV63SecurityRecord()
	m := NewReportModel(rec, NewTheme(ModeMono), 120, 24, ReportActions{
		BuildBatchCachedExec: func([]CachedUpgradeTarget) (tea.ExecCommand, *BatchCachedExecResult) { return nil, nil },
	})
	m.activeTab = tabAttention
	for i, it := range m.visibleAttentionItems() {
		if it.PackageName == "curl" {
			m.attnCursor = i
		}
	}
	wide := stripANSI(m.renderAttentionTab(118, m.bodyHeight()))
	for _, want := range []string{"CVE-2026-1234", "[u]", "[U]", "[o]", "[z]", "[l]"} {
		if !strings.Contains(wide, want) {
			t.Errorf("compact detail pane clipped %s:\n%s", want, wide)
		}
	}
	for i := 0; i < 20; i++ {
		m.digest.AttentionItems = append(m.digest.AttentionItems, AttentionItem{Kind: AttnDeferred, PackageKind: "formula", PackageName: "demo", Title: "Demo", Detail: "A deferred update", StepID: "brew-upgrade"})
	}
	m.attnCursor = len(m.digest.AttentionItems) - 1
	narrow := stripANSI(m.renderAttentionTab(78, m.bodyHeight()))
	if !strings.Contains(narrow, "[u] upgrade") || !strings.Contains(narrow, "Requires the previous Homebrew version") {
		t.Errorf("scrolled selection clipped guidance or actions:\n%s", narrow)
	}
}

func TestAttentionOpenOnlyDispatchesPlannedActions(t *testing.T) {
	rec := &state.RunRecord{Steps: []state.StepRecord{{ID: "brew-upgrade", DeferredCasks: []state.DeferredCask{{Cask: "demo"}}}}}
	m := NewReportModel(rec, NewTheme(ModeASCII), 120, 30, ReportActions{})
	m.activeTab = tabAttention
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}}); cmd != nil {
		t.Fatal("unadvertised [o] opens Software Update for a cask")
	}
}

func TestAttentionUpgradeDescribesActualCacheState(t *testing.T) {
	for _, cached := range []bool{false, true} {
		it := AttentionItem{Kind: AttnDeferred, PackageKind: "cask", PackageName: "demo", AppName: "Demo", Cached: cached}
		action, ok := PlanAttentionActions(it, AttentionPlanContext{}).Primary()
		confirm, available := (ReportModel{}).buildDeferredConfirm(it)
		if !ok || !available || action.Key != "u" || strings.Contains(action.DetailLabel, "cached") != cached || !strings.HasPrefix(confirm.prompt, action.DetailLabel+"?") {
			t.Errorf("cached=%v, action=%+v, prompt=%q", cached, action, confirm.prompt)
		}
	}
}

func TestReportLimitsHealthClaimsToCompletedChecks(t *testing.T) {
	rec := &state.RunRecord{DryRun: true, SelectedSteps: 1, TotalSteps: 3, Steps: []state.StepRecord{{ID: "housekeeping", Status: state.StatusOK}}}
	theme := NewTheme(ModeASCII)
	for _, incomplete := range []bool{false, true} {
		rec.Steps[0].Incomplete = incomplete
		digest := DigestRun(rec)
		cells := buildKPICells(rec, digest, theme)
		if cells[0].sub != "no changes made" || cells[3].val == "Healthy" {
			t.Errorf("overstated coverage: %+v", cells)
		}
		if incomplete && (digest.VerdictStatus != state.StatusWarn || cells[3].val != "Incomplete") {
			t.Errorf("missing partial result: %+v", cells)
		}
		if !incomplete && digest.VerdictStatus != state.StatusOK {
			t.Error("a successful selection was treated as a failure")
		}
	}
}
