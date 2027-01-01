package automate

import (
	"context"
	"testing"
)

// An interrupt can stop a run after Homebrew installed a package but before
// macup checked it. The next run checks it instead of leaving it "failed".
func TestReconcileChecksUpgradesAnInterruptLeftUnverified(t *testing.T) {
	tx := newFormulaTx(t, "app")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tx.UpgradeFormulae(ctx, FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "app", OldVer: "1.0", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			installTestKeg(t, tx, "app", "2.0")
			writeSmokeBin(t, tx, "app", "2.0")
			cancel()
			return "", 0, false
		},
	})
	records := tx.Store.ListRollbacks()
	if len(records) != 1 || !records[0].Unverified() {
		t.Fatalf("after the interrupt: %+v", records)
	}

	if got := tx.Reconcile(t.Context()); len(got) != 1 || got[0].Problem {
		t.Fatalf("reconciled = %+v", got)
	}
	records = tx.Store.ListRollbacks()
	if len(records) != 1 || records[0].Status != "active" || records[0].Error != "" {
		t.Fatalf("after the next run: %+v", records[0])
	}
}
