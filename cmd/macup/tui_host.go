package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

var errLockContention = errors.New("macup lock contention")

type unifiedTUIOptions struct {
	InitialReport *state.RunRecord
	InitialTab    string
	StartInPicker bool
	Selected      map[string]bool
	Fl            cliFlags
	Mode          ui.RenderMode
	IconRes       ui.IconResolution
	Theme         ui.Theme
	Host          string
	MacOS         string
}

type unifiedTUIHost struct {
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	brew       *providers.BrewEnv
	opts       unifiedTUIOptions

	tuiClosed     chan struct{}
	closeTUIOne   sync.Once
	reportSudoMgr *runner.SudoManager

	// Testable seams (defaulting to production implementations in newUnifiedTUIHost).
	loadConfig     func() (*config.Config, error)
	buildSteps     func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo)
	newSudoManager func(pamDir string, brewSudoReset, preferTouchID, ascii bool) *runner.SudoManager
	executeEngine  func(context.Context, engine.Options) *state.RunRecord
	runProgram     func(context.Context, ui.TUIModel, ...tea.ProgramOption) (tea.Model, error)
	stdout         io.Writer
	stderr         io.Writer
	cols           int
	isTTY          func() bool

	mu             sync.Mutex
	lastLiveRec    *state.RunRecord
	lastCacheErr   error
	lastRules      *state.RuleSet
	lastSudoAsked  bool
	lastSudoMgr    *runner.SudoManager
	lastRunCfg     *config.Config
	lastTheme      ui.Theme
	lastIconRes    ui.IconResolution
	activeEvents   <-chan engine.Event
	activeEngDone  <-chan struct{}
	activeCancel   context.CancelFunc
	hadLiveSession bool
	cancelledEarly bool // user cancelled at the upfront password prompt
}

func newUnifiedTUIHost(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, opts unifiedTUIOptions) *unifiedTUIHost {
	if opts.Host == "" {
		opts.Host = readHostName()
	}
	if opts.MacOS == "" {
		opts.MacOS = readMacOSVersion()
	}
	return &unifiedTUIHost{
		cfg:            cfg,
		store:          store,
		execRunner:     execRunner,
		brew:           brew,
		opts:           opts,
		tuiClosed:      make(chan struct{}),
		loadConfig:     config.Load,
		buildSteps:     providers.BuildSteps,
		newSudoManager: runner.NewSudoManager,
		executeEngine:  engine.Execute,
		runProgram:     runUnifiedProgram,
		stdout:         os.Stdout,
		stderr:         os.Stderr,
		cols:           termWidth(),
		isTTY:          func() bool { return term.IsTerminal(int(os.Stdout.Fd())) },
	}
}

func runUnifiedProgram(ctx context.Context, model ui.TUIModel, opts ...tea.ProgramOption) (tea.Model, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	allOpts := append([]tea.ProgramOption(nil), opts...)
	allOpts = append(allOpts, tea.WithContext(ctx))
	prog := tea.NewProgram(model, allOpts...)
	return prog.Run()
}

func (h *unifiedTUIHost) closeTUI() {
	h.closeTUIOne.Do(func() {
		close(h.tuiClosed)
	})
}

func shouldUseUnifiedTUI(mode ui.RenderMode, fl cliFlags, isInteractiveTTY bool) bool {
	return mode != ui.ModeASCII && !fl.verbose && !fl.jsonOut && !fl.md && !fl.exitCode && isInteractiveTTY
}

// runUnifiedTUI hosts both interactive `macup` (`-i` / live / check) and interactive
// `macup report`/`last` inside a single alt-screen Bubble Tea program with zero
// ReleaseTerminal/RestoreTerminal calls and zero relaunch flashes.
func runUnifiedTUI(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, opts unifiedTUIOptions) int {
	h := newUnifiedTUIHost(cfg, store, execRunner, brew, opts)
	return h.run(ctx)
}

