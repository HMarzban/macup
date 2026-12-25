package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestParseBrewUnpinTargetsStrictClosingBacktick(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  []string
	}{
		{
			name:  "single_and_multi_tokens",
			lines: []string{"Error: You must `brew unpin ada-url node` as installing summarize requires upgrading them."},
			want:  []string{"ada-url", "node"},
		},
		{
			name:  "versioned_and_tap_tokens_deduped",
			lines: []string{"You must `brew unpin python@3.13 hmarzban/tap/macup python@3.13` to continue."},
			want:  []string{"python@3.13", "hmarzban/tap/macup"},
		},
		{
			name:  "rejects_truncated_missing_closing_backtick",
			lines: []string{"You must `brew unpin ada-url no..."},
			want:  nil,
		},
		{
			name:  "rejects_invalid_token_fail_closed",
			lines: []string{"You must `brew unpin ada-url ;rm -rf /` now"},
			want:  nil,
		},
		{
			name:  "rejects_leading_dash_flag",
			lines: []string{"You must `brew unpin --force node` now"},
			want:  nil,
		},
		{
			name:  "rejects_empty_backticks",
			lines: []string{"You must `brew unpin   ` now"},
			want:  nil,
		},
		{
			name: "ignores_truncated_summary_uses_full_log_line",
			lines: []string{
				"You must `brew unpin ada-url no...",
				"Error: You must `brew unpin ada-url node` before upgrading.",
			},
			want: []string{"ada-url", "node"},
		},
		{
			name:  "utf8_expanding_casefold_prefix_preserves_byte_offset",
			lines: []string{"İ Error: You must `brew unpin ada-url node` to continue."},
			want:  []string{"ada-url", "node"},
		},
		{
			name:  "repeated_utf8_expanding_casefold_prefix_no_panic",
			lines: []string{strings.Repeat("İ", 32) + " You must `brew unpin ada-url node`"},
			want:  []string{"ada-url", "node"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseBrewUnpinTargets(tc.lines)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseBrewUnpinTargets(%q) = %#v, want %#v", tc.lines, got, tc.want)
			}
		})
	}

	// Verify DigestRun extracts UnpinTargets from full st.LogLines (NOT 120-rune truncated st.Problems).
	rec := &state.RunRecord{
		Result: "failed",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusFail,
			Problems: []state.Problem{{
				Severity: state.StatusFail,
				Message:  "You must `brew unpin ada-url no...",
			}},
			LogLines: []string{
				"==> Upgrading 1 outdated package:",
				"Error: You must `brew unpin ada-url node` as installing summarize requires upgrading them.",
			},
		}},
	}
	dig := DigestRun(rec)
	if len(dig.AttentionItems) != 1 {
		t.Fatalf("expected 1 attention item, got %d", len(dig.AttentionItems))
	}
	if !reflect.DeepEqual(dig.AttentionItems[0].UnpinTargets, []string{"ada-url", "node"}) {
		t.Fatalf("expected UnpinTargets=[ada-url node] from st.LogLines, got %#v", dig.AttentionItems[0].UnpinTargets)
	}
}

