package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestAdaptivePaletteWCAGContrastMatrix(t *testing.T) {
	t.Cleanup(func() { SetTerminalBgOverride("") })

	white := mustHexRGB("#FFFFFF")
	darkBGs := []struct {
		name string
		hex  string
	}{
		{"black", "#000000"},
		{"midnight", "#0B1120"},
		{"default", "#161B26"},
		{"onedark", "#262A33"},
		{"nord", "#2E3440"},
	}

	for _, thName := range ThemeNames {
		// Dark backgrounds
		for _, bgTC := range darkBGs {
			bg := mustHexRGB(bgTC.hex)
			pal := buildAdaptivePaletteNamed(bg, thName)

			// Dark PillFailBg vs #FFFFFF >= 4.6:1 across all themes (incl. tokyo/cyberwarm).
			failBg := mustHexRGB(string(pal.pillFailBg))
			if cr := contrastRatio(failBg, white); cr < 4.6 {
				t.Errorf("theme=%s bg=%s pillFailBg %s vs #FFFFFF = %.2f < 4.6", thName, bgTC.name, failBg.hex(), cr)
			}

			// Dark TabActive (brand on surfaceTab) and PillTag (textMuted on surfaceTag) >= 4.6:1 (incl. Nord #2E3440).
			brand := mustHexRGB(string(pal.brand))
			surfTab := mustHexRGB(string(pal.surfaceTab))
			if cr := contrastRatio(brand, surfTab); cr < 4.6 {
				t.Errorf("theme=%s bg=%s TabActive (%s on %s) = %.2f < 4.6", thName, bgTC.name, brand.hex(), surfTab.hex(), cr)
			}
			muted := mustHexRGB(string(pal.textMuted))
			surfTag := mustHexRGB(string(pal.surfaceTag))
			if cr := contrastRatio(muted, surfTag); cr < 4.6 {
				t.Errorf("theme=%s bg=%s PillTag (%s on %s) = %.2f < 4.6", thName, bgTC.name, muted.hex(), surfTag.hex(), cr)
			}

			// mono Dark PillWarn fg -> #FFFFFF (>= 7.0:1 on #92400E).
			if thName == "mono" {
				if string(pal.pillWarnFg) != "#FFFFFF" {
					t.Errorf("mono bg=%s pillWarnFg=%q, want #FFFFFF", bgTC.name, pal.pillWarnFg)
				}
				warnBg := mustHexRGB(string(pal.pillWarnBg))
				if cr := contrastRatio(white, warnBg); cr < 7.0 {
					t.Errorf("mono bg=%s PillWarn contrast %.2f < 7.0", bgTC.name, cr)
				}
			}

			// Dark BackdropDeep bumped to 0.24 blend while preserving scrim monotonicity.
			deep := mustHexRGB(string(pal.backdropDeep))
			dim := mustHexRGB(string(pal.backdropDim))
			subtle := mustHexRGB(string(pal.textSubtle))
			cDeep := contrastRatio(deep, bg)
			cDim := contrastRatio(dim, bg)
			cSubtle := contrastRatio(subtle, bg)
			cMuted := contrastRatio(muted, bg)
			if !(1.05 < cDeep && cDeep < cDim && cDim < cSubtle && cSubtle < cMuted) {
				t.Errorf("theme=%s bg=%s scrim order broken: deep=%.2f dim=%.2f subtle=%.2f muted=%.2f",
					thName, bgTC.name, cDeep, cDim, cSubtle, cMuted)
			}
		}

		// Light background (#F8FAFC)
		lightBG := mustHexRGB("#F8FAFC")
		pal := buildAdaptivePaletteNamed(lightBG, thName)

		for _, pair := range []struct {
			name string
			bg   lipgloss.Color
		}{
			{"pillOKBg", pal.pillOKBg},
			{"pillWarnBg", pal.pillWarnBg},
			{"pillFailBg", pal.pillFailBg},
			{"pillDryBg", pal.pillDryBg},
		} {
			c := mustHexRGB(string(pair.bg))
			if cr := contrastRatio(c, white); cr < 4.6 {
				t.Errorf("light theme=%s %s (%s) vs #FFFFFF = %.2f < 4.6", thName, pair.name, c.hex(), cr)
			}
		}

		for _, pair := range []struct {
			name string
			fg   lipgloss.Color
			surf lipgloss.Color
			min  float64
		}{
			{"TabActive", pal.brand, pal.surfaceTab, 5.0},
			{"KeyCapAccent", pal.keyCapAccFg, pal.surfaceKeyAcc, 5.0},
			{"PillAction", pal.pillActionFg, pal.surfaceAction, 5.0},
			{"PillSoftOK", pal.success, pal.surfaceOK, 4.6},
			{"PillSoftWarn", pal.warning, pal.surfaceWarn, 4.6},
			{"PillSoftDanger", pal.danger, pal.surfaceDanger, 4.6},
		} {
			fg := mustHexRGB(string(pair.fg))
			sf := mustHexRGB(string(pair.surf))
			if cr := contrastRatio(fg, sf); cr < pair.min {
				t.Errorf("light theme=%s %s (%s on %s) = %.2f < %.1f", thName, pair.name, fg.hex(), sf.hex(), cr, pair.min)
			}
		}
	}
}

