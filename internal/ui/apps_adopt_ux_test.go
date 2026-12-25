package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestDetectRunningAppsCallbackAndNormalizeKey(t *testing.T) {
	// normalizeAppKey strips whitespace, casing, and trailing ".app".
	for _, tc := range []struct{ in, want string }{
		{"Slack", "slack"},
		{"  Visual Studio Code.app ", "visual studio code"},
		{"Safari.APP", "safari"},
		{"   ", ""},
	} {
		if got := normalizeAppKey(tc.in); got != tc.want {
			t.Errorf("normalizeAppKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 1) NewReportModel with DetectRunningApps == nil stays safe and never forks /bin/ps.
	apps := []state.UnmanagedApp{
		{Name: "Slack", Path: "/Applications/Slack.app", HomebrewCask: "slack", Outdated: true},
	}
	rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
	rmNil := NewReportModel(rec, NewTheme(ModeColor), 116, 34, ReportActions{PreloadedApps: apps})
	if len(rmNil.appsRunning) != 0 {
		t.Fatalf("expected empty appsRunning when DetectRunningApps is nil, got %v", rmNil.appsRunning)
	}

	// 2) NewReportModel and ensureAppsLoadedCmd (R rescan) both use ReportActions.DetectRunningApps.
	calls := 0
	rm := NewReportModel(rec, NewTheme(ModeColor), 116, 34, ReportActions{
		PreloadedApps: apps,
		ScanApps:      func(force bool) []state.UnmanagedApp { return apps },
		DetectRunningApps: func() map[string]bool {
			calls++
			return map[string]bool{"slack": true}
		},
	})
	if calls != 1 || !rm.isAppOpen("Slack.app") {
		t.Fatalf("expected NewReportModel to call DetectRunningApps once and detect Slack; calls=%d running=%v", calls, rm.appsRunning)
	}
	cmd := rm.ensureAppsLoadedCmd(true)
	if cmd == nil {
		t.Fatal("expected rescan tea.Cmd")
	}
	msg := cmd()
	loaded, ok := msg.(appsLoadedMsg)
	if !ok || calls != 2 || !loaded.running["slack"] {
		t.Fatalf("expected rescan to invoke DetectRunningApps (calls=%d) and return running map, got %#v", calls, msg)
	}

	// 3) Tab 3 Attention [a] invokes DetectRunningApps lazily when appsRunning is empty.
	attnRec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "warnings",
		Steps: []state.StepRecord{{
			ID: "apps-audit", Status: state.StatusWarn,
			SparkleUpdates: []state.SparkleUpdate{{AppName: "Slack", Current: "1.0", Latest: "2.0", HomebrewCask: "slack"}},
		}},
	}
	tab3Calls := 0
	rmTab3 := NewReportModel(attnRec, NewTheme(ModeColor), 116, 34, ReportActions{
		DetectRunningApps: func() map[string]bool {
			tab3Calls++
			return map[string]bool{"slack": true}
		},
	})
	rmTab3.activeTab = tabAttention
	nm, _ := rmTab3.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	rmTab3 = nm.(ReportModel)
	if tab3Calls != 1 || !rmTab3.confirm.adoptPrimary.quitOpen {
		t.Fatalf("expected Tab 3 [a] to call DetectRunningApps lazily and set quitOpen=true; calls=%d confirm=%+v", tab3Calls, rmTab3.confirm)
	}
}

func TestSingleAdoptConfirmBarMatrixAndNarrowWidths(t *testing.T) {
	type call struct {
		app, cask, path string
		force, quitOpen bool
	}
	cases := []struct {
		name     string
		target   AdoptTarget
		running  map[string]bool
		wantLead string
		wantKeys []string
		yForce   bool
		yQuit    bool
		allowU   bool
		uForce   bool
		uQuit    bool
		allowF   bool
		fForce   bool
		fQuit    bool
	}{
		{
			name:     "outdated_closed",
			target:   AdoptTarget{AppName: "Visual Studio Code Insiders", Cask: "visual-studio-code-insiders", Path: "/Applications/Visual Studio Code Insiders.app", Outdated: true},
			running:  map[string]bool{},
			wantLead: "Update & adopt ",
			wantKeys: []string{"[y] update", "[n/Esc]"},
			yForce:   true, yQuit: false,
		},
		{
			name:     "outdated_open",
			target:   AdoptTarget{AppName: "Visual Studio Code Insiders", Cask: "visual-studio-code-insiders", Path: "/Applications/Visual Studio Code Insiders.app", Outdated: true},
			running:  map[string]bool{"visual studio code insiders": true},
			wantLead: "Quit & update ",
			wantKeys: []string{"[y] quit & reopen", "[n/Esc]"},
			yForce:   true, yQuit: true,
		},
		{
			name:     "current_closed",
			target:   AdoptTarget{AppName: "Visual Studio Code Insiders", Cask: "visual-studio-code-insiders", Path: "/Applications/Visual Studio Code Insiders.app", Outdated: false},
			running:  map[string]bool{},
			wantLead: "Adopt ",
			wantKeys: []string{"[y] link", "[f] reinstall", "[n/Esc]"},
			yForce:   false, yQuit: false,
			allowF: true, fForce: true, fQuit: false,
		},
		{
			name:     "current_open",
			target:   AdoptTarget{AppName: "Visual Studio Code Insiders", Cask: "visual-studio-code-insiders", Path: "/Applications/Visual Studio Code Insiders.app", Outdated: false},
			running:  map[string]bool{"visual studio code insiders": true},
			wantLead: "Adopt ",
			wantKeys: []string{"[y] link safely", "[u] quit+reinstall", "[n/Esc]"},
			yForce:   false, yQuit: false,
			allowU: true, uForce: true, uQuit: true,
		},
	}

	modes := []struct {
		label string
		theme Theme
		ascii bool
	}{
		{"color", NewThemeWithIcons(ModeColor, IconNerd), false},
		{"ascii", NewTheme(ModeASCII), true},
	}
	widths := []int{76, 92, 120}

	for _, tc := range cases {
		for _, md := range modes {
			for _, w := range widths {
				var got []call
				rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
				rm := NewReportModel(rec, md.theme, w, 34, ReportActions{
					StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
						if len(req.Targets) == 1 {
							t0 := req.Targets[0]
							got = append(got, call{t0.AppName, t0.Cask, t0.Path, req.Force, req.QuitOpen})
						}
						return noopStartTask(ctx, req)
					},
				})
				rm.appsRunning = tc.running
				cs := rm.buildSingleAdoptConfirm(tc.target)
				rm.confirm = cs

				if !strings.HasPrefix(cs.prompt, tc.wantLead) {
					t.Fatalf("%s/%s/w=%d: prompt %q missing lead %q", tc.name, md.label, w, cs.prompt, tc.wantLead)
				}
				if lipgloss.Width(cs.prompt) > ShellWidth(w) {
					t.Fatalf("%s/%s/w=%d: prompt width %d exceeds ShellWidth(%d)=%d: %q",
						tc.name, md.label, w, lipgloss.Width(cs.prompt), w, ShellWidth(w), cs.prompt)
				}
				foot := stripANSI(rm.renderBottomBar(ShellWidth(w)))
				for _, keyHint := range tc.wantKeys {
					if !strings.Contains(foot, keyHint) {
						t.Fatalf("%s/%s/w=%d: rendered footer clipped key hint %q:\n%s", tc.name, md.label, w, keyHint, foot)
					}
				}
				if md.ascii {
					assertPureASCII(t, tc.name+" footer", rm.renderBottomBar(ShellWidth(w)))
				}

				// Test [a] link-only is REMOVED on confirmAdopt (never triggers).
				got = nil
				m1, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
				if len(got) != 0 || m1.(ReportModel).confirm.kind != confirmAdopt {
					t.Fatalf("%s: expected [a] to be ignored on confirmAdopt, calls=%v", tc.name, got)
				}

				// Test [y] dispatch
				got = nil
				mY, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
				if len(got) != 1 || got[0].force != tc.yForce || got[0].quitOpen != tc.yQuit || got[0].path != tc.target.Path {
					t.Fatalf("%s: [y] dispatched %+v, want force=%v quitOpen=%v path=%q", tc.name, got, tc.yForce, tc.yQuit, tc.target.Path)
				}
				if mY.(ReportModel).confirm.kind != confirmNone {
					t.Fatalf("%s: [y] should clear confirm state", tc.name)
				}

				// Test [u] dispatch or no-op
				got = nil
				mU, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
				if tc.allowU {
					if len(got) != 1 || got[0].force != tc.uForce || got[0].quitOpen != tc.uQuit {
						t.Fatalf("%s: [u] dispatched %+v, want force=%v quitOpen=%v", tc.name, got, tc.uForce, tc.uQuit)
					}
				} else if len(got) != 0 || mU.(ReportModel).confirm.kind != confirmAdopt {
					t.Fatalf("%s: [u] should be ignored when disallowed, calls=%v", tc.name, got)
				}

				// Test [f] dispatch or no-op
				got = nil
				mF, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
				if tc.allowF {
					if len(got) != 1 || got[0].force != tc.fForce || got[0].quitOpen != tc.fQuit {
						t.Fatalf("%s: [f] dispatched %+v, want force=%v quitOpen=%v", tc.name, got, tc.fForce, tc.fQuit)
					}
				} else if len(got) != 0 || mF.(ReportModel).confirm.kind != confirmAdopt {
					t.Fatalf("%s: [f] should be ignored when disallowed, calls=%v", tc.name, got)
				}

				// Test [Esc] cancels without dispatching
				got = nil
				mEsc, _ := rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
				if len(got) != 0 || mEsc.(ReportModel).confirm.kind != confirmNone {
					t.Fatalf("%s: [Esc] should cancel without dispatch", tc.name)
				}
			}
		}
	}
}

func TestBatchAdoptConfirmBarMatrixAndDispatch(t *testing.T) {
	type batchCall struct {
		count    int
		forceAll bool
		quitOpen bool
	}
	mkApp := func(name, cask string, outdated bool) state.UnmanagedApp {
		return state.UnmanagedApp{Name: name, Path: "/Applications/" + name + ".app", Version: "1.0", HomebrewCask: cask, Outdated: outdated}
	}
	cases := []struct {
		name       string
		apps       []state.UnmanagedApp
		running    map[string]bool
		wantPrompt string
		yForceAll  bool
		yQuitOpen  bool
		allowU     bool
		uForceAll  bool
		allowF     bool
	}{
		{
			name:       "all_need_quit",
			apps:       []state.UnmanagedApp{mkApp("Slack", "slack", true), mkApp("Arc", "arc", true)},
			running:    map[string]bool{"slack": true, "arc": true},
			wantPrompt: "Quit & update 2 open apps?  [y] quit & reopen  [n/Esc]",
			yForceAll:  false, yQuitOpen: true,
		},
		{
			name:       "mixed_open_and_ready",
			apps:       []state.UnmanagedApp{mkApp("Slack", "slack", true), mkApp("Arc", "arc", true), mkApp("Blender", "blender", false)},
			running:    map[string]bool{"slack": true},
			wantPrompt: "Approve 3 apps (1 open)?  [y] 2 ready  [u] quit+update all  [n/Esc]",
			yForceAll:  false, yQuitOpen: false,
			allowU: true, uForceAll: false,
		},
		{
			name:       "all_outdated_closed",
			apps:       []state.UnmanagedApp{mkApp("Slack", "slack", true), mkApp("Arc", "arc", true)},
			running:    map[string]bool{},
			wantPrompt: "Update & adopt 2 apps?  [y] update all  [n/Esc]",
			yForceAll:  false, yQuitOpen: false,
		},
		{
			name:       "mixed_current_outdated_closed",
			apps:       []state.UnmanagedApp{mkApp("Slack", "slack", true), mkApp("Blender", "blender", false)},
			running:    map[string]bool{},
			wantPrompt: "Approve 2 apps (1 outdated)?  [y] smart  [f] reinstall all  [n/Esc]",
			yForceAll:  false, yQuitOpen: false,
			allowF: true,
		},
		{
			name:       "mixed_current_outdated_current_open",
			apps:       []state.UnmanagedApp{mkApp("Slack", "slack", true), mkApp("Blender", "blender", false)},
			running:    map[string]bool{"blender": true},
			wantPrompt: "Approve 2 apps (1 outdated)?  [y] smart  [u] quit+reinstall all  [n/Esc]",
			yForceAll:  false, yQuitOpen: false,
			allowU: true, uForceAll: true,
		},
		{
			name:       "all_current_closed",
			apps:       []state.UnmanagedApp{mkApp("Arc", "arc", false), mkApp("Blender", "blender", false)},
			running:    map[string]bool{},
			wantPrompt: "Adopt 2 apps?  [y] link all  [f] reinstall  [n/Esc]",
			yForceAll:  false, yQuitOpen: false,
			allowF: true,
		},
		{
			name:       "all_current_some_open",
			apps:       []state.UnmanagedApp{mkApp("Arc", "arc", false), mkApp("Blender", "blender", false)},
			running:    map[string]bool{"arc": true},
			wantPrompt: "Adopt 2 apps (1 open)?  [y] link safely  [u] quit+reinstall  [n/Esc]",
			yForceAll:  false, yQuitOpen: false,
			allowU: true, uForceAll: true,
		},
	}

	for _, tc := range cases {
		for _, w := range []int{76, 92, 120} {
			for _, mode := range []RenderMode{ModeColor, ModeASCII} {
				var calls []batchCall
				rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
				rm := NewReportModel(rec, NewTheme(mode), w, 34, ReportActions{
					PreloadedApps: tc.apps,
					StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
						calls = append(calls, batchCall{len(req.Targets), req.Force, req.QuitOpen})
						return noopStartTask(ctx, req)
					},
				})
				rm.activeTab = tabApps
				rm.appsRunning = tc.running
				for _, a := range tc.apps {
					rm.appsSelected[a.HomebrewCask] = true
				}
				rm, _ = rm.buildAppsApproveConfirm(rm.filteredApps())
				if rm.confirm.kind != confirmBatchAdopt {
					t.Fatalf("%s: expected confirmBatchAdopt, got %d", tc.name, rm.confirm.kind)
				}
				if rm.confirm.prompt != tc.wantPrompt {
					t.Fatalf("%s/w=%d: got prompt %q, want %q", tc.name, w, rm.confirm.prompt, tc.wantPrompt)
				}
				if lipgloss.Width(rm.confirm.prompt) > ShellWidth(w) {
					t.Fatalf("%s/w=%d: prompt width %d > ShellWidth %d", tc.name, w, lipgloss.Width(rm.confirm.prompt), ShellWidth(w))
				}
				foot := rm.renderBottomBar(ShellWidth(w))
				if mode == ModeASCII {
					assertPureASCII(t, tc.name+" batch footer", foot)
				}
				if !strings.Contains(stripANSI(foot), "[n/Esc]") {
					t.Fatalf("%s/w=%d: [n/Esc] clipped in footer: %q", tc.name, w, stripANSI(foot))
				}

				// [y]
				calls = nil
				_, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
				if len(calls) != 1 || calls[0].count != len(tc.apps) || calls[0].forceAll != tc.yForceAll || calls[0].quitOpen != tc.yQuitOpen {
					t.Fatalf("%s: [y] calls=%+v, want forceAll=%v quitOpen=%v", tc.name, calls, tc.yForceAll, tc.yQuitOpen)
				}
				// [u]
				calls = nil
				mU, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
				if tc.allowU {
					if len(calls) != 1 || calls[0].forceAll != tc.uForceAll || !calls[0].quitOpen {
						t.Fatalf("%s: [u] calls=%+v, want forceAll=%v quitOpen=true", tc.name, calls, tc.uForceAll)
					}
				} else if len(calls) != 0 || mU.(ReportModel).confirm.kind != confirmBatchAdopt {
					t.Fatalf("%s: [u] should be ignored when disallowed", tc.name)
				}
				// [f]
				calls = nil
				mF, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
				if tc.allowF {
					if len(calls) != 1 || !calls[0].forceAll || calls[0].quitOpen {
						t.Fatalf("%s: [f] calls=%+v, want forceAll=true quitOpen=false", tc.name, calls)
					}
				} else if len(calls) != 0 || mF.(ReportModel).confirm.kind != confirmBatchAdopt {
					t.Fatalf("%s: [f] should be ignored when disallowed", tc.name)
				}
			}
		}
	}
}

