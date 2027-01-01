package automate

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// A leftover snapshot of an untouched app is what `rollback --last` would pick.
func TestCaskFailureThatChangedNothingLeavesNoSnapshot(t *testing.T) {
	for _, exit := range []int{1, 130} {
		tx, app := newFaultCaskTx(t)
		tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
			return "curl: (22) The requested URL returned error: 404", exit, false
		}
		res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
			Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0", RequireCoWBackup: true,
		})
		if res.Err == nil {
			t.Fatalf("exit %d: %+v", exit, res)
		}
		if records := tx.Store.ListRollbacks(); len(records) != 0 {
			t.Fatalf("exit %d kept a snapshot: %+v", exit, records[0])
		}
	}
}

// Skipping a version is only right when that version was actually installed.
func TestRollbackSnoozesOnlyAVersionThatWasInstalled(t *testing.T) {
	for _, installed := range []string{"1.0", "2.0"} {
		tx, app := newFaultCaskTx(t)
		rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		writeTxTestApp(t, app, "Demo", "com.example.demo", installed)
		res := tx.Rollback(t.Context(), RollbackReq{Record: rec, ForceIfRunning: true, SnoozeCask: true})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		rules, err := tx.Store.LoadRules()
		if err != nil {
			t.Fatal(err)
		}
		want := installed == "2.0"
		if got := rules.IsSnoozed(state.RuleKey("cask", "demo"), "2.0", time.Now()); got != want || res.SnoozedCask != want {
			t.Fatalf("installed %s: snoozed=%v reported=%v", installed, got, res.SnoozedCask)
		}
	}
}
