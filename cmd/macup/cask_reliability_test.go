package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func writeMinimalTestBundle(t *testing.T, appPath, execName, bundleID, ver string) {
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
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", execName), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveAdoptAppDirPreservesCustomAndUserApplications(t *testing.T) {
	t.Setenv("HOMEBREW_CASK_OPTS", "")
	tmp := evalTempDir(t)
	userApps := filepath.Join(tmp, "Applications")
	plexPath := filepath.Join(userApps, "Plex Media Server.app")
	writeMinimalTestBundle(t, plexPath, "Plex", "com.plexapp.plexmediaserver", "1.43.6")

	// Bundle in ~/Applications (outside default /Applications) MUST pass --appdir=<userApps>.
	sys := automate.DefaultMacAppSystem(nil)
	resolved, flag := sys.ResolveAdoptAppDir("Plex Media Server", plexPath)
	if resolved != plexPath {
		t.Fatalf("expected resolved %q, got %q", plexPath, resolved)
	}
	if flag != "--appdir="+userApps {
		t.Fatalf("expected --appdir=%s, got %q", userApps, flag)
	}

	// When HOMEBREW_CASK_OPTS already points at userApps, --appdir flag is omitted.
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+userApps)
	_, flagDefault := sys.ResolveAdoptAppDir("Plex Media Server", plexPath)
	if flagDefault != "" {
		t.Fatalf("expected empty --appdir flag when already in HOMEBREW_CASK_OPTS appdir, got %q", flagDefault)
	}

	// Subfolder under userApps still passes its exact parent directory.
	subDir := filepath.Join(userApps, "Utilities")
	subApp := filepath.Join(subDir, "Helper.app")
	writeMinimalTestBundle(t, subApp, "Helper", "com.example.helper", "1.0")
	_, subFlag := sys.ResolveAdoptAppDir("Helper", subApp)
	if subFlag != "--appdir="+subDir {
		t.Fatalf("expected --appdir=%s for subfolder bundle, got %q", subDir, subFlag)
	}
}

func TestQuitAppAndVerifyFailsClosedOnSquirrelAlternatePath(t *testing.T) {
	tmp := evalTempDir(t)
	discordApp := filepath.Join(tmp, "Discord.app")
	writeMinimalTestBundle(t, discordApp, "Discord", "com.hnc.Discord", "0.0.424")
	sys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.psComm = func(context.Context) (string, error) {
			return "/Users/test/Library/Application Support/discord/app-0.0.424/Discord.app/Contents/MacOS/Discord\n", nil
		}
		ops.psTable = func(context.Context) (string, error) {
			return "9123 1 501 /Users/test/Library/Application Support/discord/app-0.0.424/Discord.app/Contents/MacOS/Discord\n", nil
		}
	})
	var buf bytes.Buffer
	didQuit, exited, reason := sys.QuitAndVerify(context.Background(), "Discord", discordApp, &buf)
	if didQuit || exited {
		t.Fatalf("expected fail-closed (didQuit=false, exited=false) for alternate-path Squirrel process, got didQuit=%v exited=%v reason=%q", didQuit, exited, reason)
	}
	if !strings.Contains(strings.ToLower(reason), "another path") {
		t.Fatalf("expected alternate-path reason, got %q", reason)
	}
}

func TestCollectCachedTargetsResolvesAppNameFromCaskroom(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	brewPrefix := filepath.Join(tmp, "brew")
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "mycask", "1.0", "MyApp.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePlan(&state.PrefetchPlan{
		Fetched: map[string]bool{"cask:mycask": true},
	}); err != nil {
		t.Fatal(err)
	}
	targets := collectCachedTargetsFromStore(store, &providers.BrewEnv{Prefix: brewPrefix})
	if len(targets) != 1 || targets[0].Name != "mycask" || targets[0].AppName != "MyApp" {
		t.Fatalf("expected AppName=MyApp resolved from Caskroom, got %+v", targets)
	}
}

type fakeScriptRunner struct {
	mu    sync.Mutex
	calls []runner.CmdSpec
	fn    func(spec runner.CmdSpec) runner.Result
}

