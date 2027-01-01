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

// Each recovery case is a cask record for an upgrade of Demo 1.0 to 2.0, long
// past its retention date, against what is at the app's path now.

var later = 30 * 24 * time.Hour

type recovery struct {
	tx  *TxManager
	rec *state.RollbackRecord
	app string
}

func (r *recovery) cask() string { return filepath.Join(r.tx.BrewPrefix, "Caskroom", "demo") }

// newRecovery leaves the unchecked record a killed upgrade leaves.
func newRecovery(t *testing.T) *recovery {
	t.Helper()
	tx, app := newFaultCaskTx(t)
	r := &recovery{tx: tx, app: app}
	if err := os.MkdirAll(filepath.Join(r.cask(), "1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now().Add(-later))
	if err != nil {
		t.Fatal(err)
	}
	r.rec = rec
	writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
	return r
}

func (r *recovery) save(t *testing.T) {
	t.Helper()
	if err := r.tx.Store.SaveRollback(r.rec); err != nil {
		t.Fatal(err)
	}
}

// current reads the record under test back; newer records may sit beside it.
func (r *recovery) current(t *testing.T) *state.RollbackRecord {
	t.Helper()
	for _, rec := range r.tx.Store.ListRollbacks() {
		if rec.ID == r.rec.ID {
			return rec
		}
	}
	t.Fatal("the record is gone")
	return nil
}

func (r *recovery) breakApp(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(r.app, "Contents", "MacOS", "Demo")); err != nil {
		t.Fatal(err)
	}
}

func (r *recovery) remove(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
}

// restoreFails refuses the copy a restore makes out of the saved one.
func restoreFails(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
	if spec.Name == "/bin/cp" && strings.Contains(spec.Args[len(spec.Args)-2], "/rollbacks/") {
		return runner.Result{ExitCode: 1, Output: "cp: Operation not permitted"}, true
	}
	return runner.Result{}, false
}

var recordStates = []struct {
	name string
	make func(t *testing.T, r *recovery)
}{
	{"unchecked upgrade", func(*testing.T, *recovery) {}},
	{"failed, from 6.4.0", func(t *testing.T, r *recovery) {
		// 6.4.0 saved neither the prefix nor what the app passed before.
		r.rec.Status, r.rec.Error, r.rec.BrewPrefix = "failed", "restore Demo.app: cp: Operation not permitted", ""
		r.save(t)
	}},
	{"failed automatic restore", func(t *testing.T, r *recovery) {
		r.tx.Runner = realCopyRunner(restoreFails)
		if err := r.tx.restoreCask(t.Context(), r.rec); err == nil {
			t.Fatal("the restore was meant to fail")
		}
	}},
	{"failed rollback", func(t *testing.T, r *recovery) {
		if err := MarkRollbackActive(r.tx.Store, r.rec); err != nil {
			t.Fatal(err)
		}
		r.breakApp(t)
		r.tx.Runner = realCopyRunner(restoreFails)
		if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.rec}); res.Err == nil {
			t.Fatal("the rollback was meant to fail")
		}
	}},
}

var appStates = []struct {
	name string
	set  func(t *testing.T, r *recovery)
	sig  signatures
	// settles: the next upgrade run can tell the app is fine.
	settles bool
	// removed: app and cask are gone. A failed reinstall leaves the same, so
	// nobody is told and the copy is never pruned.
	removed bool
}{
	{name: "healthy, old version back", settles: true, set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.demo", "1.0")
	}},
	{name: "healthy, same version", settles: true, set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.demo", "2.0")
	}},
	{name: "healthy, newer version", settles: true, set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.demo", "3.0")
	}},
	{name: "broken", set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.demo", "2.0")
		r.breakApp(t)
	}},
	{name: "fails a check its copy passes", sig: signatures{appSign: codesignFails}, set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.demo", "2.0")
	}},
	{name: "another app's identity", set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.other", "2.0")
	}},
	{name: "unverifiable", sig: signatures{appSign: checkHangs}, set: func(t *testing.T, r *recovery) {
		writeTxTestApp(t, r.app, "Demo", "com.example.demo", "2.0")
	}},
	{name: "missing, cask still listed", set: func(t *testing.T, r *recovery) { r.remove(t, r.app) }},
	{name: "app and cask both gone", removed: true, set: func(t *testing.T, r *recovery) {
		r.remove(t, r.app, r.cask())
	}},
}

// alerts checks every alert names a command that acts on this record, and
// reports whether there is one.
func (r *recovery) alerts(t *testing.T) bool {
	t.Helper()
	got := UnsettledCasks(r.tx.Store, r.tx.BrewPrefix, false)
	for _, a := range got {
		switch a.Fix {
		case "macup rollback demo":
			for _, rec := range r.tx.Store.ListRollbacks() {
				if rec.CanRestore() {
					if rec.ID != r.rec.ID {
						t.Fatalf("%q would restore another snapshot", a.Fix)
					}
					break
				}
			}
		case "macup --only brew-upgrade", "brew reinstall --cask demo":
		default:
			t.Fatalf("alert without a usable command: %+v", a)
		}
	}
	return len(got) > 0
}