func TestDigestRunLoadsUnpinTargetsForSavedRunFromLogPath(t *testing.T) {
	// Saved/historical RunRecord has LogLines: nil (json:"-") and truncated p.Message,
	// with full diagnostic present in rec.LogPath.
	logPath := filepath.Join(t.TempDir(), "saved-run.log")
	logContent := "[brew-upgrade] ==> Upgrading 1 outdated package:\n" +
		"[brew-upgrade] Error: You must `brew unpin ada-url node` as installing summarize requires upgrading them.\n"
	if err := os.WriteFile(logPath, []byte(logContent), 0o600); err != nil {
		t.Fatalf("write saved log: %v", err)
	}

	savedRec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "failed",
		LogPath: logPath,
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusFail,
			Problems: []state.Problem{{
				Severity: state.StatusFail,
				Message:  "You must `brew unpin ada-url no...",
			}},
		}},
	}
	rm := NewReportModel(savedRec, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{
		StartTask: noopStartTask,
	})
	rm.activeTab = tabAttention
	vis := rm.visibleAttentionItems()
	if len(vis) != 1 || !reflect.DeepEqual(vis[0].UnpinTargets, []string{"ada-url", "node"}) {
		t.Fatalf("expected saved run UnpinTargets=[ada-url node] via LogPath, got %+v", vis)
	}
	pri, ok := rm.planForAttentionItem(vis[0]).Primary()
	if !ok || pri.Key != "f" {
		t.Fatalf("expected [f] Unpin primary on saved run, got %+v (ok=%v)", pri, ok)
	}
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	got := mod.(ReportModel)
	if got.confirm.kind != confirmUnpin || !reflect.DeepEqual(got.confirm.unpinTargets, []string{"ada-url", "node"}) {
		t.Fatalf("expected [f] on saved run to open confirmUnpin, got kind=%v targets=%#v", got.confirm.kind, got.confirm.unpinTargets)
	}

	// Complete p.Message (with closing backtick) works even with LogLines: nil and empty LogPath.
	recFromMsg := &state.RunRecord{
		Result: "failed",
		Steps: []state.StepRecord{{
			ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusFail,
			Problems: []state.Problem{{Severity: state.StatusFail, Message: "You must `brew unpin ada-url` before upgrading."}},
		}},
	}
	if dig := DigestRun(recFromMsg); len(dig.AttentionItems) != 1 || !reflect.DeepEqual(dig.AttentionItems[0].UnpinTargets, []string{"ada-url"}) {
		t.Fatalf("expected complete p.Message unpin target, got %+v", dig.AttentionItems)
	}

	// Truncated p.Message without closing backtick and without LogPath must stay nil (fail closed).
	recTrunc := &state.RunRecord{
		Result: "failed",
		Steps: []state.StepRecord{{
			ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusFail,
			Problems: []state.Problem{{Severity: state.StatusFail, Message: "You must `brew unpin ada-url no..."}},
		}},
	}
	if dig := DigestRun(recTrunc); len(dig.AttentionItems) != 1 || len(dig.AttentionItems[0].UnpinTargets) != 0 {
		t.Fatalf("truncated p.Message without LogPath must not partially parse, got %+v", dig.AttentionItems)
	}
}

