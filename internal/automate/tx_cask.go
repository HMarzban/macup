package automate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// CaskUpgradeReq configures TxManager.UpgradeCask across interactive, daemon, and TUI flows.
type CaskUpgradeReq struct {
	Token                     string
	AppName                   string
	AppDir                    string
	OldVer                    string
	NewVer                    string
	Greedy                    bool
	GreedyFlag                string
	RequireCoWBackup          bool
	SkipCoWBackup             bool
	CheckOnDiskVersion        bool
	CheckRunningBeforeUpgrade bool
	QuitRunning               bool
	ReopenOnSuccess           bool
	EvictStaged               bool
	SkipQuarantineCheck       bool
	IsNetworkAborted          func() bool
	ExtraEnv                  []string
	BrewExec                  BrewExecFunc
	Out                       io.Writer
	OnWarning                 func(msg string)
}

// CaskUpgradeResult captures the verified result of TxManager.UpgradeCask.
type CaskUpgradeResult struct {
	Upgraded       bool
	RolledBack     bool
	SkippedOnDisk  bool
	Deferred       bool
	TeamIDMismatch bool
	RollbackNote   string
	ErrorTriage    BrewErrorTriage
	Err            error
}

// AdoptReq configures TxManager.AdoptCask for both CLI and interactive TUI adoption.
type AdoptReq struct {
	Token                     string
	AppName                   string
	AppPath                   string
	Force                     bool
	QuitOpen                  bool
	SmartVersionMismatchRetry bool
	RunningApps               *RunningSet // optional pre-captured set; detected live if nil
	ExtraEnv                  []string
	BrewExec                  BrewExecFunc
	Out                       io.Writer
	OnWarning                 func(msg string)
}

// AdoptResult captures the structured outcome of TxManager.AdoptCask.
type AdoptResult struct {
	Status          string // "adopted" | "skipped_open" | "disabled" | "failed"
	UsedForce       bool
	VersionMismatch bool
	ManualClose     bool
	RolledBack      bool
	Reason          string
	Warnings        []string
	ErrorTriage     BrewErrorTriage
}

// MigrateReq configures TxManager.Migrate for deprecated formula and cask replacements.
type MigrateReq struct {
	OldPkg      string
	Replacement string
	Kind        string // "formula" | "cask"
	OldAppName  string
	NewAppName  string
	ExtraEnv    []string
	BrewExec    BrewExecFunc
	Out         io.Writer
}

// MigrateResult captures the outcome of TxManager.Migrate.
type MigrateResult struct {
	Migrated   bool
	RolledBack bool
	Err        error
}

