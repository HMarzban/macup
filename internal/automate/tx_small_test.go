package automate

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// A killed tick must not forget which version just broke.
func TestStrikesAreSavedImmediately(t *testing.T) {
	tx := newFormulaTx(t, "app")
	tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "app", OldVer: "1.0", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			return "Error: failed to build from source", 1, false
		},
	})
	saved, err := tx.Store.LoadDaemonState()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Quarantine[state.RuleKey("formula", "app")].FailCount != 1 {
		t.Fatalf("strike not on disk: %+v", saved.Quarantine)
	}
}

func TestFormulaRollbackRefusesWhenANewerVersionIsInUse(t *testing.T) {
	tx := newFormulaTx(t, "app")
	installTestKeg(t, tx, "app", "2.0")
	installTestKeg(t, tx, "app", "3.0")
	rec := &state.RollbackRecord{ID: "rb", Kind: "formula", Name: "app", OldVer: "1.0", NewVer: "2.0",
		KegOnly: true, Status: "active", ExpiresAt: time.Now().Add(time.Hour)}
	if err := tx.Store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	res := tx.Rollback(t.Context(), RollbackReq{Record: rec})
	if res.Err == nil || !strings.Contains(res.Err.Error(), "now at 3.0") {
		t.Fatalf("err = %v", res.Err)
	}
	if rec.Status != "active" || DetectCurrentFormulaVersion(tx.BrewPrefix, "app") != "3.0" {
		t.Fatalf("refusal changed state: %+v", rec)
	}
}

func TestFormulaRollbackReportsBrewsErrorLine(t *testing.T) {
	tx := newFormulaTx(t, "app")
	installTestKeg(t, tx, "app", "2.0")
	tx.Runner = &txMockRunner{runFn: func(context.Context, runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "==> Unlinking\nError: Permission denied @ apply2files"}
	}}
	rec := &state.RollbackRecord{ID: "rb", Kind: "formula", Name: "app", OldVer: "1.0", NewVer: "2.0",
		WasLinked: true, Status: "active", ExpiresAt: time.Now().Add(time.Hour)}
	res := tx.Rollback(t.Context(), RollbackReq{Record: rec, PinFormula: true})
	text := rec.Error
	if res.Err != nil {
		text += res.Err.Error()
	}
	if text == "" || strings.Contains(text, "==> Unlinking") {
		t.Fatalf("first output line reported instead of the error: %q", text)
	}
}