func TestTab3RecommendQuickFixUnpinQuarantineAndExternalBadges(t *testing.T) {
	ctx := AttentionPlanContext{
		CanRetry:     true,
		HasRollbacks: true,
		CanOpenNotes: true,
	}

	// 1. UnpinTargets makes [f] Unpin Primary ahead of [r] retry across all 5 sites.
	recUnpin := &state.RunRecord{
		Version: "6.4.0",
		Result:  "failed",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusFail,
			Problems: []state.Problem{{
				Severity: state.StatusFail,
				Message:  "You must `brew unpin ada-url no...",
			}},
			LogLines: []string{
				"Error: You must `brew unpin ada-url node` to continue upgrading.",
			},
		}},
	}
	rmUnpin := NewReportModel(recUnpin, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{
		StartTask: noopStartTask,
	})
	rmUnpin.activeTab = tabAttention
	it := rmUnpin.visibleAttentionItems()[0]
	plan := rmUnpin.planForAttentionItem(it)
	pri, ok := plan.Primary()
	if !ok || pri.Key != "f" {
		t.Fatalf("expected [f] Unpin to be Primary ahead of [r] retry, got %+v (ok=%v)", pri, ok)
	}
	wideUnpin := stripANSI(rmUnpin.renderAttentionTab(118, 28))
	narrowUnpin := stripANSI(rmUnpin.renderAttentionTab(78, 28))
	footUnpin := stripANSI(rmUnpin.renderBaseBottomBar(118))
	if !strings.Contains(wideUnpin, "Unpin ada-url, node") {
		t.Errorf("wide detail missing Unpin target label:\n%s", wideUnpin)
	}
	if !strings.Contains(narrowUnpin, "[f] unpin") || !strings.Contains(footUnpin, "unpin") {
		t.Errorf("narrow/footer missing [f] unpin:\nnarrow=%s\nfooter=%s", narrowUnpin, footUnpin)
	}
	mod, _ := rmUnpin.Update(tea.KeyMsg{Type: tea.KeyEnter})
	afterEnter := mod.(ReportModel)
	if afterEnter.confirm.kind != confirmUnpin || !reflect.DeepEqual(afterEnter.confirm.unpinTargets, []string{"ada-url", "node"}) {
		t.Fatalf("Enter on unpin-primary item should open confirmUnpin, got kind=%v targets=%#v", afterEnter.confirm.kind, afterEnter.confirm.unpinTargets)
	}
	if !reflect.DeepEqual(afterEnter.confirm.stepIDs, []string{"brew-upgrade"}) || afterEnter.confirm.cmdPreview != "brew unpin -- ada-url node" || afterEnter.confirm.authBadge != "No sudo" {
		t.Fatalf("unexpected confirmUnpin metadata: %+v", afterEnter.confirm)
	}
	// Verify pressing 'f' directly also opens confirmUnpin.
	modF, _ := rmUnpin.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if got := modF.(ReportModel); got.confirm.kind != confirmUnpin {
		t.Fatalf("expected 'f' to open confirmUnpin, got %v", got.confirm.kind)
	}

	// Verify live daemon-state quarantine hydrates AttentionItem.Quarantined even without TagQuarantined in rec!
	liveQuarRec := &state.RunRecord{
		Version: "6.4.0",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusWarn,
			DeferredCasks: []state.DeferredCask{{
				Cask:   "raycast",
				Kind:   "cask",
				Old:    "1.80.0",
				New:    "1.81.0",
				Cached: true,
				Reason: "running",
			}},
		}},
	}
	rmLiveQ := NewReportModel(liveQuarRec, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{
		PreloadedAutopilot: &AutopilotSnapshot{
			Quarantined: []state.QuarantineEntry{{
				Key:         state.RuleKey("cask", "raycast"),
				BadVersion:  "1.81.0",
				Quarantined: true,
			}},
		},
		StartTask: noopStartTask,
	})
	if len(rmLiveQ.digest.AttentionItems) != 1 || !rmLiveQ.digest.AttentionItems[0].Quarantined {
		t.Fatalf("expected live daemon-state quarantine to hydrate AttentionItem.Quarantined, got %+v", rmLiveQ.digest.AttentionItems)
	}
	if targets := rmLiveQ.collectCachedTargets(); len(targets) != 0 {
		t.Fatalf("expected hydrated quarantined cask to be skipped by [U], got %+v", targets)
	}

	// 2. Pinned vulnerable formula offers [f] Unpin (non-destructive).
	pinnedIt := AttentionItem{
		Kind:         AttnSecurity,
		PackageKind:  "formula",
		PackageName:  "openssl@3",
		RuleKey:      "formula:openssl@3",
		Pinned:       true,
		HasHighCVE:   true,
		SecurityCVEs: []string{"CVE-2026-0101"},
		StepID:       "brew-upgrade",
	}
	pinnedPlan := PlanAttentionActions(pinnedIt, ctx)
	if act, found := pinnedPlan.Find("f"); !found || act.DisabledMsg != "" || !strings.Contains(act.DetailLabel, "Unpin 'openssl@3'") {
		t.Fatalf("expected enabled [f] Unpin for pinned formula, got %+v (found=%v)", act, found)
	}

	// 3. Quarantined deferred item: [f] Clear quarantine is secondary alongside [u]; [U] skips quarantined;
	//    pressing [f] calls ClearQuarantine synchronously + shows toast; restricted quarantined hides [f].
	var clearedKey string
	recQuar := &state.RunRecord{
		Version: "6.4.0",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusWarn,
			DeferredCasks: []state.DeferredCask{
				{
					Cask:     "raycast",
					Kind:     "cask",
					AppName:  "Raycast",
					Old:      "1.80.0",
					New:      "1.81.0",
					Cached:   true,
					Reason:   "quarantined after failed verify",
					RiskTags: []state.RiskTag{state.TagQuarantined},
				},
				{
					Cask:     "mdm-app",
					Kind:     "cask",
					Old:      "1.0",
					New:      "2.0",
					Reason:   "managed",
					RiskTags: []state.RiskTag{state.TagQuarantined, state.TagMDMManaged},
				},
			},
		}},
	}
	rmQuar := NewReportModel(recQuar, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{
		StartTask: noopStartTask,
		ClearQuarantine: func(key string) error {
			clearedKey = key
			return nil
		},
	})
	rmQuar.activeTab = tabAttention
	if targets := rmQuar.collectCachedTargets(); len(targets) != 0 {
		t.Fatalf("[U] batch cached must skip quarantined items, got %+v", targets)
	}
	qItems := rmQuar.visibleAttentionItems()
	qPlan := rmQuar.planForAttentionItem(qItems[0])
	if priQ, ok := qPlan.Primary(); !ok || priQ.Key != "u" {
		t.Fatalf("expected [u] primary on quarantined cask, got %+v", priQ)
	}
	if fAct, ok := qPlan.Find("f"); !ok || fAct.DisabledMsg != "" || fAct.Primary || fAct.DetailLabel != "Clear quarantine" {
		t.Fatalf("expected secondary [f] Clear quarantine, got %+v (ok=%v)", fAct, ok)
	}
	// Restricted quarantined item must NOT offer [f].
	mdmPlan := rmQuar.planForAttentionItem(qItems[1])
	if fAct, ok := mdmPlan.Find("f"); ok && fAct.DisabledMsg == "" {
		t.Fatalf("restricted MDM quarantined item must NOT offer [f], got %+v", fAct)
	}
	// Detail pane renders UPDATE PLAN (Advice + Impact + Rollback).
	detailOut := stripANSI(rmQuar.renderAttentionTab(118, 28))
	for _, want := range []string{"UPDATE PLAN", "Review the failed version before retrying", "Impact:", "Rollback:"} {
		if !strings.Contains(detailOut, want) {
			t.Errorf("Tab 3 detail pane missing %q:\n%s", want, detailOut)
		}
	}
	// Pressing 'f' clears quarantine synchronously + shows toast.
	mod, _ = rmQuar.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	afterF := mod.(ReportModel)
	if clearedKey != "cask:raycast" {
		t.Fatalf("expected ClearQuarantine('cask:raycast'), got %q", clearedKey)
	}
	if !strings.Contains(afterF.toastText, "Cleared quarantine") {
		t.Fatalf("expected Clear quarantine toast, got %q", afterF.toastText)
	}

	// 4. Defensive ReleaseDate normalization + external OS ↗ indicator (Color vs ASCII).
	macIt := AttentionItem{
		Kind:                  AttnMacOS,
		Title:                 "macOS 15.4 KEV",
		PackageKind:           "macos",
		AdvisoryOnly:          true,
		AdvisoryURL:           "https://support.apple.com/en-us/123456",
		ReleaseDate:           "2026-12-21T00:00:00Z",
		CVECount:              12,
		ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
		HasKEV:                true,
		HasHighCVE:            true,
	}
	secOut := stripANSI(strings.Join(renderDetailSecuritySection(macIt, 60, 28, NewTheme(ModeColor)), "\n"))
	if !strings.Contains(secOut, "released 2026-12-21") || strings.Contains(secOut, "T00:00:00Z") {
		t.Fatalf("expected date-only ReleaseDate in security section, got:\n%s", secOut)
	}
	colorRec := &state.RunRecord{Steps: []state.StepRecord{{
		ID:        "macos-updates",
		ShortName: "macOS",
		Status:    state.StatusWarn,
		MacOSAdvisory: &state.MacOSSecurityAdvisory{
			LatestVersion:         "15.4",
			UniqueCVECount:        5,
			ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
			AdvisoryURL:           "https://support.apple.com/en-us/123456",
			ReleaseDate:           "2026-12-21T00:00:00Z",
		},
	}}}
	rmColor := NewReportModel(colorRec, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{})
	rmColor.activeTab = tabAttention
	wideColor := stripANSI(rmColor.renderAttentionTab(118, 28))
	if !strings.Contains(wideColor, "Open Apple security advisory ↗") {
		t.Errorf("expected explicit ↗ on external advisory label in Color mode:\n%s", wideColor)
	}
	rmASCII := NewReportModel(colorRec, NewThemeWithIcons(ModeASCII, IconASCII), 120, 34, ReportActions{})
	rmASCII.activeTab = tabAttention
	wideASCII := rmASCII.renderAttentionTab(118, 28)
	for i := 0; i < len(wideASCII); i++ {
		if wideASCII[i] > 0x7F {
			t.Fatalf("ModeASCII attention detail leaked non-ASCII byte 0x%x", wideASCII[i])
		}
	}
}