func (h *unifiedTUIHost) run(ctx context.Context) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 130
	}

	h.reportSudoMgr = h.newSudoManager(h.cfg.PAMDir, h.cfg.BrewSudoReset, h.cfg.PreferTouchID, false)
	h.reportSudoMgr.SetInTUIAuth(h.tuiClosed, failClosedInTUIAuth)
	defer h.reportSudoMgr.SetInTUIAuth(nil, nil)
	defer h.reportSudoMgr.Stop()

	tw, th := 100, 36
	if w, ht, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 && ht > 0 {
		tw, th = w, ht
	}

	tuiCfg := ui.TUIConfig{
		Theme:  h.opts.Theme,
		Host:   h.opts.Host,
		MacOS:  h.opts.MacOS,
		Width:  tw,
		Height: th,
		StartRun: func(rctx context.Context, req ui.LiveRunRequest) (*ui.LiveRunSession, error) {
			return h.startRun(ctx, req)
		},
		LoadPicker: func(pctx context.Context, dryRun bool) (ui.PickerData, error) { return h.loadPicker(ctx, dryRun) },
	}

	switch {
	case h.opts.InitialReport != nil:
		actions := buildReportActions(h.cfg, h.store, h.execRunner, h.brew, nil, h.reportSudoMgr, nil, h.opts.Theme)
		actions.Standalone = true
		h.attachExtraReportActions(ctx, &actions, h.cfg, h.store)
		tuiCfg.InitialReport = h.opts.InitialReport
		tuiCfg.InitialTab = h.opts.InitialTab
		tuiCfg.Actions = actions

	case h.opts.StartInPicker:
		data, err := h.loadPicker(ctx, h.opts.Fl.dryRun)
		if err != nil {
			_, _ = fmt.Fprintf(h.stderr, "macup: %v\n", err)
			return 1
		}
		tuiCfg.InitialPicker = &ui.PickerConfig{
			Theme:  h.opts.Theme,
			Steps:  data.Steps,
			Est:    data.Est,
			Host:   data.Host,
			MacOS:  data.MacOS,
			DryRun: data.DryRun,
			Width:  tw,
			Height: th,
		}
		tuiCfg.Steps = data.Steps
		tuiCfg.Est = data.Est
		tuiCfg.DryRun = data.DryRun

	default:
		reqMode := ui.RelaunchUpdate
		if h.opts.Fl.dryRun {
			reqMode = ui.RelaunchCheck
		}
		sess, err := h.startRun(ctx, ui.LiveRunRequest{
			Mode:     reqMode,
			DryRun:   h.opts.Fl.dryRun,
			Selected: h.opts.Selected,
		})
		if err != nil {
			_, _ = fmt.Fprintf(h.stderr, "%v\n", err)
			if errors.Is(err, errLockContention) {
				return 3
			}
			return 1
		}
		tuiCfg.Steps = sess.Steps
		tuiCfg.Selected = sess.Selected
		tuiCfg.Est = sess.Est
		tuiCfg.EstTotal = sess.EstTotal
		tuiCfg.Events = sess.Events
		tuiCfg.ReadyCh = sess.ReadyCh
		tuiCfg.AuthEvents = sess.AuthEvents
		tuiCfg.SendAuth = sess.SendAuth
		tuiCfg.StartFailed = sess.StartFailed
		tuiCfg.EngDone = sess.EngDone
		tuiCfg.Cancel = sess.Cancel
		tuiCfg.RunStart = sess.RunStart
		tuiCfg.Host = sess.Host
		tuiCfg.MacOS = sess.MacOS
		tuiCfg.LogShort = sess.LogShort
		tuiCfg.DryRun = sess.DryRun
		tuiCfg.Parallel = sess.Parallel
		tuiCfg.DiskWarning = sess.DiskWarning
		tuiCfg.AutoExit = sess.AutoExit
		tuiCfg.Actions = sess.Actions
	}

	model := ui.NewTUIModel(tuiCfg)
	finalModel, progErr := h.runProgram(ctx, model, tea.WithAltScreen(), tea.WithMouseCellMotion())

	tm, hasTM := finalModel.(ui.TUIModel)
	cancelLive := progErr != nil || ctx.Err() != nil || !hasTM || tm.InLivePhase()
	if cancelLive {
		h.cancelActiveLive()
	}
	h.closeTUI()

	if hasTM {
		if activeTask := tm.ActiveTask(); activeTask != nil {
			drainTaskHandle(activeTask)
		}
	}

	// Cancel and drain any active live run goroutine strictly before returning.
	h.drainActiveLive(cancelLive)

	var (
		liveRec      *state.RunRecord
		openedReport bool
		pickerCancel bool
		startErr     error
	)
	if hasTM {
		liveRec = tm.LastLiveResult()
		openedReport = tm.OpenedReport()
		pickerCancel = tm.PickerCancelled()
		startErr = tm.StartErr()
	}

	h.mu.Lock()
	hostLiveRec := h.lastLiveRec
	cacheErr := h.lastCacheErr
	rules := h.lastRules
	sudoAsked := h.lastSudoAsked
	sudoMgr := h.lastSudoMgr
	runCfg := h.lastRunCfg
	hadLive := h.hadLiveSession
	cancelledEarly := h.cancelledEarly
	h.mu.Unlock()

	if hadLive {
		liveRec = hostLiveRec
	}
	if runCfg == nil {
		runCfg = h.cfg
	}

	if startErr != nil {
		_, _ = fmt.Fprintf(h.stderr, "%v\n", startErr)
		if errors.Is(startErr, errLockContention) {
			return 3
		}
		return 1
	}

	if cancelledEarly {
		_, _ = fmt.Fprintln(h.stdout, "Cancelled before any change. Nothing was updated.")
		if !hadLive {
			return 130
		}
	}

	if pickerCancel && liveRec == nil {
		_, _ = fmt.Fprintln(h.stdout, "Cancelled.")
		return 0
	}

	// Standalone `macup report` without any in-TUI `x` run prints no receipt and exits 0.
	if h.opts.InitialReport != nil && !hadLive && liveRec == nil {
		return 0
	}

	if liveRec == nil {
		if errors.Is(progErr, tea.ErrProgramKilled) || ctx.Err() != nil || cancelLive {
			return 130
		}
		return 1
	}

	h.printScrollbackReceipt(liveRec, rules, openedReport, sudoAsked, sudoMgr, runCfg)

	if liveRec.Result == "interrupted" {
		return 130
	}
	if cacheErr != nil {
		_, _ = fmt.Fprintln(h.stderr, "macup: could not save results. Cached status and plan may be out of date.")
		return 1
	}
	if len(liveRec.Failures) > 0 {
		return 1
	}
	return 0
}