// UpgradeCask executes a single transactional Homebrew cask upgrade with pre-flight
// BundleID/version/running guards, APFS CoW backup, Ctrl+C-safe verification, and
// WithoutCancel 3-minute automatic rollback.
func (tm *TxManager) UpgradeCask(ctx context.Context, req CaskUpgradeReq) CaskUpgradeResult {
	var out CaskUpgradeResult
	if ctx == nil {
		ctx = context.Background()
	}
	w := req.Out
	if w == nil {
		w = io.Discard
	}
	short := BrewShortToken(req.Token)
	if !isSafePathComponent(short) {
		if req.EvictStaged {
			tm.evictStaged(req.Token, short)
		}
		out.Err = fmt.Errorf("invalid cask token %q", req.Token)
		return out
	}

	var meta CaskMeta
	var hasMeta bool
	if tm.LookupCask != nil {
		meta, hasMeta = tm.LookupCask(short)
	}

	resolvedAppName := TrimAppSuffix(req.AppName)
	if resolvedAppName == "" && hasMeta {
		if meta.AppName != "" {
			resolvedAppName = TrimAppSuffix(meta.AppName)
		} else if len(meta.AppNames) > 0 {
			resolvedAppName = TrimAppSuffix(meta.AppNames[0])
		}
	}

	appDir := req.AppDir
	var appPath string
	if resolvedAppName != "" {
		appBundle := resolvedAppName + ".app"
		if !isSafePathComponent(appBundle) {
			if req.EvictStaged {
				tm.evictStaged(req.Token, short)
			}
			out.Err = fmt.Errorf("invalid cask app name %q", req.AppName)
			return out
		}
		if appDir != "" {
			appPath = filepath.Join(appDir, appBundle)
		} else if tm.BrewPrefix != "" {
			appDir, appPath = ResolveInstalledCaskPath(tm.BrewPrefix, short, appBundle, "")
		}
		if appPath == "" {
			if resolved, ok := tm.appSys().ResolveBundle(tm.BrewPrefix, short, appBundle, "", ""); ok {
				appPath = resolved
				appDir = filepath.Dir(resolved)
			}
		}
	}

	oldVer, newVer := req.OldVer, req.NewVer
	if newVer == "" && hasMeta && meta.Version != "" {
		newVer = strings.TrimSpace(meta.Version)
	}
	if oldVer == "" && appPath != "" {
		if dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
			oldVer = strings.TrimSpace(plist.String(dict, "CFBundleShortVersionString"))
			if oldVer == "" {
				oldVer = strings.TrimSpace(plist.String(dict, "CFBundleVersion"))
			}
		}
	}
	if tm.Store != nil && (oldVer == "" || newVer == "") {
		if ds, derr := tm.Store.LoadDaemonState(); derr == nil && ds != nil {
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

	if !req.SkipQuarantineCheck && tm.DaemonState != nil && tm.DaemonState.IsQuarantined(state.RuleKey("cask", req.Token), newVer) {
		if req.EvictStaged {
			tm.evictStaged(req.Token, short)
		}
		out.Err = fmt.Errorf("cask %s %s is quarantined", req.Token, newVer)
		return out
	}

	if tm.ValidateCask != nil && appPath != "" {
		if idErr := tm.ValidateCask(req.Token, appPath); idErr != nil {
			if req.EvictStaged {
				tm.evictStaged(req.Token, short)
			}
			out.Err = idErr
			return out
		}
	}

	// Mandatory CoW preflight BEFORE quarantine/version/ps subprocesses for RequireCoWBackup callers.
	if req.RequireCoWBackup {
		if tm.Store == nil {
			out.Err = fmt.Errorf("state store is required")
			return out
		}
		var cowOK bool
		var cowReason string
		tm.withTempHooks(func() {
			cowOK, cowReason = IsCaskSafeForCoWBackup(appPath, tm.Store.RollbacksDir())
		})
		if !cowOK {
			if req.EvictStaged {
				tm.evictStaged(req.Token, short)
			}
			out.Err = fmt.Errorf("cask %s %w: %s", req.Token, ErrCoWUnavailable, cowReason)
			return out
		}
		if appDir != "" && !isPathInsideDir(appPath, appDir) {
			if req.EvictStaged {
				tm.evictStaged(req.Token, short)
			}
			out.Err = fmt.Errorf("staged app path %q escapes %q", filepath.Base(appPath), appDir)
			return out
		}
	}

	// Prevent silently downgrading self-updating apps when on-disk Info.plist is already >= targetVer.
	if req.CheckOnDiskVersion && appPath != "" && newVer != "" {
		if dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
			onDiskShort := plist.String(dict, "CFBundleShortVersionString")
			onDiskBuild := plist.String(dict, "CFBundleVersion")
			if state.IsOnDiskAtOrNewer(onDiskShort, onDiskBuild, newVer) {
				if req.EvictStaged {
					tm.evictStaged(req.Token, short)
				}
				onDisk := strings.TrimSpace(onDiskShort)
				if onDisk == "" {
					onDisk = strings.TrimSpace(onDiskBuild)
				}
				out.SkippedOnDisk = true
				out.Err = fmt.Errorf("cask %s already at %s on disk (>= %s); skipping to avoid downgrade", req.Token, onDisk, newVer)
				return out
			}
		}
	}

	// Running-app handling: daemon re-checks and defers; TUI quits and verifies.
	didQuit, exited := false, true
	safeApp := runner.CleanActivityLine(resolvedAppName)
	if req.CheckRunningBeforeUpgrade && resolvedAppName != "" && tm.Runner != nil {
		ps := tm.Runner.Run(ctx, runner.CmdSpec{Name: "/bin/ps", Args: []string{"-axo", "comm="}, Timeout: 3 * time.Second})
		if ps.ExitCode == 0 && ParseRunningApps(ps.Output).IsRunning(resolvedAppName+".app") {
			if tm.DaemonState != nil {
				tm.mu.Lock()
				if cur, ok := tm.DaemonState.StagedCasks[short]; ok {
					cur.ClosedSince = time.Time{}
					tm.DaemonState.StagedCasks[short] = cur
				}
				tm.mu.Unlock()
			}
			out.Deferred = true
			out.Err = fmt.Errorf("cask %s reopened before apply — deferred", req.Token)
			return out
		}
	} else if req.QuitRunning && safeApp != "" {
		var quitReason string
		didQuit, exited, quitReason = tm.appSys().QuitAndVerify(ctx, resolvedAppName, appPath, w)
		if !exited {
			if quitReason == "" {
				quitReason = "still running after quit request — close it manually and retry"
			}
			out.Deferred = true
			out.Err = fmt.Errorf("%s: %s", safeApp, quitReason)
			return out
		}
	}

	// Capture pre-upgrade signature and APFS CoW backup.
	var rbRec *state.RollbackRecord
	var beforeSig AppSigInfo
	wantCoW := !req.SkipCoWBackup && tm.Store != nil && tm.Runner != nil && appPath != "" &&
		(!hasMeta || (!meta.NeedsSudo && meta.PureAppSafe) || req.RequireCoWBackup)
	if wantCoW {
		canBackup := req.RequireCoWBackup
		if !canBackup {
			tm.withTempHooks(func() {
				canBackup, _ = IsCaskSafeForCoWBackup(appPath, tm.Store.RollbacksDir())
			})
		}
		if canBackup {
			beforeSig = InspectAppSignature(ctx, tm.Runner, appPath)
			var berr error
			tm.withTempHooks(func() {
				rbRec, berr = BackupCaskCoW(ctx, tm.Runner, tm.Store, tm.BrewPrefix, short, appPath, oldVer, newVer, tm.retentionDays(), tm.now())
			})
			if berr != nil {
				// RequireCoWBackup=false warns & proceeds ONLY on structural ErrCoWUnavailable;
				// ENOSPC / I/O / permission errors ALWAYS abort before mutating the app!
				if !req.RequireCoWBackup && errors.Is(berr, ErrCoWUnavailable) {
					if req.OnWarning != nil {
						req.OnWarning(fmt.Sprintf("pre-upgrade cask backup warning for %s: %v", req.Token, berr))
					}
					rbRec = nil
				} else {
					if req.EvictStaged {
						tm.evictStaged(req.Token, short)
					}
					if !errors.Is(berr, ErrCoWUnavailable) {
						tm.recordStrike(state.RuleKey("cask", req.Token), newVer, berr.Error(), false)
					}
					out.Err = berr
					return out
				}
			}
			if rbRec != nil {
				// Persist pre-upgrade signing identity BEFORE running brew!
				rbRec.TeamIDBefore = beforeSig.TeamID
				rbRec.BundleIDBefore = beforeSig.BundleID
				_ = tm.Store.SaveRollback(rbRec)
			}
		}
	}

	// Build brew upgrade --cask command honoring GreedyCasks.
	args := []string{"upgrade", "--cask"}
	gf := req.GreedyFlag
	if gf == "" && (req.Greedy || req.RequireCoWBackup || req.QuitRunning) {
		gf = tm.greedyFlag("")
	}
	if gf != "" {
		args = append(args, gf)
	}
	args = append(args, "--", req.Token)

	env := append([]string(nil), req.ExtraEnv...)
	if tm.RetentionDays > 0 || req.RequireCoWBackup {
		env = appendEnvIfMissing(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	output, exitCode, timedOut := tm.execBrew(ctx, req.BrewExec, args, env)
	upgradeOK := exitCode == 0

	// P0-2 Ctrl+C safety: never run codesign/VerifyCaskWithIdentity on a canceled context (0 strikes).
	// If the bundle was corrupted mid-upgrade before Ctrl+C, restore cleanly with WithoutCancel.
	if ctx.Err() != nil {
		if rbRec != nil {
			if !IsAppBundleIntact(appPath) {
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
				tm.rbMu.Lock()
				_ = RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, appDir, rbRec, true)
				tm.rbMu.Unlock()
				rbCancel()
				out.RolledBack = true
				out.RollbackNote = "interrupted mid-upgrade — restored previous bundle via APFS CoW"
			} else if !upgradeOK {
				tm.cleanupRollbackRecord(rbRec)
			}
		}
		out.Err = ctx.Err()
		return out
	}

	// Post-upgrade verification & automatic rollback when a CoW backup was captured.
	if rbRec != nil {
		checkSig := beforeSig
		if tm.TrustTeamID {
			checkSig.TeamID = ""
		}
		v := VerifyCaskWithIdentity(ctx, tm.Runner, appPath, checkSig)
		if ctx.Err() != nil {
			out.Err = ctx.Err()
			return out
		}
		if v.HardFailure {
			rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
			tm.rbMu.Lock()
			rbErr := RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, appDir, rbRec, true)
			tm.rbMu.Unlock()
			rbCancel()
			rbRec.TeamIDAfter = v.AfterSig.TeamID
			rbRec.BundleIDAfter = v.AfterSig.BundleID
			if rbErr != nil {
				rbRec.Status = "failed"
				rbRec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
			} else {
				rbRec.Error = v.FailureReason
			}
			_ = tm.Store.SaveRollback(rbRec)
			tm.recordStrike(state.RuleKey("cask", req.Token), newVer, v.FailureReason, true)
			if req.EvictStaged {
				tm.evictStaged(req.Token, short)
			}
			out.TeamIDMismatch = v.TeamIDMismatch
			if rbErr != nil {
				out.RollbackNote = fmt.Sprintf("%s (APFS CoW rollback failed: %v — manual restore required)", v.FailureReason, rbErr)
				out.Err = errors.New(out.RollbackNote)
				return out
			}
			tm.recordRolledBack(req.Token)
			out.RolledBack = true
			if upgradeOK && v.TeamIDMismatch {
				out.RollbackNote = fmt.Sprintf("%s — rolled back to %s via APFS CoW; quarantined %s", v.FailureReason, oldVer, newVer)
			} else {
				out.RollbackNote = v.FailureReason + " — rolled back via APFS CoW"
			}
			out.Err = errors.New(out.RollbackNote)
			return out
		}
	}

	if !upgradeOK {
		tm.cleanupRollbackRecord(rbRec)
		tri := ClassifyBrewError(req.Token, "cask", output, exitCode)
		out.ErrorTriage = tri
		if !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
			qEntry := tm.recordStrike(state.RuleKey("cask", req.Token), newVer, firstLineShort(output), false)
			if req.EvictStaged && qEntry.Quarantined {
				tm.evictStaged(req.Token, short)
			}
		}
		if didQuit && exited && IsPreInstallBrewTag(tri.Tag) {
			if _, ok := tm.appSys().ResolveBundle("", "", resolvedAppName, appPath, ""); ok {
				_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", safeApp)
				tm.appSys().ReopenDetached(resolvedAppName, appPath)
			}
		}
		if tri.Tag != "" && strings.TrimSpace(tri.Summary) != "" {
			out.Err = errors.New(tri.Summary)
		} else {
			out.Err = fmt.Errorf("cask %s upgrade failed: %s", req.Token, FirstErrorLine(output, exitCode))
		}
		return out
	}

	if rbRec != nil {
		_ = MarkRollbackActive(tm.Store, rbRec)
	}
	postPath := appPath
	if resolvedAppName != "" && tm.BrewPrefix != "" {
		if _, resolved := ResolveInstalledCaskPath(tm.BrewPrefix, short, resolvedAppName+".app", ""); resolved != "" {
			postPath = resolved
		}
	}
	if tm.Runner != nil && postPath != "" {
		RefreshLaunchServices(ctx, tm.Runner, postPath)
	}
	if req.EvictStaged {
		tm.evictStaged(req.Token, short)
	}
	tm.clearQuarantine(state.RuleKey("cask", req.Token))
	if tm.Store != nil {
		_ = tm.Store.InvalidatePlan()
	}
	if didQuit && exited && req.ReopenOnSuccess && safeApp != "" && postPath != "" {
		_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", safeApp)
		tm.appSys().ReopenDetached(resolvedAppName, postPath)
	}
	out.Upgraded = true
	return out
}

