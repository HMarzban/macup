package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

type cliFlags struct {
	subcmd      string
	subArgs     []string
	only        string
	interactive bool
	dryRun      bool
	list        bool
	last        bool
	lastN       int
	full        bool
	md          bool
	jsonOut     bool
	cardMode    string // auto | compact | full
	verbose     bool
	plain       bool
	serial      bool
	stayOpen    bool
	noStay      bool
	touchID     bool
	enable      bool
	deep        bool
	prompt      bool
	force       bool
	since       string
	complete    bool
	version     bool
	help        bool
}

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
		printUsage(detectRenderMode(fl))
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

	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	if fl.subcmd == "status" {
		return cmdStatus(cfg, store, fl)
	}
	if fl.subcmd == "history" {
		return cmdHistory(store, fl)
	}
	if fl.subcmd == "diff" {
		return cmdDiff(store, fl)
	}

	// Build runner + find Homebrew (needed by run, check, doctor, audit, adopt, snapshot, and interactive report actions).
	execRunner := runner.NewExecRunner(nil)
	brew, baseEnv, brewErr := providers.FindBrew(cfg, execRunner)
	if brewErr == nil {
		execRunner.SetBaseEnv(baseEnv)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	if fl.subcmd == "init" {
		return cmdInit(ctx, cfg, execRunner, brew, fl)
	}
	if fl.subcmd == "schedule" {
		return cmdSchedule(ctx, cfg, store, execRunner, fl)
	}
	if fl.subcmd == "daemon" {
		return cmdDaemon(ctx, cfg, store, execRunner, brew, fl)
	}
	if fl.subcmd == "pin" {
		return cmdPin(ctx, cfg, execRunner, brew, fl, false)
	}
	if fl.subcmd == "unpin" {
		return cmdPin(ctx, cfg, execRunner, brew, fl, true)
	}
	if fl.subcmd == "doctor" {
		return cmdDoctor(ctx, cfg, store, execRunner, brew, fl)
	}
	if fl.last || fl.subcmd == "last" || fl.subcmd == "report" {
		return cmdLastOrReport(ctx, cfg, store, execRunner, brew, fl)
	}
	if fl.subcmd == "audit" {
		return cmdAudit(ctx, cfg, execRunner, brew, fl)
	}
	if fl.subcmd == "adopt" {
		return cmdAdopt(ctx, cfg, execRunner, brew, fl)
	}
	if fl.subcmd == "snapshot" {
		return cmdSnapshot(ctx, cfg, store, brew, execRunner, fl)
	}

	steps, catalog := providers.BuildSteps(ctx, cfg, execRunner, brew)

	if fl.subcmd == "providers" {
		return cmdProviders(catalog, fl)
	}
	if fl.list || fl.subcmd == "list" {
		return cmdList(steps, fl)
	}

	if fl.subcmd == "check" {
		fl.dryRun = true
	}

	estMap := store.LoadEstimates()
	host := readHostName()
	macosVer := readMacOSVersion()

	// Select steps (--only, native -i Step Picker, or all).
	selected, err := selectSteps(steps, estMap, host, macosVer, fl)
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

	mode := detectRenderMode(fl)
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

	estTotal := calcDAGTotalEst(steps, selected, estMap, !fl.serial)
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
		rec := engine.Execute(runCtx, engine.Options{
			Steps:      steps,
			Selected:   selected,
			Estimates:  estMap,
			Parallel:   !fl.serial,
			MaxWorkers: cfg.MaxParallelSteps,
			DryRun:     fl.dryRun,
			Verbose:    fl.verbose,
			LogWriter:  logWriter,
			Events:     events,
			Shared:     shared,
			Config:     cfg,
			Runner:     execRunner,
			Sudo:       sudoMgr,
			RunStart:   runStart,
		})
		close(events)

		// Enrich, snapshot, persist, and release macup.lock BEFORE handing off to Interactive Report!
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

		summaryASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: false, CardMode: "auto"})
		fullASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: true, CardMode: "full"})
		mdReport := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true})
		if !fl.dryRun {
			_ = store.SaveRun(rec, summaryASCII, fullASCII, mdReport)
			_ = store.SavePending(buildPendingFromRun(rec, "manual"))
			runPostHooks(context.Background(), cfg, execRunner, rec)
		}
		_, _ = fmt.Fprintf(logFile, "\n%s", summaryASCII)
		releaseLock()

		if cfg.Notify && !fl.plain && !fl.dryRun && term.IsTerminal(int(os.Stdout.Fd())) {
			sendNotification("macup", notificationSummary(rec))
		}

		runRec = rec
		readyCh <- rec
	}()

	autoExit := cfg.AutoExit || fl.noStay
	if fl.stayOpen || fl.interactive {
		autoExit = false
	}

	openedReport := false
	if useTUI {
		actions := buildReportActions(cfg, store, execRunner, brew, steps, sudoMgr, shared)
		model := ui.NewTUIModel(ui.TUIConfig{
			Theme:    ui.NewTheme(mode),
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
		prog := tea.NewProgram(model, tea.WithAltScreen())
		sudoMgr.SetTUIHooks(
			func() { _ = prog.ReleaseTerminal() },
			func() { _ = prog.RestoreTerminal() },
		)
		finalModel, err := prog.Run()
		if err != nil {
			cancelRun()
		}
		<-engDone
		if tm, ok := finalModel.(ui.TUIModel); ok {
			openedReport = tm.OpenedReport()
			if tm.Result() != nil {
				runRec = tm.Result()
			}
		}
	} else {
		streamPlainEvents(events, mode, fl.verbose, fl.jsonOut)
		<-engDone
	}

	if runRec == nil {
		return 1
	}

	// Output final scrollback card / JSON / Markdown.
	cols := termWidth()
	switch {
	case fl.jsonOut:
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(runRec)
	case fl.md:
		fmt.Print(ui.RenderReport(runRec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true}))
	default:
		cardMode := fl.cardMode
		if openedReport && !fl.full && fl.cardMode == "auto" {
			cardMode = "receipt" // cohesive compact scrollback receipt after exploring the Interactive Report!
		}
		card := ui.RenderReport(runRec, ui.ReportOptions{
			Width:    cols - 1,
			Mode:     mode,
			Full:     fl.full,
			CardMode: cardMode,
		})
		fmt.Print("\n" + card)
	}

	asked, _, _ := sudoMgr.Stats()
	if asked && sudoMgr.IsTTY() && !sudoMgr.TouchIDOn() && !fl.jsonOut && !fl.md {
		theme := ui.NewTheme(mode)
		fmt.Println(" " + theme.Dim.Render("Tip: enable Touch ID as default (password fallback): macup touchid --enable"))
	}

	if runRec.Result == "interrupted" {
		return 130
	}
	if len(runRec.Failures) > 0 {
		return 1
	}
	return 0
}

// ---- Interactive Report Actions (tea.ExecCommand wrappers) ----

func buildReportActions(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, allSteps []*engine.Step, sudoMgr *runner.SudoManager, shared *engine.SharedState) ui.ReportActions {
	var preloaded []state.UnmanagedApp
	if shared != nil {
		preloaded = shared.GetUnmanagedApps()
	}
	return ui.ReportActions{
		PreloadedApps: preloaded,
		BuildAdoptExec: func(appName, cask string, force bool) (tea.ExecCommand, *ui.AdoptExecResult) {
			res := &ui.AdoptExecResult{AppName: appName, Cask: cask}
			cmd := &adoptExecCmd{
				cfg:     cfg,
				brew:    brew,
				sudoMgr: sudoMgr,
				appName: appName,
				cask:    cask,
				force:   force,
				res:     res,
			}
			return cmd, res
		},
		BuildBatchAdoptExec: func(casks []string, force bool) (tea.ExecCommand, *ui.BatchAdoptExecResult) {
			res := &ui.BatchAdoptExecResult{}
			cmd := &batchAdoptExecCmd{
				cfg:     cfg,
				brew:    brew,
				sudoMgr: sudoMgr,
				casks:   append([]string(nil), casks...),
				force:   force,
				res:     res,
			}
			return cmd, res
		},
		BuildRetryExec: func(stepIDs []string) (tea.ExecCommand, *ui.RetryExecResult) {
			res := &ui.RetryExecResult{StepIDs: stepIDs}
			cmd := &retryExecCmd{
				cfg:        cfg,
				execRunner: execRunner,
				brew:       brew,
				allSteps:   allSteps,
				sudoMgr:    sudoMgr,
				stepIDs:    stepIDs,
				res:        res,
			}
			return cmd, res
		},
		BuildDeferredUpgradeExec: func(appName, cask string) (tea.ExecCommand, *ui.DeferredUpgradeExecResult) {
			res := &ui.DeferredUpgradeExecResult{AppName: appName, Cask: cask}
			cmd := &deferredUpgradeExecCmd{
				cfg:     cfg,
				brew:    brew,
				sudoMgr: sudoMgr,
				appName: appName,
				cask:    cask,
				res:     res,
			}
			return cmd, res
		},
		PinPackage: func(group, name string) (string, error) {
			if group == "Formulae" {
				if brew == nil {
					return "", errors.New("Homebrew not found")
				}
				r := execRunner.Run(context.Background(), runner.CmdSpec{
					Name:    brew.Bin,
					Args:    []string{"pin", name},
					Timeout: 15 * time.Second,
				})
				if r.ExitCode != 0 {
					return "", errors.New(firstErrSummary(r.Output, r.ExitCode))
				}
				return fmt.Sprintf("Pinned formula %s (unpin anytime: macup unpin %s)", name, name), nil
			}
			if err := config.ToggleIgnoreCask(cfg.ConfigPath, name, true); err != nil {
				return "", err
			}
			return fmt.Sprintf("Pinned cask %s in ignore_casks (unpin anytime: macup unpin %s)", name, name), nil
		},
		ScanApps: func(force bool) []state.UnmanagedApp {
			if !force && shared != nil {
				if cached := shared.GetUnmanagedApps(); len(cached) > 0 {
					return cached
				}
			}
			return providers.ScanUnmanagedApps(context.Background(), execRunner, cfg, brew, cfg.CheckSparkleUpdates)
		},
		LoadHistory: func() []*state.RunRecord {
			return store.LoadRecentRuns(0)
		},
		RunDoctor: func() ui.DoctorReport {
			return runDoctorReport(context.Background(), cfg, store, execRunner, brew)
		},
		PersistRun: func(rec *state.RunRecord) {
			summaryASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: false, CardMode: "auto"})
			fullASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: true, CardMode: "full"})
			mdReport := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true})
			_ = store.SaveRun(rec, summaryASCII, fullASCII, mdReport)
		},
	}
}

