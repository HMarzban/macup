package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestPolishRelaunchAndSnoozeEdgeCases(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	liveRec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK}},
	}

	// 1. openRelaunchConfirm clears searching state and blurs searchIn.
	rm := NewReportModel(liveRec, theme, 120, 34, ReportActions{CanRelaunch: true})
	rm.activeTab = tabSteps
	rm.searching = true
	rm.searchIn.Focus()
	rm.openRelaunchConfirm()
	if rm.searching || rm.searchIn.Focused() {
		t.Fatalf("openRelaunchConfirm must clear searching and blur searchIn; searching=%v focused=%v", rm.searching, rm.searchIn.Focused())
	}

	// 2. Live confirmRelaunch: Enter runs highlighted Dry-Run Check immediately; Up+Enter runs Full Update.
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := mod.(ReportModel)
	if cmd == nil || got.RelaunchMode() != RelaunchCheck || !got.quitting {
		t.Fatalf("expected bare Enter on live confirmRelaunch to trigger RelaunchCheck, got mode=%v quitting=%v cmdNil=%v", got.RelaunchMode(), got.quitting, cmd == nil)
	}
	rm2 := NewReportModel(liveRec, theme, 120, 34, ReportActions{CanRelaunch: true})
	rm2.openRelaunchConfirm()
	mod, _ = rm2.Update(tea.KeyMsg{Type: tea.KeyUp})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	got2 := mod.(ReportModel)
	if cmd == nil || got2.RelaunchMode() != RelaunchUpdate {
		t.Fatalf("expected Up+Enter on live confirmRelaunch to trigger RelaunchUpdate, got %v", got2.RelaunchMode())
	}

	// 3. confirmSnooze: pressing '2' when snoozeVer == "" is a clean no-op (never falls back to 7d).
	ruleEdits := 0
	rmSnz := NewReportModel(liveRec, theme, 120, 34, ReportActions{
		LoadRules: func() *state.RuleSet { return state.NewRuleSet() },
		UpdateRules: func(edit func(*state.RuleSet) error) error {
			ruleEdits++
			return edit(state.NewRuleSet())
		},
	})
	rmSnz.confirm = confirmState{
		kind:        confirmSnooze,
		snoozeKey:   "cask:slack",
		snoozeLabel: "Slack",
		snoozeVer:   "",
	}
	mod, cmd = rmSnz.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	afterNoOp := mod.(ReportModel)
	if ruleEdits != 0 || cmd != nil || afterNoOp.confirm.kind != confirmSnooze {
		t.Fatalf("pressing '2' with empty snoozeVer must be a no-op; edits=%d cmdNil=%v kind=%v", ruleEdits, cmd == nil, afterNoOp.confirm.kind)
	}

	// With non-empty snoozeVer, pressing '2' persists version snooze.
	rmSnz.confirm.snoozeVer = "4.40.0"
	mod, _ = rmSnz.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	afterVer := mod.(ReportModel)
	if ruleEdits != 1 || afterVer.confirm.kind != confirmNone {
		t.Fatalf("pressing '2' with snoozeVer must save rule and close modal; edits=%d kind=%v", ruleEdits, afterVer.confirm.kind)
	}
}

