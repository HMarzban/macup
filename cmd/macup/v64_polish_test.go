package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

var polishANSIRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func stripPolishANSI(s string) string { return polishANSIRe.ReplaceAllString(s, "") }

func writePromptingFakeSudo(t *testing.T, body string) (string, string) {
	t.Helper()
	return writeFakeSudoScript(t, `
if [ "$1" = "-n" ] && [ "$2" = "true" ]; then exit 1; fi
if [ "$1" = "-S" ]; then
`+body+`
fi
exit 1
`)
}

func TestV64PolishLiveAuthRunStartClockResetAndElapsedClamp(t *testing.T) {
	theme := ui.NewThemeWithIcons(ui.ModeColor, ui.IconNerd)
	stepA := &engine.Step{ID: "brew-update", ShortName: "Homebrew", Name: "Homebrew update", Lane: state.LaneBrew}
	authEvCh := make(chan ui.LiveAuthEvent, 4)
	tm := ui.NewTUIModel(ui.TUIConfig{
		Theme:      theme,
		Steps:      []*engine.Step{stepA},
		RunStart:   time.Now().Add(-47 * time.Second),
		AuthEvents: authEvCh,
		Width:      120,
		Height:     32,
	})

	authEvCh <- ui.LiveAuthEvent{Prompt: &ui.AuthPromptReq{Mode: ui.AuthPassword, Reason: "Admin access", Attempt: 1}}
	var mod tea.Model = tm
	var nextAuthCmd tea.Cmd
	for _, msg := range runBatchNonBlocking(tm.Init()) {
		var c tea.Cmd
		mod, c = mod.Update(msg)
		if strings.Contains(stripPolishANSI(mod.(ui.TUIModel).View()), "Password:") && c != nil && nextAuthCmd == nil {
			nextAuthCmd = c
		}
	}
	if nextAuthCmd == nil {
		t.Fatal("expected re-subscription cmd after upfront auth prompt")
	}
	vAuth := stripPolishANSI(mod.(ui.TUIModel).View())
	if strings.Contains(vAuth, "47s") || strings.Contains(vAuth, "46s") || !strings.Contains(vAuth, "0s") {
		t.Fatalf("elapsed must clamp to 0s during upfront auth, got:\n%s", vAuth)
	}

	authEvCh <- ui.LiveAuthEvent{RunStart: time.Now()}
	close(authEvCh)
	mod, _ = mod.Update(nextAuthCmd())
	vAfter := stripPolishANSI(mod.(ui.TUIModel).View())
	if strings.Contains(vAfter, "Password:") || strings.Contains(vAfter, "47s") || strings.Contains(vAfter, "46s") {
		t.Fatalf("LiveAuthEvent{RunStart} must dismiss auth and reset elapsed clock:\n%s", vAfter)
	}

	// Host startRun: recaptures RunStart after upfront auth and never flashes bogus AuthVerifying.
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	cfg.AutoSnapshot, cfg.Notify, cfg.PAMDir = false, false, t.TempDir()
	sudoBin, _ := writePromptingFakeSudo(t, `  sleep 0.12
  printf '%s\n' "`+runner.SudoAuthSentinel+`" >&2
  IFS= read -r pw || exit 1
  [ "$pw" = "ok" ] && exit 0
  exit 1`)
	var engineRunStart time.Time
	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII)})
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.buildSteps = func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "brew-upgrade", ShortName: "Brew", NeedsSudo: true}}, nil
	}
	h.newSudoManager = func(pamDir string, brewSudoReset, preferTouchID, ascii bool) *runner.SudoManager {
		sm := runner.NewSudoManager(pamDir, brewSudoReset, preferTouchID, ascii)
		sm.SetExecPathForTesting(sudoBin)
		return sm
	}
	h.executeEngine = func(_ context.Context, opts engine.Options) *state.RunRecord {
		engineRunStart = opts.RunStart
		return &state.RunRecord{Version: "6.4.0", Result: "ok", Steps: []state.StepRecord{{ID: "brew-upgrade", Status: state.StatusOK}}}
	}

	sess, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatalf("startRun: %v", err)
	}
	var gotRunStart time.Time
	var sawFirst bool
	var firstMode ui.AuthPromptMode
	for ev := range sess.AuthEvents {
		if ev.Prompt != nil {
			if !sawFirst {
				sawFirst, firstMode = true, ev.Prompt.Mode
			}
			if ev.Prompt.Mode == ui.AuthPassword {
				sess.SendAuth(ui.AuthResponse{Password: []byte("ok")})
			}
		}
		if !ev.RunStart.IsZero() {
			gotRunStart = ev.RunStart
		}
	}
	<-sess.ReadyCh
	<-sess.EngDone

	if !sawFirst || firstMode != ui.AuthPassword {
		t.Fatalf("expected AuthPassword first without bogus AuthVerifying flash, got saw=%v mode=%v", sawFirst, firstMode)
	}
	if gotRunStart.IsZero() || !gotRunStart.After(sess.RunStart) || !engineRunStart.Equal(gotRunStart) {
		t.Fatalf("RunStart mismatch: initial=%v emitted=%v engine=%v", sess.RunStart, gotRunStart, engineRunStart)
	}
}