func (f *fakeScriptRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(spec)
	}
	return runner.Result{ExitCode: 0}
}

func (f *fakeScriptRunner) LookPath(name string) (string, error) { return name, nil }
func (f *fakeScriptRunner) BaseEnv() []string                    { return nil }

func TestUpgradeManagedCaskUsesGreedyConfigCoWAndRollsBackCorruptUpgrade(t *testing.T) {
	tmp := evalTempDir(t)
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	writeMinimalTestBundle(t, appPath, "DemoApp", "com.example.demo", "1.0.0")

	brewPrefix := filepath.Join(tmp, "brew")
	crDir := filepath.Join(brewPrefix, "Caskroom", "demoapp", "1.0.0")
	if err := os.MkdirAll(crDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appPath, filepath.Join(crDir, "DemoApp.app")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	// Fake brew script that deletes Info.plist to simulate a broken upgrade!
	brewBin, callsLog := writeFakeBrew(t, `rm -f "`+filepath.Join(appPath, "Contents", "Info.plist")+`"; exit 0`)

	store := state.NewStore(tmp, tmp, 5, 5)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.GreedyCasks = "auto-updates"
	cfg.Schedule.RollbackRetentionDays = 7

	sys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.psComm = func(context.Context) (string, error) { return "", nil }
		ops.psTable = func(context.Context) (string, error) { return "", nil }
	})

	var out bytes.Buffer
	err := upgradeManagedCask(brewUpgradeParams{
		cfg:        cfg,
		store:      store,
		execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		appSys:     sys,
		brew:       &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix},
		neutralDir: tmp,
		env:        []string{"PATH=/usr/bin:/bin"},
		out:        &out,
	}, "demoapp", "DemoApp", "", "")
	if err == nil {
		t.Fatalf("expected upgradeManagedCask to return rollback error when Info.plist is corrupted; out=%s", out.String())
	}
	calls := readFileText(callsLog)
	if !strings.Contains(calls, "ARGS=upgrade --cask --greedy-auto-updates -- demoapp") {
		t.Fatalf("expected --greedy-auto-updates (not hardcoded --greedy), got %q", calls)
	}
	// Original Info.plist must be restored via APFS CoW rollback!
	if _, statErr := os.Stat(filepath.Join(appPath, "Contents", "Info.plist")); statErr != nil {
		t.Fatalf("expected CoW rollback to restore original Info.plist, stat err=%v", statErr)
	}
}

func TestManualRollbackLocksAndAutoSnoozesCask(t *testing.T) {
	tmp := evalTempDir(t)
	store := state.NewStore(tmp, tmp, 5, 5)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.LogDir = tmp

	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	writeMinimalTestBundle(t, appPath, "DemoApp", "com.example.demo", "2.0.0")

	backupDir := filepath.Join(store.RollbacksDir(), "cow-demoapp-1", "DemoApp.app")
	writeMinimalTestBundle(t, backupDir, "DemoApp", "com.example.demo", "1.0.0")

	rec := &state.RollbackRecord{
		ID:         "rb-demoapp-1",
		Timestamp:  time.Now(),
		Kind:       "cask",
		Name:       "demoapp",
		AppName:    "DemoApp.app",
		OldVer:     "1.0.0",
		NewVer:     "2.0.0",
		AppDir:     appsDir,
		BackupPath: filepath.Dir(backupDir),
		Status:     "active",
	}
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePlan(&state.PrefetchPlan{GeneratedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	brew := &providers.BrewEnv{Bin: "/usr/bin/true", Prefix: filepath.Join(tmp, "brew")}
	execR := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})

	// 1. Holding macup.lock MUST block both cmdRollback and rollbackExecCmd.
	lock, err := store.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	if rc := cmdRollback(context.Background(), cfg, store, execR, brew, cliFlags{subcmd: "rollback", plain: true, subArgs: []string{"demoapp"}}); rc == 0 {
		t.Fatalf("expected cmdRollback to fail while macup.lock is held")
	}
	rbRes := &ui.RollbackExecResult{Record: rec}
	rbCmd := &rollbackExecCmd{execActionBase: execActionBase{cfg: cfg, store: store, execRunner: execR, brew: brew}, rec: rec, res: rbRes}
	rbCmd.SetStdout(&bytes.Buffer{})
	_ = rbCmd.Run()
	if rbRes.Err == nil {
		t.Fatalf("expected rollbackExecCmd to fail while macup.lock is held")
	}
	lock.Release()

	// 2. Once unlocked, cmdRollback restores 1.0.0 AND snoozes 2.0.0 in rules.json.
	if rc := cmdRollback(context.Background(), cfg, store, execR, brew, cliFlags{subcmd: "rollback", plain: true, force: true, subArgs: []string{"demoapp"}}); rc != 0 {
		t.Fatalf("expected cmdRollback to succeed once unlocked, got rc=%d", rc)
	}
	rs, err := store.LoadRules()
	if err != nil || !rs.IsSnoozed(state.RuleKey("cask", "demoapp"), "2.0.0", time.Now()) {
		t.Fatalf("expected manual cask rollback to snooze broken version 2.0.0 in rules.json, got %+v (err=%v)", rs, err)
	}
}

