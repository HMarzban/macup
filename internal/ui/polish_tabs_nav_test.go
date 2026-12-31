package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func makePolishNavRecord() *state.RunRecord {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	return &state.RunRecord{
		Version:      "6.4.0",
		Start:        now,
		End:          now.Add(12 * time.Second),
		DurationSec:  12,
		Result:       "ok",
		TotalChanges: 2,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Lane: state.LaneBrew,
				Status: state.StatusOK, DurationSec: 6,
				Changes: []state.Change{
					{Group: "Formulae", Name: "jq", Old: "1.7.0", New: "1.7.1", Display: "jq 1.7.0 -> 1.7.1"},
				},
				LogLines: []string{"==> Upgrading jq", "jq 1.7.0 -> 1.7.1"},
			},
			{
				Index: 2, ID: "npm", ShortName: "npm global", Lane: state.LaneToolchains,
				Status: state.StatusOK, DurationSec: 3,
				Changes: []state.Change{
					{Group: "npm (brew)", Name: "typescript", Old: "5.7", New: "5.8", Display: "typescript 5.7 -> 5.8"},
				},
				LogLines: []string{},
			},
			{
				Index: 3, ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains,
				Status: state.StatusOK, DurationSec: 3,
				LogLines: []string{"rustup info"},
			},
		},
	}
}