type batchAdoptExecCmd struct {
	cfg     *config.Config
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	casks   []string
	force   bool
	res     *ui.BatchAdoptExecResult

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (b *batchAdoptExecCmd) SetStdin(r io.Reader)  { b.stdin = r }
func (b *batchAdoptExecCmd) SetStdout(w io.Writer) { b.stdout = w }
func (b *batchAdoptExecCmd) SetStderr(w io.Writer) { b.stderr = w }

func (b *batchAdoptExecCmd) Run() error {
	out := b.stdout
	if out == nil {
		out = os.Stdout
	}
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	flag := "--adopt"
	if b.force {
		flag = "--force"
	}
	_, _ = fmt.Fprintf(out, "\n==> Adopting %d selected apps via: brew install --cask %s …\n\n", len(b.casks), flag)
	if b.sudoMgr != nil && !b.sudoMgr.Valid() {
		b.sudoMgr.Prime(context.Background(), out)
	}
	env := os.Environ()
	if b.sudoMgr != nil && b.sudoMgr.Valid() && !b.cfg.BrewSudoReset {
		env = append(env, "HOMEBREW_SUDO_CHECKED=1")
	}
	for _, cask := range b.casks {
		_, _ = fmt.Fprintf(out, "==> %s\n", cask)
		cmd := exec.Command(b.brew.Bin, "install", "--cask", flag, cask)
		cmd.Stdin = b.stdin
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.Env = env
		if err := cmd.Run(); err != nil {
			b.res.Failed = append(b.res.Failed, cask)
			_, _ = fmt.Fprintf(out, "✘ %s failed: %v\n\n", cask, err)
		} else {
			b.res.Adopted = append(b.res.Adopted, cask)
			_, _ = fmt.Fprintf(out, "✔ %s adopted\n\n", cask)
		}
	}
	if len(b.res.Failed) > 0 {
		_, _ = fmt.Fprintf(out, "Finished with %d failure(s). Press Enter to return to macup report…", len(b.res.Failed))
		_, _ = bufio.NewReader(b.stdin).ReadString('\n')
	}
	return nil
}

type adoptExecCmd struct {
	cfg     *config.Config
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	appName string
	cask    string
	force   bool
	res     *ui.AdoptExecResult

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (a *adoptExecCmd) SetStdin(r io.Reader)  { a.stdin = r }
func (a *adoptExecCmd) SetStdout(w io.Writer) { a.stdout = w }
func (a *adoptExecCmd) SetStderr(w io.Writer) { a.stderr = w }

func (a *adoptExecCmd) Run() error {
	out := a.stdout
	if out == nil {
		out = os.Stdout
	}
	if a.brew == nil {
		a.res.Err = errors.New("Homebrew not found")
		return a.res.Err
	}
	flag := "--adopt"
	if a.force {
		flag = "--force"
	}
	_, _ = fmt.Fprintf(out, "\n==> Adopting %s via: brew install --cask %s %s\n\n", a.appName, flag, a.cask)
	if a.sudoMgr != nil && !a.sudoMgr.Valid() {
		a.sudoMgr.Prime(context.Background(), out)
	}

	var buf bytes.Buffer
	mw := io.MultiWriter(out, &buf)
	cmd := exec.Command(a.brew.Bin, "install", "--cask", flag, a.cask)
	cmd.Stdin = a.stdin
	cmd.Stdout = mw
	cmd.Stderr = mw
	env := os.Environ()
	if a.sudoMgr != nil && a.sudoMgr.Valid() && !a.cfg.BrewSudoReset {
		env = append(env, "HOMEBREW_SUDO_CHECKED=1")
	}
	cmd.Env = env

	err := cmd.Run()
	if err != nil {
		if strings.Contains(buf.String(), "bundle short version") {
			a.res.VersionMismatch = true
		}
		a.res.Err = err
		_, _ = fmt.Fprintf(out, "\n✘ Adopt failed (%v). Press Enter to return to macup report…", err)
		_, _ = bufio.NewReader(a.stdin).ReadString('\n')
	}
	return nil
}

type retryExecCmd struct {
	cfg        *config.Config
	execRunner *runner.ExecRunner
	brew       *providers.BrewEnv
	allSteps   []*engine.Step
	sudoMgr    *runner.SudoManager
	stepIDs    []string
	res        *ui.RetryExecResult

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (r *retryExecCmd) SetStdin(in io.Reader)  { r.stdin = in }
func (r *retryExecCmd) SetStdout(w io.Writer)  { r.stdout = w }
func (r *retryExecCmd) SetStderr(w io.Writer)  { r.stderr = w }

func (r *retryExecCmd) Run() error {
	out := r.stdout
	if out == nil {
		out = os.Stdout
	}
	_, _ = fmt.Fprintf(out, "\n==> Retrying %s…\n\n", strings.Join(r.stepIDs, ", "))

	sel := make(map[string]bool)
	needsSudo := false
	for _, id := range r.stepIDs {
		sel[id] = true
	}
	steps := r.allSteps
	if len(steps) == 0 {
		steps, _ = providers.BuildSteps(context.Background(), r.cfg, r.execRunner, r.brew)
	}
	for _, st := range steps {
		if sel[st.ID] && st.NeedsSudo {
			needsSudo = true
			break
		}
	}
	if needsSudo && r.sudoMgr != nil && !r.sudoMgr.Valid() {
		r.sudoMgr.Prime(context.Background(), out)
	}

	shared := engine.NewSharedState()
	if r.brew != nil {
		shared.BrewBin = r.brew.Bin
		shared.BrewPrefix = r.brew.Prefix
	}
	events := make(chan engine.Event, 64)
	go func() {
		for ev := range events {
			if ev.Kind == engine.EventStepLog {
				_, _ = fmt.Fprintln(out, ev.LogLine)
			}
		}
	}()

	rec := engine.Execute(context.Background(), engine.Options{
		Steps:      steps,
		Selected:   sel,
		Parallel:   false,
		MaxWorkers: 1,
		Verbose:    true,
		Events:     events,
		Shared:     shared,
		Config:     r.cfg,
		Runner:     r.execRunner,
		Sudo:       r.sudoMgr,
		RunStart:   time.Now(),
	})
	close(events)

	anyFail := false
	for _, st := range rec.Steps {
		if sel[st.ID] {
			r.res.Records = append(r.res.Records, st)
			if st.Status == state.StatusFail || st.Status == state.StatusWarn {
				anyFail = true
			}
		}
	}
	if anyFail {
		_, _ = fmt.Fprintf(out, "\nFinished with warnings/errors. Press Enter to return to macup report…")
		_, _ = bufio.NewReader(r.stdin).ReadString('\n')
	}
	return nil
}

type deferredUpgradeExecCmd struct {
	cfg     *config.Config
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	appName string
	cask    string
	res     *ui.DeferredUpgradeExecResult

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (d *deferredUpgradeExecCmd) SetStdin(in io.Reader)  { d.stdin = in }
func (d *deferredUpgradeExecCmd) SetStdout(w io.Writer)  { d.stdout = w }
func (d *deferredUpgradeExecCmd) SetStderr(w io.Writer)  { d.stderr = w }

func (d *deferredUpgradeExecCmd) Run() error {
	out := d.stdout
	if out == nil {
		out = os.Stdout
	}
	if d.brew == nil {
		d.res.Err = errors.New("Homebrew not found")
		return d.res.Err
	}
	reopen := false
	if d.appName != "" {
		_, _ = fmt.Fprintf(out, "\n==> Quitting %s cleanly…\n", d.appName)
		_ = exec.Command("osascript", "-e", fmt.Sprintf("tell application %q to quit", d.appName)).Run()
		time.Sleep(1500 * time.Millisecond)
		reopen = true
	}
	_, _ = fmt.Fprintf(out, "==> Upgrading cached cask: brew upgrade --cask --greedy %s\n\n", d.cask)
	if d.sudoMgr != nil && !d.sudoMgr.Valid() {
		d.sudoMgr.Prime(context.Background(), out)
	}
	cmd := exec.Command(d.brew.Bin, "upgrade", "--cask", "--greedy", d.cask)
	cmd.Stdin = d.stdin
	cmd.Stdout = out
	cmd.Stderr = out
	env := os.Environ()
	if d.sudoMgr != nil && d.sudoMgr.Valid() && !d.cfg.BrewSudoReset {
		env = append(env, "HOMEBREW_SUDO_CHECKED=1")
	}
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		d.res.Err = err
		_, _ = fmt.Fprintf(out, "\n✘ Upgrade failed (%v). Press Enter to return to macup report…", err)
		_, _ = bufio.NewReader(d.stdin).ReadString('\n')
		return nil
	}
	if reopen {
		_, _ = fmt.Fprintf(out, "\n==> Reopening %s in background…\n", d.appName)
		_ = exec.Command("open", "-ga", d.appName).Start()
	}
	return nil
}

// ---- Subcommands ----

func cmdConfig(cfg *config.Config, fl cliFlags) int {
	sub := "show"
	if len(fl.subArgs) > 0 {
		sub = fl.subArgs[0]
	}
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	switch sub {
	case "path":
		fmt.Println(cfg.ConfigPath)
		return 0
	case "init":
		if _, err := os.Stat(cfg.ConfigPath); err == nil {
			fmt.Printf("Config already exists at %s\n", state.ShortPath(cfg.ConfigPath))
			return 0
		}
		if err := state.WriteAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't write %s: %v\n", cfg.ConfigPath, err)
			return 1
		}
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines := []string{
			gs.Render(g) + " Created " + theme.Cyan.Render(state.ShortPath(cfg.ConfigPath)),
			theme.Dim.Render("Edit anytime with: ") + theme.Cyan.Render("macup config edit"),
		}
		fmt.Println(ui.RenderTitledCard("macup config init", "TOML", lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		return 0
	case "edit":
		if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
			if werr := state.WriteAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()), 0o644); werr != nil {
				fmt.Fprintf(os.Stderr, "macup: couldn't create %s: %v\n", cfg.ConfigPath, werr)
				return 1
			}
		}
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			if _, err := exec.LookPath("nano"); err == nil {
				editor = "nano"
			} else {
				editor = "vi"
			}
		}
		for {
			parts := strings.Fields(editor)
			edCmd := exec.Command(parts[0], append(parts[1:], cfg.ConfigPath)...)
			edCmd.Stdin = os.Stdin
			edCmd.Stdout = os.Stdout
			edCmd.Stderr = os.Stderr
			if err := edCmd.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "macup config edit: editor failed: %v\n", err)
				return 1
			}
			var check config.Config
			if _, err := toml.DecodeFile(cfg.ConfigPath, &check); err != nil {
				fg, fgs := theme.StatusGlyph(state.StatusFail)
				fmt.Fprintf(os.Stderr, "\n%s Invalid TOML in %s:\n  %v\n", fgs.Render(fg), state.ShortPath(cfg.ConfigPath), err)
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return 1
				}
				fmt.Print("Re-edit now? [Y/n] ")
				ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				ans = strings.TrimSpace(strings.ToLower(ans))
				if ans == "" || ans == "y" || ans == "yes" || ans == "e" {
					continue
				}
				return 1
			}
			og, ogs := theme.StatusGlyph(state.StatusOK)
			fmt.Printf("%s Saved and validated %s\n", ogs.Render(og), state.ShortPath(cfg.ConfigPath))
			return 0
		}
	default:
		if fl.jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(cfg)
			return 0
		}
		if data, err := os.ReadFile(cfg.ConfigPath); err == nil {
			if mode == ui.ModeASCII {
				fmt.Print(string(data))
				return 0
			}
			rawLines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
			styled := make([]string, 0, len(rawLines))
			for _, ln := range rawLines {
				t := strings.TrimSpace(ln)
				if strings.HasPrefix(t, "#") {
					styled = append(styled, theme.Subtle.Render(ln))
				} else if strings.HasPrefix(t, "[") {
					styled = append(styled, theme.CyanBold.Render(ln))
				} else {
					styled = append(styled, ln)
				}
			}
			fmt.Println()
			fmt.Println(ui.RenderTitledCard("macup config", state.ShortPath(cfg.ConfigPath), styled, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		} else {
			fmt.Printf("# No config file at %s yet (using built-in defaults).\n# Run 'macup config init' or 'macup config edit' to create one.\n\n%s", cfg.ConfigPath, config.DefaultTOML())
		}
		return 0
	}
}

