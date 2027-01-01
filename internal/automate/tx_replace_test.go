package automate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

func TestCaskReplacementPreflight(t *testing.T) {
	for _, operation := range []string{"force", "retry", "migrate"} {
		for _, fault := range []string{"ps", "reopened", "non-APFS", "unsupported clone", "no store"} {
			t.Run(operation+"/"+fault, func(t *testing.T) {
				tx, app := newFaultCaskTx(t)
				if fault == "no store" {
					tx.Store = nil
				}
				if fault == "non-APFS" {
					tx.statfs = func(_ string, fs *syscall.Statfs_t) error { *fs = makeFakeStatfs(4, 1, "hfs", mntLocal); return nil }
				}
				probes := 0
				tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
					switch {
					case fault == "ps" && spec.Name == "/bin/ps":
						return runner.Result{ExitCode: 1, TimedOut: true}, true
					case fault == "reopened" && spec.Name == "/bin/ps":
						probes++
						if probes > 1 {
							return runner.Result{Output: app + "/Contents/MacOS/Demo\n"}, true
						}
					case fault == "unsupported clone" && spec.Name == "/bin/cp":
						return runner.Result{ExitCode: 1, Output: "Operation not supported"}, true
					}
					return runner.Result{}, false
				})
				tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
				linkAttempts := 0
				tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
					if operation == "retry" && slices.Contains(args, "--adopt") {
						linkAttempts++
						return "Error: bundle short version differs", 1, false
					}
					t.Fatalf("unsafe replacement attempted: %v", args)
					return "", 1, false
				}
				if operation == "migrate" {
					res := tx.Migrate(context.Background(), MigrateReq{OldPkg: "demo", Replacement: "demo-new", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Demo.app"})
					if res.Err == nil || res.Migrated || res.RolledBack {
						t.Fatalf("unexpected migration: %+v", res)
					}
				} else {
					res := tx.AdoptCask(context.Background(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, Force: operation == "force", SmartVersionMismatchRetry: true, RunningApps: &RunningSet{}})
					if res.Status != "failed" || res.Reason == "" || res.RolledBack || res.VersionMismatch != (operation == "retry") {
						t.Fatalf("unexpected adoption: %+v", res)
					}
					if operation == "retry" && linkAttempts != 1 {
						t.Fatalf("link attempts: %d", linkAttempts)
					}
				}
				if !IsAppBundleIntact(app) || (tx.Store != nil && len(tx.Store.ListRollbacks()) != 0) {
					t.Fatal("preflight failure changed the app or left a backup")
				}
			})
		}
	}
}

func TestCaskAdoptInterruptionDoesNotForce(t *testing.T) {
	for _, tc := range []struct {
		exit     int
		timedOut bool
	}{{0, true}, {130, false}, {-1, false}} {
		tx, app := newFaultCaskTx(t)
		tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
			if !slices.Contains(args, "--adopt") {
				t.Fatalf("unexpected retry after interruption: %v", args)
			}
			return "bundle short version mismatch", tc.exit, tc.timedOut
		}
		res := tx.AdoptCask(t.Context(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, SmartVersionMismatchRetry: true})
		if res.Status != "failed" || res.UsedForce || res.VersionMismatch {
			t.Fatalf("unexpected adoption: %+v", res)
		}
	}
}

func TestCaskProcessTableProbeRequiresSuccess(t *testing.T) {
	for _, failed := range []runner.Result{{Err: syscall.EIO}, {TimedOut: true}, {Stalled: true}} {
		sys := &MacAppSystem{Runner: &txMockRunner{runFn: func(context.Context, runner.CmdSpec) runner.Result { return failed }}}
		if _, err := sys.ReadProcessTable(context.Background()); err == nil {
			t.Errorf("accepted incomplete process list: %+v", failed)
		}
	}
}

func TestForcedAdoptionRequiresKnownApp(t *testing.T) {
	tx, _ := newFaultCaskTx(t)
	tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{t.TempDir()}}
	tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
		if !slices.Contains(args, "--adopt") {
			t.Fatalf("refusing to replace an unresolved app: %v", args)
		}
		return "bundle short version mismatch", 1, false
	}
	for _, force := range []bool{false, true} {
		res := tx.AdoptCask(context.Background(), AdoptReq{Token: "demo", AppName: "Demo", Force: force, SmartVersionMismatchRetry: true})
		if res.Status != "failed" || res.VersionMismatch != !force || res.UsedForce {
			t.Fatalf("unexpected adoption: %+v", res)
		}
	}
}