func TestASCIIFilterIconEmptyAndMonoRenderKeyHintBoldNotReverse(t *testing.T) {
	if got := ASCIIIcons().Filter; got != "" {
		t.Fatalf("ASCIIIcons().Filter = %q, want empty string", got)
	}
	if got := IconPrefix(ASCIIIcons().Filter, "Filter:"); got != "Filter:" {
		t.Fatalf("IconPrefix(ASCIIIcons().Filter, \"Filter:\") = %q, want \"Filter:\"", got)
	}

	mono := NewTheme(ModeMono)
	plainHint := mono.RenderKeyHint("r", "retry", false)
	accentHint := mono.RenderKeyHint("a", "approve", true)
	if ansi.Strip(plainHint) != "[r] retry" || ansi.Strip(accentHint) != "[a] approve" {
		t.Fatalf("unexpected stripped ModeMono key hints: plain=%q accent=%q", ansi.Strip(plainHint), ansi.Strip(accentHint))
	}
	if strings.Contains(plainHint, "\x1b[7m") || strings.Contains(accentHint, "\x1b[7m") {
		t.Fatalf("ModeMono RenderKeyHint must never use Reverse SGR: plain=%q accent=%q", plainHint, accentHint)
	}
	// Verify Bold is applied on [key] (and accent label) when lipgloss renders bold style.
	boldSample := mono.Bold.Render("[r]")
	if !strings.HasPrefix(plainHint, boldSample) {
		t.Fatalf("expected ModeMono RenderKeyHint keycap to use Bold style: got %q want prefix %q", plainHint, boldSample)
	}
	boldAccLbl := mono.Bold.Render("approve")
	if !strings.HasSuffix(accentHint, boldAccLbl) {
		t.Fatalf("expected ModeMono accent label to use Bold style: got %q want suffix %q", accentHint, boldAccLbl)
	}

	// ModeASCII must emit zero ANSI escapes.
	asciiHint := NewTheme(ModeASCII).RenderKeyHint("r", "retry", true)
	if asciiHint != "[r] retry" {
		t.Fatalf("ModeASCII RenderKeyHint = %q, want \"[r] retry\"", asciiHint)
	}
}

