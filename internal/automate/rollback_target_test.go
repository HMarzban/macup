package automate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

func TestRollbackRefusesUnrelatedAppAtSwap(t *testing.T) {
	for _, mode := range []string{"stale path", "changed while staging", "legacy snapshot"} {
		t.Run(mode, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			t.Setenv("HOME", t.TempDir())
			rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if mode == "legacy snapshot" {
				rec.BundleIDBefore = ""
			}
			replace := func() {
				writeTxTestApp(t, app, "Demo", "com.example.other", "3.0")
			}
			if mode == "changed while staging" {
				tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
					if spec.Name == "/bin/cp" {
						replace()
					}
					return runner.Result{}, false
				})
			} else {
				replace()
			}
			res := tx.Rollback(t.Context(), RollbackReq{Record: rec, ForceIfRunning: true})
			if res.Err == nil || InspectAppSignature(t.Context(), nil, app).BundleID != "com.example.other" {
				t.Fatal("manual rollback replaced an unrelated app")
			}
			if len(mustReadDir(t, filepath.Dir(app))) != 1 || !IsAppBundleIntact(filepath.Join(rec.BackupPath, rec.AppName)) {
				t.Fatal("left staging debris or lost the backup")
			}
		})
	}
}

func TestProtectedAppDirBlocksCoWAndRollback(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	home := evalRealTempDir(t)
	t.Setenv("HOME", home)
	protected := filepath.Join(home, "dOcUmEnTs", "Apps")
	writeTxTestApp(t, filepath.Join(protected, "Demo.app"), "Demo", "com.example.demo", "2.0")
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := CheckCoWPathReadiness(protected, tx.Store.RollbacksDir()); ok {
		t.Error("doctor accepted a protected app directory")
	}
	if ok, _ := IsCaskSafeForCoWBackup(filepath.Join(protected, rec.AppName), tx.Store.RollbacksDir()); ok {
		t.Error("accepted a backup from a protected app directory")
	}
	if res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
		Token: "demo", AppName: rec.AppName, AppDir: protected,
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			t.Fatal("attempted an upgrade in a protected directory")
			return "", 1, false
		},
	}); res.Err == nil {
		t.Error("accepted a protected upgrade destination")
	}
	rec.AppDir = protected
	copies := 0
	tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/bin/cp" {
			copies++
			return runner.Result{ExitCode: 1}, true
		}
		return runner.Result{}, false
	})
	if res := tx.Rollback(t.Context(), RollbackReq{Record: rec}); res.Err == nil || copies != 0 {
		t.Errorf("attempted to stage a restore in a protected directory, copies=%d", copies)
	}
}

func TestCaptureLaunchdEnvSkipsProtectedPaths(t *testing.T) {
	home := evalRealTempDir(t)
	t.Setenv("HOME", home)
	protected := filepath.Join(home, "dOwNlOaDs")
	if err := os.Mkdir(protected, 0o700); err != nil {
		t.Fatal(err)
	}
	cert := filepath.Join(protected, "ca.pem")
	if err := os.WriteFile(cert, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "tools")
	if err := os.Symlink(protected, alias); err != nil {
		t.Fatal(err)
	}
	env, _ := CaptureLaunchdEnv([]string{"CARGO_HOME=" + protected, "SSL_CERT_FILE=" + cert, "VOLTA_HOME=" + alias, "NVM_DIR=" + home})
	if len(env) != 1 || env["NVM_DIR"] != home {
		t.Fatalf("expected only the unrestricted path, got %v", env)
	}
}

func TestProtectedParentsAreRejectedBeforeProbingChildren(t *testing.T) {
	home := evalRealTempDir(t)
	t.Setenv("HOME", home)
	alias := filepath.Join(home, "custom")
	if err := os.Symlink("Documents", alias); err != nil {
		t.Fatal(err)
	}
	// A missing or inaccessible target must not hide a protected parent.
	nested := filepath.Join(alias, "Apps")
	if !protectedUserPath(nested) {
		t.Error("accepted a missing descendant of a protected alias")
	}
	sys := &MacAppSystem{HomeDir: home, AppRoots: []string{nested}}
	if roots := sys.searchRoots("", false); len(roots) != 0 {
		t.Errorf("kept a protected root: %q", roots)
	}
	if !IsTCCProtectedPath(filepath.Join(home, "Library", "Application Support", "com.apple.TCC", "TCC.db"), home) {
		t.Error("accepted the user privacy database")
	}
}