func drainTaskHandle(handle *ui.TaskHandle) {
	if handle == nil {
		return
	}
	if handle.Cancel != nil {
		handle.Cancel()
	}
	if handle.Events != nil {
		go func(ch <-chan ui.TaskEvent) {
			for range ch {
			}
		}(handle.Events)
	}
	if handle.Done != nil {
		<-handle.Done
	}
}

func (h *unifiedTUIHost) cancelActiveLive() {
	h.mu.Lock()
	cancelFn := h.activeCancel
	h.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
}

func (h *unifiedTUIHost) drainActiveLive(cancelIfRunning bool) {
	h.mu.Lock()
	evCh := h.activeEvents
	doneCh := h.activeEngDone
	cancelFn := h.activeCancel
	h.activeEvents = nil
	h.activeEngDone = nil
	h.activeCancel = nil
	h.mu.Unlock()

	if cancelIfRunning && cancelFn != nil {
		cancelFn()
	}
	if evCh != nil {
		go func(ch <-chan engine.Event) {
			for range ch {
			}
		}(evCh)
	}
	if doneCh != nil {
		<-doneCh
	}
}

func (h *unifiedTUIHost) storeForConfig(cfg *config.Config) *state.Store {
	if cfg == nil {
		return h.store
	}
	if h.store != nil && h.store.StateDir == cfg.StateDir && h.store.LogDir == cfg.LogDir {
		h.store.RunsKeep = cfg.RunsKeep
		h.store.LogsKeep = cfg.LogsKeep
		h.store.SnapshotsKeep = cfg.SnapshotsKeep
		return h.store
	}
	st := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	st.SnapshotsKeep = cfg.SnapshotsKeep
	return st
}