func TestBatchAdoptOutcomesZeroApprovedFollowUpAndVisuals(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "Slack", Path: "/Applications/Slack.app", Version: "4.38", Latest: "4.40", Outdated: true, HomebrewCask: "slack"},
		{Name: "Arc", Path: "/Applications/Arc.app", Version: "1.50", Latest: "1.55", Outdated: true, HomebrewCask: "arc"},
		{Name: "Muse", Path: "/Applications/Muse.app", Version: "8.0", Latest: "14.1", Outdated: true, HomebrewCask: "muse"},
	}
	rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{PreloadedApps: apps})
	rm.activeTab = tabApps
	rm.appsRunning = map[string]bool{}
	rm.appsSelected["slack"] = true
	rm.appsSelected["arc"] = true
	rm.appsSelected["muse"] = true

	// Deliver 0 adopted: 2 skipped_open + 1 disabled, with fresh RunningApps snapshot!
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		BatchAdopt: &BatchAdoptExecResult{
			Outcomes: []AdoptOutcome{
				{Cask: "slack", AppName: "Slack", Status: AdoptStatusSkippedOpen, Reason: "App is currently running"},
				{Cask: "arc", AppName: "Arc", Status: AdoptStatusSkippedOpen, Reason: "App is currently running"},
				{Cask: "muse", AppName: "Muse", Status: AdoptStatusDisabled, Reason: "Cask disabled on 2026-01-01 — update in-app"},
			},
			RunningApps: map[string]bool{"slack": true, "arc": true},
		},
	})
	var mod tea.Model = rm

	if strings.Contains(rm.toastText, "No apps were adopted") {
		t.Fatalf("must NEVER show bare 'No apps were adopted' toast; got %q", rm.toastText)
	}
	wantToast := "0 approved · 2 open (Enter to quit+update) · 1 disabled"
	if rm.toastText != wantToast || !rm.toastWarn {
		t.Fatalf("got toast (%q, warn=%v), want (%q, warn=true)", rm.toastText, rm.toastWarn, wantToast)
	}
	if !rm.appsRunning["slack"] || !rm.appsRunning["arc"] {
		t.Fatalf("expected m.appsRunning refreshed from result, got %v", rm.appsRunning)
	}
	if rm.appsSelected["muse"] {
		t.Fatalf("disabled cask 'muse' must be unchecked")
	}
	if rm.isAppAdoptable(apps[2]) {
		t.Fatalf("disabled cask 'muse' must not be adoptable")
	}
	if !rm.appsSelected["slack"] || !rm.appsSelected["arc"] {
		t.Fatalf("skipped_open apps must remain selected for instant follow-up: %v", rm.appsSelected)
	}

	// Render Tab 6 on Slack (skipped_open): yellow checked glyph + inspector cue!
	rm.appsCursor = 0
	viewSlack := rm.View()
	plainSlack := stripANSI(viewSlack)
	if !strings.Contains(plainSlack, "open") || !strings.Contains(plainSlack, "Skipped (open)") {
		t.Fatalf("expected Slack row & inspector to reflect skipped_open:\n%s", plainSlack)
	}
	yellowChecked := rm.theme.YellowB.Render(PadRightRunes(rm.theme.Icons.Checked, lipgloss.Width(rm.theme.Icons.Checked), false))
	if !strings.Contains(viewSlack, yellowChecked) {
		t.Fatalf("expected checked skipped_open row to render Checked glyph in YellowB")
	}

	// Move cursor to Muse (disabled): inspector shows reason, footer hides select/approve/policy!
	rm.appsCursor = 2
	plainMuse := stripANSI(rm.View())
	if !strings.Contains(plainMuse, "disabled") || !strings.Contains(plainMuse, "Cask disabled on 2026-01-01") {
		t.Fatalf("expected Muse row & inspector to show disabled reason:\n%s", plainMuse)
	}
	rm.toastText = ""
	rm.appsSelected = map[string]bool{} // clear selection to test disabled footer with 0 selected
	footDisabled := stripANSI(rm.renderBottomBar(ShellWidth(rm.width)))
	for _, dead := range []string{"select", "approve", "policy"} {
		if strings.Contains(footDisabled, dead) {
			t.Fatalf("disabled row footer must NOT advertise dead key %q: %s", dead, footDisabled)
		}
	}
	// Restore the 2 kept-selected open apps and press Enter -> immediately offers Quit & update 2 open apps!
	rm.appsSelected["slack"] = true
	rm.appsSelected["arc"] = true
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rm = mod.(ReportModel)
	wantConfirm := "Quit & update 2 open apps?  [y] quit & reopen  [n/Esc]"
	if rm.confirm.kind != confirmBatchAdopt || rm.confirm.prompt != wantConfirm || !rm.confirm.adoptPrimary.quitOpen {
		t.Fatalf("expected immediate quit+reopen confirm %q, got kind=%d adoptPrimary=%+v prompt=%q",
			wantConfirm, rm.confirm.kind, rm.confirm.adoptPrimary, rm.confirm.prompt)
	}

	// Verify ModeASCII (--plain) on Tab 6 with disabled, skipped_open & failed rows emits pure 7-bit ASCII!
	rmASCII := NewReportModel(rec, NewTheme(ModeASCII), 76, 30, ReportActions{PreloadedApps: apps})
	rmASCII.activeTab = tabApps
	rmASCII.appsOutcomes = map[string]AdoptOutcome{
		"slack": {Cask: "slack", AppName: "Slack", Status: AdoptStatusSkippedOpen},
		"arc":   {Cask: "arc", AppName: "Arc", Status: AdoptStatusFailed, Reason: "\x1b[31mSHA-256 mismatch — check vendor\x1b[0m"},
		"muse":  {Cask: "muse", AppName: "Muse", Status: AdoptStatusDisabled, Reason: "Cask disabled — update in-app"},
	}
	rmASCII.appsSelected["slack"] = true
	for cur := 0; cur < len(apps); cur++ {
		rmASCII.appsCursor = cur
		assertPureASCII(t, "ModeASCII Tab 6 outcome view", rmASCII.View())
	}

	// Rescan (appsLoadedMsg) clears appsOutcomes so disabled/stale outcomes reset cleanly.
	mod, _ = rm.Update(appsLoadedMsg{apps: apps, running: map[string]bool{}})
	rm = mod.(ReportModel)
	if len(rm.appsOutcomes) != 0 {
		t.Fatalf("expected appsLoadedMsg to clear appsOutcomes, got %v", rm.appsOutcomes)
	}
}

