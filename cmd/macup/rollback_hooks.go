package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type rollbackHookSet struct {
	Before      engine.PkgBeforeHook
	After       engine.PkgAfterHook
	RolledBack  func() []string
	HadMutation func() bool
}

type caskIntentState struct {
	rec       *state.RollbackRecord
	shortTok  string
	appDir    string
	appPath   string
	beforeSig automate.AppSigInfo
}

// brewShortToken extracts the Cellar/Caskroom directory name from a possibly tapped
// Homebrew identifier (e.g. "supabase/tap/supabase" -> "supabase").
func brewShortToken(name string) string {
	s := strings.TrimSpace(name)
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	return s
}

func safeRemoveRollbackBackup(backupPath, rollbacksDir string) {
	if backupPath == "" || rollbacksDir == "" {
		return
	}
	cleanBase, err1 := filepath.Abs(rollbacksDir)
	cleanTarget, err2 := filepath.Abs(backupPath)
	if err1 != nil || err2 != nil {
		return
	}
	if !strings.HasPrefix(cleanTarget, cleanBase+string(filepath.Separator)) {
		return
	}
	_ = os.RemoveAll(cleanTarget)
}

// buildRollbackHooks returns shared pre/post upgrade hooks for both interactive `macup`
// and autonomous `macup daemon` smart-apply runs:
//   - Formulae: Cellar intent capture (tapped-formula safe), VerifyFormula (Mach-O + LC_RPATH +
//     smoke + linkage), serialized offline Homebrew 7 Cellar rollback & 3-strike quarantine on failure.
//   - Pure-.app casks: --appdir / /Applications / ~/Applications resolution, TCC-free
//     TeamIdentifier + BundleID capture, APFS CoW backup, VerifyCaskWithIdentity, and
//     instant CoW auto-rollback + quarantine on signature/TeamID/health regression.
//
// When ds is nil (interactive runs), strikes are persisted directly via store.UpdateDaemonState
// so concurrent steps writing CustomStepLastRun are never clobbered.
func buildRollbackHooks(
	cfg *config.Config,
	store *state.Store,
	execRunner runner.Runner,
	brew *providers.BrewEnv,
	ds *state.DaemonState,
) rollbackHookSet {
	return buildRollbackHooksEx(cfg, store, execRunner, brew, ds, false)
}