func (h *unifiedTUIHost) reloadConfig() *config.Config {
	if h.loadConfig != nil {
		if fresh, err := h.loadConfig(); err == nil && fresh != nil {
			return fresh
		}
	}
	return h.cfg
}

func (h *unifiedTUIHost) loadPicker(ctx context.Context, dryRun bool) (ui.PickerData, error) {
	runCfg := h.reloadConfig()
	runStore := h.storeForConfig(runCfg)
	steps, _ := h.buildSteps(ctx, runCfg, h.execRunner, h.brew)
	var est map[string]int
	if runStore != nil {
		est = runStore.LoadEstimates()
	}
	return ui.PickerData{
		Steps:  steps,
		Est:    est,
		Host:   h.opts.Host,
		MacOS:  h.opts.MacOS,
		DryRun: dryRun,
	}, nil
}

func (h *unifiedTUIHost) startRun(parentCtx context.Context, req ui.LiveRunRequest) (*ui.LiveRunSession, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if err := parentCtx.Err(); err != nil {
		return nil, err
	}

	// Ensure any prior live run goroutine has completely finished before launching another.
	h.drainActiveLive(false)

	runCfg := h.reloadConfig()
	runIconRes, runTheme := h.resolveThemeForConfig(runCfg)
	runStore := h.storeForConfig(runCfg)
	steps, _ := h.buildSteps(parentCtx, runCfg, h.execRunner, h.brew)

	selected := make(map[string]bool, len(steps))
	if len(req.Selected) > 0 {
		for _, st := range steps {
			selected[st.ID] = req.Selected[st.ID]
		}
	} else {
		for _, st := range steps {
			selected[st.ID] = true
		}
	}

	var lockGuard lockHolder
	if !req.DryRun {
		if err := lockGuard.acquire(runStore); err != nil {
			return nil, fmt.Errorf("%w: %v", errLockContention, err)
		}
	}

	rules, err := runStore.LoadRules()
	if err != nil {
		lockGuard.releaseActive()
		return nil, fmt.Errorf("macup: %w", err)
	}

	runStart := time.Now()
	logFile, logPath, err := runStore.CreateLogFile(runStart)
	if err != nil {
		lockGuard.releaseActive()
		return nil, fmt.Errorf("macup: couldn't create log file: %v", err)
	}

	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(runCfg.StateDir)
	estMap := runStore.LoadEstimates()
	estTotal := engine.EstimateCriticalPathSec(steps, selected, estMap, !h.opts.Fl.serial)
	diskBefore := state.FreeDiskKiB()

	shared := engine.NewSharedState()
	if h.brew != nil {
		shared.BrewBin = h.brew.Bin
		shared.BrewPrefix = h.brew.Prefix
	}

	sudoNeeded := false
	if !req.DryRun {
		for _, st := range steps {
			if selected[st.ID] && st.NeedsSudo && !st.SudoOnDemand {
				sudoNeeded = true
				break
			}
		}
	}

	sudoMgr := h.newSudoManager(runCfg.PAMDir, runCfg.BrewSudoReset, runCfg.PreferTouchID, false)

	events := make(chan engine.Event, 256)
	readyCh := make(chan *state.RunRecord, 1)
	authEvents := make(chan ui.LiveAuthEvent, 8)
	authRespCh := make(chan ui.AuthResponse, 4)
	startFailedCh := make(chan error, 1)
	engDone := make(chan struct{})
	sessionDone := make(chan struct{})

	runCtx, cancelRun := context.WithCancel(parentCtx)

	sendAuth := func(resp ui.AuthResponse) {
		select {
		case <-sessionDone:
			clear(resp.Password)
			return
		default:
		}
		select {
		case authRespCh <- resp:
		case <-sessionDone:
			clear(resp.Password)
		default:
			clear(resp.Password)
		}
	}

	sudoMgr.SetInTUIAuth(h.tuiClosed, func(authCtx context.Context, reason string) bool {
		return runLiveInTUIAuth(authCtx, h.tuiClosed, sudoMgr, reason, authEvents, authRespCh)
	})

	reportSudo := h.reportSudoMgr
	if reportSudo == nil {
		reportSudo = h.newSudoManager(runCfg.PAMDir, runCfg.BrewSudoReset, runCfg.PreferTouchID, false)
		reportSudo.SetInTUIAuth(h.tuiClosed, failClosedInTUIAuth)
	}
	actions := buildReportActions(runCfg, runStore, h.execRunner, h.brew, steps, reportSudo, shared, runTheme)
	h.attachExtraReportActions(parentCtx, &actions, runCfg, runStore)

	autoExit := runCfg.AutoExit || h.opts.Fl.noStay || h.opts.Fl.exitCode
	if h.opts.Fl.stayOpen || h.opts.Fl.interactive || h.opts.InitialReport != nil || req.Mode == ui.RelaunchPicker {
		autoExit = false
	}

	h.mu.Lock()
	h.activeEvents = events
	h.activeEngDone = engDone
	h.activeCancel = cancelRun
	h.mu.Unlock()

	go func() {
		defer close(engDone)
		defer func() {
			close(sessionDone)
			drainAuthRespCh(authRespCh)
		}()
		defer close(readyCh)
		defer close(startFailedCh)
		defer close(authEvents)
		defer sudoMgr.SetInTUIAuth(nil, nil)
		defer sudoMgr.Stop()
		defer lockGuard.releaseActive()
		defer cleanupNeutralDir()
		defer logFile.Close()

		// Upfront sudo authentication: release macup.lock ONLY around upfront auth,
		// then re-acquire immediately before pre-hooks and engine.Execute.
		if sudoNeeded && !sudoMgr.BrewSudoReset() {
			if sudoMgr.ValidCtx(runCtx) {
				sudoMgr.StartKeepalive(runCtx)
			} else {
				lockGuard.releaseActive()
				granted := runLiveInTUIAuth(runCtx, h.tuiClosed, sudoMgr, "Administrator access for macOS / cask updates", authEvents, authRespCh)
				if !granted && runCtx.Err() == nil && !isClosed(h.tuiClosed) {
					sudoMgr.MarkDeclined()
				}
				if runCtx.Err() != nil || isClosed(h.tuiClosed) {
					close(events)
					if !isClosed(h.tuiClosed) {
						// Ctrl+C at the prompt: the TUI is still waiting for a result.
						h.mu.Lock()
						h.cancelledEarly = true
						h.mu.Unlock()
						readyCh <- &state.RunRecord{Result: "interrupted"}
					}
					return
				}
				if err := lockGuard.acquire(runStore); err != nil {
					close(events)
					select {
					case startFailedCh <- fmt.Errorf("%w: %v", errLockContention, err):
					default:
					}
					return
				}
			}
		}

		// Commit live session ownership strictly after upfront auth + lock re-acquire succeed.
		h.mu.Lock()
		h.lastLiveRec = nil
		h.lastCacheErr = nil
		h.lastSudoAsked = false
		h.lastSudoMgr = nil
		h.lastRunCfg = runCfg
		h.lastRules = rules
		h.lastTheme = runTheme
		h.lastIconRes = runIconRes
		h.hadLiveSession = true
		h.mu.Unlock()

		// Recapture execStart strictly after upfront auth + lock re-acquire (never mid-run),
		// using a goroutine-local variable so outer startRun never races on runStart.
		execStart := time.Now()
		select {
		case authEvents <- ui.LiveAuthEvent{RunStart: execStart}:
		case <-h.tuiClosed:
		case <-runCtx.Done():
		}

		var hookErr error
		if !req.DryRun {
			defer keepAwake()()
			hookErr = runPreHooks(runCtx, runCfg, h.execRunner, h.opts.Host)
		}
		plan, _ := runStore.LoadPlan()
		netMaxWait := time.Duration(0)
		if req.DryRun || h.opts.Fl.exitCode {
			netMaxWait = -1
		}
		opts := engine.Options{
			Steps:            steps,
			Selected:         selected,
			Estimates:        estMap,
			Parallel:         !h.opts.Fl.serial,
			MaxWorkers:       runCfg.MaxParallelSteps,
			DryRun:           req.DryRun,
			ReadOnlyCache:    h.opts.Fl.exitCode,
			Verbose:          false,
			KeepRollbackKegs: runCfg.Schedule.RollbackRetentionDays > 0,
			IncludeSnoozed:   h.opts.Fl.includeSnoozed,
			NeutralDir:       neutralDir,
			Store:            runStore,
			Plan:             plan,
			Rules:            rules,
			LogWriter:        logFile,
			Events:           events,
			Shared:           shared,
			Config:           runCfg,
			Runner:           h.execRunner,
			Sudo:             sudoMgr,
			RunStart:         execStart,
			NetworkMaxWait:   netMaxWait,
		}
		applyNetworkOptions(&opts, h.execRunner)
		var rec *state.RunRecord
		if hookErr != nil {
			rec = preRunFailureRecord(runCtx, execStart, len(steps), hookErr)
		} else {
			rec = h.executeEngine(runCtx, opts)
		}
		close(events)

		if rec == nil {
			return
		}
		rec.Trigger = "manual"
		if req.DryRun {
			rec.Trigger = "check"
		}
		rec.Host = h.opts.Host
		rec.MacOS = h.opts.MacOS
		rec.LogPath = logPath
		rec.LogShort = state.ShortPath(logPath)
		rec.MDPath = state.ShortPath(runStore.LastMDPath())
		if !req.DryRun {
			rec.EstTotalSec = estTotal
		}
		rec.DiskBeforeKiB = diskBefore
		rec.DiskAfterKiB = state.FreeDiskKiB()
		asked, pwCount, pwMaybe := sudoMgr.Stats()
		rec.SudoNeeded = sudoNeeded || asked
		rec.PasswordCount = pwCount
		rec.PasswordMaybe = pwMaybe
		rec.RebootNotice = detectRebootNotice(logPath)

		if !req.DryRun && hookErr == nil && runCfg.AutoSnapshot && rec.Result != "interrupted" && rec.SelectedSteps == rec.TotalSteps {
			captureRunSnapshot(runStore, rec, runCfg, h.brew, neutralDir, h.opts.Host, h.opts.MacOS, shared.GetUnmanagedApps())
		}

		if !req.DryRun {
			markSkippedWrapUp(runCfg, rec)
		}
		netAborted, _ := shared.NetworkAborted()
		summaryASCII := persistRunRecord(runStore, rec, !req.DryRun)
		nowDone := time.Now()
		var (
			runProj  *triage.Projection
			cacheErr error
		)
		syncOpts := automate.SyncOpts{Disabled: automate.DisabledSources(runCfg), NetworkAborted: netAborted}
		if !req.DryRun {
			// A run pre_run stopped checked nothing, so the cache stays as it is.
			if hookErr == nil {
				_, runProj, cacheErr = automate.SyncPendingFromRun(runStore, rec, rules, "manual", false, nowDone, syncOpts)
			}
			if rec.Result != "interrupted" {
				runPostHooks(context.Background(), runCfg, h.execRunner, rec)
			}
		} else if !h.opts.Fl.exitCode {
			_, runProj, cacheErr = automate.SyncPendingFromRun(runStore, rec, rules, "check", false, nowDone, syncOpts)
		}
		if runProj == nil {
			runProj = triage.FromRun(rec, rules, nowDone)
		}
		_, _ = fmt.Fprintf(logFile, "\n%s", summaryASCII)

		// Stop sudo keepalive & release macup.lock strictly BEFORE handing off to phaseReport!
		sudoMgr.Stop()
		lockGuard.releaseActive()

		if runCfg.Notify && !h.opts.Fl.plain && !req.DryRun && h.isTTY() && (rec.DurationSec >= 15 || len(rec.Failures) > 0 || runProj.CriticalCount() > 0) {
			nctx, ncancel := context.WithTimeout(context.Background(), 25*time.Second)
			_, _ = automate.SendRichNotification(nctx, h.execRunner, buildRunNotification(rec, rules), notifierConfigFor(runCfg, runStore))
			ncancel()
		}

		h.mu.Lock()
		h.lastLiveRec = rec
		h.lastCacheErr = cacheErr
		h.lastSudoAsked = asked
		h.lastSudoMgr = sudoMgr
		h.mu.Unlock()

		readyCh <- rec
	}()

	diskWarning := ""
	if !req.DryRun {
		diskWarning = lowDiskBadge(runCfg)
	}

	return &ui.LiveRunSession{
		DiskWarning: diskWarning,
		Theme:       runTheme,
		Steps:       steps,
		Selected:    selected,
		Est:         estMap,
		EstTotal:    estTotal,
		Events:      events,
		ReadyCh:     readyCh,
		Cancel:      cancelRun,
		RunStart:    runStart,
		Host:        h.opts.Host,
		MacOS:       h.opts.MacOS,
		LogShort:    state.ShortPath(logPath),
		DryRun:      req.DryRun,
		Parallel:    !h.opts.Fl.serial,
		AutoExit:    autoExit,
		Actions:     actions,
		AuthEvents:  authEvents,
		SendAuth:    sendAuth,
		StartFailed: startFailedCh,
		EngDone:     engDone,
	}, nil
}