// AdoptCask adopts an unmanaged .app bundle into Homebrew Cask (shared by CLI and TUI).
// Takes a best-effort APFS CoW backup before any --force replace and runs signature/Gatekeeper
// verification with automatic rollback on hard failures for BOTH CLI and TUI.
func (tm *TxManager) AdoptCask(ctx context.Context, req AdoptReq) AdoptResult {
	if ctx == nil {
		ctx = context.Background()
	}
	w := req.Out
	if w == nil {
		w = io.Discard
	}
	appSys := tm.appSys()
	displayName := runner.CleanActivityLine(strings.TrimSpace(req.AppName))
	if displayName == "" {
		displayName = runner.CleanActivityLine(req.Token)
	}

	short := BrewShortToken(req.Token)
	if !isSafePathComponent(short) {
		reason := fmt.Sprintf("invalid cask token %q", req.Token)
		return AdoptResult{Status: "failed", Reason: reason}
	}

	resolvedPath, appDirFlag := appSys.ResolveAdoptAppDir(req.AppName, req.AppPath)
	if tm.ValidateAdopt != nil {
		if idErr := tm.ValidateAdopt(req.Token, resolvedPath); idErr != nil {
			return AdoptResult{Status: "failed", Reason: runner.CleanActivityLine(idErr.Error())}
		}
	}

	var running RunningSet
	if req.RunningApps != nil {
		running = *req.RunningApps
	} else {
		running = appSys.DetectRunningApps(ctx)
	}
	open := running.IsCaskRunning(req.Token, req.AppName, req.AppPath)
	wantForce := req.Force

	didQuit, exited := false, true
	ensureQuit := func(noQuitReason string) (AdoptResult, bool) {
		if !req.QuitOpen {
			return AdoptResult{Status: "skipped_open", Reason: noQuitReason}, false
		}
		var quitReason string
		didQuit, exited, quitReason = appSys.QuitAndVerify(ctx, req.AppName, req.AppPath, w)
		if !exited {
			if quitReason == "" {
				quitReason = "still running after quit request — close it manually and retry"
			}
			return AdoptResult{Status: "skipped_open", Reason: quitReason, ManualClose: true}, false
		}
		return AdoptResult{}, true
	}

	if open && wantForce {
		if res, ok := ensureQuit("app is open — quit first or approve with quit+update"); !ok {
			return res
		}
	}

	reopenIfIntact := func() {
		postPath, _ := appSys.ResolveBundle("", "", req.AppName, resolvedPath, "")
		if postPath == "" {
			postPath, _ = appSys.ResolveBundle("", "", req.AppName, req.AppPath, "")
		}
		if didQuit && exited && postPath != "" {
			_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", displayName)
			appSys.ReopenDetached(req.AppName, postPath)
		}
	}

	// Best-effort APFS CoW backup + pre-replace signature capture before any --force replace.
	var (
		beforeSig  AppSigInfo
		sigReady   bool
		rbRec      *state.RollbackRecord
		appDir     string
		backupDone bool
	)
	prepareForceSafety := func() error {
		if !sigReady && tm.Runner != nil && resolvedPath != "" {
			beforeSig = InspectAppSignature(ctx, tm.Runner, resolvedPath)
			sigReady = true
		}
		if backupDone || tm.Store == nil || tm.Runner == nil || resolvedPath == "" {
			return nil
		}
		backupDone = true
		appDir = filepath.Dir(resolvedPath)
		var cowOK bool
		tm.withTempHooks(func() {
			cowOK, _ = IsCaskSafeForCoWBackup(resolvedPath, tm.Store.RollbacksDir())
		})
		if !cowOK {
			return nil
		}
		var berr error
		tm.withTempHooks(func() {
			rbRec, berr = BackupCaskCoW(ctx, tm.Runner, tm.Store, tm.BrewPrefix, short, resolvedPath, "", "", tm.retentionDays(), tm.now())
		})
		if berr != nil {
			if errors.Is(berr, ErrCoWUnavailable) {
				if req.OnWarning != nil {
					req.OnWarning(fmt.Sprintf("pre-adopt CoW backup unavailable for %s: %v", req.Token, berr))
				}
				return nil
			}
			return fmt.Errorf("pre-adopt APFS backup for %s failed: %w", displayName, berr)
		}
		if rbRec != nil {
			rbRec.TeamIDBefore = beforeSig.TeamID
			rbRec.BundleIDBefore = beforeSig.BundleID
			_ = tm.Store.SaveRollback(rbRec)
		}
		return nil
	}

	env := append([]string(nil), req.ExtraEnv...)
	if tm.RetentionDays > 0 {
		env = appendEnvIfMissing(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	runBrewInstall := func(flag string) (string, int, bool) {
		args := []string{"install", "--cask"}
		if appDirFlag != "" {
			args = append(args, appDirFlag)
		}
		args = append(args, flag, "--", req.Token)
		return tm.execBrew(ctx, req.BrewExec, args, env)
	}

	flag := "--adopt"
	usedForce := false
	if wantForce {
		flag = "--force"
		usedForce = true
		if berr := prepareForceSafety(); berr != nil {
			reopenIfIntact()
			return AdoptResult{Status: "failed", UsedForce: true, Reason: runner.CleanActivityLine(berr.Error())}
		}
	}

	output, exitCode, _ := runBrewInstall(flag)
	var versionMismatch bool

	if exitCode != 0 && flag == "--adopt" && req.SmartVersionMismatchRetry &&
		!IsBrewDisabledError(output) && strings.Contains(output, "bundle short version") {
		versionMismatch = true
		if !open {
			liveOpen := appSys.DetectRunningApps(ctx)
			open = liveOpen.IsCaskRunning(req.Token, req.AppName, resolvedPath)
		}
		if open {
			if res, ok := ensureQuit("older version installed while open — quit & update to adopt"); !ok {
				res.VersionMismatch = true
				return res
			}
		}
		usedForce = true
		if berr := prepareForceSafety(); berr != nil {
			reopenIfIntact()
			return AdoptResult{Status: "failed", UsedForce: true, VersionMismatch: true, Reason: runner.CleanActivityLine(berr.Error())}
		}
		_, _ = fmt.Fprintf(w, "↻ Version mismatch detected on %s — upgrading to latest via --force…\n", displayName)
		output, exitCode, _ = runBrewInstall("--force")
	}

	if exitCode != 0 {
		tri := ClassifyBrewError(req.Token, "cask", runner.RedactSecrets(output), exitCode)
		rolledBack := false
		if rbRec != nil {
			if !IsAppBundleIntact(resolvedPath) {
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
				tm.rbMu.Lock()
				rbErr := RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, appDir, rbRec, true)
				tm.rbMu.Unlock()
				rbCancel()
				if rbErr == nil {
					rolledBack = true
				}
			} else {
				tm.cleanupRollbackRecord(rbRec)
			}
		}
		if IsPreInstallBrewTag(tri.Tag) || rolledBack {
			reopenIfIntact()
		}
		reason := tri.Summary
		if tri.Tag == "" {
			reason = FirstErrorLine(output, exitCode)
		}
		status := "failed"
		if tri.Tag == "disabled" {
			status = "disabled"
		}
		return AdoptResult{
			Status:          status,
			UsedForce:       usedForce,
			VersionMismatch: versionMismatch,
			RolledBack:      rolledBack,
			Reason:          runner.CleanActivityLine(reason),
			ErrorTriage:     tri,
		}
	}

	postPath, _ := appSys.ResolveBundle("", "", req.AppName, resolvedPath, "")
	if postPath == "" {
		postPath, _ = appSys.ResolveBundle("", "", req.AppName, req.AppPath, "")
	}
	var warnings []string
	if usedForce && postPath != "" && tm.Runner != nil && ctx.Err() == nil {
		vctx, vcancel := context.WithTimeout(ctx, 35*time.Second)
		RefreshLaunchServices(vctx, tm.Runner, postPath)
		v := VerifyCaskWithIdentity(vctx, tm.Runner, postPath, beforeSig)
		vcancel()
		if v.HardFailure {
			rolledBack := false
			if rbRec != nil {
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
				tm.rbMu.Lock()
				rbErr := RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, appDir, rbRec, true)
				tm.rbMu.Unlock()
				rbCancel()
				if rbErr == nil {
					rolledBack = true
				}
			}
			reason := runner.CleanActivityLine(v.FailureReason)
			if rolledBack {
				reason += " — restored previous app via APFS CoW"
			}
			return AdoptResult{
				Status:          "failed",
				UsedForce:       true,
				VersionMismatch: versionMismatch,
				RolledBack:      rolledBack,
				Reason:          reason,
			}
		}
		warnings = append(warnings, v.Warnings...)
	}

	if rbRec != nil {
		_ = MarkRollbackActive(tm.Store, rbRec)
	}
	if tm.Store != nil {
		_ = tm.Store.InvalidatePlan()
	}
	if didQuit && exited && postPath != "" {
		_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", displayName)
		appSys.ReopenDetached(req.AppName, postPath)
	}
	return AdoptResult{
		Status:          "adopted",
		UsedForce:       usedForce,
		VersionMismatch: versionMismatch,
		Warnings:        warnings,
	}
}

