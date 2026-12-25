package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestPasswordBufZeroesBackingArrayOnTakeAndClear(t *testing.T) {
	pw := NewPasswordBuf()
	if cap(pw.buf) != 256 {
		t.Fatalf("expected pre-allocated cap 256, got %d", cap(pw.buf))
	}

	// Push "s3cr3tX", then backspace 'X'.
	for _, r := range "s3cr3tX" {
		sub, can := pw.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if sub || can {
			t.Fatalf("unexpected submit/cancel on rune %q", r)
		}
	}
	if pw.Len() != 7 {
		t.Fatalf("expected Len 7 before backspace, got %d", pw.Len())
	}
	pw.HandleKey(tea.KeyMsg{Type: tea.KeyBackspace})
	if pw.Len() != 6 {
		t.Fatalf("expected Len 6 after backspace, got %d", pw.Len())
	}
	if got := pw.MaskedDots(false); got != "••••••" {
		t.Fatalf("MaskedDots(false) = %q, want ••••••", got)
	}
	if got := pw.MaskedDots(true); got != "******" {
		t.Fatalf("MaskedDots(true) = %q, want ******", got)
	}

	// Enter submits without clearing until caller invokes TakeAndClear.
	sub, can := pw.HandleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !sub || can {
		t.Fatalf("expected submitted=true cancelled=false on Enter, got (%v, %v)", sub, can)
	}

	backing := pw.buf[:cap(pw.buf)]
	gotBytes := pw.TakeAndClear()
	if !bytes.Equal(gotBytes, []byte("s3cr3t")) {
		t.Fatalf("TakeAndClear = %q, want s3cr3t", gotBytes)
	}
	if pw.Len() != 0 {
		t.Fatalf("expected Len 0 after TakeAndClear, got %d", pw.Len())
	}
	for i, b := range backing {
		if b != 0 {
			t.Fatalf("backing array byte %d not zeroed after TakeAndClear: 0x%02x", i, b)
		}
	}

	// Verify Esc zeroes full backing array and reports cancelled=true.
	for _, r := range "topsecret" {
		pw.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	sub, can = pw.HandleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if sub || !can || pw.Len() != 0 {
		t.Fatalf("expected cancelled=true and Len=0 on Esc, got sub=%v can=%v len=%d", sub, can, pw.Len())
	}
	for i, b := range backing {
		if b != 0 {
			t.Fatalf("backing array byte %d not zeroed after Esc: 0x%02x", i, b)
		}
	}
}

func TestRenderAuthBoxFixedDimensionsAcrossMorph(t *testing.T) {
	pw := NewPasswordBuf()
	for _, r := range "abcd" {
		pw.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}

	modes := []struct {
		name     string
		req      AuthPromptReq
		wantText string
	}{
		{
			name:     "touchid_task",
			req:      AuthPromptReq{Mode: AuthTouchID, Reason: "Adopting AnyDesk requires administrator permission", PhaseLive: false},
			wantText: "Cancel",
		},
		{
			name:     "touchid_phase_live",
			req:      AuthPromptReq{Mode: AuthTouchID, Reason: "Priming sudo for macup run", PhaseLive: true},
			wantText: "Continue without sudo",
		},
		{
			name:     "password_attempt1",
			req:      AuthPromptReq{Mode: AuthPassword, Reason: "Adopting AnyDesk", Attempt: 1, PhaseLive: false},
			wantText: "Password:",
		},
		{
			name:     "password_attempt2_error",
			req:      AuthPromptReq{Mode: AuthPassword, Reason: "Adopting AnyDesk", Attempt: 2, ErrorText: "Incorrect password — try again (2/3)", PhaseLive: true},
			wantText: "Incorrect password",
		},
		{
			name:     "verifying",
			req:      AuthPromptReq{Mode: AuthVerifying, Reason: "Adopting AnyDesk", PhaseLive: false},
			wantText: "Verifying credentials",
		},
	}

	for _, tm := range []struct {
		label string
		theme Theme
		ascii bool
	}{
		{"color", NewTheme(ModeColor), false},
		{"ascii", NewTheme(ModeASCII), true},
	} {
		for _, tc := range modes {
			t.Run(tm.label+"_"+tc.name, func(t *testing.T) {
				box, hits := RenderAuthBox(tc.req, pw, "⠋", tm.theme)
				lines := strings.Split(box, "\n")
				if len(lines) != 10 {
					t.Fatalf("expected fixed height 10, got %d:\n%s", len(lines), ansi.Strip(box))
				}
				for i, ln := range lines {
					if w := lipgloss.Width(ln); w != 58 {
						t.Fatalf("row %d: expected fixed width 58, got %d\nline=%q", i, w, ansi.Strip(ln))
					}
				}
				plain := ansi.Strip(box)
				if !strings.Contains(plain, tc.wantText) {
					t.Fatalf("expected %q in AuthBox:\n%s", tc.wantText, plain)
				}
				if tc.req.PhaseLive && !strings.Contains(plain, "Continue without sudo") {
					t.Fatalf("PhaseLive=true must show Continue without sudo:\n%s", plain)
				}
				if !tc.req.PhaseLive && strings.Contains(plain, "Continue without sudo") {
					t.Fatalf("PhaseLive=false must show Cancel, not Continue without sudo:\n%s", plain)
				}
				if len(hits) == 0 {
					t.Fatal("expected clickable HitBoxes on AuthBox")
				}
				if tm.ascii {
					for i := 0; i < len(box); i++ {
						if box[i] == 0x1b || box[i] > 0x7f {
							t.Fatalf("ASCII AuthBox leaked byte 0x%02x at %d", box[i], i)
						}
					}
				}
			})
		}
	}
}

func TestRenderPromptModalCoversAllConfirmKindsAndAuthBadge(t *testing.T) {
	theme := NewTheme(ModeColor)
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		cs       confirmState
		wantSubs []string
		wantIDs  []string
	}{
		{
			name: "adopt_open_with_cmd_and_auth_badge",
			cs: confirmState{
				kind:         confirmAdopt,
				appName:      "AnyDesk",
				cask:         "anydesk",
				adoptPrimary: adoptExecOpts{force: true, quitOpen: true},
				openWarning:  "AnyDesk is currently running and will be quit and reopened",
				cmdPreview:   "brew install --cask --force anydesk",
				authBadge:    "Touch ID",
			},
			wantSubs: []string{"AnyDesk", "anydesk", "brew install --cask --force anydesk", "Touch ID", "currently running"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "batch_adopt_itemized_more",
			cs: confirmState{
				kind: confirmBatchAdopt,
				targets: []AdoptTarget{
					{AppName: "Arc", Cask: "arc", Outdated: true},
					{AppName: "Slack", Cask: "slack"},
					{AppName: "Raycast", Cask: "raycast", Outdated: true},
					{AppName: "Blender", Cask: "blender"},
					{AppName: "Zed", Cask: "zed"},
					{AppName: "Docker", Cask: "docker"},
				},
				adoptAltKey: "u",
				authBadge:   "Ticket warm",
			},
			wantSubs: []string{"Arc", "Slack", "Raycast", "Blender", "+ 2 more", "Ticket warm"},
			wantIDs:  []string{"confirm:yes", "confirm:alt", "confirm:no"},
		},
		{
			name: "deferred_upgrade",
			cs: confirmState{
				kind:      confirmDeferredUpgrade,
				appName:   "curl",
				cask:      "curl",
				pkgKind:   "formula",
				authBadge: "No sudo",
			},
			wantSubs: []string{"curl", "brew upgrade curl", "No sudo"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "batch_cached",
			cs: confirmState{
				kind: confirmBatchCached,
				cachedTargets: []CachedUpgradeTarget{
					{AppName: "Raycast", Name: "raycast", Kind: "cask"},
					{Name: "jq", Kind: "formula"},
				},
			},
			wantSubs: []string{"Raycast", "jq"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "migrate",
			cs: confirmState{
				kind:       confirmMigrate,
				migrateOld: "old-cli",
				migrateNew: "new-cli",
				pkgKind:    "formula",
			},
			wantSubs: []string{"old-cli", "new-cli"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "rollback",
			cs: confirmState{
				kind: confirmRollback,
				rollbackRec: &state.RollbackRecord{
					ID:        "rb-1",
					Kind:      "cask",
					Name:      "raycast",
					OldVer:    "1.80.0",
					NewVer:    "1.81.0",
					Timestamp: now,
				},
				authBadge: "No sudo",
			},
			wantSubs: []string{"raycast", "1.81.0", "1.80.0", "No sudo"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "retry_teamid",
			cs: confirmState{
				kind:        confirmRetry,
				stepIDs:     []string{"brew-casks"},
				trustTeamID: true,
			},
			wantSubs: []string{"brew-casks", "Signing identity"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "retry_all_with_alt",
			cs: confirmState{
				kind:       confirmRetryAll,
				stepIDs:    []string{"brew-upgrade"},
				altStepIDs: []string{"brew-upgrade", "npm-global"},
			},
			wantSubs: []string{"brew-upgrade"},
			wantIDs:  []string{"confirm:yes", "confirm:alt", "confirm:no"},
		},
		{
			name: "unpin_targets_with_cmd_and_auth",
			cs: confirmState{
				kind:         confirmUnpin,
				unpinTargets: []string{"ada-url", "node"},
				cmdPreview:   "brew unpin -- ada-url node",
				authBadge:    "No sudo",
			},
			wantSubs: []string{"Confirm Formula Unpin", "2 formulae", "ada-url", "node", "$ brew unpin -- ada-url node", "No sudo", "Unpin"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "pin",
			cs: confirmState{
				kind:    confirmPin,
				pinKind: "formula",
				pinPkg:  "node",
			},
			wantSubs: []string{"node", "brew pin"},
			wantIDs:  []string{"confirm:yes", "confirm:no"},
		},
		{
			name: "snooze_all_options",
			cs: confirmState{
				kind:        confirmSnooze,
				snoozeKey:   "cask:raycast",
				snoozeLabel: "Raycast",
				snoozeVer:   "1.81.0",
			},
			wantSubs: []string{"Raycast", "7d", "1d", "30d", "1.81.0"},
			wantIDs:  []string{"snooze:7d", "snooze:next", "snooze:1d", "snooze:30d", "confirm:no"},
		},
		{
			name: "relaunch_run_menu",
			cs: confirmState{
				kind:       confirmRelaunch,
				runMenuCur: 1,
			},
			wantSubs: []string{"Full Update", "Dry-Run Check", "Pick Steps"},
			wantIDs:  []string{"run:update", "run:check", "run:picker", "confirm:no"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box, hits := RenderPromptModal(tc.cs, theme, 120)
			plain := ansi.Strip(box)
			for _, sub := range tc.wantSubs {
				if !strings.Contains(plain, sub) {
					t.Errorf("%s: modal missing %q:\n%s", tc.name, sub, plain)
				}
			}
			hitSet := make(map[string]bool)
			for _, hb := range hits {
				hitSet[hb.ID] = true
			}
			for _, wantID := range tc.wantIDs {
				if !hitSet[wantID] {
					t.Errorf("%s: missing HitBox %q (got %+v)", tc.name, wantID, hits)
				}
			}
		})
	}

	// Verify confirmUnpin does not fall through to default "Confirm Action" and handles >4 targets + ASCII cleanly.
	unpinBox, _ := RenderPromptModal(confirmState{
		kind:         confirmUnpin,
		unpinTargets: []string{"ada-url", "node", "python@3.13", "openssl@3", "jq", "ripgrep"},
		cmdPreview:   "brew unpin -- ada-url node python@3.13 openssl@3 jq ripgrep",
		authBadge:    "No sudo",
	}, NewTheme(ModeASCII), 100)
	if strings.Contains(unpinBox, "Confirm Action") || !strings.Contains(unpinBox, "+ 2 more") || !strings.Contains(unpinBox, "Unpin") {
		t.Fatalf("unexpected ASCII confirmUnpin modal:\n%s", unpinBox)
	}
	for i := 0; i < len(unpinBox); i++ {
		if unpinBox[i] == 0x1b || unpinBox[i] > 0x7f {
			t.Fatalf("ASCII confirmUnpin leaked byte 0x%02x at %d", unpinBox[i], i)
		}
	}
}

func TestLayer2PromptCompositingRunMenuKeysAndMouseClickOutside(t *testing.T) {
	rec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusOK}},
	}
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 32, ReportActions{CanRelaunch: true})

	// Press 'x' -> opens floating modalPrompt Run Menu over BackdropDeep (live run defaults cursor to 1 = Dry-Run Check).
	mod, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m = mod.(ReportModel)
	if m.confirm.kind != confirmRelaunch || m.confirm.runMenuCur != 1 {
		t.Fatalf("expected confirmRelaunch with default cursor 1, got kind=%v cur=%d", m.confirm.kind, m.confirm.runMenuCur)
	}
	view := m.View()
	plain := ansi.Strip(view)
	if !strings.Contains(plain, "Full Update") || !strings.Contains(plain, "Dry-Run Check") || !strings.Contains(plain, "Pick Steps") {
		t.Fatalf("expected Run Menu floating modal in View():\n%s", plain)
	}
	// Bottom bar in View() must NOT contain the old raw 1-line yellow confirm string.
	viewLines := strings.Split(plain, "\n")
	lastLine := viewLines[len(viewLines)-1]
	if strings.Contains(lastLine, "Run macup again?") {
		t.Fatalf("bottom bar must not be replaced by raw 1-line confirm text: %q", lastLine)
	}

	// Arrow Down moves cursor 1 -> 2 (Pick Steps) and Enter launches RelaunchPicker!
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = mod.(ReportModel)
	if m.confirm.runMenuCur != 2 {
		t.Fatalf("expected runMenuCur=2 after Down, got %d", m.confirm.runMenuCur)
	}
	mod, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got := mod.(ReportModel)
	if got.RelaunchMode() != RelaunchPicker || !got.quitting || cmd == nil {
		t.Fatalf("expected Down+Enter to launch RelaunchPicker, got mode=%v quitting=%v", got.RelaunchMode(), got.quitting)
	}

	// Click outside modalPrompt rect dismisses prompt cleanly (like Esc).
	m2 := NewReportModel(rec, NewTheme(ModeColor), 120, 32, ReportActions{CanRelaunch: true})
	mod2, _ := m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m2 = mod2.(ReportModel)
	mod2, _ = m2.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 2, Y: 1})
	m2 = mod2.(ReportModel)
	if m2.confirm.kind != confirmNone {
		t.Fatalf("expected click outside modalPrompt to dismiss confirm, got %v", m2.confirm.kind)
	}

	// Clicking a Run Menu HitBox ("run:check") launches RelaunchCheck directly!
	m3 := NewReportModel(rec, NewTheme(ModeColor), 120, 32, ReportActions{CanRelaunch: true})
	mod3, _ := m3.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m3 = mod3.(ReportModel)
	rect := m3.activePromptRect(ShellWidth(m3.width))
	var checkHit HitBox
	for _, hb := range rect.HitBoxes {
		if hb.ID == "run:check" {
			checkHit = hb
			break
		}
	}
	if checkHit.W == 0 {
		t.Fatalf("expected run:check HitBox in activePromptRect, got %+v", rect.HitBoxes)
	}
	clickX := ShellMarginCols(m3.width) + checkHit.X + 1
	mod3, cmd3 := m3.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: clickX, Y: checkHit.Y})
	m3 = mod3.(ReportModel)
	if m3.RelaunchMode() != RelaunchCheck || !m3.quitting || cmd3 == nil {
		t.Fatalf("clicking run:check HitBox should trigger RelaunchCheck, got mode=%v quitting=%v", m3.RelaunchMode(), m3.quitting)
	}
}

func TestPickerReturnForwardsWindowSizeToReport(t *testing.T) {
	rec := &state.RunRecord{Version: "6.4.0", Result: "ok"}
	tm := TUIModel{
		phase:            phasePicker,
		hasReport:        true,
		pickerFromReport: true,
		width:            100,
		height:           30,
		report:           NewReportModel(rec, NewTheme(ModeColor), 100, 30, ReportActions{}),
		picker:           NewPickerModel(PickerConfig{Theme: NewTheme(ModeColor), Width: 100, Height: 30}),
	}
	mod, _ := tm.Update(tea.WindowSizeMsg{Width: 144, Height: 44})
	tm = mod.(TUIModel)
	mod, _ = tm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	tm = mod.(TUIModel)
	if tm.phase != phaseReport || tm.report.width != 144 || tm.report.height != 44 {
		t.Fatalf("expected return from picker to forward WindowSizeMsg(144x44) to report, got phase=%v report=%dx%d", tm.phase, tm.report.width, tm.report.height)
	}
}