func TestTab5EJumpToBottomYCopyAnd4MiBCap(t *testing.T) {
	// 1. 4 MiB read cap in LoadStepLogsFromFile.
	dir := t.TempDir()
	bigLog := filepath.Join(dir, "big.log")
	line := "[brew-upgrade] " + strings.Repeat("x", 1000) + "\n"
	var b strings.Builder
	for i := 0; i < 4500; i++ { // ~4.57 MiB > 4 MiB cap
		b.WriteString(line)
	}
	if err := os.WriteFile(bigLog, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("write big log: %v", err)
	}
	all, byStep := LoadStepLogsFromFile(bigLog)
	if len(all) >= 4500 {
		t.Fatalf("expected LoadStepLogsFromFile to stop at 4 MiB cap, read %d lines", len(all))
	}
	if len(byStep["brew-upgrade"]) == 0 || !strings.Contains(all[len(all)-1], "4 MiB cap") {
		t.Fatalf("expected truncation notice at end of capped log, last=%q", all[len(all)-1])
	}

	// 2. Global 'e' jumps directly to Tab 5 (All steps) scrolled to bottom with ZERO tea.Exec!
	logLines := make([]string, 60)
	for i := range logLines {
		logLines[i] = fmt.Sprintf("step line %02d", i)
	}
	rec := &state.RunRecord{
		Version: "6.4.0",
		LogPath: bigLog,
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusOK,
			LogLines:  logLines,
		}},
	}
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 118, 30, ReportActions{})
	rm.activeTab = tabOverview
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	rm = mod.(ReportModel)
	if cmd != nil {
		t.Fatalf("expected 'e' to jump in-TUI with zero tea.Exec cmd, got non-nil cmd")
	}
	if rm.activeTab != tabLogs || rm.logStepIdx != 0 || rm.logScroll == 0 {
		t.Fatalf("expected Tab 5 All steps scrolled to bottom, got tab=%v stepIdx=%d scroll=%d", rm.activeTab, rm.logStepIdx, rm.logScroll)
	}

	// Tab 5 footer shows 'full log' (NOT 'pager') and 'copy'.
	foot := stripANSI(rm.renderBaseBottomBar(118))
	if !strings.Contains(foot, "full log") || strings.Contains(foot, "pager") || !strings.Contains(foot, "copy") {
		t.Fatalf("unexpected Tab 5 footer: %q", foot)
	}

	// Pressing 'y' on Tab 5 returns a clipboard copy cmd.
	_, yCmd := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if yCmd == nil {
		t.Fatal("expected 'y' on Tab 5 to return clipboard copy tea.Cmd")
	}

	// Palette 'open-pager' still dispatches external $PAGER.
	_, pagerCmd := rm.executePaletteCmd("open-pager")
	if pagerCmd == nil {
		t.Fatal("expected palette 'open-pager' to return tea.Cmd")
	}
}

