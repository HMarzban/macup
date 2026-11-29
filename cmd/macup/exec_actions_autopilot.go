package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

// wireAutopilotReportActions attaches all Smart Rules, Autopilot Control Plane,
// Rollback Inspector, Batch Cached Flush, and Migration callbacks to ReportActions.
func wireAutopilotReportActions(actions *ui.ReportActions, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, sudoMgr *runner.SudoManager) {
	if actions == nil {
		return
	}
	// Preload a fast Autopilot snapshot for the Overview Autopilot Pulse Strip (capped at 450ms).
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
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
			appName: appName, cask: pkg, pkgKind: k, res: res,
		}
		return cmd, res
	}

	actions.BuildBatchCachedExec = func(targets []ui.CachedUpgradeTarget) (tea.ExecCommand, *ui.BatchCachedExecResult) {
		res := &ui.BatchCachedExecResult{}
		cmd := &batchCachedExecCmd{
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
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
			cfg: cfg, store: store, brew: brew, sudoMgr: sudoMgr,
			oldPkg: oldPkg, replacement: replacement, pkgKind: k, res: res,
		}
		return cmd, res
	}

	actions.PinItem = func(kind, name string) (string, error) {
		k := strings.ToLower(strings.TrimSpace(kind))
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
		case "app":
			if err := config.ToggleIgnoreApp(cfg.ConfigPath, name, true); err != nil {
				return "", err
			}
			return fmt.Sprintf("Ignored app %s in ignore_apps (%s)", name, state.ShortPath(cfg.ConfigPath)), nil
		default:
			if err := config.ToggleIgnoreCask(cfg.ConfigPath, name, true); err != nil {
				return "", err
			}
			return fmt.Sprintf("Pinned cask %s in ignore_casks (unpin anytime: macup unpin %s)", name, name), nil
		}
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

	actions.SaveRules = func(rs *state.RuleSet) error {
		if store == nil {
			return errors.New("state store unavailable")
		}
		if err := store.SaveRules(rs); err != nil {
			return err
		}
		// Immediately sync pending.json SnoozedCount so `macup status` and `--prompt` stay exact!
		if p, _ := store.LoadPending(); p != nil && !p.CheckedAt.IsZero() {
			_, snoozedN := automate.FilterUnsnoozedActionable(p, rs, time.Now())
			if p.SnoozedCount != snoozedN {
				p.SnoozedCount = snoozedN
				_ = store.SavePending(p)
			}
		}
		return nil
	}

	actions.LoadAutopilot = func() ui.AutopilotSnapshot {
		lctx, lcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer lcancel()
		return buildAutopilotSnapshot(lctx, cfg, store, execRunner)
	}

	actions.Autopilot = buildAutopilotActions(context.Background(), cfg, store, execRunner, brew, sudoMgr)

	actions.LoadRollbacks = func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
		if store == nil {
			return nil, nil
		}
		recs := store.ListRollbacks()
		var quars []state.QuarantineEntry
		if ds, _ := store.LoadDaemonState(); ds != nil {
			for _, q := range ds.Quarantine {
				if q.Quarantined {
					quars = append(quars, q)
				}
			}
			sort.Slice(quars, func(i, j int) bool { return quars[i].Key < quars[j].Key })
		}
		return recs, quars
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
		ds, _ := store.LoadDaemonState()
		if ds == nil {
			return nil
		}
		ds.ClearQuarantine(key)
		return store.SaveDaemonState(ds)
	}
}

type batchCachedExecCmd struct {
	execStreams
	cfg     *config.Config
	store   *state.Store
	brew    *providers.BrewEnv
	sudoMgr *runner.SudoManager
	targets []ui.CachedUpgradeTarget
	res     *ui.BatchCachedExecResult
}

