package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// The next run revisits an interrupted upgrade even when nothing else is outdated.
func TestBrewUpgradeStepChecksInterruptedUpgradesFirst(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	for _, v := range []string{"1.0", "2.0"} {
		if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "app", v, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(prefix, "Cellar", "app", "2.0", "bin", "app"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(tmp, tmp, 5, 5)
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-app", Timestamp: time.Now(), Kind: "formula", Name: "app", OldVer: "1.0", NewVer: "2.0",
		KegOnly: true, Status: "intent", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false
	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
		Config: cfg,
		Store:  store,
		Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
			if strings.HasSuffix(spec.Name, "/Cellar/app/2.0/bin/app") {
				return runner.Result{ExitCode: 139, Output: "segmentation fault"}
			}
			if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
				return runner.Result{Output: `{"formulae":[],"casks":[]}`, Stdout: `{"formulae":[],"casks":[]}`}
			}
			return runner.Result{}
		}},
	})
	step := rec.Steps[0]
	if len(step.Problems) != 1 || !strings.Contains(step.Problems[0].Message, "interrupted upgrade") {
		t.Fatalf("problems = %+v", step.Problems)
	}
	if rec.Autonomous != nil && len(rec.Autonomous.RolledBack) == 0 {
		t.Fatalf("rollback not recorded: %+v", rec.Autonomous)
	}
	if got := store.ListRollbacks()[0].Status; got != "rolled_back" {
		t.Fatalf("status = %s", got)
	}
	// Nothing else reports it, so it counts as a failure and stays in status.
	if len(step.FailedPackages) != 1 || len(rec.Failures) != 1 {
		t.Fatalf("failed = %+v, run failures = %v", step.FailedPackages, rec.Failures)
	}
	if f := step.FailedPackages[0]; f.Kind != "formula" || f.Name != "app" || f.OldVer != "1.0" || f.NewVer != "2.0" || f.Reason == "" {
		t.Fatalf("failed package = %+v", f)
	}
}
