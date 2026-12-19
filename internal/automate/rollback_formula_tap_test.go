package automate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestRollbackFormulaRejectsInvalidTapPrefix(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := state.NewStore(home, home, 5, 5)
	prefix := filepath.Join(home, "brew")
	if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "jq", "1"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../core/jq", "org/../jq", "/core/jq", "org//jq", "org/jq", "-org/core/jq", "org/c ore/jq", "org/core/sub/jq", "org/core/-jq"} {
		if _, err := CaptureFormulaIntent(store, prefix, name, "2", 7, time.Now()); err == nil {
			t.Errorf("CaptureFormulaIntent accepted invalid tap name %q", name)
		}
		rec := &state.RollbackRecord{Kind: "formula", Name: name, OldVer: "1", KegOnly: true}
		if err := RollbackFormula(context.Background(), nil, store, prefix, "", rec, false); err == nil {
			t.Errorf("accepted invalid tap name %q", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(prefix, "opt")); !os.IsNotExist(err) {
		t.Fatal("invalid manifest changed the active keg")
	}
}

func TestTapQualifiedFormulaCaptureSettleAndRollback(t *testing.T) {
	tx := newFormulaTx(t, "demo")
	linkedPath := filepath.Join(tx.BrewPrefix, "var", "homebrew", "linked", "demo")
	if err := os.MkdirAll(filepath.Dir(linkedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "..", "Cellar", "demo", "1.0"), linkedPath); err != nil {
		t.Fatal(err)
	}

	fullName := "org/tap/demo"
	rec, err := CaptureFormulaIntent(tx.Store, tx.BrewPrefix, fullName, "2.0", 7, time.Now())
	if err != nil {
		t.Fatalf("CaptureFormulaIntent(%q): %v", fullName, err)
	}
	if rec.Name != fullName || rec.OldVer != "1.0" || rec.NewVer != "2.0" || !rec.WasLinked || rec.KegOnly {
		t.Fatalf("unexpected tap-qualified intent: %+v", rec)
	}
	tx.cleanupRollbackRecord(rec)

	// Unchanged failed upgrade settles cleanly (settleFailedFormula resolves short token).
	resFail := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: fullName, OldVer: "1.0", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			return "Error: download failed", 1, false
		},
	})
	if len(resFail.Outcomes) != 1 || resFail.Outcomes[0].Err == nil || len(tx.Store.ListRollbacks()) != 0 {
		t.Fatalf("unchanged tap-qualified failure left stale record: outcomes=%+v records=%+v", resFail.Outcomes, tx.Store.ListRollbacks())
	}

	// Interrupted upgrade after staging 2.0 keeps full tap name and rolls back using full name for brew commands.
	resInt := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: fullName, OldVer: "1.0", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			installTestKeg(t, tx, "demo", "2.0")
			_ = os.Remove(linkedPath)
			_ = os.Symlink(filepath.Join("..", "..", "..", "Cellar", "demo", "2.0"), linkedPath)
			return "interrupted", 130, false
		},
	})
	if len(resInt.Outcomes) != 1 || resInt.Outcomes[0].Err == nil {
		t.Fatalf("expected interruption error: %+v", resInt)
	}
	records := tx.Store.ListRollbacks()
	if len(records) != 1 || records[0].Name != fullName || records[0].Status != "failed" || !records[0].WasLinked {
		t.Fatalf("unexpected failed tap rollback record: %+v", records)
	}

	var brewArgs [][]string
	tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		brewArgs = append(brewArgs, append([]string(nil), spec.Args...))
		switch spec.Args[0] {
		case "unlink":
			_ = os.Remove(linkedPath)
		case "link":
			_ = atomicRelinkOpt(tx.BrewPrefix, "demo", "1.0")
			_ = os.Remove(linkedPath)
			_ = os.Symlink(filepath.Join("..", "..", "..", "Cellar", "demo", "1.0"), linkedPath)
		}
		return runner.Result{ExitCode: 0}
	}}
	rb := tx.Rollback(t.Context(), RollbackReq{Record: records[0], PinFormula: true})
	if rb.Err != nil {
		t.Fatalf("Rollback(%q) failed: %v", fullName, rb.Err)
	}
	wantCalls := [][]string{
		{"unlink", "--", fullName},
		{"link", "--overwrite", "--", fullName},
		{"pin", "--", fullName},
	}
	if len(brewArgs) != len(wantCalls) {
		t.Fatalf("brew calls = %v, want %v", brewArgs, wantCalls)
	}
	for i := range wantCalls {
		if !slices.Equal(brewArgs[i], wantCalls[i]) {
			t.Errorf("brew call %d = %v, want %v", i, brewArgs[i], wantCalls[i])
		}
	}
}
