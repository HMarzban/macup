package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

// buildReportActions wires interactive TUI report actions without coupling ui to providers/runner.
func buildReportActions(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, allSteps []*engine.Step, sudoMgr *runner.SudoManager, shared *engine.SharedState, themeOpt ...ui.Theme) ui.ReportActions {
	theme := ui.NewTheme(ui.ModeASCII)
	if len(themeOpt) > 0 && themeOpt[0].Icons.StatusOK != "" {
		theme = themeOpt[0]
	}
	var preloaded []state.UnmanagedApp
	if shared != nil {
		preloaded = shared.GetUnmanagedApps()
	}
	schedHint := ""
	if cfg != nil && execRunner != nil {
		sctx, scancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		info := automate.InspectAgent(sctx, execRunner, cfg.LogDir, cfg.Schedule)
		scancel()
		if info.Installed && info.Loaded && !info.Paused {
			schedHint = fmt.Sprintf("background %s · %s", info.Mode, info.Schedule)
		}
	}
	actions := ui.ReportActions{
		PreloadedApps: preloaded,
		ScheduleHint:  schedHint,
		CanRelaunch:   true,
		BuildAdoptExec: func(appName, cask, appPath string, force, quitOpen bool) (tea.ExecCommand, *ui.AdoptExecResult) {
			res := &ui.AdoptExecResult{AppName: appName, Cask: cask}
			cmd := &adoptExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr,
				appName: appName, cask: cask, appPath: appPath, force: force, quitOpen: quitOpen, res: res,
			}
			return cmd, res
		},
		BuildBatchAdoptExec: func(targets []ui.AdoptTarget, forceAll, quitOpen bool) (tea.ExecCommand, *ui.BatchAdoptExecResult) {
			res := &ui.BatchAdoptExecResult{}
			cmd := &batchAdoptExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr,
				targets: append([]ui.AdoptTarget(nil), targets...), forceAll: forceAll, quitOpen: quitOpen, res: res,
			}
			return cmd, res
		},
		BuildRetryExec: func(stepIDs []string, dryRun bool) (tea.ExecCommand, *ui.RetryExecResult) {
			res := &ui.RetryExecResult{StepIDs: stepIDs}
			cmd := &retryExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew,
				allSteps: allSteps, sudoMgr: sudoMgr, theme: theme, stepIDs: stepIDs, dryRun: dryRun, res: res,
			}
			return cmd, res
		},
		BuildTrustRetryExec: func(stepIDs []string, dryRun bool) (tea.ExecCommand, *ui.RetryExecResult) {
			res := &ui.RetryExecResult{StepIDs: stepIDs}
			cmd := &retryExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew,
				allSteps: allSteps, sudoMgr: sudoMgr, theme: theme, stepIDs: stepIDs, dryRun: dryRun, trustTeamID: true, res: res,
			}
			return cmd, res
		},
		BuildDeferredUpgradeExec: func(appName, cask string) (tea.ExecCommand, *ui.DeferredUpgradeExecResult) {
			res := &ui.DeferredUpgradeExecResult{AppName: appName, Cask: cask, Kind: "cask"}
			cmd := &deferredUpgradeExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr,
				appName: appName, cask: cask, pkgKind: "cask", res: res,
			}
			return cmd, res
		},
		PinPackage: func(group, name string) (string, error) {
			if group == "Formulae" {
				if brew == nil {
					return "", errors.New("Homebrew not found")
				}
				if !providers.IsValidBrewToken(name) {
					return "", fmt.Errorf("invalid formula name %q", name)
				}
				r := execRunner.Run(context.Background(), runner.CmdSpec{
					Name:    brew.Bin,
					Args:    []string{"pin", "--", name},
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
		DetectRunningApps: func() map[string]bool {
			return automate.DefaultMacAppSystem(execRunner).DetectRunningApps(context.Background()).RawKeys()
		},
		LoadHistory: func() []*state.RunRecord {
			return store.LoadRecentRuns(0)
		},
		RunDoctor: func() ui.DoctorReport {
			return runDoctorReport(context.Background(), cfg, store, execRunner, brew)
		},
		PersistRun: func(rec *state.RunRecord) {
			persistRunRecord(store, rec, true)
			if store != nil && rec != nil && !rec.DryRun {
				mode := "manual"
				var autoRecent []state.Change
				if prev, _ := store.LoadPending(); prev != nil {
					if prev.Mode != "" {
						mode = prev.Mode
					}
					autoRecent = prev.AutoAppliedRecent
				}
				fresh := buildPendingFromRun(rec, mode)
				fresh.AutoAppliedRecent = autoRecent
				if rs, _ := store.LoadRules(); rs != nil {
					_, snoozedN := automate.FilterUnsnoozedActionable(fresh, rs, time.Now())
					fresh.SnoozedCount = snoozedN
				}
				_ = store.SavePending(fresh)
			}
		},
		HasReleaseNotesTarget: providers.HasReleaseNotesTarget,
		FetchReleaseNotes: func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return providers.FetchReleaseNotes(ctx, cfg, req)
		},
		LoadSettings: func() ui.AppSettings {
			return ui.AppSettingsFromConfig(cfg)
		},
		SaveSettings: func(s ui.AppSettings) error {
			_, err := saveAppSettingsAndSync(context.Background(), execRunner, cfg, s)
			return err
		},
		SaveSettingsWithNotice: func(s ui.AppSettings) (string, error) {
			return saveAppSettingsAndSync(context.Background(), execRunner, cfg, s)
		},
	}
	wireAutopilotReportActions(&actions, cfg, store, execRunner, brew, sudoMgr)
	return actions
}

type execStreams struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (e *execStreams) SetStdin(r io.Reader)  { e.stdin = r }
func (e *execStreams) SetStdout(w io.Writer) { e.stdout = w }
func (e *execStreams) SetStderr(w io.Writer) { e.stderr = w }

func (e *execStreams) outWriter() io.Writer {
	if e.stdout != nil {
		return e.stdout
	}
	return os.Stdout
}

func (e *execStreams) waitEnter(out io.Writer, prompt string) {
	_, _ = fmt.Fprint(out, prompt)
	in := e.stdin
	if in == nil {
		in = os.Stdin
	}
	_, _ = bufio.NewReader(in).ReadString('\n')
}

func buildBrewActionEnv(cfg *config.Config, execRunner *runner.ExecRunner, sudoMgr *runner.SudoManager, out io.Writer) []string {
	if sudoMgr != nil && !sudoMgr.Valid() {
		sudoMgr.Prime(context.Background(), out)
	}
	var env []string
	if execRunner != nil {
		if base := execRunner.BaseEnv(); len(base) > 0 {
			env = append(env, base...)
		} else {
			env = os.Environ()
		}
	} else {
		env = os.Environ()
	}
	if cfg != nil && sudoMgr != nil && sudoMgr.Valid() && !cfg.BrewSudoReset {
		env = append(env, "HOMEBREW_SUDO_CHECKED=1")
	}
	if cfg != nil && cfg.Schedule.RollbackRetentionDays > 0 {
		env = append(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}
	return env
}

func runBrewCaptured(brewBin, neutralDir string, env []string, stdin io.Reader, out io.Writer, args ...string) (string, error) {
	if out == nil {
		out = io.Discard
	}
	var buf bytes.Buffer
	mw := io.MultiWriter(out, &buf)
	cmd := exec.Command(brewBin, args...)
	cmd.Dir = neutralDir
	cmd.Stdin = stdin
	cmd.Stdout = mw
	cmd.Stderr = mw
	if len(env) > 0 {
		cmd.Env = env
	}
	err := cmd.Run()
	return buf.String(), err
}

func brewCapturedErr(pkgName, kind, outStr string, err error) (providers.BrewErrorTriage, string) {
	exitCode := exitCodeFromErr(err)
	scrubbed := runner.RedactSecrets(outStr)
	triage := providers.ClassifyBrewError(pkgName, kind, scrubbed, exitCode)
	var reason string
	if triage.Tag != "" && strings.TrimSpace(triage.Summary) != "" {
		reason = sanitizeAdoptReason(triage.Summary)
	} else if strings.TrimSpace(scrubbed) != "" {
		reason = sanitizeAdoptReason(firstErrSummary(scrubbed, exitCode))
	} else {
		reason = sanitizeAdoptReason(err.Error())
	}
	if reason == "" {
		reason = fmt.Sprintf("exit %d", exitCode)
	}
	return triage, reason
}

type brewUpgradeParams struct {
	cfg        *config.Config
	store      *state.Store
	execRunner runner.Runner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	neutralDir string
	env        []string
	stdin      io.Reader
	out        io.Writer
}

func resolveCaskGreedyFlag(cfg *config.Config) string {
	mode := "auto-updates"
	if cfg != nil && strings.TrimSpace(cfg.GreedyCasks) != "" {
		mode = strings.ToLower(strings.TrimSpace(cfg.GreedyCasks))
	}
	switch mode {
	case "none":
		return ""
	case "all":
		return "--greedy"
	default:
		return "--greedy-auto-updates"
	}
}

func upgradeManagedFormula(p brewUpgradeParams, name string) error {
	short := brewShortToken(name)
	var intent *state.RollbackRecord
	if p.cfg != nil && p.cfg.Schedule.RollbackRetentionDays > 0 && p.store != nil && short != "" {
		intent, _ = automate.CaptureFormulaIntent(p.store, p.brew.Prefix, short, "", p.cfg.Schedule.RollbackRetentionDays, time.Now())
	}
	_, _ = fmt.Fprintf(p.out, "==> Upgrading formula %s\n", name)
	outStr, err := runBrewCaptured(p.brew.Bin, p.neutralDir, p.env, p.stdin, p.out, "upgrade", "--formula", "--", name)
	if err != nil {
		if intent != nil && p.store != nil {
			_ = os.Remove(p.store.RollbackPath(intent.ID))
		}
		_, reason := brewCapturedErr(name, "formula", outStr, err)
		return errors.New(reason)
	}
	if intent != nil {
		intent.NewVer = automate.DetectCurrentFormulaVersion(p.brew.Prefix, short)
		_ = automate.MarkRollbackActive(p.store, intent)
	}
	return nil
}

func upgradeManagedCask(p brewUpgradeParams, cask, appName string) error {
	appSys := resolveAppSys(p.appSys, p.execRunner)
	short := brewShortToken(cask)
	cat := providers.LoadBrew7Catalog()
	resolvedAppName := automate.TrimAppSuffix(appName)
	if resolvedAppName == "" && p.brew != nil {
		resolvedAppName = automate.TrimAppSuffix(providers.FirstCaskAppName(cat, p.brew, short))
	}
	var appPath string
	if resolvedAppName != "" && p.brew != nil {
		_, appPath = automate.ResolveInstalledCaskPath(p.brew.Prefix, short, resolvedAppName+".app", "")
	}
	if appPath == "" && resolvedAppName != "" {
		appPath, _ = appSys.ResolveBundle("", "", resolvedAppName, "", "")
	}
	if idErr := providers.ValidateCaskBundleIdentity(cat, cask, appPath); idErr != nil {
		if p.store != nil {
			_ = p.store.UpdateDaemonState(func(ds *state.DaemonState) {
				delete(ds.StagedCasks, cask)
				delete(ds.StagedCasks, short)
			})
		}
		return idErr
	}

	var oldVer, newVer string
	if appPath != "" {
		if dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
			oldVer = strings.TrimSpace(plist.String(dict, "CFBundleShortVersionString"))
			if oldVer == "" {
				oldVer = strings.TrimSpace(plist.String(dict, "CFBundleVersion"))
			}
		}
	}
	if cat != nil {
		if meta, ok := cat.Casks[short]; ok && meta.Version != "" {
			newVer = strings.TrimSpace(meta.Version)
		}
	}
	if p.store != nil && (oldVer == "" || newVer == "") {
		if ds, derr := p.store.LoadDaemonState(); derr == nil && ds != nil {
			if sc, ok := ds.StagedCasks[short]; ok {
				if oldVer == "" {
					oldVer = sc.OldVer
				}
				if newVer == "" {
					newVer = sc.NewVer
				}
			}
		}
	}

	didQuit, exited := false, true
	safeApp := runner.CleanActivityLine(resolvedAppName)
	if safeApp != "" {
		var quitReason string
		didQuit, exited, quitReason = appSys.QuitAndVerify(context.Background(), resolvedAppName, appPath, p.out)
		if !exited {
			if quitReason == "" {
				quitReason = "still running after quit request — close it manually and retry"
			}
			return fmt.Errorf("%s: %s", safeApp, quitReason)
		}
	}

	ctx := context.Background()
	var hooks rollbackHookSet
	if p.store != nil && p.execRunner != nil {
		hooks = buildRollbackHooks(p.cfg, p.store, p.execRunner, p.brew, nil)
		if err := hooks.Before(ctx, "cask", cask, oldVer, newVer); err != nil {
			_, _ = fmt.Fprintf(p.out, "   pre-upgrade cask backup warning for %s: %v\n", cask, err)
		}
	}

	args := []string{"upgrade", "--cask"}
	if gf := resolveCaskGreedyFlag(p.cfg); gf != "" {
		args = append(args, gf)
	}
	args = append(args, "--", cask)

	_, _ = fmt.Fprintf(p.out, "==> Upgrading cached cask %s\n", cask)
	outStr, err := runBrewCaptured(p.brew.Bin, p.neutralDir, p.env, p.stdin, p.out, args...)
	var triage providers.BrewErrorTriage
	var reason string
	if err != nil {
		triage, reason = brewCapturedErr(cask, "cask", outStr, err)
	}
	if hooks.After != nil {
		afterCtx := ctx
		if err != nil && triage.Tag == "net" {
			afterCtx = engine.WithTransientFailure(ctx)
		}
		if rolledBack, note := hooks.After(afterCtx, "cask", cask, oldVer, newVer, err == nil); rolledBack {
			if p.store != nil {
				_ = p.store.UpdateDaemonState(func(ds *state.DaemonState) {
					delete(ds.StagedCasks, cask)
					delete(ds.StagedCasks, short)
				})
			}
			if note == "" {
				note = "post-upgrade verification failed; rolled back via APFS CoW"
			}
			_, _ = fmt.Fprintf(p.out, "==> Rolled back %s: %s\n", cask, note)
			return errors.New(note)
		}
	}
	if err != nil {
		if didQuit && exited && isPreInstallBrewTag(triage.Tag) {
			if _, ok := appSys.ResolveBundle("", "", resolvedAppName, appPath, ""); ok {
				_, _ = fmt.Fprintf(p.out, "==> Reopening %s in background…\n", safeApp)
				appSys.ReopenDetached(resolvedAppName, appPath)
			}
		}
		return errors.New(reason)
	}
	if p.store != nil {
		_ = p.store.UpdateDaemonState(func(ds *state.DaemonState) {
			delete(ds.StagedCasks, cask)
			delete(ds.StagedCasks, short)
		})
	}
	postPath := appPath
	if resolvedAppName != "" && p.brew != nil {
		if _, resolved := automate.ResolveInstalledCaskPath(p.brew.Prefix, short, resolvedAppName+".app", ""); resolved != "" {
			postPath = resolved
		}
	}
	if hooks.After == nil && p.execRunner != nil && postPath != "" {
		automate.RefreshLaunchServices(ctx, p.execRunner, postPath)
	}
	if didQuit && exited && safeApp != "" {
		_, _ = fmt.Fprintf(p.out, "==> Reopening %s in background…\n", safeApp)
		appSys.ReopenDetached(resolvedAppName, postPath)
	}
	return nil
}

func acquireExecLock(store *state.Store) (func(), error) {
	if store == nil {
		return func() {}, nil
	}
	lock, err := store.AcquireLock()
	if err != nil {
		return func() {}, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if lock != nil {
				lock.Release()
			}
		})
	}, nil
}