func TestPolishTaskCancelReconciliationAndSelectionPreservation(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	apps := []state.UnmanagedApp{
		{Name: "Slack", Path: "/Applications/Slack.app", HomebrewCask: "slack", Outdated: true},
		{Name: "Arc", Path: "/Applications/Arc.app", HomebrewCask: "arc", Outdated: true},
		{Name: "Blender", Path: "/Applications/Blender.app", HomebrewCask: "blender", Outdated: true},
	}

	// 1. Single adopt cancelled upfront: preserves appsSelected, does NOT stamp AdoptStatusFailed, neutral "Cancelled" toast.
	rm1 := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 118, 34, ReportActions{PreloadedApps: apps})
	rm1.appsSelected["slack"] = true
	rm1, _ = deliverTaskOutcome(rm1, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		Err:  context.Canceled,
		Adopt: &AdoptExecResult{
			AppName: "Slack",
			Cask:    "slack",
			Err:     context.Canceled,
		},
	})
	if !rm1.appsSelected["slack"] {
		t.Fatalf("cancelled single adopt must preserve appsSelected[slack]")
	}
	if _, hasOut := rm1.appsOutcomes["slack"]; hasOut {
		t.Fatalf("cancelled single adopt must not stamp failure outcome, got %+v", rm1.appsOutcomes["slack"])
	}
	if rm1.toastText != "Cancelled" || rm1.toastWarn {
		t.Fatalf("expected neutral 'Cancelled' toast, got (%q, warn=%v)", rm1.toastText, rm1.toastWarn)
	}

	// 2. Single adopt cancelled AFTER adoption succeeded: MUST still reconcile!
	persisted := 0
	rec2 := &state.RunRecord{
		Version: "6.4.0",
		Result:  "warnings",
		Steps: []state.StepRecord{{
			ID: "apps-audit", Status: state.StatusWarn,
			SparkleUpdates: []state.SparkleUpdate{{AppName: "Slack", HomebrewCask: "slack", Current: "1.0", Latest: "2.0"}},
		}},
	}
	rm2 := NewReportModel(rec2, theme, 118, 34, ReportActions{
		PreloadedApps: apps,
		PersistRun:    func(*state.RunRecord) { persisted++ },
	})
	rm2.appsSelected["slack"] = true
	rm2, _ = deliverTaskOutcome(rm2, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		Err:  context.Canceled,
		Adopt: &AdoptExecResult{
			AppName: "Slack",
			Cask:    "slack",
			Outcome: AdoptOutcome{Cask: "slack", AppName: "Slack", Status: AdoptStatusAdopted},
			Err:     context.Canceled,
		},
	})
	if !rm2.appsAdopted["slack"] || rm2.appsSelected["slack"] || persisted != 1 {
		t.Fatalf("late-cancelled single adopt must still reconcile adopted cask; adopted=%v sel=%v persisted=%d", rm2.appsAdopted["slack"], rm2.appsSelected["slack"], persisted)
	}
	if rm2.toastText != "Cancelled — approved 1 before cancel" || rm2.toastWarn {
		t.Fatalf("expected neutral partial-cancel toast, got (%q, warn=%v)", rm2.toastText, rm2.toastWarn)
	}

	// 3. Batch adopt partial cancel: reconciles adopted item, preserves selection for remaining items, neutral toast.
	persisted3 := 0
	rec3 := &state.RunRecord{
		Version: "6.4.0",
		Result:  "warnings",
		Steps: []state.StepRecord{{
			ID: "apps-audit", Status: state.StatusWarn,
			SparkleUpdates: []state.SparkleUpdate{{AppName: "Slack", HomebrewCask: "slack", Current: "1.0", Latest: "2.0"}},
		}},
	}
	rm3 := NewReportModel(rec3, theme, 118, 34, ReportActions{
		PreloadedApps: apps,
		PersistRun:    func(*state.RunRecord) { persisted3++ },
	})
	rm3.appsSelected["slack"] = true
	rm3.appsSelected["arc"] = true
	rm3.appsSelected["blender"] = true
	rm3, _ = deliverTaskOutcome(rm3, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		Err:  context.Canceled,
		BatchAdopt: &BatchAdoptExecResult{
			Adopted:  []string{"slack"},
			Outcomes: []AdoptOutcome{{Cask: "slack", AppName: "Slack", Status: AdoptStatusAdopted}},
			Err:      context.Canceled,
		},
	})
	if !rm3.appsAdopted["slack"] || rm3.appsSelected["slack"] || persisted3 != 1 {
		t.Fatalf("batch partial cancel must reconcile adopted slack; adopted=%v sel=%v persisted=%d", rm3.appsAdopted["slack"], rm3.appsSelected["slack"], persisted3)
	}
	if !rm3.appsSelected["arc"] || !rm3.appsSelected["blender"] {
		t.Fatalf("batch partial cancel must preserve appsSelected for unstarted items, got %v", rm3.appsSelected)
	}
	if rm3.toastText != "Cancelled — approved 1 before cancel" || rm3.toastWarn {
		t.Fatalf("expected neutral batch partial-cancel toast, got (%q, warn=%v)", rm3.toastText, rm3.toastWarn)
	}

	// 4. Batch cached upgrade partial cancel: reconciles upgraded item and emits neutral toast.
	rec4 := &state.RunRecord{
		Version: "6.4.0",
		Result:  "warnings",
		Steps: []state.StepRecord{{
			ID: "brew-upgrade", Status: state.StatusWarn,
			DeferredCasks: []state.DeferredCask{
				{Cask: "raycast", Kind: "cask", Old: "1.0", New: "1.1", Cached: true},
				{Cask: "git", Kind: "formula", Old: "2.0", New: "2.1", Cached: true},
			},
		}},
	}
	rm4 := NewReportModel(rec4, theme, 118, 34, ReportActions{})
	rm4, _ = deliverTaskOutcome(rm4, TaskRequest{Kind: TaskUpgrade}, &TaskOutcome{
		Kind: TaskUpgrade,
		Err:  context.Canceled,
		BatchCached: &BatchCachedExecResult{
			Upgraded: []CachedUpgradeTarget{{Name: "raycast", Kind: "cask"}},
			Err:      context.Canceled,
		},
	})
	if rm4.digest.UnresolvedAttn != 1 {
		t.Fatalf("expected raycast resolved and git still unresolved (1), got %d", rm4.digest.UnresolvedAttn)
	}
	if rm4.toastText != "Cancelled — applied 1 before cancel" || rm4.toastWarn {
		t.Fatalf("expected neutral upgrade partial-cancel toast, got (%q, warn=%v)", rm4.toastText, rm4.toastWarn)
	}
}