func TestMigrateSameAppCaskUninstallsFirstAndRestoresOnInstallFailure(t *testing.T) {
	tmp := evalTempDir(t)
	store := state.NewStore(tmp, tmp, 5, 5)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.Schedule.RollbackRetentionDays = 7

	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "SharedApp.app")
	writeMinimalTestBundle(t, appPath, "SharedApp", "com.example.shared", "1.0.0")

	brewPrefix := filepath.Join(tmp, "brew")
	for _, tok := range []string{"old-shared", "new-shared"} {
		d := filepath.Join(brewPrefix, "Caskroom", tok, "1.0.0")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(appPath, filepath.Join(d, "SharedApp.app")); err != nil {
			t.Fatal(err)
		}
	}

	// Fake brew: uninstall deletes appPath and succeeds; install fails!
	brewBin, callsLog := writeFakeBrew(t, `
if [ "$1" = "uninstall" ]; then
  rm -rf "`+appPath+`"
  exit 0
fi
echo "Error: simulated download failure" >&2
exit 1
`)

	sys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.psComm = func(context.Context) (string, error) { return "", nil }
	})

	res := &ui.MigrateExecResult{OldPkg: "old-shared", Replacement: "new-shared", Kind: "cask"}
	cmd := &migrateExecCmd{
		execActionBase: execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:     sys,
			brew:       &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix},
		},
		oldPkg:      "old-shared",
		replacement: "new-shared",
		pkgKind:     "cask",
		res:         res,
	}
	cmd.SetStdin(strings.NewReader("\n"))
	cmd.SetStdout(&bytes.Buffer{})
	_ = cmd.Run()

	if res.Err == nil || !strings.Contains(res.Err.Error(), "restored") {
		t.Fatalf("expected failure with APFS CoW restore message, got %v", res.Err)
	}
	calls := readFileText(callsLog)
	uninstIdx := strings.Index(calls, "ARGS=uninstall --cask -- old-shared")
	instIdx := strings.Index(calls, "ARGS=install --cask --appdir="+appsDir+" -- new-shared")
	if uninstIdx < 0 || instIdx < 0 || uninstIdx > instIdx {
		t.Fatalf("expected uninstall BEFORE install with --appdir=%s, got:\n%s", appsDir, calls)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "Info.plist")); err != nil {
		t.Fatalf("expected SharedApp.app to be restored from CoW backup after install failure, err=%v", err)
	}
}

