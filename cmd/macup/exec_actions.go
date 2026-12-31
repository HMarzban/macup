package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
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
		ConfigNotice:  configNotice(cfg),
		CanRelaunch:   true,
		StartTask:     startReportTask(base, allSteps, theme),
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
			if err := persistRunAndSyncPending(store, rec, time.Now(), automate.DisabledSources(cfg)...); err != nil {
				fmt.Fprintln(os.Stderr, "macup: could not refresh cached status and plan")
			}
		},
		RecordAction: func(rec *state.RunRecord) {
			persistRunRecord(store, rec, true)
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
	wireAutopilotReportActions(&actions, cfg, store, execRunner, brew, sudoMgr, theme)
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

// persistRunAndSyncPending persists post-action updates from the interactive report. The
// run keeps its own scan time, so it never advances pending.CheckedAt past the scan or
// replaces a source that was scanned more recently.
func persistRunAndSyncPending(store *state.Store, rec *state.RunRecord, now time.Time, disabled ...string) error {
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
	prev, err := store.LoadPending()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	mode := "manual"
	switch {
	case rec.DryRun:
		mode = "check"
	case prev != nil && prev.Mode != "":
		mode = prev.Mode
	case rec.Trigger == "daemon" || rec.Trigger == "autopilot":
		mode = "smart-apply"
	}
	scan := *rec
	scanAt := runScanTimestamp(rec)
	if scanAt.IsZero() && prev != nil {
		scanAt = prev.CheckedAt
	}
	if scanAt.IsZero() || scanAt.After(now) {
		scanAt = now
	}
	scan.End = scanAt
	_, _, err = automate.SyncPendingFromRun(store, &scan, nil, mode, true, scanAt, automate.SyncOpts{Disabled: disabled})
	return err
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

type brewUpgradeParams struct {
	ctx        context.Context
	cfg        *config.Config
	store      *state.Store
	execRunner runner.Runner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	neutralDir string
	env        []string
	lockErr    error
	onLine     func(string)
	out        io.Writer
	noRecord   *[]string // collects upgrades that cannot be rolled back
}

func (p brewUpgradeParams) addNoRecord(name string) {
	if p.noRecord != nil {
		*p.noRecord = append(*p.noRecord, name)
	}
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

// streamingBrewExecFn executes brew through ExecRunner.Run with Setpgid: true,
// Stdin: nil, non-interactive Homebrew env vars, and line-by-line streaming.
func streamingBrewExecFn(execRunner runner.Runner, brewBin, neutralDir string, baseEnv []string, onLine func(string), out io.Writer) automate.BrewExecFunc {
	return func(ctx context.Context, args, extraEnv []string) (string, int, bool) {
		if ctx == nil {
			ctx = context.Background()
		}
		env := appendEnvOverrides(baseEnv, []string{
			"HOMEBREW_NO_ENV_HINTS=1",
			"HOMEBREW_NO_AUTO_UPDATE=1",
			"NONINTERACTIVE=1",
			"SUDO_ASKPASS=/usr/bin/false",
		})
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
		r := resolveTaskRunner(execRunner)
		res := r.Run(ctx, runner.CmdSpec{
			Name:  brewBin,
			Args:  args,
			Dir:   neutralDir,
			Env:   env,
			Stdin: nil,
			OnLine: func(line string) {
				if onLine != nil {
					onLine(line)
				} else if out != nil {
					_, _ = fmt.Fprintln(out, line)
				}
			},
		})
		output := res.Output
		if res.ExitCode != 0 {
			if sudoErr := detectSudoRequiredErr(output, "brew "+strings.Join(args, " ")); sudoErr != nil {
				if output != "" && !strings.HasSuffix(output, "\n") {
					output += "\n"
				}
				output += "Error: " + sudoErr.Error() + "\n"
			}
		}
		return output, res.ExitCode, res.TimedOut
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

// errNotStarted marks a formula that a stop left untouched.
var errNotStarted = errors.New("not started")

func upgradeManagedFormula(p brewUpgradeParams, name, oldVer, newVer string) error {
	return upgradeManagedFormulae(p, []automate.FormulaTarget{{Name: name, OldVer: oldVer, NewVer: newVer}}, nil)[name]
}

// upgradeManagedFormulae upgrades the chosen formulae in one transaction, so
// everything Homebrew would change is planned and recorded before any of them
// changes. It returns the failures by name.
func upgradeManagedFormulae(p brewUpgradeParams, targets []automate.FormulaTarget, onStart func(name string)) map[string]error {
	errs := make(map[string]error)
	if p.lockErr != nil {
		for _, t := range targets {
			errs[t.Name] = p.lockErr
		}
		return errs
	}
	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	targets = slices.Clone(targets)
	names := make([]string, len(targets))
	for i := range targets {
		t := &targets[i]
		names[i] = t.Name
		if t.OldVer == "" || t.NewVer == "" {
			o, n := lookupCachedPkgVersions(p.store, "formula", t.Name)
			t.OldVer, t.NewVer = fallbackStr(t.OldVer, o), fallbackStr(t.NewVer, n)
		}
	}
	out := p.out
	if out == nil {
		out = io.Discard
	}
	current := func(name string) string {
		if p.brew == nil {
			return ""
		}
		return automate.DetectCurrentFormulaVersion(p.brew.Prefix, automate.BrewShortToken(name))
	}
	before := make(map[string]string, len(names))
	for _, name := range names {
		before[name] = current(name)
	}
	started := make(map[string]bool)
	tx := newCLITxManager(p.cfg, p.store, p.execRunner, p.appSys, p.brew, nil, false)
	res := tx.UpgradeFormulae(ctx, automate.FormulaUpgradeReq{
		Targets:          targets,
		KeepRollbackKegs: p.cfg != nil && p.cfg.Schedule.RollbackRetentionDays > 0,
		BrewExec:         streamingBrewExecFn(p.execRunner, p.brew.Bin, p.neutralDir, p.env, p.onLine, out),
		Held:             automate.StoredFormulaHolds(p.store, names),
		QueryPlan:        automate.BrewDryRunPlan(resolveTaskRunner(p.execRunner), p.brew.Bin, p.neutralDir, p.env),
		OnProgress: func(name, _ string) {
			started[name] = true
			_, _ = fmt.Fprintf(out, "==> Upgrading formula %s\n", name)
			if onStart != nil {
				onStart(name)
			}
		},
		OnLog: func(msg string) { _, _ = fmt.Fprintln(out, msg) },
	})

	key := func(name string) string { return strings.ToLower(automate.BrewShortToken(name)) }
	skipped := make(map[string]string)
	for _, d := range res.Dropped {
		skipped[key(d.Name)] = d.Reason
	}
	unclaimed := make(map[string]automate.FormulaOutcome)
	for _, o := range res.Outcomes {
		unclaimed[key(o.Name)] = o
	}
	for _, t := range targets {
		o, ran := unclaimed[key(t.Name)]
		delete(unclaimed, key(t.Name))
		reason, dropped := skipped[key(t.Name)]
		switch {
		case dropped:
			_, _ = fmt.Fprintf(out, "==> Skipped %s: %s\n", t.Name, reason)
			errs[t.Name] = errors.New(reason)
		case ctx.Err() != nil && !started[t.Name] && current(t.Name) == before[t.Name]:
			errs[t.Name] = fmt.Errorf("%w: %w", errNotStarted, ctx.Err())
		case !ran:
			errs[t.Name] = fmt.Errorf("Homebrew did not change %s", t.Name)
		case o.RolledBack:
			note := fallbackStr(o.RollbackNote, "post-upgrade verification failed; rolled back offline")
			_, _ = fmt.Fprintf(out, "==> Rolled back %s: %s\n", t.Name, note)
			errs[t.Name] = errors.New(note)
		case o.Err != nil:
			errs[t.Name] = o.Err
		}
	}
	// Homebrew changes more than was chosen; say when one of those went wrong.
	for _, o := range res.Outcomes {
		if o.NoRecord {
			p.addNoRecord(o.Name)
		}
		if _, extra := unclaimed[key(o.Name)]; extra && o.Err != nil {
			_, _ = fmt.Fprintf(out, "==> %s, changed along with your selection: %v\n", o.Name, o.Err)
		}
	}
	return errs
}

func upgradeManagedCask(p brewUpgradeParams, cask, appName, oldVer, newVer string) error {
	if p.lockErr != nil {
		return p.lockErr
	}
	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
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
	res := tx.UpgradeCask(ctx, automate.CaskUpgradeReq{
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
		BrewExec:            streamingBrewExecFn(p.execRunner, p.brew.Bin, p.neutralDir, p.env, p.onLine, out),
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
	if res.NoRecord {
		p.addNoRecord(cask)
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
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	catalog    *providers.Brew7Catalog // optional test override; defaults to providers.LoadBrew7Catalog()
}

func (b *execActionBase) resolvedAppSys() *automate.MacAppSystem {
	return resolveAppSys(b.appSys, b.execRunner)
}