func TestPolishSafeRetryNarrowingAndOpenWarning(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 1. TaskAdopt retry subtracts Adopted & Disabled outcomes and updates Title.
	var retriedReqs []TaskRequest
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 118, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			retriedReqs = append(retriedReqs, req)
			return noopStartTask(ctx, req)
		},
	})
	origAdoptReq := TaskRequest{
		Kind:  TaskAdopt,
		Title: "Approve 3 apps",
		Targets: []AdoptTarget{
			{AppName: "Slack", Cask: "slack"},
			{AppName: "Muse", Cask: "muse"},
			{AppName: "Arc", Cask: "arc"},
		},
	}
	rm.taskModal = newTaskModalState(1, origAdoptReq, nil, nil)
	rm.taskModal.phase = PhaseFailed
	rm.taskModal.done = &TaskOutcome{
		Kind: TaskAdopt,
		Err:  errors.New("arc failed"),
		BatchAdopt: &BatchAdoptExecResult{
			Adopted: []string{"slack"},
			Outcomes: []AdoptOutcome{
				{Cask: "slack", Status: AdoptStatusAdopted},
				{Cask: "muse", Status: AdoptStatusDisabled},
				{Cask: "arc", Status: AdoptStatusFailed},
			},
		},
	}
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	rm = mod.(ReportModel)
	if len(retriedReqs) != 1 || len(retriedReqs[0].Targets) != 1 || retriedReqs[0].Targets[0].Cask != "arc" || retriedReqs[0].Title != "Approve 1 app" {
		t.Fatalf("expected narrowed TaskAdopt retry for [arc] with title 'Approve 1 app', got %+v", retriedReqs)
	}

	// 2. TaskAdopt retry with 0 retryable remaining closes modal with toast.
	retriedReqs = nil
	rm.taskModal = newTaskModalState(2, origAdoptReq, nil, nil)
	rm.taskModal.phase = PhaseFailed
	rm.taskModal.done = &TaskOutcome{
		Kind: TaskAdopt,
		Err:  errors.New("1 disabled"),
		BatchAdopt: &BatchAdoptExecResult{
			Adopted: []string{"slack", "arc"},
			Outcomes: []AdoptOutcome{
				{Cask: "slack", Status: AdoptStatusAdopted},
				{Cask: "muse", Status: AdoptStatusDisabled},
				{Cask: "arc", Status: AdoptStatusAdopted},
			},
		},
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	rm = mod.(ReportModel)
	if len(retriedReqs) != 0 || rm.taskModal != nil || rm.toastText != "No retryable apps remaining" {
		t.Fatalf("expected 0-remaining retry to close modal with toast; reqs=%d modal=%v toast=%q", len(retriedReqs), rm.taskModal, rm.toastText)
	}

	// 3. TaskUpgrade retry subtracts Upgraded using composite kind:name key.
	retriedReqs = nil
	origUpgReq := TaskRequest{
		Kind:  TaskUpgrade,
		Title: "Apply 3 cached updates",
		CachedTargets: []CachedUpgradeTarget{
			{Name: "foo", Kind: "formula"},
			{Name: "foo", Kind: "cask"},
			{Name: "bar", Kind: ""},
		},
	}
	rm.taskModal = newTaskModalState(3, origUpgReq, nil, nil)
	rm.taskModal.phase = PhaseFailed
	rm.taskModal.done = &TaskOutcome{
		Kind: TaskUpgrade,
		Err:  errors.New("partial failure"),
		BatchCached: &BatchCachedExecResult{
			Upgraded: []CachedUpgradeTarget{{Name: "FOO", Kind: "formula"}},
		},
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	rm = mod.(ReportModel)
	if len(retriedReqs) != 1 || len(retriedReqs[0].CachedTargets) != 2 || retriedReqs[0].Title != "Apply 2 cached updates" {
		t.Fatalf("expected composite-key narrowed TaskUpgrade retry (2 left), got %+v", retriedReqs)
	}
	if retriedReqs[0].CachedTargets[0].Kind != "cask" || retriedReqs[0].CachedTargets[0].Name != "foo" {
		t.Fatalf("expected cask:foo preserved when only formula:foo upgraded, got %+v", retriedReqs[0].CachedTargets)
	}

	// 4. buildAppsApproveConfirm populates openWarning & AdoptTarget.Open for mixed ready+open apps.
	apps := []state.UnmanagedApp{
		{Name: "Slack", Path: "/Applications/Slack.app", HomebrewCask: "slack", Outdated: true},
		{Name: "Arc", Path: "/Applications/Arc.app", HomebrewCask: "arc", Outdated: true},
		{Name: "Blender", Path: "/Applications/Blender.app", HomebrewCask: "blender", Outdated: false},
	}
	rmOpen := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 118, 34, ReportActions{PreloadedApps: apps})
	rmOpen.appsRunning = map[string]bool{"slack": true}
	for _, a := range apps {
		rmOpen.appsSelected[a.HomebrewCask] = true
	}
	rmOpen, _ = rmOpen.buildAppsApproveConfirm(rmOpen.filteredApps())
	if !strings.Contains(rmOpen.confirm.openWarning, "2 ready · 1 open") {
		t.Fatalf("expected mixed batch openWarning to contain '2 ready · 1 open', got %q", rmOpen.confirm.openWarning)
	}
	if !rmOpen.confirm.targets[0].Open || rmOpen.confirm.targets[1].Open {
		t.Fatalf("expected AdoptTarget.Open populated accurately, got %+v", rmOpen.confirm.targets)
	}
}