func TestBuildRollbackHooksTrustTeamIDOverride(t *testing.T) {
	tmp := evalTempDir(t)
	store := state.NewStore(tmp, tmp, 5, 5)
	cfg := config.Default()
	cfg.StateDir = tmp
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "VendorApp.app")
	writeMinimalTestBundle(t, appPath, "VendorApp", "com.example.vendor", "1.0.0")
	brewPrefix := filepath.Join(tmp, "brew")
	crDir := filepath.Join(brewPrefix, "Caskroom", "vendorapp", "1.0.0")
	if err := os.MkdirAll(crDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appPath, filepath.Join(crDir, "VendorApp.app")); err != nil {
		t.Fatal(err)
	}

	phase := "before"
	fakeR := &fakeScriptRunner{fn: func(spec runner.CmdSpec) runner.Result {
		switch {
		case spec.Name == "/bin/cp":
			// Perform real copy so backup exists for rollback hook.
			return runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}).Run(context.Background(), spec)
		case spec.Name == "/usr/bin/codesign" && len(spec.Args) > 0 && spec.Args[0] == "-dv":
			if phase == "before" {
				return runner.Result{ExitCode: 0, Output: "TeamIdentifier=OLDTEAM123\nIdentifier=com.example.vendor\n"}
			}
			return runner.Result{ExitCode: 0, Output: "TeamIdentifier=NEWTEAM999\nIdentifier=com.example.vendor\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}}

	brew := &providers.BrewEnv{Bin: "/usr/bin/true", Prefix: brewPrefix}
	flipPhaseExec := func(context.Context, []string, []string) (string, int, bool) {
		phase = "after"
		return "", 0, false
	}

	// Default TxManager rejects TeamID change and rolls back.
	phase = "before"
	strict := newCLITxManager(cfg, store, fakeR, nil, brew, nil, false)
	if res := strict.UpgradeCask(context.Background(), automate.CaskUpgradeReq{
		Token: "vendorapp", OldVer: "1.0.0", NewVer: "2.0.0", BrewExec: flipPhaseExec,
	}); !res.RolledBack || !res.TeamIDMismatch {
		t.Fatalf("expected strict TxManager to roll back on TeamID mismatch, got %+v", res)
	}

	// Trust-transfer TxManager allows explicitly user-approved TeamID change!
	phase = "before"
	trust := newCLITxManager(cfg, store, fakeR, nil, brew, nil, true)
	if res := trust.UpgradeCask(context.Background(), automate.CaskUpgradeReq{
		Token: "vendorapp", OldVer: "1.0.0", NewVer: "2.0.0", BrewExec: flipPhaseExec,
	}); res.RolledBack || !res.Upgraded {
		t.Fatalf("expected trustTeamID TxManager to allow vendor transfer, got %+v", res)
	}
}

func TestUpgradeManagedCaskPopulatesVersionsQuarantineAndEvictsStaged(t *testing.T) {
	tmp := evalTempDir(t)
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "DemoApp.app")
	writeMinimalTestBundle(t, appPath, "DemoApp", "com.example.demo", "1.0.0")

	brewPrefix := filepath.Join(tmp, "brew")
	crDir := filepath.Join(brewPrefix, "Caskroom", "demoapp", "1.0.0")
	if err := os.MkdirAll(crDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appPath, filepath.Join(crDir, "DemoApp.app")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	store := state.NewStore(tmp, tmp, 5, 5)
	ds := state.NewDaemonState()
	ds.StagedCasks["demoapp"] = state.StagedCask{Token: "demoapp", AppName: "DemoApp.app", OldVer: "1.0.0", NewVer: "2.0.0", SafeAuto: true}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}

	brewBin, _ := writeFakeBrew(t, `rm -f "`+filepath.Join(appPath, "Contents", "Info.plist")+`"; exit 0`)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.Schedule.RollbackRetentionDays = 7
	sys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.psComm = func(context.Context) (string, error) { return "", nil }
		ops.psTable = func(context.Context) (string, error) { return "", nil }
	})

	var out bytes.Buffer
	err := upgradeManagedCask(brewUpgradeParams{
		cfg:        cfg,
		store:      store,
		execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		appSys:     sys,
		brew:       &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix},
		neutralDir: tmp,
		env:        []string{"PATH=/usr/bin:/bin"},
		out:        &out,
	}, "demoapp", "DemoApp", "", "")
	if err == nil {
		t.Fatalf("expected rollback error on corrupt upgrade")
	}

	afterDS, _ := store.LoadDaemonState()
	if !afterDS.IsQuarantined(state.RuleKey("cask", "demoapp"), "2.0.0") {
		t.Fatalf("expected broken version 2.0.0 to be quarantined (not empty BadVersion ghost quarantine), got %+v", afterDS.Quarantine)
	}
	if _, stillStaged := afterDS.StagedCasks["demoapp"]; stillStaged {
		t.Fatalf("expected rolled-back cask evicted from StagedCasks")
	}
}

