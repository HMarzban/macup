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
	NoRecord       bool // upgraded, but the snapshot that should undo it was not taken
	RollbackNote   string
	FixHint        string // command that repairs what the failed upgrade left behind
	ErrorTriage    BrewErrorTriage
	Err            error
}

type caskUpgradeTarget struct {
	short           string
	meta            CaskMeta
	hasMeta         bool
	resolvedAppName string
	safeApp         string
	appDir          string
	appPath         string
	oldVer          string
	newVer          string
	intactBefore    bool
	versionBefore   string
	contentsBefore  os.FileInfo // brew replaces this directory when it swaps the app
}

// A failed process probe cannot establish that a bundle is safe to replace.
func checkCaskRunning(ctx context.Context, r runner.Runner, appName string) (bool, error) {
	if appName == "" {
		return false, errors.New("cannot determine whether the app is running")
	}
	apps, err := inspectRunningApps(ctx, r)
	return apps.IsRunning(appName), err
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

// UpgradeCask executes a single transactional Homebrew cask upgrade with pre-flight
// BundleID/version/running guards, APFS CoW backup, Ctrl+C-safe verification, and
// WithoutCancel 3-minute automatic rollback.
func (tm *TxManager) UpgradeCask(ctx context.Context, req CaskUpgradeReq) CaskUpgradeResult {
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

	target, err := tm.resolveCaskUpgradeTarget(req)
	if err != nil {
		return CaskUpgradeResult{Err: err}
	}
	if stopRes, stop := tm.preflightCaskUpgrade(req, target); stop {
		return stopRes
	}
	didQuit, exited, stopRes, stop := tm.ensureCaskClosedBeforeUpgrade(ctx, req, target, w)
	if stop {
		return stopRes
	}

	rbRec, beforeSig, wantCoW, stopRes, stop := tm.prepareCaskCoWBackup(ctx, req, target)
	if stop {
		return stopRes
	}
	if wantCoW && (req.CheckRunningBeforeUpgrade || req.QuitRunning) {
		if err := tm.checkCaskClosedForUpgrade(ctx, req.Token, target.short, target.resolvedAppName); err != nil {
			tm.cleanupRollbackRecord(rbRec)
			return CaskUpgradeResult{Deferred: true, Err: err}
		}
	}

	args := tm.caskUpgradeArgs(req)
	env := append([]string(nil), req.ExtraEnv...)
	if tm.RetentionDays > 0 || req.RequireCoWBackup {
		env = appendEnvIfMissing(env, "HOMEBREW_NO_INSTALL_CLEANUP=1")
	}

	target.intactBefore = target.appPath != "" && IsAppBundleIntact(target.appPath)
	target.versionBefore = bundleVersions(target.appPath)
	target.contentsBefore, _ = os.Lstat(filepath.Join(target.appPath, "Contents"))
	if rbRec == nil && target.intactBefore && tm.Runner != nil {
		beforeSig = InspectAppSignature(ctx, tm.Runner, target.appPath)
	}
	output, exitCode, timedOut := tm.execBrew(ctx, req.BrewExec, args, env, req.OnWarning)
	upgradeOK := exitCode == 0

	// Without a snapshot nothing can be restored, but a broken app must still be reported.
	var v VerifyResult
	checkPath := target.appPath
	if rbRec == nil {
		checkPath = tm.installedCaskPath(target)
	}
	if (rbRec != nil || target.intactBefore) && ctx.Err() == nil {
		checkSig := beforeSig
		if tm.TrustTeamID {
			checkSig.TeamID = ""
		}
		v = VerifyCaskWithIdentity(ctx, tm.Runner, checkPath, checkSig)
	}
	// A subprocess can report an interruption before its parent observes cancellation.
	if intErr := brewInterruption(ctx, exitCode, timedOut); intErr != nil {
		return tm.handleInterruptedCaskUpgrade(ctx, req, target, rbRec, v, intErr)
	}
	if v.HardFailure && rbRec == nil && upgradeOK {
		return tm.failWithoutSnapshot(req, target, checkPath, v)
	}
	if v.HardFailure && rbRec != nil {
		return tm.handleHardFailureCaskUpgrade(ctx, req, target, rbRec, v, upgradeOK, output, timedOut)
	}
	if !upgradeOK {
		return tm.handleFailedCaskUpgrade(ctx, req, target, rbRec, output, exitCode, timedOut)
	}

	if rbRec != nil {
		_ = MarkRollbackActive(tm.Store, rbRec)
	}
	postPath := tm.installedCaskPath(target)
	if tm.Runner != nil && postPath != "" {
		RefreshLaunchServices(ctx, tm.Runner, postPath)
	}
	if req.EvictStaged {
		tm.evictStaged(req.Token, target.short)
	}
	tm.clearQuarantine(state.RuleKey("cask", req.Token))
	if didQuit && exited && req.ReopenOnSuccess && target.safeApp != "" && postPath != "" {
		_, _ = fmt.Fprintf(w, "==> Reopening %s in background…\n", target.safeApp)
		tm.appSys().ReopenDetached(target.resolvedAppName, postPath)
	}
	return CaskUpgradeResult{Upgraded: true, NoRecord: wantCoW && rbRec == nil}
}

func (tm *TxManager) resolveCaskUpgradeTarget(req CaskUpgradeReq) (caskUpgradeTarget, error) {
	short := BrewShortToken(req.Token)
	if !isSafePathComponent(short) {
		if req.EvictStaged {
			tm.evictStaged(req.Token, short)
		}
		return caskUpgradeTarget{}, fmt.Errorf("invalid cask token %q", req.Token)
	}

	target := caskUpgradeTarget{short: short, appDir: req.AppDir, oldVer: req.OldVer, newVer: req.NewVer}
	if tm.LookupCask != nil {
		target.meta, target.hasMeta = tm.LookupCask(short)
	}

	target.resolvedAppName = TrimAppSuffix(req.AppName)
	if target.resolvedAppName == "" && target.hasMeta {
		if target.meta.AppName != "" {
			target.resolvedAppName = TrimAppSuffix(target.meta.AppName)
		} else if len(target.meta.AppNames) > 0 {
			target.resolvedAppName = TrimAppSuffix(target.meta.AppNames[0])
		}
	}
	target.safeApp = runner.CleanActivityLine(target.resolvedAppName)

	if target.resolvedAppName != "" {
		appBundle := target.resolvedAppName + ".app"
		if !isSafePathComponent(appBundle) {
			if req.EvictStaged {
				tm.evictStaged(req.Token, short)
			}
			return caskUpgradeTarget{}, fmt.Errorf("invalid cask app name %q", req.AppName)
		}
		if target.appDir != "" {
			if protectedUserPath(target.appDir) {
				return caskUpgradeTarget{}, errors.New("cannot upgrade an app in a protected folder")
			}
			target.appPath = filepath.Join(target.appDir, appBundle)
		} else if tm.BrewPrefix != "" {
			target.appDir, target.appPath = ResolveInstalledCaskPath(tm.BrewPrefix, short, appBundle, "")
		}
		if target.appPath == "" {
			if resolved, ok := tm.appSys().ResolveBundle(tm.BrewPrefix, short, appBundle, "", ""); ok {
				target.appPath = resolved
				target.appDir = filepath.Dir(resolved)
			}
		}
	}

	if target.newVer == "" && target.hasMeta && target.meta.Version != "" {
		target.newVer = strings.TrimSpace(target.meta.Version)
	}
	if target.oldVer == "" && target.appPath != "" {
		target.oldVer = readBundleVersion(target.appPath)
	}
	if tm.Store != nil && (target.oldVer == "" || target.newVer == "") {
		if ds, derr := tm.Store.LoadDaemonState(); derr == nil && ds != nil {
			if sc, ok := ds.StagedCasks[short]; ok {
				if target.oldVer == "" {
					target.oldVer = sc.OldVer
				}
				if target.newVer == "" {
					target.newVer = sc.NewVer
				}
			}
		}
	}
	return target, nil
}

func (tm *TxManager) preflightCaskUpgrade(req CaskUpgradeReq, target caskUpgradeTarget) (CaskUpgradeResult, bool) {
	if !req.SkipQuarantineCheck && tm.DaemonState != nil && tm.DaemonState.IsQuarantined(state.RuleKey("cask", req.Token), target.newVer) {
		if req.EvictStaged {
			tm.evictStaged(req.Token, target.short)
		}
		return CaskUpgradeResult{Err: fmt.Errorf("cask %s %s is quarantined", req.Token, target.newVer)}, true
	}

	if tm.ValidateCask != nil && target.appPath != "" {
		if idErr := tm.ValidateCask(req.Token, target.appPath); idErr != nil {
			if req.EvictStaged {
				tm.evictStaged(req.Token, target.short)
			}
			return CaskUpgradeResult{Err: idErr}, true
		}
	}

	if req.RequireCoWBackup {
		if tm.Store == nil || tm.Runner == nil || req.SkipCoWBackup {
			return CaskUpgradeResult{Err: fmt.Errorf("cask %s requires a backup before upgrading", req.Token)}, true
		}
		var cowOK bool
		var cowReason string
		tm.withTempHooks(func() {
			cowOK, cowReason = IsCaskSafeForCoWBackup(target.appPath, tm.Store.RollbacksDir())
		})
		if !cowOK {
			if req.EvictStaged {
				tm.evictStaged(req.Token, target.short)
			}
			return CaskUpgradeResult{Err: fmt.Errorf("cask %s %w: %s", req.Token, ErrCoWUnavailable, cowReason)}, true
		}
		if target.appDir != "" && !isPathInsideDir(target.appPath, target.appDir) {
			if req.EvictStaged {
				tm.evictStaged(req.Token, target.short)
			}
			return CaskUpgradeResult{Err: fmt.Errorf("staged app path %q escapes %q", filepath.Base(target.appPath), target.appDir)}, true
		}
	}

	// Prevent silently downgrading self-updating apps when on-disk Info.plist is already >= target.newVer.
	if req.CheckOnDiskVersion && target.appPath != "" && target.newVer != "" {
		if dict, ok := plist.ParseFile(filepath.Join(target.appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
			onDiskShort := plist.String(dict, "CFBundleShortVersionString")
			onDiskBuild := plist.String(dict, "CFBundleVersion")
			if state.IsOnDiskAtOrNewer(onDiskShort, onDiskBuild, target.newVer) {
				if req.EvictStaged {
					tm.evictStaged(req.Token, target.short)
				}
				onDisk := strings.TrimSpace(onDiskShort)
				if onDisk == "" {
					onDisk = strings.TrimSpace(onDiskBuild)
				}
				return CaskUpgradeResult{
					SkippedOnDisk: true,
					Err:           fmt.Errorf("cask %s already at %s on disk (>= %s); skipping to avoid downgrade", req.Token, onDisk, target.newVer),
				}, true
			}
		}
	}
	return CaskUpgradeResult{}, false
}

func (tm *TxManager) checkCaskClosedForUpgrade(ctx context.Context, token, short, appName string) error {
	running, err := checkCaskRunning(ctx, tm.appSys().run(), appName)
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
	return fmt.Errorf("cask %s reopened before apply — deferred", token)
}

func (tm *TxManager) ensureCaskClosedBeforeUpgrade(ctx context.Context, req CaskUpgradeReq, target caskUpgradeTarget, w io.Writer) (didQuit, exited bool, stopRes CaskUpgradeResult, stop bool) {
	exited = true
	if req.CheckRunningBeforeUpgrade {
		if err := tm.checkCaskClosedForUpgrade(ctx, req.Token, target.short, target.resolvedAppName); err != nil {
			return false, true, CaskUpgradeResult{Deferred: true, Err: err}, true
		}
		return false, true, CaskUpgradeResult{}, false
	}
	if req.QuitRunning && target.safeApp != "" {
		var quitReason string
		didQuit, exited, quitReason = tm.appSys().QuitAndVerify(ctx, target.resolvedAppName, target.appPath, w)
		if !exited {
			if quitReason == "" {
				quitReason = "still running after quit request — close it manually and retry"
			}
			return didQuit, false, CaskUpgradeResult{Deferred: true, Err: fmt.Errorf("%s: %s", target.safeApp, quitReason)}, true
		}
	}
	return didQuit, exited, CaskUpgradeResult{}, false
}

func (tm *TxManager) prepareCaskCoWBackup(ctx context.Context, req CaskUpgradeReq, target caskUpgradeTarget) (rbRec *state.RollbackRecord, beforeSig AppSigInfo, wantCoW bool, stopRes CaskUpgradeResult, stop bool) {
	wantCoW = !req.SkipCoWBackup && tm.Store != nil && tm.Runner != nil && target.appPath != "" &&
		(!target.hasMeta || (!target.meta.NeedsSudo && target.meta.PureAppSafe) || req.RequireCoWBackup)
	if !wantCoW {
		reason := "its installer changes more than the app itself"
		if req.SkipCoWBackup || target.meta.NeedsSudo {
			reason = "upgrading it needs administrator access"
		}
		warnNoSnapshot(req, target, reason)
		return nil, AppSigInfo{}, false, CaskUpgradeResult{}, false
	}
	canBackup, why := req.RequireCoWBackup, ""
	if !canBackup {
		tm.withTempHooks(func() {
			canBackup, why = IsCaskSafeForCoWBackup(target.appPath, tm.Store.RollbacksDir())
		})
	}
	if !canBackup {
		warnNoSnapshot(req, target, why)
		return nil, AppSigInfo{}, wantCoW, CaskUpgradeResult{}, false
	}

	beforeSig = InspectAppSignature(ctx, tm.Runner, target.appPath)
	var berr error
	tm.withTempHooks(func() {
		rbRec, berr = BackupCaskCoW(ctx, tm.Runner, tm.Store, tm.BrewPrefix, target.short, target.appPath, target.oldVer, target.newVer, tm.retentionDays(), tm.now())
	})
	if err := ctx.Err(); err != nil {
		tm.cleanupRollbackRecord(rbRec)
		return nil, beforeSig, wantCoW, CaskUpgradeResult{Err: err}, true
	}
	if berr != nil {
		// RequireCoWBackup=false warns & proceeds ONLY on structural ErrCoWUnavailable;
		// ENOSPC / I/O / permission errors ALWAYS abort before mutating the app!
		if !req.RequireCoWBackup && errors.Is(berr, ErrCoWUnavailable) {
			if req.OnWarning != nil {
				req.OnWarning(fmt.Sprintf("pre-upgrade cask backup warning for %s: %v", req.Token, berr))
			}
			return nil, beforeSig, wantCoW, CaskUpgradeResult{}, false
		}
		if req.EvictStaged {
			tm.evictStaged(req.Token, target.short)
		}
		if !errors.Is(berr, ErrCoWUnavailable) {
			tm.recordStrike(state.RuleKey("cask", req.Token), target.newVer, berr.Error(), false)
		}
		return nil, beforeSig, wantCoW, CaskUpgradeResult{Err: berr}, true
	}
	if rbRec != nil {
		// Persist pre-upgrade signing identity BEFORE running brew!
		rbRec.TeamIDBefore = beforeSig.TeamID
		rbRec.BundleIDBefore = beforeSig.BundleID
		rbRec.SignedBefore, rbRec.TrustedBefore = beforeSig.Valid, beforeSig.GatekeeperOK
		if err := tm.Store.SaveRollback(rbRec); err != nil {
			tm.cleanupRollbackRecord(rbRec)
			if req.EvictStaged {
				tm.evictStaged(req.Token, target.short)
			}
			return nil, beforeSig, wantCoW, CaskUpgradeResult{Err: fmt.Errorf("save backup identity: %w", err)}, true
		}
	}
	return rbRec, beforeSig, wantCoW, CaskUpgradeResult{}, false
}

func (tm *TxManager) caskUpgradeArgs(req CaskUpgradeReq) []string {
	args := []string{"upgrade", "--cask"}
	gf := req.GreedyFlag
	if gf == "" && (req.Greedy || req.RequireCoWBackup || req.QuitRunning) {
		gf = tm.greedyFlag("")
	}
	if gf != "" {
		args = append(args, gf)
	}
	return append(args, "--", req.Token)
}

func (tm *TxManager) handleInterruptedCaskUpgrade(ctx context.Context, req CaskUpgradeReq, target caskUpgradeTarget, rbRec *state.RollbackRecord, v VerifyResult, intErr error) CaskUpgradeResult {
	out := CaskUpgradeResult{Err: intErr}
	if req.EvictStaged && ctx.Err() == nil {
		tm.evictStaged(req.Token, target.short)
	}
	if rbRec == nil {
		return reportDamageWithoutSnapshot(req.Token, target, out)
	}
	if v.HardFailure || !IsAppBundleIntact(target.appPath) {
		if req.EvictStaged {
			tm.evictStaged(req.Token, target.short)
		}
		if rbErr := tm.restoreCask(ctx, rbRec); rbErr != nil {
			out.RollbackNote = fmt.Sprintf("interrupted mid-upgrade — rollback failed: %v", rbErr)
			out.Err = fmt.Errorf("%w: %s", intErr, out.RollbackNote)
		} else {
			tm.recordRolledBack(req.Token)
			out.RolledBack = true
			out.RollbackNote = "interrupted mid-upgrade — restored previous bundle via APFS CoW"
		}
		return out
	}
	if tm.discardUnusedSnapshot(target, rbRec) {
		return out
	}
	// Keep Status "intent": the next run checks the app against this snapshot,
	// and only then does retention apply to it.
	rbRec.Error = intErr.Error()
	_ = tm.Store.SaveRollback(rbRec)
	return out
}

func (tm *TxManager) handleHardFailureCaskUpgrade(ctx context.Context, req CaskUpgradeReq, target caskUpgradeTarget, rbRec *state.RollbackRecord, v VerifyResult, upgradeOK bool, output string, timedOut bool) CaskUpgradeResult {
	rbErr := tm.restoreCask(ctx, rbRec)
	rbRec.TeamIDAfter = v.AfterSig.TeamID
	rbRec.BundleIDAfter = v.AfterSig.BundleID
	if rbErr != nil {
		rbRec.Error = v.FailureReason + state.RestoreFailedInfix + rbErr.Error()
	} else {
		rbRec.Error = v.FailureReason
	}
	_ = tm.Store.SaveRollback(rbRec)
	if upgradeOK || !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
		tm.recordStrike(state.RuleKey("cask", req.Token), target.newVer, v.FailureReason, true)
	}
	if req.EvictStaged {
		tm.evictStaged(req.Token, target.short)
	}
	out := CaskUpgradeResult{TeamIDMismatch: v.TeamIDMismatch}
	if rbErr != nil {
		out.RollbackNote = fmt.Sprintf("%s (APFS CoW rollback failed: %v — manual restore required)", v.FailureReason, rbErr)
		out.Err = errors.New(out.RollbackNote)
		return out
	}
	tm.recordRolledBack(req.Token)
	out.RolledBack = true
	if upgradeOK && v.TeamIDMismatch {
		out.RollbackNote = fmt.Sprintf("%s — rolled back to %s via APFS CoW; quarantined %s", v.FailureReason, target.oldVer, target.newVer)
	} else {
		out.RollbackNote = v.FailureReason + " — rolled back via APFS CoW"
	}
	out.Err = errors.New(out.RollbackNote)
	return out
}

func (tm *TxManager) handleFailedCaskUpgrade(ctx context.Context, req CaskUpgradeReq, target caskUpgradeTarget, rbRec *state.RollbackRecord, output string, exitCode int, timedOut bool) CaskUpgradeResult {
	tri := ClassifyBrewError(req.Token, "cask", output, exitCode)
	// Download errors can follow a successful swap. Keep the original
	// snapshot and leave the app closed until the outcome is known.
	out := CaskUpgradeResult{ErrorTriage: tri}
	if !isTransientBrewFailure(ctx, output, timedOut, req.IsNetworkAborted) {
		tm.recordStrike(state.RuleKey("cask", req.Token), target.newVer, FirstErrorLine(output, exitCode), false)
	}
	if req.EvictStaged {
		tm.evictStaged(req.Token, target.short)
	}
	if tri.Tag != "" && strings.TrimSpace(tri.Summary) != "" {
		out.Err = errors.New(tri.Summary)
	} else {
		out.Err = fmt.Errorf("cask %s upgrade failed: %s", req.Token, FirstErrorLine(output, exitCode))
	}
	if rbRec != nil {
		if !tm.discardUnusedSnapshot(target, rbRec) {
			rbRec.Error = out.Err.Error()
			_ = tm.Store.SaveRollback(rbRec)
		}
	} else {
		out = reportDamageWithoutSnapshot(req.Token, target, out)
	}
	if out.FixHint == "" && strings.Contains(output, "already an App at") {
		out.FixHint = tm.interruptedInstallRepair(target.short)
	}
	return out
}

// bundleVersions identifies the installed build; "" when it cannot be read.
func bundleVersions(appPath string) string {
	if appPath == "" || protectedUserPath(filepath.Dir(appPath)) {
		return ""
	}
	dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion")
	if !ok {
		return ""
	}
	v := plist.String(dict, "CFBundleShortVersionString") + " " + plist.String(dict, "CFBundleVersion")
	return strings.TrimSpace(v)
}

// discardUnusedSnapshot drops the snapshot when brew never changed the app:
// restoring it could only undo something later.
func (tm *TxManager) discardUnusedSnapshot(target caskUpgradeTarget, rbRec *state.RollbackRecord) bool {
	contents, err := os.Lstat(filepath.Join(target.appPath, "Contents"))
	if err != nil || target.contentsBefore == nil || !os.SameFile(contents, target.contentsBefore) ||
		target.versionBefore == "" || !IsAppBundleIntact(target.appPath) || bundleVersions(target.appPath) != target.versionBefore {
		return false
	}
	tm.cleanupRollbackRecord(rbRec)
	return true
}

func warnNoSnapshot(req CaskUpgradeReq, target caskUpgradeTarget, reason string) {
	if req.OnWarning != nil && target.appPath != "" && IsAppBundleIntact(target.appPath) {
		req.OnWarning(fmt.Sprintf("no rollback snapshot for %s: %s", req.Token, reason))
	}
}

// installedCaskPath follows an app whose new version was installed under another path.
func (tm *TxManager) installedCaskPath(target caskUpgradeTarget) string {
	if target.resolvedAppName != "" && tm.BrewPrefix != "" {
		if _, resolved := ResolveInstalledCaskPath(tm.BrewPrefix, target.short, target.resolvedAppName+".app", ""); resolved != "" {
			return resolved
		}
	}
	return target.appPath
}

// failWithoutSnapshot reports an upgrade brew completed that left the app failing its checks.
func (tm *TxManager) failWithoutSnapshot(req CaskUpgradeReq, target caskUpgradeTarget, path string, v VerifyResult) CaskUpgradeResult {
	tm.recordStrike(state.RuleKey("cask", req.Token), target.newVer, v.FailureReason, true)
	if req.EvictStaged {
		tm.evictStaged(req.Token, target.short)
	}
	out := CaskUpgradeResult{TeamIDMismatch: v.TeamIDMismatch}
	out.RollbackNote = v.FailureReason + "; there is no snapshot to restore"
	if !IsAppBundleIntact(path) {
		out.FixHint = "brew reinstall --cask " + req.Token
		out.RollbackNote += "; run: " + out.FixHint
	}
	out.Err = errors.New(out.RollbackNote)
	return out
}

// reportDamageWithoutSnapshot adds the repair command when brew broke an app
// that macup had no snapshot of.
func reportDamageWithoutSnapshot(token string, target caskUpgradeTarget, out CaskUpgradeResult) CaskUpgradeResult {
	if !target.intactBefore || IsAppBundleIntact(target.appPath) {
		return out
	}
	out.FixHint = "brew reinstall --cask " + token
	out.RollbackNote = "the app was left damaged and there is no snapshot; run: " + out.FixHint
	out.Err = fmt.Errorf("%w; %s", out.Err, out.RollbackNote)
	return out
}
