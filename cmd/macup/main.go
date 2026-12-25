package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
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

var (
	preflightRouteCheck   = runner.CheckNetworkRoute
	preflightPollInterval = 1500 * time.Millisecond
	preflightGraceWait    = 15 * time.Second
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
			cfg = config.DefaultWithPath()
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
	// These local views and the quick setup path never remember terminal preferences.
	switch fl.subcmd {
	case "status":
		return cmdStatus(cfg, store, fl)
	case "plan":
		return cmdPlan(cfg, store, fl)
	case "fleet":
		return cmdFleet(cfg, store, fl, os.Stdin)
	case "menubar":
		return cmdMenuBar(cfg, store, fl)
	case "init":
		if fl.quick || fl.dryRun || fl.jsonOut {
			return quickSetup(cfg, fl)
		}
	}
	if !fl.dryRun && fl.subcmd != "doctor" && fl.subcmd != "check" {
		recordPreferredTerminal(store)
	}
	switch fl.subcmd {
	case "history":
		return cmdHistory(cfg, store, fl)
	case "diff":
		return cmdDiff(cfg, store, fl)
	case "open":
		ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stopSignals()
		return cmdOpen(ctx, cfg, store, runner.NewExecRunner(nil), fl)
	case "notify":
		ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stopSignals()
		return cmdNotify(ctx, cfg, store, runner.NewExecRunner(nil), fl)
	}

	// Build runner + find Homebrew (needed by run, check, doctor, audit, adopt, snapshot, and interactive report actions).
	execRunner := runner.NewExecRunner(nil)
	brew, baseEnv, brewErr := providers.FindBrew(cfg, execRunner)
	if brewErr == nil {
		execRunner.SetBaseEnv(baseEnv)
	} else {
		execRunner.SetBaseEnv(providers.DefaultUserBaseEnv())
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
		return cmdAdopt(ctx, cfg, store, execRunner, brew, fl)
	case "snapshot":
		return cmdSnapshot(ctx, cfg, store, brew, execRunner, fl)
	}
	if fl.last || fl.subcmd == "last" || fl.subcmd == "report" {
		code, relaunch := cmdLastOrReport(ctx, cfg, store, execRunner, brew, fl)
		if relaunch == ui.RelaunchNone || ctx.Err() != nil {
			return code
		}
		applyRelaunchFlags(&fl, relaunch)
		if freshCfg, err := config.Load(); err == nil {
			cfg = freshCfg
		}
	} else if fl.subcmd == "providers" || fl.list || fl.subcmd == "list" {
		steps, catalog := providers.BuildSteps(ctx, cfg, execRunner, brew)
		if fl.subcmd == "providers" {
			return cmdProviders(cfg, catalog, fl)
		}
		return cmdList(cfg, steps, fl)
	}

	for {
		code, relaunch := runInteractivePipeline(ctx, cfg, store, execRunner, brew, fl)
		if relaunch == ui.RelaunchNone || ctx.Err() != nil {
			return code
		}
		applyRelaunchFlags(&fl, relaunch)
		if freshCfg, err := config.Load(); err == nil {
			cfg = freshCfg
		}
	}
}

func applyRelaunchFlags(fl *cliFlags, mode ui.RelaunchMode) {
	fl.subcmd = "run"
	fl.last = false
	fl.tab = ""
	fl.only = ""
	fl.exitCode = false
	fl.noStay = false
	fl.stayOpen = true
	fl.dryRun = mode == ui.RelaunchCheck
	fl.interactive = mode == ui.RelaunchPicker
}