func TestTaskModalCancelledPrecedenceAndLastActivePhaseStepper(t *testing.T) {
	theme := NewTheme(ModeColor)
	tm := newTaskModalState(1, TaskRequest{Kind: TaskAdopt, Title: "Adopt Arc"}, nil, nil)
	tm.applyEvent(TaskEvent{Phase: PhasePrepare, StatusLine: "Preparing"}, false, false)
	tm.applyEvent(TaskEvent{Phase: PhaseInstall, StatusLine: "Installing", LogLines: []string{"==> Downloading", "==> Installing"}}, false, false)
	tm.cancelRequested = true
	tm.applyEvent(TaskEvent{
		Phase: PhaseCancelled,
		Done: &TaskOutcome{
			Kind: TaskAdopt,
			Err:  context.Canceled, // Non-nil error on cancel must NOT trigger failed path!
		},
	}, false, false)

	// 1. Compact render: amber cancel status, default "Cancelled", "Cancelled in Xs · 2 log lines", no [y] Copy error, stepper marks Install.
	compact, compactHits := RenderTaskModal(tm, theme, 120, 34)
	compactPlain := ansi.Strip(compact)
	if !strings.Contains(compactPlain, "Cancelled") {
		t.Fatalf("expected default summary 'Cancelled':\n%s", compactPlain)
	}
	if !strings.Contains(compactPlain, "Cancelled in ") || !strings.Contains(compactPlain, "2 log lines") {
		t.Fatalf("expected 'Cancelled in Xs · 2 log lines':\n%s", compactPlain)
	}
	if strings.Contains(compactPlain, "Copy error") || strings.Contains(compactPlain, "Failed in") || strings.Contains(compactPlain, "Adoption complete") {
		t.Fatalf("cancelled modal leaked failure/completion text:\n%s", compactPlain)
	}
	if !strings.Contains(compactPlain, "△ Install") {
		t.Fatalf("expected stepper to mark lastActivePhase (Install) with △:\n%s", compactPlain)
	}
	for _, hb := range compactHits {
		if hb.ID == "task:copy" {
			t.Fatalf("cancelled modal must NOT expose task:copy HitBox: %+v", compactHits)
		}
	}

	// 2. Pressing 'y' on cancelled modal must be a no-op (never copies context.Canceled).
	if act, _ := tm.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}, 34); act != taskActionNone {
		t.Fatalf("expected 'y' on cancelled task to be no-op, got %v", act)
	}

	// 3. Expanded cancelled modal: shows △ Cancelled header (NOT Error:).
	tm.expanded = true
	expBox, _ := RenderTaskModal(tm, theme, 120, 34)
	expPlain := ansi.Strip(expBox)
	if strings.Contains(expPlain, "Error:") || !strings.Contains(expPlain, "Cancelled") {
		t.Fatalf("expanded cancelled modal must show Cancelled header, not Error::\n%s", expPlain)
	}

	// 4. Failed task marks actual lastActivePhase (Fetch) in stepper rather than always Verify.
	failTM := newTaskModalState(2, TaskRequest{Kind: TaskUpgrade, Title: "Upgrade Cursor"}, nil, nil)
	failTM.applyEvent(TaskEvent{Phase: PhaseFetch, StatusLine: "Fetching"}, false, false)
	failTM.applyEvent(TaskEvent{
		Phase: PhaseFailed,
		Done:  &TaskOutcome{Kind: TaskUpgrade, Err: errors.New("network timeout")},
	}, false, false)
	stepper := ansi.Strip(renderTaskStepper(failTM, 60, theme))
	if !strings.Contains(stepper, "✗ Fetch") || strings.Contains(stepper, "✗ Verify") {
		t.Fatalf("expected failed stepper to mark '✗ Fetch', got %q", stepper)
	}
}

func TestTaskModalEmptyPasswordGuardAndClearOnTyping(t *testing.T) {
	var sent int
	tm := newTaskModalState(1, TaskRequest{Kind: TaskAdopt, Title: "Adopt Arc"}, &TaskHandle{
		SendAuth: func(AuthResponse) { sent++ },
	}, nil)
	tm.applyEvent(TaskEvent{
		Phase:    PhaseAuth,
		NeedAuth: &AuthPromptReq{Mode: AuthPassword, Reason: "Adopting Arc"},
	}, false, false)

	// Empty Enter must set HintText and refuse submission.
	act, _ := tm.handleKey(tea.KeyMsg{Type: tea.KeyEnter}, 34)
	if act != taskActionNone || sent != 0 || tm.needAuth.Mode != AuthPassword {
		t.Fatalf("empty Enter must not submit (act=%v sent=%d mode=%v)", act, sent, tm.needAuth.Mode)
	}
	if tm.needAuth.HintText != "Enter password first" {
		t.Fatalf("expected HintText='Enter password first', got %q", tm.needAuth.HintText)
	}
	box, _ := RenderTaskModal(tm, NewTheme(ModeColor), 120, 34)
	if !strings.Contains(ansi.Strip(box), "Enter password first") {
		t.Fatalf("expected empty-password hint rendered in AuthBox:\n%s", ansi.Strip(box))
	}

	// Typing clears HintText immediately.
	tm.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}}, 34)
	if tm.needAuth.HintText != "" {
		t.Fatalf("expected HintText cleared on typing, got %q", tm.needAuth.HintText)
	}

	// Non-empty Enter submits cleanly.
	tm.handleKey(tea.KeyMsg{Type: tea.KeyEnter}, 34)
	if sent != 1 || tm.needAuth.Mode != AuthVerifying {
		t.Fatalf("expected non-empty Enter to submit and enter AuthVerifying (sent=%d mode=%v)", sent, tm.needAuth.Mode)
	}
}