func TestPolishGlobalSearchTabClickBlurAndCtrlC(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "AppCleaner", Path: "/Applications/AppCleaner.app", Version: "3.6", Latest: "3.7", Outdated: true, HomebrewCask: "appcleaner"},
		{Name: "Raycast", Path: "/Applications/Raycast.app", Version: "1.8", Latest: "1.9", Outdated: true, HomebrewCask: "raycast"},
	}
	m := NewReportModel(makePolishNavRecord(), NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{
		PreloadedApps: apps,
	})
	m.activeTab = tabApps
	m.appsSelected["appcleaner"] = true

	// Enter live '/' search and type a query.
	mod, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m = mod.(ReportModel)
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ray")})
	m = mod.(ReportModel)
	if !m.searching || !m.searchIn.Focused() || m.query != "ray" {
		t.Fatalf("expected active focused search with query='ray', got searching=%v focused=%v query=%q", m.searching, m.searchIn.Focused(), m.query)
	}

	// 1st Ctrl+C cancels search cleanly WITHOUT quitting or losing Tab 6 selection.
	mod, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = mod.(ReportModel)
	if m.quitting || cmd != nil {
		t.Fatalf("1st Ctrl+C during '/' must cancel search, not quit (quitting=%v cmd=%v)", m.quitting, cmd)
	}
	if m.searching || m.searchIn.Focused() || m.query != "" {
		t.Fatalf("1st Ctrl+C should clear/blur search, got searching=%v focused=%v query=%q", m.searching, m.searchIn.Focused(), m.query)
	}
	if !m.appsSelected["appcleaner"] {
		t.Fatalf("1st Ctrl+C must preserve Tab 6 multi-select checkboxes")
	}

	// 2nd Ctrl+C quits cleanly.
	mod, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = mod.(ReportModel)
	if !m.quitting || cmd == nil {
		t.Fatalf("2nd Ctrl+C should quit macup (quitting=%v cmd=%v)", m.quitting, cmd)
	}

	// Clicking a tab in the Tab Bar during '/' blurs and exits search.
	m2 := NewReportModel(makePolishNavRecord(), NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{})
	m2.activeTab = tabChanges
	mod, _ = m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m2 = mod.(ReportModel)
	if !m2.searching || !m2.searchIn.Focused() {
		t.Fatalf("expected focused search before tab click")
	}
	w := ShellWidth(m2.width)
	tb := m2.computeTabBar(w)
	var logsSpan tabSpan
	for _, sp := range tb.spans {
		if sp.id == tabLogs {
			logsSpan = sp
		}
	}
	clickX := ShellMarginCols(m2.width) + logsSpan.startCol + 1
	mod, _ = m2.Update(tea.MouseMsg{X: clickX, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m2 = mod.(ReportModel)
	if m2.activeTab != tabLogs {
		t.Fatalf("expected tab click to switch to tabLogs, got %v", m2.activeTab)
	}
	if m2.searching || m2.searchIn.Focused() {
		t.Fatalf("tab bar click during '/' must clear m.searching and blur searchIn")
	}
}

func TestPolishTaskModalClipboardToastFeedback(t *testing.T) {
	m := NewReportModel(makePolishNavRecord(), NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{})
	tm := newTaskModalState(1, TaskRequest{Kind: TaskRetry, Title: "Retry"}, nil, nil)
	tm.phase = PhaseFailed
	tm.done = &TaskOutcome{Kind: TaskRetry, Summary: "Failed", Err: fmt.Errorf("boom")}
	m.taskModal = tm

	mod, cmd := m.Update(toastMsg{text: "✔ Copied error details to clipboard", warn: false})
	m = mod.(ReportModel)
	if cmd != nil {
		t.Fatalf("expected toastMsg during modalTask to stay inline with nil cmd")
	}
	if m.taskModal.copyNotice != "Copied error details to clipboard" || m.taskModal.copyWarn {
		t.Fatalf("unexpected taskModal copy feedback: notice=%q warn=%v", m.taskModal.copyNotice, m.taskModal.copyWarn)
	}
	rendered := ansi.Strip(m.View())
	if !strings.Contains(rendered, "Copied error details to clipboard") {
		t.Fatalf("expected inline copy feedback visible in modalTask View:\n%s", rendered)
	}
}

func TestPolishTab2InspectorMouseGuardAndZeroChangesScroll(t *testing.T) {
	rec := makePolishNavRecord()
	m := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 118, 30, ReportActions{
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
			return []*state.RollbackRecord{{Kind: "formula", Name: "jq", Status: "active", ExpiresAt: time.Now().Add(time.Hour)}}, nil
		},
		HasReleaseNotesTarget: func(state.ReleaseNoteRequest) bool {
			return true
		},
		FetchReleaseNotes: func(context.Context, state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return state.ReleaseNoteResult{}
		},
	})
	m.activeTab = tabChanges

	// Group row inspector must NOT show [Space] keycap.
	m.chgCursor = 0
	grpInsp := ansi.Strip(m.renderChangesInspector(80))
	if strings.Contains(grpInsp, "[Space]") {
		t.Fatalf("group inspector must strip duplicate [Space] keycap, got %q", grpInsp)
	}

	// Formula row inspector shows Policy + Rollback (using changeKindForGroup, not dead 'Homebrew formulae') and NO [n]/[b]/[l].
	m.chgCursor = 1 // jq in Formulae
	brewInsp := ansi.Strip(m.renderChangesInspector(100))
	if !strings.Contains(brewInsp, "Policy: default") || !strings.Contains(brewInsp, "Rollback: available") {
		t.Fatalf("Formulae inspector missing Policy/Rollback: %q", brewInsp)
	}
	for _, dup := range []string{"[n]", "[b]", "[l]", "[Space]"} {
		if strings.Contains(brewInsp, dup) {
			t.Fatalf("Formulae inspector must strip duplicate keycap %q: %q", dup, brewInsp)
		}
	}

	// npm row inspector must NOT show phantom 'Policy: default'.
	m.chgCursor = 3 // typescript in npm (brew)
	npmInsp := ansi.Strip(m.renderChangesInspector(100))
	if strings.Contains(npmInsp, "Policy:") {
		t.Fatalf("non-Homebrew row must NOT show phantom Policy:, got %q", npmInsp)
	}

	// Clicking on inspector/hairline rows (contentY >= listViewH) must NOT change chgCursor.
	bodyH := m.bodyHeight()
	listViewH := m.changesListViewH(bodyH)
	m.chgCursor = 1
	inspectorY := 4 + CardHeaderRows(m.theme) + listViewH + 1
	mod, _ := m.Update(tea.MouseMsg{X: ShellMarginCols(m.width) + 6, Y: inspectorY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = mod.(ReportModel)
	if m.chgCursor != 1 {
		t.Fatalf("clicking Tab 2 inspector row must not change chgCursor, got %d", m.chgCursor)
	}

	// 0-changes multi-column scroll maxOff divides by actual cols (3 at wide width).
	var curItems []state.CurrentItem
	for i := 0; i < 30; i++ {
		curItems = append(curItems, state.CurrentItem{Name: fmt.Sprintf("pkg-%02d\x1b[31m", i), Version: "1.0"})
	}
	zeroRec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusOK, Current: curItems}},
	}
	mz := NewReportModel(zeroRec, NewThemeWithIcons(ModeColor, IconNerd), 140, 26, ReportActions{})
	mz.activeTab = tabChanges
	mod, _ = mz.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	mz = mod.(ReportModel)
	// At w=136 (BPWide), cols=3 -> 30 items = 10 rows + 3 header rows = 13 total lines <= viewH (14) -> maxOff == 0!
	if mz.chgScroll != 0 {
		t.Fatalf("expected 0-changes 3-col maxOff=0 when 13 lines fit viewport, got chgScroll=%d", mz.chgScroll)
	}
	// Sanitized cur.Name in ModeASCII leaks zero ESC bytes.
	mzASCII := NewReportModel(zeroRec, NewThemeWithIcons(ModeASCII, IconASCII), 120, 26, ReportActions{})
	mzASCII.activeTab = tabChanges
	outASCII := mzASCII.renderChangesTab(116, 18)
	if strings.Contains(outASCII, "\x1b") {
		t.Fatalf("Tab 2 0-changes view leaked raw ESC from unsanitized cur.Name")
	}
}