func TestPolishOverviewTagsAndAttentionView(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "failed",
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusFail,
				Problems: []state.Problem{{Severity: state.StatusFail, Message: "brew failed"}},
				DeferredCasks: []state.DeferredCask{
					{Cask: "oldpkg", Kind: "formula", Old: "1.0", New: "2.0", Replacement: "newpkg", Reason: "deprecated"},
					{Cask: "raycast", Kind: "cask", Old: "1.80", New: "1.81", Cached: true, Reason: "running"},
				},
			},
			{
				ID: "apps-audit", ShortName: "Apps", Status: state.StatusWarn,
				SparkleUpdates: []state.SparkleUpdate{{AppName: "iTerm", Current: "3.5", Latest: "3.6", HomebrewCask: "iterm2"}},
			},
			{
				ID: "macos-updates", ShortName: "macOS", Status: state.StatusWarn,
				MacOSUpdates: []state.MacOSUpdate{{Name: "macOS Sequoia 15.4", Version: "15.4"}},
			},
			{
				ID: "pip", ShortName: "pip", Status: state.StatusWarn,
				Problems: []state.Problem{{Severity: state.StatusWarn, Message: "pip warn"}},
			},
		},
	}
	rm := NewReportModel(rec, theme, 118, 34, ReportActions{StartTask: noopStartTask})
	rm.digest.SnoozedAttn = 2
	card := stripANSI(RenderAttentionCardEx(rec, rm.digest, 110, 2, 10, true, theme, true))
	for _, forbidden := range []string{"m migrate", "a adopt", "r retry", "l logs", "o settings", "press [3] then [Z]"} {
		if strings.Contains(card, forbidden) {
			t.Errorf("Overview Attention card must not render %q:\n%s", forbidden, card)
		}
	}
	for _, want := range []string{"migrate", "u upgrade", "adopt", "settings", "retry", "logs", "2 snoozed"} {
		if !strings.Contains(card, want) {
			t.Errorf("Overview Attention card missing %q:\n%s", want, card)
		}
	}

	// Tab 3 Detail Pane on short 100x22 viewport: UPDATE PLAN wrapped & bounded so QUICK ACTIONS never clips!
	rm.activeTab = tabAttention
	for i, it := range rm.visibleAttentionItems() {
		if it.PackageName == "raycast" {
			rm.attnCursor = i
			break
		}
	}
	shortDetail := stripANSI(rm.renderAttentionTab(100, 18))
	if !strings.Contains(shortDetail, "QUICK ACTIONS") || !strings.Contains(shortDetail, "(Enter runs primary)") {
		t.Fatalf("short Tab 3 detail pane clipped QUICK ACTIONS:\n%s", shortDetail)
	}
	// Verify UPDATE PLAN lines are indented with "  " in wider detail pane.
	wideDetail := stripANSI(rm.renderAttentionTab(118, 28))
	if !strings.Contains(wideDetail, "UPDATE PLAN") || !strings.Contains(wideDetail, "  Rollback:") {
		t.Fatalf("expected indented UPDATE PLAN lines in Tab 3 detail pane:\n%s", wideDetail)
	}

	// Tab 3 narrow accordion in ModeASCII stays pure 7-bit ASCII.
	rmASCII := NewReportModel(rec, NewTheme(ModeASCII), 78, 26, ReportActions{StartTask: noopStartTask})
	rmASCII.activeTab = tabAttention
	narrowASCII := rmASCII.renderAttentionTab(78, 22)
	for i := 0; i < len(narrowASCII); i++ {
		if narrowASCII[i] > 0x7F {
			t.Fatalf("Tab 3 narrow accordion leaked non-ASCII byte 0x%x", narrowASCII[i])
		}
	}

	// Empty attention card replaces CLI redirect with [6] and deduplicates [Z] in snoozed meta.
	rmEmpty := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 118, 30, ReportActions{})
	rmEmpty.activeTab = tabAttention
	emptyOut := stripANSI(rmEmpty.renderAttentionTab(118, 22))
	if strings.Contains(emptyOut, "macup audit") || !strings.Contains(emptyOut, "Press [6] anytime to audit /Applications.") {
		t.Fatalf("unexpected empty attention card copy:\n%s", emptyOut)
	}
	rmEmpty.digest.SnoozedAttn = 3
	snzOut := stripANSI(rmEmpty.renderAttentionTab(118, 22))
	if strings.Contains(snzOut, "([Z] show)") || !strings.Contains(snzOut, "0 active · 3 snoozed") {
		t.Fatalf("expected deduplicated snoozed card meta without ([Z] show):\n%s", snzOut)
	}
}