func TestMigrationVerifiesReplacement(t *testing.T) {
	for _, mode := range []string{"missing", "not executable", "bundle changed", "signature failed", "canceled", "valid"} {
		t.Run(mode, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			installed := false
			tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
				if installed && mode == "signature failed" && spec.Name == "/usr/bin/codesign" && slices.Contains(spec.Args, "--verify") {
					return runner.Result{ExitCode: 1, Output: "invalid signature"}, true
				}
				return runner.Result{}, false
			})
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
			var calls []string
			tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
				calls = append(calls, args[0])
				if snapshots := tx.Store.ListRollbacks(); len(snapshots) != 1 || snapshots[0].Status != "intent" {
					t.Fatalf("missing rollback protection before %s", args[0])
				}
				if args[0] == "uninstall" {
					if err := os.RemoveAll(app); err != nil {
						t.Fatal(err)
					}
				} else {
					if mode != "missing" {
						id := "com.example.demo"
						if mode == "bundle changed" {
							id = "com.example.different"
						}
						writeTxTestApp(t, app, "Demo", id, "2.0")
						if mode == "not executable" {
							if err := os.Chmod(filepath.Join(app, "Contents", "MacOS", "Demo"), 0o644); err != nil {
								t.Fatal(err)
							}
						}
					}
					installed = true
					if mode == "canceled" {
						cancel()
					}
				}
				return "", 0, false
			}
			res := tx.Migrate(ctx, MigrateReq{OldPkg: "demo", Replacement: "demo-new", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Demo.app"})
			if !slices.Equal(calls, []string{"uninstall", "install"}) {
				t.Fatalf("unexpected brew calls: %v", calls)
			}
			wantVersion := "1.0"
			if mode == "valid" {
				if !res.Migrated || res.Err != nil || res.RolledBack || len(tx.Store.ListRollbacks()) != 0 {
					t.Fatalf("expected clean migration, got %+v", res)
				}
				wantVersion = "2.0"
			} else {
				if res.Migrated || res.Err == nil || !res.RolledBack {
					t.Fatalf("expected failed migration to restore original, got %+v", res)
				}
				if mode == "canceled" && !errors.Is(res.Err, context.Canceled) {
					t.Fatalf("lost cancellation: %v", res.Err)
				}
			}
			if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), "<string>"+wantVersion+"</string>") {
				t.Fatalf("expected version %s in %s: %v", wantVersion, data, err)
			}
		})
	}
}

func TestOrdinaryAdoptionNeedsNoReplacement(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	tx.Store = nil
	tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" {
			t.Fatal("unnecessary backup for ordinary adoption")
		}
		return runner.Result{}
	}}
	tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
		if !slices.Contains(args, "--adopt") || slices.Contains(args, "--force") {
			t.Fatalf("unexpected args: %v", args)
		}
		return "", 0, false
	}
	res := tx.AdoptCask(context.Background(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, SmartVersionMismatchRetry: true})
	if res.Status != "adopted" || res.UsedForce {
		t.Fatalf("ordinary adoption failed: %+v", res)
	}
}

func TestCaskDownloadErrorAfterReplacementKeepsOriginal(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
		writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
		return "curl: (22) The requested URL returned error: 403", 1, false
	}
	res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
		Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0", RequireCoWBackup: true,
	})
	records := tx.Store.ListRollbacks()
	if res.Err == nil || res.Upgraded || res.ErrorTriage.Tag != "http 403" || len(records) != 1 || records[0].Status != "intent" || records[0].Error == "" {
		t.Fatalf("failed upgrade lost or did not record error on intent backup: %+v, records=%+v", res, records)
	}
	backup := filepath.Join(records[0].BackupPath, records[0].AppName, "Contents", "Info.plist")
	if data, err := os.ReadFile(backup); err != nil || !strings.Contains(string(data), "<string>1.0</string>") {
		t.Fatalf("expected original version in snapshot: %s, %v", data, err)
	}
}