func cmdLastOrReport(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	n := fl.lastN
	if n < 1 {
		n = 1
	}
	if len(fl.subArgs) > 0 {
		if parsed, err := strconv.Atoi(fl.subArgs[0]); err == nil && parsed >= 1 {
			n = parsed
		}
	}
	rec, err := store.LoadRun(n)
	if err != nil {
		if n == 1 {
			if legacy, lerr := os.ReadFile(store.LastSummaryPath()); lerr == nil && len(legacy) > 0 {
				fmt.Print(string(legacy))
				return 0
			}
			fmt.Println("No macup v4 run recorded yet.")
		} else {
			fmt.Printf("No run #%d recorded (macup keeps the last %d).\n", n, store.RunsKeep)
		}
		return 0
	}
	if fl.jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rec)
		return 0
	}
	if fl.md {
		fmt.Print(ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true}))
		return 0
	}

	mode := detectRenderMode(fl)
	staticRequested := fl.plain || fl.full || fl.noStay || fl.cardMode != "auto"
	canInteractive := mode != ui.ModeASCII && !staticRequested &&
		term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))

	if canInteractive {
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, false)
		defer sudoMgr.Stop()
		var actions ui.ReportActions
		if n == 1 {
			actions = buildReportActions(cfg, store, execRunner, brew, nil, sudoMgr, nil)
		} else {
			// Historical run #2+: allow adopt/retry without clobbering last-run.json.
			actions = buildReportActions(cfg, store, execRunner, brew, nil, sudoMgr, nil)
			actions.PersistRun = nil
		}
		w, h, _ := term.GetSize(int(os.Stdout.Fd()))
		rm := ui.NewReportModel(rec, ui.NewTheme(mode), w, h, actions)
		prog := tea.NewProgram(rm, tea.WithAltScreen())
		_, _ = prog.Run()
		return 0
	}

	fmt.Print(ui.RenderReport(rec, ui.ReportOptions{
		Width:    termWidth() - 1,
		Mode:     mode,
		Full:     fl.full,
		CardMode: fl.cardMode,
	}))
	return 0
}

