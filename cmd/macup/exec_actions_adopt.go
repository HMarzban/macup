package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

func resolveAppSys(sys *automate.MacAppSystem, r runner.Runner) *automate.MacAppSystem {
	if sys != nil {
		return sys
	}
	return automate.DefaultMacAppSystem(r)
}

func exitCodeFromErr(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func sanitizeAdoptReason(s string) string {
	c := runner.CleanActivityLine(runner.RedactSecrets(s))
	if runes := []rune(c); len(runes) > 140 {
		c = string(runes[:140])
	}
	return c
}

type adoptCaskParams struct {
	brew            *providers.BrewEnv
	store           *state.Store
	execRunner      runner.Runner
	appSys          *automate.MacAppSystem  // optional; defaults to automate.DefaultMacAppSystem(execRunner)
	catalog         *providers.Brew7Catalog // optional test override; defaults to providers.LoadBrew7Catalog()
	target          ui.AdoptTarget
	forceAll        bool
	quitOpen        bool
	runningApps     automate.RunningSet
	neutralDir      string
	stdin           io.Reader
	out             io.Writer
	getBrewEnv      func() []string
	versionMismatch *bool
}

func adoptSingleCask(p adoptCaskParams) ui.AdoptOutcome {
	t := p.target
	out := p.out
	if out == nil {
		out = io.Discard
	}
	displayName := runner.CleanActivityLine(strings.TrimSpace(t.AppName))
	if displayName == "" {
		displayName = runner.CleanActivityLine(t.Cask)
	}
	if !providers.IsValidBrewToken(t.Cask) {
		reason := sanitizeAdoptReason(fmt.Sprintf("invalid cask token %q", t.Cask))
		_, _ = fmt.Fprintf(out, "✘ %s failed: %s\n\n", displayName, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusFailed, Reason: reason}
	}

	wantForce := p.forceAll || t.Outdated
	action := "linking into Homebrew"
	if wantForce {
		action = "updating & managing via Homebrew"
	}
	_, _ = fmt.Fprintf(out, "==> %s (%s) — %s\n", displayName, t.Cask, action)

	tx := newCLITxManager(nil, p.store, p.execRunner, p.appSys, p.brew, p.catalog, false)
	var brewExec automate.BrewExecFunc
	if p.brew != nil {
		brewExec = func(_ context.Context, args, extraEnv []string) (string, int, bool) {
			var env []string
			if p.getBrewEnv != nil {
				env = p.getBrewEnv()
			}
			return capturedBrewExecFn(p.brew.Bin, p.neutralDir, env, p.stdin, out)(context.Background(), args, extraEnv)
		}
	}

	runningCopy := p.runningApps
	res := tx.AdoptCask(context.Background(), automate.AdoptReq{
		Token:                     t.Cask,
		AppName:                   t.AppName,
		AppPath:                   t.Path,
		Force:                     wantForce,
		QuitOpen:                  p.quitOpen,
		SmartVersionMismatchRetry: true,
		RunningApps:               &runningCopy,
		BrewExec:                  brewExec,
		Out:                       out,
		OnWarning:                 func(msg string) { _, _ = fmt.Fprintf(out, "  ! %s\n", msg) },
	})
	if p.versionMismatch != nil && res.VersionMismatch {
		*p.versionMismatch = true
	}

	reason := sanitizeAdoptReason(res.Reason)
	switch res.Status {
	case "adopted":
		for _, w := range res.Warnings {
			_, _ = fmt.Fprintf(out, "  ! %s\n", w)
		}
		_, _ = fmt.Fprintf(out, "✔ %s approved into Homebrew Cask (future macup runs will auto-update it)\n", displayName)
		if res.UsedForce {
			_, _ = fmt.Fprintln(out, "  Note: first launch may ask macOS Gatekeeper to confirm; future Homebrew upgrades inherit approval.")
		}
		_, _ = fmt.Fprintln(out)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusAdopted}
	case "skipped_open":
		_, _ = fmt.Fprintf(out, "! Skipping %s (%s) — %s\n\n", displayName, t.Cask, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusSkippedOpen, Reason: reason, ManualClose: res.ManualClose}
	case "disabled":
		_, _ = fmt.Fprintf(out, "✘ %s disabled: %s\n\n", displayName, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusDisabled, Reason: reason}
	default:
		_, _ = fmt.Fprintf(out, "✘ %s failed: %s\n\n", displayName, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusFailed, Reason: reason}
	}
}

type adoptSession struct {
	neutralDir  string
	getBrewEnv  func() []string
	releaseLock func()
	cleanup     func()
}