func (h *unifiedTUIHost) resolveThemeForConfig(runCfg *config.Config) (ui.IconResolution, ui.Theme) {
	mode := h.opts.Mode
	if mode == ui.ModeColor && h.opts.Theme.Icons.StatusOK != "" {
		mode = h.opts.Theme.Mode
	}
	cfgIcons := ""
	if runCfg != nil {
		cfgIcons = runCfg.Icons
		ui.SetUIPrefs(ui.UIPrefs{
			Theme:     runCfg.Theme,
			Density:   runCfg.UIDensity,
			MaxWidth:  runCfg.MaxWidth,
			BrandIcon: runCfg.BrandIcon,
		})
	}
	isTTY := h.isTTY != nil && h.isTTY()
	if mode == ui.ModeColor || mode == ui.ModeMono {
		isTTY = true
	}
	res := ui.ResolveIconMode(ui.IconResolveInput{
		RenderMode: mode,
		PlainFlag:  h.opts.Fl.plain,
		CLIFlag:    h.opts.Fl.icons,
		EnvVar:     os.Getenv("MACUP_ICONS"),
		ConfigVal:  cfgIcons,
		StdoutTTY:  isTTY,
		PromptMode: false,
	})
	return res, ui.NewThemeWithIcons(mode, res.Effective)
}