func TestCaskMutationFailureWithIntactReplacement(t *testing.T) {
	for _, operation := range []string{"adopt", "uninstall", "install"} {
		for _, outcome := range []string{"nonzero", "timeout"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				tx, app := newFaultCaskTx(t)
				tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
				tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
					if operation == "install" && args[0] == "uninstall" {
						return "", 0, false
					}
					if operation == "uninstall" && args[0] == "install" {
						t.Fatal("install ran after failed uninstall")
					}
					writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
					if outcome == "timeout" {
						return "", 0, true
					}
					return "Error: failed after writing files", 1, false
				}
				if operation == "adopt" {
					res := tx.AdoptCask(context.Background(), AdoptReq{Token: "demo", AppName: "Demo", AppPath: app, Force: true})
					if res.Status != "failed" || !res.RolledBack {
						t.Fatalf("expected failed adoption to restore the app: %+v", res)
					}
				} else {
					res := tx.Migrate(context.Background(), MigrateReq{OldPkg: "demo", Replacement: "demo-new", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Demo.app"})
					if res.Migrated || res.Err == nil || !res.RolledBack {
						t.Fatalf("expected failed migration to restore the app: %+v", res)
					}
				}
				if contents, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(contents), "<string>1.0</string>") {
					t.Fatalf("original app missing: %s %v", contents, err)
				}
			})
		}
	}
}

func TestMigrationRequiresDistinctReplacementBeforeUninstall(t *testing.T) {
	for _, mode := range []string{"missing", "incomplete", "same path", "valid"} {
		t.Run(mode, func(t *testing.T) {
			tx, old := newFaultCaskTx(t)
			dir := filepath.Dir(old)
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{dir}}
			var calls []string
			tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
				calls = append(calls, args[0])
				if args[0] == "install" {
					path := filepath.Join(dir, "Other.app")
					switch mode {
					case "valid":
						writeTxTestApp(t, path, "Other", "com.example.other", "1")
					case "incomplete":
						if err := os.Mkdir(path, 0o755); err != nil {
							t.Fatal(err)
						}
					case "same path":
						receipt := filepath.Join(tx.BrewPrefix, "Caskroom", "other", "1")
						if err := os.MkdirAll(receipt, 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.Symlink(old, filepath.Join(receipt, "Other.app")); err != nil {
							t.Fatal(err)
						}
					}
				}
				return "", 0, false
			}
			res := tx.Migrate(t.Context(), MigrateReq{OldPkg: "demo", Replacement: "other", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Other.app"})
			if mode == "valid" {
				if !res.Migrated || res.Err != nil || !slices.Equal(calls, []string{"install", "uninstall"}) {
					t.Fatalf("expected successful migration: %v %+v", calls, res)
				}
			} else if res.Migrated || res.Err == nil || !slices.Equal(calls, []string{"install"}) {
				t.Fatalf("must keep the old app: %v %+v", calls, res)
			}
		})
	}
}

func TestCaskReopenedBeforeSwap(t *testing.T) {
	for _, operation := range []string{"upgrade", "rollback", "different app"} {
		t.Run(operation, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			var probes int
			tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
				if spec.Name == "/bin/ps" {
					probes++
					if probes > 1 {
						return runner.Result{Output: app + "/Contents/MacOS/Demo\n"}, true
					}
				}
				return runner.Result{}, false
			})
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
			tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
				if operation == "different app" && args[0] == "install" {
					return "", 0, false
				}
				t.Fatalf("mutating reopened app via %v", args)
				return "", 1, false
			}
			ctx := context.Background()
			switch operation {
			case "upgrade":
				res := tx.UpgradeCask(ctx, CaskUpgradeReq{Token: "demo", AppDir: filepath.Dir(app), AppName: "Demo.app", CheckRunningBeforeUpgrade: true, RequireCoWBackup: true})
				if !res.Deferred || res.Err == nil || len(tx.DaemonState.Quarantine) != 0 || len(tx.Store.ListRollbacks()) != 0 {
					t.Fatalf("expected clean deferral: %+v", res)
				}
			case "rollback":
				rec, err := BackupCaskCoW(ctx, tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, tx.now())
				if err != nil {
					t.Fatal(err)
				}
				writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
				if err := RollbackCask(ctx, tx.Runner, tx.Store, tx.BrewPrefix, "", rec, false); err == nil {
					t.Fatal("rollback replaced a reopened app")
				}
				if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), "<string>2.0</string>") {
					t.Fatalf("live bundle damaged: %s %v", data, err)
				}
				if len(mustReadDir(t, filepath.Dir(app))) != 1 || !IsAppBundleIntact(filepath.Join(rec.BackupPath, rec.AppName)) {
					t.Fatal("left staging debris or lost backup")
				}
			case "different app":
				res := tx.Migrate(ctx, MigrateReq{OldPkg: "demo", Replacement: "other", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Other.app"})
				if res.Err == nil || res.Migrated {
					t.Fatalf("expected refusal to uninstall reopened app: %+v", res)
				}
			}
			if probes < 2 {
				t.Fatalf("only %d probes", probes)
			}
		})
	}
}