func openAdoptSession(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, sudoMgr *runner.SudoManager, out io.Writer) (*adoptSession, error) {
	releaseLock, err := acquireExecLock(store)
	if err != nil {
		return nil, err
	}
	neutralDir, cleanupDir := runner.PrepareNeutralWorkDir(stateDirOf(cfg))
	var brewEnv []string
	var envOnce sync.Once
	return &adoptSession{
		neutralDir:  neutralDir,
		releaseLock: releaseLock,
		cleanup: func() {
			cleanupDir()
			releaseLock()
		},
		getBrewEnv: func() []string {
			envOnce.Do(func() {
				brewEnv = buildBrewActionEnv(cfg, execRunner, sudoMgr, out)
			})
			return brewEnv
		},
	}, nil
}

type batchAdoptExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	targets    []ui.AdoptTarget
	forceAll   bool
	quitOpen   bool
	res        *ui.BatchAdoptExecResult
}

func (b *batchAdoptExecCmd) Run() error {
	if b.res == nil {
		b.res = &ui.BatchAdoptExecResult{}
	}
	appSys := resolveAppSys(b.appSys, b.execRunner)
	defer func() { b.res.RunningApps = appSys.DetectRunningApps(context.Background()).RawKeys() }()

	out := b.outWriter()
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	sess, err := openAdoptSession(b.cfg, b.store, b.execRunner, b.sudoMgr, out)
	if err != nil {
		b.res.Err = err
		return nil
	}
	defer sess.cleanup()

	modeLbl := "smart update + adopt"
	if b.forceAll {
		modeLbl = "force update + adopt all"
	} else if b.quitOpen {
		modeLbl = "quit + update + adopt"
	}
	_, _ = fmt.Fprintf(out, "\n==> Approving %d apps into Homebrew Cask (%s)…\n    Once approved, future 'macup' runs will automatically update them.\n\n", len(b.targets), modeLbl)

	for _, t := range b.targets {
		// Refresh running apps per cask (~5ms) to avoid mid-batch TOCTOU if user opens an app.
		runningApps := appSys.DetectRunningApps(context.Background())
		outcome := adoptSingleCask(adoptCaskParams{
			brew:        b.brew,
			store:       b.store,
			execRunner:  b.execRunner,
			appSys:      appSys,
			target:      t,
			forceAll:    b.forceAll,
			quitOpen:    b.quitOpen,
			runningApps: runningApps,
			neutralDir:  sess.neutralDir,
			stdin:       b.stdin,
			out:         out,
			getBrewEnv:  sess.getBrewEnv,
		})
		b.res.Outcomes = append(b.res.Outcomes, outcome)
		if outcome.Status == ui.AdoptStatusAdopted {
			b.res.Adopted = append(b.res.Adopted, t.Cask)
		} else {
			b.res.Failed = append(b.res.Failed, t.Cask)
		}
	}
	sess.releaseLock()
	if len(b.res.Failed) > 0 {
		b.waitEnter(out, fmt.Sprintf("Finished (%d approved, %d skipped/failed). Press Enter to return to macup report…", len(b.res.Adopted), len(b.res.Failed)))
	}
	return nil
}

type adoptExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	appName    string
	cask       string
	appPath    string
	force      bool
	quitOpen   bool
	res        *ui.AdoptExecResult
}

func (a *adoptExecCmd) Run() error {
	if a.res == nil {
		a.res = &ui.AdoptExecResult{AppName: a.appName, Cask: a.cask}
	}
	appSys := resolveAppSys(a.appSys, a.execRunner)
	defer func() { a.res.RunningApps = appSys.DetectRunningApps(context.Background()).RawKeys() }()

	out := a.outWriter()
	if a.brew == nil {
		a.res.Err = errors.New("Homebrew not found")
		a.res.Outcome = ui.AdoptOutcome{Cask: a.cask, AppName: a.appName, Status: ui.AdoptStatusFailed, Reason: "Homebrew not found"}
		return a.res.Err
	}
	sess, err := openAdoptSession(a.cfg, a.store, a.execRunner, a.sudoMgr, out)
	if err != nil {
		a.res.Err = err
		a.res.Outcome = ui.AdoptOutcome{Cask: a.cask, AppName: a.appName, Status: ui.AdoptStatusFailed, Reason: sanitizeAdoptReason(err.Error())}
		return nil
	}
	defer sess.cleanup()

	runningApps := appSys.DetectRunningApps(context.Background())
	var versionMismatch bool
	outcome := adoptSingleCask(adoptCaskParams{
		brew:            a.brew,
		store:           a.store,
		execRunner:      a.execRunner,
		appSys:          appSys,
		target:          ui.AdoptTarget{AppName: a.appName, Cask: a.cask, Path: a.appPath},
		forceAll:        a.force,
		quitOpen:        a.quitOpen,
		runningApps:     runningApps,
		neutralDir:      sess.neutralDir,
		stdin:           a.stdin,
		out:             out,
		getBrewEnv:      sess.getBrewEnv,
		versionMismatch: &versionMismatch,
	})
	a.res.Outcome = outcome
	a.res.VersionMismatch = versionMismatch
	sess.releaseLock()
	if outcome.Status != ui.AdoptStatusAdopted {
		reason := outcome.Reason
		if reason == "" {
			reason = outcome.Status
		}
		a.res.Err = errors.New(reason)
		a.waitEnter(out, fmt.Sprintf("\nPress Enter to return to macup report… (%s)", reason))
	}
	return nil
}