func runInteractivePipeline(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) (int, ui.RelaunchMode) {
	if ctx == nil {
		ctx = context.Background()
	}
	steps, catalog := providers.BuildSteps(ctx, cfg, execRunner, brew)

	if fl.subcmd == "check" {
		fl.dryRun = true
	}

	estMap := store.LoadEstimates()
	host := readHostName()
	macosVer := readMacOSVersion()
	mode, iconRes, theme := resolveUI(cfg, fl)

	// Select steps (--only, native -i Step Picker, or all).
	selected, err := selectStepsWithContext(ctx, steps, catalog, estMap, host, macosVer, theme, fl)
	if err != nil {
		if errors.Is(err, errCancelled) {
			fmt.Println("Cancelled.")
			return 0, ui.RelaunchNone
		}
		fmt.Fprintf(os.Stderr, "macup: %v\n", err)
		return 2, ui.RelaunchNone
	}

	isInteractiveTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	selectedSteps := make([]*engine.Step, 0, len(steps))
	for _, st := range steps {
		if selected[st.ID] {
			selectedSteps = append(selectedSteps, st)
		}
	}
	preflightCode, offlineDryRun, preflightStop := preflightNetworkCheckWithTheme(ctx, execRunner, selectedSteps, fl, isInteractiveTTY, theme, os.Stderr)
	if preflightStop {
		return preflightCode, ui.RelaunchNone
	}

	// Single-instance lock (skipped for read-only dry-run checks).
	var lockGuard lockHolder
	if !fl.dryRun {
		if err := lockGuard.acquire(store); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 3, ui.RelaunchNone
		}
		defer lockGuard.releaseActive()
	}
	releaseLock := lockGuard.releaseActive

	rules, err := store.LoadRules()
	if err != nil {
		fmt.Fprintln(os.Stderr, "macup: cannot read update rules")
		return 1, ui.RelaunchNone
	}
	ascii := mode == ui.ModeASCII
	useTUI := mode != ui.ModeASCII && !fl.verbose && !fl.jsonOut && !fl.md && !fl.exitCode && isInteractiveTTY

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
	defer sudoMgr.Stop()
	sudoMgr.SetOnDeclineTouchID(func() {
		cfg.PreferTouchID = false
		_ = config.SetTOMLBool(cfg.ConfigPath, "prefer_touchid", false)
	})
	if sudoNeeded {
		if ctx.Err() != nil {
			return 130, ui.RelaunchNone
		}
		if sudoIsTTYFn(sudoMgr) {
			sudoOut := os.Stdout
			if fl.jsonOut || fl.md {
				sudoOut = os.Stderr
			}
			if err := lockGuard.releaseAroundPrime(ctx, store, sudoMgr, sudoOut); err != nil {
				if ctx.Err() != nil {
					return 130, ui.RelaunchNone
				}
				fmt.Fprintf(os.Stderr, "%v\n", err)
				return 3, ui.RelaunchNone
			}
		}
	}

	runStart := time.Now()
	logFile, logPath, err := store.CreateLogFile(runStart)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: couldn't create log file: %v\n", err)
		return 1, ui.RelaunchNone
	}
	defer logFile.Close()

	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(cfg.StateDir)
	defer cleanupNeutralDir()

	estTotal := engine.EstimateCriticalPathSec(steps, selected, estMap, !fl.serial)
	diskBefore := state.FreeDiskKiB()
	shared := engine.NewSharedState()
	if offlineDryRun {
		shared.SetNetworkAborted(false)
	}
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
	var cacheErr error
	engDone := make(chan struct{})

	go func() {
		defer close(engDone)
		defer close(readyCh)
		if !fl.dryRun {
			runPreHooks(runCtx, cfg, execRunner, host)
		}
		plan, _ := store.LoadPlan()
		netMaxWait := time.Duration(0)
		if fl.dryRun || fl.exitCode {
			netMaxWait = -1
		}
		opts := engine.Options{
			Steps:            steps,
			Selected:         selected,
			Estimates:        estMap,
			Parallel:         !fl.serial,
			MaxWorkers:       cfg.MaxParallelSteps,
			DryRun:           fl.dryRun,
			ReadOnlyCache:    fl.exitCode,
			Verbose:          fl.verbose,
			KeepRollbackKegs: cfg.Schedule.RollbackRetentionDays > 0,
			IncludeSnoozed:   fl.includeSnoozed,
			NeutralDir:       neutralDir,
			Store:            store,
			Plan:             plan,
			Rules:            rules,
			LogWriter:        logWriter,
			Events:           events,
			Shared:           shared,
			Config:           cfg,
			Runner:           execRunner,
			Sudo:             sudoMgr,
			RunStart:         runStart,
			NetworkMaxWait:   netMaxWait,
		}
		applyNetworkOptions(&opts, execRunner)
		rec := engine.Execute(runCtx, opts)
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
			brewBin, brewPrefix := "", ""
			if brew != nil {
				brewBin = brew.Bin
				brewPrefix = brew.Prefix
			}
			snapOpts := state.SnapshotOptions{
				BrewPrefix: brewPrefix,
				NeutralDir: neutralDir,
			}
			if _, err := state.CaptureSnapshot(context.Background(), store, brewBin, cfg.NVMDir, host, macosVer, shared.GetUnmanagedApps(), snapOpts); err == nil {
				rec.SnapshotPath = state.ShortPath(store.SnapshotPath())
			}
		}

		netAborted, _ := shared.NetworkAborted()
		summaryASCII := persistRunRecord(store, rec, !fl.dryRun)
		nowDone := time.Now()
		var runProj *triage.Projection
		if !fl.dryRun {
			if !netAborted || rec.TotalChanges > 0 {
				_, runProj, cacheErr = automate.SyncPendingFromRun(store, rec, rules, "manual", false, nowDone)
			}
			if rec.Result != "interrupted" {
				runPostHooks(context.Background(), cfg, execRunner, rec)
			}
		} else if !fl.exitCode && !offlineDryRun && !netAborted && rec.SelectedSteps == rec.TotalSteps {
			// Persist read-only check findings so `macup status` works right after `macup check`!
			// Never overwrite pending.json during scripted `macup check --exit-code`.
			_, runProj, cacheErr = automate.SyncPendingFromRun(store, rec, rules, "check", false, nowDone)
		}
		if runProj == nil {
			runProj = triage.FromRun(rec, rules, nowDone)
		}
		_, _ = fmt.Fprintf(logFile, "\n%s", summaryASCII)
		releaseLock()

		// Deliver macOS notification synchronously (25s ceiling for cold macup.app build;
		// SendRichNotification enforces tighter per-phase budgets internally).
		if cfg.Notify && !fl.plain && !fl.dryRun && term.IsTerminal(int(os.Stdout.Fd())) && (rec.DurationSec >= 15 || len(rec.Failures) > 0 || runProj.CriticalCount() > 0) {
			nctx, ncancel := context.WithTimeout(context.Background(), 25*time.Second)
			_, _ = automate.SendRichNotification(nctx, execRunner, buildRunNotification(rec, rules), notifierConfigFor(cfg, store))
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
	relaunch := ui.RelaunchNone
	if useTUI {
		actions := buildReportActions(cfg, store, execRunner, brew, steps, sudoMgr, shared, theme)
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
		finalModel, err := runLiveTUIProgram(ctx, model, sudoMgr, cancelRun, tea.WithAltScreen(), tea.WithMouseCellMotion())
		// Drain any remaining engine events after TUI exit so engine.Execute can never block
		// on a full event channel while winding down.
		go func() {
			for range events {
			}
		}()
		<-engDone
		if tm, ok := finalModel.(ui.TUIModel); ok {
			openedReport = tm.OpenedReport()
			relaunch = tm.RelaunchMode()
			if tm.Result() != nil {
				runRec = tm.Result()
			}
		}
		if errors.Is(err, tea.ErrProgramKilled) || ctx.Err() != nil {
			relaunch = ui.RelaunchNone
			if runRec == nil {
				return 130, ui.RelaunchNone
			}
		}
	} else {
		streamPlainEvents(events, steps, theme, fl.verbose, fl.jsonOut || fl.md)
		<-engDone
	}

	if relaunch != ui.RelaunchNone {
		return 0, relaunch
	}

	if runRec == nil {
		return 1, ui.RelaunchNone
	}

	// Output final scrollback card / JSON / Markdown.
	cols := termWidth()
	switch {
	case fl.jsonOut:
		if printJSON(runRec) != 0 {
			return 1, ui.RelaunchNone
		}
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
			Rules:    rules,
		})
		fmt.Print("\n" + ui.ShellMargin(card, cols))
	}

	asked, _, _ := sudoMgr.Stats()
	if asked && cfg.PreferTouchID && sudoMgr.IsTTY() && !sudoMgr.TouchIDOn() && !fl.jsonOut && !fl.md {
		fmt.Println(" " + theme.Dim.Render("Tip: enable Touch ID as default (password fallback): macup touchid --enable"))
	}

	if runRec.Result == "interrupted" {
		return 130, ui.RelaunchNone
	}
	if cacheErr != nil {
		fmt.Fprintln(os.Stderr, "macup: could not save results. Cached status and plan may be out of date.")
		return 1, ui.RelaunchNone
	}
	if len(runRec.Failures) > 0 {
		return 1, ui.RelaunchNone
	}
	if fl.exitCode && fl.dryRun {
		if aborted, _ := shared.NetworkAborted(); offlineDryRun || aborted {
			return 1, ui.RelaunchNone
		}
		// An incomplete advisory lookup does not erase an observed update.
		if hasPendingDryRunUpdatesWithRules(runRec, rules, fl.includeSnoozed) {
			return 10, ui.RelaunchNone
		}
		if triage.CheckIncomplete(runRec) {
			return 1, ui.RelaunchNone
		}
	}
	return 0, ui.RelaunchNone
}