func TestCmdRollbackRetriesFailedSnapshotAndProtectsFailedFormulaKeg(t *testing.T) {
	tmp := evalTempDir(t)
	store := state.NewStore(tmp, tmp, 5, 5)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.LogDir = tmp

	// 1. Formula with Status="failed" must remain protected from brew-cleanup.
	if err := store.SaveRollback(&state.RollbackRecord{
		ID:        "rb-jq-failed",
		Timestamp: time.Now(),
		Kind:      "formula",
		Name:      "jq",
		OldVer:    "1.7",
		NewVer:    "1.8",
		Status:    "failed",
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if prot := store.ProtectedRollbackFormulae(time.Now()); !prot["jq"] {
		t.Fatalf("expected failed formula rollback record to remain protected from brew-cleanup, got %+v", prot)
	}

	// 2. Cask with Status="failed" and intact CoW backup must be retryable via cmdRollback.
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "RetryApp.app")
	writeMinimalTestBundle(t, appPath, "RetryApp", "com.example.retry", "2.0.0")
	backupDir := filepath.Join(store.RollbacksDir(), "cow-retryapp-1", "RetryApp.app")
	writeMinimalTestBundle(t, backupDir, "RetryApp", "com.example.retry", "1.0.0")

	if err := store.SaveRollback(&state.RollbackRecord{
		ID:         "rb-retryapp-failed",
		Timestamp:  time.Now(),
		Kind:       "cask",
		Name:       "retryapp",
		AppName:    "RetryApp.app",
		OldVer:     "1.0.0",
		NewVer:     "2.0.0",
		AppDir:     appsDir,
		BackupPath: filepath.Dir(backupDir),
		Status:     "failed",
		ExpiresAt:  time.Now().Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	execR := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})
	brew := &providers.BrewEnv{Bin: "/usr/bin/true", Prefix: filepath.Join(tmp, "brew")}
	if rc := cmdRollback(context.Background(), cfg, store, execR, brew, cliFlags{subcmd: "rollback", plain: true, force: true, subArgs: []string{"retryapp"}}); rc != 0 {
		t.Fatalf("expected cmdRollback to retry previously 'failed' snapshot cleanly, got rc=%d", rc)
	}
	rs, _ := store.LoadRules()
	if !rs.IsSnoozed(state.RuleKey("cask", "retryapp"), "2.0.0", time.Now()) {
		t.Fatalf("expected retried cask rollback to snooze broken version 2.0.0")
	}
}

func TestMigrateSameAppRestoresOnPartialUninstallFailure(t *testing.T) {
	tmp := evalTempDir(t)
	store := state.NewStore(tmp, tmp, 5, 5)
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.Schedule.RollbackRetentionDays = 7

	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "PartialApp.app")
	writeMinimalTestBundle(t, appPath, "PartialApp", "com.example.partial", "1.0.0")

	brewPrefix := filepath.Join(tmp, "brew")
	for _, tok := range []string{"old-partial", "new-partial"} {
		d := filepath.Join(brewPrefix, "Caskroom", tok, "1.0.0")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(appPath, filepath.Join(d, "PartialApp.app")); err != nil {
			t.Fatal(err)
		}
	}

	// Uninstall deletes appPath, then fails on a later uninstall stanza!
	brewBin, _ := writeFakeBrew(t, `rm -rf "`+appPath+`"; echo "Error: uninstall script failed" >&2; exit 1`)
	sys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.psComm = func(context.Context) (string, error) { return "", nil }
	})

	res := &ui.MigrateExecResult{OldPkg: "old-partial", Replacement: "new-partial", Kind: "cask"}
	cmd := &migrateExecCmd{
		execActionBase: execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:     sys,
			brew:       &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix},
		},
		oldPkg:      "old-partial",
		replacement: "new-partial",
		pkgKind:     "cask",
		res:         res,
	}
	cmd.SetStdin(strings.NewReader("\n"))
	cmd.SetStdout(&bytes.Buffer{})
	_ = cmd.Run()

	if res.Err == nil || !strings.Contains(res.Err.Error(), "restored") {
		t.Fatalf("expected partial uninstall failure to restore PartialApp.app, got %v", res.Err)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "Info.plist")); err != nil {
		t.Fatalf("expected PartialApp.app restored after partial uninstall failure: %v", err)
	}
}

