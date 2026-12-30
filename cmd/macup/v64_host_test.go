package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func TestTUIModelInPlaceRelaunchLifecycle(t *testing.T) {
	theme := ui.NewThemeWithIcons(ui.ModeColor, ui.IconNerd)
	stepA := &engine.Step{ID: "brew-update", ShortName: "Homebrew", Name: "Homebrew update", Lane: state.LaneBrew}
	stepB := &engine.Step{ID: "rust", ShortName: "Rust", Name: "Rust toolchain", Lane: state.LaneToolchains}
	initialRec := &state.RunRecord{
		Version: "6.4.0",
		Start:   time.Now().Add(-2 * time.Hour),
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK}},
	}
	newLiveRec := &state.RunRecord{
		Version: "6.4.0",
		Start:   time.Now(),
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK}},
	}
	staleRec := &state.RunRecord{
		Version:  "6.4.0",
		Result:   "failed",
		Failures: []string{"stale run failure"},
	}

	var (
		startCalls   int
		lastReq      ui.LiveRunRequest
		authEvCh     chan ui.LiveAuthEvent
		authRespMu   sync.Mutex
		authResps    []ui.AuthResponse
		failNextRun  bool
		failRunError = errors.New("another macup instance is running")
	)

	tm := ui.NewTUIModel(ui.TUIConfig{
		Theme:         theme,
		InitialReport: initialRec,
		Width:         120,
		Height:        34,
		Actions:       ui.ReportActions{CanRelaunch: true, Standalone: true},
		LoadPicker: func(_ context.Context, dryRun bool) (ui.PickerData, error) {
			return ui.PickerData{
				Steps:  []*engine.Step{stepA, stepB},
				Est:    map[string]int{"brew-update": 5, "rust": 3},
				Host:   "test-mac",
				MacOS:  "15.4",
				DryRun: dryRun,
			}, nil
		},
		StartRun: func(_ context.Context, req ui.LiveRunRequest) (*ui.LiveRunSession, error) {
			startCalls++
			lastReq = req
			if failNextRun {
				return nil, failRunError
			}
			authEvCh = make(chan ui.LiveAuthEvent, 4)
			return &ui.LiveRunSession{
				Steps:      []*engine.Step{stepA, stepB},
				Selected:   req.Selected,
				Est:        map[string]int{"brew-update": 5, "rust": 3},
				Events:     make(chan engine.Event, 4),
				ReadyCh:    make(chan *state.RunRecord, 1),
				AuthEvents: authEvCh,
				SendAuth: func(resp ui.AuthResponse) {
					cp := ui.AuthResponse{Cancelled: resp.Cancelled}
					if len(resp.Password) > 0 {
						cp.Password = append([]byte(nil), resp.Password...)
						clear(resp.Password)
					}
					authRespMu.Lock()
					authResps = append(authResps, cp)
					authRespMu.Unlock()
				},
				DryRun:  req.DryRun,
				Actions: ui.ReportActions{CanRelaunch: true},
			}, nil
		},
	})

	if !tm.InReportPhase() || tm.LastLiveResult() != nil || tm.RunSeq() != 1 {
		t.Fatalf("initial state: report=%v lastLive=%v seq=%d", tm.InReportPhase(), tm.LastLiveResult(), tm.RunSeq())
	}

	var mod tea.Model = tm
	var cmd tea.Cmd

	// 1. x -> [i] switches in-place to phasePicker without emitting tea.Quit.
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	tm = mod.(ui.TUIModel)
	if !tm.InPickerPhase() {
		t.Fatalf("expected phasePicker after x -> i, view=%q", tm.View())
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("x -> i must NOT emit tea.Quit")
		}
	}

	// 2. Esc inside phasePicker returns smoothly to phaseReport (zero tea.Quit).
	mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	tm = mod.(ui.TUIModel)
	if !tm.InReportPhase() {
		t.Fatal("Esc in phasePicker entered from phaseReport must return to phaseReport")
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("Esc in phasePicker must NOT emit tea.Quit")
		}
	}

	// 3. x -> [i] -> Enter starts phaseLive in-place with incremented runSeq.
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	tm = mod.(ui.TUIModel)
	if !tm.InLivePhase() || tm.RunSeq() != 2 || startCalls != 1 {
		t.Fatalf("expected phaseLive with runSeq=2 startCalls=1, got live=%v seq=%d calls=%d", tm.InLivePhase(), tm.RunSeq(), startCalls)
	}
	if !lastReq.Selected["brew-update"] || !lastReq.Selected["rust"] {
		t.Fatalf("expected picker selection forwarded to StartRun, got %+v", lastReq.Selected)
	}

	// 4. Stale RunReadyMsg & RunStartFailedMsg from old runSeq=1 must be ignored.
	mod, _ = mod.Update(ui.RunReadyMsg{Run: staleRec, Seq: 1})
	tm = mod.(ui.TUIModel)
	if !tm.InLivePhase() || tm.LastLiveResult() != nil {
		t.Fatal("stale RunReadyMsg from seq 1 must be ignored")
	}
	mod, _ = mod.Update(ui.RunStartFailedMsg{Seq: 1, Err: errors.New("stale error")})
	tm = mod.(ui.TUIModel)
	if !tm.InLivePhase() {
		t.Fatal("stale RunStartFailedMsg from seq 1 must be ignored")
	}

	// 5. Inline phaseLive Auth Popover: Touch ID -> Password -> Submit -> Esc Continue without sudo.
	authEvCh = make(chan ui.LiveAuthEvent, 4)
	authEvCh <- ui.LiveAuthEvent{Prompt: &ui.AuthPromptReq{Mode: ui.AuthTouchID, Reason: "Admin access"}}
	authEvCh <- ui.LiveAuthEvent{Prompt: &ui.AuthPromptReq{Mode: ui.AuthPassword, Reason: "Admin access", Attempt: 1}}
	authEvCh <- ui.LiveAuthEvent{Prompt: &ui.AuthPromptReq{Mode: ui.AuthPassword, Reason: "Admin access", Attempt: 2}}
	close(authEvCh)
	tmAuth := ui.NewTUIModel(ui.TUIConfig{
		Theme:      theme,
		Steps:      []*engine.Step{stepA},
		AuthEvents: authEvCh,
		SendAuth: func(resp ui.AuthResponse) {
			cp := ui.AuthResponse{Cancelled: resp.Cancelled}
			if len(resp.Password) > 0 {
				cp.Password = append([]byte(nil), resp.Password...)
				clear(resp.Password)
			}
			authRespMu.Lock()
			authResps = append(authResps, cp)
			authRespMu.Unlock()
		},
		Width:  120,
		Height: 34,
	})
	// Deliver TouchID event from channel via Init batch.
	var authMod tea.Model = tmAuth
	var nextAuthCmd tea.Cmd
	for _, msg := range runBatchNonBlocking(tmAuth.Init()) {
		var c tea.Cmd
		authMod, c = authMod.Update(msg)
		if strings.Contains(authMod.(ui.TUIModel).View(), "Waiting for Touch ID") && c != nil && nextAuthCmd == nil {
			nextAuthCmd = c
		}
	}
	touchView := authMod.(ui.TUIModel).View()
	if !strings.Contains(touchView, "Waiting for Touch ID") || !strings.Contains(touchView, "Continue without sudo") {
		t.Fatalf("expected phaseLive Touch ID auth box with Continue without sudo:\n%s", touchView)
	}
	// Morph to Password attempt 1.
	if nextAuthCmd == nil {
		t.Fatal("expected re-subscription cmd after Touch ID prompt")
	}
	authMod, nextAuthCmd = authMod.Update(nextAuthCmd())
	for _, r := range "s3cr3t" {
		authMod, _ = authMod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	authMod, _ = authMod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	verifyView := authMod.(ui.TUIModel).View()
	if !strings.Contains(verifyView, "Verifying") {
		t.Fatalf("expected Verifying state after Enter:\n%s", verifyView)
	}
	// Morph to Password attempt 2, then press Esc -> Continue without sudo.
	authMod, _ = authMod.Update(nextAuthCmd())
	authMod, _ = authMod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	authRespMu.Lock()
	if len(authResps) != 2 || string(authResps[0].Password) != "s3cr3t" || !authResps[1].Cancelled {
		t.Fatalf("unexpected auth responses: %+v", authResps)
	}
	authRespMu.Unlock()

	// 6. Current seq=2 RunReadyMsg hot-swaps back to phaseReport with zero tea.Quit.
	mod, cmd = mod.Update(ui.RunReadyMsg{Run: newLiveRec, Seq: 2})
	tm = mod.(ui.TUIModel)
	if !tm.InReportPhase() || tm.LastLiveResult() != newLiveRec || tm.Result() != newLiveRec {
		t.Fatalf("expected phaseReport with newLiveRec, got report=%v lastLive=%v", tm.InReportPhase(), tm.LastLiveResult())
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("RunReadyMsg hot-swap to phaseReport must NOT emit tea.Quit")
		}
	}

	// 7. Lock contention on subsequent x -> [u] keeps phaseReport with toast (zero phase jump).
	failNextRun = true
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	tm = mod.(ui.TUIModel)
	if !tm.InReportPhase() || tm.LastLiveResult() != newLiveRec {
		t.Fatal("failed StartRun must stay in phaseReport and preserve previous LastLiveResult")
	}
	if !strings.Contains(tm.View(), "another macup instance is running") {
		t.Fatalf("expected lock contention error toast in phaseReport:\n%s", tm.View())
	}
}