func preflightNetworkCheckWithTheme(ctx context.Context, r runner.Runner, selected []*engine.Step, fl cliFlags, isTTY bool, theme ui.Theme, stderr io.Writer) (exitCode int, offlineDryRun bool, stop bool) {
	if fl.force {
		return 0, false, false
	}
	needsNetwork := false
	for _, st := range selected {
		if st != nil && !st.LocalOnly {
			needsNetwork = true
			break
		}
	}
	if !needsNetwork {
		return 0, false, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 130, false, true
	}
	if stderr == nil {
		stderr = io.Discard
	}

	online, detail := preflightRouteCheck(ctx, r)
	if ctx.Err() != nil {
		return 130, false, true
	}
	if online {
		return 0, false, false
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = "no active network route"
	}

	ascii := fl.plain || !isTTY || theme.IsASCII()
	ic := theme.Icons
	warnIcon := ic.Wifi
	if warnIcon == "" {
		warnIcon = ic.StatusWarn
	}

	if fl.dryRun {
		if isTTY && !fl.jsonOut && !fl.md {
			if ascii {
				_, _ = fmt.Fprintf(stderr, "macup: network offline (%s) - running offline check.\n", ui.SanitizeText(detail, true))
			} else {
				_, _ = fmt.Fprintf(stderr, "%s  %s%s\n",
					theme.YellowB.Render(warnIcon),
					theme.Bold.Render("Network offline"),
					theme.Dim.Render(" ("+ui.SanitizeText(detail, false)+") — running offline check (local scans still run)."),
				)
			}
		}
		return 0, true, false
	}

	if !isTTY || fl.plain || fl.jsonOut || fl.md {
		cleanDetail := ui.SanitizeText(detail, true)
		if cleanDetail == "" {
			cleanDetail = "no active network route"
		}
		_, _ = fmt.Fprintf(stderr, "macup: network offline (%s). Reconnect and re-run, or pass --force.\n", cleanDetail)
		return 1, false, true
	}

	clearLine := ""
	if !ascii {
		clearLine = "\r\033[2K"
	}
	printOfflineErr := func(d string, hadWait bool) {
		clean := ui.SanitizeText(d, ascii)
		if ascii {
			_, _ = fmt.Fprintf(stderr, "Network offline (%s). Reconnect to Wi-Fi/VPN and re-run, or pass --force to run anyway.\n", clean)
			return
		}
		prefix := ""
		if hadWait {
			prefix = clearLine
		}
		_, _ = fmt.Fprintf(stderr, "%s%s  %s%s%s%s\n",
			prefix,
			theme.RedBold.Render(ic.StatusFail),
			theme.Bold.Render("Network offline"),
			theme.Dim.Render(" ("+clean+"). Reconnect to Wi-Fi/VPN and re-run, or pass "),
			theme.Cyan.Render("--force"),
			theme.Dim.Render(" to run anyway."),
		)
	}
	grace := preflightGraceWait
	if grace <= 0 {
		printOfflineErr(detail, false)
		return 1, false, true
	}
	graceSec := max(1, int(grace.Round(time.Second)/time.Second))
	writeWait := func(remSec int, initial bool) {
		if ascii {
			if initial {
				_, _ = fmt.Fprintf(stderr, "Network offline - waiting up to %ds for Wi-Fi/VPN (Ctrl+C to cancel)...\n", remSec)
			}
			return
		}
		prefix := clearLine
		waitTxt := fmt.Sprintf(" — waiting %ds for Wi-Fi/VPN (Ctrl+C to cancel)…", remSec)
		if initial {
			prefix = ""
			waitTxt = fmt.Sprintf(" — waiting up to %ds for Wi-Fi/VPN (Ctrl+C to cancel)…", remSec)
		}
		_, _ = fmt.Fprintf(stderr, "%s%s  %s%s",
			prefix,
			theme.YellowB.Render(warnIcon),
			theme.Bold.Render("Network offline"),
			theme.Dim.Render(waitTxt),
		)
	}
	writeWait(graceSec, true)
	lastSec := graceSec
	deadlineAt := time.Now().Add(grace)

	interval := preflightPollInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	clearCancel := func() {
		if !ascii {
			_, _ = fmt.Fprint(stderr, clearLine+"\n")
		}
	}

	for {
		if ctx.Err() != nil {
			clearCancel()
			return 130, false, true
		}
		select {
		case <-ctx.Done():
			clearCancel()
			return 130, false, true
		case <-deadline.C:
			printOfflineErr(detail, true)
			return 1, false, true
		case <-ticker.C:
			on, det := preflightRouteCheck(ctx, r)
			if ctx.Err() != nil {
				clearCancel()
				return 130, false, true
			}
			if on {
				if ascii {
					_, _ = fmt.Fprintln(stderr, "Network connected - starting update.")
				} else {
					_, _ = fmt.Fprintf(stderr, "%s%s  %s%s\n",
						clearLine,
						theme.GreenBold.Render(ic.StatusOK),
						theme.Bold.Render("Network connected"),
						theme.Dim.Render(" — starting update."),
					)
				}
				return 0, false, false
			}
			if d := strings.TrimSpace(det); d != "" {
				detail = d
			}
			if rem := max(1, int((time.Until(deadlineAt)+500*time.Millisecond)/time.Second)); rem < lastSec {
				lastSec = rem
				writeWait(rem, false)
			}
		}
	}
}

func runLiveTUIProgram(ctx context.Context, model ui.TUIModel, sudoMgr *runner.SudoManager, cancelRun context.CancelFunc, opts ...tea.ProgramOption) (tea.Model, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = append(append([]tea.ProgramOption(nil), opts...), tea.WithContext(ctx))
	prog := tea.NewProgram(model, opts...)
	if sudoMgr != nil {
		sudoMgr.SetTUIHooks(
			func() { _ = prog.ReleaseTerminal() },
			func() { _ = prog.RestoreTerminal() },
		)
	}
	finalModel, err := prog.Run()
	if err != nil || ctx.Err() != nil {
		if cancelRun != nil {
			cancelRun()
		}
	}
	return finalModel, err
}

func hasPendingDryRunUpdatesWithRules(rec *state.RunRecord, rules *state.RuleSet, includeSnoozed bool) bool {
	return triage.FromRun(rec, rules, time.Now()).HasInstallableUpdates(includeSnoozed)
}
