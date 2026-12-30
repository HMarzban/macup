package automate

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// A pin would also block the fixed release; the quarantined version is enough.
func TestAutomaticRollbackQuarantinesWithoutPinning(t *testing.T) {
	tx := newFormulaTx(t, "app")
	var brewArgs [][]string
	tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		if spec.Name == tx.BrewBin {
			brewArgs = append(brewArgs, spec.Args)
		}
		if strings.Contains(spec.Name, "/Cellar/app/2.0/") {
			return runner.Result{ExitCode: 134, Output: "dyld: Library not loaded"}
		}
		return runner.Result{}
	}}
	res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "app", OldVer: "1.0", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			installTestKeg(t, tx, "app", "2.0")
			writeSmokeBin(t, tx, "app", "2.0")
			return "", 0, false
		},
	})
	o := res.Outcomes[0]
	if !o.RolledBack || DetectCurrentFormulaVersion(tx.BrewPrefix, "app") != "1.0" {
		t.Fatalf("outcome = %+v", o)
	}
	for _, args := range brewArgs {
		if slices.Contains(args, "pin") {
			t.Fatalf("automatic rollback ran brew %v", args)
		}
	}
	q := tx.DaemonState.Quarantine[state.RuleKey("formula", "app")]
	if !q.Quarantined || !q.HealthCheck || q.BadVersion != "2.0" {
		t.Fatalf("quarantine = %+v", q)
	}
	if !strings.Contains(o.RollbackNote, "2.0 is quarantined") {
		t.Fatalf("note does not say what happens next: %q", o.RollbackNote)
	}
}

// Three failed upgrades quarantine too, but that is not a health-check verdict.
func TestRepeatedFailuresAreNotAHealthCheckQuarantine(t *testing.T) {
	ds := state.NewDaemonState()
	var q state.QuarantineEntry
	for range 3 {
		q = ds.RecordStrike("formula:x", "2.0", "failed", false, time.Now())
	}
	if !q.Quarantined || q.HealthCheck {
		t.Fatalf("entry = %+v", q)
	}
}
