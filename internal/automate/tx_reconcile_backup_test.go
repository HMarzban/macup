package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var (
	checkPasses   = runner.Result{}
	codesignFails = runner.Result{ExitCode: 1, Output: "a sealed resource is missing or invalid"}
	spctlRejects  = runner.Result{ExitCode: 3, Output: "rejected"}
	checkHangs    = runner.Result{TimedOut: true}
)

// signatures answers codesign and spctl separately for the live app and for the
// saved copy of it.
type signatures struct {
	appSign, savedSign, appGate, savedGate runner.Result
}

func (s *signatures) run(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
	saved := strings.Contains(spec.Args[len(spec.Args)-1], "/rollbacks/")
	pick := func(app, copied runner.Result) (runner.Result, bool) {
		if saved {
			return copied, true
		}
		return app, true
	}
	switch {
	case spec.Name == "/usr/bin/codesign" && spec.Args[0] == "--verify":
		return pick(s.appSign, s.savedSign)
	case spec.Name == "/usr/sbin/spctl":
		return pick(s.appGate, s.savedGate)
	}
	return runner.Result{}, false
}

// upgradedCask leaves a snapshot of Demo 1.0, Demo 2.0 installed, and the record
// in the given state.
func upgradedCask(t *testing.T, status, reason string) (*TxManager, *state.RollbackRecord) {
	t.Helper()
	tx, app := newFaultCaskTx(t)
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
	rec.Status, rec.Error = status, reason
	if err := tx.Store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	return tx, rec
}

// pruneAfterExpiry runs retention a month on and reports whether the saved copy is left.
func pruneAfterExpiry(t *testing.T, tx *TxManager, rec *state.RollbackRecord) bool {
	t.Helper()
	if _, err := tx.Store.PruneRollbacks(time.Now().Add(30*24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(rec.BackupPath, rec.AppName))
	return err == nil
}

// How 6.4.0 and this release describe an automatic restore that failed.
const failedRestore = "codesign verification failed on Demo.app; rollback failed: restore Demo.app: cp: Operation not permitted"

func TestReconcileNeverReleasesTheCopyOfAWorseApp(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  signatures
	}{
		{"codesign fails, the saved copy passes", signatures{appSign: codesignFails}},
		{"Gatekeeper rejects, the saved copy passes", signatures{appGate: spctlRejects}},
		{"codesign hangs on the app", signatures{appSign: checkHangs}},
		{"Gatekeeper hangs on the app", signatures{appGate: checkHangs}},
		{"codesign hangs on the saved copy", signatures{appSign: codesignFails, savedSign: checkHangs}},
		{"Gatekeeper hangs on the saved copy", signatures{appGate: spctlRejects, savedGate: checkHangs}},
		{"codesign could not start", signatures{appSign: runner.Result{ExitCode: 127}, savedSign: runner.Result{ExitCode: 127}}},
	} {
		for _, from := range []struct{ name, status, reason string }{
			{"interrupted upgrade", "intent", ""},
			{"failed restore", "failed", failedRestore},
		} {
			t.Run(from.name+"/"+tc.name, func(t *testing.T) {
				tx, rec := upgradedCask(t, from.status, from.reason)
				tx.Runner = realCopyRunner(tc.sig.run)

				for run := 1; run <= 2; run++ {
					got := tx.Reconcile(t.Context())
					if len(got) != 1 || !got[0].Problem || strings.Contains(got[0].Message, "healthy") {
						t.Fatalf("run %d: %+v", run, got)
					}
					if kept := tx.Store.ListRollbacks()[0]; kept.Status != "failed" {
						t.Fatalf("run %d: status = %q", run, kept.Status)
					}
				}
				if len(UnsettledCasks(tx.Store, tx.BrewPrefix, false)) != 1 {
					t.Fatal("the alert was cleared")
				}
				if !pruneAfterExpiry(t, tx, rec) {
					t.Fatal("retention deleted the only good copy")
				}
			})
		}
	}
}