func TestPolishTab3DeferredOpenWarningAndDryRunTeamID(t *testing.T) {
	dryRec := &state.RunRecord{
		Version: "6.4.0",
		DryRun:  true,
		Result:  "failed",
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusFail,
				Problems: []state.Problem{
					{Severity: state.StatusFail, Message: "cursor: TeamID changed (AAA -> BBB)"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.40", New: "4.41", Reason: "App open"},
				},
			},
		},
	}
	m := NewReportModel(dryRec, NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{
		StartTask: func(context.Context, TaskRequest) (*TaskHandle, error) { return nil, nil },
	})
	m.activeTab = tabAttention

	// 1. buildDeferredConfirm populates openWarning for GUI casks with AppName.
	cs, ok := m.buildDeferredConfirm(AttentionItem{
		PackageKind: "cask",
		PackageName: "slack",
		AppName:     "Slack",
	})
	if !ok || cs.openWarning == "" || !strings.Contains(cs.openWarning, "Slack") {
		t.Fatalf("expected buildDeferredConfirm to populate openWarning for running cask, got ok=%v warn=%q", ok, cs.openWarning)
	}

	// 2. Dry-run TeamIDMismatch retry must NOT set trustTeamID=true.
	items := m.visibleAttentionItems()
	teamIdx := -1
	for i, it := range items {
		if it.TeamIDMismatch {
			teamIdx = i
			break
		}
	}
	if teamIdx < 0 {
		t.Fatalf("expected TeamIDMismatch attention item in dry-run fixture")
	}
	m.attnCursor = teamIdx
	mod, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = mod.(ReportModel)
	if m.confirm.kind != confirmRetry {
		t.Fatalf("expected confirmRetry on 'r', got %v", m.confirm.kind)
	}
	if m.confirm.trustTeamID {
		t.Fatalf("dry-run TeamIDMismatch retry must set trustTeamID=false")
	}
}

func TestPolishTab4SearchClampsStepCursor(t *testing.T) {
	steps := make([]state.StepRecord, 10)
	for i := range steps {
		steps[i] = state.StepRecord{
			Index: i + 1, ID: fmt.Sprintf("step-%02d", i+1), ShortName: fmt.Sprintf("Step %02d", i+1),
			Status: state.StatusOK, DurationSec: 1,
		}
	}
	m := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok", DurationSec: 10, Steps: steps}, NewThemeWithIcons(ModeColor, IconNerd), 118, 30, ReportActions{})
	m.activeTab = tabSteps
	m.stepCursor = 8
	m.syncStepScroll(m.filteredSteps())

	// Filter down to 1 matching step via '/': stepCursor MUST clamp to 0 immediately.
	mod, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m = mod.(ReportModel)
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("step-02")})
	m = mod.(ReportModel)
	if len(m.filteredSteps()) != 1 {
		t.Fatalf("expected 1 filtered step, got %d", len(m.filteredSteps()))
	}
	if m.stepCursor != 0 {
		t.Fatalf("expected Tab 4 stepCursor clamped to 0 on '/' query update, got %d", m.stepCursor)
	}
}