func TestAdoptDoneToastsAndSingleFailureWording(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "Muse", Path: "/Applications/Muse.app", HomebrewCask: "muse", Outdated: true},
		{Name: "Slack", Path: "/Applications/Slack.app", HomebrewCask: "slack", Outdated: false},
	}
	rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
	rm := NewReportModel(rec, NewTheme(ModeColor), 110, 34, ReportActions{PreloadedApps: apps})
	rm.appsRunning = map[string]bool{"slack": true}

	// Single VersionMismatch while open must NEVER say "press [a] then [f]".
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind:  TaskAdopt,
		Adopt: &AdoptExecResult{AppName: "Slack", Cask: "slack", VersionMismatch: true, Err: errors.New("version mismatch")},
	})
	if strings.Contains(rm.toastText, "then [f]") {
		t.Fatalf("open app version mismatch toast must never suggest [f]: %q", rm.toastText)
	}

	// Batch: 1 disabled alone names the app.
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		BatchAdopt: &BatchAdoptExecResult{Outcomes: []AdoptOutcome{
			{Cask: "muse", AppName: "Muse", Status: AdoptStatusDisabled},
		}},
	})
	if got := rm.toastText; got != "0 approved · 1 disabled (Muse)" {
		t.Fatalf("got toast %q, want %q", got, "0 approved · 1 disabled (Muse)")
	}

	// Batch: 2 failed shows select-row hint.
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		BatchAdopt: &BatchAdoptExecResult{Outcomes: []AdoptOutcome{
			{Cask: "a", AppName: "A", Status: AdoptStatusFailed, Reason: "err1"},
			{Cask: "b", AppName: "B", Status: AdoptStatusFailed, Reason: "err2"},
		}},
	})
	if got := rm.toastText; got != "0 approved · 2 failed (select row for details)" {
		t.Fatalf("got toast %q", got)
	}

	// Batch: mixed approved + open + disabled.
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		BatchAdopt: &BatchAdoptExecResult{Outcomes: []AdoptOutcome{
			{Cask: "ok", AppName: "OK", Status: AdoptStatusAdopted},
			{Cask: "s1", AppName: "S1", Status: AdoptStatusSkippedOpen},
			{Cask: "s2", AppName: "S2", Status: AdoptStatusSkippedOpen},
			{Cask: "muse", AppName: "Muse", Status: AdoptStatusDisabled},
		}},
	})
	if got := rm.toastText; got != "Approved 1 · 2 open (kept selected) · 1 disabled" {
		t.Fatalf("got toast %q", got)
	}
}

