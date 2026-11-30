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
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

// buildReportActions wires interactive TUI report actions without coupling ui to providers/runner.
func buildReportActions(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, allSteps []*engine.Step, sudoMgr *runner.SudoManager, shared *engine.SharedState) ui.ReportActions {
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
		BuildAdoptExec: func(appName, cask string, force bool) (tea.ExecCommand, *ui.AdoptExecResult) {
			res := &ui.AdoptExecResult{AppName: appName, Cask: cask}
			cmd := &adoptExecCmd{
				cfg: cfg, brew: brew, sudoMgr: sudoMgr,
				appName: appName, cask: cask, force: force, res: res,
			}
			return cmd, res
		},
		BuildBatchAdoptExec: func(targets []ui.AdoptTarget, forceAll bool) (tea.ExecCommand, *ui.BatchAdoptExecResult) {
			res := &ui.BatchAdoptExecResult{}
			cmd := &batchAdoptExecCmd{
				cfg: cfg, brew: brew, sudoMgr: sudoMgr,
				targets: append([]ui.AdoptTarget(nil), targets...), forceAll: forceAll, res: res,
			}
			return cmd, res
		},
		BuildRetryExec: func(stepIDs []string) (tea.ExecCommand, *ui.RetryExecResult) {
			res := &ui.RetryExecResult{StepIDs: stepIDs}
			cmd := &retryExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew,
				allSteps: allSteps, sudoMgr: sudoMgr, stepIDs: stepIDs, res: res,
			}
			return cmd, res
		},
		BuildDeferredUpgradeExec: func(appName, cask string) (tea.ExecCommand, *ui.DeferredUpgradeExecResult) {
			res := &ui.DeferredUpgradeExecResult{AppName: appName, Cask: cask, Kind: "cask"}
			cmd := &deferredUpgradeExecCmd{
				cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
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
		LoadHistory: func() []*state.RunRecord {
			return store.LoadRecentRuns(0)
		},
		RunDoctor: func() ui.DoctorReport {
			return runDoctorReport(context.Background(), cfg, store, execRunner, brew)
		},
		PersistRun: func(rec *state.RunRecord) {
			persistRunRecord(store, rec, true)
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

func primeAndBuildBrewEnv(cfg *config.Config, execRunner *runner.ExecRunner, sudoMgr *runner.SudoManager, out io.Writer) []string {
	if sudoMgr != nil && !sudoMgr.Valid() {
		sudoMgr.Prime(context.Background(), out)
	}
	var env []string
	if execRunner != nil {
		env = append(env, execRunner.BaseEnv()...)
	} else {
		env = os.Environ()
	}
	if sudoMgr != nil && sudoMgr.Valid() && !cfg.BrewSudoReset {
		env = append(env, "HOMEBREW_SUDO_CHECKED=1")
	}
	return env
}

func reopenAppDetached(appName string) {
	if strings.TrimSpace(appName) == "" {
		return
	}
	cmd := exec.Command("/usr/bin/open", "-ga", appName)
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

type batchAdoptExecCmd struct {
	execStreams
	cfg      *config.Config
	brew     *providers.BrewEnv
	sudoMgr  *runner.SudoManager
	targets  []ui.AdoptTarget
	forceAll bool
	res      *ui.BatchAdoptExecResult
}

func (b *batchAdoptExecCmd) Run() error {
	out := b.outWriter()
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	modeLbl := "smart update + adopt"
	if b.forceAll {
		modeLbl = "force update + adopt all"
	}
	_, _ = fmt.Fprintf(out, "\n==> Approving %d apps into Homebrew Cask (%s)…\n    Once approved, future 'macup' runs will automatically update them.\n\n", len(b.targets), modeLbl)
	runningApps := detectOpenAppSet()
	env := primeAndBuildBrewEnv(b.cfg, nil, b.sudoMgr, out)

	runBrewCask := func(flag, cask string) (string, error) {
		if !providers.IsValidBrewToken(cask) {
			return "", fmt.Errorf("invalid cask token %q", cask)
		}
		var buf bytes.Buffer
		mw := io.MultiWriter(out, &buf)
		cmd := exec.Command(b.brew.Bin, "install", "--cask", flag, "--", cask)
		cmd.Stdin = b.stdin
		cmd.Stdout = mw
		cmd.Stderr = mw
		cmd.Env = env
		err := cmd.Run()
		return buf.String(), err
	}

	for _, t := range b.targets {
		open := isCaskAppRunning(t.Cask, t.AppName, runningApps)
		wantForce := b.forceAll || t.Outdated

		// Never overwrite a running app's binary; if current & open, --adopt links metadata safely!
		if open && wantForce {
			b.res.Failed = append(b.res.Failed, t.Cask+" (open)")
			_, _ = fmt.Fprintf(out, "! Skipping %s (%s) — app is currently open (quit it first so Homebrew can safely update it)\n\n", t.AppName, t.Cask)
			continue
		}

		flag := "--adopt"
		action := "linking into Homebrew"
		if wantForce {
			flag = "--force"
			action = "updating & managing via Homebrew"
		}
		_, _ = fmt.Fprintf(out, "==> %s (%s) — %s\n", t.AppName, t.Cask, action)
		outStr, err := runBrewCask(flag, t.Cask)

		// Smart fallback: if --adopt hits a version mismatch on a closed app, upgrade it cleanly via --force!
		if err != nil && flag == "--adopt" && !open && strings.Contains(outStr, "bundle short version") {
			_, _ = fmt.Fprintf(out, "↻ Version mismatch detected on %s — upgrading to latest via --force…\n", t.AppName)
			_, err = runBrewCask("--force", t.Cask)
		}

		if err != nil {
			b.res.Failed = append(b.res.Failed, t.Cask)
			_, _ = fmt.Fprintf(out, "✘ %s failed: %v\n\n", t.AppName, err)
		} else {
			b.res.Adopted = append(b.res.Adopted, t.Cask)
			_, _ = fmt.Fprintf(out, "✔ %s approved into Homebrew Cask (future macup runs will auto-update it)\n\n", t.AppName)
		}
	}
	if len(b.res.Failed) > 0 {
		b.waitEnter(out, fmt.Sprintf("Finished (%d approved, %d skipped/failed). Press Enter to return to macup report…", len(b.res.Adopted), len(b.res.Failed)))
	}
	return nil
}

type adoptExecCmd struct {
	execStreams
	cfg     *config.Config
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	appName string
	cask    string
	force   bool
	res     *ui.AdoptExecResult
}

func (a *adoptExecCmd) Run() error {
	out := a.outWriter()
	if a.brew == nil {
		a.res.Err = errors.New("Homebrew not found")
		return a.res.Err
	}
	if a.force && isCaskAppRunning(a.cask, a.appName, detectOpenAppSet()) {
		a.res.Err = fmt.Errorf("%s is currently open — quit it first so Homebrew can safely update it", a.appName)
		a.waitEnter(out, fmt.Sprintf("\n! %s is currently open. Quit it first so Homebrew can safely update it, then press Enter…", a.appName))
		return nil
	}
	flag := "--adopt"
	if a.force {
		flag = "--force"
	}
	_, _ = fmt.Fprintf(out, "\n==> Adopting %s via: brew install --cask %s %s\n\n", a.appName, flag, a.cask)
	if !providers.IsValidBrewToken(a.cask) {
		a.res.Err = fmt.Errorf("invalid cask token %q", a.cask)
		return a.res.Err
	}
	env := primeAndBuildBrewEnv(a.cfg, nil, a.sudoMgr, out)

	var buf bytes.Buffer
	mw := io.MultiWriter(out, &buf)
	cmd := exec.Command(a.brew.Bin, "install", "--cask", flag, "--", a.cask)
	cmd.Stdin = a.stdin
	cmd.Stdout = mw
	cmd.Stderr = mw
	cmd.Env = env

	if err := cmd.Run(); err != nil {
		if strings.Contains(buf.String(), "bundle short version") {
			a.res.VersionMismatch = true
		}
		a.res.Err = err
		a.waitEnter(out, fmt.Sprintf("\n✘ Adopt failed (%v). Press Enter to return to macup report…", err))
	}
	return nil
}

type retryExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	brew       *providers.BrewEnv
	allSteps   []*engine.Step
	sudoMgr    *runner.SudoManager
	stepIDs    []string
	res        *ui.RetryExecResult
}

func (r *retryExecCmd) Run() error {
	out := r.outWriter()
	_, _ = fmt.Fprintf(out, "\n==> Retrying %s…\n\n", strings.Join(r.stepIDs, ", "))

	sel := make(map[string]bool, len(r.stepIDs))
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
	evDone := make(chan struct{})
	go func() {
		defer close(evDone)
		for ev := range events {
			if ev.Kind == engine.EventStepLog {
				_, _ = fmt.Fprintln(out, ev.LogLine)
			}
		}
	}()

	var rules *state.RuleSet
	if r.store != nil {
		rules, _ = r.store.LoadRules()
	}
	rbHooks := buildRollbackHooks(r.cfg, r.store, r.execRunner, r.brew, nil)
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:            steps,
		Selected:         sel,
		Parallel:         false,
		MaxWorkers:       1,
		Verbose:          true,
		KeepRollbackKegs: r.cfg != nil && r.cfg.Schedule.RollbackRetentionDays > 0,
		Store:            r.store,
		Rules:            rules,
		BeforePkgUpgrade: rbHooks.Before,
		AfterPkgUpgrade:  rbHooks.After,
		Events:           events,
		Shared:           shared,
		Config:           r.cfg,
		Runner:           r.execRunner,
		Sudo:             r.sudoMgr,
		RunStart:         time.Now(),
	})
	close(events)
	<-evDone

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
		r.waitEnter(out, "\nFinished with warnings/errors. Press Enter to return to macup report…")
	}
	return nil
}

