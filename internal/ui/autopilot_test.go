package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func assertPureASCII(t *testing.T, label, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			t.Fatalf("%s contains ANSI escape at byte %d", label, i)
		}
		if s[i] >= 0x80 {
			t.Fatalf("%s contains non-ASCII byte 0x%02x near %q", label, s[i], s[maxInt(0, i-12):minInt(len(s), i+12)])
		}
	}
}

func assertBorderWidth(t *testing.T, label, rendered string, wantW int) {
	t.Helper()
	for li, ln := range strings.Split(strings.TrimRight(rendered, "\n"), "\n") {
		plain := stripANSI(ln)
		if strings.HasPrefix(plain, "╭") || strings.HasPrefix(plain, "│") || strings.HasPrefix(plain, "╰") ||
			strings.HasPrefix(plain, "+") || strings.HasPrefix(plain, "|") {
			if gw := lipgloss.Width(ln); gw != wantW {
				t.Errorf("%s line %d width=%d != %d: %q", label, li, gw, wantW, plain)
				break
			}
		}
	}
}

func sampleAutopilotSnapshot() AutopilotSnapshot {
	now := time.Now()
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "cask:slack", Until: now.Add(7 * 24 * time.Hour), CreatedAt: now})
	rules.SetPolicy("formula:ripgrep", state.PolicyAlwaysAuto)
	rules.SetPolicy("formula:node", state.PolicyManualOnly)
	return AutopilotSnapshot{
		Installed:    true,
		Loaded:       true,
		Mode:         "smart-apply",
		Cadence:      "every 6h",
		NextRun:      "14:30",
		LastRun:      "12m ago",
		GuardsClear:  true,
		NotifyPolicy: "actionable",
		QuietHours:   "22:00-08:00",
		PinnedCount:  2,
		Rules:        rules,
		Guards: []GuardRow{
			{ID: "power", Label: "Power & LPM", Value: "AC 94%", OK: true},
			{ID: "thermal", Label: "Thermal", Value: "Nominal", OK: true},
			{ID: "network", Label: "Network", Value: "Online", OK: true},
			{ID: "calls", Label: "Calls & Idle", Value: "Clear", OK: true},
			{ID: "disk", Label: "Disk Space", Value: "480 GB free", OK: true},
			{ID: "load", Label: "CPU & Builds", Value: "Load 1.4", OK: true},
		},
		Staged: []state.StagedCask{
			{Token: "slack", AppName: "Slack", OldVer: "4.41", NewVer: "4.42", SafeAuto: true, StagedAt: now.Add(-20 * time.Minute)},
			{Token: "cursor", AppName: "Cursor", OldVer: "2.1", NewVer: "2.2", SafeAuto: true, StagedAt: now.Add(-10 * time.Minute), ClosedSince: now.Add(-3 * time.Minute)},
		},
		Rollbacks: []*state.RollbackRecord{
			{ID: "rb-1", Timestamp: now.Add(-2 * time.Hour), Kind: "formula", Name: "gh", OldVer: "2.67.0", NewVer: "2.68.0", Status: "active"},
			{ID: "rb-2", Timestamp: now.Add(-4 * time.Hour), Kind: "cask", Name: "cursor", AppName: "Cursor", OldVer: "2.0.0", NewVer: "2.1.0", Status: "active"},
		},
		Quarantined: []state.QuarantineEntry{
			{Key: "formula:gh", BadVersion: "2.68.0", FailCount: 3, LastError: "dyld missing lib", Quarantined: true, UpdatedAt: now},
		},
		Pending: &state.PendingStatus{
			CheckedAt:         now.Add(-12 * time.Minute),
			Mode:              "smart-apply",
			OutdatedFormulae:  []string{"node"},
			OutdatedCasks:     []string{"slack", "cursor"},
			PrefetchedCount:   2,
			EstApplySec:       8,
			MajorBumps:        []string{"node"},
			DeferredRunning:   []string{"slack"},
			SnoozedCount:      1,
			TotalPending:      3,
			AutoAppliedRecent: []state.Change{{Group: "Formulae", Name: "ripgrep", Display: "ripgrep 14.0 -> 14.1", AutoApplied: true}},
			StagedReady:       []string{"cursor"},
		},
	}
}

