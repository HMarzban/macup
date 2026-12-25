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
	"strings"
	"sync"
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
	base := execActionBase{cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr}
	actions := ui.ReportActions{
		PreloadedApps: preloaded,
		ScheduleHint:  schedHint,
		CanRelaunch:   true,
		BuildAdoptExec: func(appName, cask, appPath string, force, quitOpen bool) (tea.ExecCommand, *ui.AdoptExecResult) {
			res := &ui.AdoptExecResult{AppName: appName, Cask: cask}
			cmd := &adoptExecCmd{
				execActionBase: base,
				appName:        appName, cask: cask, appPath: appPath, force: force, quitOpen: quitOpen, res: res,
			}
			return cmd, res
		},
		BuildBatchAdoptExec: func(targets []ui.AdoptTarget, forceAll, quitOpen bool) (tea.ExecCommand, *ui.BatchAdoptExecResult) {
			res := &ui.BatchAdoptExecResult{}
			cmd := &batchAdoptExecCmd{
				execActionBase: base,
				targets:        append([]ui.AdoptTarget(nil), targets...), forceAll: forceAll, quitOpen: quitOpen, res: res,
			}
			return cmd, res
		},
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *ui.RetryExecResult) {
			res := &ui.RetryExecResult{StepIDs: stepIDs}
			cmd := &retryExecCmd{
				cfg: cfg, store: store, execRunner: execRunner, brew: brew,
				allSteps: allSteps, sudoMgr: sudoMgr, theme: theme, stepIDs: stepIDs, dryRun: dryRun, trustTeamID: trustTeamID, res: res,
			}
			return cmd, res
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
			if err := persistRunAndSyncPending(store, rec, time.Now()); err != nil {
				fmt.Fprintln(os.Stderr, "macup: could not refresh cached status and plan")
			}
		},
		HasReleaseNotesTarget: providers.HasReleaseNotesTarget,
		FetchReleaseNotes: func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return providers.FetchReleaseNotes(ctx, cfg, req)
		},
		LoadSettings: func() ui.AppSettings {
			return ui.AppSettingsFromConfig(cfg)
		},
		SaveSettings: func(s ui.AppSettings) (string, error) {
			return saveAppSettingsAndSync(context.Background(), execRunner, cfg, s)
		},
	}
	wireAutopilotReportActions(&actions, cfg, store, execRunner, brew, sudoMgr)
	return actions
}

func runScanTimestamp(rec *state.RunRecord) time.Time {
	if rec == nil {
		return time.Time{}
	}
	if !rec.End.IsZero() {
		return rec.End
	}
	return rec.Start
}

