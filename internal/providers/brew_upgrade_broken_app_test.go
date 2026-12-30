package providers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// A damaged app is reported by every run and every check, not just the first.
func TestBrewUpgradeStepKeepsReportingABrokenApp(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	appDir := filepath.Join(tmp, "apps")
	backup := filepath.Join(tmp, "backups", "demo")
	for _, dir := range []string{
		filepath.Join(prefix, "Caskroom", "demo", "2.0"),
		filepath.Join(appDir, "Demo.app"), // the empty folder kill -9 leaves
		filepath.Join(backup, "Demo.app", "Contents"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	store := state.NewStore(tmp, tmp, 5, 5)
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-demo", Timestamp: time.Now(), Kind: "cask", Name: "demo", OldVer: "1.0", NewVer: "2.0",
		AppDir: appDir, AppName: "Demo.app", BackupPath: backup, Status: "intent", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false

	for _, tc := range []struct {
		run    string
		dryRun bool
	}{{"first run", false}, {"second run", false}, {"check", true}} {
		rec := engine.Execute(t.Context(), engine.Options{
			Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
			Config: cfg,
			Store:  store,
			DryRun: tc.dryRun,
			Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
				if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
					return runner.Result{Output: `{"formulae":[],"casks":[]}`, Stdout: `{"formulae":[],"casks":[]}`}
				}
				return runner.Result{}
			}},
		})
		step := rec.Steps[0]
		if step.Status != state.StatusWarn {
			t.Fatalf("%s: status = %s, problems = %+v", tc.run, step.Status, step.Problems)
		}
		if len(step.Problems) != 1 || !strings.Contains(step.Problems[0].Message, "demo") {
			t.Fatalf("%s: problems = %+v", tc.run, step.Problems)
		}
		if !slices.Contains(step.FixHints, "macup rollback demo") {
			t.Fatalf("%s: fixes = %v", tc.run, step.FixHints)
		}
	}
}