func TestAutopilotPulseAndStaticCardsASCIIAndWidths(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() {
		SetTerminalBgOverride("")
		SetUIPrefs(origPrefs)
	})
	SetTerminalBgOverride("#262A33")

	snap := sampleAutopilotSnapshot()
	manualRec := &state.RunRecord{Version: "5.2.0", Result: "ok", DurationSec: 12}

	// Off + manual run MUST emit 0 rows!
	offSnap := AutopilotSnapshot{Installed: false, Mode: "off"}
	if got := RenderAutopilotPulseStrip(manualRec, &offSnap, 0, 120, NewThemeWithIcons(ModeColor, IconNerd)); got != "" {
		t.Fatalf("expected 0-row Pulse strip when off & manual, got:\n%s", got)
	}

	// Active smart-apply + 2 cached ready -> shows [U] apply 2 and [P] control, exact border widths.
	for _, w := range []int{60, 78, 100, 122} {
		for _, tc := range []struct {
			name string
			rm   RenderMode
			im   IconMode
		}{
			{"color-nerd", ModeColor, IconNerd},
			{"color-uni", ModeColor, IconUnicode},
			{"ascii", ModeASCII, IconASCII},
		} {
			th := NewThemeWithIcons(tc.rm, tc.im)
			pulse := RenderAutopilotPulseStrip(manualRec, &snap, 2, w, th)
			if pulse == "" {
				t.Fatalf("%s w=%d: expected non-empty Autopilot pulse strip", tc.name, w)
			}
			assertBorderWidth(t, "Pulse/"+tc.name, pulse, w)
			if tc.rm == ModeASCII {
				assertPureASCII(t, "Pulse/ASCII", pulse)
			}

			apCard := RenderAutopilotCard(snap, th, w)
			assertBorderWidth(t, "AutopilotCard/"+tc.name, apCard, w)
			if tc.rm == ModeASCII {
				assertPureASCII(t, "AutopilotCard/ASCII", apCard)
			}

			stCard := RenderStatusCard(StatusCardInput{
				Pending:     snap.Pending,
				Rules:       snap.Rules,
				Mode:        snap.Mode,
				AgentActive: true,
				NextRun:     snap.NextRun,
			}, th, w)
			assertBorderWidth(t, "StatusCard/"+tc.name, stCard, w)
			if !strings.Contains(stripANSI(stCard), "WHILE YOU WORKED") || !strings.Contains(stripANSI(stCard), "NEEDS YOUR CALL") {
				t.Errorf("StatusCard(%s w=%d) missing split digest headers:\n%s", tc.name, w, stripANSI(stCard))
			}
			if tc.rm == ModeASCII {
				assertPureASCII(t, "StatusCard/ASCII", stCard)
			}

			rbCard := RenderRollbackCard(snap.Rollbacks, snap.Quarantined, th, w)
			assertBorderWidth(t, "RollbackCard/"+tc.name, rbCard, w)
			if tc.rm == ModeASCII {
				assertPureASCII(t, "RollbackCard/ASCII", rbCard)
			}
		}
	}
}

func TestMigrateConfirmationOrder(t *testing.T) {
	var m ReportModel
	m.actions.StartTask = noopStartTask
	for _, kind := range []string{"formula", "cask"} {
		m.triggerMigrateConfirm(AttentionItem{PackageKind: kind, PackageName: "old", Replacement: "new"})
		c := m.confirm
		if c.kind != confirmMigrate || c.pkgKind != kind || !strings.Contains(c.prompt, "old -> new") {
			t.Fatalf("unexpected %s confirmation: %+v", kind, c)
		}
		if kind == "cask" && (strings.Contains(c.prompt, "installs replacement first") || !strings.Contains(c.prompt, "backup")) {
			t.Fatalf("shared app migration can remove the old cask after backup: %q", c.prompt)
		}
	}
}