// persistRunAndSyncPending persists post-action updates from the interactive report without
// advancing pending.CheckedAt past the scan's real timestamp or overwriting a newer scan.
func persistRunAndSyncPending(store *state.Store, rec *state.RunRecord, now time.Time) error {
	if store == nil || rec == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !rec.DryRun {
		if latest, lerr := store.LoadRun(1); lerr != nil || latest == nil || rec.Start.IsZero() || !latest.Start.After(rec.Start) {
			persistRunRecord(store, rec, true)
		}
	}
	if rec.SelectedSteps > 0 && rec.TotalSteps > 0 && rec.SelectedSteps < rec.TotalSteps {
		return nil
	}
	prev, err := store.LoadPending()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	recMode := "manual"
	if rec.DryRun {
		recMode = "check"
	} else if rec.Trigger == "daemon" || rec.Trigger == "autopilot" {
		recMode = "smart-apply"
	}
	mode := recMode
	if !rec.DryRun && prev != nil && prev.Mode != "" {
		mode = prev.Mode
	}
	scanAt := runScanTimestamp(rec)
	if !scanAt.IsZero() && scanAt.After(now) {
		scanAt = now
	}
	if prev != nil && !prev.CheckedAt.IsZero() && !scanAt.IsZero() && prev.CheckedAt.After(scanAt) {
		// Allow only the small post-run snapshot gap from the same live run; never overwrite a newer scan.
		sameRun := (prev.Mode == recMode || (!rec.DryRun && prev.Mode != "check")) && prev.CheckedAt.Sub(scanAt) <= 30*time.Second
		if !sameRun {
			return nil
		}
	}
	checkedAt := scanAt
	if checkedAt.IsZero() {
		if prev != nil && !prev.CheckedAt.IsZero() {
			checkedAt = prev.CheckedAt
		} else {
			checkedAt = now
		}
	}
	rules, err := store.LoadRules()
	if err != nil {
		return err
	}
	proj := triage.FromRun(rec, rules, now)
	fresh := proj.ToPendingStatus(triage.PendingOpts{
		Mode:               mode,
		CheckedAt:          checkedAt,
		Prev:               prev,
		PreserveAutonomous: true,
	})
	return store.SavePending(fresh)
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

var (
	sudoValidFn = func(s *runner.SudoManager) bool { return s != nil && s.Valid() }
	sudoIsTTYFn = func(s *runner.SudoManager) bool { return s != nil && s.IsTTY() }
	primeSudoFn = func(ctx context.Context, s *runner.SudoManager, out io.Writer) {
		if s != nil {
			s.Prime(ctx, out)
		}
	}
)

type lockHolder struct {
	mu      sync.Mutex
	release func()
}

func (h *lockHolder) acquire(store *state.Store) error {
	rel, err := acquireExecLock(store)
	if err != nil {
		return err
	}
	h.mu.Lock()
	prev := h.release
	h.release = rel
	h.mu.Unlock()
	if prev != nil {
		prev()
	}
	return nil
}

func (h *lockHolder) releaseActive() {
	h.mu.Lock()
	rel := h.release
	h.release = nil
	h.mu.Unlock()
	if rel != nil {
		rel()
	}
}

func (h *lockHolder) releaseAroundPrime(ctx context.Context, store *state.Store, sudoMgr *runner.SudoManager, out io.Writer) error {
	h.releaseActive()
	primeSudoFn(ctx, sudoMgr, out)
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return h.acquire(store)
}

func assembleBrewActionEnv(cfg *config.Config, execRunner *runner.ExecRunner, sudoMgr *runner.SudoManager) []string {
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
	if cfg != nil && sudoMgr != nil && sudoValidFn(sudoMgr) && !cfg.BrewSudoReset {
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

type brewUpgradeParams struct {
	cfg        *config.Config
	store      *state.Store
	execRunner runner.Runner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	neutralDir string
	env        []string
	lockErr    error
	stdin      io.Reader
	out        io.Writer
}

func newCLITxManager(
	cfg *config.Config,
	store *state.Store,
	execRunner runner.Runner,
	appSys *automate.MacAppSystem,
	brew *providers.BrewEnv,
	cat *providers.Brew7Catalog,
	trustTeamID bool,
) *automate.TxManager {
	retention := 0
	greedy := "auto-updates"
	if cfg != nil {
		retention = cfg.Schedule.RollbackRetentionDays
		greedy = cfg.GreedyCasks
	}
	prefix, bin := "", ""
	if brew != nil {
		prefix = brew.Prefix
		bin = brew.Bin
	}
	if cat == nil {
		cat = providers.LoadBrew7Catalog()
	}
	return &automate.TxManager{
		Store:         store,
		Runner:        execRunner,
		AppSys:        resolveAppSys(appSys, execRunner),
		BrewPrefix:    prefix,
		BrewBin:       bin,
		RetentionDays: retention,
		TrustTeamID:   trustTeamID,
		GreedyCasks:   greedy,
		LookupCask:    providers.LookupCaskFunc(cat, brew),
		ValidateCask: func(tok, appPath string) error {
			return providers.ValidateCaskBundleIdentity(cat, tok, appPath)
		},
		ValidateAdopt: func(tok, appPath string) error {
			return providers.ValidateAdoptCaskIdentity(cat, tok, appPath)
		},
	}
}

func capturedBrewExecFn(brewBin, neutralDir string, baseEnv []string, stdin io.Reader, out io.Writer) automate.BrewExecFunc {
	return func(_ context.Context, args, extraEnv []string) (string, int, bool) {
		env := append([]string(nil), baseEnv...)
		for _, kv := range extraEnv {
			k, _, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			found := false
			for _, ex := range env {
				if strings.HasPrefix(ex, k+"=") {
					found = true
					break
				}
			}
			if !found {
				env = append(env, kv)
			}
		}
		outStr, err := runBrewCaptured(brewBin, neutralDir, env, stdin, out, args...)
		if err != nil {
			return outStr, exitCodeFromErr(err), false
		}
		return outStr, 0, false
	}
}

func lookupCachedPkgVersions(store *state.Store, kind, name string) (oldVer, newVer string) {
	if store == nil || name == "" {
		return "", ""
	}
	wantFormula := strings.EqualFold(strings.TrimSpace(kind), "formula")
	if plan, err := store.LoadPlan(); err == nil && plan != nil && len(plan.BrewOutdated) > 0 {
		if parsed, err := providers.ParseBrewOutdatedJSON(string(plan.BrewOutdated)); err == nil && parsed != nil {
			if wantFormula {
				for _, f := range parsed.Formulae {
					if strings.EqualFold(f.Name, name) {
						oldVer, newVer, _ = providers.FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
						break
					}
				}
			} else {
				for _, c := range parsed.Casks {
					if strings.EqualFold(c.Name, name) {
						oldVer, newVer, _ = providers.FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
						break
					}
				}
			}
		}
	}
	if !wantFormula && (oldVer == "" || newVer == "") {
		if ds, err := store.LoadDaemonState(); err == nil && ds != nil {
			if sc, ok := ds.StagedCasks[name]; ok {
				if oldVer == "" {
					oldVer = sc.OldVer
				}
				if newVer == "" {
					newVer = sc.NewVer
				}
			}
		}
	}
	if oldVer == "" || newVer == "" {
		if pending, err := store.LoadPending(); err == nil && pending != nil {
			for _, e := range pending.Entries {
				if strings.EqualFold(e.Kind, kind) && strings.EqualFold(e.Name, name) {
					if oldVer == "" {
						oldVer = e.OldVer
					}
					if newVer == "" {
						newVer = e.Version
					}
					break
				}
			}
		}
	}
	return oldVer, newVer
}

func upgradeManagedFormula(p brewUpgradeParams, name, oldVer, newVer string) error {
	if p.lockErr != nil {
		return p.lockErr
	}
	if oldVer == "" || newVer == "" {
		o, n := lookupCachedPkgVersions(p.store, "formula", name)
		if oldVer == "" {
			oldVer = o
		}
		if newVer == "" {
			newVer = n
		}
	}
	out := p.out
	if out == nil {
		out = io.Discard
	}
	_, _ = fmt.Fprintf(out, "==> Upgrading formula %s\n", name)
	tx := newCLITxManager(p.cfg, p.store, p.execRunner, p.appSys, p.brew, nil, false)
	res := tx.UpgradeFormulae(context.Background(), automate.FormulaUpgradeReq{
		Targets:          []automate.FormulaTarget{{Name: name, OldVer: oldVer, NewVer: newVer}},
		KeepRollbackKegs: p.cfg != nil && p.cfg.Schedule.RollbackRetentionDays > 0,
		BrewExec:         capturedBrewExecFn(p.brew.Bin, p.neutralDir, p.env, p.stdin, out),
	})
	if len(res.Outcomes) == 0 {
		return nil
	}
	o := res.Outcomes[0]
	if o.RolledBack {
		note := o.RollbackNote
		if note == "" {
			note = "post-upgrade verification failed; rolled back offline"
		}
		_, _ = fmt.Fprintf(out, "==> Rolled back %s: %s\n", name, note)
		return errors.New(note)
	}
	return o.Err
}

func upgradeManagedCask(p brewUpgradeParams, cask, appName, oldVer, newVer string) error {
	if p.lockErr != nil {
		return p.lockErr
	}
	if oldVer == "" || newVer == "" {
		o, n := lookupCachedPkgVersions(p.store, "cask", cask)
		if oldVer == "" {
			oldVer = o
		}
		if newVer == "" {
			newVer = n
		}
	}
	out := p.out
	if out == nil {
		out = io.Discard
	}
	_, _ = fmt.Fprintf(out, "==> Upgrading cached cask %s\n", cask)
	tx := newCLITxManager(p.cfg, p.store, p.execRunner, p.appSys, p.brew, nil, false)
	res := tx.UpgradeCask(context.Background(), automate.CaskUpgradeReq{
		Token:               cask,
		AppName:             appName,
		OldVer:              oldVer,
		NewVer:              newVer,
		RequireCoWBackup:    false,
		CheckOnDiskVersion:  true,
		QuitRunning:         true,
		ReopenOnSuccess:     true,
		EvictStaged:         true,
		SkipQuarantineCheck: true,
		BrewExec:            capturedBrewExecFn(p.brew.Bin, p.neutralDir, p.env, p.stdin, out),
		Out:                 out,
		OnWarning: func(msg string) {
			_, _ = fmt.Fprintf(out, "   %s\n", msg)
		},
	})
	if res.SkippedOnDisk {
		_, _ = fmt.Fprintf(out, "==> %s already up to date on disk\n", cask)
		return nil
	}
	if res.RolledBack {
		note := res.RollbackNote
		if note == "" {
			note = "post-upgrade verification failed; rolled back via APFS CoW"
		}
		_, _ = fmt.Fprintf(out, "==> Rolled back %s: %s\n", cask, note)
		return errors.New(note)
	}
	return res.Err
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

type execActionBase struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
}

func (b *execActionBase) resolvedAppSys() *automate.MacAppSystem {
	return resolveAppSys(b.appSys, b.execRunner)
}

func (b *execActionBase) txManager(cat *providers.Brew7Catalog, trustTeamID bool) *automate.TxManager {
	return newCLITxManager(b.cfg, b.store, b.execRunner, b.appSys, b.brew, cat, trustTeamID)
}

type execActionSession struct {
	base        *execActionBase
	out         io.Writer
	neutralDir  string
	lock        lockHolder
	lockErrMu   sync.Mutex
	lockErr     error
	releaseLock func()
	cleanupDir  func()
	envOnce     sync.Once
	env         []string
}

func (b *execActionBase) openSession(out io.Writer) (*execActionSession, error) {
	s := &execActionSession{
		base: b,
		out:  out,
	}
	if err := s.lock.acquire(b.store); err != nil {
		return nil, err
	}
	s.neutralDir, s.cleanupDir = runner.PrepareNeutralWorkDir(stateDirOf(b.cfg))
	s.releaseLock = s.lock.releaseActive
	return s, nil
}

func (s *execActionSession) cleanup() {
	if s.cleanupDir != nil {
		s.cleanupDir()
	}
	s.lock.releaseActive()
}

func (s *execActionSession) setLockError(err error) {
	s.lockErrMu.Lock()
	s.lockErr = err
	s.lockErrMu.Unlock()
}

func (s *execActionSession) lockError() error {
	s.lockErrMu.Lock()
	defer s.lockErrMu.Unlock()
	return s.lockErr
}

func (s *execActionSession) brewEnv() []string {
	s.envOnce.Do(func() {
		if s.base.sudoMgr != nil && sudoIsTTYFn(s.base.sudoMgr) {
			if err := s.lock.releaseAroundPrime(context.Background(), s.base.store, s.base.sudoMgr, s.out); err != nil {
				s.setLockError(err)
				return
			}
		}
		s.env = assembleBrewActionEnv(s.base.cfg, s.base.execRunner, s.base.sudoMgr)
	})
	return s.env
}

func (s *execActionSession) brewExec() automate.BrewExecFunc {
	env := s.brewEnv()
	if err := s.lockError(); err != nil {
		return func(_ context.Context, _ []string, _ []string) (string, int, bool) {
			return err.Error(), 3, false
		}
	}
	return capturedBrewExecFn(s.base.brew.Bin, s.neutralDir, env, s.base.stdin, s.out)
}

func (s *execActionSession) upgradeParams() brewUpgradeParams {
	env := s.brewEnv()
	return brewUpgradeParams{
		cfg:        s.base.cfg,
		store:      s.base.store,
		execRunner: s.base.execRunner,
		appSys:     s.base.appSys,
		brew:       s.base.brew,
		neutralDir: s.neutralDir,
		env:        env,
		lockErr:    s.lockError(),
		stdin:      s.base.stdin,
		out:        s.out,
	}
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
	parentCtx     context.Context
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
	var lockGuard lockHolder
	if !r.dryRun {
		if err := lockGuard.acquire(r.store); err != nil {
			if r.res != nil {
				r.res.Err = err
			}
			return nil
		}
		defer lockGuard.releaseActive()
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

	parentCtx := r.parentCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	retryCtx, stopSignals := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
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
		if needsSudo && r.sudoMgr != nil && sudoIsTTYFn(r.sudoMgr) {
			if err := lockGuard.releaseAroundPrime(retryCtx, r.store, r.sudoMgr, out); err != nil {
				if retryCtx.Err() != nil {
					return nil
				}
				if r.res != nil {
					r.res.Err = err
				}
				return nil
			}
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
		sudoMgr        *runner.SudoManager
		keepRollback   bool
		trustTeamID    bool
		networkMaxWait time.Duration
	)
	if r.dryRun {
		networkMaxWait = -1
	} else {
		sudoMgr = r.sudoMgr
		keepRollback = r.cfg != nil && r.cfg.Schedule.RollbackRetentionDays > 0
		trustTeamID = r.trustTeamID
	}
	opts := engine.Options{
		Steps:            steps,
		Selected:         sel,
		Parallel:         false,
		MaxWorkers:       1,
		DryRun:           r.dryRun,
		Verbose:          true,
		KeepRollbackKegs: keepRollback,
		TrustTeamID:      trustTeamID,
		NeutralDir:       neutralDir,
		Store:            r.store,
		Rules:            rules,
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
	lockGuard.releaseActive()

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
	execActionBase
	appName string
	cask    string
	pkgKind string // "cask" | "formula"
	res     *ui.DeferredUpgradeExecResult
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
	sess, err := d.openSession(out)
	if err != nil {
		d.res.Err = err
		return nil
	}
	defer sess.cleanup()

	p := sess.upgradeParams()
	if err := sess.lockError(); err != nil {
		d.res.Err = err
		return nil
	}
	_, _ = fmt.Fprintln(out)
	oldVer, newVer := lookupCachedPkgVersions(d.store, d.pkgKind, d.cask)
	// Deferred formulae MUST use `brew upgrade --formula` and never attempt quit/reopen on a CLI formula.
	if strings.EqualFold(d.pkgKind, "formula") {
		err = upgradeManagedFormula(p, d.cask, oldVer, newVer)
	} else {
		err = upgradeManagedCask(p, d.cask, d.appName, oldVer, newVer)
	}
	if err != nil {
		d.res.Err = err
		sess.releaseLock()
		d.waitEnter(out, fmt.Sprintf("\n✘ Upgrade failed (%v). Press Enter to return to macup report…", err))
		return nil
	}
	if d.store != nil {
		_ = d.store.InvalidatePlan()
	}
	return nil
}