func runBatchNonBlocking(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		if msg == nil {
			return nil
		}
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		ch := make(chan tea.Msg, 1)
		go func(c tea.Cmd) { ch <- c() }(sub)
		select {
		case m := <-ch:
			if m != nil {
				out = append(out, m)
			}
		case <-time.After(30 * time.Millisecond):
		}
	}
	return out
}

func TestTUIHostReloadsConfigFreshSharedStateAndStopsSudoOnReturn(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	cfgDir := filepath.Join(tmp, ".config", "macup")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "config.toml")
	stateDir := filepath.Join(tmp, "state")
	logDir := filepath.Join(tmp, "logs")
	pamDir := filepath.Join(tmp, "pam")
	if err := os.MkdirAll(pamDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCfg := func(maxPar int, autoDiscover bool) {
		body := fmt.Sprintf("state_dir = %q\nlog_dir = %q\npam_dir = %q\nmax_parallel_steps = %d\nauto_discover_ecosystems = %v\nauto_snapshot = false\nnotify = false\n",
			stateDir, logDir, pamDir, maxPar, autoDiscover)
		if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCfg(2, false)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	store.SnapshotsKeep = cfg.SnapshotsKeep

	// Create a fake sudo script in t.TempDir() that fails `-n true` until marker exists,
	// then on `-S -p <sentinel> -v` emits sentinel once, reads password "ok", creates marker, and exits 0.
	markerPath := filepath.Join(tmp, "sudo-warm")
	fakeSudo := filepath.Join(tmp, "fake-sudo")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-n" ]; then
  [ -f %q ] && exit 0 || exit 1
fi
if [ "$1" = "-S" ]; then
  printf "%s\n" >&2
  IFS= read -r pw || exit 1
  if [ "$pw" = "ok" ]; then
    : > %q
    exit 0
  fi
  exit 1
fi
exit 1
`, markerPath, runner.SudoAuthSentinel, markerPath)
	if err := os.WriteFile(fakeSudo, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu              sync.Mutex
		seenMaxParallel []int
		seenNetAborted  []bool
		seenSudoInTUI   []bool
		seenSudoMgrs    []*runner.SudoManager
		runNum          int
	)

	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
		Fl:    cliFlags{subcmd: "run"},
		Mode:  ui.ModeColor,
		Theme: ui.NewThemeWithIcons(ui.ModeColor, ui.IconNerd),
		Host:  "test-host",
		MacOS: "15.4",
	})
	h.isTTY = func() bool { return false }
	h.newSudoManager = func(pDir string, reset, touchID, ascii bool) *runner.SudoManager {
		sm := runner.NewSudoManager(pDir, reset, touchID, ascii)
		sm.SetExecPathForTesting(fakeSudo)
		return sm
	}
	h.buildSteps = func(_ context.Context, _ *config.Config, _ runner.Runner, _ *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		st := &engine.Step{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Name:      "Homebrew upgrade",
			Lane:      state.LaneBrew,
			NeedsSudo: true,
		}
		return []*engine.Step{st}, []providers.ProviderInfo{{ID: st.ID, Name: st.Name, ShortName: st.ShortName, Lane: st.Lane, Active: true}}
	}
	h.executeEngine = func(_ context.Context, opts engine.Options) *state.RunRecord {
		mu.Lock()
		runNum++
		cur := runNum
		aborted, _ := opts.Shared.NetworkAborted()
		seenMaxParallel = append(seenMaxParallel, opts.Config.MaxParallelSteps)
		seenNetAborted = append(seenNetAborted, aborted)
		seenSudoInTUI = append(seenSudoInTUI, opts.Sudo != nil && opts.Sudo.InTUIMode())
		seenSudoMgrs = append(seenSudoMgrs, opts.Sudo)
		mu.Unlock()
		if cur == 1 {
			// Pollute Run #1's SharedState to prove Run #2 allocates a fresh one.
			opts.Shared.SetNetworkAborted(false)
		}
		return &state.RunRecord{
			Version:       "6.4.0",
			Start:         opts.RunStart,
			End:           time.Now(),
			Result:        "ok",
			SelectedSteps: 1,
			TotalSteps:    1,
			Steps:         []state.StepRecord{{ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusOK}},
		}
	}

	// Run #1: triggers upfront open-pipe sudo auth; verify lock released during auth & re-acquired after!
	sess1, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatalf("startRun #1: %v", err)
	}
	var gotPasswordPrompt bool
	for ev := range sess1.AuthEvents {
		if ev.Prompt != nil && ev.Prompt.Mode == ui.AuthPassword {
			gotPasswordPrompt = true
			// While upfront auth is waiting, macup.lock MUST be released!
			lk, lerr := store.AcquireLock()
			if lerr != nil {
				t.Fatalf("expected macup.lock released during upfront auth, got %v", lerr)
			}
			lk.Release()
			pw := []byte("ok")
			sess1.SendAuth(ui.AuthResponse{Password: pw})
		}
	}
	if !gotPasswordPrompt {
		t.Fatal("expected upfront AuthPassword prompt on Run #1")
	}
	rec1 := <-sess1.ReadyCh
	<-sess1.EngDone
	if rec1 == nil || rec1.Result != "ok" {
		t.Fatalf("Run #1 rec = %+v, want ok", rec1)
	}
	// After returning to phaseReport, macup.lock must be free and live sudoMgr must be cleared/stopped.
	lk, err := store.AcquireLock()
	if err != nil {
		t.Fatalf("expected macup.lock released after Run #1: %v", err)
	}
	lk.Release()
	if seenSudoMgrs[0].InTUIMode() {
		t.Fatal("expected live SudoManager inTUIAuth cleared on returning to phaseReport")
	}

	// Modify config.toml while idling in phaseReport, then launch Run #2.
	writeCfg(6, false)
	sess2, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
	if err != nil {
		t.Fatalf("startRun #2: %v", err)
	}
	rec2 := <-sess2.ReadyCh
	<-sess2.EngDone
	if rec2 == nil || rec2.Result != "ok" {
		t.Fatalf("Run #2 rec = %+v, want ok", rec2)
	}

	if len(seenMaxParallel) != 2 || seenMaxParallel[0] != 2 || seenMaxParallel[1] != 6 {
		t.Fatalf("expected reloaded max_parallel_steps [2, 6], got %v", seenMaxParallel)
	}
	if seenNetAborted[0] || seenNetAborted[1] {
		t.Fatalf("expected fresh SharedState (NetworkAborted=false) on both runs, got %v", seenNetAborted)
	}
	if !seenSudoInTUI[0] || !seenSudoInTUI[1] {
		t.Fatalf("expected SudoManager.InTUIMode() == true during live runs, got %v", seenSudoInTUI)
	}

	// Upfront lock contention returns errLockContention without spawning a run.
	held, err := store.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer held.Release()
	if _, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate}); !errors.Is(err, errLockContention) {
		t.Fatalf("expected errLockContention while lock held, got %v", err)
	}

	// Verify LoadProviders enumerates optional ecosystems even when auto_discover_ecosystems = false.
	rows := loadProviderRows(context.Background(), cfg, runner.NewExecRunner(nil), nil, nil)
	foundDisabledOptional := false
	for _, r := range rows {
		if r.Disabled && r.DisabledReason == "auto_discover_ecosystems = false" {
			foundDisabledOptional = true
			break
		}
	}
	if !foundDisabledOptional {
		t.Fatalf("expected LoadProviders to include optional ecosystems with auto_discover_ecosystems = false reason (got %d rows)", len(rows))
	}

	// Verify LoadSnapshotDiff returns false with <2 snapshots and true once 2 snapshots exist.
	if _, ok := loadLatestSnapshotDiff(store); ok {
		t.Fatal("expected loadLatestSnapshotDiff == false with 0 snapshots")
	}
	snap1 := &state.MachineSnapshot{GeneratedAt: time.Now().Add(-time.Hour), BrewFormulae: []string{"git 2.48.0"}}
	snap2 := &state.MachineSnapshot{GeneratedAt: time.Now(), BrewFormulae: []string{"git 2.49.0", "jq 1.7.1"}}
	if err := os.MkdirAll(store.SnapshotsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, snap := range map[string]*state.MachineSnapshot{
		"snapshot-2026-12-25-100000.json": snap1,
		"snapshot-2026-12-25-110000.json": snap2,
	} {
		raw, merr := json.Marshal(snap)
		if merr != nil {
			t.Fatal(merr)
		}
		if werr := os.WriteFile(filepath.Join(store.SnapshotsDir(), name), raw, 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	sdiff, ok := loadLatestSnapshotDiff(store)
	if !ok || sdiff.TotalAdded == 0 {
		t.Fatalf("expected valid snapshot diff with additions, got ok=%v diff=%+v", ok, sdiff)
	}
}

func TestStandaloneReportReceiptAndExitCodeUsesLastLiveRec(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.AutoSnapshot = false
	cfg.Notify = false
	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	theme := ui.NewTheme(ui.ModeASCII)

	failedHistRec := &state.RunRecord{
		Version:  "6.4.0",
		Start:    time.Now().Add(-3 * time.Hour),
		Result:   "failed",
		Failures: []string{"old historical failure"},
		Steps:    []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusFail}},
	}
	okLiveRec := &state.RunRecord{
		Version:      "6.4.0",
		Start:        time.Now(),
		Result:       "ok",
		TotalChanges: 1,
		Steps: []state.StepRecord{{
			ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK,
			Changes: []state.Change{{Group: "Homebrew", Display: "jq 1.7 -> 1.8"}},
		}},
	}
	if err := store.SaveRun(failedHistRec, "", "", ""); err != nil {
		t.Fatal(err)
	}

	makeHost := func(initial *state.RunRecord, progFn func(context.Context, ui.TUIModel, ...tea.ProgramOption) (tea.Model, error)) (*unifiedTUIHost, *bytes.Buffer, *bytes.Buffer) {
		var outBuf, errBuf bytes.Buffer
		h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
			InitialReport: initial,
			Fl:            cliFlags{subcmd: "report", cardMode: "auto"},
			Mode:          ui.ModeASCII,
			Theme:         theme,
			Host:          "test-mac",
			MacOS:         "15.4",
		})
		h.stdout = &outBuf
		h.stderr = &errBuf
		h.cols = 100
		h.isTTY = func() bool { return false }
		h.loadConfig = func() (*config.Config, error) { return cfg, nil }
		h.buildSteps = func(_ context.Context, _ *config.Config, _ runner.Runner, _ *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
			st := &engine.Step{ID: "brew-update", ShortName: "Homebrew", Name: "Homebrew", Lane: state.LaneBrew}
			return []*engine.Step{st}, nil
		}
		h.executeEngine = func(_ context.Context, _ engine.Options) *state.RunRecord { return okLiveRec }
		h.runProgram = progFn
		return h, &outBuf, &errBuf
	}

	// Case 1: Standalone `macup report` without triggering `x` prints NO receipt and exits 0.
	h1, out1, _ := makeHost(failedHistRec, func(_ context.Context, m ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
		return m, nil
	})
	if code := h1.run(context.Background()); code != 0 {
		t.Fatalf("standalone report without x exit = %d, want 0", code)
	}
	if out1.Len() != 0 {
		t.Fatalf("standalone report without x must print no receipt, got:\n%s", out1.String())
	}

	// Case 2: Standalone `macup report` runs `x -> [u]` (succeeds), THEN views failedHistRec in Tab 7, THEN quits.
	// Receipt & exit code MUST come from okLiveRec (exit 0), NOT failedHistRec!
	h2, out2, _ := makeHost(failedHistRec, func(_ context.Context, m ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
		var mod tea.Model = m
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
		tm := mod.(ui.TUIModel)
		if !tm.InLivePhase() {
			t.Fatalf("expected phaseLive after x -> u")
		}
		_, engDone, _ := tm.LiveSessionChannels()
		<-engDone
		var readyCmd tea.Cmd
		mod, readyCmd = mod.Update(ui.RunReadyMsg{Run: okLiveRec, Seq: tm.RunSeq()})
		tm = mod.(ui.TUIModel)
		if !tm.InReportPhase() {
			t.Fatalf("expected phaseReport after RunReadyMsg")
		}
		if readyCmd != nil {
			mod, _ = mod.Update(readyCmd())
		}
		// Switch to Tab 7 (History) and load the older failed run (#2).
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'7'}})
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyDown})
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
		tm = mod.(ui.TUIModel)
		if tm.Result() == nil || tm.Result().Result != "failed" {
			t.Fatalf("expected Tab 7 to view older failed run, got %+v", tm.Result())
		}
		if tm.LastLiveResult() != okLiveRec {
			t.Fatalf("LastLiveResult() was overwritten while browsing Tab 7!")
		}
		return mod, nil
	})
	if code := h2.run(context.Background()); code != 0 {
		t.Fatalf("standalone report after successful x + viewing old failed run exit = %d, want 0", code)
	}
	if !strings.Contains(out2.String(), "jq 1.7 -> 1.8") && !strings.Contains(out2.String(), "1 change") && !strings.Contains(out2.String(), "ALL GOOD") {
		t.Fatalf("expected receipt printed from okLiveRec, got:\n%s", out2.String())
	}
	if strings.Contains(out2.String(), "old historical failure") {
		t.Fatalf("receipt must NOT render viewed historical failed run:\n%s", out2.String())
	}

	// Case 3: Interrupted live run returns exit code 130.
	interruptedRec := &state.RunRecord{Version: "6.4.0", Result: "interrupted"}
	h3, _, _ := makeHost(nil, func(_ context.Context, m ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
		tm := m
		_, engDone, _ := tm.LiveSessionChannels()
		<-engDone
		mod, _ := tm.Update(ui.RunReadyMsg{Run: interruptedRec, Seq: tm.RunSeq()})
		return mod, nil
	})
	h3.executeEngine = func(_ context.Context, _ engine.Options) *state.RunRecord { return interruptedRec }
	if code := h3.run(context.Background()); code != 130 {
		t.Fatalf("interrupted live run exit = %d, want 130", code)
	}

	// Case 4: Active foreground TaskHandle must be drained and Done waited before runUnifiedTUI returns.
	var taskCleaned atomic.Bool
	taskEvCh := make(chan ui.TaskEvent, 4)
	taskDoneCh := make(chan struct{})
	h4, _, _ := makeHost(failedHistRec, func(_ context.Context, _ ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
		handle := &ui.TaskHandle{
			Events: taskEvCh,
			Done:   taskDoneCh,
			Cancel: func() {},
		}
		// Build a TUIModel in phaseReport with an active taskModal started via StartTask.
		tm := ui.NewTUIModel(ui.TUIConfig{
			Theme:         theme,
			InitialReport: failedHistRec,
			Actions: ui.ReportActions{
				StartTask: func(_ context.Context, _ ui.TaskRequest) (*ui.TaskHandle, error) {
					return handle, nil
				},
			},
		})
		// Trigger retry on Tab 4 -> Enter/r -> y to open modalTask.
		var mod tea.Model = tm
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
		if mod.(ui.TUIModel).ActiveTask() != handle {
			t.Fatalf("expected ActiveTask() to expose active foreground TaskHandle")
		}
		go func() {
			for i := 0; i < 6; i++ {
				taskEvCh <- ui.TaskEvent{Phase: ui.PhaseInstall, StatusLine: "working"}
			}
			time.Sleep(40 * time.Millisecond)
			taskCleaned.Store(true)
			close(taskEvCh)
			close(taskDoneCh)
		}()
		return mod, nil
	})
	if code := h4.run(context.Background()); code != 0 {
		t.Fatalf("active task drain run exit = %d, want 0", code)
	}
	if !taskCleaned.Load() {
		t.Fatal("runUnifiedTUI returned BEFORE activeTask.Done closed!")
	}
}

func TestTUIModeSkipsRawStderrPreflightWhileNonTUIKeepsIt(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	execRunner := runner.NewExecRunner(nil)

	origTTY := isInteractiveTTYFn
	origResolve := resolveUIFn
	origUnified := runUnifiedTUIFn
	origRoute := preflightRouteCheck
	origGrace := preflightGraceWait
	t.Cleanup(func() {
		isInteractiveTTYFn = origTTY
		resolveUIFn = origResolve
		runUnifiedTUIFn = origUnified
		preflightRouteCheck = origRoute
		preflightGraceWait = origGrace
	})

	preflightGraceWait = 0
	resolveUIFn = func(_ *config.Config, fl cliFlags) (ui.RenderMode, ui.IconResolution, ui.Theme) {
		if fl.md {
			return ui.ModeMD, ui.IconResolution{}, ui.NewTheme(ui.ModeMD)
		}
		if fl.plain || !isInteractiveTTYFn() {
			return ui.ModeASCII, ui.IconResolution{}, ui.NewTheme(ui.ModeASCII)
		}
		return ui.ModeColor, ui.IconResolution{}, ui.NewTheme(ui.ModeColor)
	}

	var preflightCalls, unifiedCalls int
	preflightRouteCheck = func(_ context.Context, _ runner.Runner) (bool, string) {
		preflightCalls++
		return false, "no route"
	}
	runUnifiedTUIFn = func(_ context.Context, _ *config.Config, _ *state.Store, _ *runner.ExecRunner, _ *providers.BrewEnv, _ unifiedTUIOptions) int {
		unifiedCalls++
		return 0
	}

	// 1. Interactive TUI mode (color + TTY + no --plain/--json/--md/--exit-code/--verbose):
	// MUST delegate to runUnifiedTUI and SKIP raw-stderr preflightNetworkCheckWithTheme.
	isInteractiveTTYFn = func() bool { return true }
	code, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, nil, cliFlags{subcmd: "run"})
	if code != 0 || unifiedCalls != 1 || preflightCalls != 0 {
		t.Fatalf("TUI mode: code=%d unifiedCalls=%d preflightCalls=%d, want (0, 1, 0)", code, unifiedCalls, preflightCalls)
	}

	// 2. Non-TUI modes MUST skip unified TUI and keep preflightNetworkCheckWithTheme intact.
	nonTUICases := []struct {
		name  string
		isTTY bool
		fl    cliFlags
	}{
		{name: "plain", isTTY: true, fl: cliFlags{subcmd: "run", plain: true}},
		{name: "json", isTTY: true, fl: cliFlags{subcmd: "run", jsonOut: true}},
		{name: "md", isTTY: true, fl: cliFlags{subcmd: "run", md: true}},
		{name: "exit-code", isTTY: true, fl: cliFlags{subcmd: "run", exitCode: true}},
		{name: "verbose", isTTY: true, fl: cliFlags{subcmd: "run", verbose: true}},
		{name: "non-tty", isTTY: false, fl: cliFlags{subcmd: "run"}},
	}
	for _, tc := range nonTUICases {
		t.Run(tc.name, func(t *testing.T) {
			unifiedCalls = 0
			preflightCalls = 0
			isInteractiveTTYFn = func() bool { return tc.isTTY }
			rc, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, nil, tc.fl)
			if unifiedCalls != 0 {
				t.Fatalf("%s: expected unifiedCalls=0, got %d", tc.name, unifiedCalls)
			}
			if preflightCalls == 0 {
				t.Fatalf("%s: expected raw preflightNetworkCheckWithTheme to run, got 0 calls", tc.name)
			}
			if rc != 1 {
				t.Fatalf("%s: expected offline exit code 1, got %d", tc.name, rc)
			}
		})
	}
}

func TestAutopilotProgramDrainsActiveTaskBeforeExit(t *testing.T) {
	started := make(chan struct{})
	evCh := make(chan ui.TaskEvent, 2)
	doneCh := make(chan struct{})
	var cleaned atomic.Bool

	snap := ui.AutopilotSnapshot{
		Installed: true,
		Mode:      "smart-apply",
		Staged:    []state.StagedCask{{Token: "cursor", AppName: "Cursor", OldVer: "1.0", NewVer: "1.1"}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	am := ui.NewAutopilotModel(snap, ui.NewThemeWithIcons(ui.ModeASCII, ui.IconASCII), true, ui.AutopilotActions{
		FlushCandidates: func() []ui.CachedUpgradeTarget {
			return []ui.CachedUpgradeTarget{{Kind: "cask", Name: "cursor"}}
		},
		StartFlushTask: func(_ context.Context, _ []ui.CachedUpgradeTarget) (*ui.TaskHandle, error) {
			close(started)
			go func() {
				for i := 0; i < 6; i++ {
					evCh <- ui.TaskEvent{Phase: ui.PhaseInstall, StatusLine: "applying"}
				}
				time.Sleep(35 * time.Millisecond)
				cleaned.Store(true)
				close(evCh)
				close(doneCh)
			}()
			return &ui.TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})

	go func() {
		<-started
		cancel()
	}()

	// Two keystrokes must arrive separately: open the dialog, then confirm.
	keys, typed := io.Pipe()
	defer func() { _ = typed.Close() }()
	go func() {
		_, _ = typed.Write([]byte("U"))
		time.Sleep(50 * time.Millisecond)
		_, _ = typed.Write([]byte("y"))
	}()

	var out, errBuf bytes.Buffer
	code := runAutopilotProgram(ctx, am, &errBuf, tea.WithInput(keys), tea.WithOutput(&out))
	if code != 0 {
		t.Fatalf("runAutopilotProgram exit = %d (stderr=%q), want 0", code, errBuf.String())
	}
	if !cleaned.Load() {
		t.Fatal("runAutopilotProgram returned BEFORE activeTask.Done closed!")
	}
}

func TestTUIHostAuditRegressionsMultiRunInterruptAndAuthExit(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.PAMDir = filepath.Join(tmp, "pam")
	cfg.AutoSnapshot = false
	cfg.Notify = false
	if err := os.MkdirAll(cfg.PAMDir, 0o755); err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	theme := ui.NewTheme(ui.ModeASCII)

	// Fake sudo: always cold, emits sentinel and blocks reading stdin until EOF.
	fakeSudo := filepath.Join(tmp, "fake-sudo")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then exit 1; fi\nprintf \"%s\\n\" >&2\nIFS= read -r _ || exit 1\nexit 1\n", runner.SudoAuthSentinel)
	if err := os.WriteFile(fakeSudo, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. BLOCKER #3 + #1: Exiting prog.Run() during upfront live auth must cancel runCtx BEFORE closeTUI,
	// never invoke executeEngine after exit, keep h.reportSudoMgr.InTUIMode()==true, and return 130.
	t.Run("exit_during_upfront_auth_never_launches_engine_and_report_sudo_in_tui", func(t *testing.T) {
		var engCalls atomic.Int32
		var reportSudoInTUI bool
		h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
			Fl: cliFlags{subcmd: "run"}, Mode: ui.ModeASCII, Theme: theme, Host: "m", MacOS: "15.4",
		})
		var outBuf, errBuf bytes.Buffer
		h.stdout, h.stderr, h.isTTY = &outBuf, &errBuf, func() bool { return false }
		h.loadConfig = func() (*config.Config, error) { return cfg, nil }
		h.newSudoManager = func(p string, r, tid, a bool) *runner.SudoManager {
			sm := runner.NewSudoManager(p, r, tid, a)
			sm.SetExecPathForTesting(fakeSudo)
			return sm
		}
		h.buildSteps = func(_ context.Context, _ *config.Config, _ runner.Runner, _ *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
			return []*engine.Step{{ID: "brew-upgrade", ShortName: "Homebrew", NeedsSudo: true, Lane: state.LaneBrew}}, nil
		}
		h.executeEngine = func(_ context.Context, _ engine.Options) *state.RunRecord {
			engCalls.Add(1)
			return &state.RunRecord{Version: "6.4.0", Result: "ok"}
		}
		h.runProgram = func(_ context.Context, m ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
			reportSudoInTUI = h.reportSudoMgr != nil && h.reportSudoMgr.InTUIMode()
			// Wait briefly for startRun goroutine to enter upfront auth before exiting TUI.
			time.Sleep(40 * time.Millisecond)
			return m, nil
		}
		if code := h.run(context.Background()); code != 130 {
			t.Fatalf("exit during upfront auth = %d, want 130", code)
		}
		if !reportSudoInTUI {
			t.Fatal("expected h.reportSudoMgr.InTUIMode() == true during TUI session")
		}
		if engCalls.Load() != 0 {
			t.Fatalf("executeEngine called %d times after TUI exited during upfront auth, want 0", engCalls.Load())
		}
		assertLockFree(t, store, "after upfront auth exit")
	})

	// 2. BLOCKER #4: After Run #1 (ok), interrupting Run #2 in phaseLive before RunReadyMsg
	// must NOT fall back to stale Run #1 ok receipt/exit 0 — must return 130.
	t.Run("multi_run_interrupt_run2_does_not_fallback_to_stale_run1", func(t *testing.T) {
		run1Rec := &state.RunRecord{
			Version: "6.4.0", Start: time.Now(), Result: "ok", TotalChanges: 1,
			Steps: []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK,
				Changes: []state.Change{{Group: "Homebrew", Display: "run1-marker 1.0 -> 2.0"}}}},
		}
		var runN atomic.Int32
		run2Entered := make(chan struct{})
		h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
			Fl: cliFlags{subcmd: "run", cardMode: "auto"}, Mode: ui.ModeASCII, Theme: theme, Host: "m", MacOS: "15.4",
		})
		var outBuf, errBuf bytes.Buffer
		h.stdout, h.stderr, h.isTTY = &outBuf, &errBuf, func() bool { return false }
		h.loadConfig = func() (*config.Config, error) { return cfg, nil }
		h.buildSteps = func(_ context.Context, _ *config.Config, _ runner.Runner, _ *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
			return []*engine.Step{{ID: "brew-update", ShortName: "Homebrew", Lane: state.LaneBrew}}, nil
		}
		h.executeEngine = func(ectx context.Context, _ engine.Options) *state.RunRecord {
			if runN.Add(1) == 1 {
				return run1Rec
			}
			close(run2Entered)
			<-ectx.Done()
			return nil // Run #2 interrupted before producing a RunRecord.
		}
		h.runProgram = func(_ context.Context, m ui.TUIModel, _ ...tea.ProgramOption) (tea.Model, error) {
			var mod tea.Model = m
			_, engDone1, _ := m.LiveSessionChannels()
			<-engDone1
			mod, _ = mod.Update(ui.RunReadyMsg{Run: run1Rec, Seq: m.RunSeq()})
			if mod.(ui.TUIModel).LastLiveResult() != run1Rec {
				t.Fatal("expected Run #1 recorded in LastLiveResult")
			}
			// Launch Run #2 in-place via x -> u and exit TUI while Run #2 is still in phaseLive.
			mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
			mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
			mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			<-run2Entered
			return mod, nil
		}
		if code := h.run(context.Background()); code != 130 {
			t.Fatalf("multi-run interrupt exit = %d, want 130", code)
		}
		if strings.Contains(outBuf.String(), "run1-marker") {
			t.Fatalf("must NOT print stale Run #1 receipt after Run #2 interrupt, got:\n%s", outBuf.String())
		}
	})
}
