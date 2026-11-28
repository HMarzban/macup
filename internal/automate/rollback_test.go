package automate

import (
	"context"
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

	realRunner := runner.NewExecRunner(nil)
	rbRec, err := BackupCaskCoW(context.Background(), realRunner, store, brewPrefix, "test-app", appPath, "1.0.0", "1.1.0", 7, now)
	if err != nil {
		t.Fatalf("BackupCaskCoW failed: %v", err)
	}

	// Refuse rollback while app is running.
	runningRunner := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if filepath.Base(spec.Name) == "ps" {
			return runner.Result{Output: "/Applications/TestApp.app/Contents/MacOS/TestApp\n"}
		}
		return runner.Result{ExitCode: 0}
	}}
	if err := RollbackCask(context.Background(), runningRunner, store, brewPrefix, appDir, rbRec, false); err == nil {
		t.Fatalf("expected rollback refusal while TestApp.app is running")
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