func TestPreReleaseCLIGuardsAndCompletionAutoload(t *testing.T) {
	// 1. Zsh completion must guard autoload ($funcstack[1]) so first <Tab> completes immediately.
	if !strings.Contains(zshCompletionScript, `if [ "$funcstack[1]" = "_macup" ]; then`) {
		t.Fatalf("zsh completion missing autoload $funcstack[1] guard")
	}

	// 2. Empty-BadVersion RecordStrike must not create a ghost quarantine, while legacy entries fail closed.
	key := state.RuleKey("cask", "broken")
	ds := state.NewDaemonState()
	ds.RecordStrike(key, "", "verify fail", true, time.Now())
	if _, exists := ds.Quarantine[key]; exists || ds.IsQuarantined(key, "2.0.0") {
		t.Fatalf("expected empty-BadVersion RecordStrike not to create a ghost quarantine, got %+v", ds.Quarantine)
	}
	ds.Quarantine[key] = state.QuarantineEntry{
		Key:         key,
		BadVersion:  "",
		FailCount:   3,
		LastError:   "verify fail",
		Quarantined: true,
	}
	if !ds.IsQuarantined(key, "2.0.0") {
		t.Fatalf("expected legacy empty-BadVersion quarantine entry to fail closed")
	}

	// 3. `macup icons --mode ascii` without `setup` writes icons = "ascii" to config.toml.
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	if rc := cmdIcons(context.Background(), cfg, cliFlags{subcmd: "icons", plain: true, subArgs: []string{"--mode", "ascii"}}); rc != 0 {
		t.Fatalf("expected cmdIcons --mode ascii to succeed, got rc=%d", rc)
	}
	data, err := os.ReadFile(cfg.ConfigPath)
	if err != nil || !strings.Contains(string(data), `icons = "ascii"`) {
		t.Fatalf("expected icons = \"ascii\" written to %s, got %q (err=%v)", cfg.ConfigPath, string(data), err)
	}
}

