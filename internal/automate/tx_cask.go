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

// A failed process probe cannot establish that a bundle is safe to replace.
func checkCaskRunning(ctx context.Context, r runner.Runner, appName string) (bool, error) {
	if appName == "" {
		return false, errors.New("cannot determine whether the app is running")
	}
	apps, err := inspectRunningApps(ctx, r)
	return apps.IsRunning(appName), err
}

// UpgradeCask executes a single transactional Homebrew cask upgrade with pre-flight
// BundleID/version/running guards, APFS CoW backup, Ctrl+C-safe verification, and
// WithoutCancel 3-minute automatic rollback.
func (tm *TxManager) UpgradeCask(ctx context.Context, req CaskUpgradeReq) CaskUpgradeResult {
	var out CaskUpgradeResult
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CaskUpgradeResult{Err: err}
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
			if protectedUserPath(appDir) {
				return CaskUpgradeResult{Err: errors.New("cannot upgrade an app in a protected folder")}
			}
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
		oldVer = readBundleVersion(appPath)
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

	if req.RequireCoWBackup {
		if tm.Store == nil || tm.Runner == nil || req.SkipCoWBackup {
			out.Err = fmt.Errorf("cask %s requires a backup before upgrading", req.Token)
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
	checkClosed := func() error {
		running, err := checkCaskRunning(ctx, tm.appSys().run(), resolvedAppName)
		if !running && err == nil {
			return nil
		}
		if tm.DaemonState != nil {
			tm.mu.Lock()
			if cur, ok := tm.DaemonState.StagedCasks[short]; ok {
				cur.ClosedSince = time.Time{}
				tm.DaemonState.StagedCasks[short] = cur
			}
			tm.mu.Unlock()
		}
		if err != nil {
			return fmt.Errorf("%w — deferred", err)
		}
		return fmt.Errorf("cask %s reopened before apply — deferred", req.Token)
	}
	if req.CheckRunningBeforeUpgrade {
		if err := checkClosed(); err != nil {
			return CaskUpgradeResult{Deferred: true, Err: err}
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
			if err := ctx.Err(); err != nil {
				tm.cleanupRollbackRecord(rbRec)
				return CaskUpgradeResult{Err: err}
			}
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
				if err := tm.Store.SaveRollback(rbRec); err != nil {
					tm.cleanupRollbackRecord(rbRec)
					return CaskUpgradeResult{Err: fmt.Errorf("save backup identity: %w", err)}
				}
			}
		}
	}
	if wantCoW && (req.CheckRunningBeforeUpgrade || req.QuitRunning) {
		if err := checkClosed(); err != nil {
			tm.cleanupRollbackRecord(rbRec)
			return CaskUpgradeResult{Deferred: true, Err: err}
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

	output, exitCode, timedOut := tm.execBrew(ctx, req.BrewExec, args, env, req.OnWarning)
	upgradeOK := exitCode == 0

	var v VerifyResult
	if rbRec != nil && ctx.Err() == nil {
		checkSig := beforeSig
		if tm.TrustTeamID {
			checkSig.TeamID = ""
		}
		v = VerifyCaskWithIdentity(ctx, tm.Runner, appPath, checkSig)
	}
	// A subprocess can report an interruption before its parent observes cancellation.
	if err := brewInterruption(ctx, exitCode, timedOut); err != nil {
		out.Err = err
		if rbRec != nil {
			if v.HardFailure || !IsAppBundleIntact(appPath) {
				if req.EvictStaged {
					tm.evictStaged(req.Token, short)
				}
				if rbErr := tm.restoreCask(ctx, rbRec); rbErr != nil {
					out.RollbackNote = fmt.Sprintf("interrupted mid-upgrade — rollback failed: %v", rbErr)
					out.Err = fmt.Errorf("%w: %s", err, out.RollbackNote)
				} else {
					tm.recordRolledBack(req.Token)
					out.RolledBack = true
					out.RollbackNote = "interrupted mid-upgrade — restored previous bundle via APFS CoW"
				}
			} else {
				// Keep Status "intent" so intact-bundle snapshots remain recoverable
				// yet expire normally under retention instead of leaking unprunable backups.
				rbRec.Error = err.Error()
				_ = tm.Store.SaveRollback(rbRec)
			}
		}
		return out
	}
	if v.HardFailure {
		rbErr := tm.restoreCask(ctx, rbRec)
		rbRec.TeamIDAfter = v.AfterSig.TeamID
		rbRec.BundleIDAfter = v.AfterSig.BundleID
		if rbErr != nil {
			rbRec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
		} else {
			rbRec.Error = v.FailureReason
		}
		_ = tm.Store.SaveRollback(rbRec)
		if upgradeOK || !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
			tm.recordStrike(state.RuleKey("cask", req.Token), newVer, v.FailureReason, true)
		}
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

	if !upgradeOK {
		tri := ClassifyBrewError(req.Token, "cask", output, exitCode)
		// Download errors can follow a successful swap. Keep the original
		// snapshot and leave the app closed until the outcome is known.
		out.ErrorTriage = tri
		if !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
			qEntry := tm.recordStrike(state.RuleKey("cask", req.Token), newVer, firstLineShort(output), false)
			if req.EvictStaged && qEntry.Quarantined {
				tm.evictStaged(req.Token, short)
			}
		}
		if tri.Tag != "" && strings.TrimSpace(tri.Summary) != "" {
			out.Err = errors.New(tri.Summary)
		} else {
			out.Err = fmt.Errorf("cask %s upgrade failed: %s", req.Token, FirstErrorLine(output, exitCode))
		}
		if rbRec != nil {
			rbRec.Error = out.Err.Error()
			_ = tm.Store.SaveRollback(rbRec)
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
	if didQuit && exited && req.ReopenOnSuccess && safeApp != "" && postPath != "" {
		_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", safeApp)
		tm.appSys().ReopenDetached(resolvedAppName, postPath)
	}
	out.Upgraded = true
	return out
}

// Homebrew and independent installers can write receipts concurrently. Report
// new receipts after recovery instead of deleting metadata we may not own.
func (tm *TxManager) receiptWarning(token string) func() string {
	if tm.BrewPrefix != "" {
		path := filepath.Join(tm.BrewPrefix, "Caskroom", token)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return func() string {
				if _, err := os.Lstat(path); err == nil {
					return fmt.Sprintf("Check the new Homebrew receipt for %s. ", token)
				}
				return ""
			}
		}
	}
	return func() string { return "" }
}

func readBundleVersion(appPath string) string {
	if appPath == "" {
		return ""
	}
	dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion")
	if !ok {
		return ""
	}
	if v := strings.TrimSpace(plist.String(dict, "CFBundleShortVersionString")); v != "" {
		return v
	}
	return strings.TrimSpace(plist.String(dict, "CFBundleVersion"))
}

// replacementBackup protects the original app before an uninstall or forced install.
// An unsupported volume is a refusal here: both operations can remove the only copy.
func (tm *TxManager) replacementBackup(ctx context.Context, token, path string) (*state.RollbackRecord, AppSigInfo, error) {
	if tm.Store == nil || tm.Runner == nil || path == "" {
		return nil, AppSigInfo{}, errors.New("cannot back up the existing app")
	}
	var oldVer, newVer string
	if !protectedUserPath(filepath.Dir(path)) {
		oldVer = readBundleVersion(path)
	}
	if tm.LookupCask != nil {
		if meta, ok := tm.LookupCask(token); ok {
			newVer = strings.TrimSpace(meta.Version)
		}
	}
	var rec *state.RollbackRecord
	var err error
	tm.withTempHooks(func() {
		rec, err = BackupCaskCoW(ctx, tm.Runner, tm.Store, tm.BrewPrefix, token, path, oldVer, newVer, tm.retentionDays(), tm.now())
	})
	if err != nil {
		return nil, AppSigInfo{}, err
	}
	before := InspectAppSignature(ctx, tm.Runner, path)
	rec.TeamIDBefore = before.TeamID
	rec.BundleIDBefore = before.BundleID
	if err = ctx.Err(); err == nil {
		err = tm.Store.SaveRollback(rec)
	}
	// Copying and signature checks can take long enough for the app to reopen.
	if err == nil {
		var running bool
		running, err = checkCaskRunning(ctx, tm.appSys().run(), filepath.Base(path))
		if running {
			err = fmt.Errorf("%s reopened before replacement", filepath.Base(path))
		}
	}
	if err != nil {
		tm.cleanupRollbackRecord(rec)
		return nil, AppSigInfo{}, err
	}
	return rec, before, nil
}

func (tm *TxManager) verifyReplacement(ctx context.Context, path string, before AppSigInfo) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !isRealAppBundleDir(path, tm.appSys().home()) {
		return nil, errors.New("original app bundle missing after replacement")
	}
	v := VerifyCaskWithIdentity(ctx, tm.Runner, path, before)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v.HardFailure {
		return nil, errors.New(v.FailureReason)
	}
	RefreshLaunchServices(ctx, tm.Runner, path)
	return v.Warnings, nil
}

// AdoptCask links an unmanaged app into Homebrew. Only a forced replacement
// needs a live process check, a backup of the existing app, and verification.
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

	didQuit, exited := false, true
	reopenIfIntact := func() {
		if didQuit && exited && resolvedPath != "" && IsAppBundleIntact(resolvedPath) {
			_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", displayName)
			appSys.ReopenDetached(req.AppName, resolvedPath)
		}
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
		return tm.execBrew(ctx, req.BrewExec, args, env, req.OnWarning)
	}

	var output string
	var exitCode int
	var versionMismatch bool
	if !req.Force {
		var timedOut bool
		output, exitCode, timedOut = runBrewInstall("--adopt")
		if err := brewInterruption(ctx, exitCode, timedOut); err != nil {
			return AdoptResult{Status: "failed", Reason: err.Error()}
		}
		versionMismatch = exitCode != 0 && req.SmartVersionMismatchRetry &&
			!IsBrewDisabledError(output) && strings.Contains(output, "bundle short version")
	}

	var beforeSig AppSigInfo
	var rbRec *state.RollbackRecord
	var receiptWarning func() string
	usedForce := req.Force || versionMismatch
	if usedForce {
		// A cached running set can identify an open app, but cannot prove it stayed closed.
		live, err := inspectRunningApps(ctx, appSys.run())
		if err != nil {
			return AdoptResult{Status: "failed", VersionMismatch: versionMismatch, Reason: err.Error()}
		}
		open := live.IsCaskRunning(req.Token, req.AppName, resolvedPath) ||
			(req.RunningApps != nil && req.RunningApps.IsCaskRunning(req.Token, req.AppName, req.AppPath))
		if open {
			if !req.QuitOpen {
				return AdoptResult{Status: "skipped_open", VersionMismatch: versionMismatch, Reason: "app is open — quit first or approve with quit+update"}
			}
			var quitReason string
			didQuit, exited, quitReason = appSys.QuitAndVerify(ctx, req.AppName, req.AppPath, w)
			if !exited {
				return AdoptResult{Status: "skipped_open", VersionMismatch: versionMismatch, Reason: quitReason, ManualClose: true}
			}
		}
		receiptWarning = tm.receiptWarning(short)
		rbRec, beforeSig, err = tm.replacementBackup(ctx, short, resolvedPath)
		if err != nil {
			reopenIfIntact()
			return AdoptResult{Status: "failed", VersionMismatch: versionMismatch,
				Reason: runner.CleanActivityLine(fmt.Sprintf("could not replace %s: %v", displayName, err))}
		}
		if versionMismatch {
			_, _ = fmt.Fprintf(w, "↻ Version mismatch detected on %s — upgrading to latest via --force…\n", displayName)
		}
		output, exitCode, _ = runBrewInstall("--force")
	}

	restoreAdoption := func(reason string) (string, bool) {
		if err := tm.restoreCask(ctx, rbRec); err != nil {
			return fmt.Sprintf("%sRollback failed: %v. %s", receiptWarning(), err, reason), false
		}
		return receiptWarning() + "Restored previous app. " + reason, true
	}
	if exitCode != 0 {
		tri := ClassifyBrewError(req.Token, "cask", runner.RedactSecrets(output), exitCode)
		reason := tri.Summary
		if tri.Tag == "" {
			reason = FirstErrorLine(output, exitCode)
		}
		rolledBack := false
		if rbRec != nil {
			reason, rolledBack = restoreAdoption(reason)
		}
		if rolledBack && IsPreInstallBrewTag(tri.Tag) {
			reopenIfIntact()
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

	var warnings []string
	if usedForce {
		var err error
		warnings, err = tm.verifyReplacement(ctx, resolvedPath, beforeSig)
		if err != nil {
			reason, rolledBack := restoreAdoption(err.Error())
			return AdoptResult{
				Status:          "failed",
				UsedForce:       true,
				VersionMismatch: versionMismatch,
				RolledBack:      rolledBack,
				Reason:          runner.CleanActivityLine(reason),
			}
		}
	}

	if rbRec != nil {
		_ = MarkRollbackActive(tm.Store, rbRec)
	}
	reopenIfIntact()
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

	if strings.EqualFold(oldShort, newShort) {
		return MigrateResult{Err: errors.New("migration requires distinct Homebrew package names")}
	}
	appSys := tm.appSys()
	installArgs := []string{"install", "--", req.Replacement}
	uninstallArgs := []string{"uninstall", "--", req.OldPkg}
	oldApp, newApp := req.OldAppName, req.NewAppName
	var oldAppDir, oldAppPath string
	sameApp := false

	checkOldApp := func() error {
		running, err := checkCaskRunning(ctx, appSys.run(), oldApp)
		if running {
			return fmt.Errorf("%s is currently running — close it first, then retry migration", TrimAppSuffix(oldApp))
		}
		return err
	}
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
			if err := checkOldApp(); err != nil {
				return MigrateResult{Err: err}
			}
			if path, ok := appSys.ResolveBundle(tm.BrewPrefix, oldShort, oldApp, "", ""); ok {
				oldAppPath, oldAppDir = path, filepath.Dir(path)
				if tm.ValidateCask != nil {
					if err := tm.ValidateCask(req.OldPkg, path); err != nil {
						return MigrateResult{Err: err}
					}
				}
			}
		}
		sameApp = oldApp != "" && newApp != "" && strings.EqualFold(TrimAppSuffix(oldApp), TrimAppSuffix(newApp))
		installArgs = []string{"install", "--cask"}
		if oldAppPath != "" {
			if _, appDirFlag := appSys.ResolveAdoptAppDir(TrimAppSuffix(oldApp), oldAppPath); appDirFlag != "" {
				installArgs = append(installArgs, appDirFlag)
			}
		}
		installArgs = append(installArgs, "--", req.Replacement)
		uninstallArgs = []string{"uninstall", "--cask", "--", req.OldPkg}
	}

	env := append([]string(nil), req.ExtraEnv...)
	if tm.RetentionDays > 0 {
		env = appendEnvIfMissing(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	runStep := func(token string, args []string) error {
		output, code, timedOut := tm.execBrew(ctx, req.BrewExec, args, env, nil)
		if err := brewInterruption(ctx, code, timedOut); err != nil {
			return err
		}
		if code == 0 {
			return nil
		}
		output = runner.RedactSecrets(output)
		if tri := ClassifyBrewError(token, req.Kind, output, code); tri.Tag != "" {
			return errors.New(tri.Summary)
		}
		return errors.New(FirstErrorLine(output, code))
	}

	if sameApp {
		rbRec, beforeSig, err := tm.replacementBackup(ctx, oldShort, oldAppPath)
		if err != nil {
			return MigrateResult{Err: fmt.Errorf("pre-migration backup for %s failed (deprecated %s untouched): %w", oldApp, req.OldPkg, err)}
		}
		receiptWarning := tm.receiptWarning(newShort)
		restore := func(cause error) MigrateResult {
			if note := receiptWarning(); note != "" {
				cause = fmt.Errorf("%s%w", note, cause)
			}
			if rbErr := tm.restoreCask(ctx, rbRec); rbErr != nil {
				return MigrateResult{Err: fmt.Errorf("%w; APFS CoW restore failed (%w)", cause, rbErr)}
			}
			return MigrateResult{RolledBack: true, Err: fmt.Errorf("%w; restored %s from APFS CoW backup", cause, oldApp)}
		}
		_, _ = fmt.Fprintf(w, "\n==> Step 1/2: Removing deprecated cask (shared %s): brew %s\n\n", oldApp, strings.Join(uninstallArgs, " "))
		if err := runStep(req.OldPkg, uninstallArgs); err != nil {
			return restore(fmt.Errorf("uninstall %s failed: %w", req.OldPkg, err))
		}
		_, _ = fmt.Fprintf(w, "\n==> Step 2/2: Installing replacement cask: brew %s\n\n", strings.Join(installArgs, " "))
		if err := runStep(req.Replacement, installArgs); err != nil {
			return restore(fmt.Errorf("install replacement %s failed: %w", req.Replacement, err))
		}
		if _, err := tm.verifyReplacement(ctx, oldAppPath, beforeSig); err != nil {
			return restore(fmt.Errorf("verify replacement %s: %w", req.Replacement, err))
		}
		tm.cleanupRollbackRecord(rbRec)
	} else {
		_, _ = fmt.Fprintf(w, "\n==> Step 1/2: Installing replacement: brew %s\n\n", strings.Join(installArgs, " "))
		if err := runStep(req.Replacement, installArgs); err != nil {
			return MigrateResult{Err: fmt.Errorf("install replacement %s failed (deprecated %s untouched): %w", req.Replacement, req.OldPkg, err)}
		}

		if req.Kind == "cask" && oldApp != "" {
			if err := checkOldApp(); err != nil {
				return MigrateResult{Err: fmt.Errorf("replacement %s installed, but kept %s: %w", req.Replacement, req.OldPkg, err)}
			}
		}
		var postPath string
		if req.Kind == "cask" && newApp != "" {
			postPath, _ = appSys.ResolveBundle(tm.BrewPrefix, newShort, newApp, "", oldAppDir)
			if strings.EqualFold(postPath, oldAppPath) || !IsAppBundleIntact(postPath) {
				return MigrateResult{Err: fmt.Errorf("could not verify a separate %s bundle, kept %s", newApp, req.OldPkg)}
			}
		}
		_, _ = fmt.Fprintf(w, "\n==> Step 2/2: Removing deprecated package: brew %s\n\n", strings.Join(uninstallArgs, " "))
		if err := runStep(req.OldPkg, uninstallArgs); err != nil {
			return MigrateResult{Err: fmt.Errorf("replacement %s installed, but uninstall %s failed: %w", req.Replacement, req.OldPkg, err)}
		}
		if postPath != "" {
			RefreshLaunchServices(ctx, tm.Runner, postPath)
		}
	}

	res.Migrated = true
	return res
}
