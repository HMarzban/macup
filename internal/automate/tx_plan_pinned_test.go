package automate

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// Homebrew says which pinned formula stops it; so does the skip reason.
func TestPinnedDependencyIsNamedInTheSkipReason(t *testing.T) {
	refusal := "Error: You must `brew unpin lab/toys/held` as installing lab/toys/dee requires the latest version of pinned dependencies."
	r := &mockRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Stderr: refusal, Output: refusal}
	}}
	_, _, dropped := (&TxManager{}).planFormulae(context.Background(), FormulaUpgradeReq{
		Targets:   []FormulaTarget{{Name: "dee", OldVer: "1.0", NewVer: "1.1"}},
		Held:      map[string]string{"held": "pinned"},
		QueryPlan: BrewDryRunPlan(r, "/fake/brew", "", nil),
	})
	if len(dropped) != 1 || !strings.Contains(dropped[0].Reason, "brew unpin lab/toys/held") {
		t.Fatalf("dropped = %+v", dropped)
	}
}
