package automate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestVerifyMachOFileScriptAndRealMacOSBinary(t *testing.T) {
	// Shell script should be cleanly skipped (not Mach-O).
	script := filepath.Join(t.TempDir(), "wrapper")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	missing, isMachO, err := VerifyMachOFile(script)
	if err != nil || isMachO || len(missing) != 0 {
		t.Fatalf("shell script should skip Mach-O cleanly: missing=%v isMachO=%v err=%v", missing, isMachO, err)
	}

	// Real macOS Mach-O binary (/bin/ls) references dyld shared cache (/usr/lib/*),
	// which MUST be skipped cleanly without false missing-dylib errors.
	if _, serr := os.Stat("/bin/ls"); serr == nil {
		missing, isMachO, err = VerifyMachOFile("/bin/ls")
		if err != nil || !isMachO || len(missing) != 0 {
			t.Fatalf("/bin/ls Mach-O verify failed: missing=%v isMachO=%v err=%v", missing, isMachO, err)
		}
	}
}

func TestSmokeTestCLICrashVsNonZeroExit(t *testing.T) {
	// Ordinary non-zero exit (tool uses -V instead of --version) -> NOT a hard failure.
	mrExit1 := &mockRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "unknown flag: --version"}
	}}
	if hard, _ := SmokeTestCLI(context.Background(), mrExit1, "/opt/homebrew/bin/tool"); hard {
		t.Errorf("ordinary exit 1 must NOT trigger hard rollback")
	}

	// SIGABRT (exit 134) -> HARD failure.
	mrAbort := &mockRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 134, Output: "Abort trap: 6"}
	}}
	if hard, _ := SmokeTestCLI(context.Background(), mrAbort, "/opt/homebrew/bin/tool"); !hard {
		t.Errorf("SIGABRT (134) must trigger hard rollback")
	}

	// dyld missing library -> HARD failure.
	mrDyld := &mockRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "dyld[123]: Library not loaded: /opt/homebrew/opt/foo/lib/libfoo.1.dylib"}
	}}
	if hard, _ := SmokeTestCLI(context.Background(), mrDyld, "/opt/homebrew/bin/tool"); !hard {
		t.Errorf("dyld Library not loaded must trigger hard rollback")
	}
}