func cmdHistory(store *state.Store, fl cliFlags) int {
	runs := store.LoadRecentRuns(0)
	if len(runs) == 0 {
		fmt.Println("No macup v4 runs recorded yet.")
		return 0
	}
	if fl.jsonOut {
		type histRow struct {
			Number   int       `json:"n"`
			Start    time.Time `json:"start"`
			Result   string    `json:"result"`
			Duration int       `json:"duration_secs"`
			Changes  int       `json:"total_changes"`
			Warnings int       `json:"warnings"`
			Failures int       `json:"failures"`
		}
		out := make([]histRow, 0, len(runs))
		for i, r := range runs {
			out = append(out, histRow{
				Number: i + 1, Start: r.Start, Result: r.Result,
				Duration: r.DurationSec, Changes: r.TotalChanges,
				Warnings: len(r.Warnings), Failures: len(r.Failures),
			})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	if fl.md {
		fmt.Printf("# macup history (last %d runs)\n\n", len(runs))
		fmt.Println("| # | When | Result | Time | Changes | Issues |")
		fmt.Println("|---|---|---|---|---|---|")
		for i, rec := range runs {
			issues := "-"
			if len(rec.Failures) > 0 || len(rec.Warnings) > 0 {
				issues = fmt.Sprintf("%d fail, %d warn", len(rec.Failures), len(rec.Warnings))
			}
			fmt.Printf("| #%d | %s | %s | %s | %d | %s |\n",
				i+1, rec.Start.Format("2006-01-02 15:04"), rec.Result, ui.FormatDur(rec.DurationSec), rec.TotalChanges, issues)
		}
		return 0
	}

	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	ascii := theme.IsASCII()
	var lines []string
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%-3s  %-17s  %-11s  %-7s  %-8s  %s", "#", "When", "Result", "Time", "Changes", "Issues")))
	for i, rec := range runs {
		st := state.StatusOK
		if rec.Result == "failed" || rec.Result == "interrupted" {
			st = state.StatusFail
		} else if rec.Result == "warnings" {
			st = state.StatusWarn
		}
		g, gs := theme.StatusGlyph(st)
		issues := "-"
		if len(rec.Failures) > 0 || len(rec.Warnings) > 0 {
			issues = fmt.Sprintf("%d fail, %d warn", len(rec.Failures), len(rec.Warnings))
		}
		lines = append(lines, fmt.Sprintf("%-3s  %-17s  %s %-9s %-7s  %-8d  %s",
			theme.Subtle.Render(fmt.Sprintf("#%d", i+1)),
			rec.Start.Format("2006-01-02 15:04"),
			gs.Render(g), ui.PadRightRunes(rec.Result, 9, ascii),
			ui.FormatDur(rec.DurationSec), rec.TotalChanges, theme.Dim.Render(issues)))
	}
	lines = append(lines, "", theme.Dim.Render("Inspect any run: ")+theme.Cyan.Render("macup report 2")+
		theme.Dim.Render(ui.SanitizeText(" · Diff changes: ", ascii))+theme.Cyan.Render("macup diff --since 7d"))
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup history", fmt.Sprintf("last %d runs", len(runs)), lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
	return 0
}

func cmdProviders(catalog []providers.ProviderInfo, fl cliFlags) int {
	if fl.jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(catalog)
		return 0
	}
	if fl.md {
		fmt.Println("# macup providers")
		fmt.Println("\n| ID | Status | Origin | Name |")
		fmt.Println("|---|---|---|---|")
		for _, p := range catalog {
			st := "dormant"
			if p.Active {
				st = "active"
			}
			origin := "built-in"
			if p.AutoDiscovered {
				origin = "auto-discovered"
			} else if p.Custom {
				origin = "config.toml"
			}
			fmt.Printf("| `%s` | %s | %s | %s |\n", p.ID, st, origin, p.Name)
		}
		return 0
	}

	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	ascii := theme.IsASCII()
	activeN := 0
	for _, p := range catalog {
		if p.Active {
			activeN++
		}
	}
	var lines []string
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%-20s  %-10s  %-16s  %s", "ID", "Status", "Origin", "Name")))
	for _, p := range catalog {
		st := theme.Green.Render(ui.PadRightRunes("active", 10, ascii))
		if !p.Active {
			st = theme.Dim.Render(ui.PadRightRunes("dormant", 10, ascii))
		}
		origin := "built-in"
		if p.AutoDiscovered {
			origin = "auto-discovered"
		} else if p.Custom {
			origin = "config.toml"
		}
		lines = append(lines, fmt.Sprintf("%-20s  %s  %-16s  %s",
			theme.Bold.Render(ui.PadRightRunes(p.ID, 20, ascii)),
			st,
			theme.Dim.Render(ui.PadRightRunes(origin, 16, ascii)),
			p.Name))
	}
	lines = append(lines, "", theme.Dim.Render("Add any custom CLI or git repo via [[custom_steps]] in ~/.config/macup/config.toml (macup config edit)"))
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup providers", fmt.Sprintf("%d active · %d total", activeN, len(catalog)), lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
	return 0
}

func cmdList(steps []*engine.Step, fl cliFlags) int {
	if fl.jsonOut {
		type stepItem struct {
			Index     int    `json:"n"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			ShortName string `json:"short"`
			Lane      string `json:"lane"`
			NeedsSudo bool   `json:"needs_sudo"`
		}
		out := make([]stepItem, 0, len(steps))
		for i, st := range steps {
			out = append(out, stepItem{Index: i + 1, ID: st.ID, Name: st.Name, ShortName: st.ShortName, Lane: string(st.Lane), NeedsSudo: st.NeedsSudo})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	mode := detectRenderMode(fl)
	if mode == ui.ModeASCII {
		// Exact machine-friendly tabular format used by scripts and Zsh completion!
		for i, st := range steps {
			fmt.Printf("%2d  %-20s  %s\n", i+1, st.ID, st.Name)
		}
		return 0
	}
	theme := ui.NewTheme(mode)
	var lines []string
	var lastLane state.Lane
	for i, st := range steps {
		if st.Lane != lastLane {
			if lastLane != "" {
				lines = append(lines, "")
			}
			lastLane = st.Lane
			lines = append(lines, theme.LaneHdr.Render(st.Lane.Title()))
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  %s",
			theme.Subtle.Render(fmt.Sprintf("%02d", i+1)),
			theme.Cyan.Render(ui.PadRightRunes(st.ID, 20, false)),
			st.Name))
	}
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup steps", fmt.Sprintf("%d active", len(steps)), lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
	return 0
}

func cmdAudit(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	deep := fl.deep
	for _, a := range fl.subArgs {
		if a == "--deep" {
			deep = true
		}
	}

	apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, cfg.CheckSparkleUpdates)
	supersededNvm := providers.FindSupersededNvmVersions(cfg.NVMDir, providers.ResolveNVMDefaultVersion(cfg.NVMDir))
	var hygiene providers.HygieneReport
	if deep {
		hygiene = providers.RunDeepHygieneAudit(ctx, r, cfg, brew)
		supersededNvm = hygiene.StaleNvmVersions
	}

	if fl.jsonOut {
		out := map[string]any{
			"unmanaged_apps":       apps,
			"superseded_nvm_nodes": supersededNvm,
		}
		if deep {
			out["hygiene"] = hygiene
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	if fl.md {
		fmt.Printf("# macup audit (%d unmanaged apps)\n\n", len(apps))
		fmt.Println("| Application | Version | Sparkle | Homebrew Cask |")
		fmt.Println("|---|---|---|---|")
		for _, a := range apps {
			sp := "-"
			if a.Outdated {
				sp = "→ " + a.Latest
			} else if a.Latest != "" {
				sp = "latest"
			} else if a.HasSparkle {
				sp = "no feed"
			}
			cask := "-"
			if a.HomebrewCask != "" {
				cask = "`" + a.HomebrewCask + "`"
			}
			fmt.Printf("| %s | %s | %s | %s |\n", a.Name, a.Version, sp, cask)
		}
		if deep {
			fmt.Printf("\n## Deep Hygiene (%d findings)\n\n", hygiene.TotalFindings())
			if len(hygiene.DeprecatedFormulae) > 0 || len(hygiene.DeprecatedCasks) > 0 {
				fmt.Println("### Deprecated / Disabled Homebrew")
				for _, d := range append(hygiene.DeprecatedFormulae, hygiene.DeprecatedCasks...) {
					fmt.Printf("- `%s` (%s, %s: %s)\n", d.Name, d.Kind, d.Status, d.Reason)
				}
			}
			if len(hygiene.RosettaApps) > 0 {
				fmt.Println("\n### Rosetta (x86_64-only) Apps")
				for _, ra := range hygiene.RosettaApps {
					fmt.Printf("- %s (`%s`)\n", ra.Name, ra.Path)
				}
			}
			if len(hygiene.OrphanedLeaves) > 0 {
				fmt.Printf("\n### Orphaned Homebrew Leaves (%d)\n%s\n", len(hygiene.OrphanedLeaves), strings.Join(hygiene.OrphanedLeaves, ", "))
			}
		}
		return 0
	}

	adoptable := 0
	outdated := 0
	for _, a := range apps {
		if a.HomebrewCask != "" {
			adoptable++
		}
		if a.Outdated {
			outdated++
		}
	}

	ascii := theme.IsASCII()
	var lines []string
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%-26s  %-14s  %-18s  %s", "Application", "Version", "Sparkle", "Homebrew Adopt")))
	for _, a := range apps {
		spRaw := "-"
		spSty := theme.Dim
		if a.Outdated {
			spRaw = "-> " + a.Latest
			spSty = theme.YellowB
		} else if a.Latest != "" {
			spRaw = "latest"
			spSty = theme.Green
		} else if a.HasSparkle {
			spRaw = "sparkle (no feed)"
		}
		sp := spSty.Render(ui.PadRightRunes(ui.SanitizeText(spRaw, ascii), 18, ascii))
		cask := theme.Dim.Render("-")
		if a.HomebrewCask != "" {
			cask = theme.Cyan.Render(a.HomebrewCask)
		}
		lines = append(lines, fmt.Sprintf("%-26s  %-14s  %s  %s",
			ui.PadRightRunes(a.Name, 26, ascii),
			ui.PadRightRunes(a.Version, 14, ascii),
			sp, cask))
	}
	if len(supersededNvm) > 0 {
		lines = append(lines, "", theme.Yellow.Render("Superseded nvm Node installs: ")+strings.Join(supersededNvm, ", "))
	}
	if adoptable > 0 {
		lines = append(lines, "", theme.Dim.Render("Tip: adopt via ")+theme.Cyan.Render("macup adopt --dry-run")+
			theme.Dim.Render(ui.SanitizeText(" · Deep hygiene: ", ascii))+theme.Cyan.Render("macup audit --deep"))
	}
	meta := fmt.Sprintf("%d unmanaged · %d adoptable · %d outdated", len(apps), adoptable, outdated)
	bdrSty, bdrCol := theme.Border, theme.BorderFg
	if outdated > 0 {
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
	}
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup audit", meta, lines, termWidth()-1, 0, bdrSty, bdrCol, theme))

	if deep {
		var hLines []string
		depAll := append([]providers.DeprecatedBrewItem(nil), hygiene.DeprecatedFormulae...)
		depAll = append(depAll, hygiene.DeprecatedCasks...)
		if len(depAll) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 deprecated or disabled Homebrew packages"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Deprecated / Disabled Homebrew (%d)", len(depAll))))
			for _, d := range depAll {
				extra := d.Status
				if d.Reason != "" {
					extra += " · " + d.Reason
				}
				if d.Replacement != "" {
					extra += " -> " + d.Replacement
				}
				hLines = append(hLines, fmt.Sprintf("  %-24s  %-8s  %s",
					theme.Bold.Render(ui.PadRightRunes(d.Name, 24, ascii)),
					theme.Dim.Render(ui.PadRightRunes(d.Kind, 8, ascii)),
					theme.Yellow.Render(ui.SanitizeText(extra, ascii))))
			}
		}

		hLines = append(hLines, "")
		if len(hygiene.RosettaApps) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 Rosetta (x86_64-only) apps in /Applications"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Rosetta x86_64-only Apps (%d)", len(hygiene.RosettaApps))))
			names := make([]string, len(hygiene.RosettaApps))
			for i, ra := range hygiene.RosettaApps {
				names[i] = ra.Name
			}
			hLines = append(hLines, "  "+strings.Join(names, ", "))
		}

		hLines = append(hLines, "")
		if len(hygiene.OrphanedLeaves) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 orphaned Homebrew leaf dependencies"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Orphaned Homebrew Leaves (%d)", len(hygiene.OrphanedLeaves))))
			hLines = append(hLines, "  "+strings.Join(hygiene.OrphanedLeaves, ", "))
			hLines = append(hLines, "  "+theme.Dim.Render("Clean: ")+theme.Cyan.Render("brew autoremove")+
				theme.Dim.Render(ui.SanitizeText(" (or set auto_remove_orphans = true in config.toml)", ascii)))
		}

		hMeta := fmt.Sprintf("%d findings · %.1fs", hygiene.TotalFindings(), float64(hygiene.DurationMs)/1000.0)
		hb, hc := theme.Border, theme.BorderFg
		if hygiene.TotalFindings() > 0 {
			hb, hc = theme.BorderWarn, theme.BorderWarnC
		}
		fmt.Println(ui.RenderTitledCard("Deep Hygiene Audit", hMeta, hLines, termWidth()-1, 0, hb, hc, theme))
	}
	return 0
}

func cmdAdopt(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup: Homebrew not found")
		return 1
	}
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)

	// Fast offline completion mode for Zsh `_macup_adoptable_casks`.
	if fl.complete {
		for _, a := range apps {
			if a.HomebrewCask != "" {
				fmt.Printf("%s\t%s %s\n", a.HomebrewCask, a.Name, a.Version)
			}
		}
		return 0
	}

	wantAll := false
	wantForce := false
	wantTokens := make(map[string]bool)
	for _, a := range fl.subArgs {
		switch {
		case a == "--all":
			wantAll = true
		case a == "--force":
			wantForce = true
		case !strings.HasPrefix(a, "-"):
			wantTokens[strings.ToLower(a)] = true
		}
	}

	var adoptable []state.UnmanagedApp
	for _, a := range apps {
		if a.HomebrewCask == "" {
			continue
		}
		if len(wantTokens) > 0 && !wantTokens[strings.ToLower(a.HomebrewCask)] && !wantTokens[strings.ToLower(a.Name)] {
			continue
		}
		adoptable = append(adoptable, a)
	}
	if len(adoptable) == 0 {
		fmt.Println("No matching adoptable unmanaged apps found.")
		return 0
	}

	if fl.dryRun || (!wantAll && len(wantTokens) == 0) {
		if fl.jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(adoptable)
			return 0
		}
		var lines []string
		for _, a := range adoptable {
			lines = append(lines, fmt.Sprintf("%-26s  %s  %s",
				theme.Bold.Render(ui.PadRightRunes(a.Name, 26, theme.IsASCII())),
				theme.Subtle.Render(ui.SanitizeText("→", theme.IsASCII())),
				theme.Cyan.Render("brew install --cask --adopt "+a.HomebrewCask)))
		}
		if !fl.dryRun {
			lines = append(lines, "", theme.Dim.Render("Run 'macup adopt <cask>...' to adopt specific apps, '--all' for all, or '--force' to upgrade version-mismatched apps."))
		}
		fmt.Println()
		fmt.Println(ui.RenderTitledCard("macup adopt", fmt.Sprintf("%d adoptable", len(adoptable)), lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		return 0
	}

	sudoMgr := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, theme.IsASCII())
	if !sudoMgr.Valid() && !sudoMgr.IsTTY() {
		fmt.Fprintln(os.Stderr, "macup adopt needs sudo in an interactive terminal (Homebrew adjusts /Applications ownership during --adopt).")
		fmt.Fprintln(os.Stderr, "Run 'macup adopt <cask>...' or 'macup adopt --all' directly in your terminal.")
		return 1
	}
	sudoMgr.Prime(ctx, os.Stdout)
	defer sudoMgr.Stop()

	psOut, _ := exec.Command("ps", "-axo", "comm=").Output()
	psText := string(psOut)

	timeoutD := time.Duration(cfg.FetchTimeoutSec) * time.Second
	if timeoutD < 600*time.Second {
		timeoutD = 600 * time.Second
	}

	failed := 0
	skipped := 0
	for _, a := range adoptable {
		if ctx.Err() != nil {
			break
		}
		if strings.Contains(psText, "/"+a.Name+".app/") {
			skipped++
			fmt.Printf(" Skipping %s (%s) — %s\n", theme.Bold.Render(a.Name), a.HomebrewCask, theme.Yellow.Render("app is currently running (quit it first, then run: macup adopt "+a.HomebrewCask+")"))
			continue
		}
		modeFlag := "--adopt"
		if wantForce {
			modeFlag = "--force"
		}
		fmt.Printf(" Adopting %s (%s)… ", theme.Bold.Render(a.Name), a.HomebrewCask)
		spec := runner.CmdSpec{
			Name:    brew.Bin,
			Args:    []string{"install", "--cask", modeFlag, a.HomebrewCask},
			Timeout: timeoutD,
		}
		if sudoMgr.Valid() && !cfg.BrewSudoReset {
			spec.Env = []string{"HOMEBREW_SUDO_CHECKED=1"}
		} else if sudoMgr.IsTTY() {
			if tty, err := os.Open("/dev/tty"); err == nil {
				defer tty.Close()
				spec.Stdin = tty
				spec.AttachTTY = true
				spec.RemoveEnv = []string{"SUDO_ASKPASS"}
			}
		}
		res := r.Run(ctx, spec)
		if res.ExitCode == 0 {
			fmt.Println(theme.GreenBold.Render("✔ adopted"))
		} else if !wantForce && strings.Contains(res.Output, "bundle short version") {
			failed++
			fmt.Printf("%s %s\n", theme.YellowB.Render("! version mismatch"), theme.Dim.Render("(older than Homebrew latest; run: macup adopt --force "+a.HomebrewCask+")"))
		} else {
			failed++
			fmt.Printf("%s (%s)\n", theme.RedBold.Render("✘ failed"), theme.Dim.Render(firstErrSummary(res.Output, res.ExitCode)))
		}
	}
	if skipped > 0 {
		fmt.Printf("\n %s\n", theme.Dim.Render(fmt.Sprintf("%d skipped because the app is currently open; quit and re-run 'macup adopt <cask>'.", skipped)))
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func firstErrSummary(out string, code int) string {
	for _, l := range strings.Split(out, "\n") {
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "failed") {
			c := runner.CleanActivityLine(l)
			if len(c) > 100 {
				c = c[:100]
			}
			if c != "" {
				return c
			}
		}
	}
	return fmt.Sprintf("exit %d", code)
}

func cmdSnapshot(ctx context.Context, cfg *config.Config, store *state.Store, brew *providers.BrewEnv, r runner.Runner, fl cliFlags) int {
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	ascii := theme.IsASCII()

	if len(fl.subArgs) > 0 && fl.subArgs[0] == "list" {
		files := store.ListSnapshotFiles()
		if fl.jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(files)
			return 0
		}
		var lines []string
		if len(files) == 0 {
			lines = append(lines, theme.Dim.Render("No archived snapshots yet. Run 'macup snapshot' to capture one."))
		} else {
			for i, f := range files {
				lines = append(lines, fmt.Sprintf("  %s  %s", theme.Subtle.Render(fmt.Sprintf("#%d", i+1)), state.ShortPath(f)))
			}
			lines = append(lines, "", theme.Dim.Render("Compare any two: ")+theme.Cyan.Render("macup snapshot diff 1 2"))
		}
		fmt.Println()
		fmt.Println(ui.RenderTitledCard("macup snapshot list", fmt.Sprintf("%d archived", len(files)), lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		return 0
	}

	if len(fl.subArgs) > 0 && fl.subArgs[0] == "diff" {
		nNew, nOld := 1, 2
		if len(fl.subArgs) >= 2 {
			if v, err := strconv.Atoi(fl.subArgs[1]); err == nil && v >= 1 {
				nNew = v
			}
		}
		if len(fl.subArgs) >= 3 {
			if v, err := strconv.Atoi(fl.subArgs[2]); err == nil && v >= 1 {
				nOld = v
			}
		}
		if nNew > nOld {
			nNew, nOld = nOld, nNew
		}
		newer, err1 := store.LoadSnapshot(nNew)
		older, err2 := store.LoadSnapshot(nOld)
		if err1 != nil || err2 != nil {
			fmt.Println("Need at least 2 archived snapshots to diff (run 'macup snapshot' again after changes).")
			return 0
		}
		diff := state.ComputeSnapshotDiff(older, newer)
		if fl.jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(diff)
			return 0
		}
		if fl.md {
			fmt.Printf("# macup snapshot diff (#%d -> #%d)\n\n", nOld, nNew)
			fmt.Printf("- **Window:** %s → %s\n", diff.OlderAt.Format("2006-01-02 15:04"), diff.NewerAt.Format("2006-01-02 15:04"))
			fmt.Printf("- **Delta:** +%d added, -%d removed, ~%d changed\n\n", diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged)
			for _, sec := range diff.Sections {
				fmt.Printf("## %s\n", sec.Category)
				for _, a := range sec.Added {
					fmt.Printf("- `+` %s\n", a)
				}
				for _, rm := range sec.Removed {
					fmt.Printf("- `-` %s\n", rm)
				}
				for _, ch := range sec.Changed {
					fmt.Printf("- `~` %s\n", strings.ReplaceAll(ch, " -> ", " → "))
				}
				fmt.Println()
			}
			return 0
		}
		var lines []string
		if len(diff.Sections) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, gs.Render(g)+" "+theme.Green.Render("No machine drift between snapshot #"+strconv.Itoa(nOld)+" and #"+strconv.Itoa(nNew)+"."))
		} else {
			for _, sec := range diff.Sections {
				lines = append(lines, theme.LaneHdr.Render(strings.ToUpper(sec.Category)))
				for _, a := range sec.Added {
					lines = append(lines, "  "+theme.GreenBold.Render("+")+" "+a)
				}
				for _, rm := range sec.Removed {
					lines = append(lines, "  "+theme.RedBold.Render("-")+" "+rm)
				}
				for _, ch := range sec.Changed {
					lines = append(lines, "  "+theme.Cyan.Render("~")+" "+ui.ColorizeArrows(ui.SanitizeText(ch, ascii), theme, theme.Dim))
				}
				lines = append(lines, "")
			}
		}
		meta := fmt.Sprintf("+%d -%d ~%d · %s -> %s", diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged,
			diff.OlderAt.Format("02 Jan 15:04"), diff.NewerAt.Format("02 Jan 15:04"))
		fmt.Println()
		fmt.Println(ui.RenderTitledCard("macup snapshot diff", meta, lines, termWidth()-1, 0, theme.BorderFocus, theme.BorderFocusC, theme))
		return 0
	}

	brewBin := ""
	if brew != nil {
		brewBin = brew.Bin
	}
	unmanaged := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)
	snap, err := state.CaptureSnapshot(ctx, store, brewBin, cfg.NVMDir, readHostName(), readMacOSVersion(), unmanaged)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: snapshot failed: %v\n", err)
		return 1
	}
	if fl.jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(snap)
		return 0
	}
	lines := []string{
		theme.Dim.Render("JSON      ") + theme.Cyan.Render(state.ShortPath(store.SnapshotPath())),
		theme.Dim.Render("Brewfile  ") + theme.Cyan.Render(state.ShortPath(store.BrewfilePath())),
		theme.Dim.Render("Archive   ") + fmt.Sprintf("%d timestamped snapshots (compare: macup snapshot diff)", len(store.ListSnapshotFiles())),
		theme.Dim.Render("Summary   ") + ui.SanitizeText(fmt.Sprintf("%d formulae · %d casks · %d MAS apps · %d unmanaged apps · %d Go tools",
			len(snap.BrewFormulae), len(snap.BrewCasks), len(snap.MASApps), len(snap.UnmanagedApps), len(snap.GoBinaries)), ascii),
	}
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup snapshot", snap.GeneratedAt.Format("Mon 02 Jan 15:04"), lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
	return 0
}

func cmdPin(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags, unpin bool) int {
	verb := "pin"
	if unpin {
		verb = "unpin"
	}
	if len(fl.subArgs) == 0 {
		fmt.Fprintf(os.Stderr, "Usage: macup %s <formula-or-cask>...\n", verb)
		return 2
	}
	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup: Homebrew not found")
		return 1
	}
	// Determine installed casks vs formulae cleanly.
	caskSet := make(map[string]bool)
	if res := r.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"list", "--cask"}, Timeout: 10 * time.Second}); res.ExitCode == 0 {
		for _, c := range strings.Fields(res.Output) {
			caskSet[strings.ToLower(c)] = true
		}
	}
	for _, c := range cfg.IgnoreCasks {
		caskSet[strings.ToLower(c)] = true
	}

	failed := 0
	for _, pkg := range fl.subArgs {
		if strings.HasPrefix(pkg, "-") {
			continue
		}
		if caskSet[strings.ToLower(pkg)] {
			if err := config.ToggleIgnoreCask(cfg.ConfigPath, pkg, !unpin); err != nil {
				fmt.Fprintf(os.Stderr, "✘ %s: %v\n", pkg, err)
				failed++
			} else if unpin {
				fmt.Printf("✔ Unpinned cask %s (removed from ignore_casks in %s)\n", pkg, state.ShortPath(cfg.ConfigPath))
			} else {
				fmt.Printf("✔ Pinned cask %s (added to ignore_casks in %s)\n", pkg, state.ShortPath(cfg.ConfigPath))
			}
			continue
		}
		res := r.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{verb, pkg}, Timeout: 15 * time.Second})
		if res.ExitCode == 0 {
			if unpin {
				fmt.Printf("✔ Unpinned formula %s (brew unpin)\n", pkg)
			} else {
				fmt.Printf("✔ Pinned formula %s (brew pin)\n", pkg)
			}
		} else {
			fmt.Fprintf(os.Stderr, "✘ %s: %s\n", pkg, firstErrSummary(res.Output, res.ExitCode))
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}

// ---- Helpers ----

var errCancelled = errors.New("cancelled")

func selectSteps(steps []*engine.Step, est map[string]int, host, macos string, fl cliFlags) (map[string]bool, error) {
	sel := make(map[string]bool, len(steps))
	if fl.only != "" {
		tokens := strings.Split(fl.only, ",")
		matchedAny := false
		for _, raw := range tokens {
			tok := strings.TrimSpace(raw)
			if tok == "" {
				continue
			}
			hit := false
			if n, err := strconv.Atoi(tok); err == nil {
				if n >= 1 && n <= len(steps) {
					sel[steps[n-1].ID] = true
					hit = true
				}
			} else {
				lc := strings.ToLower(tok)
				for _, st := range steps {
					if strings.Contains(strings.ToLower(st.ID), lc) ||
						strings.Contains(strings.ToLower(st.Name), lc) ||
						strings.Contains(strings.ToLower(st.ShortName), lc) {
						sel[st.ID] = true
						hit = true
					}
				}
			}
			if !hit {
				return nil, fmt.Errorf("no step matches %q (see 'macup --list')", tok)
			}
			matchedAny = true
		}
		if !matchedAny {
			return nil, fmt.Errorf("--only requires at least one step number or name")
		}
		return sel, nil
	}

	// Native Bubble Tea lane-grouped Step Picker (zero external `gum` dependency!).
	if fl.interactive && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		w, h, _ := term.GetSize(int(os.Stdout.Fd()))
		pm := ui.NewPickerModel(ui.PickerConfig{
			Theme:  ui.NewTheme(detectRenderMode(fl)),
			Steps:  steps,
			Est:    est,
			Host:   host,
			MacOS:  macos,
			DryRun: fl.dryRun,
			Width:  w,
			Height: h,
		})
		prog := tea.NewProgram(pm, tea.WithAltScreen())
		finalModel, err := prog.Run()
		if err != nil {
			return nil, err
		}
		if res, ok := finalModel.(ui.PickerModel); ok {
			if res.Cancelled() || !res.Confirmed() {
				return nil, errCancelled
			}
			return res.Selected(), nil
		}
		return nil, errCancelled
	}

	for _, st := range steps {
		sel[st.ID] = true
	}
	return sel, nil
}

func streamPlainEvents(events <-chan engine.Event, mode ui.RenderMode, verbose, silent bool) {
	theme := ui.NewTheme(mode)
	for ev := range events {
		if silent {
			continue
		}
		if ev.Kind == engine.EventStepDone && ev.Record != nil {
			r := ev.Record
			if r.Status == state.StatusSkip && r.Summary == "not selected" {
				continue
			}
			g, gs := theme.StatusGlyph(r.Status)
			dur := ""
			if r.Status != state.StatusSkip {
				dur = ui.FormatDur(r.DurationSec)
			}
			fmt.Printf(" %s %02d %-20s %-48s %8s\n",
				gs.Render(g), r.Index,
				ui.PadRightRunes(r.ShortName, 20, theme.IsASCII()),
				ui.ClipRunes(ui.SanitizeText(r.Summary, theme.IsASCII()), 48, theme.IsASCII()),
				dur)
			for _, p := range r.Problems {
				if p.Message != r.Summary {
					pg, pgs := theme.StatusGlyph(p.Severity)
					fmt.Printf("       %s %s\n", pgs.Render(pg), ui.SanitizeText(p.Message, theme.IsASCII()))
				}
			}
		}
	}
}

func parseFlags(args []string) (cliFlags, error) {
	fl := cliFlags{lastN: 1, cardMode: "auto"}
	if os.Getenv("MACUP_VERBOSE") == "1" {
		fl.verbose = true
	}
	if os.Getenv("MACUP_PARALLEL") == "0" {
		fl.serial = true
	}

	knownSubcmds := map[string]bool{
		"run": true, "init": true, "check": true, "report": true, "audit": true, "adopt": true,
		"diff": true, "doctor": true, "snapshot": true, "providers": true,
		"history": true, "last": true, "list": true, "touchid": true,
		"config": true, "completion": true,
		"status": true, "schedule": true, "daemon": true, "pin": true, "unpin": true,
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if fl.subcmd == "" && knownSubcmds[arg] {
			fl.subcmd = arg
			continue
		}
		switch {
		case arg == "-i" || arg == "--interactive":
			fl.interactive = true
		case arg == "--dry-run" || arg == "-n":
			fl.dryRun = true
		case arg == "--only":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fl, fmt.Errorf("--only requires a step list (e.g. --only brew,rust)")
			}
			i++
			fl.only = args[i]
		case strings.HasPrefix(arg, "--only="):
			fl.only = strings.TrimPrefix(arg, "--only=")
			if strings.TrimSpace(fl.only) == "" {
				return fl, fmt.Errorf("--only requires a non-empty step list")
			}
		case arg == "--since":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fl, fmt.Errorf("--since requires a duration (e.g. --since 7d)")
			}
			i++
			fl.since = args[i]
		case strings.HasPrefix(arg, "--since="):
			fl.since = strings.TrimPrefix(arg, "--since=")
		case arg == "--complete":
			fl.complete = true
		case arg == "--list":
			fl.list = true
		case arg == "--last":
			fl.last = true
			if i+1 < len(args) {
				if n, err := strconv.Atoi(args[i+1]); err == nil && n >= 1 {
					fl.lastN = n
					i++
				}
			}
		case strings.HasPrefix(arg, "--last="):
			fl.last = true
			v := strings.TrimPrefix(arg, "--last=")
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fl, fmt.Errorf("--last takes a positive run number")
			}
			fl.lastN = n
		case arg == "--full":
			fl.full = true
		case arg == "--md":
			fl.md = true
		case arg == "--json":
			fl.jsonOut = true
		case arg == "--compact":
			fl.cardMode = "compact"
		case arg == "--full-card":
			fl.cardMode = "full"
		case arg == "-v" || arg == "--verbose":
			fl.verbose = true
		case arg == "--plain":
			fl.plain = true
		case arg == "--serial":
			fl.serial = true
		case arg == "--stay":
			fl.stayOpen = true
		case arg == "--no-stay":
			fl.noStay = true
		case arg == "--touchid":
			fl.touchID = true
		case arg == "--enable":
			fl.enable = true
		case arg == "--deep":
			fl.deep = true
		case arg == "--prompt":
			fl.prompt = true
		case arg == "--force":
			fl.force = true
			if fl.subcmd == "adopt" {
				fl.subArgs = append(fl.subArgs, arg)
			}
		case arg == "--version":
			fl.version = true
		case arg == "-h" || arg == "--help":
			fl.help = true
		default:
			if fl.subcmd == "adopt" || fl.subcmd == "config" || fl.subcmd == "last" || fl.subcmd == "report" ||
				fl.subcmd == "history" || fl.subcmd == "touchid" || fl.subcmd == "diff" || fl.subcmd == "completion" ||
				fl.subcmd == "schedule" || fl.subcmd == "daemon" || fl.subcmd == "snapshot" ||
				fl.subcmd == "pin" || fl.subcmd == "unpin" || fl.subcmd == "audit" || fl.subcmd == "status" {
				fl.subArgs = append(fl.subArgs, arg)
			} else {
				return fl, fmt.Errorf("unknown option %q", arg)
			}
		}
	}
	return fl, nil
}

func detectRenderMode(fl cliFlags) ui.RenderMode {
	if fl.md {
		return ui.ModeMD
	}
	if fl.plain || !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
		return ui.ModeASCII
	}
	if os.Getenv("NO_COLOR") != "" {
		return ui.ModeMono
	}
	return ui.ModeColor
}

func termWidth() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 {
		return 100
	}
	if w > 220 {
		return 220
	}
	if w < 60 {
		return 60
	}
	return w
}

func calcDAGTotalEst(steps []*engine.Step, sel map[string]bool, est map[string]int, parallel bool) int {
	if !parallel {
		sum := 0
		for _, st := range steps {
			if sel[st.ID] {
				sum += est[st.ID]
			}
		}
		return sum
	}
	laneTotals := make(map[state.Lane]int)
	for _, st := range steps {
		if !sel[st.ID] {
			continue
		}
		if st.Lane == state.LaneWrapup || st.Lane == state.LaneBrew {
			laneTotals[st.Lane] += est[st.ID]
		} else if est[st.ID] > laneTotals[st.Lane] {
			laneTotals[st.Lane] = est[st.ID]
		}
	}
	maxParallelLane := laneTotals[state.LaneBrew]
	for _, l := range []state.Lane{state.LaneToolchains, state.LaneSystem, state.LaneServices} {
		if laneTotals[l] > maxParallelLane {
			maxParallelLane = laneTotals[l]
		}
	}
	return maxParallelLane + laneTotals[state.LaneWrapup]
}

var reReboot = regexp.MustCompile(`(?i)(must|need to|should) reboot|re(boot|start) (is )?required|requires? a (reboot|restart)|(must|need to|should) restart (your |the )?(mac|computer|system)`)

func detectRebootNotice(logPath string) string {
	data, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "restart required)") || strings.Contains(line, "[macos-updates]") {
			continue
		}
		if reReboot.MatchString(line) {
			clean := runner.CleanActivityLine(line)
			if len(clean) > 120 {
				clean = clean[:120]
			}
			return clean
		}
	}
	return ""
}

func readHostName() string {
	if out, err := exec.Command("scutil", "--get", "ComputerName").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	h, _ := os.Hostname()
	return strings.TrimSuffix(h, ".local")
}

func readMacOSVersion() string {
	out, err := exec.Command("sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sendNotification(title, msg string) {
	if _, err := exec.LookPath("osascript"); err != nil {
		return
	}
	cmd := exec.Command("osascript",
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		title, msg)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	_ = cmd.Start()
}

func notificationSummary(rec *state.RunRecord) string {
	v := "All good"
	if len(rec.Failures) > 0 {
		v = fmt.Sprintf("%d failure(s)", len(rec.Failures))
		if len(rec.Warnings) > 0 {
			v += fmt.Sprintf(", %d warning(s)", len(rec.Warnings))
		}
	} else if len(rec.Warnings) > 0 {
		v = fmt.Sprintf("%d warning(s)", len(rec.Warnings))
	} else if rec.TotalChanges > 0 {
		v = fmt.Sprintf("%d updated", rec.TotalChanges)
	}
	return fmt.Sprintf("%s · %s", v, ui.FormatDur(rec.DurationSec))
}

func cmdTouchID(cfg *config.Config, fl cliFlags) int {
	doEnable := fl.enable
	for _, a := range fl.subArgs {
		if a == "enable" || a == "--enable" {
			doEnable = true
		}
	}
	if doEnable {
		if runner.TouchIDEnabled(cfg.PAMDir) {
			fmt.Println("✔ Touch ID for sudo is already enabled (Touch ID first, password fallback).")
			return 0
		}
		fmt.Println("Enabling Touch ID for sudo in /etc/pam.d/sudo_local (Touch ID first, password fallback)…")
		if err := runner.EnableTouchID(context.Background(), cfg.PAMDir, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't enable Touch ID: %v\n", err)
			return 1
		}
		fmt.Println("✔ Touch ID enabled! Next time macup (or sudo) needs admin auth, Touch ID will prompt first with password as fallback.")
		if os.Getenv("TMUX") != "" {
			fmt.Println("  Note: inside tmux you may also want 'brew install pam-reattach'.")
		}
		return 0
	}
	enabled := runner.TouchIDEnabled(cfg.PAMDir)
	if fl.jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"enabled":        enabled,
			"prefer_touchid": cfg.PreferTouchID,
			"pam_dir":        cfg.PAMDir,
			"enable_cmd":     "macup touchid --enable",
		})
		return 0
	}
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	statusStr := theme.YellowB.Render("off")
	if enabled {
		statusStr = theme.GreenBold.Render("on (Touch ID first, password fallback)")
	}
	lines := []string{
		theme.Dim.Render("Status     ") + statusStr,
		theme.Dim.Render("Quick fix  ") + theme.Cyan.Render("macup touchid --enable"),
		theme.Dim.Render("Safety     ") + "Writes /etc/pam.d/sudo_local safely (survives macOS updates)",
	}
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup touchid", "sudo authentication", lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
	return 0
}

func printUsage(mode ui.RenderMode) {
	if mode == ui.ModeASCII {
		fmt.Printf(`macup %s - fast, parallel, auto-discovering Mac update orchestrator

Usage: macup [command] [options]

Commands:
  (default)               Run DAG-parallel update -> Interactive 7-Tab Report
  init                    Interactive first-run setup (config, completions, Touch ID, schedule)
  report [N]              Open Interactive 7-Tab Report for run #N (default 1)
  status [--prompt]       Instant (<1ms) cached update status or shell prompt badge
  schedule [install|status|pause|resume|uninstall|run-now]
                          Manage autonomous launchd pre-warm / safe-apply agent
  daemon [--mode prefetch|safe-apply] [--force]
                          Run one background pre-warm or safe-apply pass
  check                   Fast parallel read-only check of available updates (--dry-run)
  audit [--deep]          Audit unmanaged apps, Sparkle feeds (--deep: deprecated brew, Rosetta, orphans)
  adopt [cask...]         Adopt unmanaged /Applications apps into Homebrew Cask (--all|--force|--dry-run)
  pin / unpin <pkg...>    Pin/unpin a Homebrew formula or ignore/re-enable a cask
  diff [A] [B]            Show coalesced changes across runs or --since 7d
  doctor                  Run environment & shell self-check (config, Touch ID, Zsh, Brew, Docker, schedule)
  snapshot [diff|list]    Export snapshot.json + Brewfile, or diff archived snapshots
  providers               Show built-in, auto-discovered, and config.toml providers
  history                 Show summary table of recent runs
  last [N]                Open report #N (interactive on TTY; static with --full/--plain/--md/--json)
  list                    List active steps in execution order
  config [show|init|edit|path]  Inspect, initialize, or edit ~/.config/macup/config.toml (validates TOML)
  touchid [--enable]      Show or enable Touch ID first (password fallback) for sudo
  completion [zsh|bash|fish|install]  Output or install native shell completions

Options:
  -n, --dry-run           Preview what would be updated without making changes
  -i, --interactive       Launch native lane-grouped Step Picker, then interactive report
      --only LIST         Run only matching step numbers or IDs/names (comma-separated)
      --since DUR         Window for 'macup diff' (e.g. 7d, 2w, 24h)
      --list              List active steps in order and exit
      --last [N]          Open/print the Nth newest run report (default 1)
      --full              Static full Bento report (every step, every change, full timings)
      --md                Output GitHub-flavored Markdown
      --json              Output structured JSON (works across subcommands)
      --compact           Force compact Hero+KPI summary card
      --full-card         Force full Bento summary card
      --no-stay           Auto-exit after live run and print static Bento card
  -v, --verbose           Stream raw command output directly to terminal
      --plain             Pure 7-bit ASCII, no color, no TUI animation
      --serial            Disable DAG parallelism
      --version           Print version and exit
  -h, --help              Show this help

Config:  ~/.config/macup/config.toml  (add custom tools via [[custom_steps]])
State:   ~/.local/share/macup/        (runs/*.json, snapshot.json, Brewfile)
Logs:    ~/Library/Logs/macup/
`, config.Version)
		return
	}

	theme := ui.NewTheme(mode)
	w := termWidth() - 1
	fmt.Println()
	fmt.Println(ui.RenderShellMasthead(theme, config.Version, "UNIFIED SHELL", theme.TabActive, "", "Usage: macup [command] [options]", w))

	cmds := []string{
		theme.Cyan.Render(ui.PadRightRunes("(default)", 24, false)) + "Run DAG-parallel update → Interactive 7-Tab Report",
		theme.Cyan.Render(ui.PadRightRunes("init", 24, false)) + "Interactive first-run setup (config, completions, Touch ID, schedule)",
		theme.Cyan.Render(ui.PadRightRunes("report [N]", 24, false)) + "Open Interactive 7-Tab Report for run #N (incl. Apps, History, : palette)",
		theme.Cyan.Render(ui.PadRightRunes("status [--prompt]", 24, false)) + "Instant (<1ms) cached update summary or shell prompt badge",
		theme.Cyan.Render(ui.PadRightRunes("schedule [install|...]", 24, false)) + "Manage autonomous launchd pre-warm / safe-apply agent",
		theme.Cyan.Render(ui.PadRightRunes("check", 24, false)) + "Fast parallel read-only check of available updates (--dry-run)",
		theme.Cyan.Render(ui.PadRightRunes("audit [--deep]", 24, false)) + "Unmanaged apps & Sparkle (--deep: deprecated brew, Rosetta, orphans)",
		theme.Cyan.Render(ui.PadRightRunes("adopt [cask...]", 24, false)) + "Adopt unmanaged apps into Homebrew Cask (--all | --force | --dry-run)",
		theme.Cyan.Render(ui.PadRightRunes("pin / unpin <pkg>", 24, false)) + "Pin Homebrew formula or ignore cask from automatic upgrades",
		theme.Cyan.Render(ui.PadRightRunes("diff [A] [B]", 24, false)) + "Show coalesced changes across runs or --since 7d",
		theme.Cyan.Render(ui.PadRightRunes("doctor", 24, false)) + "Environment & shell self-check (config, Touch ID, Zsh, Brew, schedule)",
		theme.Cyan.Render(ui.PadRightRunes("snapshot [diff|list]", 24, false)) + "Export snapshot.json + Brewfile, or diff archived snapshots",
		theme.Cyan.Render(ui.PadRightRunes("providers", 24, false)) + "List built-in, auto-discovered, and config.toml providers",
		theme.Cyan.Render(ui.PadRightRunes("history / last [N]", 24, false)) + "Browse recent runs or open run #N",
		theme.Cyan.Render(ui.PadRightRunes("config [show|edit|init]", 24, false)) + "Inspect, create, or edit config.toml with TOML validation",
		theme.Cyan.Render(ui.PadRightRunes("touchid [--enable]", 24, false)) + "Show or enable Touch ID first (password fallback) for sudo",
		theme.Cyan.Render(ui.PadRightRunes("completion [zsh|bash|fish]", 26, false)) + "Generate or install native shell tab completions",
	}
	fmt.Println(ui.RenderTitledCard("Commands", "universal --json · --md · --plain", cmds, w, 0, theme.Border, theme.BorderFg, theme))

	opts := []string{
		theme.Bold.Render(ui.PadRightRunes("-i, --interactive", 22, false)) + "Native lane-grouped Step Picker → Live DAG → 7-Tab Report",
		theme.Bold.Render(ui.PadRightRunes("-n, --dry-run", 22, false)) + "Preview updates without making changes",
		theme.Bold.Render(ui.PadRightRunes("--only LIST", 22, false)) + "Run only matching step numbers or IDs/names (comma-separated)",
		theme.Bold.Render(ui.PadRightRunes("--since DUR", 22, false)) + "Time window for 'macup diff' (e.g. 7d, 2w, 24h)",
		theme.Bold.Render(ui.PadRightRunes("--full | --md | --json", 22, false)) + "Full Bento card, Markdown report, or structured JSON",
		theme.Bold.Render(ui.PadRightRunes("--plain | --no-stay", 22, false)) + "Pure 7-bit ASCII mode or auto-exit after live run",
		theme.Bold.Render(ui.PadRightRunes("-v | --serial", 22, false)) + "Stream raw command output or disable DAG parallelism",
	}
	fmt.Println(ui.RenderTitledCard("Options", "macup.toml · ~/.local/share/macup", opts, w, 0, theme.Border, theme.BorderFg, theme))
}