// A check the saved copy fails too says nothing about the upgrade.
func TestReconcileAcceptsAnAppNoWorseThanItsCopy(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  signatures
	}{
		{"every check passes", signatures{}},
		{"neither is signed", signatures{appSign: codesignFails, savedSign: codesignFails, appGate: spctlRejects, savedGate: spctlRejects}},
		{"neither is notarized", signatures{appGate: spctlRejects, savedGate: spctlRejects}},
		{"the copy was not signed and the app is not notarized", signatures{savedSign: codesignFails, appGate: spctlRejects}},
	} {
		for _, from := range []struct{ name, status, reason string }{
			{"interrupted upgrade", "intent", ""},
			{"failed restore", "failed", failedRestore},
		} {
			t.Run(from.name+"/"+tc.name, func(t *testing.T) {
				tx, _ := upgradedCask(t, from.status, from.reason)
				tx.Runner = realCopyRunner(tc.sig.run)
				got := tx.Reconcile(t.Context())
				if len(got) != 1 || got[0].Problem {
					t.Fatalf("got %+v", got)
				}
				if rec := tx.Store.ListRollbacks()[0]; rec.Status != "active" {
					t.Fatalf("status = %q", rec.Status)
				}
			})
		}
	}
}

func TestReconcileCannotCompareWithoutTheSavedCopy(t *testing.T) {
	tx, rec := upgradedCask(t, "failed", failedRestore)
	if err := os.RemoveAll(filepath.Join(rec.BackupPath, rec.AppName)); err != nil {
		t.Fatal(err)
	}
	// codesign fails for a path that is not there, which proves nothing.
	sig := signatures{appSign: codesignFails, savedSign: codesignFails}
	tx.Runner = realCopyRunner(sig.run)
	if got := tx.Reconcile(t.Context()); len(got) != 1 || !got[0].Problem || tx.Store.ListRollbacks()[0].Status != "failed" {
		t.Fatalf("got %+v, record %+v", got, tx.Store.ListRollbacks()[0])
	}
}

// The user asked for the old version. Passing checks cannot settle that, so the
// copy stays until a rollback succeeds or the old version is back.
func TestReconcileKeepsTheCopyAfterAFailedRollbackTheUserAskedFor(t *testing.T) {
	restoreFails := func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/bin/cp" {
			return runner.Result{ExitCode: 1, Output: "cp: Operation not permitted"}, true
		}
		return runner.Result{}, false
	}
	for _, tc := range []struct {
		name string
		make func(t *testing.T) (*TxManager, *state.RollbackRecord)
	}{
		{"this release", func(t *testing.T) (*TxManager, *state.RollbackRecord) {
			tx, rec := upgradedCask(t, "active", "")
			tx.Runner = realCopyRunner(restoreFails)
			if res := tx.Rollback(t.Context(), RollbackReq{Record: rec}); res.Err == nil {
				t.Fatal("the rollback was meant to fail")
			}
			tx.Runner = realCopyRunner(nil)
			return tx, tx.Store.ListRollbacks()[0]
		}},
		{"after an automatic restore had failed", func(t *testing.T) (*TxManager, *state.RollbackRecord) {
			tx, rec := upgradedCask(t, "failed", failedRestore)
			tx.Runner = realCopyRunner(restoreFails)
			if res := tx.Rollback(t.Context(), RollbackReq{Record: rec}); res.Err == nil {
				t.Fatal("the rollback was meant to fail")
			}
			tx.Runner = realCopyRunner(nil)
			return tx, tx.Store.ListRollbacks()[0]
		}},
		{"left by 6.4.0", func(t *testing.T) (*TxManager, *state.RollbackRecord) {
			return upgradedCask(t, "failed", "restore Demo.app: cp: Operation not permitted")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, rec := tc.make(t)
			if rec.Status != "failed" {
				t.Fatalf("status = %q", rec.Status)
			}
			if got := tx.Reconcile(t.Context()); len(got) != 0 {
				t.Fatalf("got %+v", got)
			}
			if kept := tx.Store.ListRollbacks()[0]; kept.Status != "failed" {
				t.Fatalf("status = %q", kept.Status)
			}
			alerts := UnsettledCasks(tx.Store, tx.BrewPrefix, false)
			if len(alerts) != 1 || alerts[0].Fix != "macup rollback demo" || !strings.Contains(alerts[0].Message, "rollback") {
				t.Fatalf("alerts = %+v", alerts)
			}
			if !pruneAfterExpiry(t, tx, rec) {
				t.Fatal("retention deleted the copy of an unfinished rollback")
			}
			// Breaking later must not turn it into something a check can settle.
			sig := signatures{appSign: codesignFails}
			tx.Runner = realCopyRunner(sig.run)
			tx.Reconcile(t.Context())
			tx.Runner = realCopyRunner(nil)
			tx.Reconcile(t.Context())
			if kept := tx.Store.ListRollbacks()[0]; kept.Status != "failed" {
				t.Fatalf("status after a broken spell = %q", kept.Status)
			}

			if res := tx.Rollback(t.Context(), RollbackReq{Record: tx.Store.ListRollbacks()[0], ForceIfRunning: true}); res.Err != nil {
				t.Fatal(res.Err)
			}
			if kept := tx.Store.ListRollbacks()[0]; kept.Status != "rolled_back" {
				t.Fatalf("status after the retry = %q", kept.Status)
			}
		})
	}
}