func TestAppsTabFilterKeysAndToolbarMouseClicks(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "iTerm", Path: "/Applications/iTerm.app", Version: "3.7.7", Latest: "3.7.9", Outdated: true, HomebrewCask: "iterm2"},
		{Name: "Blender", Path: "/Applications/Blender.app", Version: "5.2.2", HomebrewCask: "blender"},
	}
	rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{PreloadedApps: apps})
	rm.activeTab = tabApps
	rm.appsRunning = map[string]bool{}
	rm.appsOutcomes["iterm2"] = AdoptOutcome{Cask: "iterm2", AppName: "iTerm", Status: AdoptStatusFailed, Reason: "temporary failure"}

	var mod tea.Model = rm
	// Both lowercase 'f' and uppercase 'F' cycle filter!
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if mod.(ReportModel).appsFilter != appsFilterOutdated {
		t.Fatalf("expected 'f' to cycle filter to outdated, got %v", mod.(ReportModel).appsFilter)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'F'}})
	if mod.(ReportModel).appsFilter != appsFilterAdoptable {
		t.Fatalf("expected 'F' to cycle filter to adoptable, got %v", mod.(ReportModel).appsFilter)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'F'}})
	if mod.(ReportModel).appsFilter != appsFilterAll {
		t.Fatalf("expected 'F' to wrap filter back to all, got %v", mod.(ReportModel).appsFilter)
	}

	// Mouse click on contentY == 0 Filter region (Y = bodyTopY(4) + CardHeaderRows(3) = 7) cycles filter!
	margin := ShellMarginCols(120)
	toolbarY := 4 + CardHeaderRows(rm.theme)
	mod, _ = mod.Update(tea.MouseMsg{X: margin + 6, Y: toolbarY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if mod.(ReportModel).appsFilter != appsFilterOutdated {
		t.Fatalf("expected clicking Filter pill at Y=%d to cycle filter to outdated, got %v", toolbarY, mod.(ReportModel).appsFilter)
	}
	// Reset to all, click row 0 checkbox -> selects iterm2 AND clears non-disabled outcome!
	rm = mod.(ReportModel)
	rm.appsFilter = appsFilterAll
	mod, _ = rm.Update(tea.MouseMsg{X: margin + 5, Y: toolbarY + 4, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if !rm.appsSelected["iterm2"] {
		t.Fatalf("expected clicking row 0 checkbox to select iterm2")
	}
	if _, stillHas := rm.appsOutcomes["iterm2"]; stillHas {
		t.Fatalf("expected row checkbox click to clear non-disabled outcome")
	}

	// Mouse click on contentY == 0 right CTA pill triggers confirm bar!
	w := ShellWidth(120)
	ctaX := margin + w - 10
	mod, _ = rm.Update(tea.MouseMsg{X: ctaX, Y: toolbarY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmAdopt || rm.confirm.cask != "iterm2" {
		t.Fatalf("expected clicking CTA pill at X=%d,Y=%d to open confirmAdopt for iterm2, got kind=%d cask=%q",
			ctaX, toolbarY, rm.confirm.kind, rm.confirm.cask)
	}
}

func TestTab3SparkleAdoptReusesBuildSingleAdoptConfirm(t *testing.T) {
	rec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "warnings",
		Steps: []state.StepRecord{
			{
				ID:        "apps-audit",
				ShortName: "Apps audit",
				Status:    state.StatusWarn,
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: "iTerm", Current: "3.7.7", Latest: "3.7.9", HomebrewCask: "iterm2"},
				},
			},
		},
	}
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 116, 34, ReportActions{
		PreloadedApps: []state.UnmanagedApp{
			{Name: "iTerm", Path: "/Applications/iTerm.app", Version: "3.7.7", Latest: "3.7.9", Outdated: true, HomebrewCask: "iterm2"},
		},
	})
	rm.activeTab = tabAttention
	rm.appsRunning = map[string]bool{"iterm": true}

	nm, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	rm = nm.(ReportModel)
	if rm.confirm.kind != confirmAdopt || !rm.confirm.adoptPrimary.quitOpen || !rm.confirm.adoptPrimary.force || rm.confirm.appPath != "/Applications/iTerm.app" {
		t.Fatalf("expected Tab 3 [a] on open Sparkle app to set adoptPrimary={force:true, quitOpen:true} and appPath, got %+v", rm.confirm)
	}
	if !strings.Contains(rm.confirm.prompt, "Quit & update iTerm (open)?") || strings.Contains(rm.confirm.prompt, "--adopt") {
		t.Fatalf("unexpected Tab 3 open Sparkle adopt prompt: %q", rm.confirm.prompt)
	}
}

func TestSkippedOpenNonOutdatedFollowUpAndManualCloseFlag(t *testing.T) {
	rm := NewReportModel(&state.RunRecord{Version: "6.2.0", Result: "ok"}, NewThemeWithIcons(ModeColor, IconNerd), 116, 34, ReportActions{
		PreloadedApps: []state.UnmanagedApp{
			{Name: "Ghostty", Path: "/Applications/Ghostty.app", Version: "1.1.0", Outdated: false, HomebrewCask: "ghostty"},
		},
	})
	rm.activeTab = tabApps
	rm.appsRunning = map[string]bool{"ghostty": true}
	rm.appsSelected["ghostty"] = true

	// 1) Open non-outdated app hitting runtime version mismatch comes back as AdoptStatusSkippedOpen (ManualClose: false).
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		Adopt: &AdoptExecResult{
			AppName:     "Ghostty",
			Cask:        "ghostty",
			RunningApps: map[string]bool{"ghostty": true},
			Outcome: AdoptOutcome{
				Cask:        "ghostty",
				AppName:     "Ghostty",
				Status:      AdoptStatusSkippedOpen,
				Reason:      "older version installed while open — quit & update to adopt",
				ManualClose: false,
			},
		},
	})
	// Next Enter/a must immediately offer quit & reopen instead of looping back to [y] link safely.
	nm, _ := rm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rm = nm.(ReportModel)
	if !rm.confirm.adoptPrimary.quitOpen || !rm.confirm.adoptPrimary.force || !strings.Contains(rm.confirm.prompt, "Quit & update Ghostty (open)?") {
		t.Fatalf("expected follow-up Enter to offer quit & reopen, got %+v", rm.confirm)
	}
	rm.confirm = confirmState{}

	// 2) ManualClose=true preserves exact reason in toast + bottom inspector without prose sniffing.
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		Adopt: &AdoptExecResult{
			AppName:     "Ghostty",
			Cask:        "ghostty",
			RunningApps: map[string]bool{"ghostty": true},
			Outcome: AdoptOutcome{
				Cask:        "ghostty",
				AppName:     "Ghostty",
				Status:      AdoptStatusSkippedOpen,
				Reason:      "host terminal refusal — switch terminals",
				ManualClose: true,
			},
		},
	})
	if !strings.Contains(rm.toastText, "host terminal refusal") {
		t.Fatalf("expected ManualClose reason in toast, got %q", rm.toastText)
	}
	view := rm.renderAppsTab(116, 26)
	if !strings.Contains(view, "host terminal refusal") {
		t.Fatalf("expected ManualClose reason in Tab 6 inspector, got:\n%s", view)
	}

	// 3) Batch ManualClose=true triggers close-manually summary even with arbitrary wording.
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind: TaskAdopt,
		BatchAdopt: &BatchAdoptExecResult{Outcomes: []AdoptOutcome{
			{Cask: "ghostty", AppName: "Ghostty", Status: AdoptStatusSkippedOpen, Reason: "refused", ManualClose: true},
		}},
	})
	if got := rm.toastText; !strings.Contains(got, "close manually") {
		t.Fatalf("expected batch ManualClose toast to mention 'close manually', got %q", got)
	}
}