func TestTab6FooterPriorityAt118ColsAndInspectorStrip(t *testing.T) {
	apps := []state.UnmanagedApp{
		{
			Name:         "AppCleaner",
			Path:         "/Applications/AppCleaner.app",
			Version:      "3.6.8",
			Latest:       "3.7.0",
			Outdated:     true,
			HomebrewCask: "appcleaner",
		},
	}
	rec := &state.RunRecord{Version: "6.4.0", Result: "ok"}
	actions := ReportActions{
		PreloadedApps:         apps,
		HasReleaseNotesTarget: func(state.ReleaseNoteRequest) bool { return true },
		FetchReleaseNotes: func(context.Context, state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return state.ReleaseNoteResult{}
		},
	}
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 122, 34, actions)
	rm.activeTab = tabApps
	rm.appsCursor = 0

	foot := stripANSI(rm.renderBaseBottomBar(118))
	for _, want := range []string{"approve", "select", "notes", "filter", "search", "reveal", "rescan"} {
		if !strings.Contains(foot, want) {
			t.Errorf("Tab 6 footer at 118 cols dropped %q: %s", want, foot)
		}
	}

	// Simplified multi-select footer when selN > 0.
	rm.appsSelected["appcleaner"] = true
	footSel := stripANSI(rm.renderBaseBottomBar(118))
	for _, want := range []string{"approve 1", "toggle", "clear"} {
		if !strings.Contains(footSel, want) {
			t.Errorf("Tab 6 multi-select footer missing %q: %s", want, footSel)
		}
	}
	if strings.Contains(footSel, "snooze") || strings.Contains(footSel, "rescan") {
		t.Errorf("Tab 6 multi-select footer should stay simplified, got: %s", footSel)
	}

	// Inspector strip shows ↗ Finder in Color and -> Finder in ASCII.
	delete(rm.appsSelected, "appcleaner")
	colorView := stripANSI(rm.renderAppsTab(118, 24))
	if !strings.Contains(colorView, "[o] ↗ Finder") || !strings.Contains(colorView, "[n] notes") {
		t.Errorf("Tab 6 color inspector strip missing ↗ Finder / notes:\n%s", colorView)
	}
	rmASCII := NewReportModel(rec, NewThemeWithIcons(ModeASCII, IconASCII), 122, 34, actions)
	rmASCII.activeTab = tabApps
	asciiView := rmASCII.renderAppsTab(118, 24)
	if !strings.Contains(asciiView, "[o] -> Finder") {
		t.Errorf("Tab 6 ASCII inspector strip missing -> Finder:\n%s", asciiView)
	}
	for i := 0; i < len(asciiView); i++ {
		if asciiView[i] > 0x7F {
			t.Fatalf("Tab 6 ASCII view leaked non-ASCII byte 0x%x", asciiView[i])
		}
	}
}

