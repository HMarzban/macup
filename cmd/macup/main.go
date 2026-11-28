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

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/harvey/macup/internal/config"
	"github.com/harvey/macup/internal/engine"
	"github.com/harvey/macup/internal/providers"
	"github.com/harvey/macup/internal/runner"
	"github.com/harvey/macup/internal/state"
	"github.com/harvey/macup/internal/ui"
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
		printUsage()
		return 0
	}
	if fl.version {
		fmt.Printf("macup %s\n", config.Version)
		return 0
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: %v\n", err)
		return 2
	}

	if fl.touchID || fl.subcmd == "touchid" {
		return cmdTouchID(cfg, fl)
	}
	if fl.subcmd == "config" {
		return cmdConfig(cfg, fl.subArgs)
	}

	store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
	if fl.subcmd == "history" {
		return cmdHistory(store, fl)
	}

	// Build runner + find Homebrew (needed by run, check, audit, adopt, snapshot, and interactive report actions).
	execRunner := runner.NewExecRunner(nil)
	brew, baseEnv, brewErr := providers.FindBrew(cfg, execRunner)
	if brewErr == nil {
		execRunner.SetBaseEnv(baseEnv)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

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
		for i, st := range steps {
			fmt.Printf("%2d  %-20s  %s\n", i+1, st.ID, st.Name)
		}
		return 0
	}

	if fl.subcmd == "check" {
		fl.dryRun = true
	}

	// Select steps (--only, -i, or all).
	selected, err := selectSteps(steps, fl)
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

	host := readHostName()
	macosVer := readMacOSVersion()
	estMap := store.LoadEstimates()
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
		actions := buildReportActions(cfg, store, execRunner, brew, steps, sudoMgr)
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

func buildReportActions(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, allSteps []*engine.Step, sudoMgr *runner.SudoManager) ui.ReportActions {
	return ui.ReportActions{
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
		PersistRun: func(rec *state.RunRecord) {
			summaryASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: false, CardMode: "auto"})
			fullASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: true, CardMode: "full"})
			mdReport := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true})
			_ = store.SaveRun(rec, summaryASCII, fullASCII, mdReport)
		},
	}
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

// ---- Subcommands ----

func cmdConfig(cfg *config.Config, args []string) int {
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "path":
		fmt.Println(cfg.ConfigPath)
		return 0
	case "init":
		if _, err := os.Stat(cfg.ConfigPath); err == nil {
			fmt.Printf("Config already exists at %s\n", cfg.ConfigPath)
			return 0
		}
		if err := state.WriteAtomic(cfg.ConfigPath, []byte(config.DefaultTOML()), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "macup: couldn't write %s: %v\n", cfg.ConfigPath, err)
			return 1
		}
		fmt.Printf("Created %s\n", cfg.ConfigPath)
		return 0
	default:
		if data, err := os.ReadFile(cfg.ConfigPath); err == nil {
			fmt.Print(string(data))
		} else {
			fmt.Printf("# No config file at %s yet (using built-in defaults).\n# Run 'macup config init' to create one.\n\n%s", cfg.ConfigPath, config.DefaultTOML())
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
			actions = buildReportActions(cfg, store, execRunner, brew, nil, sudoMgr)
		} else {
			// Historical run #2+: allow adopt/retry without clobbering last-run.json.
			actions = buildReportActions(cfg, store, execRunner, brew, nil, sudoMgr)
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
	files := store.ListRunFiles()
	if len(files) == 0 {
		fmt.Println("No macup v4 runs recorded yet.")
		return 0
	}
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	fmt.Printf(" %s\n", theme.Title.Render(fmt.Sprintf("macup history (last %d runs)", len(files))))
	fmt.Printf(" %s\n", theme.Dim.Render(fmt.Sprintf(" %-3s  %-18s  %-11s  %-7s  %-8s  %s", "#", "When", "Result", "Time", "Changes", "Issues")))
	for i := 1; i <= len(files); i++ {
		rec, err := store.LoadRun(i)
		if err != nil {
			continue
		}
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
		fmt.Printf("  %-3d %-18s  %s %-9s %-7s  %-8d  %s\n",
			i, rec.Start.Format("2006-01-02 15:04"),
			gs.Render(g), rec.Result, ui.FormatDur(rec.DurationSec), rec.TotalChanges, theme.Dim.Render(issues))
	}
	return 0
}

