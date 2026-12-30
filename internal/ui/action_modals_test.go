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
			wantSubs: []string{"Arc", "Slack", "Raycast", "Blender", "Zed", "Docker", "Ticket warm"},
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

func TestAuthBoxHintTextMonoErrorPrefixSpinnerGuardAndAnchor(t *testing.T) {
	pw := NewPasswordBuf()

	// 1. HintText shows amber guidance when ErrorText == "", and ErrorText takes precedence.
	hintBox, hintHits := RenderAuthBox(AuthPromptReq{
		Mode:     AuthPassword,
		Reason:   "Adopting Arc",
		HintText: "Enter password first",
	}, pw, "", NewTheme(ModeColor))
	if plain := ansi.Strip(hintBox); !strings.Contains(plain, "Enter password first") {
		t.Fatalf("expected HintText rendered when ErrorText empty:\n%s", plain)
	}
	if len(strings.Split(hintBox, "\n")) != 10 {
		t.Fatalf("expected fixed height 10 with HintText, got %d", len(strings.Split(hintBox, "\n")))
	}

	// 2. Non-color (ModeMono + ModeASCII) prefixes real ErrorText with "! ".
	for _, tc := range []struct {
		name  string
		theme Theme
	}{
		{"mono", NewTheme(ModeMono)},
		{"ascii", NewTheme(ModeASCII)},
	} {
		errBox, _ := RenderAuthBox(AuthPromptReq{
			Mode:      AuthPassword,
			Reason:    "Adopting Arc",
			ErrorText: "Incorrect password",
			HintText:  "Enter password first",
		}, pw, "⠋", tc.theme)
		plain := ansi.Strip(errBox)
		if !strings.Contains(plain, "! Incorrect password") {
			t.Errorf("%s: expected '! ' prefix on ErrorText:\n%s", tc.name, plain)
		}
		if strings.Contains(plain, "Enter password first") {
			t.Errorf("%s: ErrorText must take precedence over HintText:\n%s", tc.name, plain)
		}
		if len(strings.Split(errBox, "\n")) != 10 {
			t.Errorf("%s: expected fixed height 10, got %d", tc.name, len(strings.Split(errBox, "\n")))
		}
	}

	// 3. ASCII spinner guard replaces "?" (from Braille input) and "" with "*".
	for _, spin := range []string{"", "?", "⠋"} {
		box, _ := RenderAuthBox(AuthPromptReq{Mode: AuthTouchID, Reason: "Touch ID check"}, pw, spin, NewTheme(ModeASCII))
		if strings.Contains(box, "?  Waiting") {
			t.Fatalf("ASCII AuthBox leaked '?' spinner for input %q:\n%s", spin, box)
		}
		if !strings.Contains(box, "*  Waiting") {
			t.Fatalf("expected '*' fallback spinner for input %q:\n%s", spin, box)
		}
	}

	// 4. Single Cancel button on TouchID / Verifying is right-aligned at the exact same X as Password mode.
	findX := func(hits []HitBox, id string) int {
		for _, hb := range hits {
			if hb.ID == id {
				return hb.X
			}
		}
		return -1
	}
	_, touchHits := RenderAuthBox(AuthPromptReq{Mode: AuthTouchID, Reason: "Test"}, pw, "⠋", NewTheme(ModeColor))
	_, verifyHits := RenderAuthBox(AuthPromptReq{Mode: AuthVerifying, Reason: "Test"}, pw, "⠋", NewTheme(ModeColor))
	pwCancelX := findX(hintHits, "auth:cancel")
	touchCancelX := findX(touchHits, "auth:cancel")
	verifyCancelX := findX(verifyHits, "auth:cancel")
	if pwCancelX <= 0 || touchCancelX != pwCancelX || verifyCancelX != pwCancelX {
		t.Fatalf("expected auth:cancel anchored at identical X across morphs (pw=%d touch=%d verify=%d)", pwCancelX, touchCancelX, verifyCancelX)
	}
}