func (h *unifiedTUIHost) attachExtraReportActions(hostCtx context.Context, actions *ui.ReportActions, baseCfg *config.Config, baseStore *state.Store) {
	if actions == nil {
		return
	}
	actions.StartTask = wrapTaskStarterWithHostCtx(hostCtx, actions.StartTask)
	actions.Autopilot.StartFlushTask = wrapFlushStarterWithHostCtx(hostCtx, actions.Autopilot.StartFlushTask)
	actions.LoadProviders = func() []ui.ProviderRow {
		pcfg := baseCfg
		if h.loadConfig != nil {
			if fresh, err := h.loadConfig(); err == nil && fresh != nil {
				pcfg = fresh
			}
		}
		return loadProviderRows(context.Background(), pcfg, h.execRunner, h.brew, h.buildSteps)
	}
	actions.LoadSnapshotDiff = func() (state.SnapshotDiff, bool) {
		return loadLatestSnapshotDiff(baseStore)
	}
}

func loadProviderRows(ctx context.Context, cfg *config.Config, execRunner runner.Runner, brew *providers.BrewEnv, buildFn func(context.Context, *config.Config, runner.Runner, *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo)) []ui.ProviderRow {
	if cfg == nil {
		cfg = config.Default()
	}
	if buildFn == nil {
		buildFn = providers.BuildSteps
	}
	_, actualCat := buildFn(ctx, cfg, execRunner, brew)

	combined := make([]providers.ProviderInfo, 0, len(actualCat))
	seen := make(map[string]bool, len(actualCat))
	reasons := make(map[string]string)
	for _, p := range actualCat {
		seen[p.ID] = true
		if p.Disabled {
			reasons[p.ID] = providerDisabledReason(p.ID, cfg)
		}
		combined = append(combined, p)
	}

	// Enumerate optional ecosystems even when auto_discover_ecosystems = false,
	// marking them clearly as disabled with the reason.
	if !cfg.AutoDiscoverEcosystems {
		probeCfg := *cfg
		probeCfg.AutoDiscoverEcosystems = true
		_, fullCat := buildFn(ctx, &probeCfg, execRunner, brew)
		for _, p := range fullCat {
			if seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			p.Active = false
			p.Disabled = true
			reasons[p.ID] = "auto_discover_ecosystems = false"
			combined = append(combined, p)
		}
	}

	sorted := sortProviders(combined)
	rows := make([]ui.ProviderRow, 0, len(sorted))
	for _, p := range sorted {
		rows = append(rows, ui.ProviderRow{
			ID:             p.ID,
			Name:           p.Name,
			ShortName:      p.ShortName,
			Lane:           p.Lane,
			Autonomy:       p.Autonomy,
			Active:         p.Active && !p.Disabled,
			Disabled:       p.Disabled,
			DisabledReason: reasons[p.ID],
		})
	}
	return rows
}