func TestSmartRulesFormulaBug3AndAutopilotRollbackOverlays(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{
		Version:      "5.2.0",
		Trigger:      "autopilot",
		Start:        now,
		End:          now.Add(14 * time.Second),
		DurationSec:  14,
		Result:       "warnings",
		TotalChanges: 1,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status: state.StatusWarn, Summary: "1 upgraded · 2 deferred",
				Changes: []state.Change{
					{Group: "Formulae", Name: "gh", Old: "2.67.0", New: "2.68.0", Display: "gh 2.67.0 -> 2.68.0"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "node", Kind: "formula", Old: "22.0.0", New: "24.0.0", Reason: "major version bump", Cached: true, RiskTier: state.RiskHigh, DependentsCount: 7},
					{Cask: "slack", Kind: "cask", AppName: "Slack", Old: "4.41", New: "4.42", Reason: "app running", Cached: true, RiskTier: state.RiskMedium},
					{Cask: "old-cli", Kind: "formula", Old: "1.0", New: "1.1", Reason: "deprecated", Replacement: "new-cli", RiskTier: state.RiskMedium},
				},
			},
		},
	}

	rules := state.NewRuleSet()
	savedCount := 0
	var gotUpgradeKind, gotUpgradePkg string
	var gotPinKind, gotPinPkg string
	var gotMode string
	var unquarKey string
	snap := sampleAutopilotSnapshot()

	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 122, 38, ReportActions{
		LoadRules:   func() *state.RuleSet { return rules },
		UpdateRules: func(edit func(*state.RuleSet) error) error { savedCount++; return edit(rules) },
		PinItem: func(kind, name string) (string, error) {
			gotPinKind, gotPinPkg = kind, name
			return "Pinned " + kind + " " + name, nil
		},
		StartTask: func(_ context.Context, req TaskRequest) (*TaskHandle, error) {
			if req.Kind == TaskUpgrade && len(req.CachedTargets) == 1 {
				gotUpgradeKind, gotUpgradePkg = req.CachedTargets[0].Kind, req.CachedTargets[0].Name
			}
			return noopStartTask(context.Background(), req)
		},
		PreloadedAutopilot: &snap,
		Autopilot: AutopilotActions{
			Refresh: func() AutopilotSnapshot { return snap },
			SetMode: func(mode string) (string, error) { gotMode = mode; snap.Mode = mode; return "Mode " + mode, nil },
		},
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
			return snap.Rollbacks, snap.Quarantined
		},
		ClearQuarantine: func(key string) error { unquarKey = key; return nil },
	})

	// Bug #3: Formula deferred item MUST use `brew upgrade node` (NOT `--cask`), and prompt "Upgrade formula 'node' now?".
	if rm.digest.AttentionItems[0].PackageKind != "formula" || rm.digest.AttentionItems[0].FixCommands[0] != "brew upgrade node" {
		t.Fatalf("Bug #3 regression: expected formula fix 'brew upgrade node', got kind=%q fix=%v",
			rm.digest.AttentionItems[0].PackageKind, rm.digest.AttentionItems[0].FixCommands)
	}
	if rm.digest.CachedReadyCount != 2 {
		t.Fatalf("expected CachedReadyCount=2, got %d", rm.digest.CachedReadyCount)
	}

	// Overview 'u' on formula deferred item must open formula prompt (not "Quit ... cask").
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmDeferredUpgrade || rm.confirm.pkgKind != "formula" || strings.Contains(rm.confirm.prompt, "Quit") {
		t.Fatalf("expected formula upgrade prompt without Quit, got kind=%v pkgKind=%q prompt=%q", rm.confirm.kind, rm.confirm.pkgKind, rm.confirm.prompt)
	}
	_ = gotUpgradeKind
	_ = gotUpgradePkg
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// Overview 'U' batch cached flush confirm (merges 2 Attention cached + unique staged 'cursor' from snap.Staged = 3).
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'U'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmBatchCached || len(rm.confirm.cachedTargets) != 3 {
		t.Fatalf("expected confirmBatchCached with 3 deduplicated targets (node, slack, cursor), got kind=%v len=%d", rm.confirm.kind, len(rm.confirm.cachedTargets))
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// Tab 3 Attention: 't' opens the policy chooser, 'z' + '1' snoozes node for 7d, 'Z' reveals snoozed, 'z' unsnoozes!
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	rm = mod.(ReportModel)
	if rules.PolicyFor("formula:node") != state.PolicyAlwaysAuto || savedCount < 1 {
		t.Fatalf("expected 't' to set formula:node -> always-auto, got %q (saved=%d)", rules.PolicyFor("formula:node"), savedCount)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmSnooze {
		t.Fatalf("expected 'z' to open confirmSnooze, got %v", rm.confirm.kind)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	rm = mod.(ReportModel)
	if rm.digest.SnoozedAttn != 1 || len(rm.visibleAttentionItems()) != 2 {
		t.Fatalf("expected 1 snoozed & 2 visible attention items, got snoozed=%d vis=%d", rm.digest.SnoozedAttn, len(rm.visibleAttentionItems()))
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
	rm = mod.(ReportModel)
	if !rm.showSnoozed || len(rm.visibleAttentionItems()) != 3 {
		t.Fatalf("expected 'Z' to show all 3 items incl. snoozed, show=%v vis=%d", rm.showSnoozed, len(rm.visibleAttentionItems()))
	}
	// Migrate deprecated item ('m' on item index 2 = old-cli -> new-cli).
	rm.attnCursor = 2
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmMigrate || rm.confirm.migrateOld != "old-cli" || rm.confirm.migrateNew != "new-cli" {
		t.Fatalf("expected confirmMigrate old-cli->new-cli, got %+v", rm.confirm)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// Unified 'p' pin on Attention.
	rm.attnCursor = 0
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmPin || rm.confirm.pinKind != "formula" {
		t.Fatalf("expected confirmPin formula on Attention, got %+v", rm.confirm)
	}
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	rm = mod.(ReportModel)
	if cmd != nil {
		_ = cmd()
	}
	if gotPinKind != "formula" || gotPinPkg != "node" {
		t.Fatalf("expected PinItem(formula, node), got (%q, %q)", gotPinKind, gotPinPkg)
	}

	// Global 'P' opens Autopilot Control Plane overlay; 'm' cycles mode; 'b' jumps to Rollback Inspector!
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}})
	rm = mod.(ReportModel)
	if rm.overlay != overlayAutopilot || !strings.Contains(stripANSI(rm.View()), "Autopilot Control Plane") {
		t.Fatal("expected 'P' to open Autopilot Control Plane overlay")
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rm = mod.(ReportModel)
	if gotMode != "off" {
		t.Fatalf("expected 'm' from smart-apply to cycle to off, got %q", gotMode)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	rm = mod.(ReportModel)
	if rm.overlay != overlayRollback || !strings.Contains(stripANSI(rm.View()), "Rollback & Version Inspector") {
		t.Fatal("expected 'b' from Autopilot to open Rollback Inspector overlay")
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	rm = mod.(ReportModel)
	if unquarKey != "formula:gh" {
		t.Fatalf("expected 'u' in Rollback Inspector to clear quarantine for formula:gh, got %q", unquarKey)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.overlay == overlayRollback {
		t.Fatal("expected Esc to close Rollback Inspector")
	}
}

func TestSixUXPolishFixes(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() {
		SetTerminalBgOverride("")
		SetUIPrefs(origPrefs)
	})
	SetTerminalBgOverride("#262A33")
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 1. Settings Studio: mouse click-to-focus & toggle + persisted s.scroll + Live Style Preview bar + Autopilot section!
	sm := NewSettingsModel(AppSettingsFromConfig(config.Default()), theme, true, nil)
	sm.width = 120
	sm.height = 30
	// Appearance row 0 is focused -> Live Style Preview bar must be visible!
	if !strings.Contains(stripANSI(sm.View()), "preview") {
		t.Fatalf("expected Settings Studio Live Style Preview bar when Appearance row focused")
	}
	// Navigate down to bottom -> s.scroll must advance (persisted, not stuck at 0!).
	for i := 0; i < 16; i++ {
		sm.HandleKey(tea.KeyMsg{Type: tea.KeyDown})
	}
	if sm.scroll == 0 {
		t.Fatalf("expected persisted s.scroll > 0 when scrolled to bottom of 22 settings rows")
	}
	// Reset to top, click row 1 (brand_icon) once to focus, again to cycle value!
	sm.HandleKey(tea.KeyMsg{Type: tea.KeyHome})
	// Standalone bodyTopY=3, card hdrRows=3 -> row 0 (section header) at Y=6, row 0 (theme) at Y=7, row 1 (brand_icon) at Y=8.
	sm.HandleMouse(20, 8, 3, ShellWidth(120), 23)
	if sm.cursor != 1 {
		t.Fatalf("expected click at Y=8 to focus brand_icon (cursor 1), got %d", sm.cursor)
	}
	beforeBrand := sm.Current().BrandIcon
	sm.HandleMouse(20, 8, 3, ShellWidth(120), 23)
	if sm.Current().BrandIcon == beforeBrand {
		t.Fatalf("expected 2nd click on brand_icon to cycle value from %q", beforeBrand)
	}

	// 2. Narrow Attention (<94 cols) multi-line accordion click via lineToItem!
	rec := &state.RunRecord{
		Version: "5.2.0", Result: "warnings", DurationSec: 10,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Lane: state.LaneBrew, Status: state.StatusWarn,
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.1", New: "4.2", Reason: "running app with long description", Cached: true},
					{Cask: "cursor", AppName: "Cursor", Old: "2.1", New: "2.2", Reason: "running", Cached: true},
				},
			},
		},
	}
	rm := NewReportModel(rec, theme, 78, 34, ReportActions{})
	rm.activeTab = tabAttention
	items := rm.visibleAttentionItems()
	_, _, lineToItem := rm.buildNarrowAttentionLines(items, ShellWidth(78))
	// Find the exact displayed line for item 1 (after item 0's expanded accordion lines!).
	item1Line := -1
	for li, idx := range lineToItem {
		if idx == 1 {
			item1Line = li
			break
		}
	}
	if item1Line <= 1 {
		t.Fatalf("expected item 0 accordion to span >1 line on narrow 78-col, item1Line=%d", item1Line)
	}
	// bodyTopY(4) + cardHeaderRows(3) + item1Line
	mod, _ := rm.Update(tea.MouseMsg{X: 10, Y: 7 + item1Line, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.attnCursor != 1 {
		t.Fatalf("expected narrow Attention accordion click at Y=%d to focus item 1, got %d", 7+item1Line, rm.attnCursor)
	}

	// 3. Overview Attention title has no double-space bug ("Needs attention", not "  Needs attention").
	attnCard := stripANSI(RenderAttentionCardEx(rec, rm.digest, 100, 2, 4, true, theme))
	if strings.Contains(attnCard, "  Needs attention") {
		t.Fatalf("Overview Attention title still has double-space bug:\n%s", attnCard)
	}

	// 4. Live DAG narrow 78-col progress bar NEVER wraps!
	evCh := make(chan engine.Event)
	close(evCh)
	tm := NewTUIModel(TUIConfig{
		Theme:    theme,
		Steps:    []*engine.Step{{ID: "brew-upgrade", Name: "Homebrew", ShortName: "Brew", Lane: state.LaneBrew}},
		EstTotal: 120,
		Events:   evCh,
		RunStart: time.Now().Add(-15 * time.Second),
		LogShort: "~/Library/Logs/macup/macup-20261128-120000.log",
	})
	tm.width = 78
	tm.height = 30
	tm.rows[0].Status = state.StatusWarn
	tm.rows[0].Changes = 12
	dagLines := strings.Split(tm.View(), "\n")
	if len(dagLines) > 1 && lipgloss.Width(dagLines[1]) > 78 {
		t.Fatalf("Live DAG progress rail overflowed 78 cols (got width %d): %q", lipgloss.Width(dagLines[1]), stripANSI(dagLines[1]))
	}

	// 5. Step Picker clicking lane card header toggles the whole lane!
	steps := []*engine.Step{
		{ID: "brew-update", Name: "Brew update", ShortName: "Brew", Lane: state.LaneBrew},
		{ID: "brew-upgrade", Name: "Brew upgrade", ShortName: "Upgrade", Lane: state.LaneBrew},
		{ID: "rust", Name: "Rust", ShortName: "Rust", Lane: state.LaneToolchains},
	}
	pm := NewPickerModel(PickerConfig{Theme: theme, Steps: steps, Width: 122, Height: 34})
	// Row 4 = card top border, Row 5 = lane card inner header ("1 HOMEBREW").
	pmod, _ := pm.Update(tea.MouseMsg{X: 10, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	pm = pmod.(PickerModel)
	if pm.Selected()["brew-update"] || pm.Selected()["brew-upgrade"] || !pm.Selected()["rust"] {
		t.Fatalf("expected clicking HOMEBREW lane header at Y=5 to toggle whole Brew lane OFF, got %+v", pm.Selected())
	}

	// 6. Overview sliceViewport adds ↑ top scroll cue when scroll > 0 and never clips bottom at maxOff.
	manyLines := make([]string, 30)
	for i := range manyLines {
		manyLines[i] = "line"
	}
	scrolledMid := stripANSI(sliceViewport(manyLines, 5, 10, theme))
	if !strings.Contains(scrolledMid, "5 lines above") || !strings.Contains(scrolledMid, "15 more lines") {
		t.Fatalf("expected both top & bottom scroll cues in mid viewport, got:\n%s", scrolledMid)
	}
	scrolledEnd := stripANSI(sliceViewport(manyLines, 20, 10, theme))
	if strings.Contains(scrolledEnd, "more lines") {
		t.Fatalf("expected NO bottom overwrite when scroll == maxOff, got:\n%s", scrolledEnd)
	}
	// Singular pluralization: 1 line above / 1 more line.
	scrolledOne := stripANSI(sliceViewport(manyLines[:12], 1, 10, theme))
	if !strings.Contains(scrolledOne, "1 line above") || !strings.Contains(scrolledOne, "1 more line ") {
		t.Fatalf("expected singular '1 line above' and '1 more line', got:\n%s", scrolledOne)
	}
}

func TestWave3UXPolishRegressions(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() {
		SetTerminalBgOverride("")
		SetUIPrefs(origPrefs)
	})
	SetTerminalBgOverride("#262A33")
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 1. Deprecated self-arrow suppressed -> "Deprecated: openssl@1.1 -> openssl@3".
	rec := &state.RunRecord{
		Version: "5.2.0", Result: "warnings",
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusWarn,
				DeferredCasks: []state.DeferredCask{
					{Cask: "openssl@1.1", Kind: "formula", Old: "1.1.1w", New: "1.1.1w", Replacement: "openssl@3", Reason: "deprecated"},
				},
			},
		},
	}
	d := DigestRun(rec)
	if len(d.AttentionItems) != 1 || d.AttentionItems[0].Title != "Deprecated: openssl@1.1 -> openssl@3" {
		t.Fatalf("expected deprecated replacement title without self-arrow, got %+v", d.AttentionItems)
	}

	// 2. [P] U flush merges daemon-staged casks from autopilotSnap.Staged.
	snap := AutopilotSnapshot{
		Installed: true, Loaded: true, Mode: "smart-apply", Cadence: "every 6h", NextRun: "in 2h", LastRun: "12m ago",
		NotifyPolicy: "actionable", QuietHours: "22:00-08:00", GuardsClear: true,
		Staged: []state.StagedCask{{Token: "slack", AppName: "Slack", NewVer: "4.2"}},
	}
	rm := NewReportModel(rec, theme, 78, 30, ReportActions{
		PreloadedAutopilot: &snap,
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
			return []*state.RollbackRecord{
				{ID: "r1", Timestamp: time.Now().Add(-2 * time.Hour), Kind: "formula", Name: "gh", OldVer: "2.49.0", NewVer: "2.50.0", Status: "active"},
			}, []state.QuarantineEntry{{Key: "formula:gh", Quarantined: true}}
		},
	})
	targets := rm.collectCachedTargets()
	if len(targets) != 1 || targets[0].Name != "slack" {
		t.Fatalf("expected collectCachedTargets to merge autopilotSnap.Staged, got %+v", targets)
	}

	// 3. Narrow 78-col Rollback Inspector preserves full quarantined/active status without clipping.
	rm.openRollbackInspector("")
	rbView := stripANSI(rm.renderRollbackOverlay(ShellWidth(78), 22))
	if !strings.Contains(rbView, "quarantined") {
		t.Fatalf("expected full 'quarantined' status on 78-col Rollback Inspector, got:\n%s", rbView)
	}

	// 4. Narrow 78-col Autopilot Control Plane telemetry line never clips mid-word.
	am := NewAutopilotModel(snap, theme, true, AutopilotActions{
		SetMode: func(mode string) (string, error) { return "ok", nil },
	})
	am.width = 78
	am.height = 30
	apView := stripANSI(am.View())
	if strings.Contains(apView, "actio…") || strings.Contains(apView, "notify: a") {
		t.Fatalf("expected unclipped 78-col Autopilot telemetry, got:\n%s", apView)
	}

	// 5. Autopilot mode-pill exact mouse hit-testing for "smart-apply" (zero +4 col drift).
	am.width = 120
	am.height = 34
	am.snap.Mode = "off"
	w := ShellWidth(120)
	mw := autopilotModalWidth(w)
	padLeft := (w - mw) / 2
	padX := CardPadX(mw, theme)
	// Pill widths: "off" (5) + 1 + "prefetch" (10) + 1 = offset 17 -> start of "smart-apply" pill!
	startX := ShellMarginCols(120) + padLeft + 1 + padX + lipgloss.Width(theme.RenderPill("off", theme.PillTag)) + 1 + lipgloss.Width(theme.RenderPill("prefetch", theme.PillTag)) + 1
	am.HandleMouse(startX+1, 6, 3, w, 27)
	am.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if am.snap.Mode != "smart-apply" {
		t.Fatalf("expected click at exact start of smart-apply pill (x=%d) to switch mode, got %q", startX+1, am.snap.Mode)
	}
}

func TestAutopilotCountsRetryableSnapshots(t *testing.T) {
	snap := sampleAutopilotSnapshot()
	snap.Rollbacks[0].Status = "failed"
	snap.Rollbacks[1].Status = "rolled_back"
	m := NewAutopilotModel(snap, NewThemeWithIcons(ModeASCII, IconASCII), false, AutopilotActions{})
	if view := m.RenderOverlay(120, 46); !strings.Contains(view, "1 rollback snapshot available") {
		t.Fatalf("retryable rollback missing: %s", view)
	}
}

func TestAutopilotStandaloneActiveTaskAndFlushGate(t *testing.T) {
	snap := sampleAutopilotSnapshot()
	// Without StartFlushTask, standalone Autopilot hides the [U] apply footer hint and returns nil ActiveTask.
	noFlush := NewAutopilotModel(snap, NewThemeWithIcons(ModeColor, IconNerd), true, AutopilotActions{})
	if noFlush.ActiveTask() != nil {
		t.Fatal("expected nil ActiveTask when no flush task is running")
	}
	if strings.Contains(stripANSI(noFlush.View()), "U  apply") {
		t.Fatalf("standalone Autopilot without StartFlushTask must hide dead U apply hint:\n%s", stripANSI(noFlush.View()))
	}

	evCh := make(chan TaskEvent, 2)
	doneCh := make(chan struct{})
	defer close(doneCh)
	handle := &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}
	withFlush := NewAutopilotModel(snap, NewThemeWithIcons(ModeColor, IconNerd), true, AutopilotActions{
		FlushCandidates: func() []CachedUpgradeTarget {
			return []CachedUpgradeTarget{{Kind: "cask", Name: "cursor"}}
		},
		StartFlushTask: func(_ context.Context, _ []CachedUpgradeTarget) (*TaskHandle, error) { return handle, nil },
	})
	if !strings.Contains(stripANSI(withFlush.View()), "U  apply") {
		t.Fatalf("standalone Autopilot with StartFlushTask must advertise U apply:\n%s", stripANSI(withFlush.View()))
	}
	mod, _ := withFlush.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'U'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if got := mod.(AutopilotModel).ActiveTask(); got != handle {
		t.Fatalf("expected ActiveTask()=%p, got %p", handle, got)
	}
}
