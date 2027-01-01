package automate

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// A formula without a rollback record must not arrive as another target's dependency.
func TestUpgradeFormulaeDoesNotMoveAnUnrecordedDependency(t *testing.T) {
	for _, batch := range []bool{true, false} {
		tx := newFormulaTx(t, "app", "tool") // lib has no keg, so no record can be saved
		f := &fakePlanner{t: t, tx: tx,
			next: map[string]string{"app": "2.0", "lib": "2.0", "tool": "2.0"},
			also: map[string][]string{"app": {"lib"}},
		}
		res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
			Targets: []FormulaTarget{
				{Name: "app", OldVer: "1.0", NewVer: "2.0"},
				{Name: "lib", OldVer: "1.0", NewVer: "2.0"},
				{Name: "tool", OldVer: "1.0", NewVer: "2.0"},
			},
			Batch:           batch,
			RequireRollback: true,
			QueryPlan:       f.plan,
			BrewExec:        f.brew,
		})
		if len(f.upgraded) != 1 || !slices.Equal(f.upgraded[0], []string{"tool"}) {
			t.Fatalf("batch=%v brew upgraded %v, want only tool", batch, f.upgraded)
		}
		var dropped []string
		for _, d := range res.Dropped {
			dropped = append(dropped, d.Name)
		}
		if !slices.Equal(dropped, []string{"lib", "app"}) || !strings.Contains(res.Dropped[1].Reason, "lib (no rollback record)") {
			t.Fatalf("batch=%v dropped = %+v", batch, res.Dropped)
		}
		if recs := tx.Store.ListRollbacks(); len(recs) != 1 || recs[0].Name != "tool" {
			t.Fatalf("batch=%v records = %+v", batch, recs)
		}
	}
}

func TestMissingRollbackRecordIsLoggedOnce(t *testing.T) {
	tx := newFormulaTx(t)
	logged := 0
	tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "lib", OldVer: "1.0", NewVer: "2.0"}},
		OnLog: func(line string) {
			if strings.Contains(line, "no rollback record for lib") {
				logged++
			}
		},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) { return "", 1, false },
	})
	if logged != 1 {
		t.Fatalf("logged %d times, want 1", logged)
	}
}