// pinItemAction enforces a strict kind allowlist ("formula" | "cask" | "app") and token validation
// so non-package items (such as advisory-only macOS KEVs) can never corrupt ignore_casks in config.toml.
func pinItemAction(cfg *config.Config, execRunner runner.Runner, brew *providers.BrewEnv, kind, name string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("empty package or app name")
	}
	switch k {
	case "formula":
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
	case "cask":
		if cfg == nil {
			return "", errors.New("config unavailable")
		}
		if !providers.IsValidBrewToken(name) {
			return "", fmt.Errorf("invalid cask token %q", name)
		}
		if err := config.ToggleIgnoreCask(cfg.ConfigPath, name, true); err != nil {
			return "", err
		}
		return fmt.Sprintf("Pinned cask %s in ignore_casks (unpin anytime: macup unpin %s)", name, name), nil
	case "app":
		if cfg == nil {
			return "", errors.New("config unavailable")
		}
		if strings.ContainsAny(name, "/\\\x00\r\n") || name == "." || name == ".." {
			return "", fmt.Errorf("invalid app name %q", name)
		}
		if err := config.ToggleIgnoreApp(cfg.ConfigPath, name, true); err != nil {
			return "", err
		}
		return fmt.Sprintf("Ignored app %s in ignore_apps (%s)", name, state.ShortPath(cfg.ConfigPath)), nil
	default:
		return "", fmt.Errorf("unsupported pin kind %q (allowed: formula, cask, app)", kind)
	}
}

// wireAutopilotReportActions attaches all Smart Rules, Autopilot Control Plane,
// Rollback Inspector, Batch Cached Flush, and Migration callbacks to ReportActions.
func wireAutopilotReportActions(actions *ui.ReportActions, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, sudoMgr *runner.SudoManager) {
	if actions == nil {
		return
	}
	if cfg != nil && store != nil && execRunner != nil {
		pctx, pcancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
		snap := buildAutopilotSnapshot(pctx, cfg, store, execRunner)
		pcancel()
		actions.PreloadedAutopilot = &snap
	}

	actions.BuildDeferredItemUpgradeExec = func(appName, pkg, kind string) (tea.ExecCommand, *ui.DeferredUpgradeExecResult) {
		k := strings.ToLower(strings.TrimSpace(kind))
		if k == "" {
			k = "cask"
		}
		res := &ui.DeferredUpgradeExecResult{AppName: appName, Cask: pkg, Kind: k}
		cmd := &deferredUpgradeExecCmd{
			cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr,
			appName: appName, cask: pkg, pkgKind: k, res: res,
		}
		return cmd, res
	}

	actions.BuildBatchCachedExec = func(targets []ui.CachedUpgradeTarget) (tea.ExecCommand, *ui.BatchCachedExecResult) {
		res := &ui.BatchCachedExecResult{}
		cmd := &batchCachedExecCmd{
			cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr,
			targets: append([]ui.CachedUpgradeTarget(nil), targets...), res: res,
		}
		return cmd, res
	}

	actions.BuildMigrateExec = func(oldPkg, replacement, kind string) (tea.ExecCommand, *ui.MigrateExecResult) {
		k := strings.ToLower(strings.TrimSpace(kind))
		if k == "" {
			k = "formula"
		}
		res := &ui.MigrateExecResult{OldPkg: oldPkg, Replacement: replacement, Kind: k}
		cmd := &migrateExecCmd{
			cfg: cfg, store: store, execRunner: execRunner, brew: brew, sudoMgr: sudoMgr,
			oldPkg: oldPkg, replacement: replacement, pkgKind: k, res: res,
		}
		return cmd, res
	}

	actions.PinItem = func(kind, name string) (string, error) {
		return pinItemAction(cfg, execRunner, brew, kind, name)
	}

	actions.LoadRules = func() *state.RuleSet {
		if store == nil {
			return state.NewRuleSet()
		}
		if rs, _ := store.LoadRules(); rs != nil {
			return rs
		}
		return state.NewRuleSet()
	}

	actions.UpdateRules = func(edit func(*state.RuleSet) error) error {
		if store == nil {
			return errors.New("state store unavailable")
		}
		lock, err := store.AcquireLock()
		if err != nil {
			return err
		}
		defer lock.Release()
		rs, err := store.LoadRules()
		if err != nil {
			return errors.New("cannot read existing update rules")
		}
		if err := edit(rs); err != nil {
			return err
		}
		if err := store.SaveRules(rs); err != nil {
			return err
		}
		_ = automate.SyncPendingRules(store, rs, time.Now())
		return nil
	}

	actions.Autopilot = buildAutopilotActions(context.Background(), cfg, store, execRunner, brew, sudoMgr)

	actions.LoadRollbacks = func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
		if store == nil {
			return nil, nil
		}
		ds, _ := store.LoadDaemonState()
		return store.ListRollbacks(), ds.ActiveQuarantined(time.Now())
	}

	actions.BuildRollbackExec = func(rec *state.RollbackRecord) (tea.ExecCommand, *ui.RollbackExecResult) {
		res := &ui.RollbackExecResult{Record: rec}
		cmd := &rollbackExecCmd{
			cfg: cfg, store: store, execRunner: execRunner, brew: brew,
			rec: rec, res: res,
		}
		return cmd, res
	}

	actions.ClearQuarantine = func(key string) error {
		if store == nil {
			return errors.New("state store unavailable")
		}
		_, err := clearQuarantine(store, key)
		return err
	}
}

type batchCachedExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	appSys     *automate.MacAppSystem
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	targets    []ui.CachedUpgradeTarget
	res        *ui.BatchCachedExecResult
}

func (b *batchCachedExecCmd) Run() error {
	if b.res == nil {
		b.res = &ui.BatchCachedExecResult{}
	}
	out := b.outWriter()
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	releaseLock, err := acquireExecLock(b.store)
	if err != nil {
		b.res.Err = err
		return nil
	}
	defer releaseLock()

	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(stateDirOf(b.cfg))
	defer cleanupNeutralDir()

	_, _ = fmt.Fprintf(out, "\n==> Applying %d pre-fetched cached updates…\n\n", len(b.targets))
	p := brewUpgradeParams{
		cfg:        b.cfg,
		store:      b.store,
		execRunner: b.execRunner,
		appSys:     b.appSys,
		brew:       b.brew,
		neutralDir: neutralDir,
		env:        buildBrewActionEnv(b.cfg, b.execRunner, b.sudoMgr, out),
		stdin:      b.stdin,
		out:        out,
	}

	for _, t := range b.targets {
		if !providers.IsValidBrewToken(t.Name) {
			b.res.Failed = append(b.res.Failed, t.Name)
			continue
		}
		var uerr error
		if strings.EqualFold(strings.TrimSpace(t.Kind), "formula") {
			uerr = upgradeManagedFormula(p, t.Name)
		} else {
			uerr = upgradeManagedCask(p, t.Name, t.AppName)
		}
		if uerr != nil {
			b.res.Failed = append(b.res.Failed, t.Name)
			_, _ = fmt.Fprintf(out, "✘ %s failed: %v\n\n", t.Name, uerr)
		} else {
			b.res.Upgraded = append(b.res.Upgraded, t)
			_, _ = fmt.Fprintf(out, "✔ %s upgraded\n\n", t.Name)
		}
	}

	if len(b.res.Upgraded) > 0 && b.store != nil {
		_ = b.store.InvalidatePlan()
	}
	releaseLock()
	if len(b.res.Failed) > 0 {
		b.waitEnter(out, fmt.Sprintf("Finished (%d applied, %d failed). Press Enter to return to macup…", len(b.res.Upgraded), len(b.res.Failed)))
	}
	return nil
}

type migrateExecCmd struct {
	execStreams
	cfg         *config.Config
	store       *state.Store
	execRunner  *runner.ExecRunner
	appSys      *automate.MacAppSystem
	brew        *providers.BrewEnv
	sudoMgr     *runner.SudoManager
	oldPkg      string
	replacement string
	pkgKind     string
	res         *ui.MigrateExecResult
}

