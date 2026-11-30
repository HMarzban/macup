package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func main() {
	os.Exit(runMain(os.Args[1:]))
}

func runMain(args []string) int {
	fl, err := parseFlags(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: %v (try --help)\n", err)
		return 2
	}
	if fl.help {
		cfg, _ := config.Load()
		mode, _, theme := resolveUI(cfg, fl)
		if fl.subcmd != "" && printSubcmdUsage(fl.subcmd, theme) {
			return 0
		}
		printUsage(mode, theme)
		return 0
	}
	if fl.version {
		fmt.Printf("macup %s\n", config.BuildVersionString())
		return 0
	}
	if fl.subcmd == "completion" {
		return cmdCompletion(fl)
	}

	cfg, err := config.Load()
	if err != nil {
		if fl.subcmd == "config" && len(fl.subArgs) > 0 && (fl.subArgs[0] == "edit" || fl.subArgs[0] == "path") {
			// Allow editing or printing path even if config.toml has a syntax error!
			cfg = config.Default()
		} else {
			fmt.Fprintf(os.Stderr, "macup: %v (run 'macup config edit' to fix)\n", err)
			return 2
		}
	}

	if fl.touchID || fl.subcmd == "touchid" {
		return cmdTouchID(cfg, fl)
	}
	if fl.subcmd == "config" {
		return cmdConfig(cfg, fl)
	}
	if fl.subcmd == "settings" {
		return cmdSettings(cfg, fl)
	}
	if fl.subcmd == "icons" {
		ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stopSignals()
		return cmdIcons(ctx, cfg, fl)
	}

	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	store.SnapshotsKeep = cfg.SnapshotsKeep
	switch fl.subcmd {
	case "status":
		return cmdStatus(cfg, store, fl)
	case "history":
		return cmdHistory(cfg, store, fl)
	case "diff":
		return cmdDiff(cfg, store, fl)
	}

	// Build runner + find Homebrew (needed by run, check, doctor, audit, adopt, snapshot, and interactive report actions).
	execRunner := runner.NewExecRunner(nil)
	brew, baseEnv, brewErr := providers.FindBrew(cfg, execRunner)
	if brewErr == nil {
		execRunner.SetBaseEnv(baseEnv)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	switch fl.subcmd {
	case "init":
		return cmdInit(ctx, cfg, execRunner, brew, fl)
	case "autopilot":
		return cmdAutopilot(ctx, cfg, store, execRunner, brew, fl)
	case "rollback":
		return cmdRollback(ctx, cfg, store, execRunner, brew, fl)
	case "schedule":
		return cmdSchedule(ctx, cfg, store, execRunner, fl)
	case "daemon":
		return cmdDaemon(ctx, cfg, store, execRunner, brew, fl)
	case "pin":
		return cmdPin(ctx, cfg, store, execRunner, brew, fl, false)
	case "unpin":
		return cmdPin(ctx, cfg, store, execRunner, brew, fl, true)
	case "doctor":
		return cmdDoctor(ctx, cfg, store, execRunner, brew, fl)
	case "audit":
		return cmdAudit(ctx, cfg, execRunner, brew, fl)
	case "adopt":
		return cmdAdopt(ctx, cfg, execRunner, brew, fl)
	case "snapshot":
		return cmdSnapshot(ctx, cfg, store, brew, execRunner, fl)
	}
	if fl.last || fl.subcmd == "last" || fl.subcmd == "report" {
		return cmdLastOrReport(ctx, cfg, store, execRunner, brew, fl)
	}

	steps, catalog := providers.BuildSteps(ctx, cfg, execRunner, brew)

	if fl.subcmd == "providers" {
		return cmdProviders(cfg, catalog, fl)
	}
	if fl.list || fl.subcmd == "list" {
		return cmdList(cfg, steps, fl)
	}

	if fl.subcmd == "check" {
		fl.dryRun = true
	}

	estMap := store.LoadEstimates()
	host := readHostName()
	macosVer := readMacOSVersion()
	mode, iconRes, theme := resolveUI(cfg, fl)

	// Select steps (--only, native -i Step Picker, or all).
	selected, err := selectSteps(steps, estMap, host, macosVer, theme, fl)
	if err != nil {
		if errors.Is(err, errCancelled) {
			fmt.Println("Cancelled.")
			return 0
		}
		fmt.Fprintf(os.Stderr, "macup: %v\n", err)
		return 2
	}

	// Single-instance lock (skipped for read-only dry-run checks).
	var lock *state.Lock
	var lockOnce sync.Once
	releaseLock := func() {
		lockOnce.Do(func() {
			if lock != nil {
				lock.Release()
			}
		})
	}
	if !fl.dryRun {
		lock, err = store.AcquireLock()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 3
		}
		defer releaseLock()
	}

	ascii := mode == ui.ModeASCII
	isInteractiveTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	useTUI := mode != ui.ModeASCII && !fl.verbose && !fl.jsonOut && !fl.md && isInteractiveTTY

	// Sudo management: prime once upfront BEFORE starting the run clock/timeline
	// so time spent on Touch ID or typing a password doesn't show up as idle dots!
	sudoNeeded := false
	if !fl.dryRun {
		for _, st := range steps {
			if selected[st.ID] && st.NeedsSudo {
				sudoNeeded = true
				break
			}
		}
	}
	sudoMgr := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, ascii)
	sudoMgr.SetOnDeclineTouchID(func() {
		cfg.PreferTouchID = false
		_ = config.SetTOMLBool(cfg.ConfigPath, "prefer_touchid", false)
	})
	if sudoNeeded {
		sudoMgr.Prime(ctx, os.Stdout)
		defer sudoMgr.Stop()
	}

	runStart := time.Now()
	logFile, logPath, err := store.CreateLogFile(runStart)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: couldn't create log file: %v\n", err)
		return 1
	}
	defer logFile.Close()

	estTotal := engine.EstimateCriticalPathSec(steps, selected, estMap, !fl.serial)
	diskBefore := state.FreeDiskKiB()
	shared := engine.NewSharedState()
	if brew != nil {
		shared.BrewBin = brew.Bin
		shared.BrewPrefix = brew.Prefix
	}

	var logWriter io.Writer = logFile
	if fl.verbose {
		logWriter = io.MultiWriter(logFile, os.Stdout)
	}

	events := make(chan engine.Event, 256)
	readyCh := make(chan *state.RunRecord, 1)
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var runRec *state.RunRecord
	engDone := make(chan struct{})

	go func() {
		defer close(engDone)
		defer close(readyCh)
		if !fl.dryRun {
			runPreHooks(runCtx, cfg, execRunner, host)
		}
		plan, _ := store.LoadPlan()
		rules, _ := store.LoadRules()
		var rbHooks rollbackHookSet
		if !fl.dryRun {
			rbHooks = buildRollbackHooks(cfg, store, execRunner, brew, nil)
		}
		rec := engine.Execute(runCtx, engine.Options{
			Steps:            steps,
			Selected:         selected,
			Estimates:        estMap,
			Parallel:         !fl.serial,
			MaxWorkers:       cfg.MaxParallelSteps,
			DryRun:           fl.dryRun,
			Verbose:          fl.verbose,
			KeepRollbackKegs: cfg.Schedule.RollbackRetentionDays > 0,
			IncludeSnoozed:   fl.includeSnoozed,
			Store:            store,
			Plan:             plan,
			Rules:            rules,
			BeforePkgUpgrade: rbHooks.Before,
			AfterPkgUpgrade:  rbHooks.After,
			LogWriter:        logWriter,
			Events:           events,
			Shared:           shared,
			Config:           cfg,
			Runner:           execRunner,
			Sudo:             sudoMgr,
			RunStart:         runStart,
		})
		close(events)

		// Enrich, snapshot, persist, and release macup.lock BEFORE handing off to Interactive Report!
		rec.Trigger = "manual"
		if fl.dryRun {
			rec.Trigger = "check"
		}
		rec.Host = host
		rec.MacOS = macosVer
		rec.LogPath = logPath
		rec.LogShort = state.ShortPath(logPath)
		rec.MDPath = state.ShortPath(store.LastMDPath())
		rec.EstTotalSec = estTotal
		rec.DiskBeforeKiB = diskBefore
		rec.DiskAfterKiB = state.FreeDiskKiB()
		rec.SudoNeeded = sudoNeeded
		_, pwCount, pwMaybe := sudoMgr.Stats()
		rec.PasswordCount = pwCount
		rec.PasswordMaybe = pwMaybe
		rec.RebootNotice = detectRebootNotice(logPath)

		if !fl.dryRun && cfg.AutoSnapshot && rec.Result != "interrupted" && rec.SelectedSteps == rec.TotalSteps {
			brewBin := ""
			if brew != nil {
				brewBin = brew.Bin
			}
			if _, err := state.CaptureSnapshot(context.Background(), store, brewBin, cfg.NVMDir, host, macosVer, shared.GetUnmanagedApps()); err == nil {
				rec.SnapshotPath = state.ShortPath(store.SnapshotPath())
			}
		}

		summaryASCII := persistRunRecord(store, rec, !fl.dryRun)
		if !fl.dryRun {
			_ = store.SavePending(buildPendingFromRun(rec, "manual"))
			runPostHooks(context.Background(), cfg, execRunner, rec)
		} else if rec.SelectedSteps == rec.TotalSteps {
			// Persist read-only check findings so `macup status` works right after `macup check`!
			_ = store.SavePending(buildPendingFromRun(rec, "check"))
		}
		_, _ = fmt.Fprintf(logFile, "\n%s", summaryASCII)
		releaseLock()

		// Deliver macOS notification synchronously (5s timeout) and suppress fast (<15s) clean interactive runs.
		if cfg.Notify && !fl.plain && !fl.dryRun && term.IsTerminal(int(os.Stdout.Fd())) && (rec.DurationSec >= 15 || len(rec.Failures) > 0) {
			nctx, ncancel := context.WithTimeout(context.Background(), 5*time.Second)
			sendNotification(nctx, execRunner, "macup", notificationSummary(rec))
			ncancel()
		}

		runRec = rec
		readyCh <- rec
	}()

	autoExit := cfg.AutoExit || fl.noStay || fl.exitCode
	if fl.stayOpen || fl.interactive {
		autoExit = false
	}

	openedReport := false
	if useTUI {
		actions := buildReportActions(cfg, store, execRunner, brew, steps, sudoMgr, shared)
		model := ui.NewTUIModel(ui.TUIConfig{
			Theme:    theme,
			Steps:    steps,
			Selected: selected,
			Est:      estMap,
			EstTotal: estTotal,
			Events:   events,
			ReadyCh:  readyCh,
			Cancel:   cancelRun,
			RunStart: runStart,
			Host:     host,
			MacOS:    macosVer,
			LogShort: state.ShortPath(logPath),
			DryRun:   fl.dryRun,
			Parallel: !fl.serial,
			AutoExit: autoExit,
			Actions:  actions,
		})
		prog := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
		sudoMgr.SetTUIHooks(
			func() { _ = prog.ReleaseTerminal() },
			func() { _ = prog.RestoreTerminal() },
		)
		finalModel, err := prog.Run()
		if err != nil {
			cancelRun()
		}
		// Drain any remaining engine events after TUI exit so engine.Execute can never block
		// on a full event channel while winding down.
		go func() {
			for range events {
			}
		}()
		<-engDone
		if tm, ok := finalModel.(ui.TUIModel); ok {
			openedReport = tm.OpenedReport()
			if tm.Result() != nil {
				runRec = tm.Result()
			}
		}
	} else {
		streamPlainEvents(events, theme, fl.verbose, fl.jsonOut)
		<-engDone
	}

	if runRec == nil {
		return 1
	}

	// Output final scrollback card / JSON / Markdown.
	cols := termWidth()
	switch {
	case fl.jsonOut:
		printJSON(runRec)
	case fl.md:
		fmt.Print(ui.RenderReport(runRec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true}))
	default:
		cardMode := fl.cardMode
		if openedReport && !fl.full && fl.cardMode == "auto" {
			cardMode = "receipt" // cohesive compact scrollback receipt after exploring the Interactive Report!
		}
		card := ui.RenderReport(runRec, ui.ReportOptions{
			Width:    ui.StaticWidth(cols),
			Mode:     mode,
			Icons:    iconRes.Effective,
			Full:     fl.full,
			CardMode: cardMode,
		})
		fmt.Print("\n" + ui.ShellMargin(card, cols))
	}

	asked, _, _ := sudoMgr.Stats()
	if asked && cfg.PreferTouchID && sudoMgr.IsTTY() && !sudoMgr.TouchIDOn() && !fl.jsonOut && !fl.md {
		fmt.Println(" " + theme.Dim.Render("Tip: enable Touch ID as default (password fallback): macup touchid --enable"))
	}

	if runRec.Result == "interrupted" {
		return 130
	}
	if len(runRec.Failures) > 0 {
		return 1
	}
	if fl.exitCode && fl.dryRun {
		if hasPendingDryRunUpdates(runRec) {
			return 10
		}
	}
	return 0
}

func hasPendingDryRunUpdates(rec *state.RunRecord) bool {
	if rec == nil {
		return false
	}
	if p := buildPendingFromRun(rec, "check"); p != nil && p.TotalPending > 0 {
		return true
	}
	for _, st := range rec.Steps {
		if len(st.Changes) > 0 || len(st.MacOSUpdates) > 0 || len(st.SparkleUpdates) > 0 {
			return true
		}
		for _, dc := range st.DeferredCasks {
			if !isBlockedOrSnoozedDeferred(dc) {
				return true
			}
		}
		if st.ID == "mas" && len(st.Details) > 0 {
			return true
		}
	}
	return false
}