// kept runs retention and reports whether the saved copy is left.
func (r *recovery) kept(t *testing.T, after time.Duration) bool {
	t.Helper()
	if _, err := r.tx.Store.PruneRollbacks(time.Now().Add(after), false); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(r.rec.BackupPath, r.rec.AppName))
	return err == nil
}

func TestCaskRecoveryTransitions(t *testing.T) {
	for _, from := range recordStates {
		for _, at := range appStates {
			// start leaves the record in its state with the app as described.
			start := func(t *testing.T) *recovery {
				t.Helper()
				r := newRecovery(t)
				from.make(t, r)
				at.set(t, r)
				r.tx.Runner = realCopyRunner(at.sig.run)
				if got := r.alerts(t); got == at.removed {
					t.Fatalf("alert before any event = %v", got)
				}
				if !r.kept(t, later) {
					t.Fatal("retention deleted the copy before anything checked the app")
				}
				return r
			}
			nextRun := func(t *testing.T, r *recovery) {
				t.Helper()
				r.tx.Runner = realCopyRunner(at.sig.run)
				got := r.tx.Reconcile(t.Context())
				if at.removed {
					if len(got) != 0 || r.alerts(t) || !r.kept(t, later) {
						t.Fatalf("run reported %+v, or alerted, or deleted the only copy", got)
					}
					return
				}
				if len(got) != 1 || got[0].Problem == at.settles {
					t.Fatalf("run reported %+v", got)
				}
				if alert := r.alerts(t); alert == at.settles {
					t.Fatalf("alert after the run = %v", alert)
				}
				if !r.kept(t, 0) {
					t.Fatal("the run that checked the app deleted its copy")
				}
				if at.settles && !r.kept(t, 6*24*time.Hour) {
					t.Fatal("a settled record did not get a full retention period")
				}
				if at.name == "healthy, newer version" {
					if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.current(t)}); res.Err == nil || !strings.Contains(res.Err.Error(), "--force") {
						t.Fatalf("rollback would discard the newer version without asking: %v", res.Err)
					}
				}
				if got := r.kept(t, later); got == at.settles {
					t.Fatalf("copy left long after the run = %v", got)
				}
			}
			t.Run(from.name+"/"+at.name+"/next run", func(t *testing.T) {
				nextRun(t, start(t))
			})
			t.Run(from.name+"/"+at.name+"/refused rollback", func(t *testing.T) {
				r := start(t)
				before := *r.current(t)
				r.tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
					if spec.Name == "/bin/ps" {
						return runner.Result{Output: filepath.Join(r.app, "Contents", "MacOS", "Demo") + "\n"}, true
					}
					return runner.Result{}, false
				})
				if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.current(t)}); res.Err == nil {
					t.Fatal("the rollback was meant to be refused")
				}
				if after := r.current(t); after.Status != before.Status || after.Error != before.Error {
					t.Fatalf("a refusal changed the record: %+v", after)
				}
				nextRun(t, r)
			})
			t.Run(from.name+"/"+at.name+"/failed rollback", func(t *testing.T) {
				r := start(t)
				records := len(r.tx.Store.ListRollbacks())
				r.tx.Runner = realCopyRunner(restoreFails)
				if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.current(t), ForceIfRunning: true}); res.Err == nil {
					t.Fatal("the rollback was meant to fail")
				}
				if got := len(r.tx.Store.ListRollbacks()); got != records {
					t.Fatalf("a failed rollback left %d records, there were %d", got, records)
				}
				nextRun(t, r)
			})
			t.Run(from.name+"/"+at.name+"/successful rollback", func(t *testing.T) {
				r := start(t)
				if at.name == "another app's identity" { // never replaced, even with --force
					if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.current(t), ForceIfRunning: true}); res.Err == nil {
						t.Fatal("restored over another app")
					}
					nextRun(t, r)
					return
				}
				if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.current(t), ForceIfRunning: true}); res.Err != nil {
					t.Fatal(res.Err)
				}
				if got := r.current(t).Status; got != "rolled_back" || r.alerts(t) {
					t.Fatalf("status = %q or still alerting", got)
				}
				if v := bundleVersions(r.app); v != "1.0" || !IsAppBundleIntact(r.app) {
					t.Fatalf("restored version %q", v)
				}
				if r.kept(t, later) {
					t.Fatal("a finished rollback kept its copy for ever")
				}
			})
		}
	}
}