func (m *migrateExecCmd) Run() error {
	if m.res == nil {
		m.res = &ui.MigrateExecResult{OldPkg: m.oldPkg, Replacement: m.replacement, Kind: m.pkgKind}
	}
	out := m.outWriter()
	if m.brew == nil {
		m.res.Err = errors.New("Homebrew not found")
		return m.res.Err
	}
	if !providers.IsValidBrewToken(m.replacement) || !providers.IsValidBrewToken(m.oldPkg) {
		m.res.Err = fmt.Errorf("invalid migration package token (%q -> %q)", m.oldPkg, m.replacement)
		return m.res.Err
	}
	releaseLock, err := acquireExecLock(m.store)
	if err != nil {
		m.res.Err = err
		return nil
	}
	defer releaseLock()

	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(stateDirOf(m.cfg))
	defer cleanupNeutralDir()

	env := buildBrewActionEnv(m.cfg, m.execRunner, m.sudoMgr, out)
	tx := newCLITxManager(m.cfg, m.store, m.execRunner, m.appSys, m.brew, nil, false)
	res := tx.Migrate(context.Background(), automate.MigrateReq{
		OldPkg:      m.oldPkg,
		Replacement: m.replacement,
		Kind:        m.pkgKind,
		BrewExec:    capturedBrewExecFn(m.brew.Bin, neutralDir, env, m.stdin, out),
		Out:         out,
	})
	if res.Err != nil {
		m.res.Err = res.Err
		releaseLock()
		m.waitEnter(out, fmt.Sprintf("\n✘ %v\nPress Enter to return to macup report…", m.res.Err))
		return nil
	}
	_, _ = fmt.Fprintf(out, "\n✔ Migrated %s -> %s\n", m.oldPkg, m.replacement)
	return nil
}

type rollbackExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	brew       *providers.BrewEnv
	rec        *state.RollbackRecord
	res        *ui.RollbackExecResult
}

func (rb *rollbackExecCmd) Run() error {
	if rb.res == nil {
		rb.res = &ui.RollbackExecResult{Record: rb.rec}
	}
	out := rb.outWriter()
	if rb.rec == nil || rb.store == nil {
		rb.res.Err = errors.New("invalid rollback record")
		return rb.res.Err
	}
	if rb.brew == nil {
		rb.res.Err = errors.New("Homebrew not found")
		return rb.res.Err
	}
	releaseLock, lockErr := acquireExecLock(rb.store)
	if lockErr != nil {
		rb.res.Err = lockErr
		return nil
	}
	defer releaseLock()
	if !rb.store.IsCurrentRollback(rb.rec) {
		rb.res.Err = errors.New("snapshot changed or is no longer available. Reopen rollback history")
		return nil
	}
	name := state.SanitizeSingleLine(rb.rec.Name)
	_, _ = fmt.Fprintf(out, "\n==> Restoring %s %s (%s -> %s) offline…\n\n", rb.rec.Kind, name, state.SanitizeSingleLine(rb.rec.NewVer), state.SanitizeSingleLine(rb.rec.OldVer))
	tx := newCLITxManager(rb.cfg, rb.store, rb.execRunner, nil, rb.brew, nil, false)
	res := tx.Rollback(context.Background(), automate.RollbackReq{
		Record:         rb.rec,
		ForceIfRunning: false,
		PinFormula:     true,
		SnoozeCask:     true,
		Out:            out,
	})
	if res.Err != nil {
		rb.res.Err = res.Err
		releaseLock()
		rb.waitEnter(out, fmt.Sprintf("\n✘ Rollback failed: %s\nPress Enter to return to macup report…", state.SanitizeSingleLine(res.Err.Error())))
		return nil
	}
	_, _ = fmt.Fprintf(out, "✔ Restored %s to %s\n", name, state.SanitizeSingleLine(rb.rec.OldVer))
	if rb.rec.Error != "" {
		_, _ = fmt.Fprintln(out, state.SanitizeSingleLine(rb.rec.Error))
	} else if rb.rec.Kind == "formula" {
		_, _ = fmt.Fprintf(out, "  Pinned %s in Homebrew so future upgrades skip the broken version.\n", name)
	} else if res.SnoozedCask {
		_, _ = fmt.Fprintf(out, "  Snoozed %s %s so future runs skip the broken version.\n", name, state.SanitizeSingleLine(rb.rec.NewVer))
	}
	if _, statErr := os.Stdout.Stat(); statErr == nil {
		time.Sleep(600 * time.Millisecond)
	}
	return nil
}