func cmdProviders(catalog []providers.ProviderInfo, fl cliFlags) int {
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	fmt.Println(" " + theme.Title.Render("macup v4 providers (auto-discovered + declarative)"))
	fmt.Printf(" %s\n", theme.Dim.Render(fmt.Sprintf(" %-20s  %-10s  %-15s  %s", "ID", "Status", "Origin", "Name")))
	for _, p := range catalog {
		st := theme.Green.Render("active ")
		if !p.Active {
			st = theme.Dim.Render("dormant")
		}
		origin := "built-in"
		if p.AutoDiscovered {
			origin = "auto-discovered"
		} else if p.Custom {
			origin = "config.toml"
		}
		fmt.Printf("  %-20s  %s     %-15s  %s\n", p.ID, st, theme.Dim.Render(origin), p.Name)
	}
	fmt.Println("\n " + theme.Dim.Render("Add any future custom CLI or git repo via [[custom_steps]] in ~/.config/macup/config.toml"))
	return 0
}

func cmdAudit(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, cfg.CheckSparkleUpdates)
	supersededNvm := providers.FindSupersededNvmVersions(cfg.NVMDir, "")

	if fl.jsonOut {
		out := map[string]any{
			"unmanaged_apps":       apps,
			"superseded_nvm_nodes": supersededNvm,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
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

	fmt.Println(" " + theme.Title.Render(fmt.Sprintf("macup audit · %d unmanaged apps (%d adoptable into Homebrew, %d outdated via Sparkle)", len(apps), adoptable, outdated)))
	fmt.Println()
	fmt.Printf(" %s\n", theme.Dim.Render(fmt.Sprintf("%-26s  %-14s  %-18s  %s", "Application", "Version", "Sparkle", "Homebrew Adopt")))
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
		sp := spSty.Render(ui.PadRightRunes(spRaw, 18, theme.IsASCII()))
		cask := theme.Dim.Render("-")
		if a.HomebrewCask != "" {
			cask = theme.Cyan.Render(a.HomebrewCask)
		}
		fmt.Printf(" %-26s  %-14s  %s  %s\n",
			ui.PadRightRunes(a.Name, 26, theme.IsASCII()),
			ui.PadRightRunes(a.Version, 14, theme.IsASCII()),
			sp, cask)
	}
	if len(supersededNvm) > 0 {
		fmt.Printf("\n %s %s\n", theme.Yellow.Render("Superseded nvm Node installs:"), strings.Join(supersededNvm, ", "))
		fmt.Printf(" %s\n", theme.Dim.Render("Set nvm_prune_old = true in ~/.config/macup/config.toml to auto-prune old patch versions."))
	}
	if adoptable > 0 {
		fmt.Printf("\n %s %s\n", theme.Dim.Render("Tip: adopt unmanaged apps into Homebrew with:"), theme.Cyan.Render("macup adopt --dry-run"))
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
		fmt.Println(" " + theme.Title.Render(fmt.Sprintf("%d unmanaged apps can be adopted into Homebrew Cask:", len(adoptable))))
		for _, a := range adoptable {
			fmt.Printf("   %-26s  ->  %s\n", a.Name, theme.Cyan.Render("brew install --cask --adopt "+a.HomebrewCask))
		}
		if !fl.dryRun {
			fmt.Println("\n " + theme.Dim.Render("Run 'macup adopt <cask>...' to adopt specific apps, '--all' for all, or add '--force' to upgrade version-mismatched apps."))
		}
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
	fmt.Printf("Snapshot written:\n  JSON:     %s\n  Brewfile: %s\n  Summary:  %d formulae, %d casks, %d MAS apps, %d unmanaged apps, %d Go tools\n",
		state.ShortPath(store.SnapshotPath()), state.ShortPath(store.BrewfilePath()),
		len(snap.BrewFormulae), len(snap.BrewCasks), len(snap.MASApps), len(snap.UnmanagedApps), len(snap.GoBinaries))
	return 0
}

// ---- Helpers ----

var errCancelled = errors.New("cancelled")

func selectSteps(steps []*engine.Step, fl cliFlags) (map[string]bool, error) {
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

	if fl.interactive {
		if _, err := exec.LookPath("gum"); err == nil && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
			labels := make([]string, len(steps))
			for i, st := range steps {
				labels[i] = fmt.Sprintf("%02d %s", i+1, st.Name)
			}
			cmd := exec.Command("gum", "choose", "--no-limit", "--height", "24",
				"--header", "Which steps should macup run? (space = toggle, enter = go, ctrl-a = all)",
				"--selected", strings.Join(labels, ","))
			cmd.Stdin = strings.NewReader(strings.Join(labels, "\n") + "\n")
			cmd.Stderr = os.Stderr
			out, err := cmd.Output()
			if err != nil {
				return nil, errCancelled
			}
			picked := strings.TrimSpace(string(out))
			if picked == "" {
				return nil, errCancelled
			}
			for _, line := range strings.Split(picked, "\n") {
				f := strings.Fields(line)
				if len(f) > 0 {
					if idx, err := strconv.Atoi(f[0]); err == nil && idx >= 1 && idx <= len(steps) {
						sel[steps[idx-1].ID] = true
					}
				}
			}
			return sel, nil
		}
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
		"run": true, "check": true, "report": true, "audit": true, "adopt": true,
		"snapshot": true, "providers": true, "history": true,
		"last": true, "list": true, "touchid": true, "config": true,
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
		case arg == "--version":
			fl.version = true
		case arg == "-h" || arg == "--help":
			fl.help = true
		default:
			if fl.subcmd == "adopt" || fl.subcmd == "config" || fl.subcmd == "last" || fl.subcmd == "report" || fl.subcmd == "history" || fl.subcmd == "touchid" {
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
	if w > 121 {
		return 121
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
	status := "off"
	if runner.TouchIDEnabled(cfg.PAMDir) {
		status = "on"
	}
	fmt.Printf(`Touch ID for sudo (Touch ID first, password automatically as fallback).

Quick enable (writes /etc/pam.d/sudo_local safely, survives macOS updates):
  macup touchid --enable

Or run manually:
  %s

Safe: preserves any existing entries in /etc/pam.d/sudo_local.
Touch ID for sudo is currently %s on this Mac.
`, runner.TouchIDCmd, status)
	return 0
}

func printUsage() {
	title := lipgloss.NewStyle().Bold(true).Render("macup " + config.Version)
	fmt.Printf(`%s - fast, parallel, auto-discovering Mac update orchestrator

Usage: macup [command] [options]

Commands:
  (default)          Run full DAG-parallel update -> Interactive 5-Tab Report Card
  report [N]         Open the Interactive 5-Tab Report Card for run #N (default 1)
  check              Fast parallel read-only check of available updates (--dry-run)
  audit              Audit unmanaged /Applications, Sparkle updates, and stale nvm versions
  adopt [cask...]    Adopt unmanaged /Applications apps into Homebrew Cask (--all | --force | --dry-run)
  snapshot           Export declarative snapshot.json + Brewfile
  providers          Show built-in, auto-discovered, and config.toml custom providers
  history            Show summary table of recent runs
  last [N]           Open report #N (interactive on TTY; static with --full/--plain/--md/--json)
  config [init|path] Create or inspect ~/.config/macup/config.toml
  touchid [--enable] Show or enable Touch ID first (with password fallback) for sudo

Options:
  -n, --dry-run      Preview what would be updated without making changes
  -i, --interactive  Pick steps with gum, then open the interactive report
      --only LIST    Run only matching step numbers or IDs/names (comma-separated)
      --list         List active steps in order and exit
      --last [N]     Open/print the Nth newest run report (default 1)
      --full         Static full Bento report (every step, every change, full timings)
      --md           Output report as GitHub-flavored Markdown
      --json         Output structured JSON
      --compact      Force compact Hero+KPI summary card
      --full-card    Force full Bento summary card
      --no-stay      Auto-exit after live run and print static Bento card (skip interactive report)
  -v, --verbose      Stream raw command output directly to terminal
      --plain        Pure 7-bit ASCII, no color, no TUI animation
      --serial       Disable DAG parallelism (run one step at a time)
      --touchid      Show Touch ID setup (add --enable to configure now)
      --version      Print version and exit
  -h, --help         Show this help

Config:  ~/.config/macup/config.toml  (add future custom tools via [[custom_steps]])
State:   ~/.local/share/macup/        (runs/*.json, snapshot.json, Brewfile)
Logs:    ~/Library/Logs/macup/
`, title)
}
