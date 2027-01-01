package automate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type txMockRunner struct {
	runFn func(ctx context.Context, spec runner.CmdSpec) runner.Result
}

func (m *txMockRunner) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }
func (m *txMockRunner) BaseEnv() []string                    { return nil }
func (m *txMockRunner) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if m.runFn != nil {
		return m.runFn(ctx, spec)
	}
	return runner.Result{ExitCode: 0}
}

func writeTxTestApp(t *testing.T, appPath, execName, bundleID, ver string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(appPath, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>` + execName + `</string>
  <key>CFBundleIdentifier</key><string>` + bundleID + `</string>
  <key>CFBundleShortVersionString</key><string>` + ver + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(plistBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", execName), []byte("#!/bin/sh\necho "+ver+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func realCopyRunner(override func(ctx context.Context, spec runner.CmdSpec) (runner.Result, bool)) *txMockRunner {
	realExec := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})
	return &txMockRunner{runFn: func(ctx context.Context, spec runner.CmdSpec) runner.Result {
		if override != nil {
			if res, handled := override(ctx, spec); handled {
				return res
			}
		}
		if spec.Name == "/bin/cp" {
			return realExec.Run(ctx, spec)
		}
		if spec.Name == "/bin/ps" {
			return runner.Result{ExitCode: 0, Output: ""}
		}
		return runner.Result{ExitCode: 0}
	}}
}

func TestTxManagerCtrlCSafetyZeroStrikesAndCorruptedCaskRestore(t *testing.T) {
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	brewPrefix := filepath.Join(tmp, "brew")
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	writeTxTestApp(t, appPath, "DemoApp", "com.example.demo", "1.0.0")
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "demoapp", "1.0.0", "DemoApp.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	var codesignCalls int
	r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/usr/bin/codesign" {
			codesignCalls++
			return runner.Result{ExitCode: 0, Output: "TeamIdentifier=TEAM123\nIdentifier=com.example.demo\n"}, true
		}
		return runner.Result{}, false
	})

	ds := state.NewDaemonState()
	tx := &TxManager{
		Store:         store,
		Runner:        r,
		BrewPrefix:    brewPrefix,
		BrewBin:       "/fake/brew",
		RetentionDays: 7,
		DaemonState:   ds,
	}

	// 1. Formula: canceled mid-upgrade skips VerifyFormula (even though 1.7.2 keg doesn't exist) and records 0 strikes.
	fCtx, fCancel := context.WithCancel(context.Background())
	fRes := tx.UpgradeFormulae(fCtx, FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "jq", OldVer: "1.7.1", NewVer: "1.7.2"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			fCancel()
			return "", 0, false
		},
	})
	if len(fRes.Outcomes) != 1 || fRes.Outcomes[0].Upgraded || fRes.Outcomes[0].RolledBack {
		t.Fatalf("expected canceled formula upgrade to skip verify without upgrade/rollback, got %+v", fRes.Outcomes)
	}
	if q := ds.Quarantine[state.RuleKey("formula", "jq")]; q.FailCount != 0 {
		t.Fatalf("expected 0 quarantine strikes on Ctrl+C formula cancel, got %+v", q)
	}

	// 2. Cask: Ctrl+C after corrupting .app skips VerifyCaskWithIdentity (0 strikes) AND restores intact bundle via WithoutCancel!
	codesignCalls = 0
	cCtx, cCancel := context.WithCancel(context.Background())
	cRes := tx.UpgradeCask(cCtx, CaskUpgradeReq{
		Token:   "demoapp",
		AppName: "DemoApp.app",
		OldVer:  "1.0.0",
		NewVer:  "2.0.0",
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			_ = os.Remove(filepath.Join(appPath, "Contents", "Info.plist"))
			cCancel()
			return "interrupted", 130, false
		},
	})
	if !cRes.RolledBack {
		t.Fatalf("expected Ctrl+C mid-upgrade with corrupted .app to restore via WithoutCancel, got %+v", cRes)
	}
	if !IsAppBundleIntact(appPath) {
		t.Fatal("expected DemoApp.app to be restored intact after Ctrl+C CoW rollback")
	}
	if q := ds.Quarantine[state.RuleKey("cask", "demoapp")]; q.FailCount != 0 {
		t.Fatalf("expected 0 quarantine strikes on Ctrl+C cask cancel, got %+v", q)
	}
	// Pre-upgrade InspectAppSignature calls codesign once (-dv) and spctl; post-upgrade verify must NOT run.
	if codesignCalls > 2 {
		t.Fatalf("expected post-upgrade codesign verification skipped on canceled ctx, got %d calls", codesignCalls)
	}
}

func TestTxManagerRollbackWorksOnCanceledContextAndSnoozes(t *testing.T) {
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	brewPrefix := filepath.Join(tmp, "brew")
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	writeTxTestApp(t, appPath, "DemoApp", "com.example.demo", "1.0.0")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	r := realCopyRunner(nil)
	rec, err := BackupCaskCoW(context.Background(), r, store, brewPrefix, "demoapp", appPath, "1.0.0", "2.0.0", 7, time.Now())
	if err != nil {
		t.Fatalf("BackupCaskCoW failed: %v", err)
	}
	if err := MarkRollbackActive(store, rec); err != nil {
		t.Fatal(err)
	}
	// Simulate broken v2.0.0, existing plan.json, and pending.json listing demoapp 2.0.0.
	writeTxTestApp(t, appPath, "DemoApp", "com.example.demo", "2.0.0")
	if err := store.SavePlan(&state.PrefetchPlan{SchemaVersion: 1, GeneratedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt:     time.Now(),
		TotalPending:  1,
		OutdatedCasks: []string{"demoapp"},
		Entries:       []state.PendingEntry{{Kind: "cask", Name: "demoapp", OldVer: "1.0.0", Version: "2.0.0"}},
	}); err != nil {
		t.Fatal(err)
	}

	tx := &TxManager{
		Store:         store,
		Runner:        r,
		BrewPrefix:    brewPrefix,
		BrewBin:       "/fake/brew",
		RetentionDays: 7,
	}

	// Pass an ALREADY-canceled caller context to prove Rollback uses WithoutCancel(ctx).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	rbRes := tx.Rollback(canceledCtx, RollbackReq{
		Record:     rec,
		SnoozeCask: true,
	})
	if rbRes.Err != nil {
		t.Fatalf("expected TxManager.Rollback to succeed under canceled ctx, got: %v", rbRes.Err)
	}
	if !rbRes.SnoozedCask {
		t.Fatal("expected TxManager.Rollback to snooze rolled-back cask version")
	}
	data, err := os.ReadFile(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil || !strings.Contains(string(data), "1.0.0") {
		t.Fatalf("expected Info.plist restored to 1.0.0, got err=%v body=%q", err, string(data))
	}
	if _, err := store.LoadPlan(); !os.IsNotExist(err) {
		t.Fatalf("expected plan.json invalidated on rollback, err=%v", err)
	}
	rules, err := store.LoadRules()
	if err != nil || !rules.IsSnoozed(state.RuleKey("cask", "demoapp"), "2.0.0", time.Now()) {
		t.Fatalf("expected demoapp 2.0.0 snoozed in rules.json, err=%v rules=%+v", err, rules)
	}
	pf, err := store.LoadPending()
	if err != nil || pf == nil || pf.LastRollbackNote != "demoapp restored to 1.0.0" || pf.SnoozedCount != 1 || pf.TotalPending != 0 {
		t.Fatalf("expected pending.json updated on rollback (snoozed=1 pending=0), err=%v pf=%+v", err, pf)
	}
}

func TestTxManagerMigrateSameAppPartialUninstallRestoresViaIsAppBundleIntact(t *testing.T) {
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	brewPrefix := filepath.Join(tmp, "brew")
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "SharedApp.app")
	writeTxTestApp(t, appPath, "SharedApp", "com.example.shared", "1.0.0")
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "old-cask", "1.0.0", "SharedApp.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	tx := &TxManager{
		Store:         store,
		Runner:        realCopyRunner(nil),
		BrewPrefix:    brewPrefix,
		BrewBin:       "/fake/brew",
		RetentionDays: 7,
	}

	// Case 1: uninstall fails AFTER removing CFBundleExecutable (leaving dir + Info.plist behind).
	// IsAppBundleIntact must detect the missing executable and restore the full intact bundle!
	res := tx.Migrate(context.Background(), MigrateReq{
		Kind:        "cask",
		OldPkg:      "old-cask",
		Replacement: "new-cask",
		OldAppName:  "SharedApp.app",
		NewAppName:  "SharedApp.app",
		BrewExec: func(_ context.Context, args, _ []string) (string, int, bool) {
			if len(args) > 0 && args[0] == "uninstall" {
				_ = os.Remove(filepath.Join(appPath, "Contents", "MacOS", "SharedApp"))
				return "Error: partial uninstall failure", 1, false
			}
			return "", 0, false
		},
	})
	if res.Migrated || !res.RolledBack {
		t.Fatalf("expected partial-uninstall failure to trigger CoW rollback, got %+v", res)
	}
	if !IsAppBundleIntact(appPath) {
		t.Fatal("expected SharedApp.app CFBundleExecutable restored intact after partial uninstall failure")
	}

	// Case 2: uninstall removes app cleanly, then replacement install fails -> restores via CoW.
	res2 := tx.Migrate(context.Background(), MigrateReq{
		Kind:        "cask",
		OldPkg:      "old-cask",
		Replacement: "new-cask",
		OldAppName:  "SharedApp.app",
		NewAppName:  "SharedApp.app",
		BrewExec: func(_ context.Context, args, _ []string) (string, int, bool) {
			if len(args) > 0 && args[0] == "uninstall" {
				_ = os.RemoveAll(appPath)
				return "", 0, false
			}
			return "Error: SHA256 mismatch", 1, false
		},
	})
	if res2.Migrated || !res2.RolledBack || !IsAppBundleIntact(appPath) {
		t.Fatalf("expected replacement install failure to restore SharedApp.app via CoW, got %+v", res2)
	}
}

func TestTxManagerUpgradeCaskCoWContractTeamIDPersistOnDiskSkipAndGreedy(t *testing.T) {
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	brewPrefix := filepath.Join(tmp, "brew")
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	writeTxTestApp(t, appPath, "DemoApp", "com.example.demo", "1.0.0")
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "demoapp", "1.0.0", "DemoApp.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	t.Run("RequireCoWBackup_false_warns_on_ErrCoWUnavailable_but_aborts_on_ENOSPC", func(t *testing.T) {
		// 1. Cross-volume ErrCoWUnavailable with RequireCoWBackup=false -> warn & proceed.
		var warnings []string
		var gotArgs []string
		txWarn := &TxManager{
			Store:         store,
			Runner:        realCopyRunner(nil),
			BrewPrefix:    brewPrefix,
			BrewBin:       "/fake/brew",
			RetentionDays: 7,
			GreedyCasks:   "all",
			statfs: func(p string, st *syscall.Statfs_t) error {
				st.Fstypename = [16]int8{'a', 'p', 'f', 's'}
				st.Bavail = 1000000
				st.Bsize = 4096
				if strings.Contains(p, "Applications") {
					st.Fsid = syscall.Fsid{Val: [2]int32{1, 1}}
				} else {
					st.Fsid = syscall.Fsid{Val: [2]int32{2, 2}}
				}
				return nil
			},
		}
		res := txWarn.UpgradeCask(context.Background(), CaskUpgradeReq{
			Token:            "demoapp",
			AppName:          "DemoApp.app",
			OldVer:           "1.0.0",
			NewVer:           "2.0.0",
			Greedy:           true,
			RequireCoWBackup: false,
			OnWarning:        func(msg string) { warnings = append(warnings, msg) },
			BrewExec: func(_ context.Context, args, _ []string) (string, int, bool) {
				gotArgs = append([]string(nil), args...)
				return "", 0, false
			},
		})
		if !res.Upgraded {
			t.Fatalf("expected upgrade to proceed when CoW unavailable & RequireCoWBackup=false, got %+v", res)
		}
		if !res.NoRecord {
			t.Fatalf("a snapshot that was wanted and not taken must be reported: %+v", res)
		}
		if !slices.Contains(gotArgs, "--greedy") {
			t.Fatalf("expected GreedyCasks=all to pass --greedy, got args=%v", gotArgs)
		}

		// 2. Hard ENOSPC on /bin/cp MUST abort even when RequireCoWBackup=false!
		ds := state.NewDaemonState()
		brewCalled := false
		txEnospc := &TxManager{
			Store:         store,
			BrewPrefix:    brewPrefix,
			BrewBin:       "/fake/brew",
			RetentionDays: 7,
			DaemonState:   ds,
			Runner: &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
				if spec.Name == "/bin/cp" {
					return runner.Result{ExitCode: 1, Output: "cp: No space left on device"}
				}
				return runner.Result{ExitCode: 0}
			}},
		}
		res2 := txEnospc.UpgradeCask(context.Background(), CaskUpgradeReq{
			Token:            "demoapp",
			AppName:          "DemoApp.app",
			OldVer:           "1.0.0",
			NewVer:           "2.0.0",
			RequireCoWBackup: false,
			BrewExec: func(context.Context, []string, []string) (string, int, bool) {
				brewCalled = true
				return "", 0, false
			},
		})
		if res2.Upgraded || brewCalled || res2.Err == nil {
			t.Fatalf("expected ENOSPC during CoW backup to abort BEFORE running brew; brewCalled=%v res=%+v", brewCalled, res2)
		}
		if q := ds.Quarantine[state.RuleKey("cask", "demoapp")]; q.FailCount != 1 {
			t.Fatalf("expected ENOSPC backup abort to record 1 strike, got %+v", q)
		}
	})

	t.Run("persists_TeamIDBefore_before_brew_and_skips_on_disk_newer", func(t *testing.T) {
		var savedBeforeTeam, savedBeforeBundle string
		r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
			if spec.Name == "/usr/bin/codesign" && len(spec.Args) > 0 && spec.Args[0] == "-dv" {
				return runner.Result{ExitCode: 0, Output: "TeamIdentifier=TEAMXYZ789\nIdentifier=com.example.demo\n"}, true
			}
			return runner.Result{}, false
		})
		tx := &TxManager{
			Store:         store,
			Runner:        r,
			BrewPrefix:    brewPrefix,
			BrewBin:       "/fake/brew",
			RetentionDays: 7,
			GreedyCasks:   "none",
		}
		var gotArgs []string
		res := tx.UpgradeCask(context.Background(), CaskUpgradeReq{
			Token:   "demoapp",
			AppName: "DemoApp.app",
			OldVer:  "1.0.0",
			NewVer:  "1.1.0",
			Greedy:  true,
			BrewExec: func(_ context.Context, args, _ []string) (string, int, bool) {
				gotArgs = append([]string(nil), args...)
				for _, rb := range store.ListRollbacks() {
					if rb.Name == "demoapp" && rb.Status == "intent" {
						savedBeforeTeam = rb.TeamIDBefore
						savedBeforeBundle = rb.BundleIDBefore
					}
				}
				return "", 0, false
			},
		})
		if !res.Upgraded {
			t.Fatalf("expected upgrade to succeed, got %+v", res)
		}
		if savedBeforeTeam != "TEAMXYZ789" || savedBeforeBundle != "com.example.demo" {
			t.Fatalf("expected TeamIDBefore/BundleIDBefore persisted BEFORE brew ran, got team=%q bundle=%q", savedBeforeTeam, savedBeforeBundle)
		}
		if slices.Contains(gotArgs, "--greedy") || slices.Contains(gotArgs, "--greedy-auto-updates") {
			t.Fatalf("expected GreedyCasks=none to omit greedy flags, got %v", gotArgs)
		}

		// On-disk version >= target skips without invoking brew and evicts staged entry.
		writeTxTestApp(t, appPath, "DemoApp", "com.example.demo", "3.0.0")
		ds := state.NewDaemonState()
		ds.StagedCasks["demoapp"] = state.StagedCask{Token: "demoapp", NewVer: "2.0.0"}
		tx.DaemonState = ds
		brewRan := false
		skipRes := tx.UpgradeCask(context.Background(), CaskUpgradeReq{
			Token:              "demoapp",
			AppName:            "DemoApp.app",
			OldVer:             "1.0.0",
			NewVer:             "2.0.0",
			CheckOnDiskVersion: true,
			EvictStaged:        true,
			BrewExec: func(context.Context, []string, []string) (string, int, bool) {
				brewRan = true
				return "", 0, false
			},
		})
		if !skipRes.SkippedOnDisk || brewRan {
			t.Fatalf("expected CheckOnDiskVersion to skip without calling brew, brewRan=%v res=%+v", brewRan, skipRes)
		}
		if _, stillStaged := ds.StagedCasks["demoapp"]; stillStaged {
			t.Fatal("expected staged cask evicted when on-disk version is already >= target")
		}
	})
}

func TestTxManagerAdoptCaskCoWBackupAndSignatureRollback(t *testing.T) {
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	brewPrefix := filepath.Join(tmp, "brew")
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "VendorApp.app")
	writeTxTestApp(t, appPath, "VendorApp", "com.example.vendor", "1.0.0")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	phase := "before"
	r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/usr/bin/codesign" && len(spec.Args) > 0 && spec.Args[0] == "-dv" {
			if phase == "before" {
				return runner.Result{ExitCode: 0, Output: "TeamIdentifier=OLDTEAM11\nIdentifier=com.example.vendor\n"}, true
			}
			return runner.Result{ExitCode: 0, Output: "TeamIdentifier=EVILTEAM9\nIdentifier=com.example.vendor\n"}, true
		}
		return runner.Result{}, false
	})

	tx := &TxManager{
		Store:         store,
		Runner:        r,
		BrewPrefix:    brewPrefix,
		BrewBin:       "/fake/brew",
		RetentionDays: 7,
		LookupCask:    func(string) (CaskMeta, bool) { return CaskMeta{Version: "2.0.0"}, true },
	}

	// SmartVersionMismatchRetry: --adopt hits bundle short version mismatch -> retries --force with CoW backup ->
	// post-adopt signature detects TeamID hijack -> automatically restores original v1.0.0 app via CoW!
	var calls []string
	res := tx.AdoptCask(context.Background(), AdoptReq{
		Token:                     "vendorapp",
		AppName:                   "VendorApp",
		AppPath:                   appPath,
		Force:                     false,
		SmartVersionMismatchRetry: true,
		BrewExec: func(_ context.Context, args, _ []string) (string, int, bool) {
			calls = append(calls, strings.Join(args, " "))
			if slices.Contains(args, "--adopt") {
				return "Error: bundle short version differs", 1, false
			}
			writeTxTestApp(t, appPath, "VendorApp", "com.example.vendor", "2.0.0")
			phase = "after"
			return "", 0, false
		},
	})
	if res.Status != "failed" || !res.UsedForce || !res.VersionMismatch || !res.RolledBack {
		t.Fatalf("expected hijacked --force adopt to fail and auto-restore via CoW, got %+v (calls=%v)", res, calls)
	}
	raw, err := os.ReadFile(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil || !strings.Contains(string(raw), "1.0.0") {
		t.Fatalf("expected original v1.0.0 bundle restored after adopt rollback, err=%v plist=%q", err, string(raw))
	}
}

func TestProtectedRollbackFormulaeTapStripAndFailedPruning(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	now := time.Now()

	// Tap-qualified formula must protect BOTH full and short token.
	if err := store.SaveRollback(&state.RollbackRecord{
		ID:        "rb-tap-formula",
		Timestamp: now,
		ExpiresAt: now.Add(24 * time.Hour),
		Kind:      "formula",
		Name:      "homebrew/core/jq",
		Status:    "active",
	}); err != nil {
		t.Fatal(err)
	}
	protected := store.ProtectedRollbackFormulae(now)
	if !protected["homebrew/core/jq"] || !protected["jq"] {
		t.Fatalf("expected tap-stripped and full formula protected, got %+v", protected)
	}

	// Expired "failed" rollback whose backup path still exists MUST NOT be pruned!
	failedBackup := filepath.Join(store.RollbacksDir(), "cow-failed-app")
	if err := os.MkdirAll(failedBackup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(&state.RollbackRecord{
		ID:         "rb-failed-intact",
		Timestamp:  now.Add(-48 * time.Hour),
		ExpiresAt:  now.Add(-24 * time.Hour),
		Kind:       "cask",
		Name:       "brokenapp",
		BackupPath: failedBackup,
		Status:     "failed",
	}); err != nil {
		t.Fatal(err)
	}
	// Expired "active" rollback MUST be pruned.
	expiredBackup := filepath.Join(store.RollbacksDir(), "cow-expired-app")
	if err := os.MkdirAll(expiredBackup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(&state.RollbackRecord{
		ID:         "rb-expired-active",
		Timestamp:  now.Add(-48 * time.Hour),
		ExpiresAt:  now.Add(-24 * time.Hour),
		Kind:       "cask",
		Name:       "oldapp",
		BackupPath: expiredBackup,
		Status:     "active",
	}); err != nil {
		t.Fatal(err)
	}

	pruned := store.PruneExpiredRollbacks(now)
	if pruned != 1 {
		t.Fatalf("expected exactly 1 expired active rollback pruned, got %d", pruned)
	}
	if _, err := os.Stat(failedBackup); err != nil {
		t.Fatalf("expected intact failed rollback backup to survive pruning, err=%v", err)
	}
	if _, err := os.Stat(expiredBackup); !os.IsNotExist(err) {
		t.Fatalf("expected expired active backup removed, err=%v", err)
	}
	// Verify valid JSON remains for rb-failed-intact.
	raw, err := os.ReadFile(store.RollbackPath("rb-failed-intact"))
	if err != nil {
		t.Fatalf("expected rb-failed-intact manifest preserved, err=%v", err)
	}
	var chk state.RollbackRecord
	if err := json.Unmarshal(raw, &chk); err != nil || chk.Status != "failed" {
		t.Fatalf("unexpected preserved record: err=%v rec=%+v", err, chk)
	}
}