func TestPolishTab5WrappedBottomReachAndMatchIndexing(t *testing.T) {
	// Final raw line wraps 28+ visual lines at ~70 cols; marker sits at the very end.
	var longTail strings.Builder
	for i := 0; i < 28; i++ {
		fmt.Fprintf(&longTail, "chunk-%02d-abcdefghijklmnopqrstuvwxyz-0123456789 ", i)
	}
	longTail.WriteString("FINAL_BOTTOM_NEEDLE")

	rec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "ok",
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Lane: state.LaneBrew, Status: state.StatusOK,
				LogLines: []string{
					"first short line",
					"second line with NEEDLE_ONE",
					longTail.String(),
				},
			},
			{
				Index: 2, ID: "empty-step", ShortName: "Empty", Lane: state.LaneToolchains, Status: state.StatusOK,
				LogLines: nil,
			},
		},
	}
	m := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 118, 26, ReportActions{})
	m.activeTab = tabLogs
	m.logWrap = true

	// Pressing 'G' must scroll to the true bottom wrapped visual row showing FINAL_BOTTOM_NEEDLE.
	mod, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	m = mod.(ReportModel)
	if m.logScroll == 0 {
		t.Fatalf("expected non-zero wrapped logScroll on 'G', got 0")
	}
	view := ansi.Strip(m.renderLogsTab(ShellWidth(m.width), m.bodyHeight()))
	if !strings.Contains(view, "FINAL_BOTTOM_NEEDLE") {
		t.Fatalf("expected 'G' in wrapped Tab 5 to reach true bottom visual line:\n%s", view)
	}

	// Global 'e' with wrap enabled must ALSO reach FINAL_BOTTOM_NEEDLE.
	m.activeTab = tabOverview
	m.logScroll = 0
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	m = mod.(ReportModel)
	viewE := ansi.Strip(m.renderLogsTab(ShellWidth(m.width), m.bodyHeight()))
	if !strings.Contains(viewE, "FINAL_BOTTOM_NEEDLE") {
		t.Fatalf("expected 'e' in wrapped Tab 5 to reach true bottom visual line:\n%s", viewE)
	}

	// '/' search maps matches onto wrapped visual rows and displays match X/N.
	m.logScroll = 0
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m = mod.(ReportModel)
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("NEEDLE")})
	m = mod.(ReportModel)
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mod.(ReportModel)
	if len(m.logMatchIdx) != 2 {
		t.Fatalf("expected 2 wrapped log matches, got %v", m.logMatchIdx)
	}
	if m.logMatchIdx[1] <= 15 {
		t.Fatalf("expected 2nd wrapped match visual row index > 15, got %d", m.logMatchIdx[1])
	}
	wideMetaView := ansi.Strip(m.renderLogsTab(114, 18))
	if !strings.Contains(wideMetaView, "match 1/2") {
		t.Fatalf("expected 'match 1/2' in wide Tab 5 meta:\n%s", wideMetaView)
	}
	// Narrow Tab 5 meta must show both match 1/2 and wrap indicator.
	narrowView := ansi.Strip(m.renderLogsTab(76, 18))
	if !strings.Contains(narrowView, "match 1/2") || !strings.Contains(narrowView, "wrap") {
		t.Fatalf("expected narrow Tab 5 meta to show 'match 1/2' and 'wrap':\n%s", narrowView)
	}

	// Pressing 'n' advances to match 2/2 and scrolls to reveal FINAL_BOTTOM_NEEDLE.
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = mod.(ReportModel)
	if m.logCurMatch != 1 {
		t.Fatalf("expected logCurMatch=1 after 'n', got %d", m.logCurMatch)
	}
	afterN := ansi.Strip(m.renderLogsTab(ShellWidth(m.width), m.bodyHeight()))
	if !strings.Contains(afterN, "match 2/2") || !strings.Contains(afterN, "FINAL_BOTTOM_NEEDLE") {
		t.Fatalf("expected 'n' to jump to wrapped match 2/2:\n%s", afterN)
	}

	// jumpToStepLogs clears stale query & recomputes logMatchIdx.
	m.jumpToStepLogs("brew-upgrade")
	if m.query != "" || len(m.logMatchIdx) != 0 || m.logCurMatch != 0 {
		t.Fatalf("jumpToStepLogs must clear stale query and matches, got query=%q matches=%v cur=%d", m.query, m.logMatchIdx, m.logCurMatch)
	}

	// Plural check: 1 line renders "1 line" (not "1 lines").
	oneRec := &state.RunRecord{
		Version: "6.4.0", Result: "ok",
		Steps: []state.StepRecord{{Index: 1, ID: "only", ShortName: "Only", Status: state.StatusOK, LogLines: []string{"solo"}}},
	}
	mOne := NewReportModel(oneRec, NewThemeWithIcons(ModeColor, IconNerd), 118, 26, ReportActions{})
	mOne.activeTab = tabLogs
	oneOut := ansi.Strip(mOne.renderLogsTab(76, 18))
	if !strings.Contains(oneOut, "1 line") || strings.Contains(oneOut, "1 lines") {
		t.Fatalf("expected singular '1 line' in Tab 5 meta:\n%s", oneOut)
	}
}