func TestV64PolishMidRunStepTimeoutDismissesAuthWithoutDeadlock(t *testing.T) {
	sudoBin, _ := writePromptingFakeSudo(t, `  printf '%s\n' "`+runner.SudoAuthSentinel+`" >&2
  IFS= read -r pw || exit 1
  exit 1`)
	pamEmpty := t.TempDir()
	sm := runner.NewSudoManager(pamEmpty, false, false, false)
	sm.SetExecPathForTesting(sudoBin)

	var capturedReason string
	sm.SetInTUIAuth(make(chan struct{}), func(_ context.Context, reason string) bool {
		capturedReason = reason
		return false
	})
	_ = sm.RefreshIfNeeded(context.Background(), nil)
	if capturedReason != "Administrator access is needed to continue" {
		t.Fatalf("unexpected RefreshIfNeeded reason: %q", capturedReason)
	}
	sm.SetInTUIAuth(nil, nil)

	authEvents := make(chan ui.LiveAuthEvent, 1)
	authRespCh := make(chan ui.AuthResponse, 2)
	tuiClosed := make(chan struct{})
	defer close(tuiClosed)

	var mu sync.Mutex
	var events []ui.LiveAuthEvent
	doneRd := make(chan struct{})
	go func() {
		defer close(doneRd)
		for ev := range authEvents {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		}
	}()

	stepCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	doneAuth := make(chan bool, 1)
	go func() {
		doneAuth <- runLiveInTUIAuth(stepCtx, tuiClosed, sm, "Sudo session expired — re-authenticate to continue", authEvents, authRespCh)
	}()
	select {
	case ok := <-doneAuth:
		if ok {
			t.Fatal("expected runLiveInTUIAuth == false on stepCtx timeout")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runLiveInTUIAuth deadlocked on stepCtx timeout")
	}

	latePW := []byte("top-secret-pw")
	authRespCh <- ui.AuthResponse{Password: latePW}
	drainAuthRespCh(authRespCh)
	for i, b := range latePW {
		if b != 0 {
			t.Fatalf("expected latePW[%d] zeroed, got %d", i, b)
		}
	}
	close(authEvents)
	<-doneRd

	mu.Lock()
	defer mu.Unlock()
	if len(events) < 2 || events[0].Prompt == nil || events[0].Prompt.Mode != ui.AuthPassword || events[len(events)-1].Prompt != nil {
		t.Fatalf("expected [AuthPassword ... nil dismissal], got %+v", events)
	}

	failSudo, _ := writePromptingFakeSudo(t, `  exit 1`)
	smFail := runner.NewSudoManager(pamEmpty, false, false, false)
	smFail.SetExecPathForTesting(failSudo)
	err := runUpfrontTaskAuth(context.Background(), smFail, nil, nil, "Admin", nil, make(chan ui.AuthResponse, 1))
	wantErr := "Administrator authentication failed (incorrect password or cancelled)"
	if err == nil || err.Error() != wantErr {
		t.Fatalf("runUpfrontTaskAuth err = %v, want %q", err, wantErr)
	}
}

func TestV64PolishBrewSudoResetSkipsLockDropAndPreservesHostState(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	cfg.BrewSudoReset, cfg.AutoSnapshot, cfg.Notify, cfg.PAMDir = true, false, false, t.TempDir()
	sudoBin, callsLog := writeFakeSudoScript(t, `exit 1`)

	smDirect := runner.NewSudoManager(cfg.PAMDir, true, false, false)
	smDirect.SetExecPathForTesting(sudoBin)
	if runLiveInTUIAuth(context.Background(), make(chan struct{}), smDirect, "Admin", make(chan ui.LiveAuthEvent, 2), make(chan ui.AuthResponse, 1)) {
		t.Fatal("runLiveInTUIAuth must return false when BrewSudoReset is true")
	}

	var lockHeldInEngine bool
	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII)})
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.buildSteps = func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "brew-upgrade", ShortName: "Brew", NeedsSudo: true}}, nil
	}
	h.newSudoManager = func(pamDir string, brewSudoReset, preferTouchID, ascii bool) *runner.SudoManager {
		sm := runner.NewSudoManager(pamDir, brewSudoReset, preferTouchID, ascii)
		sm.SetExecPathForTesting(sudoBin)
		return sm
	}
	h.executeEngine = func(context.Context, engine.Options) *state.RunRecord {
		if lk, err := store.AcquireLock(); err == nil {
			lk.Release()
		} else {
			lockHeldInEngine = true
		}
		return &state.RunRecord{Version: "6.4.0", Result: "ok", Steps: []state.StepRecord{{ID: "brew-upgrade", Status: state.StatusOK}}}
	}

	sess, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatalf("startRun with BrewSudoReset: %v", err)
	}
	promptCount := 0
	for ev := range sess.AuthEvents {
		if ev.Prompt != nil {
			promptCount++
		}
	}
	<-sess.ReadyCh
	<-sess.EngDone
	if !lockHeldInEngine || promptCount != 0 || strings.Contains(readFileText(callsLog), "-S") {
		t.Fatalf("BrewSudoReset violated: lockHeld=%v prompts=%d calls=%q", lockHeldInEngine, promptCount, readFileText(callsLog))
	}

	// Post-auth lock failure preserves hadLiveSession & lastLiveRec while toast strips prefix.
	cfg2, store2, _, _ := newIsolatedRuntimeFixture(t)
	cfg2.PAMDir = t.TempDir()
	sudoOK, _ := writePromptingFakeSudo(t, `  printf '%s\n' "`+runner.SudoAuthSentinel+`" >&2
  IFS= read -r pw || exit 1
  exit 0`)
	prevRec := &state.RunRecord{Version: "6.4.0", Result: "ok"}
	h2 := newUnifiedTUIHost(cfg2, store2, runner.NewExecRunner(nil), nil, unifiedTUIOptions{InitialReport: prevRec, Mode: ui.ModeASCII, Theme: ui.NewTheme(ui.ModeASCII)})
	h2.lastLiveRec = prevRec
	h2.loadConfig = func() (*config.Config, error) { return cfg2, nil }
	h2.buildSteps = h.buildSteps
	h2.newSudoManager = func(pamDir string, brewSudoReset, preferTouchID, ascii bool) *runner.SudoManager {
		sm := runner.NewSudoManager(pamDir, brewSudoReset, preferTouchID, ascii)
		sm.SetExecPathForTesting(sudoOK)
		return sm
	}
	sess2, err := h2.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatalf("startRun #2: %v", err)
	}
	var stolenLock *state.Lock
	for ev := range sess2.AuthEvents {
		if ev.Prompt != nil && ev.Prompt.Mode == ui.AuthPassword {
			stolenLock, err = store2.AcquireLock()
			if err != nil {
				t.Fatalf("expected lock released during upfront auth: %v", err)
			}
			sess2.SendAuth(ui.AuthResponse{Password: []byte("ok")})
		}
	}
	defer func() {
		if stolenLock != nil {
			stolenLock.Release()
		}
	}()
	startFailErr := <-sess2.StartFailed
	<-sess2.EngDone
	if !errors.Is(startFailErr, errLockContention) {
		t.Fatalf("expected errors.Is(err, errLockContention), got %v", startFailErr)
	}
	h2.mu.Lock()
	if h2.hadLiveSession || h2.lastLiveRec != prevRec {
		h2.mu.Unlock()
		t.Fatalf("post-auth lock failure must preserve hadLiveSession=false and lastLiveRec")
	}
	h2.mu.Unlock()

	tmToast := ui.NewTUIModel(ui.TUIConfig{Theme: ui.NewTheme(ui.ModeASCII), InitialReport: prevRec, Width: 110, Height: 30})
	var tmod tea.Model = tmToast
	tmod, _ = tmod.Update(ui.RunStartFailedMsg{Seq: tmToast.RunSeq(), Err: fmt.Errorf("%w: another macup run is active", errLockContention)})
	tv := stripPolishANSI(tmod.(ui.TUIModel).View())
	if strings.Contains(tv, "macup lock contention:") || !strings.Contains(tv, "another macup run is active") {
		t.Fatalf("expected lock contention prefix stripped in toast:\n%s", tv)
	}
}