func TestFormulaOfflineRollbackLinkedAndKegOnly(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "homebrew")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	now := time.Now()

	// 1. Linked formula (gh: 2.60.0 -> 2.61.0).
	oldKeg := filepath.Join(brewPrefix, "Cellar", "gh", "2.60.0")
	newKeg := filepath.Join(brewPrefix, "Cellar", "gh", "2.61.0")
	if err := os.MkdirAll(filepath.Join(oldKeg, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(brewPrefix, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(brewPrefix, "var", "homebrew", "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cellar/gh/2.60.0", filepath.Join(brewPrefix, "opt", "gh")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../Cellar/gh/2.60.0", filepath.Join(brewPrefix, "var", "homebrew", "linked", "gh")); err != nil {
		t.Fatal(err)
	}

	rec, err := CaptureFormulaIntent(store, brewPrefix, "gh", "2.61.0", 7, now)
	if err != nil {
		t.Fatalf("CaptureFormulaIntent: %v", err)
	}
	if rec.OldVer != "2.60.0" || !rec.WasLinked || rec.KegOnly {
		t.Fatalf("unexpected intent record: %+v", rec)
	}
	// Simulate upgrade installing 2.61.0 alongside retained 2.60.0.
	if err := os.MkdirAll(filepath.Join(newKeg, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	mr := &mockRunner{}
	if err := RollbackFormula(context.Background(), mr, store, brewPrefix, "/opt/homebrew/bin/brew", rec, true); err != nil {
		t.Fatalf("RollbackFormula linked: %v", err)
	}
	// Broken 2.61.0 keg MUST have been moved out of Cellar into quarantined-kegs so `brew link` picks 2.60.0!
	if _, err := os.Stat(newKeg); !os.IsNotExist(err) {
		t.Errorf("broken new keg %s should be quarantined out of Cellar", newKeg)
	}
	if _, err := os.Stat(filepath.Join(store.RollbacksDir(), "quarantined-kegs", "gh", "2.61.0")); err != nil {
		t.Errorf("expected quarantined keg in rollbacks dir: %v", err)
	}
	calls := strings.Join(mr.recordedCalls(), "\n")
	for _, want := range []string{"unlink -- gh", "link --overwrite -- gh", "pin -- gh"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing expected brew command %q in:\n%s", want, calls)
		}
	}
	if rec.Status != "rolled_back" {
		t.Errorf("expected status rolled_back, got %q", rec.Status)
	}

	// 2. Keg-only formula (openssl@3: 3.3.0 -> 3.4.0) MUST relink opt/ symlink without calling `brew link`.
	oldSSL := filepath.Join(brewPrefix, "Cellar", "openssl@3", "3.3.0")
	newSSL := filepath.Join(brewPrefix, "Cellar", "openssl@3", "3.4.0")
	_ = os.MkdirAll(oldSSL, 0o755)
	_ = os.Symlink("../Cellar/openssl@3/3.3.0", filepath.Join(brewPrefix, "opt", "openssl@3"))

	sslRec, err := CaptureFormulaIntent(store, brewPrefix, "openssl@3", "3.4.0", 7, now)
	if err != nil {
		t.Fatalf("CaptureFormulaIntent keg-only: %v", err)
	}
	if sslRec.WasLinked || !sslRec.KegOnly {
		t.Fatalf("expected keg-only record, got %+v", sslRec)
	}
	_ = os.MkdirAll(newSSL, 0o755)
	_ = atomicRelinkOpt(brewPrefix, "openssl@3", "3.4.0")

	mr2 := &mockRunner{}
	if err := RollbackFormula(context.Background(), mr2, store, brewPrefix, "/opt/homebrew/bin/brew", sslRec, false); err != nil {
		t.Fatalf("RollbackFormula keg-only: %v", err)
	}
	if strings.Contains(strings.Join(mr2.recordedCalls(), "\n"), "link --overwrite") {
		t.Errorf("keg-only formula must NOT call brew link --overwrite")
	}
	target, err := os.Readlink(filepath.Join(brewPrefix, "opt", "openssl@3"))
	if err != nil || target != "../Cellar/openssl@3/3.3.0" {
		t.Errorf("expected opt/openssl@3 -> ../Cellar/openssl@3/3.3.0, got %q err=%v", target, err)
	}
}

func makeTestAppBundle(t *testing.T, appDir, appName, version string) string {
	t.Helper()
	appPath := filepath.Join(appDir, appName)
	macOSDir := filepath.Join(appPath, "Contents", "MacOS")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plistXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.example.testapp</string>
<key>CFBundleExecutable</key><string>TestApp</string>
<key>CFBundleShortVersionString</key><string>` + version + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(plistXML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(macOSDir, "TestApp"), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return appPath
}

func TestCaskAPFSCoWBackupRollbackAndAutoHeal(t *testing.T) {
	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "Apps")
	brewPrefix := filepath.Join(tmp, "homebrew")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	now := time.Now()

	appPath := makeTestAppBundle(t, appDir, "TestApp.app", "1.0.0")
	crDir := filepath.Join(brewPrefix, "Caskroom", "test-app", "1.0.0")
	if err := os.MkdirAll(crDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(crDir, "marker"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	realRunner := realCopyRunner(nil)
	rbRec, err := BackupCaskCoW(context.Background(), realRunner, store, brewPrefix, "test-app", appPath, "1.0.0", "1.1.0", 7, now)
	if err != nil {
		t.Fatalf("BackupCaskCoW failed: %v", err)
	}

	for _, ps := range []runner.Result{{Output: "/Applications/TestApp.app/Contents/MacOS/TestApp\n"}, {ExitCode: 1}} {
		probe := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
			if spec.Name != "/bin/ps" {
				t.Fatalf("unexpected %s before establishing that app is closed", spec.Name)
			}
			return ps
		}}
		if err := RollbackCask(context.Background(), probe, store, brewPrefix, appDir, rbRec, false); err == nil {
			t.Fatalf("expected rollback refusal for process probe %+v", ps)
		}
	}

	// Mutate app to broken 1.1.0, then restore cleanly via RollbackCask!
	_ = os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte("corrupted"), 0o644)
	_ = os.WriteFile(filepath.Join(crDir, "marker"), []byte("v2-broken"), 0o644)

	if err := RollbackCask(context.Background(), realRunner, store, brewPrefix, appDir, rbRec, false); err != nil {
		t.Fatalf("RollbackCask failed: %v", err)
	}
	vRes := VerifyCask(context.Background(), nil, appPath, false)
	if !vRes.Passed {
		t.Fatalf("restored cask failed VerifyCask: %+v", vRes)
	}
	marker, _ := os.ReadFile(filepath.Join(crDir, "marker"))
	if string(marker) != "v1" {
		t.Errorf("Caskroom marker not restored: got %q, want v1", string(marker))
	}

	// ApplyStagedCask auto-rollback + immediate quarantine when upgrade corrupts Info.plist!
	ds := state.NewDaemonState()
	staged := state.StagedCask{Token: "test-app", AppName: "TestApp.app", OldVer: "1.0.0", NewVer: "1.2.0", SafeAuto: true}
	ds.StagedCasks["test-app"] = staged

	corruptingRunner := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		switch spec.Name {
		case "/bin/cp":
			return realRunner.Run(context.Background(), spec)
		case "/usr/bin/codesign", "codesign":
			return runner.Result{ExitCode: 0}
		case "/opt/homebrew/bin/brew":
			// Simulate brew upgrade succeeding exit 0 but leaving broken Info.plist!
			_ = os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte("broken-after-upgrade"), 0o644)
			return runner.Result{ExitCode: 0}
		default:
			return runner.Result{ExitCode: 0}
		}
	}}
	applied, rolledBack, aerr := ApplyStagedCask(context.Background(), corruptingRunner, store, brewPrefix, "/opt/homebrew/bin/brew", appDir, staged, 7, ds, now)
	if applied || !rolledBack || aerr == nil {
		t.Fatalf("expected auto-rollback on corrupt cask, got applied=%v rolledBack=%v err=%v", applied, rolledBack, aerr)
	}
	if !ds.IsQuarantined(state.RuleKey("cask", "test-app"), "1.2.0") {
		t.Errorf("expected broken cask version 1.2.0 to be quarantined after auto-rollback")
	}
	if v := VerifyCask(context.Background(), nil, appPath, false); !v.Passed {
		t.Errorf("expected app restored cleanly after auto-rollback, got %+v", v)
	}
}

func TestHealStaleBrewLocksRespectsFlock(t *testing.T) {
	brewPrefix := filepath.Join(t.TempDir(), "homebrew")
	locksDir := filepath.Join(brewPrefix, "var", "homebrew", "locks")
	if err := os.MkdirAll(locksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldTime := now.Add(-2 * time.Hour)

	// 1. Actively flocked old lock -> MUST NOT be removed!
	activePath := filepath.Join(locksDir, "active.formula.lock")
	af, err := os.OpenFile(activePath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer af.Close()
	if err := syscall.Flock(int(af.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(af.Fd()), syscall.LOCK_UN)
	_ = os.Chtimes(activePath, oldTime, oldTime)

	// 2. Un-flocked old orphan lock -> SHOULD be healed!
	stalePath := filepath.Join(locksDir, "orphan.formula.lock")
	if err := os.WriteFile(stalePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(stalePath, oldTime, oldTime)

	// 3. Un-flocked fresh lock (<30m) -> MUST NOT be removed!
	freshPath := filepath.Join(locksDir, "fresh.formula.lock")
	if err := os.WriteFile(freshPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	healed := HealStaleBrewLocks(brewPrefix, 30*time.Minute, now)
	if len(healed) != 1 || healed[0] != "orphan.formula.lock" {
		t.Fatalf("expected only orphan.formula.lock healed, got %v", healed)
	}
	if _, err := os.Stat(activePath); err != nil {
		t.Errorf("actively flocked lock was wrongly deleted!")
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Errorf("fresh lock was wrongly deleted!")
	}
}

func TestRollbackPathTraversalAndBoundaryValidation(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "homebrew")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	now := time.Now()

	// Formula traversal attempts MUST be rejected before touching Cellar.
	for _, bad := range []state.RollbackRecord{
		{Kind: "formula", Name: "../evil", OldVer: "1.0", NewVer: "2.0"},
		{Kind: "formula", Name: "gh", OldVer: "..", NewVer: "2.0"},
		{Kind: "formula", Name: "gh", OldVer: "1.0", NewVer: "a/b"},
		{Kind: "formula", Name: "gh", OldVer: "1.0\\bad", NewVer: "2.0"},
	} {
		rec := bad
		if err := RollbackFormula(context.Background(), nil, store, brewPrefix, "", &rec, false); err == nil {
			t.Errorf("expected RollbackFormula rejection for %+v", bad)
		}
	}
	if _, err := CaptureFormulaIntent(store, brewPrefix, "../escape", "2.0", 7, now); err == nil {
		t.Errorf("expected CaptureFormulaIntent rejection for path traversal name")
	}

	// Cask traversal & sibling-prefix BackupPath ("rollbacks-evil") MUST be rejected.
	siblingEvil := store.RollbacksDir() + "-evil/cow-1"
	_ = os.MkdirAll(filepath.Join(siblingEvil, "Evil.app"), 0o755)
	for _, bad := range []state.RollbackRecord{
		{Kind: "cask", Name: "evil", AppName: "Evil.app", BackupPath: siblingEvil},
		{Kind: "cask", Name: "evil", AppName: "../Evil.app", BackupPath: filepath.Join(store.RollbacksDir(), "cow-1")},
		{Kind: "cask", Name: "../evil", AppName: "Evil.app", BackupPath: filepath.Join(store.RollbacksDir(), "cow-1")},
		{Kind: "cask", Name: "evil", AppName: "Evil.app", BackupPath: store.RollbacksDir()},
	} {
		rec := bad
		if err := RollbackCask(context.Background(), nil, store, brewPrefix, filepath.Join(tmp, "Apps"), &rec, true); err == nil {
			t.Errorf("expected RollbackCask rejection for %+v", bad)
		}
	}
}

func makeFakeStatfs(fsid0, fsid1 int32, fsType string, flags uint32) syscall.Statfs_t {
	var st syscall.Statfs_t
	st.Fsid = syscall.Fsid{Val: [2]int32{fsid0, fsid1}}
	st.Flags = flags
	for i := 0; i < len(fsType) && i < len(st.Fstypename)-1; i++ {
		st.Fstypename[i] = int8(fsType[i])
	}
	return st
}

func TestCaskCoWPreflightRefusesNonAPFSAndCrossVolume(t *testing.T) {
	origStatfs := statfsFn
	t.Cleanup(func() { statfsFn = origStatfs })

	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "Apps")
	brewPrefix := filepath.Join(tmp, "homebrew")
	appPath := makeTestAppBundle(t, appDir, "TestApp.app", "1.0.0")
	now := time.Now()

	cases := []struct {
		name     string
		appFS    syscall.Statfs_t
		rbFS     syscall.Statfs_t
		statErr  error
		wantSubs string
	}{
		{
			name:     "same_volume_ntfs",
			appFS:    makeFakeStatfs(42, 1, "ntfs", mntLocal),
			rbFS:     makeFakeStatfs(42, 1, "ntfs", mntLocal),
			wantSubs: "not APFS",
		},
		{
			name:     "same_volume_exfat",
			appFS:    makeFakeStatfs(42, 1, "exfat", mntLocal),
			rbFS:     makeFakeStatfs(42, 1, "exfat", mntLocal),
			wantSubs: "not APFS",
		},
		{
			name:     "same_volume_hfs",
			appFS:    makeFakeStatfs(42, 1, "hfs", mntLocal),
			rbFS:     makeFakeStatfs(42, 1, "hfs", mntLocal),
			wantSubs: "not APFS",
		},
		{
			name:     "same_volume_smbfs",
			appFS:    makeFakeStatfs(42, 1, "smbfs", 0),
			rbFS:     makeFakeStatfs(42, 1, "smbfs", 0),
			wantSubs: "not APFS",
		},
		{
			name:     "cross_volume_apfs",
			appFS:    makeFakeStatfs(42, 1, "apfs", mntLocal),
			rbFS:     makeFakeStatfs(99, 2, "apfs", mntLocal),
			wantSubs: "different volumes",
		},
		{
			name:     "readonly_apfs",
			appFS:    makeFakeStatfs(42, 1, "apfs", mntLocal|mntReadOnly),
			rbFS:     makeFakeStatfs(42, 1, "apfs", mntLocal|mntReadOnly),
			wantSubs: "read-only",
		},
		{
			name:     "remote_nonlocal_apfs",
			appFS:    makeFakeStatfs(42, 1, "apfs", 0),
			rbFS:     makeFakeStatfs(42, 1, "apfs", 0),
			wantSubs: "remote",
		},
		{
			name:     "statfs_error",
			statErr:  syscall.EIO,
			wantSubs: "cannot inspect",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewStore(filepath.Join(tmp, "state-"+tc.name), filepath.Join(tmp, "logs-"+tc.name), 10, 10)
			statfsFn = func(p string, buf *syscall.Statfs_t) error {
				if tc.statErr != nil {
					return tc.statErr
				}
				if filepath.Clean(p) == filepath.Clean(appPath) {
					*buf = tc.appFS
				} else {
					*buf = tc.rbFS
				}
				return nil
			}

			ok, reason := IsCaskSafeForCoWBackup(appPath, store.RollbacksDir())
			if ok || !strings.Contains(reason, tc.wantSubs) {
				t.Fatalf("IsCaskSafeForCoWBackup = (%v, %q), want (false, contains %q)", ok, reason, tc.wantSubs)
			}
			// IsCaskSafeForCoWBackup must stay strictly read-only and never create rollbacksDir.
			if _, err := os.Stat(store.RollbacksDir()); !os.IsNotExist(err) {
				t.Fatalf("IsCaskSafeForCoWBackup created rollbacksDir on read-only check: %v", err)
			}

			mr := &mockRunner{}
			if _, err := BackupCaskCoW(context.Background(), mr, store, brewPrefix, "test-app", appPath, "1.0.0", "1.1.0", 7, now); !errors.Is(err, ErrCoWUnavailable) {
				t.Fatalf("BackupCaskCoW err = %v, want ErrCoWUnavailable", err)
			}
			if len(mr.recordedCalls()) != 0 {
				t.Fatalf("BackupCaskCoW must not invoke subprocesses on ineligible FS, got %v", mr.recordedCalls())
			}

			ds := state.NewDaemonState()
			sc := state.StagedCask{Token: "test-app", AppName: "TestApp.app", OldVer: "1.0.0", NewVer: "1.1.0", SafeAuto: true}
			ds.StagedCasks["test-app"] = sc
			applied, rb, err := ApplyStagedCask(context.Background(), mr, store, brewPrefix, "/opt/homebrew/bin/brew", appDir, sc, 7, ds, now)
			if applied || rb || !errors.Is(err, ErrCoWUnavailable) {
				t.Fatalf("ApplyStagedCask = (%v, %v, %v), want (false, false, ErrCoWUnavailable)", applied, rb, err)
			}
			if len(mr.recordedCalls()) != 0 {
				t.Fatalf("ApplyStagedCask must fail closed before codesign/cp/brew, got %v", mr.recordedCalls())
			}
			if _, stillStaged := ds.StagedCasks["test-app"]; stillStaged {
				t.Fatalf("structurally ineligible cask must be evicted from StagedCasks")
			}
			if ds.IsQuarantined(state.RuleKey("cask", "test-app"), "1.1.0") {
				t.Fatalf("structurally ineligible cask must NOT be falsely quarantined as broken")
			}
			if len(store.ListRollbacks()) != 0 {
				t.Fatalf("expected 0 rollback manifests created, got %d", len(store.ListRollbacks()))
			}
		})
	}
}

func TestApplyStagedCaskBoundsTransientBackupFailures(t *testing.T) {
	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "Apps")
	brewPrefix := filepath.Join(tmp, "homebrew")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	makeTestAppBundle(t, appDir, "TestApp.app", "1.0.0")
	now := time.Now()

	ds := state.NewDaemonState()
	sc := state.StagedCask{Token: "test-app", AppName: "TestApp.app", OldVer: "1.0.0", NewVer: "1.1.0", SafeAuto: true}
	ds.StagedCasks["test-app"] = sc

	failCP := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" {
			return runner.Result{ExitCode: 1, Output: "cp: no space left on device"}
		}
		return runner.Result{ExitCode: 0}
	}}

	for attempt := 1; attempt <= 3; attempt++ {
		applied, rb, err := ApplyStagedCask(context.Background(), failCP, store, brewPrefix, "/opt/homebrew/bin/brew", appDir, sc, 7, ds, now)
		if applied || rb || err == nil {
			t.Fatalf("attempt %d: expected backup error, got applied=%v rb=%v err=%v", attempt, applied, rb, err)
		}
	}
	if !ds.IsQuarantined(state.RuleKey("cask", "test-app"), "1.1.0") {
		t.Fatalf("expected transient backup failure to quarantine after 3 strikes")
	}
	if _, stillStaged := ds.StagedCasks["test-app"]; stillStaged {
		t.Fatalf("expected quarantined cask evicted from StagedCasks")
	}
}

func TestMigrateRequiresCompleteCaskSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result runner.Result
	}{
		{"timeout", runner.Result{TimedOut: true}},
		{"stall", runner.Result{Stalled: true}},
		{"copy error", runner.Result{Err: syscall.EIO}},
		{"missing output", runner.Result{}},
		{"incomplete bundle", runner.Result{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			attempted := false
			tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
				if spec.Name != "/bin/cp" {
					return runner.Result{}, false
				}
				attempted = true
				dst := spec.Args[3]
				switch tc.name {
				case "missing output":
				case "incomplete bundle":
					if err := os.Mkdir(dst, 0o700); err != nil {
						t.Fatal(err)
					}
				default:
					// Even a plausible app directory is unsafe if cp didn't finish.
					writeTxTestApp(t, dst, "Demo", "com.example.demo", "1.0")
				}
				return tc.result, true
			})
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
			tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
				t.Fatalf("brew %v after incomplete backup", args)
				return "", 1, false
			}
			res := tx.Migrate(t.Context(), MigrateReq{OldPkg: "demo", Replacement: "demo-new", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Demo.app"})
			if !attempted || res.Err == nil || res.Migrated || !IsAppBundleIntact(app) || len(mustReadDir(t, tx.Store.RollbacksDir())) != 0 {
				t.Fatalf("expected a clean refusal before uninstall, got %+v", res)
			}
		})
	}
}

func TestRollbackCaskValidatesStagedBundleBeforeSwap(t *testing.T) {
	for _, fault := range []string{"damaged backup", "wrong app copied", "interrupted copy"} {
		t.Run(fault, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
			backup := filepath.Join(rec.BackupPath, rec.AppName)
			var r runner.Runner
			if fault == "damaged backup" {
				if err := os.Remove(filepath.Join(backup, "Contents", "MacOS", "Demo")); err != nil {
					t.Fatal(err)
				}
				// Without a runner the staged app is the only copy of the backup.
			} else {
				r = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
					if spec.Name != "/bin/cp" {
						return runner.Result{}, false
					}
					if fault == "wrong app copied" {
						writeTxTestApp(t, spec.Args[3], "Demo", "com.example.other", "1.0")
						return runner.Result{}, true
					}
					writeTxTestApp(t, spec.Args[3], "Demo", "com.example.demo", "1.0")
					return runner.Result{TimedOut: true}, true
				})
			}
			if err := RollbackCask(t.Context(), r, tx.Store, tx.BrewPrefix, "", rec, true); err == nil || rec.Status != "intent" {
				t.Fatalf("expected a failed restore that leaves the record as it was, got %v status=%s", err, rec.Status)
			}
			if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), "<string>2.0</string>") {
				t.Fatalf("live app changed: %s %v", data, err)
			}
			if len(mustReadDir(t, filepath.Dir(app))) != 1 || InspectAppSignature(t.Context(), nil, backup).BundleID != "com.example.demo" {
				t.Fatal("left staging debris or lost backup")
			}
		})
	}
}

func TestRollbackCaskStageFirstPreservesTargetOnPartialCopyAndFallsBackNonAPFS(t *testing.T) {
	origStatfs := statfsFn
	t.Cleanup(func() { statfsFn = origStatfs })

	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "Apps")
	brewPrefix := filepath.Join(tmp, "homebrew")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	now := time.Now()

	appPath := makeTestAppBundle(t, appDir, "TestApp.app", "1.0.0")
	realRunner := runner.NewExecRunner(nil)
	rbRec, err := BackupCaskCoW(context.Background(), realRunner, store, brewPrefix, "test-app", appPath, "1.0.0", "2.0.0", 7, now)
	if err != nil {
		t.Fatalf("BackupCaskCoW: %v", err)
	}

	// Simulate an upgraded 2.0.0 app in place.
	_ = os.WriteFile(filepath.Join(appPath, "Contents", "v2-marker"), []byte("v2-intact"), 0o644)

	// 1. Partial copy failure must leave existing targetApp untouched and zero staging orphans behind.
	partialFail := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" && len(spec.Args) >= 4 {
			dst := spec.Args[len(spec.Args)-1]
			_ = os.MkdirAll(dst, 0o755)
			_ = os.WriteFile(filepath.Join(dst, "partial"), []byte("half"), 0o644)
			return runner.Result{ExitCode: 1, Output: "cp: no space left on device"}
		}
		return runner.Result{ExitCode: 0}
	}}
	if err := RollbackCask(context.Background(), partialFail, store, brewPrefix, appDir, rbRec, true); err == nil {
		t.Fatalf("expected RollbackCask to fail on partial cp error")
	}
	gotV2, rerr := os.ReadFile(filepath.Join(appPath, "Contents", "v2-marker"))
	if rerr != nil || string(gotV2) != "v2-intact" {
		t.Fatalf("existing targetApp was damaged on failed restore: content=%q err=%v", string(gotV2), rerr)
	}
	entries, _ := os.ReadDir(appDir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".macup-restore-") || strings.Contains(e.Name(), ".macup-broken-") {
			t.Errorf("orphan staging dir left in appDir: %s", e.Name())
		}
	}

	// 2. Non-APFS destination fallback uses `/bin/cp -Rp` (no `-c`) and restores cleanly.
	statfsFn = func(_ string, buf *syscall.Statfs_t) error {
		*buf = makeFakeStatfs(7, 1, "hfs", mntLocal)
		return nil
	}
	var cpArgs []string
	fallbackRunner := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" {
			cpArgs = append([]string(nil), spec.Args...)
			return realRunner.Run(context.Background(), spec)
		}
		return runner.Result{ExitCode: 0}
	}}
	if err := RollbackCask(context.Background(), fallbackRunner, store, brewPrefix, appDir, rbRec, true); err != nil {
		t.Fatalf("RollbackCask non-APFS fallback failed: %v", err)
	}
	if len(cpArgs) == 0 || cpArgs[0] != "-Rp" {
		t.Fatalf("expected recovery fallback to invoke /bin/cp -Rp (without -c), got %v", cpArgs)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "v2-marker")); !os.IsNotExist(err) {
		t.Fatalf("expected v1 bundle restored in place of v2")
	}
}

func TestMoveDirCrossFSUsesPlainRpAndCleansPartialTarget(t *testing.T) {
	origRename := renameFn
	t.Cleanup(func() { renameFn = origRename })

	tmp := t.TempDir()
	src := filepath.Join(tmp, "src-keg")
	dst := filepath.Join(tmp, "dst-keg")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "bin"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Non-EXDEV rename error must NOT fall back to cp or remove src.
	renameFn = func(_, _ string) error { return syscall.EACCES }
	mrNoCall := &mockRunner{}
	if err := moveDirCrossFS(context.Background(), mrNoCall, src, dst); !errors.Is(err, syscall.EACCES) {
		t.Fatalf("expected EACCES passthrough, got %v", err)
	}
	if len(mrNoCall.recordedCalls()) != 0 {
		t.Fatalf("expected 0 cp calls on EACCES, got %v", mrNoCall.recordedCalls())
	}

	// 2. EXDEV with failing cp must use `-Rp` (never `-c`), clean partial staging dir, and preserve src.
	renameFn = func(oldpath, newpath string) error {
		if oldpath == src && newpath == dst {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
		}
		return os.Rename(oldpath, newpath)
	}
	for _, failure := range []runner.Result{{ExitCode: 1, Output: "disk full"}, {TimedOut: true}} {
		var seenFlag string
		failCP := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
			seenFlag = spec.Args[0]
			tmpTarget := spec.Args[len(spec.Args)-1]
			_ = os.MkdirAll(tmpTarget, 0o755)
			return failure
		}}
		if err := moveDirCrossFS(context.Background(), failCP, src, dst); err == nil {
			t.Fatalf("expected moveDirCrossFS to fail on %+v", failure)
		}
		if seenFlag != "-Rp" {
			t.Fatalf("expected cross-FS copy to use -Rp (not -cRp), got %q", seenFlag)
		}
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("src must remain intact when cross-FS copy fails: %v", err)
	}
	entries, _ := os.ReadDir(tmp)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".macup-move-") {
			t.Errorf("orphan cross-FS move staging dir left behind: %s", e.Name())
		}
	}

	// 3. EXDEV with real cp succeeds atomically and removes src.
	realRunner := runner.NewExecRunner(nil)
	if err := moveDirCrossFS(context.Background(), realRunner, src, dst); err != nil {
		t.Fatalf("moveDirCrossFS success path failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "bin")); err != nil {
		t.Fatalf("dst content missing after cross-FS move: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("src should be removed after successful cross-FS move")
	}
}

func TestCheckCoWPathReadinessReadOnlyAndUnmountedAppDir(t *testing.T) {
	tmp := t.TempDir()
	rbDir := filepath.Join(tmp, "fresh-state", "rollbacks")
	appDir := filepath.Join(tmp, "Apps")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh install: rollbacksDir does not exist yet -> stays read-only and never creates it.
	ok, reason := CheckCoWPathReadiness(appDir, rbDir)
	if !ok {
		t.Fatalf("expected APFS temp dir CheckCoWPathReadiness OK, got (%v, %q)", ok, reason)
	}
	if _, err := os.Stat(filepath.Dir(rbDir)); !os.IsNotExist(err) {
		t.Fatalf("CheckCoWPathReadiness must stay read-only and never create state/rollbacks dirs")
	}

	// 2. Unmounted external /Volumes/... --appdir must warn, never walk up to /Volumes!
	unmounted := "/Volumes/MacupNonExistentExternalDrive-12345/Apps"
	ok, reason = CheckCoWPathReadiness(unmounted, rbDir)
	if ok || !strings.Contains(reason, "missing or unmounted") {
		t.Fatalf("expected unmounted --appdir to report missing/unmounted, got (%v, %q)", ok, reason)
	}
}

func TestApplyStagedCaskInjectedCloneFailureAfterValidAPFSPreflight(t *testing.T) {
	origStatfs := statfsFn
	t.Cleanup(func() { statfsFn = origStatfs })
	// Preflight reports valid same-volume local writable APFS for all paths.
	statfsFn = func(_ string, buf *syscall.Statfs_t) error {
		*buf = makeFakeStatfs(42, 7, "apfs", mntLocal)
		return nil
	}

	cases := []struct {
		name           string
		cpOut          string
		wantCoWUnavail bool
		wantStrikes    int
	}{
		{
			name:           "clonefile ENOTSUP after valid APFS preflight",
			cpOut:          "cp: clonefile: Operation not supported",
			wantCoWUnavail: true,
			wantStrikes:    0,
		},
		{
			name:           "disk full after valid APFS preflight",
			cpOut:          "cp: no space left on device",
			wantCoWUnavail: false,
			wantStrikes:    1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			store := state.NewStore(tmp, tmp, 5, 5)
			appDir := filepath.Join(tmp, "Applications")
			appPath := makeTestAppBundle(t, appDir, "Demo.app", "1.0.0")
			sentinel := filepath.Join(appPath, "Contents", "original.txt")
			if err := os.WriteFile(sentinel, []byte("original-intact"), 0o644); err != nil {
				t.Fatal(err)
			}

			brewCalled := false
			mr := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
				switch spec.Name {
				case "/bin/ps":
					return runner.Result{ExitCode: 0, Output: ""}
				case "/bin/cp":
					// Simulate partial snapshot write before failing!
					dst := spec.Args[len(spec.Args)-1]
					_ = os.MkdirAll(dst, 0o755)
					_ = os.WriteFile(filepath.Join(dst, "partial"), []byte("half-cloned"), 0o644)
					return runner.Result{ExitCode: 1, Output: tc.cpOut}
				case "/opt/homebrew/bin/brew":
					brewCalled = true
					return runner.Result{ExitCode: 0}
				default:
					return runner.Result{ExitCode: 0}
				}
			}}

			ds := state.NewDaemonState()
			sc := state.StagedCask{
				Token:    "demo",
				AppName:  "Demo.app",
				OldVer:   "1.0.0",
				NewVer:   "2.0.0",
				SafeAuto: true,
			}
			ds.StagedCasks["demo"] = sc

			applied, rb, err := ApplyStagedCask(context.Background(), mr, store, filepath.Join(tmp, "brew"), "/opt/homebrew/bin/brew", appDir, sc, 7, ds, time.Now())
			if applied || rb || err == nil {
				t.Fatalf("expected clean snapshot failure, got applied=%v rb=%v err=%v", applied, rb, err)
			}
			if errors.Is(err, ErrCoWUnavailable) != tc.wantCoWUnavail {
				t.Fatalf("errors.Is(err, ErrCoWUnavailable) = %v, want %v (err=%v)", errors.Is(err, ErrCoWUnavailable), tc.wantCoWUnavail, err)
			}
			if brewCalled {
				t.Fatalf("brew upgrade must NEVER be invoked after failed CoW snapshot")
			}
			got, rerr := os.ReadFile(sentinel)
			if rerr != nil || string(got) != "original-intact" {
				t.Fatalf("original .app bundle was modified: content=%q err=%v", string(got), rerr)
			}
			if recs := store.ListRollbacks(); len(recs) != 0 {
				t.Fatalf("no partial rollback manifest may be promoted on snapshot failure, got %+v", recs)
			}
			if entries, _ := os.ReadDir(store.RollbacksDir()); len(entries) != 0 {
				t.Fatalf("zero orphan cow-* directories may remain in rollbacks/, got %d entries", len(entries))
			}
			if _, stillStaged := ds.StagedCasks["demo"]; stillStaged {
				t.Fatalf("failed staged cask must be evicted immediately (no 15m retry loop)")
			}
			if gotStrikes := ds.Quarantine[state.RuleKey("cask", "demo")].FailCount; gotStrikes != tc.wantStrikes {
				t.Fatalf("quarantine FailCount = %d, want %d", gotStrikes, tc.wantStrikes)
			}
		})
	}
}

func TestRollbackCaskSwapRenameFailureAndCopyRestoreFallback(t *testing.T) {
	origStatfs, origRename := statfsFn, renameFn
	t.Cleanup(func() {
		statfsFn = origStatfs
		renameFn = origRename
	})
	statfsFn = func(_ string, buf *syscall.Statfs_t) error {
		*buf = makeFakeStatfs(42, 7, "apfs", mntLocal)
		return nil
	}

	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	appDir := filepath.Join(tmp, "Applications")
	appPath := makeTestAppBundle(t, appDir, "SwapApp.app", "1.0.0")
	brewPrefix := filepath.Join(tmp, "brew")
	realRunner := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})

	rbRec, err := BackupCaskCoW(context.Background(), realRunner, store, brewPrefix, "swapapp", appPath, "1.0.0", "2.0.0", 7, time.Now())
	if err != nil {
		t.Fatalf("BackupCaskCoW: %v", err)
	}
	v2Marker := filepath.Join(appPath, "Contents", "v2-live")
	if err := os.WriteFile(v2Marker, []byte("live-v2"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Inject failure specifically on the second rename (stageRestore -> targetApp).
	renameFn = func(oldpath, newpath string) error {
		if strings.Contains(filepath.Base(oldpath), ".macup-restore-") && newpath == appPath {
			return syscall.EPERM
		}
		return os.Rename(oldpath, newpath)
	}
	if err := RollbackCask(context.Background(), realRunner, store, brewPrefix, appDir, rbRec, true); err == nil {
		t.Fatalf("expected RollbackCask to fail when final swap rename returns EPERM")
	}
	// Original live bundle MUST be put back intact with zero staging debris!
	if got, rerr := os.ReadFile(v2Marker); rerr != nil || string(got) != "live-v2" {
		t.Fatalf("expected live bundle restored after failed final swap, content=%q err=%v", string(got), rerr)
	}
	for _, e := range mustReadDir(t, appDir) {
		if strings.Contains(e.Name(), ".macup-restore-") || strings.Contains(e.Name(), ".macup-broken-") {
			t.Fatalf("orphan staging dir left in appDir after swap failure: %s", e.Name())
		}
	}
	if _, statErr := os.Stat(filepath.Join(rbRec.BackupPath, "SwapApp.app")); statErr != nil {
		t.Fatalf("CoW backup must stay intact for manual retry: %v", statErr)
	}

	// 2. Generic -cRp failure (e.g. EINVAL or timeout with empty output) cleans dst and falls back to -Rp.
	renameFn = os.Rename
	var seenFlags []string
	fallbackRunner := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" && len(spec.Args) >= 4 {
			seenFlags = append(seenFlags, spec.Args[0])
			if spec.Args[0] == "-cRp" {
				dst := spec.Args[len(spec.Args)-1]
				_ = os.MkdirAll(dst, 0o755)
				_ = os.WriteFile(filepath.Join(dst, "partial"), []byte("bad"), 0o644)
				return runner.Result{ExitCode: -1, TimedOut: true, Output: ""}
			}
			return realRunner.Run(context.Background(), spec)
		}
		return runner.Result{ExitCode: 0}
	}}
	if err := RollbackCask(context.Background(), fallbackRunner, store, brewPrefix, appDir, rbRec, true); err != nil {
		t.Fatalf("expected RollbackCask fallback to -Rp to succeed after -cRp timeout: %v", err)
	}
	if len(seenFlags) < 2 || seenFlags[0] != "-cRp" || seenFlags[1] != "-Rp" {
		t.Fatalf("expected [-cRp, -Rp] sequence, got %v", seenFlags)
	}
	if _, err := os.Stat(v2Marker); !os.IsNotExist(err) {
		t.Fatalf("expected v1 bundle restored over v2 after -Rp fallback")
	}
}

func mustReadDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