type deferredUpgradeExecCmd struct {
	execStreams
	cfg     *config.Config
	store   *state.Store
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	appName string
	cask    string
	pkgKind string // "cask" | "formula"
	res     *ui.DeferredUpgradeExecResult
}

func (d *deferredUpgradeExecCmd) Run() error {
	out := d.outWriter()
	if d.brew == nil {
		d.res.Err = errors.New("Homebrew not found")
		return d.res.Err
	}
	if !providers.IsValidBrewToken(d.cask) {
		d.res.Err = fmt.Errorf("invalid package token %q", d.cask)
		return d.res.Err
	}
	env := primeAndBuildBrewEnv(d.cfg, nil, d.sudoMgr, out)
	keepKegs := d.cfg != nil && d.cfg.Schedule.RollbackRetentionDays > 0
	if keepKegs {
		env = append(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	// Bug #3 fix: deferred formulae (e.g. major bumps / runtime deps) MUST use `brew upgrade --formula`
	// and never attempt osascript quit/reopen on a CLI formula!
	if strings.EqualFold(d.pkgKind, "formula") {
		var intent *state.RollbackRecord
		if keepKegs && d.store != nil {
			intent, _ = automate.CaptureFormulaIntent(d.store, d.brew.Prefix, d.cask, "", d.cfg.Schedule.RollbackRetentionDays, time.Now())
		}
		_, _ = fmt.Fprintf(out, "\n==> Upgrading formula: brew upgrade --formula %s\n\n", d.cask)
		cmd := exec.Command(d.brew.Bin, "upgrade", "--formula", "--", d.cask)
		cmd.Stdin = d.stdin
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.Env = env
		if err := cmd.Run(); err != nil {
			d.res.Err = err
			d.waitEnter(out, fmt.Sprintf("\n✘ Upgrade failed (%v). Press Enter to return to macup report…", err))
			return nil
		}
		if intent != nil {
			intent.NewVer = automate.DetectCurrentFormulaVersion(d.brew.Prefix, d.cask)
			_ = automate.MarkRollbackActive(d.store, intent)
		}
		if d.store != nil {
			_ = d.store.InvalidatePlan()
		}
		return nil
	}

	reopen := false
	if d.appName != "" {
		_, _ = fmt.Fprintf(out, "\n==> Quitting %s cleanly…\n", d.appName)
		quitAppGracefully(d.appName)
		time.Sleep(1500 * time.Millisecond)
		reopen = true
	}
	_, _ = fmt.Fprintf(out, "==> Upgrading cached cask: brew upgrade --cask --greedy %s\n\n", d.cask)

	cmd := exec.Command(d.brew.Bin, "upgrade", "--cask", "--greedy", "--", d.cask)
	cmd.Stdin = d.stdin
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		d.res.Err = err
		d.waitEnter(out, fmt.Sprintf("\n✘ Upgrade failed (%v). Press Enter to return to macup report…", err))
		return nil
	}
	if d.store != nil {
		_ = d.store.InvalidatePlan()
	}
	if reopen {
		_, _ = fmt.Fprintf(out, "\n==> Reopening %s in background…\n", d.appName)
		reopenAppDetached(d.appName)
	}
	return nil
}

// quitAppGracefully asks a macOS app to quit via safe AppleScript argv passing with `--` option
// terminator and a 5s timeout so special characters or leading `-` in app names cannot inject AppleScript.
func quitAppGracefully(appName string) {
	if strings.TrimSpace(appName) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/osascript",
		"-e", "on run argv",
		"-e", "tell application (item 1 of argv) to quit",
		"-e", "end run",
		"--", appName,
	).Run()
}

func detectOpenAppSet() map[string]bool {
	out, err := exec.Command("/bin/ps", "-axo", "comm=").Output()
	if err != nil {
		return nil
	}
	res := make(map[string]bool)
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, ".app/")
		if idx < 0 {
			continue
		}
		prefix := line[:idx]
		if slash := strings.LastIndex(prefix, "/"); slash >= 0 {
			name := strings.ToLower(prefix[slash+1:])
			if name != "" {
				res[name] = true
			}
		}
	}
	return res
}

func isCaskAppRunning(cask, appName string, open map[string]bool) bool {
	if len(open) == 0 {
		return false
	}
	if appName != "" && open[strings.ToLower(strings.TrimSuffix(appName, ".app"))] {
		return true
	}
	norm := strings.ToLower(strings.ReplaceAll(cask, "-", " "))
	if open[strings.ToLower(cask)] || open[norm] {
		return true
	}
	return false
}