func providerDisabledReason(id string, cfg *config.Config) string {
	if cfg == nil {
		return "disabled in config.toml"
	}
	if cfg.IsStepDisabled(id) {
		return "disabled in disable_steps"
	}
	switch id {
	case "apps-audit":
		if !cfg.AuditUnmanagedApps {
			return "audit_unmanaged_apps = false"
		}
	case "docker":
		if cfg.SkipDocker {
			return "skip_docker = true"
		}
		if cfg.IsStepDisabled("orbstack") {
			return "orbstack disabled in disable_steps"
		}
	case "containers":
		if cfg.SkipDocker {
			return "skip_docker = true"
		}
		if cfg.IsStepDisabled("supabase-containers") {
			return "supabase-containers disabled in disable_steps"
		}
	case "macports":
		if !cfg.UpdateMacPorts {
			return "update_macports = false"
		}
	}
	return "disabled in config.toml"
}

func loadLatestSnapshotDiff(store *state.Store) (state.SnapshotDiff, bool) {
	if store == nil {
		return state.SnapshotDiff{}, false
	}
	newer, err1 := store.LoadSnapshot(1)
	older, err2 := store.LoadSnapshot(2)
	if err1 != nil || err2 != nil || newer == nil || older == nil {
		return state.SnapshotDiff{}, false
	}
	return state.ComputeSnapshotDiff(older, newer), true
}