func TestTab7UpgradedDiffSteppingAndSnapshotToggle(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	runs := make([]*state.RunRecord, 5)
	for i := range runs {
		runs[i] = &state.RunRecord{
			Version:      "6.4.0",
			Start:        now.Add(-time.Duration(i*24) * time.Hour),
			DurationSec:  15,
			Result:       "ok",
			TotalChanges: 2,
			Steps: []state.StepRecord{{
				ID:        "brew-upgrade",
				ShortName: "Homebrew",
				Status:    state.StatusOK,
				Changes: []state.Change{
					{Group: "Formulae", Name: fmt.Sprintf("tool-%d", i), Display: fmt.Sprintf("tool-%d 1.0 -> 1.1", i)},
					{Group: "Casks", Name: fmt.Sprintf("app-%d", i), Display: fmt.Sprintf("app-%d 2.0 -> 2.1", i)},
				},
			}},
		}
	}

	snapDiff := state.SnapshotDiff{
		OlderAt:      now.Add(-48 * time.Hour),
		NewerAt:      now,
		TotalAdded:   1,
		TotalRemoved: 1,
		TotalChanged: 1,
		Sections: []state.SnapshotSectionDiff{{
			Category: "Homebrew formulae",
			Added:    []string{"ripgrep 14.1.0"},
			Removed:  []string{"ag 2.2.0"},
			Changed:  []string{"git 2.46.0 -> 2.47.0"},
		}},
	}
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	var dv HistoryDiffView
	dv.Reset(runs, 0)
	if dv.BaselineIdx != 5 {
		t.Fatalf("expected initial BaselineIdx=5 for 5 runs, got %d", dv.BaselineIdx)
	}
	// Step baseline narrower (<) and wider (>).
	dv.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'<'}}, runs, 110, 22, theme, nil)
	if dv.BaselineIdx != 4 {
		t.Fatalf("expected '<' to step BaselineIdx to 4, got %d", dv.BaselineIdx)
	}
	dv.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'>'}}, runs, 110, 22, theme, nil)
	if dv.BaselineIdx != 5 {
		t.Fatalf("expected '>' to step BaselineIdx back to 5, got %d", dv.BaselineIdx)
	}
	runView := stripANSI(dv.Render(runs, 110, 22, theme))
	if !strings.Contains(runView, "macup diff") || !strings.Contains(runView, "Runs #1..#5") || !strings.Contains(runView, "tool-0 1.0") {
		t.Fatalf("expected full-height Run Diff view:\n%s", runView)
	}
	if gotLines := strings.Count(runView, "\n") + 1; gotLines != 22 {
		t.Fatalf("expected full-height diff card (22 lines), got %d", gotLines)
	}

	// Toggle [s] to Machine Snapshot Drift via async tea.Cmd.
	loadCalls := 0
	loadFn := func() (state.SnapshotDiff, bool) {
		loadCalls++
		return snapDiff, true
	}
	closed, cmd := dv.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}}, runs, 110, 22, theme, loadFn)
	if closed || !dv.SnapshotMode || cmd == nil {
		t.Fatalf("expected 's' to enter SnapshotMode and return async cmd (closed=%v snap=%v cmdNil=%v)", closed, dv.SnapshotMode, cmd == nil)
	}
	loadingView := stripANSI(dv.Render(runs, 110, 22, theme))
	if !strings.Contains(loadingView, "Machine Snapshot Drift") || !strings.Contains(loadingView, "Comparing latest two") {
		t.Fatalf("expected Snapshot Drift loading state:\n%s", loadingView)
	}
	msg := cmd()
	loaded, ok := msg.(SnapshotDiffLoadedMsg)
	if !ok || loadCalls != 1 {
		t.Fatalf("expected SnapshotDiffLoadedMsg from async cmd (loadCalls=%d), got %T", loadCalls, msg)
	}
	dv.ApplySnapshotLoaded(loaded)
	snapView := stripANSI(dv.Render(runs, 110, 22, theme))
	for _, want := range []string{"+1 added", "-1 removed", "~1 changed", "+ ripgrep 14.1.0", "- ag 2.2.0", "~ git 2.46.0"} {
		if !strings.Contains(snapView, want) {
			t.Errorf("Snapshot Drift view missing %q:\n%s", want, snapView)
		}
	}

	// ReportModel Tab 7 integration: d opens full-height diff, </> steps BaselineIdx, s -> SnapshotDiffLoadedMsg renders Snapshot Drift.
	rm := NewReportModel(runs[0], theme, 118, 30, ReportActions{LoadSnapshotDiff: loadFn})
	rm.activeTab = tabHistory
	rm.histLoaded = true
	rm.histRuns = runs
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	rm = mod.(ReportModel)
	if !rm.histDiffMode || rm.histDiff.BaselineIdx != 5 {
		t.Fatalf("expected 'd' to initialize histDiff.BaselineIdx=5, got diffMode=%v base=%d", rm.histDiffMode, rm.histDiff.BaselineIdx)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'<'}})
	rm = mod.(ReportModel)
	if rm.histDiff.BaselineIdx != 4 {
		t.Fatalf("expected '<' on ReportModel diff to step BaselineIdx to 4, got %d", rm.histDiff.BaselineIdx)
	}
	mod, sCmd := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	rm = mod.(ReportModel)
	if sCmd == nil || !rm.histDiff.SnapshotMode {
		t.Fatalf("expected 's' on ReportModel Tab 7 diff to toggle SnapshotMode and return async cmd (snap=%v cmdNil=%v)", rm.histDiff.SnapshotMode, sCmd == nil)
	}
	mod, _ = rm.Update(sCmd())
	rm = mod.(ReportModel)
	liveSnapView := stripANSI(rm.View())
	if !strings.Contains(liveSnapView, "Machine Snapshot Drift") || !strings.Contains(liveSnapView, "+ ripgrep 14.1.0") {
		t.Fatalf("expected ReportModel Tab 7 View() to render Snapshot Drift after SnapshotDiffLoadedMsg:\n%s", liveSnapView)
	}
}