func TestTaskModalUninterruptibleLockedPillAndGuardPrefix(t *testing.T) {
	tm := newTaskModalState(1, TaskRequest{Kind: TaskRollback, Title: "Offline Rollback"}, nil, nil)
	tm.applyEvent(TaskEvent{
		Phase:           PhaseInstall,
		StatusLine:      "Restoring APFS snapshot",
		Uninterruptible: true,
	}, false, false)

	// Initial render shows LOCKED pill + cannot cancel in footer and exact rollback banner in infoRow.
	box, _ := RenderTaskModal(tm, NewTheme(ModeColor), 120, 34)
	plain := ansi.Strip(box)
	for _, want := range []string{"Completing rollback safely — do not interrupt", "LOCKED", "cannot cancel"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("uninterruptible modal missing %q:\n%s", want, plain)
		}
	}

	// Pressing Ctrl+C prefixes "Locked — " while preserving exact rollback warning string.
	tm.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC}, 34)
	if !strings.HasPrefix(tm.guardNotice, "Locked — ") || !strings.Contains(tm.guardNotice, "Completing rollback safely — do not interrupt") {
		t.Fatalf("unexpected guardNotice after Ctrl+C: %q", tm.guardNotice)
	}
	box2, _ := RenderTaskModal(tm, NewTheme(ModeColor), 120, 34)
	plain2 := ansi.Strip(box2)
	if !strings.Contains(plain2, "Locked — Completing rollback safely — do not interrupt") {
		t.Fatalf("expected prefixed guardNotice rendered without clipping:\n%s", plain2)
	}
}

func TestTaskModalErrorWrapScrollSyncScrollRangeCopyNoticeAndUnpinGuard(t *testing.T) {
	theme := NewTheme(ModeColor)
	longErr := strings.Repeat("checksum verification failed for archive segment ", 6)
	logs := make([]string, 40)
	for i := range logs {
		logs[i] = fmt.Sprintf("log-line-%02d", i+1)
	}

	tm := newTaskModalState(1, TaskRequest{Kind: TaskUpgrade, Title: "Upgrade Cursor"}, nil, nil)
	tm.applyEvent(TaskEvent{
		Phase:    PhaseFailed,
		LogLines: logs,
		Done:     &TaskOutcome{Kind: TaskUpgrade, Err: errors.New(longErr)},
	}, false, false)
	tm.setCopyFeedback("Copied error to clipboard", false)

	// Render expanded modal -> Error wraps up to 3 lines, scroll range prepended in meta, copyNotice rendered inline.
	expBox, _ := RenderTaskModal(tm, theme, 90, 24)
	expPlain := ansi.Strip(expBox)
	if !strings.Contains(expPlain, "Copied error to clipboard") {
		t.Fatalf("expected inline copyNotice in expanded task modal:\n%s", expPlain)
	}
	if !strings.Contains(expPlain, "/40") {
		t.Fatalf("expected prependScrollRange ('.../40') in expanded modal meta:\n%s", expPlain)
	}
	if !strings.Contains(expPlain, "log-line-40") {
		t.Fatalf("expected followTail to display final log line:\n%s", expPlain)
	}

	// Verify scroll sync: scrolling to top with 'g' then down with 'G' uses the exact rendered logViewH.
	tm.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}}, 24)
	if tm.logScroll != 0 {
		t.Fatalf("expected 'g' to scroll to 0, got %d", tm.logScroll)
	}
	topBox, _ := RenderTaskModal(tm, theme, 90, 24)
	if !strings.Contains(ansi.Strip(topBox), "1-") || !strings.Contains(ansi.Strip(topBox), "log-line-01") {
		t.Fatalf("expected top scroll range and log-line-01:\n%s", ansi.Strip(topBox))
	}
	tm.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}}, 24)
	botBox, _ := RenderTaskModal(tm, theme, 90, 24)
	if !strings.Contains(ansi.Strip(botBox), "log-line-40") {
		t.Fatalf("expected 'G' to reach final log-line-40 using synced logViewH:\n%s", ansi.Strip(botBox))
	}

	// Verify compact mode also renders copyNotice inline.
	tm.expanded = false
	tm.setCopyFeedback("Copy failed", true)
	compBox, _ := RenderTaskModal(tm, theme, 90, 24)
	if !strings.Contains(ansi.Strip(compBox), "Copy failed") {
		t.Fatalf("expected inline copyNotice in compact mode:\n%s", ansi.Strip(compBox))
	}

	// Verify [r] guard on TaskUnpin aligns with t.phase != PhaseFailed (failed unpin retries TaskUnpin, not RetryStepID).
	unpinFail := newTaskModalState(2, TaskRequest{Kind: TaskUnpin, UnpinTokens: []string{"node"}}, nil, nil)
	unpinFail.phase = PhaseFailed
	unpinFail.done = &TaskOutcome{Kind: TaskUnpin, RetryStepID: "brew-upgrade"}
	act, arg := unpinFail.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}, 30)
	if act != taskActionRetry || arg != "" {
		t.Fatalf("expected failed TaskUnpin [r] to return taskActionRetry (not taskActionRetryStep), got (%v, %q)", act, arg)
	}
}
