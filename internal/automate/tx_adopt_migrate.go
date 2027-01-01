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

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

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
	// Set when replacing the app was considered, so both sides can be reported.
	InstalledVersion string
	CaskVersion      string
	KeptInstalled    bool // the app was left as it was: neither linked nor replaced
	HeldOlder        bool // kept because it updates itself and is older than the cask
	ManualClose      bool
	RolledBack       bool
	Reason           string
	Warnings         []string
	ErrorTriage      BrewErrorTriage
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

func (tm *TxManager) hasCaskReceipt(token string) bool {
	if tm.BrewPrefix == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(tm.BrewPrefix, "Caskroom", token))
	return err == nil
}

// removeAdoptionReceipt deletes the Caskroom entry a rolled-back adoption
// created, unless Homebrew has since written more to it. It returns a warning.
func removeAdoptionReceipt(brewPrefix string, rec *state.RollbackRecord) string {
	if brewPrefix == "" || rec.NewVer == "" {
		return ""
	}
	dir := filepath.Join(brewPrefix, "Caskroom", rec.Name)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return ""
	}
	ours := err == nil
	for _, e := range entries {
		ours = ours && (e.Name() == ".metadata" || e.Name() == rec.NewVer)
	}
	if ours && os.RemoveAll(dir) == nil {
		return ""
	}
	return fmt.Sprintf("Homebrew still lists %s in its Caskroom; to resync run: brew reinstall --cask %s", rec.Name, rec.Name)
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
	rec.SignedBefore, rec.TrustedBefore = before.Valid, before.GatekeeperOK
	rec.OwnRemoval = true // adopting and migrating change what Homebrew lists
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

func (tm *TxManager) verifyReplacement(ctx context.Context, path string, before AppSigInfo) ([]string, bool, error) {
	vctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	if !isRealAppBundleDir(path, tm.appSys().home()) {
		return nil, false, errors.New("original app bundle missing after replacement")
	}
	if err := vctx.Err(); err != nil {
		if !IsAppBundleIntact(path) {
			return nil, false, errors.New("app bundle incomplete after replacement")
		}
		return nil, true, err
	}
	v := VerifyCaskWithIdentity(vctx, tm.Runner, path, before)
	if v.HardFailure {
		return nil, false, errors.New(v.FailureReason)
	}
	if err := vctx.Err(); err != nil {
		if !IsAppBundleIntact(path) {
			return nil, false, errors.New("app bundle incomplete after replacement")
		}
		return nil, true, err
	}
	RefreshLaunchServices(vctx, tm.Runner, path)
	return v.Warnings, false, nil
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
		return AdoptResult{Status: "failed", Reason: fmt.Sprintf("invalid cask token %q", req.Token)}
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
	// Never force a cask over a newer or equal app; link it with --adopt instead.
	var versions adoptVersions
	var refused string
	force := req.Force
	if force {
		versions = tm.adoptVersions(ctx, short, resolvedPath)
		refused = versions.refusal()
		force = refused == ""
	}
	// Homebrew compares versions itself, except for casks that update themselves.
	if !req.Force {
		if v, reason := tm.unverifiedAdoption(ctx, req.Token, resolvedPath); reason != "" {
			return AdoptResult{
				Status:           "failed",
				KeptInstalled:    true,
				HeldOlder:        true,
				VersionMismatch:  req.SmartVersionMismatchRetry,
				InstalledVersion: v.installed(),
				CaskVersion:      v.cask,
				Reason:           runner.CleanActivityLine(reason),
			}
		}
	}
	if !force {
		var timedOut bool
		output, exitCode, timedOut = runBrewInstall("--adopt")
		if err := brewInterruption(ctx, exitCode, timedOut); err != nil {
			return AdoptResult{Status: "failed", Reason: err.Error()}
		}
		mismatch := exitCode != 0 && !IsBrewDisabledError(output) && strings.Contains(output, "bundle short version")
		if mismatch {
			versions = tm.adoptVersions(ctx, short, resolvedPath)
			refused = versions.refusal()
		}
		versionMismatch = mismatch && req.SmartVersionMismatchRetry
		if mismatch && refused != "" {
			return AdoptResult{
				Status:           "failed",
				KeptInstalled:    true,
				VersionMismatch:  versionMismatch,
				InstalledVersion: versions.installed(),
				CaskVersion:      versions.cask,
				Reason:           runner.CleanActivityLine(refused),
			}
		}
	}

	var beforeSig AppSigInfo
	var rbRec *state.RollbackRecord
	var receiptWarning func() string
	hadReceipt := tm.hasCaskReceipt(short)
	usedForce := force || versionMismatch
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
			return AdoptResult{
				Status:          "failed",
				VersionMismatch: versionMismatch,
				Reason:          runner.CleanActivityLine(fmt.Sprintf("could not replace %s: %v", displayName, err)),
			}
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
			Status:           status,
			UsedForce:        usedForce,
			VersionMismatch:  versionMismatch,
			InstalledVersion: versions.installed(),
			CaskVersion:      versions.cask,
			RolledBack:       rolledBack,
			Reason:           runner.CleanActivityLine(reason),
			ErrorTriage:      tri,
		}
	}

	var warnings []string
	if usedForce {
		var unverified bool
		var err error
		warnings, unverified, err = tm.verifyReplacement(ctx, resolvedPath, beforeSig)
		if err != nil {
			if unverified {
				if rbRec != nil {
					rbRec.Error = err.Error()
					_ = tm.Store.SaveRollback(rbRec)
				}
				return AdoptResult{
					Status:          "failed",
					UsedForce:       true,
					VersionMismatch: versionMismatch,
					Reason:          runner.CleanActivityLine(fmt.Sprintf("%sCould not verify replacement: %v", receiptWarning(), err)),
				}
			}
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
		rbRec.NewReceipt = !hadReceipt && tm.hasCaskReceipt(short)
		if rbRec.NewReceipt && versions.cask != "" {
			rbRec.NewVer = versions.cask // names the Caskroom directory brew wrote
		}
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
		if tm.LookupCask != nil {
			if oldApp == "" {
				if m, ok := tm.LookupCask(oldShort); ok {
					oldApp = m.AppName
				}
			}
			if newApp == "" {
				if m, ok := tm.LookupCask(newShort); ok {
					newApp = m.AppName
				}
			}
		}
		if oldApp != "" {
			if err := checkOldApp(); err != nil {
				return MigrateResult{Err: err}
			}
			if path, ok := appSys.ResolveBundle(tm.BrewPrefix, oldShort, oldApp, "", ""); ok {
				oldAppPath, oldAppDir = path, filepath.Dir(path)
			}
		}
		if oldAppPath != "" && tm.ValidateCask != nil {
			if err := tm.ValidateCask(req.OldPkg, oldAppPath); err != nil {
				return MigrateResult{Err: err}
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
		if _, unverified, err := tm.verifyReplacement(ctx, oldAppPath, beforeSig); err != nil {
			if unverified {
				rbRec.Error = err.Error()
				_ = tm.Store.SaveRollback(rbRec)
				return MigrateResult{Err: fmt.Errorf("%scould not verify replacement %s: %w", receiptWarning(), req.Replacement, err)}
			}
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
