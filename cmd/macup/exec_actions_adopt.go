package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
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
	ctx             context.Context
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
	onLine          func(string)
	out             io.Writer
	getBrewEnv      func() []string
	getLockErr      func() error
	versionMismatch *bool
}

func adoptSingleCask(p adoptCaskParams) ui.AdoptOutcome {
	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
	}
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
		action = "managing via Homebrew, updating if older"
	}
	_, _ = fmt.Fprintf(out, "==> %s (%s) — %s\n", displayName, t.Cask, action)

	tx := newCLITxManager(nil, p.store, p.execRunner, p.appSys, p.brew, p.catalog, false)
	var brewExec automate.BrewExecFunc
	if p.brew != nil {
		brewExec = func(callCtx context.Context, args, extraEnv []string) (string, int, bool) {
			var env []string
			if p.getBrewEnv != nil {
				env = p.getBrewEnv()
			}
			if p.getLockErr != nil {
				if err := p.getLockErr(); err != nil {
					return err.Error(), 3, false
				}
			}
			if callCtx == nil {
				callCtx = ctx
			}
			return streamingBrewExecFn(p.execRunner, p.brew.Bin, p.neutralDir, env, p.onLine, out)(callCtx, args, extraEnv)
		}
	}

	runningCopy := p.runningApps
	res := tx.AdoptCask(ctx, automate.AdoptReq{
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

// wireAutopilotReportActions attaches Smart Rules, Autopilot Control Plane,
// Rollback Inspector, Pin, and Quarantine callbacks to ReportActions.
func wireAutopilotReportActions(actions *ui.ReportActions, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, sudoMgr *runner.SudoManager, themeOpt ...ui.Theme) {
	if actions == nil {
		return
	}
	if cfg != nil && store != nil && execRunner != nil {
		pctx, pcancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
		snap := buildAutopilotSnapshot(pctx, cfg, store, execRunner)
		pcancel()
		actions.PreloadedAutopilot = &snap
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
			return err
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

	actions.Autopilot = buildAutopilotActions(context.Background(), cfg, store, execRunner, brew, sudoMgr, themeOpt...)

	actions.LoadRollbacks = func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
		if store == nil {
			return nil, nil
		}
		ds, _ := store.LoadDaemonState()
		records := store.ListRollbacks()
		if brew != nil {
			records, _ = markUnavailableSnapshots(brew.Prefix, records)
		}
		return records, ds.ActiveQuarantined(time.Now())
	}

	actions.ClearQuarantine = func(key string) error {
		if store == nil {
			return errors.New("state store unavailable")
		}
		_, err := clearQuarantine(store, key)
		return err
	}
}

func isRollbackFailureOutcome(o ui.AdoptOutcome) bool {
	return strings.Contains(strings.ToLower(o.Reason), "rollback failed")
}

func runTaskAdopt(
	ctx context.Context,
	base execActionBase,
	lock *lockHolder,
	neutralDir string,
	req ui.TaskRequest,
	pump *taskEventPump,
	authCh <-chan ui.AuthResponse,
) (*ui.TaskOutcome, ui.TaskPhase) {
	out := &ui.TaskOutcome{Kind: ui.TaskAdopt}
	isSingle := len(req.Targets) == 1 && !strings.HasPrefix(req.Title, "Approve ")
	appSys := base.resolvedAppSys()

	failAdopt := func(err error, phase ui.TaskPhase) (*ui.TaskOutcome, ui.TaskPhase) {
		out.Err = err
		running := appSys.DetectRunningApps(context.Background()).RawKeys()
		if isSingle {
			t := req.Targets[0]
			outcome := ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName}
			if phase != ui.PhaseCancelled {
				outcome.Status = ui.AdoptStatusFailed
				outcome.Reason = sanitizeAdoptReason(err.Error())
			}
			out.Adopt = &ui.AdoptExecResult{
				AppName:     t.AppName,
				Cask:        t.Cask,
				Err:         err,
				RunningApps: running,
				Outcome:     outcome,
			}
		} else {
			out.BatchAdopt = &ui.BatchAdoptExecResult{Err: err, RunningApps: running}
		}
		return out, phase
	}

	if len(req.Targets) == 0 {
		return failAdopt(errors.New("no apps selected to adopt"), ui.PhaseFailed)
	}
	if base.brew == nil {
		return failAdopt(errors.New("Homebrew not found"), ui.PhaseFailed)
	}
	if err := lock.acquire(base.store); err != nil {
		return failAdopt(err, ui.PhaseFailed)
	}

	// Upfront sudo auth STRICTLY BEFORE QuitAndVerify / BackupCaskCoW / item 1.
	if base.sudoMgr != nil && needsSudoForTask(req, base.catalog, base.brew) {
		if err := runUpfrontTaskAuth(ctx, base.sudoMgr, lock, base.store, "Administrator permission required for cask adoption", pump.EmitImmediate, authCh); err != nil {
			phase := ui.PhaseFailed
			if errors.Is(err, context.Canceled) {
				phase = ui.PhaseCancelled
			}
			return failAdopt(err, phase)
		}
	}

	env := taskBrewBaseEnv(base.cfg, base.execRunner, base.sudoMgr, ctx)
	r := resolveTaskRunner(base.execRunner)
	w := pump.Writer()

	if isSingle {
		t := req.Targets[0]
		pump.SetProgress(ui.PhaseFetch, 1, 1, fallbackStr(t.AppName, t.Cask), "Adopting "+t.Cask)
		runningApps := appSys.DetectRunningApps(ctx)
		var versionMismatch bool
		outcome := adoptSingleCask(adoptCaskParams{
			ctx:             ctx,
			brew:            base.brew,
			store:           base.store,
			execRunner:      r,
			appSys:          appSys,
			catalog:         base.catalog,
			target:          t,
			forceAll:        req.Force,
			quitOpen:        req.QuitOpen,
			runningApps:     runningApps,
			neutralDir:      neutralDir,
			onLine:          pump.PushLine,
			out:             w,
			getBrewEnv:      func() []string { return env },
			versionMismatch: &versionMismatch,
		})
		res := &ui.AdoptExecResult{
			AppName:         t.AppName,
			Cask:            t.Cask,
			Outcome:         outcome,
			VersionMismatch: versionMismatch,
			RunningApps:     appSys.DetectRunningApps(context.Background()).RawKeys(),
		}
		out.Adopt = res
		if outcome.Status == ui.AdoptStatusAdopted {
			if base.store != nil {
				_ = base.store.InvalidatePlan()
				reconcilePendingPackages(base.store, []ui.CachedUpgradeTarget{{Kind: "cask", Name: t.Cask, AppName: t.AppName}}, time.Now())
			}
			if ctx.Err() != nil {
				res.Err = ctx.Err()
				out.Err = ctx.Err()
				return out, ui.PhaseCancelled
			}
			out.Summary = "Adopted " + fallbackStr(t.AppName, t.Cask)
			return out, ui.PhaseDone
		}
		if ctx.Err() != nil {
			if !isRollbackFailureOutcome(outcome) {
				res.Outcome.Status = ""
				res.Outcome.Reason = ""
			}
			res.Err = ctx.Err()
			out.Err = ctx.Err()
			return out, ui.PhaseCancelled
		}
		reason := fallbackStr(outcome.Reason, outcome.Status)
		res.Err = errors.New(reason)
		out.Err = res.Err
		return out, ui.PhaseFailed
	}

	ba := &ui.BatchAdoptExecResult{}
	out.BatchAdopt = ba
	var adoptedTargets []ui.CachedUpgradeTarget
	for i, t := range req.Targets {
		if ctx.Err() != nil {
			break
		}
		pump.SetProgress(ui.PhaseFetch, i+1, len(req.Targets), fallbackStr(t.AppName, t.Cask), "Adopting "+t.Cask)
		runningApps := appSys.DetectRunningApps(ctx)
		outcome := adoptSingleCask(adoptCaskParams{
			ctx:         ctx,
			brew:        base.brew,
			store:       base.store,
			execRunner:  r,
			appSys:      appSys,
			catalog:     base.catalog,
			target:      t,
			forceAll:    req.Force,
			quitOpen:    req.QuitOpen,
			runningApps: runningApps,
			neutralDir:  neutralDir,
			onLine:      pump.PushLine,
			out:         w,
			getBrewEnv:  func() []string { return env },
		})
		if outcome.Status == ui.AdoptStatusAdopted {
			ba.Outcomes = append(ba.Outcomes, outcome)
			ba.Adopted = append(ba.Adopted, t.Cask)
			adoptedTargets = append(adoptedTargets, ui.CachedUpgradeTarget{Kind: "cask", Name: t.Cask, AppName: t.AppName})
			continue
		}
		if ctx.Err() != nil && !isRollbackFailureOutcome(outcome) {
			break
		}
		ba.Outcomes = append(ba.Outcomes, outcome)
		ba.Failed = append(ba.Failed, t.Cask)
	}
	if len(adoptedTargets) > 0 && base.store != nil {
		_ = base.store.InvalidatePlan()
		reconcilePendingPackages(base.store, adoptedTargets, time.Now())
	}
	ba.RunningApps = appSys.DetectRunningApps(context.Background()).RawKeys()
	if ctx.Err() != nil {
		ba.Err = ctx.Err()
		out.Err = ctx.Err()
		return out, ui.PhaseCancelled
	}
	if len(ba.Failed) > 0 {
		out.Summary = partialSummary("Approved", len(ba.Adopted), ba.Failed)
		out.Err = fmt.Errorf("%d app(s) could not be adopted", len(ba.Failed))
		return out, ui.PhaseFailed
	}
	out.Summary = fmt.Sprintf("Approved %d apps into Homebrew Cask", len(ba.Adopted))
	return out, ui.PhaseDone
}

func runTaskUpgrade(
	ctx context.Context,
	base execActionBase,
	lock *lockHolder,
	neutralDir string,
	req ui.TaskRequest,
	pump *taskEventPump,
	authCh <-chan ui.AuthResponse,
) (*ui.TaskOutcome, ui.TaskPhase) {
	out := &ui.TaskOutcome{Kind: ui.TaskUpgrade}
	isSingleDeferred := req.PkgKind != "" && len(req.CachedTargets) == 1

	failUpgrade := func(err error, phase ui.TaskPhase) (*ui.TaskOutcome, ui.TaskPhase) {
		out.Err = err
		if isSingleDeferred {
			t := req.CachedTargets[0]
			out.Deferred = &ui.DeferredUpgradeExecResult{AppName: t.AppName, Cask: t.Name, Kind: fallbackStr(req.PkgKind, t.Kind), Err: err}
		} else {
			out.BatchCached = &ui.BatchCachedExecResult{Err: err}
		}
		return out, phase
	}

	if len(req.CachedTargets) == 0 {
		return failUpgrade(errors.New("no packages selected to upgrade"), ui.PhaseFailed)
	}
	for _, t := range req.CachedTargets {
		if !state.IsValidBrewToken(t.Name) {
			return failUpgrade(fmt.Errorf("invalid package token %q", t.Name), ui.PhaseFailed)
		}
	}
	if base.brew == nil {
		return failUpgrade(errors.New("Homebrew not found"), ui.PhaseFailed)
	}
	if err := lock.acquire(base.store); err != nil {
		return failUpgrade(err, ui.PhaseFailed)
	}

	// Upfront sudo auth STRICTLY BEFORE QuitAndVerify / BackupCaskCoW / item 1.
	if base.sudoMgr != nil && needsSudoForTask(req, base.catalog, base.brew) {
		if err := runUpfrontTaskAuth(ctx, base.sudoMgr, lock, base.store, "Administrator permission required for cask upgrade", pump.EmitImmediate, authCh); err != nil {
			phase := ui.PhaseFailed
			if errors.Is(err, context.Canceled) {
				phase = ui.PhaseCancelled
			}
			return failUpgrade(err, phase)
		}
	}

	env := taskBrewBaseEnv(base.cfg, base.execRunner, base.sudoMgr, ctx)
	r := resolveTaskRunner(base.execRunner)
	w := pump.Writer()
	params := brewUpgradeParams{
		ctx:        ctx,
		cfg:        base.cfg,
		store:      base.store,
		execRunner: r,
		appSys:     base.appSys,
		brew:       base.brew,
		neutralDir: neutralDir,
		env:        env,
		onLine:     pump.PushLine,
		out:        w,
	}
	var noRecord []string
	params.noRecord = &noRecord
	defer func() {
		if len(noRecord) == 0 || base.store == nil {
			return
		}
		out.Notice = providers.NoRollbackWarning(noRecord)
		pump.PushLine(out.Notice)
		short := "cannot be rolled back: " + strings.Join(noRecord, ", ")
		if out.Summary != "" {
			short = out.Summary + "; " + short
		}
		out.Summary = short
	}()

	if isSingleDeferred {
		t := req.CachedTargets[0]
		kind := strings.ToLower(strings.TrimSpace(fallbackStr(req.PkgKind, t.Kind)))
		if kind == "" {
			kind = "cask"
		}
		pump.SetProgress(ui.PhaseFetch, 1, 1, fallbackStr(t.AppName, t.Name), "Upgrading "+t.Name)
		oldVer, newVer := lookupCachedPkgVersions(base.store, kind, t.Name)
		var uerr error
		if kind == "formula" {
			uerr = upgradeManagedFormula(params, t.Name, oldVer, newVer)
		} else {
			uerr = upgradeManagedCask(params, t.Name, t.AppName, oldVer, newVer)
		}
		res := &ui.DeferredUpgradeExecResult{AppName: t.AppName, Cask: t.Name, Kind: kind, Err: uerr}
		out.Deferred = res
		if uerr == nil {
			if base.store != nil {
				_ = base.store.InvalidatePlan()
				reconcilePendingPackages(base.store, []ui.CachedUpgradeTarget{{Kind: kind, Name: t.Name, AppName: t.AppName}}, time.Now())
			}
			if ctx.Err() != nil {
				out.Err = ctx.Err()
				return out, ui.PhaseCancelled
			}
			out.Summary = "Upgraded " + fallbackStr(t.AppName, t.Name)
			return out, ui.PhaseDone
		}
		if ctx.Err() != nil {
			res.Err = ctx.Err()
			out.Err = ctx.Err()
			out.Summary = "Stopped. " + t.Name + " may be part way through. Run: macup check"
			return out, ui.PhaseCancelled
		}
		out.Err = uerr
		return out, ui.PhaseFailed
	}

	bc := &ui.BatchCachedExecResult{}
	out.BatchCached = bc
	total := len(req.CachedTargets)
	var chosen, casks []ui.CachedUpgradeTarget
	var formulae []automate.FormulaTarget
	for _, t := range req.CachedTargets {
		if strings.EqualFold(strings.TrimSpace(t.Kind), "formula") {
			chosen = append(chosen, t)
			formulae = append(formulae, automate.FormulaTarget{Name: t.Name})
		} else {
			casks = append(casks, t)
		}
	}
	failed := func(name string, err error) {
		bc.Failed = append(bc.Failed, name)
		pump.PushLine(fmt.Sprintf("Failed %s: %v", name, err))
	}

	// Formulae go together: upgrading one can upgrade another that was chosen.
	switch {
	case len(formulae) == 0:
	case ctx.Err() != nil:
		bc.NotStarted = append(bc.NotStarted, targetTokens(chosen)...)
	default:
		pump.SetProgress(ui.PhaseFetch, 1, total, chosen[0].Name, "Checking what Homebrew would change")
		step := 0
		errs := upgradeManagedFormulae(params, formulae, func(name string) {
			step++
			pump.SetProgress(ui.PhaseFetch, step, total, name, "Upgrading "+name)
		})
		for _, t := range chosen {
			switch uerr := errs[t.Name]; {
			case uerr == nil:
				bc.Upgraded = append(bc.Upgraded, t)
			case errors.Is(uerr, errNotStarted):
				bc.NotStarted = append(bc.NotStarted, t.Name)
			case ctx.Err() != nil && errors.Is(uerr, ctx.Err()):
				bc.Unknown = append(bc.Unknown, t.Name)
			default:
				failed(t.Name, uerr)
			}
		}
	}

	for i, t := range casks {
		if ctx.Err() != nil {
			bc.NotStarted = append(bc.NotStarted, targetTokens(casks[i:])...)
			break
		}
		pump.SetProgress(ui.PhaseFetch, len(formulae)+i+1, total, fallbackStr(t.AppName, t.Name), "Upgrading "+t.Name)
		oldVer, newVer := lookupCachedPkgVersions(base.store, "cask", t.Name)
		switch uerr := upgradeManagedCask(params, t.Name, t.AppName, oldVer, newVer); {
		case uerr == nil:
			bc.Upgraded = append(bc.Upgraded, t)
		case ctx.Err() != nil:
			bc.Unknown = append(bc.Unknown, t.Name)
		default:
			failed(t.Name, uerr)
		}
	}
	if len(bc.Upgraded) > 0 && base.store != nil {
		_ = base.store.InvalidatePlan()
		reconcilePendingPackages(base.store, bc.Upgraded, time.Now())
	}
	if ctx.Err() != nil {
		bc.Err = ctx.Err()
		out.Err = ctx.Err()
		out.Summary = stoppedBatchSummary(bc)
		pump.PushLine(out.Summary)
		return out, ui.PhaseCancelled
	}
	if len(bc.Failed) > 0 {
		out.Summary = partialSummary("Applied", len(bc.Upgraded), bc.Failed)
		out.Err = fmt.Errorf("%d package(s) failed to upgrade", len(bc.Failed))
		return out, ui.PhaseFailed
	}
	out.Summary = fmt.Sprintf("Applied %d cached updates", len(bc.Upgraded))
	return out, ui.PhaseDone
}

func runTaskMigrate(
	ctx context.Context,
	base execActionBase,
	lock *lockHolder,
	neutralDir string,
	req ui.TaskRequest,
	pump *taskEventPump,
	authCh <-chan ui.AuthResponse,
) (*ui.TaskOutcome, ui.TaskPhase) {
	kind := strings.ToLower(strings.TrimSpace(req.PkgKind))
	if kind == "" {
		kind = "formula"
	}
	mres := &ui.MigrateExecResult{OldPkg: req.OldPkg, Replacement: req.Replacement, Kind: kind}
	out := &ui.TaskOutcome{Kind: ui.TaskMigrate, Migrate: mres}

	if base.brew == nil {
		mres.Err = errors.New("Homebrew not found")
		out.Err = mres.Err
		return out, ui.PhaseFailed
	}
	if !state.IsValidBrewToken(req.OldPkg) || !state.IsValidBrewToken(req.Replacement) {
		mres.Err = fmt.Errorf("invalid migration package token (%q -> %q)", req.OldPkg, req.Replacement)
		out.Err = mres.Err
		return out, ui.PhaseFailed
	}
	if err := lock.acquire(base.store); err != nil {
		mres.Err = err
		out.Err = err
		return out, ui.PhaseFailed
	}

	if base.sudoMgr != nil && needsSudoForTask(req, base.catalog, base.brew) {
		if err := runUpfrontTaskAuth(ctx, base.sudoMgr, lock, base.store, "Administrator permission required for cask migration", pump.EmitImmediate, authCh); err != nil {
			mres.Err = err
			out.Err = err
			if errors.Is(err, context.Canceled) {
				return out, ui.PhaseCancelled
			}
			return out, ui.PhaseFailed
		}
	}

	pump.SetProgress(ui.PhaseInstall, 1, 1, req.OldPkg+" -> "+req.Replacement, "Migrating "+req.OldPkg+" -> "+req.Replacement)
	env := taskBrewBaseEnv(base.cfg, base.execRunner, base.sudoMgr, ctx)
	r := resolveTaskRunner(base.execRunner)
	w := pump.Writer()
	tx := newCLITxManager(base.cfg, base.store, r, base.appSys, base.brew, base.catalog, false)
	res := tx.Migrate(ctx, automate.MigrateReq{
		OldPkg:      req.OldPkg,
		Replacement: req.Replacement,
		Kind:        kind,
		BrewExec:    streamingBrewExecFn(r, base.brew.Bin, neutralDir, env, pump.PushLine, w),
		Out:         w,
	})
	if res.Err != nil {
		mres.Err = res.Err
		out.Err = res.Err
		if ctx.Err() != nil {
			return out, ui.PhaseCancelled
		}
		return out, ui.PhaseFailed
	}
	if base.store != nil {
		_ = base.store.InvalidatePlan()
		reconcilePendingPackages(base.store, []ui.CachedUpgradeTarget{{Kind: kind, Name: req.OldPkg}}, time.Now())
	}
	out.Summary = fmt.Sprintf("Migrated %s -> %s", req.OldPkg, req.Replacement)
	return out, ui.PhaseDone
}

func runTaskRollback(
	ctx context.Context,
	base execActionBase,
	lock *lockHolder,
	req ui.TaskRequest,
	pump *taskEventPump,
) (*ui.TaskOutcome, ui.TaskPhase) {
	rbRes := &ui.RollbackExecResult{Record: req.RollbackRec}
	out := &ui.TaskOutcome{Kind: ui.TaskRollback, Rollback: rbRes}

	if req.RollbackRec == nil || base.store == nil {
		rbRes.Err = errors.New("invalid rollback record")
		out.Err = rbRes.Err
		return out, ui.PhaseFailed
	}
	if base.brew == nil {
		rbRes.Err = errors.New("Homebrew not found")
		out.Err = rbRes.Err
		return out, ui.PhaseFailed
	}
	if err := lock.acquire(base.store); err != nil {
		rbRes.Err = err
		out.Err = err
		return out, ui.PhaseFailed
	}
	if !base.store.IsCurrentRollback(req.RollbackRec) {
		rbRes.Err = errors.New("snapshot changed or is no longer available. Reopen rollback history")
		out.Err = rbRes.Err
		return out, ui.PhaseFailed
	}

	name := state.SanitizeSingleLine(req.RollbackRec.Name)
	pump.EmitImmediate(ui.TaskEvent{
		Phase:           ui.PhaseInstall,
		ItemIndex:       1,
		ItemTotal:       1,
		ItemLabel:       name,
		StatusLine:      fmt.Sprintf("Restoring %s (%s -> %s) offline...", name, state.SanitizeSingleLine(req.RollbackRec.NewVer), state.SanitizeSingleLine(req.RollbackRec.OldVer)),
		Uninterruptible: true,
	})
	pump.SetUninterruptible(true)

	// Guard rollback with context.WithoutCancel (3m ceiling) so Ctrl+C/SIGTERM cannot
	// tear down an in-flight APFS CoW swap or Cellar relink.
	rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackSafeTimeout)
	defer rbCancel()

	r := resolveTaskRunner(base.execRunner)
	w := pump.Writer()
	tx := newCLITxManager(base.cfg, base.store, r, base.appSys, base.brew, base.catalog, false)
	res := tx.Rollback(rbCtx, automate.RollbackReq{
		Record:         req.RollbackRec,
		ForceIfRunning: false,
		PinFormula:     true,
		SnoozeCask:     true,
		Out:            w,
	})
	if res.Err != nil {
		rbRes.Err = res.Err
		out.Err = res.Err
		return out, ui.PhaseFailed
	}
	if req.RollbackRec.Error != "" {
		pump.PushLine(state.SanitizeSingleLine(req.RollbackRec.Error))
	} else if req.RollbackRec.Kind == "formula" {
		pump.PushLine(manualPinNote(name, state.SanitizeSingleLine(req.RollbackRec.OldVer)))
	} else if res.SnoozedCask {
		pump.PushLine(fmt.Sprintf("Snoozed %s %s so future runs skip the broken version.", name, state.SanitizeSingleLine(req.RollbackRec.NewVer)))
	}
	if err := base.store.MarkRolledBack(req.RollbackRec); err != nil {
		pump.PushLine("History still lists the update: " + state.SanitizeSingleLine(err.Error()))
	}
	note := fmt.Sprintf("Rolled back %s to %s", name, state.SanitizeSingleLine(req.RollbackRec.OldVer))
	_ = automate.RecordRollbackPending(base.store, nil, note, time.Now())
	out.Summary = fmt.Sprintf("Restored %s to %s", name, state.SanitizeSingleLine(req.RollbackRec.OldVer))
	return out, ui.PhaseDone
}

func targetTokens(targets []ui.CachedUpgradeTarget) []string {
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}
	return names
}

// partialSummary names what a partly successful batch could not do.
func partialSummary(verb string, done int, failed []string) string {
	names := failed
	more := ""
	if len(names) > 3 {
		more = fmt.Sprintf(", +%d more (see the log)", len(names)-3)
		names = names[:3]
	}
	return fmt.Sprintf("%s %d, %d failed: %s%s", verb, done, len(failed), strings.Join(names, ", "), more)
}

// stoppedBatchSummary says what a stopped batch apply left behind.
func stoppedBatchSummary(bc *ui.BatchCachedExecResult) string {
	list := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("Stopped. Upgraded: %s. State unknown: %s. Not started: %s.",
		list(targetTokens(bc.Upgraded)), list(bc.Unknown), list(bc.NotStarted))
}