// A later upgrade that passed its check has the newest snapshot, so that is what
// `macup rollback` restores. An older unsettled record must not suggest it.
func TestRepairCommandNeverRestoresAnotherSnapshot(t *testing.T) {
	r := newRecovery(t)
	r.rec.Status = "failed"
	r.save(t)
	newer, err := BackupCaskCoW(t.Context(), r.tx.Runner, r.tx.Store, r.tx.BrewPrefix, "demo", r.app, "2.0", "3.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeTxTestApp(t, r.app, "Demo", "com.example.demo", "3.0")
	if err := MarkRollbackActive(r.tx.Store, newer); err != nil {
		t.Fatal(err)
	}
	sig := signatures{appSign: codesignFails}
	r.tx.Runner = realCopyRunner(sig.run)
	got := r.tx.Reconcile(t.Context())
	if len(got) != 1 || !got[0].Problem || got[0].Fix != "brew reinstall --cask demo" {
		t.Fatalf("got %+v", got)
	}
	r.breakApp(t)
	alerts := UnsettledCasks(r.tx.Store, r.tx.BrewPrefix, false)
	if len(alerts) != 1 || alerts[0].Fix != "brew reinstall --cask demo" {
		t.Fatalf("alerts = %+v", alerts)
	}
}

// Every unsettled record of an app is checked, not only the newest.
func TestOneRunSettlesEveryRecordOfAHealthyApp(t *testing.T) {
	r := newRecovery(t)
	r.rec.Status = "failed"
	r.save(t)
	newer, err := BackupCaskCoW(t.Context(), r.tx.Runner, r.tx.Store, r.tx.BrewPrefix, "demo", r.app, "2.0", "3.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeTxTestApp(t, r.app, "Demo", "com.example.demo", "3.0")
	newer.Status = "failed"
	if err := r.tx.Store.SaveRollback(newer); err != nil {
		t.Fatal(err)
	}
	if got := r.tx.Reconcile(t.Context()); len(got) != 1 || got[0].Problem {
		t.Fatalf("got %+v", got)
	}
	for _, rec := range r.tx.Store.ListRollbacks() {
		if rec.Status != "active" {
			t.Fatalf("record = %+v", rec)
		}
	}
}

// An app and a cask that are gone prove removal only when Homebrew can be asked,
// and only when macup did not take the cask off its list itself.
func TestRemovalThatProvesNothingKeepsTheCopy(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(t *testing.T) *recovery
	}{
		{"Homebrew is not there", func(t *testing.T) *recovery {
			r := newRecovery(t)
			r.remove(t, r.app, r.tx.BrewPrefix)
			return r
		}},
		{"the prefix is unknown", func(t *testing.T) *recovery {
			r := newRecovery(t)
			r.rec.BrewPrefix, r.tx.BrewPrefix = "", ""
			r.save(t)
			r.remove(t, r.app)
			return r
		}},
		{"a migration was killed", func(t *testing.T) *recovery {
			r := newRecovery(t)
			r.remove(t, filepath.Join(r.tx.Store.RollbacksDir(), "rollback-"+r.rec.ID+".json"))
			writeTxTestApp(t, r.app, "Demo", "com.example.demo", "1.0")
			rec, _, err := r.tx.replacementBackup(t.Context(), "demo", r.app)
			if err != nil {
				t.Fatal(err)
			}
			r.rec = rec
			r.remove(t, r.app, r.cask())
			return r
		}},
		{"the restore failed after brew dropped the cask", func(t *testing.T) *recovery {
			r := newRecovery(t)
			r.remove(t, r.app, r.cask())
			r.tx.Runner = realCopyRunner(restoreFails)
			if err := r.tx.restoreCask(t.Context(), r.rec); err == nil {
				t.Fatal("the restore was meant to fail")
			}
			return r
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.make(t)
			r.tx.Runner = realCopyRunner(nil)
			r.tx.Reconcile(t.Context())
			if status := r.current(t).Status; status != "intent" && status != "failed" {
				t.Fatalf("status = %q", status)
			}
			if !r.kept(t, later) {
				t.Fatal("retention deleted the only copy")
			}
		})
	}
}

// A rollback that leaves the app as it was leaves a settled record as it was.
func TestFailedRollbackOfAHealthyAppChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, r *recovery)
	}{
		{"the copy could not be made", func(t *testing.T, r *recovery) { r.tx.Runner = realCopyRunner(restoreFails) }},
		{"another app is at the path", func(t *testing.T, r *recovery) {
			writeTxTestApp(t, r.app, "Demo", "com.example.other", "2.0")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecovery(t)
			if err := MarkRollbackActive(r.tx.Store, r.rec); err != nil {
				t.Fatal(err)
			}
			tc.spoil(t, r)
			before := *r.current(t)
			if res := r.tx.Rollback(t.Context(), RollbackReq{Record: r.current(t), ForceIfRunning: true}); res.Err == nil {
				t.Fatal("the rollback was meant to fail")
			}
			if after := r.current(t); after.Status != "active" || !after.ExpiresAt.Equal(before.ExpiresAt) || r.alerts(t) {
				t.Fatalf("record = %+v", after)
			}
		})
	}
}