func TestV64PolishLiveAuthEmptyPasswordGuardAndLiveDAGCopy(t *testing.T) {
	theme := ui.NewThemeWithIcons(ui.ModeColor, ui.IconNerd)
	stepA := &engine.Step{ID: "brew-update", ShortName: "Homebrew", Name: "Homebrew update", Lane: state.LaneBrew}
	authEvCh := make(chan ui.LiveAuthEvent, 2)
	authEvCh <- ui.LiveAuthEvent{Prompt: &ui.AuthPromptReq{Mode: ui.AuthPassword, Reason: "Admin access", Attempt: 1}}

	sentCount := 0
	tm := ui.NewTUIModel(ui.TUIConfig{
		Theme:      theme,
		Steps:      []*engine.Step{stepA},
		AuthEvents: authEvCh,
		SendAuth:   func(resp ui.AuthResponse) { clear(resp.Password); sentCount++ },
		Width:      110,
		Height:     30,
	})
	var mod tea.Model = tm
	for _, msg := range runBatchNonBlocking(tm.Init()) {
		mod, _ = mod.Update(msg)
	}

	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if sentCount != 0 || !strings.Contains(stripPolishANSI(mod.(ui.TUIModel).View()), "Enter password first") {
		t.Fatalf("empty Enter must show HintText without submitting (sent=%d)", sentCount)
	}

	vLines := strings.Split(stripPolishANSI(mod.(ui.TUIModel).View()), "\n")
	clickX, clickY := -1, -1
	for y, ln := range vLines {
		if idx := strings.Index(ln, "Authenticate"); idx >= 0 {
			clickX, clickY = idx+2, y
			break
		}
	}
	if clickX < 0 {
		t.Fatalf("could not locate Authenticate button:\n%s", strings.Join(vLines, "\n"))
	}
	mod, _ = mod.Update(tea.MouseMsg{X: clickX, Y: clickY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if sentCount != 0 {
		t.Fatalf("empty mouse click on Authenticate must not submit (sent=%d)", sentCount)
	}

	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if strings.Contains(stripPolishANSI(mod.(ui.TUIModel).View()), "Enter password first") {
		t.Fatal("typing password must clear HintText")
	}
	mod, _ = mod.Update(tea.MouseMsg{X: clickX, Y: clickY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if sentCount != 1 {
		t.Fatalf("non-empty mouse click on Authenticate must submit, sent=%d", sentCount)
	}

	tmNorm := ui.NewTUIModel(ui.TUIConfig{Theme: ui.NewTheme(ui.ModeASCII), Steps: []*engine.Step{stepA}, Cancel: func() {}, Width: 100, Height: 28})
	vNorm := stripPolishANSI(tmNorm.View())
	if !strings.Contains(vNorm, "Update progress") || strings.Contains(vNorm, "DAG Execution") || !strings.Contains(vNorm, "[p] stay open") || !strings.Contains(vNorm, "drawer") {
		t.Fatalf("unexpected live DAG view:\n%s", vNorm)
	}
	var mNorm tea.Model = tmNorm
	mNorm, _ = mNorm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	vConf := stripPolishANSI(mNorm.(ui.TUIModel).View())
	if !strings.Contains(vConf, "y/Ctrl+C") || !strings.Contains(vConf, "stop") || !strings.Contains(vConf, "Esc") || !strings.Contains(vConf, "continue") {
		t.Fatalf("expected keycap confirmCancel footer:\n%s", vConf)
	}

	tmDry := ui.NewTUIModel(ui.TUIConfig{Theme: ui.NewTheme(ui.ModeASCII), Steps: []*engine.Step{stepA}, DryRun: true, Width: 100, Height: 28})
	if vDry := stripPolishANSI(tmDry.View()); !strings.Contains(vDry, "Checking updates") {
		t.Fatalf("expected 'Checking updates' title on dry-run:\n%s", vDry)
	}
}

func TestV64PolishAdoptAndUpgradeCancelStateSafety(t *testing.T) {
	baseEnv := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})

	t.Run("single_upfront_auth_cancel_leaves_status_empty", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		cfg.PAMDir = t.TempDir()
		sudoBin, _ := writePromptingFakeSudo(t, `  printf '%s\n' "`+runner.SudoAuthSentinel+`" >&2
  IFS= read -r pw || exit 1
  exit 1`)
		sm := runner.NewSudoManager(cfg.PAMDir, false, false, false)
		sm.SetExecPathForTesting(sudoBin)
		brewBin, _ := writeFakeBrew(t, `exit 0`)
		cat := &providers.Brew7Catalog{Casks: map[string]providers.Brew7CaskMeta{"zoom": {Token: "zoom", PureAppSafe: false, NeedsSudo: true}}}
		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, execRunner: baseEnv, appSys: newStubAppSystem(t, nil),
			brew: &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}, sudoMgr: sm, catalog: cat,
		}, nil, ui.NewTheme(ui.ModeASCII))
		handle, err := starter(context.Background(), ui.TaskRequest{
			Kind: ui.TaskAdopt, Title: "Adopt Zoom",
			Targets: []ui.AdoptTarget{{AppName: "Zoom", Cask: "zoom", Path: filepath.Join(t.TempDir(), "zoom.us.app")}},
		})
		if err != nil {
			t.Fatalf("StartTask: %v", err)
		}
		var phase ui.TaskPhase
		var out *ui.TaskOutcome
		for ev := range handle.Events {
			if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
				handle.SendAuth(ui.AuthResponse{Cancelled: true})
			}
			if ev.Done != nil {
				phase, out = ev.Phase, ev.Done
			}
		}
		<-handle.Done
		if phase != ui.PhaseCancelled || out == nil || out.Adopt == nil || out.Adopt.Outcome.Status != "" {
			t.Fatalf("expected PhaseCancelled with empty Outcome.Status, got phase=%v out=%+v", phase, out)
		}
	})

	t.Run("single_late_cancel_reconciles_and_midflight_cancel_clears_status", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		app1 := filepath.Join(t.TempDir(), "Alpha.app")
		if err := os.MkdirAll(filepath.Join(app1, "Contents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := store.SavePending(&state.PendingStatus{
			CheckedAt: time.Now(), TotalPending: 1,
			Entries: []state.PendingEntry{{Kind: "cask", Name: "alpha", Version: "2.0"}},
		}); err != nil {
			t.Fatal(err)
		}

		// Trigger ctx cancel right after adoptSingleCask returns AdoptStatusAdopted (on 2nd DetectRunningApps call).
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var detectN atomic.Int32
		appSys := newStubAppSystem(t, func(o *stubAppOpts) {
			o.psComm = func(context.Context) (string, error) {
				if detectN.Add(1) >= 2 {
					cancel()
				}
				return "", nil
			}
		})
		brewBin, _ := writeFakeBrew(t, `echo "==> Adopted alpha"; exit 0`)
		cat := &providers.Brew7Catalog{Casks: map[string]providers.Brew7CaskMeta{"alpha": {Token: "alpha", PureAppSafe: true}}}
		starter := startReportTask(execActionBase{
			cfg: cfg, store: store, execRunner: baseEnv, appSys: appSys,
			brew: &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}, catalog: cat,
		}, nil, ui.NewTheme(ui.ModeASCII))
		out, evs, _ := runTaskToOutcome(t, starter, ctx, ui.TaskRequest{
			Kind: ui.TaskAdopt, Title: "Adopt Alpha",
			Targets: []ui.AdoptTarget{{AppName: "Alpha", Cask: "alpha", Path: app1}},
		})
		lastPhase := evs[len(evs)-1].Phase
		if lastPhase != ui.PhaseCancelled || out.Adopt == nil || out.Adopt.Outcome.Status != ui.AdoptStatusAdopted {
			t.Fatalf("late-cancel race must reconcile Adopted status with PhaseCancelled, got phase=%v out=%+v", lastPhase, out)
		}
		if pending, err := store.LoadPending(); err != nil || pending.TotalPending != 0 {
			t.Fatalf("late-cancel race must reconcile pending.json to 0, err=%v pending=%+v", err, pending)
		}

		// Mid-flight cancel clears Outcome.Status to "".
		slowBrew, _ := writeFakeBrew(t, `echo "==> Slow adopt"; sleep 10; exit 1`)
		ctx2, cancel2 := context.WithCancel(context.Background())
		defer cancel2()
		starter2 := startReportTask(execActionBase{
			cfg: cfg, store: store, execRunner: baseEnv, appSys: newStubAppSystem(t, nil),
			brew: &providers.BrewEnv{Bin: slowBrew, Prefix: filepath.Dir(slowBrew)}, catalog: cat,
		}, nil, ui.NewTheme(ui.ModeASCII))
		h2, err := starter2(ctx2, ui.TaskRequest{Kind: ui.TaskAdopt, Title: "Adopt Alpha", Targets: []ui.AdoptTarget{{AppName: "Alpha", Cask: "alpha", Path: app1}}})
		if err != nil {
			t.Fatalf("StartTask: %v", err)
		}
		var phase2 ui.TaskPhase
		var out2 *ui.TaskOutcome
		var sent atomic.Bool
		for ev := range h2.Events {
			for _, ln := range ev.LogLines {
				if strings.Contains(ln, "Slow adopt") && sent.CompareAndSwap(false, true) {
					cancel2()
				}
			}
			if ev.Done != nil {
				phase2, out2 = ev.Phase, ev.Done
			}
		}
		<-h2.Done
		if phase2 != ui.PhaseCancelled || out2 == nil || out2.Adopt == nil || out2.Adopt.Outcome.Status != "" {
			t.Fatalf("mid-flight single adopt cancel must clear Outcome.Status, got phase=%v out=%+v", phase2, out2)
		}
	})

	t.Run("batch_adopt_and_upgrade_partial_cancel", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		appDir := t.TempDir()
		apps := []string{filepath.Join(appDir, "Alpha.app"), filepath.Join(appDir, "Beta.app"), filepath.Join(appDir, "Gamma.app")}
		for _, a := range apps {
			if err := os.MkdirAll(filepath.Join(a, "Contents"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SavePending(&state.PendingStatus{
			CheckedAt: time.Now(), TotalPending: 2,
			Entries: []state.PendingEntry{{Kind: "cask", Name: "alpha", Version: "2.0"}, {Kind: "cask", Name: "beta", Version: "2.0"}},
		}); err != nil {
			t.Fatal(err)
		}
		brewPrefix := t.TempDir()
		if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7"), 0o755); err != nil {
			t.Fatal(err)
		}
		brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`
case "$*" in
  *--dry-run*) exit 0 ;;
  *alpha*) echo "==> Ok $*" ; exit 0 ;;
  *jq*) mkdir -p %q ; echo "==> Ok $*" ; exit 0 ;;
  *beta*|*git*) echo "==> CancelTrigger $*" ; sleep 10 ; exit 1 ;;
  *) exit 0 ;;
esac`, filepath.Join(brewPrefix, "Cellar", "jq", "1.8")))
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix}
		cat := &providers.Brew7Catalog{Casks: map[string]providers.Brew7CaskMeta{
			"alpha": {Token: "alpha", PureAppSafe: true},
			"beta":  {Token: "beta", PureAppSafe: true},
			"gamma": {Token: "gamma", PureAppSafe: true},
		}}
		starter := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: baseEnv, appSys: newStubAppSystem(t, nil), brew: brew, catalog: cat}, nil, ui.NewTheme(ui.ModeASCII))

		// Batch adopt: alpha succeeds, beta cancels, gamma unstarted.
		ctxA, cancelA := context.WithCancel(context.Background())
		defer cancelA()
		hA, err := starter(ctxA, ui.TaskRequest{
			Kind: ui.TaskAdopt, Title: "Approve 3 apps",
			Targets: []ui.AdoptTarget{
				{AppName: "Alpha", Cask: "alpha", Path: apps[0]},
				{AppName: "Beta", Cask: "beta", Path: apps[1]},
				{AppName: "Gamma", Cask: "gamma", Path: apps[2]},
			},
		})
		if err != nil {
			t.Fatalf("StartTask adopt: %v", err)
		}
		var phaseA ui.TaskPhase
		var outA *ui.TaskOutcome
		var trigA atomic.Bool
		for ev := range hA.Events {
			for _, ln := range ev.LogLines {
				if strings.Contains(ln, "CancelTrigger") && trigA.CompareAndSwap(false, true) {
					cancelA()
				}
			}
			if ev.Done != nil {
				phaseA, outA = ev.Phase, ev.Done
			}
		}
		<-hA.Done
		if phaseA != ui.PhaseCancelled || outA == nil || outA.BatchAdopt == nil ||
			len(outA.BatchAdopt.Adopted) != 1 || outA.BatchAdopt.Adopted[0] != "alpha" ||
			len(outA.BatchAdopt.Failed) != 0 || len(outA.BatchAdopt.Outcomes) != 1 {
			t.Fatalf("unexpected partial batch adopt result: phase=%v ba=%+v", phaseA, outA.BatchAdopt)
		}
		if pending, err := store.LoadPending(); err != nil || pending.TotalPending != 1 || pending.Entries[0].Name != "beta" {
			t.Fatalf("expected alpha reconciled and beta preserved, err=%v pending=%+v", err, pending)
		}

		// Batch upgrade: jq succeeds, git cancels -> bc.Failed must stay empty.
		ctxU, cancelU := context.WithCancel(context.Background())
		defer cancelU()
		hU, err := starter(ctxU, ui.TaskRequest{
			Kind: ui.TaskUpgrade, Title: "Apply 2 cached updates",
			CachedTargets: []ui.CachedUpgradeTarget{{Kind: "formula", Name: "jq"}, {Kind: "formula", Name: "git"}},
		})
		if err != nil {
			t.Fatalf("StartTask upgrade: %v", err)
		}
		var phaseU ui.TaskPhase
		var outU *ui.TaskOutcome
		var trigU atomic.Bool
		for ev := range hU.Events {
			for _, ln := range ev.LogLines {
				if strings.Contains(ln, "CancelTrigger") && trigU.CompareAndSwap(false, true) {
					cancelU()
				}
			}
			if ev.Done != nil {
				phaseU, outU = ev.Phase, ev.Done
			}
		}
		<-hU.Done
		if phaseU != ui.PhaseCancelled || outU == nil || outU.BatchCached == nil ||
			len(outU.BatchCached.Upgraded) != 1 || outU.BatchCached.Upgraded[0].Name != "jq" ||
			len(outU.BatchCached.Failed) != 0 {
			t.Fatalf("unexpected partial batch upgrade result: phase=%v bc=%+v", phaseU, outU.BatchCached)
		}
	})
}