func TestPolishTab6Footer118ColsAndTab7DiffEscClickAndFooter(t *testing.T) {
	// 1. Tab 6 footer fits all 7 tested tokens at 118 cols in Color, Mono, and ASCII.
	apps := []state.UnmanagedApp{
		{Name: "AppCleaner", Path: "/Applications/AppCleaner.app", Version: "3.6", Latest: "3.7", Outdated: true, HomebrewCask: "appcleaner"},
	}
	for _, tc := range []struct {
		name  string
		theme Theme
	}{
		{"color", NewThemeWithIcons(ModeColor, IconNerd)},
		{"mono", NewThemeWithIcons(ModeMono, IconUnicode)},
		{"ascii", NewThemeWithIcons(ModeASCII, IconASCII)},
	} {
		rm := NewReportModel(makePolishNavRecord(), tc.theme, 122, 34, ReportActions{
			PreloadedApps:         apps,
			HasReleaseNotesTarget: func(state.ReleaseNoteRequest) bool { return true },
			FetchReleaseNotes: func(context.Context, state.ReleaseNoteRequest) state.ReleaseNoteResult {
				return state.ReleaseNoteResult{}
			},
		})
		rm.activeTab = tabApps
		for _, w := range []int{118, ShellWidth(118)} {
			foot := ansi.Strip(rm.renderBaseBottomBar(w))
			for _, tok := range []string{"approve", "select", "notes", "filter", "search", "reveal", "rescan"} {
				if !strings.Contains(foot, tok) {
					t.Errorf("[%s] Tab 6 footer at w=%d dropped %q: %s", tc.name, w, tok, foot)
				}
			}
			for _, ln := range strings.Split(foot, "\n") {
				if lw := lipgloss.Width(ln); lw > w {
					t.Errorf("[%s] Tab 6 footer line at w=%d overflowed (%d): %q", tc.name, w, lw, ln)
				}
			}
		}
	}

	// 2. Tab 7 Diff: Esc closes diff staying on Tab 7, click does NOT load Run #1, SnapshotMode footer adapts.
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	runs := []*state.RunRecord{
		{Version: "6.4.0", Start: now, Result: "ok", TotalChanges: 1},
		{Version: "6.4.0", Start: now.Add(-24 * time.Hour), Result: "ok", TotalChanges: 2},
		{Version: "6.4.0", Start: now.Add(-48 * time.Hour), Result: "ok", TotalChanges: 3}, // a second baseline
	}
	m := NewReportModel(runs[0], NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{
		LoadHistory: func() []*state.RunRecord { return runs },
		LoadSnapshotDiff: func() (state.SnapshotDiff, bool) {
			return state.SnapshotDiff{}, true
		},
	})
	m.histLoaded = true
	m.histRuns = runs
	m.activeTab = tabHistory
	m.histDiffMode = true

	// Diff mode changelog footer: shows baseline, snapshot, runs list, exit (not receipt).
	footDiff := ansi.Strip(m.renderBaseBottomBar(118))
	for _, want := range []string{"baseline", "snapshot", "runs list", "exit"} {
		if !strings.Contains(footDiff, want) {
			t.Errorf("Tab 7 diff footer missing %q: %s", want, footDiff)
		}
	}
	if strings.Contains(footDiff, "receipt") {
		t.Errorf("footer must unify '[q] receipt' -> '[q] exit', got: %s", footDiff)
	}

	// SnapshotMode footer: hides baseline '</>', switches [s] to 'changelog', keeps 'runs list'.
	m.histDiff.SnapshotMode = true
	footSnap := ansi.Strip(m.renderBaseBottomBar(118))
	if strings.Contains(footSnap, "baseline") || strings.Contains(footSnap, "</>") {
		t.Errorf("Tab 7 SnapshotMode footer must hide baseline '</>': %s", footSnap)
	}
	if !strings.Contains(footSnap, "changelog") || !strings.Contains(footSnap, "runs list") {
		t.Errorf("Tab 7 SnapshotMode footer must show 'changelog' and 'runs list': %s", footSnap)
	}

	// When LoadSnapshotDiff == nil (changelog mode), hide [s] snapshot while keeping 'runs list'.
	mNoSnap := NewReportModel(runs[0], NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{})
	mNoSnap.histLoaded = true
	mNoSnap.histRuns = runs
	mNoSnap.activeTab = tabHistory
	mNoSnap.histDiffMode = true
	footNoSnap := ansi.Strip(mNoSnap.renderBaseBottomBar(118))
	if strings.Contains(footNoSnap, "snapshot") || !strings.Contains(footNoSnap, "runs list") {
		t.Errorf("Tab 7 diff footer with nil LoadSnapshotDiff must hide 'snapshot' and keep 'runs list': %s", footNoSnap)
	}

	// Clicking inside Tab 7 Diff must NOT load Run #1 or switch to Tab 1.
	clickY := 4 + CardHeaderRows(m.theme) + 2
	mod, _ := m.Update(tea.MouseMsg{X: ShellMarginCols(m.width) + 8, Y: clickY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = mod.(ReportModel)
	if m.activeTab != tabHistory || !m.histDiffMode {
		t.Fatalf("clicking Tab 7 Diff must NOT load Run #1 or leave diff (tab=%v diff=%v)", m.activeTab, m.histDiffMode)
	}

	// Pressing Esc in Tab 7 Diff closes diff and stays on Tab 7!
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = mod.(ReportModel)
	if m.activeTab != tabHistory || m.histDiffMode {
		t.Fatalf("Esc in Tab 7 Diff must close diff and stay on Tab 7 (tab=%v diff=%v)", m.activeTab, m.histDiffMode)
	}
}

func TestPolishHelpOverlayWidthAndSubstrings(t *testing.T) {
	m := NewReportModel(makePolishNavRecord(), NewThemeWithIcons(ModeColor, IconNerd), 80, 24, ReportActions{})
	lines := m.helpOverlayLines()
	for i, ln := range lines {
		if w := lipgloss.Width(ln); w > 70 {
			t.Errorf("helpOverlayLines[%d] exceeds 70 cols (%d): %q", i, w, ansi.Strip(ln))
		}
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"Quick-fix (Unpin / Clear quarantine",
		"Tab 5 full run log",
		"Snapshot Drift",
		"providers",
		"Run macup again",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("helpOverlayLines missing required substring %q", want)
		}
	}
	ov := ansi.Strip(m.renderHelpOverlay(78, 16))
	if strings.Contains(ov, "?/Esc close") || strings.Contains(ov, "? or Esc close") {
		t.Errorf("Help card meta must not duplicate footer close hint:\n%s", ov)
	}
}