func TestModalButtonBarFallbackDropsMiddleNeverDropsCancel(t *testing.T) {
	theme := NewTheme(ModeColor)
	btns := []modalBtnSpec{
		{id: "task:retry", key: "r", label: "Retry", accent: true},
		{id: "task:copy", key: "y", label: "Copy error"},
		{id: "task:logs", key: "l", label: "Logs (120)"},
		{id: "task:close", key: "Esc", label: "Close"},
	}

	// At tight width, middle optional buttons drop while rightmost Close + HitBox remain intact.
	line, hits := renderModalButtonBar(btns, 30, theme)
	if w := lipgloss.Width(line); w > 30 {
		t.Fatalf("button bar overflowed iw=30: width=%d line=%q", w, ansi.Strip(line))
	}
	hasClose, hasRetry := false, false
	for _, hb := range hits {
		if hb.ID == "task:close" {
			hasClose = true
		}
		if hb.ID == "task:retry" {
			hasRetry = true
		}
	}
	if !hasClose || !hasRetry {
		t.Fatalf("expected primary + rightmost Close preserved at iw=30, hits=%+v line=%q", hits, ansi.Strip(line))
	}

	// 1-space separator fallback keeps all 3 buttons when 2-space would overflow by 1-2 cols.
	three := []modalBtnSpec{
		{id: "confirm:yes", key: "Enter/y", label: "Approve 3", accent: true},
		{id: "confirm:alt", key: "u", label: "Quit & all"},
		{id: "confirm:no", key: "Esc", label: "Cancel"},
	}
	wAll := lipgloss.Width(theme.RenderKeyHint(three[0].key, three[0].label, true)) +
		lipgloss.Width(theme.RenderKeyHint(three[1].key, three[1].label, false)) +
		lipgloss.Width(theme.RenderKeyHint(three[2].key, three[2].label, false))
	line1, hits1 := renderModalButtonBar(three, wAll+2, theme)
	if len(hits1) != 3 || lipgloss.Width(line1) > wAll+2 {
		t.Fatalf("expected 1-space fallback to fit all 3 buttons in %d cols, got len=%d w=%d", wAll+2, len(hits1), lipgloss.Width(line1))
	}

	// Single non-cancel button stays left-aligned; single :no/:close/:cancel button right-aligns.
	_, leftHits := renderModalButtonBar([]modalBtnSpec{{id: "task:logs", key: "l", label: "Logs (0)"}}, 50, theme)
	if len(leftHits) != 1 || leftHits[0].X != 0 {
		t.Fatalf("expected single task:logs left-aligned at X=0, got %+v", leftHits)
	}
	for _, id := range []string{"auth:cancel", "confirm:no", "task:close"} {
		_, rHits := renderModalButtonBar([]modalBtnSpec{{id: id, key: "Esc", label: "Cancel"}}, 50, theme)
		if len(rHits) != 1 || rHits[0].X+rHits[0].W != 50 {
			t.Fatalf("expected single %s right-aligned flush to 50, got %+v", id, rHits)
		}
	}
}