func TestPolishAppsTabInspectorAndCatalog(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	apps := []state.UnmanagedApp{
		{
			Name:         "LongTapApp",
			Path:         "/Applications/LongTapApp.app",
			Version:      "1.0",
			UpdateSource: "brew-catalog",
			HomebrewCask: "exampleorg/super-long-custom-tap/extremely-verbose-application-cask-name",
			Outdated:     true,
			Latest:       "1.1",
		},
		{
			Name:               "OldIntel",
			Path:               "/Applications/OldIntel.app",
			Version:            "2.0",
			UpdateSource:       "sparkle",
			HomebrewCask:       "old-intel",
			RosettaOnly:        true,
			ARM64CaskAvailable: true,
		},
	}
	actions := ReportActions{
		PreloadedApps:         apps,
		HasReleaseNotesTarget: func(state.ReleaseNoteRequest) bool { return true },
		FetchReleaseNotes: func(context.Context, state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return state.ReleaseNoteResult{}
		},
	}
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 90, 30, actions)
	rm.activeTab = tabApps

	view0 := stripANSI(rm.renderAppsTab(90, 22))
	if strings.Contains(view0, "Space select · a approve & update") {
		t.Fatalf("redundant toolbar copy must be removed:\n%s", view0)
	}
	if strings.Contains(view0, "brew-cat") || !strings.Contains(view0, "catalog") {
		t.Fatalf("expected 'brew-catalog' formatted as 'catalog':\n%s", view0)
	}
	if !strings.Contains(view0, "[o] ↗ Finder") || !strings.Contains(view0, "[n] notes") {
		t.Fatalf("expected inspector to preserve [o] ↗ Finder · [n] notes even for long tap cask:\n%s", view0)
	}
	for _, ln := range strings.Split(view0, "\n") {
		if lipgloss.Width(ln) > 90 {
			t.Fatalf("Tab 6 line overflowed 90 cols (width %d): %q", lipgloss.Width(ln), ln)
		}
	}

	// Rosetta + ARM64 cask uses in-TUI [a] guidance instead of CLI redirect at all widths.
	rm.appsCursor = 1
	for _, w := range []int{68, 118} {
		v := stripANSI(rm.renderAppsTab(w, 22))
		if strings.Contains(v, "macup adopt --force") || !strings.Contains(v, "[a] adopt") {
			t.Fatalf("width %d Rosetta inspector should use in-TUI [a] adopt guidance:\n%s", w, v)
		}
	}
}