func TestPaletteGroupedSectionsAndProvidersOverlay(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{Version: "6.4.0", Result: "ok"}
	rows := []ProviderRow{
		{ID: "brew-upgrade", Name: "Homebrew Formulae & Casks", ShortName: "Homebrew", Lane: state.LaneBrew, Autonomy: engine.AutonomySafe, Active: true},
		{ID: "cargo-install", Name: "Cargo Crates", ShortName: "Cargo", Lane: state.LaneToolchains, Autonomy: engine.AutonomyIdleOnly, Active: false},
		{ID: "macports", Name: "MacPorts", ShortName: "MacPorts", Lane: state.LaneSystem, Autonomy: engine.AutonomyInteractiveOnly, Disabled: true, DisabledReason: "disabled in config.toml"},
	}

	rm := NewReportModel(rec, theme, 120, 40, ReportActions{
		CanRelaunch:   true,
		LoadProviders: func() []ProviderRow { return rows },
	})
	rm.setOverlay(overlayPalette)
	palOut := stripANSI(rm.renderPaletteOverlay(116, 32))
	for _, sec := range []string{"TABS 1–7", "CONTROL PLANES", "UTILITIES"} {
		if !strings.Contains(palOut, sec) {
			t.Errorf("unfiltered palette missing grouped section %q:\n%s", sec, palOut)
		}
	}
	if !strings.Contains(palOut, "Providers Directory") {
		t.Errorf("palette missing read-only Providers Directory entry:\n%s", palOut)
	}
	provMod, provCmd := rm.executePaletteCmd("providers")
	rmProv := provMod.(ReportModel)
	if rmProv.overlay != overlayProviders || provCmd == nil {
		t.Fatalf("expected palette 'providers' to open overlayProviders and return async LoadProvidersCmd (ov=%v cmdNil=%v)", rmProv.overlay, provCmd == nil)
	}
	provMsg := provCmd()
	if loaded, ok := provMsg.(ProvidersLoadedMsg); !ok || len(loaded.Rows) != 3 {
		t.Fatalf("expected ProvidersLoadedMsg with 3 rows, got %#v", loaded)
	}
	modAfterProv, _ := rmProv.Update(provMsg)
	rmProv = modAfterProv.(ReportModel)
	provView := stripANSI(rmProv.View())
	if !strings.Contains(provView, "Providers Directory") || !strings.Contains(provView, "Homebrew Formulae") {
		t.Fatalf("expected overlayProviders in ReportModel View():\n%s", provView)
	}
	modAfterEsc, _ := rmProv.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if got := modAfterEsc.(ReportModel); got.overlay != overlayNone {
		t.Fatalf("expected Esc to close overlayProviders, got %v", got.overlay)
	}

	// Self-contained ProvidersOverlay widget tests (Color & ASCII, f filter, / search, Esc/q close).
	ov := NewProvidersOverlay(nil, true, theme)
	if !strings.Contains(stripANSI(ov.Render(110, 26, theme)), "Loading providers") {
		t.Fatal("expected loading state before SetRows")
	}
	ov.SetRows(rows)
	a, d, dis := ov.Counts()
	if a != 1 || d != 1 || dis != 1 {
		t.Fatalf("unexpected provider counts active=%d dormant=%d disabled=%d", a, d, dis)
	}
	// Cycle f: all -> active -> dormant -> disabled -> all.
	wantFilters := []struct {
		lbl string
		id  string
	}{
		{"active", "brew-upgrade"},
		{"dormant", "cargo-install"},
		{"disabled", "macports"},
		{"all", "brew-upgrade"},
	}
	for _, wf := range wantFilters {
		ov.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
		if ov.FilterLabel() != wf.lbl {
			t.Fatalf("expected filter %q, got %q", wf.lbl, ov.FilterLabel())
		}
		got := ov.FilteredRows()
		if len(got) == 0 || got[0].ID != wf.id {
			t.Fatalf("filter %q returned %+v, want first ID %q", wf.lbl, got, wf.id)
		}
	}

	// Live / search filters rows; first Esc clears query, second Esc closes overlay.
	ov.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	for _, r := range "macports" {
		ov.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	ov.HandleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if got := ov.FilteredRows(); len(got) != 1 || got[0].ID != "macports" {
		t.Fatalf("expected search 'macports' to match 1 row, got %+v", got)
	}
	outColor := stripANSI(ov.Render(110, 26, theme))
	if !strings.Contains(outColor, "disabled in config.toml") || !strings.Contains(outColor, "MacPorts") {
		t.Errorf("ProvidersOverlay render missing disabled reason / row:\n%s", outColor)
	}
	if closed := ov.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}); closed || ov.Query() != "" {
		t.Fatalf("first Esc should clear search query without closing (closed=%v query=%q)", closed, ov.Query())
	}
	if closed := ov.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}); !closed {
		t.Fatal("second Esc should close ProvidersOverlay")
	}

	// ASCII purity for ProvidersOverlay + synced helpOverlayLines.
	asciiTheme := NewThemeWithIcons(ModeASCII, IconASCII)
	asciiProv := ov.Render(100, 24, asciiTheme)
	for i := 0; i < len(asciiProv); i++ {
		if asciiProv[i] > 0x7F {
			t.Fatalf("ProvidersOverlay ASCII leaked byte 0x%x", asciiProv[i])
		}
	}
	helpTxt := strings.Join(rm.helpOverlayLines(), "\n")
	for _, want := range []string{"Quick-fix (Unpin / Clear quarantine", "Tab 5 full run log", "Snapshot Drift", "providers"} {
		if !strings.Contains(helpTxt, want) {
			t.Errorf("helpOverlayLines missing synced guidance %q", want)
		}
	}
}