func stateDirOf(cfg *config.Config) string {
	if cfg != nil {
		return cfg.StateDir
	}
	return ""
}

type retryExecCmd struct {
	execStreams
	cfg           *config.Config
	store         *state.Store
	execRunner    *runner.ExecRunner
	brew          *providers.BrewEnv
	allSteps      []*engine.Step
	sudoMgr       *runner.SudoManager
	theme         ui.Theme
	stepIDs       []string
	dryRun        bool
	trustTeamID   bool
	res           *ui.RetryExecResult
	customizeOpts func(*engine.Options)
}

func (r *retryExecCmd) resolvedTheme() ui.Theme {
	if r.theme.Icons.StatusOK != "" {
		return r.theme
	}
	return ui.NewTheme(ui.ModeASCII)
}

func writeStyledRetryNet(w io.Writer, theme ui.Theme, p *plainNetPrinter, ns *engine.NetworkState) {
	if theme.IsASCII() {
		p.handle(w, ns)
		return
	}
	var buf bytes.Buffer
	p.handle(&buf, ns)
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, " OK ") {
			_, _ = fmt.Fprintln(w, theme.Green.Render(line))
		} else {
			_, _ = fmt.Fprintln(w, theme.Yellow.Render(line))
		}
	}
}

func (r *retryExecCmd) Run() error {
	releaseLock := func() {}
	if !r.dryRun {
		var err error
		releaseLock, err = acquireExecLock(r.store)
		if err != nil {
			if r.res != nil {
				r.res.Err = err
			}
			return nil
		}
		defer releaseLock()
	}

	out := r.outWriter()
	theme := r.resolvedTheme()
	ascii := theme.IsASCII()
	ic := theme.Icons
	ruleW := min(ui.StaticWidth(termWidth()), 84)
	stepList := strings.Join(r.stepIDs, ", ")
	if ascii {
		if r.dryRun {
			_, _ = fmt.Fprintf(out, "\n==> Re-checking %s (dry-run)...\n\n", stepList)
		} else {
			_, _ = fmt.Fprintf(out, "\n==> Retrying %s...\n\n", stepList)
		}
	} else {
		if r.dryRun {
			_, _ = fmt.Fprintf(out, "\n%s  %s\n%s\n\n",
				theme.RenderPill("DRY RUN", theme.PillDryTag),
				theme.Bold.Render("Re-checking "+stepList),
				ui.RenderRule(theme, ruleW),
			)
		} else {
			_, _ = fmt.Fprintf(out, "\n%s  %s\n%s\n\n",
				theme.CyanBold.Render(ic.StatusRunning),
				theme.Bold.Render("Retrying "+stepList),
				ui.RenderRule(theme, ruleW),
			)
		}
	}

	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(stateDirOf(r.cfg))
	defer cleanupNeutralDir()

	retryCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	sel := make(map[string]bool, len(r.stepIDs))
	for _, id := range r.stepIDs {
		sel[id] = true
	}
	steps := r.allSteps
	if len(steps) == 0 {
		steps, _ = providers.BuildSteps(retryCtx, r.cfg, r.execRunner, r.brew)
	}
	if !r.dryRun {
		needsSudo := false
		for _, st := range steps {
			if sel[st.ID] && st.NeedsSudo {
				needsSudo = true
				break
			}
		}
		if needsSudo && r.sudoMgr != nil && !r.sudoMgr.Valid() {
			r.sudoMgr.Prime(retryCtx, out)
		}
	}

	shared := engine.NewSharedState()
	if r.brew != nil {
		shared.BrewBin = r.brew.Bin
		shared.BrewPrefix = r.brew.Prefix
	}
	events := make(chan engine.Event, 64)
	evDone := make(chan struct{})
	go func() {
		defer close(evDone)
		var netPrint plainNetPrinter
		for ev := range events {
			switch ev.Kind {
			case engine.EventStepLog:
				_, _ = fmt.Fprintln(out, ev.LogLine)
			case engine.EventNetworkState:
				writeStyledRetryNet(out, theme, &netPrint, ev.Network)
			}
		}
	}()

	var rules *state.RuleSet
	if r.store != nil {
		rules, _ = r.store.LoadRules()
	}
	var (
		rbHooks        rollbackHookSet
		sudoMgr        *runner.SudoManager
		keepRollback   bool
		networkMaxWait time.Duration
	)
	if r.dryRun {
		networkMaxWait = -1
	} else {
		rbHooks = buildRollbackHooksEx(r.cfg, r.store, r.execRunner, r.brew, nil, r.trustTeamID)
		sudoMgr = r.sudoMgr
		keepRollback = r.cfg != nil && r.cfg.Schedule.RollbackRetentionDays > 0
	}
	opts := engine.Options{
		Steps:            steps,
		Selected:         sel,
		Parallel:         false,
		MaxWorkers:       1,
		DryRun:           r.dryRun,
		Verbose:          true,
		KeepRollbackKegs: keepRollback,
		NeutralDir:       neutralDir,
		Store:            r.store,
		Rules:            rules,
		BeforePkgUpgrade: rbHooks.Before,
		AfterPkgUpgrade:  rbHooks.After,
		Events:           events,
		Shared:           shared,
		Config:           r.cfg,
		Runner:           r.execRunner,
		Sudo:             sudoMgr,
		RunStart:         time.Now(),
		NetworkMaxWait:   networkMaxWait,
	}
	applyNetworkOptions(&opts, r.execRunner)
	if r.customizeOpts != nil {
		r.customizeOpts(&opts)
	}
	rec := engine.Execute(retryCtx, opts)
	close(events)
	<-evDone
	releaseLock()

	anyFail := false
	var doneRecs []state.StepRecord
	for _, st := range rec.Steps {
		if sel[st.ID] {
			doneRecs = append(doneRecs, st)
			if r.res != nil {
				r.res.Records = append(r.res.Records, st)
			}
			if st.Status == state.StatusFail || st.Status == state.StatusWarn {
				anyFail = true
			}
		}
	}
	if len(doneRecs) > 0 && retryCtx.Err() == nil {
		if !ascii {
			_, _ = fmt.Fprintf(out, "\n%s\n", ui.RenderRule(theme, ruleW))
		} else {
			_, _ = fmt.Fprintln(out)
		}
		for _, st := range doneRecs {
			g, gs := theme.StatusGlyph(st.Status)
			lbl := st.ShortName
			if lbl == "" {
				lbl = st.ID
			}
			sum := ui.SanitizeText(st.Summary, ascii)
			if sum == "" {
				sum = string(st.Status)
			}
			_, _ = fmt.Fprintf(out, "  %s  %s  %s  %s\n",
				gs.Render(g),
				theme.Bold.Render(ui.SanitizeText(lbl, ascii)),
				theme.Dim.Render(sum),
				theme.Subtle.Render("("+ui.FormatDur(st.DurationSec)+")"),
			)
		}
	}
	if anyFail && retryCtx.Err() == nil {
		if ascii {
			r.waitEnter(out, "\nFinished with warnings/errors. Press Enter to return to macup report...")
		} else {
			r.waitEnter(out, "\n"+theme.Yellow.Render(ui.IconPrefix(ic.StatusWarn, "Finished with warnings/errors."))+theme.Dim.Render(" Press Enter to return to macup report…"))
		}
	}
	return nil
}

type deferredUpgradeExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	appName    string
	cask       string
	pkgKind    string // "cask" | "formula"
	res        *ui.DeferredUpgradeExecResult
}

func (d *deferredUpgradeExecCmd) Run() error {
	if d.res == nil {
		d.res = &ui.DeferredUpgradeExecResult{AppName: d.appName, Cask: d.cask, Kind: d.pkgKind}
	}
	out := d.outWriter()
	if d.brew == nil {
		d.res.Err = errors.New("Homebrew not found")
		return d.res.Err
	}
	if !providers.IsValidBrewToken(d.cask) {
		d.res.Err = fmt.Errorf("invalid package token %q", d.cask)
		return d.res.Err
	}
	releaseLock, err := acquireExecLock(d.store)
	if err != nil {
		d.res.Err = err
		return nil
	}
	defer releaseLock()

	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(stateDirOf(d.cfg))
	defer cleanupNeutralDir()

	p := brewUpgradeParams{
		cfg:        d.cfg,
		store:      d.store,
		execRunner: d.execRunner,
		appSys:     d.appSys,
		brew:       d.brew,
		neutralDir: neutralDir,
		env:        buildBrewActionEnv(d.cfg, d.execRunner, d.sudoMgr, out),
		stdin:      d.stdin,
		out:        out,
	}

	_, _ = fmt.Fprintln(out)
	// Deferred formulae MUST use `brew upgrade --formula` and never attempt quit/reopen on a CLI formula.
	if strings.EqualFold(d.pkgKind, "formula") {
		err = upgradeManagedFormula(p, d.cask)
	} else {
		err = upgradeManagedCask(p, d.cask, d.appName)
	}
	if err != nil {
		d.res.Err = err
		releaseLock()
		d.waitEnter(out, fmt.Sprintf("\n✘ Upgrade failed (%v). Press Enter to return to macup report…", err))
		return nil
	}
	if d.store != nil {
		_ = d.store.InvalidatePlan()
	}
	return nil
}