// Migrate atomically migrates a deprecated formula or cask to its replacement.
// Same-.app cask migrations back up via APFS CoW and restore via WithoutCancel (3m)
// whenever uninstall partially corrupts or removes the bundle OR replacement install fails.
func (tm *TxManager) Migrate(ctx context.Context, req MigrateReq) MigrateResult {
	var res MigrateResult
	if ctx == nil {
		ctx = context.Background()
	}
	w := req.Out
	if w == nil {
		w = io.Discard
	}
	oldShort := BrewShortToken(req.OldPkg)
	newShort := BrewShortToken(req.Replacement)
	if !isSafePathComponent(oldShort) || !isSafePathComponent(newShort) {
		res.Err = fmt.Errorf("invalid migration package token (%q -> %q)", req.OldPkg, req.Replacement)
		return res
	}

	appSys := tm.appSys()
	installArgs := []string{"install", "--", req.Replacement}
	uninstallArgs := []string{"uninstall", "--", req.OldPkg}
	oldApp, newApp := req.OldAppName, req.NewAppName
	var oldAppDir, oldAppPath string
	sameApp := false

	if req.Kind == "cask" {
		if oldApp == "" && tm.LookupCask != nil {
			if m, ok := tm.LookupCask(oldShort); ok {
				oldApp = m.AppName
			}
		}
		if newApp == "" && tm.LookupCask != nil {
			if m, ok := tm.LookupCask(newShort); ok {
				newApp = m.AppName
			}
		}
		if oldApp != "" {
			if appSys.DetectRunningApps(ctx).IsRunning(oldApp) {
				res.Err = fmt.Errorf("%s is currently running — close it first, then retry migration", TrimAppSuffix(oldApp))
				return res
			}
			oldAppDir, oldAppPath = ResolveInstalledCaskPath(tm.BrewPrefix, oldShort, oldApp, "")
		}
		sameApp = oldApp != "" && newApp != "" && strings.EqualFold(oldApp, newApp)
		installArgs = []string{"install", "--cask"}
		if oldAppPath != "" {
			if _, stErr := os.Lstat(oldAppPath); stErr == nil {
				if _, appDirFlag := appSys.ResolveAdoptAppDir(TrimAppSuffix(oldApp), oldAppPath); appDirFlag != "" {
					installArgs = append(installArgs, appDirFlag)
				}
			}
		}
		installArgs = append(installArgs, "--", req.Replacement)
		uninstallArgs = []string{"uninstall", "--cask", "--", req.OldPkg}
	}

	env := append([]string(nil), req.ExtraEnv...)
	if tm.RetentionDays > 0 {
		env = appendEnvIfMissing(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	restoreCoW := func(rbRec *state.RollbackRecord) error {
		rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer rbCancel()
		tm.rbMu.Lock()
		defer tm.rbMu.Unlock()
		return RollbackCask(rbCtx, tm.Runner, tm.Store, tm.BrewPrefix, oldAppDir, rbRec, true)
	}

	if sameApp {
		var rbRec *state.RollbackRecord
		if tm.Store != nil && tm.Runner != nil && oldAppPath != "" {
			var cowOK bool
			tm.withTempHooks(func() {
				cowOK, _ = IsCaskSafeForCoWBackup(oldAppPath, tm.Store.RollbacksDir())
			})
			if cowOK {
				var berr error
				tm.withTempHooks(func() {
					rbRec, berr = BackupCaskCoW(ctx, tm.Runner, tm.Store, tm.BrewPrefix, oldShort, oldAppPath, "", "", tm.retentionDays(), tm.now())
				})
				if berr != nil {
					res.Err = fmt.Errorf("pre-migration APFS backup for %s failed (deprecated %s untouched): %v", oldApp, req.OldPkg, berr)
					return res
				}
			}
		}

		_, _ = fmt.Fprintf(w, "\n==> Step 1/2: Removing deprecated cask (shared %s): brew %s\n\n", oldApp, strings.Join(uninstallArgs, " "))
		outStr, exitCode, _ := tm.execBrew(ctx, req.BrewExec, uninstallArgs, env)
		if exitCode != 0 {
			tri := ClassifyBrewError(req.OldPkg, req.Kind, runner.RedactSecrets(outStr), exitCode)
			reason := tri.Summary
			if tri.Tag == "" {
				reason = FirstErrorLine(outStr, exitCode)
			}
			if rbRec != nil {
				// P0/P1 partial-uninstall safety: restore whenever oldAppPath is missing OR damaged.
				if !IsAppBundleIntact(oldAppPath) {
					if rbErr := restoreCoW(rbRec); rbErr == nil {
						res.RolledBack = true
						res.Err = fmt.Errorf("uninstall %s failed (%s); restored %s from APFS CoW backup", req.OldPkg, reason, oldApp)
					} else {
						res.Err = fmt.Errorf("uninstall %s failed (%s); APFS CoW restore failed (%v)", req.OldPkg, reason, rbErr)
					}
				} else {
					tm.cleanupRollbackRecord(rbRec)
					res.Err = fmt.Errorf("uninstall %s failed: %s", req.OldPkg, reason)
				}
			} else {
				res.Err = fmt.Errorf("uninstall %s failed: %s", req.OldPkg, reason)
			}
			return res
		}

		_, _ = fmt.Fprintf(w, "\n==> Step 2/2: Installing replacement cask: brew %s\n\n", strings.Join(installArgs, " "))
		outStr, exitCode, _ = tm.execBrew(ctx, req.BrewExec, installArgs, env)
		if exitCode != 0 {
			tri := ClassifyBrewError(req.Replacement, req.Kind, runner.RedactSecrets(outStr), exitCode)
			reason := tri.Summary
			if tri.Tag == "" {
				reason = FirstErrorLine(outStr, exitCode)
			}
			if rbRec != nil {
				if rbErr := restoreCoW(rbRec); rbErr == nil {
					res.RolledBack = true
					res.Err = fmt.Errorf("install replacement %s failed (%s); restored %s from APFS CoW backup", req.Replacement, reason, oldApp)
				} else {
					res.Err = fmt.Errorf("install replacement %s failed (%s); APFS CoW restore failed (%v)", req.Replacement, reason, rbErr)
				}
			} else {
				res.Err = fmt.Errorf("install replacement %s failed after removing %s: %s", req.Replacement, req.OldPkg, reason)
			}
			return res
		}

		tm.cleanupRollbackRecord(rbRec)
		if tm.Runner != nil {
			_, postPath := ResolveInstalledCaskPath(tm.BrewPrefix, newShort, newApp, oldAppDir)
			RefreshLaunchServices(ctx, tm.Runner, postPath)
		}
	} else {
		_, _ = fmt.Fprintf(w, "\n==> Step 1/2: Installing replacement: brew %s\n\n", strings.Join(installArgs, " "))
		outStr, exitCode, _ := tm.execBrew(ctx, req.BrewExec, installArgs, env)
		if exitCode != 0 {
			tri := ClassifyBrewError(req.Replacement, req.Kind, runner.RedactSecrets(outStr), exitCode)
			reason := tri.Summary
			if tri.Tag == "" {
				reason = FirstErrorLine(outStr, exitCode)
			}
			res.Err = fmt.Errorf("install replacement %s failed (deprecated %s untouched): %s", req.Replacement, req.OldPkg, reason)
			return res
		}

		_, _ = fmt.Fprintf(w, "\n==> Step 2/2: Removing deprecated package: brew %s\n\n", strings.Join(uninstallArgs, " "))
		outStr, exitCode, _ = tm.execBrew(ctx, req.BrewExec, uninstallArgs, env)
		if exitCode != 0 {
			tri := ClassifyBrewError(req.OldPkg, req.Kind, runner.RedactSecrets(outStr), exitCode)
			reason := tri.Summary
			if tri.Tag == "" {
				reason = FirstErrorLine(outStr, exitCode)
			}
			res.Err = fmt.Errorf("replacement %s installed, but uninstall %s failed: %s", req.Replacement, req.OldPkg, reason)
			return res
		}
		if req.Kind == "cask" && tm.Runner != nil && newApp != "" {
			_, postPath := ResolveInstalledCaskPath(tm.BrewPrefix, newShort, newApp, oldAppDir)
			RefreshLaunchServices(ctx, tm.Runner, postPath)
		}
	}

	if tm.Store != nil {
		_ = tm.Store.InvalidatePlan()
	}
	res.Migrated = true
	return res
}