func TestCaskRecoveryReportsNewReceipt(t *testing.T) {
	for _, op := range []string{"adopt", "migrate"} {
		t.Run(op, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
			receipt := filepath.Join(tx.BrewPrefix, "Caskroom", "replacement", "receipt")
			tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
				if args[0] == "install" {
					if err := os.MkdirAll(filepath.Dir(receipt), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(receipt, []byte("new"), 0o600); err != nil {
						t.Fatal(err)
					}
					writeTxTestApp(t, app, "Demo", "com.example.other", "2.0")
				}
				return "", 0, false
			}
			var note string
			if op == "adopt" {
				res := tx.AdoptCask(context.Background(), AdoptReq{Token: "replacement", AppName: "Demo", AppPath: app, Force: true})
				if !res.RolledBack {
					t.Fatalf("no restore: %+v", res)
				}
				note = res.Reason
			} else {
				res := tx.Migrate(context.Background(), MigrateReq{OldPkg: "demo", Replacement: "replacement", Kind: "cask", OldAppName: "Demo.app", NewAppName: "Demo.app"})
				if !res.RolledBack || res.Err == nil {
					t.Fatalf("no restore: %+v", res)
				}
				note = res.Err.Error()
			}
			if !strings.Contains(note, "receipt for replacement") {
				t.Errorf("missing receipt warning: %q", note)
			}
			if data, err := os.ReadFile(receipt); err != nil || string(data) != "new" {
				t.Fatalf("unexpected receipt mutation: %q %v", data, err)
			}
			if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), "<string>1.0</string>") {
				t.Fatalf("original app missing: %q %v", data, err)
			}
		})
	}
}

func TestMigrateRejectsConflictingIdentity(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
	tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
		t.Fatalf("unexpected mutation: %v", args)
		return "", 1, false
	}
	tx.ValidateCask = func(string, string) error { return errors.New("different app identity") }
	for _, req := range []MigrateReq{
		{Kind: "formula", OldPkg: "homebrew/core/jq", Replacement: "jq"},
		{Kind: "cask", OldPkg: "demo", Replacement: "replacement", OldAppName: "Demo.app", NewAppName: "Demo.app"},
	} {
		if res := tx.Migrate(context.Background(), req); res.Err == nil || res.Migrated {
			t.Fatalf("unexpected migration: %+v", res)
		}
	}
}

func TestForcedAdoptPopulatesRollbackVersions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		plistBody  string
		wantOldVer string
		cask       string
	}{
		{
			name:       "short version string",
			wantOldVer: "1.0",
			cask:       "2.5.0",
		},
		{
			name: "bundle version fallback",
			plistBody: `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Demo</string>
<key>CFBundleIdentifier</key><string>com.example.demo</string>
<key>CFBundleVersion</key><string>420</string>
</dict></plist>`,
			wantOldVer: "420",
			cask:       "500", // a build number only orders against another number
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			if tc.plistBody != "" {
				if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(tc.plistBody), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
			tx.LookupCask = func(token string) (CaskMeta, bool) {
				if token == "demo" {
					return CaskMeta{AppName: "Demo.app", Version: tc.cask}, true
				}
				return CaskMeta{}, false
			}
			tx.BrewExec = func(_ context.Context, _ []string, _ []string) (string, int, bool) {
				writeTxTestApp(t, app, "Demo", "com.example.demo", "2.5.0")
				return "", 0, false
			}
			res := tx.AdoptCask(t.Context(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, Force: true})
			if res.Status != "adopted" || !res.UsedForce {
				t.Fatalf("forced adopt failed: %+v", res)
			}
			records := tx.Store.ListRollbacks()
			if len(records) != 1 || records[0].Status != "active" || records[0].OldVer != tc.wantOldVer || records[0].NewVer != tc.cask {
				t.Fatalf("unexpected forced adopt rollback versions: %+v", records)
			}
			rb := tx.Rollback(t.Context(), RollbackReq{Record: records[0], ForceIfRunning: true, SnoozeCask: true})
			if rb.Err != nil || !rb.SnoozedCask {
				t.Fatalf("expected rollback with snooze using populated NewVer, got %+v", rb)
			}
		})
	}
}