func TestPromptModalPolishWidthWrapTerminologyDryRunAndBatchOpen(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() { SetUIPrefs(origPrefs) })
	theme := NewTheme(ModeColor)

	// 1. Default width raised to 66 + blank row above hairline + Pick Steps… ellipsis.
	relaunchBox, _ := RenderPromptModal(confirmState{kind: confirmRelaunch, runMenuCur: 0}, theme, 120)
	rLines := strings.Split(relaunchBox, "\n")
	if w := lipgloss.Width(rLines[0]); w != 66 {
		t.Fatalf("expected default RenderPromptModal width 66, got %d", w)
	}
	rPlain := ansi.Strip(relaunchBox)
	if !strings.Contains(rPlain, "Pick Steps…") {
		t.Fatalf("expected Unicode ellipsis 'Pick Steps…':\n%s", rPlain)
	}
	// Verify all 3 relaunch descriptions align on the exact same start column.
	var descCols []int
	for _, ln := range rLines {
		pl := ansi.Strip(ln)
		for _, desc := range []string{"Update everything", "Read-only check", "Choose steps"} {
			if idx := strings.Index(pl, desc); idx >= 0 {
				descCols = append(descCols, lipgloss.Width(pl[:idx]))
			}
		}
	}
	if len(descCols) != 3 || descCols[0] != descCols[1] || descCols[1] != descCols[2] {
		t.Fatalf("expected confirmRelaunch descriptions aligned on same column, got %v:\n%s", descCols, rPlain)
	}

	// 2. Terminology: APFS snapshot (not APFS CoW) + plain-English pin descriptions.
	rbBox, _ := RenderPromptModal(confirmState{
		kind: confirmRollback,
		rollbackRec: &state.RollbackRecord{
			Kind: "cask", Name: "raycast", OldVer: "1.80", NewVer: "1.81",
		},
	}, theme, 120)
	rbPlain := ansi.Strip(rbBox)
	if !strings.Contains(rbPlain, "APFS snapshot") || strings.Contains(rbPlain, "APFS CoW") {
		t.Fatalf("expected 'APFS snapshot' (not 'APFS CoW') in confirmRollback:\n%s", rbPlain)
	}
	caskPinPlain := ansi.Strip(func() string {
		b, _ := RenderPromptModal(confirmState{kind: confirmPin, pinKind: "cask", pinPkg: "arc"}, theme, 120)
		return b
	}())
	if !strings.Contains(caskPinPlain, "skip cask in future runs") || strings.Contains(caskPinPlain, "ignore_casks") {
		t.Fatalf("expected plain-English cask pin description:\n%s", caskPinPlain)
	}
	appPinPlain := ansi.Strip(func() string {
		b, _ := RenderPromptModal(confirmState{kind: confirmPin, pinKind: "app", pinPkg: "Arc"}, theme, 120)
		return b
	}())
	if !strings.Contains(appPinPlain, "ignore app in audits") || strings.Contains(appPinPlain, "ignore_apps") {
		t.Fatalf("expected plain-English app pin description:\n%s", appPinPlain)
	}

	// 3. Dry-run re-check suppresses TeamID signing warning even if trustTeamID is set.
	recheckBox, _ := RenderPromptModal(confirmState{
		kind:        confirmRetry,
		prompt:      "Re-check brew-casks now?",
		stepIDs:     []string{"brew-casks"},
		trustTeamID: true,
	}, theme, 120)
	recheckPlain := ansi.Strip(recheckBox)
	if strings.Contains(recheckPlain, "Signing identity") || strings.Contains(recheckPlain, "Trust & retry") {
		t.Fatalf("dry-run re-check must suppress TeamID signing warning:\n%s", recheckPlain)
	}

	// 4. confirmBatchAdopt tags open rows "(open)" and fits concise "Approve N" + "Quit & all" on spacious density.
	SetUIPrefs(UIPrefs{Theme: origPrefs.Theme, Density: "spacious", BrandIcon: origPrefs.BrandIcon})
	batchBox, batchHits := RenderPromptModal(confirmState{
		kind: confirmBatchAdopt,
		targets: []AdoptTarget{
			{AppName: "Arc", Cask: "arc", Outdated: true, Open: true},
			{AppName: "Slack", Cask: "slack", Outdated: false, Open: false},
			{AppName: "Zed", Cask: "zed", Outdated: true, Open: false},
		},
		adoptAltKey: "u",
		openWarning: "2 ready · 1 open — [y] ready only, [u] quit+update all",
	}, theme, 120)
	batchPlain := ansi.Strip(batchBox)
	if !strings.Contains(batchPlain, "(open)") || !strings.Contains(batchPlain, "Approve 2") || !strings.Contains(batchPlain, "Quit & all") {
		t.Fatalf("expected (open) tag, 'Approve 2', and 'Quit & all' in confirmBatchAdopt:\n%s", batchPlain)
	}
	if len(batchHits) != 3 {
		t.Fatalf("expected all 3 buttons preserved on spacious density (no dropped [u]), got %+v", batchHits)
	}

	// 5. Long targets in confirmUnpin & confirmRetry clip cleanly without widening modal.
	longTok := strings.Repeat("super-long-formula-name-", 5)
	unpinBox, _ := RenderPromptModal(confirmState{kind: confirmUnpin, unpinTargets: []string{longTok}}, theme, 120)
	for i, ln := range strings.Split(unpinBox, "\n") {
		if w := lipgloss.Width(ln); w != 66 {
			t.Fatalf("confirmUnpin row %d widened past 66 (got %d): %q", i, w, ansi.Strip(ln))
		}
	}
}