func TestAppsCursorClampedAfterSearchAndRescan(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "Alpha", Path: "/Applications/Alpha.app", HomebrewCask: "alpha"},
		{Name: "Beta", Path: "/Applications/Beta.app", HomebrewCask: "beta"},
		{Name: "Gamma", Path: "/Applications/Gamma.app", HomebrewCask: "gamma"},
		{Name: "Delta", Path: "/Applications/Delta.app", HomebrewCask: "delta"},
		{Name: "Zeta", Path: "/Applications/Zeta.app", HomebrewCask: "zeta", Outdated: true},
	}
	rm := NewReportModel(&state.RunRecord{Version: "6.2.0", Result: "ok"}, NewThemeWithIcons(ModeColor, IconNerd), 118, 34, ReportActions{
		PreloadedApps: apps,
	})
	rm.activeTab = tabApps
	rm.appsCursor = 4 // focused on Zeta

	// Type '/' then "alpha" -> filtered list shrinks to 1 item; cursor MUST clamp to 0 immediately!
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	for _, r := range "alpha" {
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rm = mod.(ReportModel)
	if rm.appsCursor != 0 {
		t.Fatalf("expected appsCursor clamped to 0 after '/' search, got %d", rm.appsCursor)
	}
	// Space and 'a' must work immediately on the shortened filtered list!
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	rm = mod.(ReportModel)
	if !rm.appsSelected["alpha"] {
		t.Fatalf("expected Space to select 'alpha' on shortened list, got %v", rm.appsSelected)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmAdopt || rm.confirm.cask != "alpha" {
		t.Fatalf("expected 'a' to confirm 'alpha', got %+v", rm.confirm)
	}
	rm.confirm = confirmState{}

	// Clear search, select zeta (index 4) and alpha (index 0), then simulate R rescan dropping zeta & marking alpha MDM.
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	rm.appsCursor = 4
	rm.setAppSelected("zeta", true)
	shrunk := []state.UnmanagedApp{
		{Name: "Alpha", Path: "/Applications/Alpha.app", HomebrewCask: "alpha", MDMManaged: true, UpdateSource: "mdm"},
		{Name: "Beta", Path: "/Applications/Beta.app", HomebrewCask: "beta"},
	}
	mod, _ = rm.Update(appsLoadedMsg{apps: shrunk, running: map[string]bool{}})
	rm = mod.(ReportModel)
	if rm.appsCursor != 1 {
		t.Fatalf("expected appsCursor clamped to 1 after rescan to 2 apps, got %d", rm.appsCursor)
	}
	if len(rm.appsSelected) != 0 {
		t.Fatalf("expected rescan to prune removed ('zeta') & now-MDM ('alpha') selections, got %v", rm.appsSelected)
	}
	// Space selects Beta at clamped cursor 1.
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if !mod.(ReportModel).appsSelected["beta"] {
		t.Fatalf("expected Space after rescan to select 'beta' at clamped cursor")
	}
}

func TestAppsEscAfterToggleOffAndNonAdoptableClicks(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "Slack", Path: "/Applications/Slack.app", HomebrewCask: "slack"},
		{Name: "CrowdStrike", Path: "/Applications/Falcon.app", HomebrewCask: "falcon", MDMManaged: true, UpdateSource: "mdm"},
		{Name: "Muse", Path: "/Applications/Muse.app", HomebrewCask: "muse"},
	}
	rm := NewReportModel(&state.RunRecord{Version: "6.2.0", Result: "ok"}, NewThemeWithIcons(ModeColor, IconNerd), 120, 34, ReportActions{
		PreloadedApps: apps,
	})
	rm.activeTab = tabApps
	rm.setAppOutcome(AdoptOutcome{Cask: "muse", AppName: "Muse", Status: AdoptStatusDisabled, Reason: "Cask disabled — update in-app"})

	// Toggle Slack ON then OFF via Space -> map stays empty, Esc returns directly to Overview without phantom toast!
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	rm = mod.(ReportModel)
	if len(rm.appsSelected) != 0 {
		t.Fatalf("expected untoggled app key to be deleted from appsSelected, got %v", rm.appsSelected)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.activeTab != tabOverview {
		t.Fatalf("expected Esc with 0 selected apps to return to tabOverview, got %v", rm.activeTab)
	}
	if strings.Contains(rm.toastText, "Cleared app selection") {
		t.Fatalf("must NOT show phantom 'Cleared app selection' toast; got %q", rm.toastText)
	}

	// Same check via 'A' toggle all on then off.
	rm.activeTab = tabApps
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.activeTab != tabOverview || strings.Contains(rm.toastText, "Cleared app selection") {
		t.Fatalf("expected Esc after 'A' toggle-off to return cleanly to Overview, tab=%v toast=%q", rm.activeTab, rm.toastText)
	}

	// Clicking MDM row (row 1) and disabled row (row 2) checkboxes gives the same helpful toast as Space/a!
	rm.activeTab = tabApps
	margin := ShellMarginCols(120)
	toolbarY := 4 + CardHeaderRows(rm.theme)
	mod, _ = rm.Update(tea.MouseMsg{X: margin + 5, Y: toolbarY + 5, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if !strings.Contains(rm.toastText, "MDM/IT") {
		t.Fatalf("expected clicking MDM row checkbox to show MDM toast, got %q", rm.toastText)
	}
	mod, _ = rm.Update(tea.MouseMsg{X: margin + 5, Y: toolbarY + 6, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if !strings.Contains(rm.toastText, "Cask disabled") || !rm.toastWarn {
		t.Fatalf("expected clicking disabled row checkbox to show disabled toast, got (%q, warn=%v)", rm.toastText, rm.toastWarn)
	}
}

func TestConfirmPromptCtrlCQuitsImmediately(t *testing.T) {
	rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
	for _, cs := range []confirmState{
		{kind: confirmAdopt, cask: "slack", prompt: "Adopt Slack?"},
		{kind: confirmBatchAdopt, targets: []AdoptTarget{{Cask: "slack"}}, prompt: "Adopt 1?"},
		{kind: confirmSnooze, snoozeKey: "cask:slack", snoozeLabel: "Slack", prompt: "Snooze Slack?"},
	} {
		rm := NewReportModel(rec, NewTheme(ModeColor), 110, 34, ReportActions{})
		rm.confirm = cs
		nm, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		if !nm.(ReportModel).quitting {
			t.Fatalf("confirm kind=%d: expected ctrl+c to set quitting=true", cs.kind)
		}
		if cmd == nil {
			t.Fatalf("confirm kind=%d: expected ctrl+c to return tea.Quit cmd", cs.kind)
		}
		if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
			t.Fatalf("confirm kind=%d: expected tea.QuitMsg from ctrl+c cmd", cs.kind)
		}
	}
}

func TestAppsToolbarLayoutNeverClipsApproveAndExactHitboxes(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "Visual Studio Code Insiders", Path: "/Applications/Visual Studio Code Insiders.app", Outdated: true, HomebrewCask: "visual-studio-code-insiders"},
		{Name: "Blender", Path: "/Applications/Blender.app", HomebrewCask: "blender"},
	}
	rec := &state.RunRecord{Version: "6.2.0", Result: "ok"}
	for _, mode := range []RenderMode{ModeColor, ModeASCII} {
		for _, w := range []int{76, 92, 120} {
			rm := NewReportModel(rec, NewTheme(mode), w, 34, ReportActions{PreloadedApps: apps})
			rm.activeTab = tabApps
			rm.query = "visual-studio-code-insiders-long-filter"
			rm.setAppSelected("visual-studio-code-insiders", true)

			shellW := ShellWidth(w)
			iw := CardInnerWidth(shellW, rm.theme)
			tb := rm.appsToolbarLayout(shellW)

			if lipgloss.Width(tb.line) > iw {
				t.Fatalf("mode=%d w=%d: toolbar line width %d exceeds CardInnerWidth %d", mode, w, lipgloss.Width(tb.line), iw)
			}
			plain := stripANSI(tb.line)
			if !strings.Contains(plain, "Approve") || !strings.Contains(plain, "(1)") {
				t.Fatalf("mode=%d w=%d: Approve pill clipped with active query: %q", mode, w, plain)
			}
			if mode == ModeASCII {
				assertPureASCII(t, "appsToolbarLayout ASCII", tb.line)
			}
			if tb.ctaStart < 0 || tb.ctaEnd <= tb.ctaStart || tb.filterEnd <= tb.filterStart {
				t.Fatalf("mode=%d w=%d: invalid toolbar spans %+v", mode, w, tb)
			}

			margin := ShellMarginCols(w)
			toolbarY := 4 + CardHeaderRows(rm.theme)

			// Click inside filterStart..filterEnd cycles filter.
			nm, _ := rm.Update(tea.MouseMsg{X: margin + tb.filterStart, Y: toolbarY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
			if nm.(ReportModel).appsFilter != appsFilterOutdated {
				t.Fatalf("mode=%d w=%d: click at filterStart=%d did not cycle filter", mode, w, tb.filterStart)
			}
			// Click inside ctaStart..ctaEnd opens confirm.
			nm, _ = rm.Update(tea.MouseMsg{X: margin + tb.ctaStart, Y: toolbarY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
			if nm.(ReportModel).confirm.kind != confirmAdopt {
				t.Fatalf("mode=%d w=%d: click at ctaStart=%d did not trigger confirmAdopt", mode, w, tb.ctaStart)
			}
			nm, _ = rm.Update(tea.MouseMsg{X: margin + tb.ctaEnd - 1, Y: toolbarY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
			if nm.(ReportModel).confirm.kind != confirmAdopt {
				t.Fatalf("mode=%d w=%d: click at ctaEnd-1=%d did not trigger confirmAdopt", mode, w, tb.ctaEnd-1)
			}
			// Click in whitespace between filterEnd and ctaStart misses both!
			if tb.ctaStart-tb.filterEnd >= 2 {
				midRelX := (tb.filterEnd + tb.ctaStart) / 2
				nm, _ = rm.Update(tea.MouseMsg{X: margin + midRelX, Y: toolbarY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
				got := nm.(ReportModel)
				if got.appsFilter != appsFilterAll || got.confirm.kind != confirmNone {
					t.Fatalf("mode=%d w=%d: whitespace click at relX=%d unexpectedly triggered action (filter=%v confirm=%d)",
						mode, w, midRelX, got.appsFilter, got.confirm.kind)
				}
			}

			// With 0 selected apps, ctaStart/ctaEnd are -1 and clicking the right side does NOT open confirm.
			rm.setAppSelected("visual-studio-code-insiders", false)
			tbNone := rm.appsToolbarLayout(shellW)
			if tbNone.ctaStart != -1 || tbNone.ctaEnd != -1 {
				t.Fatalf("mode=%d w=%d: expected -1/-1 CTA span with 0 selected, got %+v", mode, w, tbNone)
			}
		}
	}
}