func TestV64PolishPumpSetProgressRedactsSecretsAndSanitizes(t *testing.T) {
	ch := make(chan ui.TaskEvent, 8)
	pump := newTaskEventPump(ch, true)
	secret := "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
	pump.SetProgress(ui.PhaseFetch, 1, 2, "\x1b[31m"+secret+"\x1b[0m", "token="+secret+" \x1b[32mfetching\x1b[0m")
	pump.Stop()
	close(ch)

	var got ui.TaskEvent
	for ev := range ch {
		if ev.StatusLine != "" || ev.ItemLabel != "" {
			got = ev
		}
	}
	if strings.Contains(got.ItemLabel, secret) || strings.Contains(got.StatusLine, secret) ||
		strings.Contains(got.ItemLabel, "\x1b") || strings.Contains(got.StatusLine, "\x1b") {
		t.Fatalf("secret or ANSI leaked in SetProgress: label=%q status=%q", got.ItemLabel, got.StatusLine)
	}
}

func TestV64PolishMultiStepRetryAdvancesProgressAndCancelKeepsCompletedOnly(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	steps := []*engine.Step{
		{ID: "step-a", ShortName: "Step A", Name: "Step A", Lane: state.LaneBrew, Run: func(ctx context.Context, sc *engine.StepContext) {
			sc.SetActivity("working on A")
			time.Sleep(60 * time.Millisecond)
			sc.OK("A ok")
		}},
		{ID: "step-b", ShortName: "Step B", Name: "Step B", Lane: state.LaneToolchains, Run: func(ctx context.Context, sc *engine.StepContext) {
			sc.SetActivity("working on B")
			time.Sleep(60 * time.Millisecond)
			sc.OK("B ok")
		}},
	}
	base := execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner(nil)}
	starter := startReportTask(base, steps, ui.NewTheme(ui.ModeASCII))
	out, events, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
		Kind: ui.TaskRetry, Title: "Retry 2 steps", StepIDs: []string{"step-a", "step-b"}, DryRun: true,
	})
	if out.Err != nil || out.Retry == nil || len(out.Retry.Records) != 2 {
		t.Fatalf("expected 2 retry records, got %+v", out)
	}
	saw1, saw2 := false, false
	for _, ev := range events {
		if ev.ItemTotal == 2 && ev.ItemIndex == 1 {
			saw1 = true
		}
		if ev.ItemTotal == 2 && ev.ItemIndex == 2 {
			saw2 = true
		}
	}
	if !saw1 || !saw2 {
		t.Fatalf("expected multi-step retry progress 1/2 -> 2/2, got saw1=%v saw2=%v", saw1, saw2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stepsCancel := []*engine.Step{
		{ID: "step-a", ShortName: "Step A", Lane: state.LaneBrew, Run: func(ctx context.Context, sc *engine.StepContext) { sc.OK("A done") }},
		{ID: "step-b", ShortName: "Step B", Lane: state.LaneToolchains, Run: func(ctx context.Context, sc *engine.StepContext) {
			cancel()
			<-ctx.Done()
			sc.Fail("interrupted")
		}},
	}
	outC, _, _ := runTaskToOutcome(t, startReportTask(base, stepsCancel, ui.NewTheme(ui.ModeASCII)), ctx, ui.TaskRequest{
		Kind: ui.TaskRetry, Title: "Retry 2 steps", StepIDs: []string{"step-a", "step-b"}, DryRun: true,
	})
	if !errors.Is(outC.Err, context.Canceled) || outC.Retry == nil || len(outC.Retry.Records) != 1 || outC.Retry.Records[0].ID != "step-a" {
		t.Fatalf("expected only cleanly completed step-a on cancel, got %+v", outC)
	}
}

func TestV64PolishAutopilotFlushTaskColorThemeParity(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	savePlan := func() {
		if err := store.SavePlan(&state.PrefetchPlan{
			SchemaVersion: 1, GeneratedAt: time.Now(), Fetched: map[string]bool{"formula:jq": true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	brewBin, _ := writeFakeBrew(t, `printf '==> Upgrading jq 1.7 → 1.8 ✔\n'; exit 0`)
	brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}
	r := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})

	savePlan()
	hColor, err := startAutopilotFlushTask(context.Background(), cfg, store, r, brew, nil, ui.NewThemeWithIcons(ui.ModeColor, ui.IconNerd))(context.Background(), collectCachedTargetsFromStore(store, brew))
	if err != nil {
		t.Fatalf("startAutopilotFlushTask(color): %v", err)
	}
	var colorLogs []string
	for ev := range hColor.Events {
		colorLogs = append(colorLogs, ev.LogLines...)
	}
	<-hColor.Done
	if joined := strings.Join(colorLogs, "\n"); !strings.Contains(joined, "→") || !strings.Contains(joined, "✔") {
		t.Fatalf("expected Color theme to preserve Unicode glyphs, got:\n%s", joined)
	}

	savePlan()
	hASCII, err := startAutopilotFlushTask(context.Background(), cfg, store, r, brew, nil)(context.Background(), collectCachedTargetsFromStore(store, brew))
	if err != nil {
		t.Fatalf("startAutopilotFlushTask(6-arg default): %v", err)
	}
	var asciiLogs []string
	for ev := range hASCII.Events {
		asciiLogs = append(asciiLogs, ev.LogLines...)
	}
	<-hASCII.Done
	if joined := strings.Join(asciiLogs, "\n"); strings.Contains(joined, "→") || strings.Contains(joined, "✔") {
		t.Fatalf("expected 6-arg default ASCII theme to sanitize Unicode glyphs, got:\n%s", joined)
	}
}