func TestAdoptSingleCaskRefusesMismatchedIdentityBeforeQuitting(t *testing.T) {
	tmp := evalTempDir(t)
	appsDir := filepath.Join(tmp, "Applications")
	tgPath := filepath.Join(appsDir, "Telegram.app")
	writeMinimalTestBundle(t, tgPath, "Telegram", "com.tdesktop.Telegram", "7.5.1")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	cat := &providers.Brew7Catalog{
		Casks: map[string]providers.Brew7CaskMeta{
			"telegram": {
				Token:          "telegram",
				AppNames:       []string{"Telegram.app"},
				KnownBundleIDs: []string{"ru.keepcoder.Telegram"},
			},
			"telegram-desktop": {
				Token:          "telegram-desktop",
				AppNames:       []string{"Telegram Desktop.app"},
				KnownBundleIDs: []string{"com.tdesktop.Telegram"},
			},
		},
	}

	termCalled := false
	sys := newStubAppSystem(t, func(ops *stubAppOpts) {
		ops.signalTerm = func(int) error {
			termCalled = true
			return nil
		}
	})

	// 1. Mismatched Bundle ID (Telegram Desktop -> cask "telegram") must refuse BEFORE quitting or running brew.
	var out bytes.Buffer
	outcome := adoptSingleCask(adoptCaskParams{
		brew:        &providers.BrewEnv{Bin: "/nonexistent/brew", Prefix: tmp},
		appSys:      sys,
		catalog:     cat,
		target:      ui.AdoptTarget{AppName: "Telegram", Cask: "telegram", Path: tgPath, Outdated: true},
		forceAll:    true,
		quitOpen:    true,
		runningApps: automate.NewRunningSet("Telegram"),
		out:         &out,
	})
	if outcome.Status != ui.AdoptStatusFailed || !strings.Contains(outcome.Reason, "com.tdesktop.Telegram") {
		t.Fatalf("expected upfront BundleID refusal, got %+v (out=%q)", outcome, out.String())
	}
	if termCalled {
		t.Fatalf("adoptSingleCask must NOT quit a running app when identity validation refuses the cask")
	}

	// 2. Target-name mismatch (Telegram.app -> cask "telegram-desktop" installing Telegram Desktop.app) must refuse upfront.
	out.Reset()
	outcome2 := adoptSingleCask(adoptCaskParams{
		brew:    &providers.BrewEnv{Bin: "/nonexistent/brew", Prefix: tmp},
		appSys:  sys,
		catalog: cat,
		target:  ui.AdoptTarget{AppName: "Telegram", Cask: "telegram-desktop", Path: tgPath},
		out:     &out,
	})
	if outcome2.Status != ui.AdoptStatusFailed || !strings.Contains(outcome2.Reason, "duplicate app") {
		t.Fatalf("expected upfront target-name refusal, got %+v (out=%q)", outcome2, out.String())
	}
}

func TestCollectCachedTargetsTrimsAppSuffixAndPreventsDoubleApp(t *testing.T) {
	tmp := evalTempDir(t)
	store := state.NewStore(tmp, tmp, 5, 5)
	ds := state.NewDaemonState()
	ds.StagedCasks["notion"] = state.StagedCask{
		Token:   "notion",
		AppName: "Notion.app",
		OldVer:  "7.44.1",
		NewVer:  "7.46.0",
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	targets := collectCachedTargetsFromStore(store, &providers.BrewEnv{Prefix: tmp})
	if len(targets) != 1 || targets[0].AppName != "Notion" {
		t.Fatalf("expected staged AppName trimmed to %q (no .app suffix), got %+v", "Notion", targets)
	}
	if automate.TrimAppSuffix("Notion.app") != "Notion" || automate.TrimAppSuffix("Notion.APP") != "Notion" || automate.TrimAppSuffix("Notion") != "Notion" {
		t.Fatalf("TrimAppSuffix failed on standard inputs")
	}
}

func TestDoctorHygieneReportsStaleDockIcons(t *testing.T) {
	tmp := evalTempDir(t)
	t.Setenv("HOME", tmp)
	prefsDir := filepath.Join(tmp, "Library", "Preferences")
	if err := os.MkdirAll(prefsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missingApp := filepath.Join(tmp, "Applications", "GhostApp.app")
	dockXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>persistent-apps</key>
  <array><dict>
    <key>tile-data</key>
    <dict>
      <key>file-label</key><string>GhostApp</string>
      <key>file-data</key>
      <dict><key>_CFURLString</key><string>file://` + missingApp + `/</string></dict>
    </dict>
  </dict></array>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(prefsDir, "com.apple.dock.plist"), []byte(dockXML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	rep := runDoctorReport(context.Background(), cfg, store, &fakeScriptRunner{}, &providers.BrewEnv{Prefix: filepath.Join(tmp, "brew")})

	found := false
	for _, chk := range rep.Checks {
		if chk.Name == "Brew hygiene" {
			found = true
			if chk.Status != state.StatusWarn || !strings.Contains(chk.Detail, "stale Dock icon") || !strings.Contains(chk.Detail, "GhostApp") {
				t.Fatalf("expected Brew hygiene warning mentioning stale Dock icon GhostApp, got %+v", chk)
			}
		}
	}
	if !found {
		t.Fatalf("expected Brew hygiene check in doctor report")
	}
}