func (b *batchCachedExecCmd) Run() error {
	out := b.outWriter()
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	_, _ = fmt.Fprintf(out, "\n==> Applying %d pre-fetched cached updates…\n\n", len(b.targets))
	env := primeAndBuildBrewEnv(b.cfg, nil, b.sudoMgr, out)
	keepKegs := b.cfg != nil && b.cfg.Schedule.RollbackRetentionDays > 0
	if keepKegs {
		env = append(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}
	runningApps := detectOpenAppSet()

	for _, t := range b.targets {
		if !providers.IsValidBrewToken(t.Name) {
			b.res.Failed = append(b.res.Failed, t.Name)
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(t.Kind))
		if kind == "formula" {
			var intent *state.RollbackRecord
			if keepKegs && b.store != nil {
				intent, _ = automate.CaptureFormulaIntent(b.store, b.brew.Prefix, t.Name, "", b.cfg.Schedule.RollbackRetentionDays, time.Now())
			}
			_, _ = fmt.Fprintf(out, "==> Upgrading formula %s\n", t.Name)
			cmd := exec.Command(b.brew.Bin, "upgrade", "--formula", "--", t.Name)
			cmd.Stdin = b.stdin
			cmd.Stdout = out
			cmd.Stderr = out
			cmd.Env = env
			if err := cmd.Run(); err != nil {
				b.res.Failed = append(b.res.Failed, t.Name)
				_, _ = fmt.Fprintf(out, "✘ %s failed: %v\n\n", t.Name, err)
			} else {
				if intent != nil {
					intent.NewVer = automate.DetectCurrentFormulaVersion(b.brew.Prefix, t.Name)
					_ = automate.MarkRollbackActive(b.store, intent)
				}
				b.res.Upgraded = append(b.res.Upgraded, t.Name)
				_, _ = fmt.Fprintf(out, "✔ %s upgraded\n\n", t.Name)
			}
			continue
		}

		// Cask: cleanly quit if running, upgrade, and reopen.
		reopen := false
		if t.AppName != "" && isCaskAppRunning(t.Name, t.AppName, runningApps) {
			_, _ = fmt.Fprintf(out, "==> Quitting %s cleanly…\n", t.AppName)
			quitAppGracefully(t.AppName)
			time.Sleep(1500 * time.Millisecond)
			reopen = true
		}
		_, _ = fmt.Fprintf(out, "==> Upgrading cached cask %s\n", t.Name)
		cmd := exec.Command(b.brew.Bin, "upgrade", "--cask", "--greedy", "--", t.Name)
		cmd.Stdin = b.stdin
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.Env = env
		if err := cmd.Run(); err != nil {
			b.res.Failed = append(b.res.Failed, t.Name)
			_, _ = fmt.Fprintf(out, "✘ %s failed: %v\n\n", t.Name, err)
		} else {
			b.res.Upgraded = append(b.res.Upgraded, t.Name)
			_, _ = fmt.Fprintf(out, "✔ %s upgraded\n\n", t.Name)
			if reopen {
				reopenAppDetached(t.AppName)
			}
		}
	}

	if len(b.res.Upgraded) > 0 && b.store != nil {
		_ = b.store.InvalidatePlan()
	}
	if len(b.res.Failed) > 0 {
		b.waitEnter(out, fmt.Sprintf("Finished (%d applied, %d failed). Press Enter to return to macup…", len(b.res.Upgraded), len(b.res.Failed)))
	}
	return nil
}

type migrateExecCmd struct {
	execStreams
	cfg         *config.Config
	store       *state.Store
	brew        *providers.BrewEnv
	sudoMgr     *runner.SudoManager
	oldPkg      string
	replacement string
	pkgKind     string
	res         *ui.MigrateExecResult
}

func (m *migrateExecCmd) Run() error {
	out := m.outWriter()
	if m.brew == nil {
		m.res.Err = errors.New("Homebrew not found")
		return m.res.Err
	}
	if !providers.IsValidBrewToken(m.replacement) || !providers.IsValidBrewToken(m.oldPkg) {
		m.res.Err = fmt.Errorf("invalid migration package token (%q -> %q)", m.oldPkg, m.replacement)
		return m.res.Err
	}
	env := primeAndBuildBrewEnv(m.cfg, nil, m.sudoMgr, out)
	installArgs := []string{"install", "--", m.replacement}
	uninstallArgs := []string{"uninstall", "--", m.oldPkg}
	if m.pkgKind == "cask" {
		installArgs = []string{"install", "--cask", "--", m.replacement}
		uninstallArgs = []string{"uninstall", "--cask", "--", m.oldPkg}
	}

	// Safety invariant: ALWAYS install the replacement first before uninstalling the deprecated package!
	_, _ = fmt.Fprintf(out, "\n==> Step 1/2: Installing replacement: brew %s\n\n", strings.Join(installArgs, " "))
	icmd := exec.Command(m.brew.Bin, installArgs...)
	icmd.Stdin = m.stdin
	icmd.Stdout = out
	icmd.Stderr = out
	icmd.Env = env
	if err := icmd.Run(); err != nil {
		m.res.Err = fmt.Errorf("install replacement %s failed (deprecated %s untouched): %w", m.replacement, m.oldPkg, err)
		m.waitEnter(out, fmt.Sprintf("\n✘ %v\nPress Enter to return to macup report…", m.res.Err))
		return nil
	}

	_, _ = fmt.Fprintf(out, "\n==> Step 2/2: Removing deprecated package: brew %s\n\n", strings.Join(uninstallArgs, " "))
	ucmd := exec.Command(m.brew.Bin, uninstallArgs...)
	ucmd.Stdin = m.stdin
	ucmd.Stdout = out
	ucmd.Stderr = out
	ucmd.Env = env
	if err := ucmd.Run(); err != nil {
		m.res.Err = fmt.Errorf("replacement %s installed, but uninstall %s failed: %w", m.replacement, m.oldPkg, err)
		m.waitEnter(out, fmt.Sprintf("\n! %v\nPress Enter to return to macup report…", m.res.Err))
		return nil
	}

	if m.store != nil {
		_ = m.store.InvalidatePlan()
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
	out := rb.outWriter()
	if rb.rec == nil || rb.store == nil {
		rb.res.Err = errors.New("invalid rollback record")
		return rb.res.Err
	}
	if rb.brew == nil {
		rb.res.Err = errors.New("Homebrew not found")
		return rb.res.Err
	}
	_, _ = fmt.Fprintf(out, "\n==> Restoring %s %s (%s -> %s) offline…\n\n", rb.rec.Kind, rb.rec.Name, rb.rec.NewVer, rb.rec.OldVer)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var err error
	if rb.rec.Kind == "cask" {
		err = automate.RollbackCask(ctx, rb.execRunner, rb.store, rb.brew.Prefix, "/Applications", rb.rec, false)
	} else {
		err = automate.RollbackFormula(ctx, rb.execRunner, rb.store, rb.brew.Prefix, rb.brew.Bin, rb.rec, true)
	}
	if err != nil {
		rb.res.Err = err
		rb.waitEnter(out, fmt.Sprintf("\n✘ Rollback failed: %v\nPress Enter to return to macup report…", err))
		return nil
	}
	_, _ = fmt.Fprintf(out, "✔ Restored %s to %s\n", rb.rec.Name, rb.rec.OldVer)
	if rb.rec.Kind == "formula" {
		_, _ = fmt.Fprintf(out, "  Pinned %s in Homebrew so future upgrades skip the broken version.\n", rb.rec.Name)
	}
	// Pause briefly so the user sees the confirmation, or return cleanly if non-interactive.
	if _, statErr := os.Stdout.Stat(); statErr == nil {
		time.Sleep(600 * time.Millisecond)
	}
	return nil
}