func buildRollbackHooksEx(
	cfg *config.Config,
	store *state.Store,
	execRunner runner.Runner,
	brew *providers.BrewEnv,
	ds *state.DaemonState,
	trustTeamID bool,
) rollbackHookSet {
	var (
		mu             sync.Mutex
		rbMu           sync.Mutex // serializes brew unlink/link/pin rollback mutations across concurrent verify workers
		formulaIntents = make(map[string]*state.RollbackRecord)
		caskIntents    = make(map[string]*caskIntentState)
		rolledBack     []string
		mutatedDS      bool
	)

	retention := 7
	if cfg != nil && cfg.Schedule.RollbackRetentionDays > 0 {
		retention = cfg.Schedule.RollbackRetentionDays
	}

	recordStrike := func(key, badVer, reason string, immediate bool) {
		now := time.Now()
		if ds != nil {
			mu.Lock()
			ds.RecordStrike(key, badVer, reason, immediate, now)
			mutatedDS = true
			mu.Unlock()
			return
		}
		if store != nil {
			_ = store.UpdateDaemonState(func(cur *state.DaemonState) {
				cur.RecordStrike(key, badVer, reason, immediate, now)
			})
			mu.Lock()
			mutatedDS = true
			mu.Unlock()
		}
	}

	clearQuarantine := func(key string) {
		if ds != nil {
			mu.Lock()
			if ds.ClearQuarantine(key) {
				mutatedDS = true
			}
			mu.Unlock()
			return
		}
		if store != nil {
			_ = store.UpdateDaemonState(func(cur *state.DaemonState) {
				cur.ClearQuarantine(key)
			})
		}
	}

	beforeHook := func(ctx context.Context, kind, name, oldVer, newVer string) error {
		if store == nil || brew == nil {
			return nil
		}
		short := brewShortToken(name)
		if short == "" {
			return nil
		}
		switch kind {
		case "formula":
			rec, err := automate.CaptureFormulaIntent(store, brew.Prefix, short, newVer, retention, time.Now())
			if err == nil && rec != nil {
				mu.Lock()
				formulaIntents[name] = rec
				mu.Unlock()
			}
			return nil

		case "cask":
			cat := providers.LoadBrew7Catalog()
			if cat != nil {
				if meta, ok := cat.Casks[short]; ok && (meta.NeedsSudo || !meta.PureAppSafe) {
					return nil
				}
			}
			appName := providers.FirstCaskAppName(cat, brew, short)
			if appName == "" {
				return nil
			}
			appDir, appPath := automate.ResolveInstalledCaskPath(brew.Prefix, short, appName, "")
			if appPath == "" {
				return nil
			}
			if ok, _ := automate.IsCaskSafeForCoWBackup(appPath, store.RollbacksDir()); !ok {
				return nil
			}
			beforeSig := automate.InspectAppSignature(ctx, execRunner, appPath)
			rec, err := automate.BackupCaskCoW(ctx, execRunner, store, brew.Prefix, short, appPath, oldVer, newVer, retention, time.Now())
			if err != nil {
				return err
			}
			if rec != nil {
				rec.TeamIDBefore = beforeSig.TeamID
				rec.BundleIDBefore = beforeSig.BundleID
				_ = store.SaveRollback(rec)
			}
			mu.Lock()
			caskIntents[name] = &caskIntentState{
				rec:       rec,
				shortTok:  short,
				appDir:    appDir,
				appPath:   appPath,
				beforeSig: beforeSig,
			}
			mu.Unlock()
			return nil
		}
		return nil
	}

	afterHook := func(ctx context.Context, kind, name, oldVer, newVer string, upgradeOK bool) (bool, string) {
		if store == nil || brew == nil {
			return false, ""
		}
		short := brewShortToken(name)
		switch kind {
		case "formula":
			mu.Lock()
			rec := formulaIntents[name]
			delete(formulaIntents, name)
			mu.Unlock()

			if !upgradeOK {
				if rec != nil {
					_ = os.Remove(store.RollbackPath(rec.ID))
				}
				if !engine.IsTransientFailure(ctx) {
					recordStrike(state.RuleKey("formula", name), newVer, "upgrade failed", false)
				}
				return false, ""
			}
			actualVer := automate.DetectCurrentFormulaVersion(brew.Prefix, short)
			if actualVer == "" {
				actualVer = newVer
			}
			if rec != nil && actualVer != "" {
				rec.NewVer = actualVer
			}
			v := automate.VerifyFormula(ctx, execRunner, brew.Prefix, brew.Bin, short, actualVer)
			if v.HardFailure {
				var rbErr error
				if rec != nil {
					rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
					rbMu.Lock()
					rbErr = automate.RollbackFormula(rbCtx, execRunner, store, brew.Prefix, brew.Bin, rec, true)
					rbMu.Unlock()
					rbCancel()
					if rbErr != nil {
						rec.Status = "failed"
						rec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
					} else {
						rec.Error = v.FailureReason
					}
					_ = store.SaveRollback(rec)
				}
				recordStrike(state.RuleKey("formula", name), newVer, v.FailureReason, true)
				if rec == nil || rbErr != nil {
					if rbErr != nil {
						return true, fmt.Sprintf("%s (auto-rollback failed: %v — manual restore required)", v.FailureReason, rbErr)
					}
					return true, fmt.Sprintf("%s (no prior keg available for auto-rollback)", v.FailureReason)
				}
				mu.Lock()
				rolledBack = append(rolledBack, name)
				mu.Unlock()
				return true, v.FailureReason + " — rolled back to " + rec.OldVer
			}
			if rec != nil {
				_ = automate.MarkRollbackActive(store, rec)
			}
			return false, ""

		case "cask":
			mu.Lock()
			st := caskIntents[name]
			delete(caskIntents, name)
			mu.Unlock()
			if st == nil || st.rec == nil {
				if upgradeOK && execRunner != nil {
					if appName := providers.FirstCaskAppName(providers.LoadBrew7Catalog(), brew, short); appName != "" {
						if _, appPath := automate.ResolveInstalledCaskPath(brew.Prefix, short, appName, ""); appPath != "" {
							automate.RefreshLaunchServices(ctx, execRunner, appPath)
						}
					}
				}
				if !upgradeOK && !engine.IsTransientFailure(ctx) {
					recordStrike(state.RuleKey("cask", name), newVer, "upgrade failed", false)
				}
				return false, ""
			}

			beforeSig := st.beforeSig
			if trustTeamID {
				beforeSig.TeamID = ""
			}
			v := automate.VerifyCaskWithIdentity(ctx, execRunner, st.appPath, beforeSig)
			if v.HardFailure {
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
				rbMu.Lock()
				rbErr := automate.RollbackCask(rbCtx, execRunner, store, brew.Prefix, st.appDir, st.rec, true)
				rbMu.Unlock()
				rbCancel()
				st.rec.TeamIDAfter = v.AfterSig.TeamID
				st.rec.BundleIDAfter = v.AfterSig.BundleID
				if rbErr != nil {
					st.rec.Status = "failed"
					st.rec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
				} else {
					st.rec.Error = v.FailureReason
				}
				_ = store.SaveRollback(st.rec)
				recordStrike(state.RuleKey("cask", name), newVer, v.FailureReason, true)
				if rbErr != nil {
					return true, fmt.Sprintf("%s (APFS CoW rollback failed: %v — manual restore required)", v.FailureReason, rbErr)
				}
				mu.Lock()
				rolledBack = append(rolledBack, name)
				mu.Unlock()
				if upgradeOK && v.TeamIDMismatch {
					return true, fmt.Sprintf("%s — rolled back to %s via APFS CoW; quarantined %s", v.FailureReason, oldVer, newVer)
				}
				return true, v.FailureReason + " — rolled back via APFS CoW"
			}
			if !upgradeOK {
				// Clean upgrade failure without app corruption: remove unused CoW backup & intent.
				safeRemoveRollbackBackup(st.rec.BackupPath, store.RollbacksDir())
				_ = os.Remove(store.RollbackPath(st.rec.ID))
				if !engine.IsTransientFailure(ctx) {
					recordStrike(state.RuleKey("cask", name), newVer, "upgrade failed", false)
				}
				return false, ""
			}
			_ = automate.MarkRollbackActive(store, st.rec)
			automate.RefreshLaunchServices(ctx, execRunner, st.appPath)
			if trustTeamID {
				clearQuarantine(state.RuleKey("cask", name))
			}
			return false, ""
		}
		return false, ""
	}

	return rollbackHookSet{
		Before: beforeHook,
		After:  afterHook,
		RolledBack: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), rolledBack...)
		},
		HadMutation: func() bool {
			mu.Lock()
			defer mu.Unlock()
			return mutatedDS
		},
	}
}
