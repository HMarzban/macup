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

	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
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
		info := automate.InspectAgent(sctx, execRunner, cfg.LogDir)
		scancel()
		if info.Installed && info.Loaded && !info.Paused {
			schedHint = fmt.Sprintf("background %s · %s", info.Mode, info.Schedule)
		}
	}
	return ui.ReportActions{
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
		BuildBatchAdoptExec: func(casks []string, force bool) (tea.ExecCommand, *ui.BatchAdoptExecResult) {
			res := &ui.BatchAdoptExecResult{}
			cmd := &batchAdoptExecCmd{
				cfg: cfg, brew: brew, sudoMgr: sudoMgr,
				casks: append([]string(nil), casks...), force: force, res: res,
			}
			return cmd, res
		},
		BuildRetryExec: func(stepIDs []string) (tea.ExecCommand, *ui.RetryExecResult) {
			res := &ui.RetryExecResult{StepIDs: stepIDs}
			cmd := &retryExecCmd{
				cfg: cfg, execRunner: execRunner, brew: brew,
				allSteps: allSteps, sudoMgr: sudoMgr, stepIDs: stepIDs, res: res,
			}
			return cmd, res
		},
		BuildDeferredUpgradeExec: func(appName, cask string) (tea.ExecCommand, *ui.DeferredUpgradeExecResult) {
			res := &ui.DeferredUpgradeExecResult{AppName: appName, Cask: cask}
			cmd := &deferredUpgradeExecCmd{
				cfg: cfg, brew: brew, sudoMgr: sudoMgr,
				appName: appName, cask: cask, res: res,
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
			persistRunRecord(store, rec, true)
		},
	}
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

func primeAndBuildBrewEnv(cfg *config.Config, sudoMgr *runner.SudoManager, out io.Writer) []string {
	if sudoMgr != nil && !sudoMgr.Valid() {
		sudoMgr.Prime(context.Background(), out)
	}
	env := os.Environ()
	if sudoMgr != nil && sudoMgr.Valid() && !cfg.BrewSudoReset {
		env = append(env, "HOMEBREW_SUDO_CHECKED=1")
	}
	return env
}

type batchAdoptExecCmd struct {
	execStreams
	cfg     *config.Config
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	casks   []string
	force   bool
	res     *ui.BatchAdoptExecResult
}

func (b *batchAdoptExecCmd) Run() error {
	out := b.outWriter()
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	flag := "--adopt"
	if b.force {
		flag = "--force"
	}
	_, _ = fmt.Fprintf(out, "\n==> Adopting %d selected apps via: brew install --cask %s …\n\n", len(b.casks), flag)
	runningApps := detectOpenAppSet()
	env := primeAndBuildBrewEnv(b.cfg, b.sudoMgr, out)
	for _, cask := range b.casks {
		if isCaskAppRunning(cask, "", runningApps) {
			b.res.Failed = append(b.res.Failed, cask+" (open)")
			_, _ = fmt.Fprintf(out, "! Skipping %s — app is currently open (quit it first, then re-run adopt)\n\n", cask)
			continue
		}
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
		b.waitEnter(out, fmt.Sprintf("Finished with %d failure(s). Press Enter to return to macup report…", len(b.res.Failed)))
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
	if isCaskAppRunning(a.cask, a.appName, detectOpenAppSet()) {
		a.res.Err = fmt.Errorf("%s is currently open — quit it first before adopting", a.appName)
		a.waitEnter(out, fmt.Sprintf("\n! %s is currently open. Quit it first, then press Enter to return to macup report…", a.appName))
		return nil
	}
	flag := "--adopt"
	if a.force {
		flag = "--force"
	}
	_, _ = fmt.Fprintf(out, "\n==> Adopting %s via: brew install --cask %s %s\n\n", a.appName, flag, a.cask)
	env := primeAndBuildBrewEnv(a.cfg, a.sudoMgr, out)

	var buf bytes.Buffer
	mw := io.MultiWriter(out, &buf)
	cmd := exec.Command(a.brew.Bin, "install", "--cask", flag, a.cask)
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
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	appName string
	cask    string
	res     *ui.DeferredUpgradeExecResult
}

func (d *deferredUpgradeExecCmd) Run() error {
	out := d.outWriter()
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
	env := primeAndBuildBrewEnv(d.cfg, d.sudoMgr, out)

	cmd := exec.Command(d.brew.Bin, "upgrade", "--cask", "--greedy", d.cask)
	cmd.Stdin = d.stdin
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		d.res.Err = err
		d.waitEnter(out, fmt.Sprintf("\n✘ Upgrade failed (%v). Press Enter to return to macup report…", err))
		return nil
	}
	if reopen {
		_, _ = fmt.Fprintf(out, "\n==> Reopening %s in background…\n", d.appName)
		_ = exec.Command("open", "-ga", d.appName).Start()
	}
	return nil
}

func detectOpenAppSet() map[string]bool {
	out, err := exec.Command("ps", "-axo", "comm=").Output()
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