func TestReconcileSettlesAFailedRollbackOnceTheOldVersionIsBack(t *testing.T) {
	tx, rec := upgradedCask(t, "failed", "restore Demo.app: cp: Operation not permitted")
	writeTxTestApp(t, filepath.Join(rec.AppDir, rec.AppName), "Demo", "com.example.demo", "1.0")
	tx.Reconcile(t.Context())
	if records := tx.Store.ListRollbacks(); len(records) != 0 {
		t.Fatalf("records = %+v", records[0])
	}
}

// Retention also runs when the upgrade step does not, so an upgrade nobody has
// checked must not lose its copy to age.
func TestRetentionKeepsTheCopyOfAnUncheckedUpgrade(t *testing.T) {
	tx, rec := upgradedCask(t, "intent", "")
	if !pruneAfterExpiry(t, tx, rec) {
		t.Fatal("retention deleted the copy of an unchecked upgrade")
	}
}

// The upgrade saw the app pass before brew replaced it. That stands even if the
// copy no longer answers the same way.
func TestReconcileRemembersWhatTheAppPassedBeforeItsUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		answer     runner.Result
	}{
		{"codesign", "/usr/bin/codesign", codesignFails},
		{"Gatekeeper", "/usr/sbin/spctl", spctlRejects},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			broken, restoring := false, false
			tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
				if spec.Name == tc.tool && spec.Args[0] != "-dv" && broken {
					return tc.answer, true // every path, the saved copy included
				}
				if spec.Name == "/bin/cp" && restoring {
					return runner.Result{ExitCode: 1, Output: "cp: Operation not permitted"}, true
				}
				return runner.Result{}, false
			})
			res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0", RequireCoWBackup: true,
				BrewExec: func(context.Context, []string, []string) (string, int, bool) {
					writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
					broken, restoring = true, true
					return "", 0, false
				},
			})
			if res.Err == nil || res.RolledBack {
				t.Fatalf("the upgrade and its restore were meant to fail: %+v", res)
			}
			rec := tx.Store.ListRollbacks()[0]
			restoring = false
			for run := 1; run <= 2; run++ {
				if got := tx.Reconcile(t.Context()); len(got) != 1 || !got[0].Problem {
					t.Fatalf("run %d: %+v", run, got)
				}
			}
			if kept := tx.Store.ListRollbacks()[0]; kept.Status != "failed" || !pruneAfterExpiry(t, tx, rec) {
				t.Fatalf("status = %q or the copy is gone", kept.Status)
			}
		})
	}
}