func (h *unifiedTUIHost) printScrollbackReceipt(rec *state.RunRecord, rules *state.RuleSet, openedReport, sudoAsked bool, sudoMgr *runner.SudoManager, cfg *config.Config) {
	cols := h.cols
	if cols <= 0 {
		cols = 100
	}
	cardMode := h.opts.Fl.cardMode
	if cardMode == "" {
		cardMode = "auto"
	}
	if openedReport && !h.opts.Fl.full && cardMode == "auto" {
		cardMode = "receipt"
	}
	h.mu.Lock()
	theme := h.lastTheme
	iconRes := h.lastIconRes
	h.mu.Unlock()
	if theme.Icons.StatusOK == "" {
		theme = h.opts.Theme
		iconRes = h.opts.IconRes
	}
	card := ui.RenderReport(rec, ui.ReportOptions{
		Width:    ui.StaticWidth(cols),
		Mode:     theme.Mode,
		Icons:    iconRes.Effective,
		Full:     h.opts.Fl.full,
		CardMode: cardMode,
		Rules:    rules,
	})
	_, _ = fmt.Fprint(h.stdout, "\n"+ui.ShellMargin(card, cols))

	if sudoAsked && cfg != nil && cfg.PreferTouchID && sudoMgr != nil && sudoMgr.IsTTY() && !sudoMgr.TouchIDOn() && !h.opts.Fl.jsonOut && !h.opts.Fl.md {
		_, _ = fmt.Fprintln(h.stdout, " "+theme.Dim.Render("Tip: enable Touch ID as default (password fallback): macup touchid --enable"))
	}
}
