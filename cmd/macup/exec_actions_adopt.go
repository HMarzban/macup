package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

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

func isPreInstallBrewTag(tag string) bool {
	switch tag {
	case "disabled", "http 403", "github-403", "sha256!", "ghcr-timeout", "net":
		return true
	default:
		return false
	}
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