func TestPolishHistoryTabAndDiffView(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	oneRun := []*state.RunRecord{{
		Version: "6.4.0", Start: now, DurationSec: 12, Result: "interrupted", TotalChanges: 1,
		Steps: []state.StepRecord{{
			ID: "brew-upgrade", Status: state.StatusOK,
			Changes: []state.Change{{Group: "Formulae", Name: "ripgrep", Display: "ripgrep 14.0 -> 14.1"}},
		}},
	}}

	// 1. Single run: hides [d] Changelog Diff header, guards 'd', maps interrupted -> stopped, singular "last 1 run".
	rm1 := NewReportModel(oneRun[0], theme, 118, 30, ReportActions{})
	rm1.activeTab = tabHistory
	rm1.histLoaded = true
	rm1.histRuns = oneRun
	v1 := stripANSI(rm1.renderHistoryTab(118, 22))
	if strings.Contains(v1, "Changelog Diff") {
		t.Fatalf("single-run History header must hide [d] Changelog Diff:\n%s", v1)
	}
	if !strings.Contains(v1, "stopped") || strings.Contains(v1, "interrupted") {
		t.Fatalf("expected 'interrupted' mapped to 'stopped':\n%s", v1)
	}
	if !strings.Contains(v1, "last 1 run") || strings.Contains(v1, "last 1 runs") {
		t.Fatalf("expected singular 'last 1 run' via pluralStr:\n%s", v1)
	}
	mod, _ := rm1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	rm1 = mod.(ReportModel)
	if rm1.histDiffMode || rm1.toastText == "" {
		t.Fatalf("expected 'd' on 1 run to stay out of diff mode with toast; diffMode=%v toast=%q", rm1.histDiffMode, rm1.toastText)
	}
	// If already in diff mode, 'd' still exits cleanly.
	rm1.histDiffMode = true
	mod, _ = rm1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if mod.(ReportModel).histDiffMode {
		t.Fatalf("expected 'd' to exit histDiffMode even with <2 runs")
	}

	// 2. Two runs: NoSnapshot hides [s] Snapshot Drift; 80x24 never clips [d] Runs; "changes outside macup" copy; pluralStr.
	twoRuns := append([]*state.RunRecord{}, oneRun...)
	twoRuns = append(twoRuns, &state.RunRecord{Version: "6.4.0", Start: now.Add(-24 * time.Hour), DurationSec: 10, Result: "ok"})

	var dv HistoryDiffView
	dv.Reset(twoRuns, 0)
	dv.NoSnapshot = true
	noSnapOut := stripANSI(dv.Render(twoRuns, 110, 22, theme))
	if strings.Contains(noSnapOut, "Snapshot") {
		t.Fatalf("NoSnapshot=true must hide [s] Snapshot Drift:\n%s", noSnapOut)
	}
	if !strings.Contains(noSnapOut, "1 unique package (1 total update)") {
		t.Fatalf("expected singular pluralStr in diff window:\n%s", noSnapOut)
	}

	dv.NoSnapshot = false
	for _, snapMode := range []bool{false, true} {
		dv.SnapshotMode = snapMode
		out80 := stripANSI(dv.Render(twoRuns, 80, 18, theme))
		if !strings.Contains(out80, "Runs") {
			t.Fatalf("80x24 HistoryDiffView (snap=%v) clipped [d] Runs:\n%s", snapMode, out80)
		}
		if strings.Contains(out80, "out-of-band") {
			t.Fatalf("HistoryDiffView must not contain 'out-of-band':\n%s", out80)
		}
	}
	dv.SnapshotMode = true
	wideSnap := stripANSI(dv.Render(twoRuns, 110, 22, theme))
	if !strings.Contains(wideSnap, "changes outside macup") {
		t.Fatalf("expected wide Snapshot Drift to say 'changes outside macup':\n%s", wideSnap)
	}

	// 3. Column alignment: UPDATES and DISK headers align with data cells at w=110 and w=82.
	for _, w := range []int{110, 82} {
		rm2 := NewReportModel(twoRuns[0], theme, w, 30, ReportActions{})
		rm2.activeTab = tabHistory
		rm2.histLoaded = true
		rm2.histRuns = twoRuns
		out := stripANSI(rm2.renderHistoryTab(w, 22))
		var hdrLine, rowLine string
		for _, ln := range strings.Split(out, "\n") {
			if strings.Contains(ln, "UPDATES") && strings.Contains(ln, "DISK") {
				hdrLine = ln
			}
			if strings.Contains(ln, "#1*") && strings.Contains(ln, "1 upd") {
				rowLine = ln
			}
		}
		if hdrLine == "" || rowLine == "" {
			t.Fatalf("w=%d: missing header or data row in:\n%s", w, out)
		}
		visCol := func(line, sub string) int {
			idx := strings.Index(line, sub)
			if idx < 0 {
				return -1
			}
			return lipgloss.Width(line[:idx])
		}
		if gotH, gotR := visCol(hdrLine, "UPDATES"), visCol(rowLine, "1 upd"); gotH != gotR {
			t.Errorf("w=%d: UPDATES header col %d != data col %d\nhdr: %s\nrow: %s", w, gotH, gotR, hdrLine, rowLine)
		}
		if gotH, gotR := visCol(hdrLine, "DISK"), visCol(rowLine, "—"); gotH != gotR {
			t.Errorf("w=%d: DISK header col %d != data col %d\nhdr: %s\nrow: %s", w, gotH, gotR, hdrLine, rowLine)
		}
	}
}
